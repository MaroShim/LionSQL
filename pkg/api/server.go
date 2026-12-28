package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"lionsql/pkg/auth"
	"lionsql/pkg/catalog"
	"lionsql/pkg/cdc"
	"lionsql/pkg/config"
	"lionsql/pkg/engine"
	"lionsql/pkg/execution"
	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	_ "lionsql/pkg/proc/parser/antlr"
	"lionsql/pkg/proc/runtime"
	"lionsql/pkg/replication"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
	"lionsql/pkg/ui"
)

// Ensure Server satisfies the engine.SQLCoordinator interface.
var _ engine.SQLCoordinator = (*Server)(nil)

// ActiveQueryInfo represents snapshot metadata of an in-flight query (aliased from engine.ActiveQueryInfo).
type ActiveQueryInfo = engine.ActiveQueryInfo

// ClientSession maintains interactive connection state (aliased from engine.ClientSession).
type ClientSession = engine.ClientSession

// PreparedStatement stores compiled bytecode and parameter definitions (aliased from engine.PreparedStatement).
type PreparedStatement = engine.PreparedStatement

type memStatsCache struct {
	mu         sync.RWMutex
	allocBytes uint64
	goroutines int
	lastUpdate time.Time
}

// Server provides the PocketBase-style HTTP API and Embedded Web Dashboard.
type Server struct {
	catalog     *catalog.Catalog
	engine      storage.Engine
	planCache   *proc.PlanCache
	executor    *runtime.Executor
	auth        *auth.AuthService
	enableAuth  bool
	broker      *RealtimeBroker
	webhooks    *WebhookDispatcher
	rls         *RLSManager
	crons       *CronScheduler
	mailer      *Mailer
	coordinator *engine.Coordinator
	mux         *http.ServeMux
	replication *replication.Manager
	cdcStreamer      *cdc.Streamer
	outboxDispatcher *cdc.OutboxDispatcher
	requestLogger    *RequestActivityLogger
	appHandler       http.Handler
	noStudio         bool
	startTime        time.Time
	memCache         memStatsCache
	closeOnce        sync.Once
	closeErr         error
}

// NewServer initializes a new Server with default in-memory auth service.
func NewServer(cat *catalog.Catalog, eng storage.Engine) *Server {
	authSvc := auth.NewAuthService(auth.Config{})
	_, _ = authSvc.EnsureDefaultSuperuser("admin@lionsql.local", "1234567890")
	return NewServerWithAuth(cat, eng, authSvc, false)
}

// NewServerWithCoordinator initializes an API Server with an explicit Coordinator instance.
func NewServerWithCoordinator(cat *catalog.Catalog, eng storage.Engine, coord *engine.Coordinator, authSvc *auth.AuthService, enableAuth bool) *Server {
	if authSvc == nil {
		authSvc = auth.NewAuthService(auth.Config{})
		_, _ = authSvc.EnsureDefaultSuperuser("admin@lionsql.local", "1234567890")
	}
	cache := runtime.NewPlanCache()
	broker := NewRealtimeBroker()
	webhooks := NewWebhookDispatcher()
	webhooks.StartBrokerListener(broker)
	mailer := NewMailer(SMTPConfig{})
	if coord == nil {
		coord = engine.NewCoordinator(cat, eng, engine.Config{
			DefaultWorkMem:   execution.DefaultWorkMem,
			SlowThreshold:    DefaultSlowQueryThreshold,
			EnableGeneralLog: false,
			AuthService:      authSvc,
			EnableAuth:       enableAuth,
			PoolConfig:       DefaultPoolConfig(),
		})
	}
	s := &Server{
		catalog:       cat,
		engine:        eng,
		planCache:     proc.NewPlanCache(),
		executor:      runtime.NewExecutor(cache),
		auth:          authSvc,
		enableAuth:    enableAuth,
		broker:        broker,
		webhooks:      webhooks,
		rls:           NewRLSManager(),
		mailer:        mailer,
		coordinator:   coord,
		mux:           http.NewServeMux(),
		requestLogger: NewRequestActivityLogger(200),
		startTime:     time.Now(),
	}
	s.executor.SetTableGetter(eng.GetTable)

	// Wire internal CronScheduler with ambient SQL & Procedure execution
	s.crons = NewCronScheduler(func(ctx context.Context, cmdType, cmd string) error {
		query := cmd
		if cmdType == "procedure" {
			trimmed := strings.TrimSpace(cmd)
			if !sqlutil.HasPrefixKeyword(trimmed, "EXEC") && !sqlutil.HasPrefixKeyword(trimmed, "EXECUTE") {
				query = "EXEC " + trimmed
			}
		}
		_, err := s.ExecuteSessionSQLContext(ctx, "cron", query)
		return err
	})
	s.crons.Start(context.Background())

	s.routes()
	return s
}

// NewServerWithAuth initializes a Server with explicit auth service and enforcement option.
func NewServerWithAuth(cat *catalog.Catalog, eng storage.Engine, authSvc *auth.AuthService, enableAuth bool) *Server {
	return NewServerWithCoordinator(cat, eng, nil, authSvc, enableAuth)
}

// SetDefaultWorkMem updates the server-wide default work_mem limit.
func (s *Server) SetDefaultWorkMem(bytes int64) {
	s.coordinator.SetDefaultWorkMem(bytes)
}

// DefaultWorkMem returns the server-wide default work_mem limit.
func (s *Server) DefaultWorkMem() int64 {
	return s.coordinator.DefaultWorkMem()
}

// TolerantDDL returns whether tolerant DDL mode is active on the underlying coordinator.
func (s *Server) TolerantDDL() bool {
	if s.coordinator != nil {
		return s.coordinator.TolerantDDL()
	}
	return false
}

// SetTolerantDDL atomically toggles tolerant DDL mode on the underlying coordinator.
func (s *Server) SetTolerantDDL(enabled bool) {
	if s.coordinator != nil {
		s.coordinator.SetTolerantDDL(enabled)
	}
}

// SetClientSessionIdleTTL updates the idle transaction/session timeout on the underlying coordinator.
func (s *Server) SetClientSessionIdleTTL(d time.Duration) {
	if s.coordinator != nil {
		s.coordinator.SetClientSessionIdleTTL(d)
	}
}

// ClientSessionIdleTTL returns the configured idle transaction/session timeout.
func (s *Server) ClientSessionIdleTTL() time.Duration {
	if s.coordinator != nil {
		return s.coordinator.ClientSessionIdleTTL()
	}
	return 5 * time.Minute
}

// MaxConnections returns the configured maximum concurrent client connections limit.
func (s *Server) MaxConnections() int {
	if s.coordinator != nil {
		return s.coordinator.MaxConnections()
	}
	return 200
}

// SetMaxConnections dynamically updates the maximum concurrent connections limit.
func (s *Server) SetMaxConnections(n int) {
	if s.coordinator != nil {
		s.coordinator.SetMaxConnections(n)
	}
}


func (s *Server) newPlanner() *planner.Planner {
	p := planner.NewPlanner()
	p.PartitionGetter = func(table string) []string {
		if s.engine != nil {
			if parts, err := s.engine.GetPartitions(table); err == nil {
				names := make([]string, len(parts))
				for i, pt := range parts {
					names[i] = pt.Name
				}
				return names
			}
		}
		return nil
	}
	return p
}

// Pool returns the underlying goroutine connection & session pool.
func (s *Server) Pool() *SessionPool {
	return s.coordinator.Pool()
}

// Coordinator returns the underlying SQL execution coordinator.
func (s *Server) Coordinator() *engine.Coordinator {
	return s.coordinator
}

// AutoAnalyzer returns the background auto-analyze daemon instance.
func (s *Server) AutoAnalyzer() *engine.AutoAnalyzer {
	if s.coordinator != nil {
		return s.coordinator.AutoAnalyzer()
	}
	return nil
}

// SetNoStudio enables or disables the embedded Web Studio UI (/ and /_/).
func (s *Server) SetNoStudio(noStudio bool) {
	s.noStudio = noStudio
}

// IsNoStudio reports whether the embedded Web Studio UI is disabled.
func (s *Server) IsNoStudio() bool {
	return s.noStudio
}

// SetPoolConfig updates the connection pool configuration.
func (s *Server) SetPoolConfig(cfg PoolConfig) {
	s.coordinator.SetPoolConfig(cfg)
}

// Broker returns the active realtime pub/sub broker.
func (s *Server) Broker() *RealtimeBroker {
	return s.broker
}

// SetCDCStreamer attaches the CDC streamer for real-time transaction event streaming.
func (s *Server) SetCDCStreamer(streamer *cdc.Streamer) {
	s.cdcStreamer = streamer
}

// CDCStreamer returns the active CDC streamer instance.
func (s *Server) CDCStreamer() *cdc.Streamer {
	return s.cdcStreamer
}

func (s *Server) handleCDCStream(w http.ResponseWriter, r *http.Request) {
	if s.cdcStreamer == nil {
		http.Error(w, "CDC streaming is not configured", http.StatusServiceUnavailable)
		return
	}
	var authCtx *AuthContext
	if s.enableAuth || s.rls != nil {
		authCtx = s.extractAuthContext(r)
		if authCtx == nil || (!authCtx.IsSuperuser && authCtx.Role != "admin") {
			if s.rls != nil {
				tableFilter := strings.TrimSpace(r.URL.Query().Get("table"))
				if tableFilter == "" {
					writeError(w, http.StatusForbidden, fmt.Errorf("admin or superuser authorization required for global CDC stream"))
					return
				}
				if rules, ok := s.rls.GetRules(tableFilter); ok && (rules.ListRule != nil || rules.ViewRule != nil) {
					writeError(w, http.StatusForbidden, fmt.Errorf("CDC stream denied on RLS-protected table %q", tableFilter))
					return
				}
			}
		}
	}

	// Namespace consumer_id by authenticated principal so callers cannot hijack each other's checkpoints.
	if s.enableAuth {
		if rawCID := strings.TrimSpace(r.URL.Query().Get("consumer_id")); rawCID != "" {
			prefix := "anon"
			if authCtx != nil && authCtx.ID != "" {
				prefix = authCtx.ID
				if authCtx.TenantID != "" {
					prefix = authCtx.TenantID + ":" + authCtx.ID
				}
			}
			q := r.URL.Query()
			q.Set("consumer_id", prefix+":"+rawCID)
			r = r.Clone(r.Context())
			r.URL.RawQuery = q.Encode()
		}
		if recheck := s.streamAuthRechecker(r); recheck != nil {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			go func() {
				t := time.NewTicker(15 * time.Second)
				defer t.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-t.C:
						if !recheck() {
							cancel()
							return
						}
					}
				}
			}()
			r = r.WithContext(ctx)
		}
	}
	s.cdcStreamer.ServeHTTP(w, r)
}

// SetOutboxDispatcher attaches the Transactional Outbox broker dispatcher.
func (s *Server) SetOutboxDispatcher(dispatcher *cdc.OutboxDispatcher) {
	s.outboxDispatcher = dispatcher
}

// OutboxDispatcher returns the active outbox dispatcher instance.
func (s *Server) OutboxDispatcher() *cdc.OutboxDispatcher {
	return s.outboxDispatcher
}

func (s *Server) handleOutboxStatus(w http.ResponseWriter, r *http.Request) {
	if s.outboxDispatcher == nil {
		http.Error(w, "Outbox dispatcher is not configured", http.StatusServiceUnavailable)
		return
	}
	stats := s.outboxDispatcher.Stats()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(stats)
}

// AuthService returns the underlying authentication service.
func (s *Server) AuthService() *auth.AuthService {
	return s.auth
}

// IsAuthEnabled reports whether RBAC authentication and permission checks are enforced.
func (s *Server) IsAuthEnabled() bool {
	return s.enableAuth
}

// Executor returns the underlying runtime VM executor.
func (s *Server) Executor() *runtime.Executor {
	return s.executor
}

// BytecodePlanCache returns the executor's bytecode plan cache.
func (s *Server) BytecodePlanCache() *runtime.PlanCache {
	if s.executor != nil {
		return s.executor.Cache()
	}
	return nil
}

// Webhooks returns the active webhook dispatch engine.
func (s *Server) Webhooks() *WebhookDispatcher {
	return s.webhooks
}

// RLS returns the declarative Row-Level Security manager.
func (s *Server) RLS() *RLSManager {
	return s.rls
}

// Crons returns the embedded cron recurring scheduler.
func (s *Server) Crons() *CronScheduler {
	return s.crons
}

// Mailer returns the embedded SMTP mailer engine.
func (s *Server) Mailer() *Mailer {
	return s.mailer
}

// Replication returns the availability group replication manager, or nil if not configured.
func (s *Server) Replication() *replication.Manager {
	return s.replication
}

// SetReplicationManager configures the availability group replication manager and mounts replication endpoints.
func (s *Server) SetReplicationManager(rm *replication.Manager) {
	s.replication = rm
	s.coordinator.SetReplicationManager(rm)
	if rm != nil {
		if s.enableAuth && s.auth != nil {
			rm.SetAuthValidator(func(tokenStr string) bool {
				u, err := s.auth.ValidateToken(tokenStr)
				return err == nil && u != nil
			})
		}
		rm.RegisterRoutes(s.mux)
	}
}

// IsReadOnly reports whether this server node is currently operating as a read-only secondary replica.
func (s *Server) IsReadOnly() bool {
	return s.coordinator.IsReadOnly()
}

// SetEnableAuth toggles authentication enforcement for protected API routes.
func (s *Server) SetEnableAuth(enable bool) {
	s.enableAuth = enable
	s.coordinator.SetAuthService(s.auth, enable)
	if s.replication != nil {
		if enable && s.auth != nil {
			s.replication.SetAuthValidator(func(tokenStr string) bool {
				u, err := s.auth.ValidateToken(tokenStr)
				return err == nil && u != nil
			})
		} else {
			s.replication.SetAuthValidator(nil)
		}
	}
}

// Metrics returns the Prometheus metrics collector instance.
func (s *Server) Metrics() *MetricsCollector {
	return s.coordinator.Metrics()
}

// SlowQueries returns the slow query logger instance.
func (s *Server) SlowQueries() *SlowQueryLogger {
	return s.coordinator.SlowQueries()
}

// SetSlowQueryThreshold sets the minimum duration for a query to be recorded as slow.
func (s *Server) SetSlowQueryThreshold(d time.Duration) {
	sq := s.coordinator.SlowQueries()
	if sq != nil {
		sq.SetThreshold(d)
	}
}

// SetSlowQueryLogFile configures disk file output for the slow query log.
func (s *Server) SetSlowQueryLogFile(filePath string) error {
	sq := s.coordinator.SlowQueries()
	if sq != nil {
		return sq.SetLogFile(filePath)
	}
	return nil
}

// GeneralLog returns the general query logger instance.
func (s *Server) GeneralLog() *GeneralLogger {
	return s.coordinator.GeneralLog()
}

// SetGeneralLogEnabled toggles general query logging.
func (s *Server) SetGeneralLogEnabled(enabled bool) {
	gl := s.coordinator.GeneralLog()
	if gl != nil {
		gl.SetEnabled(enabled)
	}
}

// SetGeneralLogFile configures disk file output for the general query log.
func (s *Server) SetGeneralLogFile(filePath string) error {
	gl := s.coordinator.GeneralLog()
	if gl != nil {
		return gl.SetLogFile(filePath)
	}
	return nil
}

// Close gracefully flushes and closes server log writers, background workers, and session pools.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		if s.crons != nil {
			s.crons.Stop()
		}
		if s.outboxDispatcher != nil {
			s.outboxDispatcher.Stop()
		}
		if s.cdcStreamer != nil {
			s.cdcStreamer.Close()
		}
		if s.replication != nil {
			if err := s.replication.Close(); err != nil {
				log.Printf("[api] replication close error: %v", err)
			}
		}
		if s.webhooks != nil {
			if err := s.webhooks.Close(); err != nil {
				log.Printf("[api] webhooks close error: %v", err)
			}
		}
		if s.broker != nil {
			s.broker.Close()
		}
		if s.coordinator != nil {
			s.closeErr = s.coordinator.Close()
		}
	})
	return s.closeErr
}

// ExecuteSQL parses and runs one or more SQL statements on the default session.
func (s *Server) ExecuteSQL(query string) (*QueryResult, error) {
	return s.coordinator.ExecuteSQL(query)
}

// ExecuteSessionSQL runs one or more SQL statements within an existing or new session.
func (s *Server) ExecuteSessionSQL(sessionID string, query string) (*QueryResult, error) {
	return s.coordinator.ExecuteSessionSQL(sessionID, query)
}

// ExecuteSessionSQLContext runs SQL statements within a specific client session and cancellation context.
func (s *Server) ExecuteSessionSQLContext(ctx context.Context, sessionID string, query string) (*QueryResult, error) {
	return s.coordinator.ExecuteSessionSQLContext(ctx, sessionID, query)
}

// ExecutePointLookup executes a direct primary key point lookup bypassing Volcano CBO,
// planner AST allocation, and iterator state machines.
func (s *Server) ExecutePointLookup(sessID string, tableName string, pkVal storage.Value, projections []string) (*QueryResult, error) {
	return s.coordinator.ExecutePointLookup(sessID, tableName, pkVal, projections)
}

// PrepareSelectPlan analyzes and plans a read-only SELECT query once for reuse across prepared executions.
func (s *Server) PrepareSelectPlan(rawQuery string) (*engine.PreparedSelectPlan, error) {
	return s.coordinator.PrepareSelectPlan(rawQuery)
}

// ExecutePreparedSelectPlan executes a pre-planned SELECT using bound parameter values.
func (s *Server) ExecutePreparedSelectPlan(sessID string, prep *engine.PreparedSelectPlan, paramNames []string, paramVals []storage.Value, paramStrs []string) (*QueryResult, error) {
	return s.coordinator.ExecutePreparedSelectPlan(sessID, prep, paramNames, paramVals, paramStrs)
}

// PrepareDMLPlan analyzes and pre-parses a single-table DML query for reuse across prepared executions.
func (s *Server) PrepareDMLPlan(rawQuery string) (*engine.PreparedDMLPlan, error) {
	return s.coordinator.PrepareDMLPlan(rawQuery)
}

// ExecutePreparedDMLPlan executes a pre-planned DML statement using bound parameter values.
func (s *Server) ExecutePreparedDMLPlan(sessID string, plan *engine.PreparedDMLPlan, paramVals []storage.Value, paramStrs []string) (*QueryResult, error) {
	return s.coordinator.ExecutePreparedDMLPlan(sessID, plan, paramVals, paramStrs)
}

// PrepareQueryPlan classifies and prepares a query across all canonical fast-path tiers.
func (s *Server) PrepareQueryPlan(rawQuery string) *engine.PreparedPlan {
	return s.coordinator.PrepareQueryPlan(rawQuery)
}

// PrepareQueryPlanForDialect classifies and prepares a query for a specific dialect.
func (s *Server) PrepareQueryPlanForDialect(rawQuery string, dialect engine.Dialect) *engine.PreparedPlan {
	return s.coordinator.PrepareQueryPlanForDialect(rawQuery, dialect)
}

// PrepareQueryPlanForSession classifies and prepares a query scoped to sessID's logical database.
func (s *Server) PrepareQueryPlanForSession(sessID, rawQuery string, dialect engine.Dialect) *engine.PreparedPlan {
	return s.coordinator.PrepareQueryPlanForSession(sessID, rawQuery, dialect)
}

// ExecutePreparedNonVDBEPlan executes PointLookup, SelectPlan, or DMLPlan tiers of a PreparedPlan.
func (s *Server) ExecutePreparedNonVDBEPlan(sessID string, plan *engine.PreparedPlan, paramNames []string, paramVals []storage.Value, paramStrs []string) (*QueryResult, bool, error) {
	return s.coordinator.ExecutePreparedNonVDBEPlan(sessID, plan, paramNames, paramVals, paramStrs)
}

// BeginSessionTx starts an interactive transaction on the specified session directly without query parsing overhead.
func (s *Server) BeginSessionTx(sessionID string, opts storage.TxOptions) error {
	return s.coordinator.BeginSessionTx(sessionID, opts)
}

// CommitSessionTx commits the active transaction on the specified session directly.
func (s *Server) CommitSessionTx(sessionID string) error {
	return s.coordinator.CommitSessionTx(sessionID)
}

// RollbackSessionTx rolls back the active transaction on the specified session directly.
func (s *Server) RollbackSessionTx(sessionID string) error {
	return s.coordinator.RollbackSessionTx(sessionID)
}

// GetOrCreateSession returns or registers a persistent client session.
func (s *Server) GetOrCreateSession(id string) (*ClientSession, error) {
	return s.coordinator.GetOrCreateSession(id)
}

// CloseSession gracefully closes and unregisters a client session.
func (s *Server) CloseSession(id string) {
	s.coordinator.CloseSession(id)
}

// ResetSession restores a persistent client session to a clean, isolated initial state for connection pooling reuse.
func (s *Server) ResetSession(id string, resetTx bool) error {
	return s.coordinator.ResetSession(id, resetTx)
}

// ResetSessionWithOptions restores a persistent client session to a clean state according to the given options.
func (s *Server) ResetSessionWithOptions(id string, opts engine.SessionResetOptions) error {
	return s.coordinator.ResetSessionWithOptions(id, opts)
}

// DiscardSessionTempTables drops all session-local temporary and ephemeral tables without altering other session state.
func (s *Server) DiscardSessionTempTables(id string) error {
	return s.coordinator.DiscardSessionTempTables(id)
}

// GetSession returns the active ClientSession by ID, or nil if not found.
func (s *Server) GetSession(id string) *ClientSession {
	return s.coordinator.GetSession(id)
}

// GetTableForSession resolves rawIdent in the session's logical database context.
func (s *Server) GetTableForSession(sessID, rawIdent string) (*storage.TableSchema, error) {
	return s.coordinator.GetTableForSession(sessID, rawIdent)
}

// GetSessionTxStatus returns PostgreSQL transaction status byte:
// 'I' = Idle, 'T' = In active transaction block, 'E' = In failed transaction block
func (s *Server) GetSessionTxStatus(id string) byte {
	return s.coordinator.GetSessionTxStatus(id)
}

// SetSessionUser updates the active user principal on an interactive session.
func (s *Server) SetSessionUser(id, user string) {
	s.coordinator.SetSessionUser(id, user)
}

// SetSessionDialect explicitly sets the SQL dialect family for an interactive session.
func (s *Server) SetSessionDialect(id string, dialect engine.Dialect) {
	s.coordinator.SetSessionDialect(id, dialect)
}

// CancelSessionQuery triggers cooperative cancellation for the currently active statement on sessionID.
func (s *Server) CancelSessionQuery(sessionID string) bool {
	return s.coordinator.CancelSessionQuery(sessionID)
}

// CancelQueryBySPID cancels the active query executing on the connection identified by spid.
func (s *Server) CancelQueryBySPID(spid int) bool {
	return s.coordinator.CancelQueryBySPID(spid)
}

// GetActiveQueries returns a snapshot list of all currently executing queries across all sessions.
func (s *Server) GetActiveQueries() []ActiveQueryInfo {
	return s.coordinator.GetActiveQueries()
}

// AllocTableIdentity atomically allocates a contiguous range of count IDs for tableName.
func (s *Server) AllocTableIdentity(tableName string, count int64, initFn func() int64) int64 {
	if s.coordinator != nil {
		return s.coordinator.AllocTableIdentity(tableName, count, initFn)
	}
	return 1
}

// AllocTableIdentityWithStep atomically allocates a contiguous range of count IDs for tableName with custom seed and step.
func (s *Server) AllocTableIdentityWithStep(tableName string, count int64, seed int64, step int64, initFn func() (int64, bool)) int64 {
	if s.coordinator != nil {
		return s.coordinator.AllocTableIdentityWithStep(tableName, count, seed, step, initFn)
	}
	return seed
}

// SetTableLastIdentity records or ratchets the identity value generated for a table.
func (s *Server) SetTableLastIdentity(tableName string, id int64) {
	if s.coordinator != nil {
		s.coordinator.SetTableLastIdentity(tableName, id)
	}
}

// GetTableLastIdentity retrieves the most recent identity value generated for a table.
func (s *Server) GetTableLastIdentity(tableName string) (int64, bool) {
	if s.coordinator != nil {
		return s.coordinator.GetTableLastIdentity(tableName)
	}
	return 0, false
}

// SchemaVersion returns the monotonic schema modification counter.
func (s *Server) SchemaVersion() uint64 {
	if s.coordinator != nil {
		return s.coordinator.SchemaVersion()
	}
	return 0
}

// ValidatePreparedStatementSchema validates that relations and columns in a prepared query still exist in the catalog.
func (s *Server) ValidatePreparedStatementSchema(query string) error {
	if s.coordinator != nil {
		return s.coordinator.ValidatePreparedStatementSchema(query)
	}
	return nil
}

// ValidatePreparedStatementSchemaForDialect validates a prepared query under the specified SQL dialect.
func (s *Server) ValidatePreparedStatementSchemaForDialect(query string, dialect engine.Dialect) error {
	if s.coordinator != nil {
		return s.coordinator.ValidatePreparedStatementSchemaForDialect(query, dialect)
	}
	return nil
}

// ValidatePreparedStatementSchemaForSession validates a prepared query scoped to sessID's active logical database.
func (s *Server) ValidatePreparedStatementSchemaForSession(sessID, query string, dialect engine.Dialect) error {
	if s.coordinator != nil {
		return s.coordinator.ValidatePreparedStatementSchemaForSession(sessID, query, dialect)
	}
	return nil
}

// SetAppHandler configures a custom HTTP handler for hosting SPA or static assets.
func (s *Server) SetAppHandler(h http.Handler) {
	s.appHandler = h
}

// SetAppPath binds an SPA or static assets directory/file path to the server.
func (s *Server) SetAppPath(appPath string) error {
	if strings.TrimSpace(appPath) == "" {
		s.appHandler = nil
		return nil
	}
	h, err := BindAppHandler(appPath)
	if err != nil {
		return err
	}
	s.appHandler = h
	return nil
}

// AppHandler returns the configured SPA/static handler if any.
func (s *Server) AppHandler() http.Handler {
	return s.appHandler
}

// Handler returns the HTTP handler wrapped with request logging, CORS, security headers, and gzip compression middlewares.
func (s *Server) Handler() http.Handler {
	return requestLoggingMiddleware(s.requestLogger, gzipMiddleware(corsAndSecurityMiddleware(s.mux)))
}

// ServeHTTP implements http.Handler for direct HTTP serving.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.Handler().ServeHTTP(w, r)
}

func (s *Server) routes() {
	// Dashboard, Web Studio & SPA Host Routing
	s.mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if s.appHandler != nil {
			s.appHandler.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/" {
			if s.noStudio {
				http.NotFound(w, r)
				return
			}
			http.Redirect(w, r, "/_/", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	})

	s.mux.HandleFunc("GET /_/", func(w http.ResponseWriter, r *http.Request) {
		if s.noStudio {
			http.NotFound(w, r)
			return
		}
		html, err := ui.IndexHTML()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Expires", "0")
		_, _ = w.Write(html)
	})

	// API Health
	s.mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		engineType := "In-Memory OCC"
		if s.engine != nil {
			engineType = s.engine.Type()
		}
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "ok",
			"version": config.Version,
			"engine":  engineType,
		})
	})

	// Connection Pool & Worker Metrics (Built-in Connection Pooler)
	s.mux.HandleFunc("GET /api/pool/stats", func(w http.ResponseWriter, r *http.Request) {
		if pool := s.Pool(); pool != nil {
			writeJSON(w, http.StatusOK, pool.Stats())

		} else {
			writeJSON(w, http.StatusOK, map[string]string{"status": "pool_disabled"})
		}
	})

	// Realtime SSE Change Stream (PocketBase-style Live Event Stream)
	s.mux.HandleFunc("GET /api/realtime", s.wrapStreamAuth(s.handleRealtimeStream))

	// CDC (Change Data Capture) Stream (NDJSON / SSE for DuckDB, Kafka, and analytical ingestion)
	s.mux.HandleFunc("GET /api/cdc/stream", s.wrapStreamAuth(s.handleCDCStream))
	s.mux.HandleFunc("GET /api/cdc/outbox/status", s.wrapSuperuser(s.handleOutboxStatus))

	// Auth Endpoints (PocketBase compatible)
	s.mux.HandleFunc("POST /api/auth/login", s.handleAuthLogin)
	s.mux.HandleFunc("GET /api/auth/me", s.handleAuthMe)
	s.mux.HandleFunc("POST /api/auth/refresh", s.handleAuthRefresh)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleAuthLogout)

	// API Keys Management Endpoints (Superuser only)
	s.mux.HandleFunc("GET /api/keys", s.wrapSuperuser(s.handleListAPIKeys))
	s.mux.HandleFunc("POST /api/keys", s.wrapSuperuser(s.handleCreateAPIKey))
	s.mux.HandleFunc("DELETE /api/keys/{id}", s.wrapSuperuser(s.handleRevokeAPIKey))

	// Runtime Configuration Control (GET: Public read-only, POST: Superuser required)
	s.mux.HandleFunc("GET /api/config", s.handleGetConfig)
	s.mux.HandleFunc("POST /api/config", s.wrapSuperuser(s.handleSetConfig))

	// Seed Sample Data
	s.mux.HandleFunc("POST /api/seed", s.wrapAuth(s.handleSeed, true, ""))

	// SQL Query Execution API
	s.mux.HandleFunc("POST /api/sql", s.wrapAuth(s.handleExecuteSQL, true, ""))
	s.mux.HandleFunc("POST /api/query/cancel", s.wrapSuperuser(s.handleQueryCancel))
	s.mux.HandleFunc("POST /api/session/reset", s.wrapSuperuser(s.handleSessionReset))
	s.mux.HandleFunc("GET /api/queries/active", s.wrapSuperuser(s.handleListActiveQueries))
	s.mux.HandleFunc("GET /api/overview", s.wrapAuth(s.handleOverviewStats, false, ""))

	// Prometheus Metrics & OpenTelemetry Observability API
	s.mux.HandleFunc("GET /metrics", s.handleMetrics)
	s.mux.HandleFunc("GET /v1/metrics", s.handleOpenTelemetryMetrics)
	s.mux.HandleFunc("GET /api/v1/metrics", s.handleOpenTelemetryMetrics)

	// Slow Queries Management API
	s.mux.HandleFunc("GET /api/slow-queries", s.wrapSuperuser(s.handleGetSlowQueries))
	s.mux.HandleFunc("POST /api/slow-queries/threshold", s.wrapSuperuser(s.handleSetSlowQueryThreshold))
	s.mux.HandleFunc("POST /api/slow-queries/logfile", s.wrapSuperuser(s.handleSetSlowQueryLogFile))
	s.mux.HandleFunc("DELETE /api/slow-queries", s.wrapSuperuser(s.handleClearSlowQueries))

	// Performance & Index Advisor Wizard API
	s.mux.HandleFunc("GET /api/admin/perf-wizard", s.wrapSuperuser(s.handleGetPerfWizard))
	s.mux.HandleFunc("POST /api/admin/perf-wizard/apply-index", s.wrapSuperuser(s.handleApplyPerfWizardIndex))
	s.mux.HandleFunc("POST /api/admin/perf-wizard/reset", s.wrapSuperuser(s.handleResetPerfWizard))

	// General Queries Log API
	s.mux.HandleFunc("GET /api/general-queries", s.wrapSuperuser(s.handleGetGeneralQueries))
	s.mux.HandleFunc("POST /api/general-queries/toggle", s.wrapSuperuser(s.handleToggleGeneralLog))
	s.mux.HandleFunc("POST /api/general-queries/logfile", s.wrapSuperuser(s.handleSetGeneralLogFile))
	s.mux.HandleFunc("DELETE /api/general-queries", s.wrapSuperuser(s.handleClearGeneralQueries))

	// Tables API (PocketBase-style Collections & Records CRUD)
	s.mux.HandleFunc("GET /api/tables", s.wrapAuth(s.handleListTables, false, ""))
	s.mux.HandleFunc("POST /api/tables", s.wrapSuperuser(s.handleCreateTable))
	s.mux.HandleFunc("DELETE /api/tables/{name}", s.wrapSuperuser(s.handleDropTable))
	s.mux.HandleFunc("GET /api/tables/{name}/schema", s.wrapTableAuth(s.handleGetTableSchema, false))
	s.mux.HandleFunc("GET /api/tables/{name}/records", s.wrapTableAuth(s.handleGetRecords, false))
	s.mux.HandleFunc("GET /api/tables/{name}/records/{pk}", s.wrapTableAuth(s.handleGetSingleRecord, false))
	s.mux.HandleFunc("POST /api/tables/{name}/records", s.wrapTableAuth(s.handleCreateRecord, true))
	s.mux.HandleFunc("PATCH /api/tables/{name}/records/{pk}", s.wrapTableAuth(s.handleUpdateRecord, true))
	s.mux.HandleFunc("PUT /api/tables/{name}/records/{pk}", s.wrapTableAuth(s.handleUpdateRecord, true))
	s.mux.HandleFunc("DELETE /api/tables/{name}/records/{pk}", s.wrapTableAuth(s.handleDeleteRecord, true))
	s.mux.HandleFunc("GET /api/tables/{name}/export", s.wrapTableAuth(s.handleExportTable, false))
	s.mux.HandleFunc("POST /api/tables/{name}/import", s.wrapTableAuth(s.handleImportTable, true))

	// Stored Procedures API
	s.mux.HandleFunc("GET /api/procs", s.wrapAuth(s.handleListProcs, false, ""))
	s.mux.HandleFunc("POST /api/procs", s.wrapAuth(s.handleRegisterProc, true, ""))
	s.mux.HandleFunc("POST /api/procs/{name}/exec", s.wrapAuth(s.handleExecProc, true, ""))

	// Online Snapshot Hot Backup & Restore API
	s.mux.HandleFunc("GET /api/schema", s.wrapSuperuser(s.handleDumpSchema))
	s.mux.HandleFunc("POST /api/backup", s.wrapSuperuser(s.handleBackup))
	s.mux.HandleFunc("GET /api/backup", s.wrapSuperuser(s.handleBackup))
	s.mux.HandleFunc("POST /api/restore", s.wrapSuperuser(s.handleRestore))

	// Webhooks Management & Notification Dispatch API
	s.mux.HandleFunc("GET /api/webhooks", s.wrapSuperuser(s.handleListWebhooks))
	s.mux.HandleFunc("POST /api/webhooks", s.wrapSuperuser(s.handleCreateWebhook))
	s.mux.HandleFunc("GET /api/webhooks/deliveries", s.wrapSuperuser(s.handleListWebhookDeliveries))
	s.mux.HandleFunc("DELETE /api/webhooks/deliveries", s.wrapSuperuser(s.handleClearWebhookDeliveries))
	s.mux.HandleFunc("GET /api/webhooks/{id}", s.wrapSuperuser(s.handleGetWebhook))
	s.mux.HandleFunc("PATCH /api/webhooks/{id}", s.wrapSuperuser(s.handleUpdateWebhook))
	s.mux.HandleFunc("PUT /api/webhooks/{id}", s.wrapSuperuser(s.handleUpdateWebhook))
	s.mux.HandleFunc("DELETE /api/webhooks/{id}", s.wrapSuperuser(s.handleDeleteWebhook))
	s.mux.HandleFunc("POST /api/webhooks/{id}/test", s.wrapSuperuser(s.handleTestWebhook))

	// Row-Level Security (RLS) Rules Management API
	s.mux.HandleFunc("GET /api/tables/{name}/rules", s.wrapTableAuth(s.handleGetTableRules, false))
	s.mux.HandleFunc("PUT /api/tables/{name}/rules", s.wrapSuperuser(s.handleSetTableRules))
	s.mux.HandleFunc("DELETE /api/tables/{name}/rules", s.wrapSuperuser(s.handleDeleteTableRules))

	// Cron Jobs Recurring Scheduler API
	s.mux.HandleFunc("GET /api/crons", s.wrapSuperuser(s.handleListCrons))
	s.mux.HandleFunc("POST /api/crons", s.wrapSuperuser(s.handleCreateCron))
	s.mux.HandleFunc("PUT /api/crons/{id}", s.wrapSuperuser(s.handleUpdateCron))
	s.mux.HandleFunc("DELETE /api/crons/{id}", s.wrapSuperuser(s.handleDeleteCron))
	s.mux.HandleFunc("POST /api/crons/{id}/run", s.wrapSuperuser(s.handleRunCronNow))

	// Mailer & SMTP Settings API
	s.mux.HandleFunc("GET /api/settings/mail", s.wrapSuperuser(s.handleGetMailSettings))
	s.mux.HandleFunc("PUT /api/settings/mail", s.wrapSuperuser(s.handleUpdateMailSettings))
	s.mux.HandleFunc("POST /api/settings/mail/test", s.wrapSuperuser(s.handleTestMail))
	s.mux.HandleFunc("GET /api/mail/logs", s.wrapSuperuser(s.handleGetMailLogs))
	s.mux.HandleFunc("DELETE /api/mail/logs", s.wrapSuperuser(s.handleDeleteMailLogs))
	s.mux.HandleFunc("GET /api/dbmail/items", s.wrapSuperuser(s.handleGetDatabaseMailItems))
	s.mux.HandleFunc("GET /api/dbmail/logs", s.wrapSuperuser(s.handleGetDatabaseMailLogs))

	// HTTP API Request Activity Logs
	s.mux.HandleFunc("GET /api/logs/requests", s.wrapSuperuser(s.handleGetRequestLogs))
	s.mux.HandleFunc("DELETE /api/logs/requests", s.wrapSuperuser(s.handleClearRequestLogs))

	// Official Client SDK Static Distribution
	s.mux.HandleFunc("GET /sdk", s.handleServeSDKIndex)
	s.mux.HandleFunc("GET /sdk/", s.handleServeSDKIndex)
	s.mux.HandleFunc("GET /sdk/lionsql.js", s.handleServeSDKJS)
	s.mux.HandleFunc("GET /sdk/lionsql.d.ts", s.handleServeSDKDTS)
}

func (s *Server) wrapSuperuser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.enableAuth {
			next(w, r)
			return
		}
		authHeader := r.Header.Get("Authorization")
		if authHeader == "" {
			if qToken := r.URL.Query().Get("token"); qToken != "" {
				authHeader = "Bearer " + qToken
			}
		}
		if !strings.HasPrefix(authHeader, "Bearer ") {
			writeError(w, http.StatusUnauthorized, fmt.Errorf("superuser authorization required"))
			return
		}
		token := strings.TrimPrefix(authHeader, "Bearer ")
		_, err := s.auth.ValidateToken(token)
		if err != nil {
			writeError(w, http.StatusUnauthorized, fmt.Errorf("unauthorized: %w", err))
			return
		}
		next(w, r)
	}
}

func (s *Server) wrapTableAuth(next http.HandlerFunc, isWrite bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tableName := getTableName(r)
		s.wrapAuth(next, isWrite, tableName)(w, r)
	}
}

// extractRequestCredentials extracts API key and Bearer token with a single unified precedence rule.
func extractRequestCredentials(r *http.Request) (apiKey string, bearerToken string) {
	apiKey = r.Header.Get("X-API-Key")
	if apiKey == "" {
		apiKey = r.URL.Query().Get("api_key")
	}
	authHeader := r.Header.Get("Authorization")
	if apiKey == "" && strings.HasPrefix(authHeader, "ApiKey ") {
		apiKey = strings.TrimPrefix(authHeader, "ApiKey ")
	}
	if strings.HasPrefix(authHeader, "Bearer ") {
		bearerToken = strings.TrimPrefix(authHeader, "Bearer ")
	} else if qToken := r.URL.Query().Get("token"); qToken != "" {
		bearerToken = qToken
	}
	return apiKey, bearerToken
}

// resolveRequestPrincipal resolves the active caller using the exact same precedence as wrapAuth
// (API key first, then Bearer JWT) so middleware authorization and RLS context never diverge.
func (s *Server) resolveRequestPrincipal(r *http.Request) *AuthContext {
	authCtx := &AuthContext{Custom: make(map[string]string)}
	apiKey, bearerToken := extractRequestCredentials(r)
	if apiKey != "" {
		if keyObj, err := s.auth.ValidateAPIKey(apiKey); err == nil && keyObj != nil {
			authCtx.ID = keyObj.ID
			authCtx.Role = string(keyObj.Role)
			if keyObj.Role == auth.RoleAdmin {
				authCtx.IsSuperuser = true
			}
		}
		return authCtx
	}
	if bearerToken != "" {
		if claims, err := s.auth.ValidateToken(bearerToken); err == nil && claims != nil {
			authCtx.ID = claims.ID
			authCtx.Email = claims.Email
			authCtx.Role = "admin"
			authCtx.IsSuperuser = true
		}
	}
	return authCtx
}

// streamAuthRechecker returns a closure that re-validates the caller's live JWT or API key
// on long-lived SSE/CDC streams to cut off expired, logged-out, or revoked credentials.
func (s *Server) streamAuthRechecker(r *http.Request) func() bool {
	if !s.enableAuth || s.auth == nil {
		return nil
	}
	apiKey, bearerToken := extractRequestCredentials(r)
	if apiKey != "" {
		return func() bool {
			keyObj, err := s.auth.ValidateAPIKey(apiKey)
			return err == nil && keyObj != nil
		}
	}
	if bearerToken != "" {
		return func() bool {
			claims, err := s.auth.ValidateToken(bearerToken)
			return err == nil && claims != nil
		}
	}
	return func() bool { return false }
}

func (s *Server) wrapStreamAuth(next http.HandlerFunc) http.HandlerFunc {
	return s.wrapAuth(func(w http.ResponseWriter, r *http.Request) {
		if s.enableAuth {
			apiKey, _ := extractRequestCredentials(r)
			if apiKey != "" {
				if keyObj, err := s.auth.ValidateAPIKey(apiKey); err == nil && keyObj != nil && len(keyObj.AllowedTables) > 0 {
					writeError(w, http.StatusForbidden, fmt.Errorf("table-restricted API key cannot subscribe to global change streams"))
					return
				}
			}
		}
		next(w, r)
	}, false, "")
}

func (s *Server) wrapAuth(next http.HandlerFunc, isWrite bool, tableName string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.enableAuth {
			next(w, r)
			return
		}

		apiKey, bearerToken := extractRequestCredentials(r)

		if apiKey != "" {
			keyObj, err := s.auth.ValidateAPIKey(apiKey)
			if err != nil {
				writeError(w, http.StatusUnauthorized, fmt.Errorf("invalid api key: %w", err))
				return
			}
			if tableName != "" {
				if err := keyObj.CheckTableAccess(tableName, isWrite); err != nil {
					writeError(w, http.StatusForbidden, err)
					return
				}
			} else if isWrite {
				if keyObj.Role != auth.RoleAdmin || len(keyObj.AllowedTables) > 0 {
					writeError(w, http.StatusForbidden, fmt.Errorf("admin unrestricted API key required for this operation"))
					return
				}
			}
			next(w, r)
			return
		}

		// 2. Check Bearer JWT token (Superuser)
		if bearerToken == "" {
			writeError(w, http.StatusUnauthorized, fmt.Errorf("missing or invalid authorization header (expected Bearer <token> or X-API-Key)"))
			return
		}
		_, err := s.auth.ValidateToken(bearerToken)
		if err != nil {
			writeError(w, http.StatusUnauthorized, fmt.Errorf("unauthorized: %w", err))
			return
		}
		next(w, r)
	}
}
