package wire

import (
	"bufio"
	"bytes"
	"container/list"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"lionsql/pkg/auth"
	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/proc/runtime"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

var pgParamMapPool = sync.Pool{
	New: func() any {
		return make(map[string]any, 32)
	},
}

func getParamMap() map[string]any {
	return pgParamMapPool.Get().(map[string]any)
}

func putParamMap(m map[string]any) {
	if m == nil {
		return
	}
	clear(m)
	pgParamMapPool.Put(m)
}

type pgActiveConn struct {
	sessID    string
	secretKey uint32
}

const (
	MaxPGStartupSize  = 64 * 1024            // 64 KB (Startup parameter upper bound)
	MaxPGPasswordSize = 8 * 1024             // 8 KB (Password message upper bound)
	MaxPGMessageSize  = 64 * 1024 * 1024     // 64 MB (General query/bind/copy payload upper bound)
)

var bufioWriterPool = sync.Pool{
	New: func() any {
		return bufio.NewWriterSize(nil, 32768)
	},
}

func getBufioWriter(w io.Writer) *bufio.Writer {
	bw := bufioWriterPool.Get().(*bufio.Writer)
	bw.Reset(w)
	return bw
}

func putBufioWriter(bw *bufio.Writer) {
	bw.Reset(nil)
	bufioWriterPool.Put(bw)
}

var select1SimpleQueryResponse = func() []byte {
	var buf bytes.Buffer
	cols := []ColumnMeta{{Name: "?column?", DataType: 23}}
	_ = WriteRowDescription(&buf, cols)
	_ = WriteDataRow(&buf, []string{"1"})
	_ = WriteCommandComplete(&buf, "SELECT 1")
	return buf.Bytes()
}()

func isSelectOne(upper string) bool {
	fields := strings.Fields(upper)
	return len(fields) == 2 && fields[0] == "SELECT" && fields[1] == "1"
}

// Server implements a PostgreSQL Wire Protocol v3 listener.
type Server struct {
	addr        string
	listener    net.Listener
	engine      storage.Engine
	catalog     *catalog.Catalog
	coordinator engine.SQLCoordinator
	planCache   *proc.PlanCache
	byteCache   *runtime.PlanCache
	executor    *runtime.Executor
	connCounter uint64
	activeConns map[uint32]*pgActiveConn
	tlsConfig   *tls.Config
	requireSSL  bool
	devMode     bool
	mu          sync.Mutex
	closed                bool
	maxConnections       int
	clientConns           map[net.Conn]struct{}
	maxPreparedPerSession int
	wg                    sync.WaitGroup
}

// NewServer creates a new PostgreSQL wire protocol server.
func NewServer(addr string, cat *catalog.Catalog, eng storage.Engine) *Server {
	return NewServerWithCache(addr, cat, eng, runtime.NewPlanCache())
}

// NewServerWithCache creates a new PostgreSQL wire protocol server with an existing bytecode PlanCache.
func NewServerWithCache(addr string, cat *catalog.Catalog, eng storage.Engine, cache *runtime.PlanCache) *Server {
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	executor := coord.Executor()
	if cache != nil && cache != coord.BytecodePlanCache() {
		executor = runtime.NewExecutor(cache)
		if eng != nil {
			executor.SetTableGetter(eng.GetTable)
		}
		if qe := coord.Executor(); qe != nil {
			executor.SetQueryExecutor(qe.GetQueryExecutor())
		}
		executor.SetIdentityProvider(coord)
	} else {
		cache = coord.BytecodePlanCache()
	}
	return &Server{
		addr:        addr,
		catalog:     cat,
		engine:      eng,
		coordinator: coord,
		planCache:   proc.NewPlanCache(),
		byteCache:   cache,
		executor:    executor,
		activeConns: make(map[uint32]*pgActiveConn),
	}
}

// NewServerWithCoordinator creates a PostgreSQL wire protocol server with an explicit SQLCoordinator.
func NewServerWithCoordinator(addr string, cat *catalog.Catalog, eng storage.Engine, cache *runtime.PlanCache, coord engine.SQLCoordinator) *Server {
	if cache == nil && coord != nil {
		if c, ok := coord.(*engine.Coordinator); ok && c != nil {
			cache = c.BytecodePlanCache()
		} else if srv, ok := coord.(interface{ Coordinator() *engine.Coordinator }); ok && srv != nil && srv.Coordinator() != nil {
			cache = srv.Coordinator().BytecodePlanCache()
		}
	}
	s := NewServerWithCache(addr, cat, eng, cache)
	if coord != nil {
		s.coordinator = coord
		s.syncCoordinatorCaches(coord)
	}
	return s
}

// SetCoordinator configures or overrides the SQL coordinator for query execution.
func (s *Server) SetCoordinator(coord engine.SQLCoordinator) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.coordinator = coord
	s.syncCoordinatorCaches(coord)
	if coord != nil && s.executor != nil {
		if ip, ok := coord.(runtime.IdentityProvider); ok {
			s.executor.SetIdentityProvider(ip)
		}
	}
}

func (s *Server) syncCoordinatorCaches(coord engine.SQLCoordinator) {
	if coord == nil {
		return
	}
	var c *engine.Coordinator
	if direct, ok := coord.(*engine.Coordinator); ok && direct != nil {
		c = direct
	} else if srv, ok := coord.(interface{ Coordinator() *engine.Coordinator }); ok && srv != nil {
		c = srv.Coordinator()
	}
	if c == nil {
		return
	}
	if byteCache := c.BytecodePlanCache(); byteCache != nil {
		s.byteCache = byteCache
	}
	if exec := c.Executor(); exec != nil {
		s.executor = exec
	}
	if astCache := c.PlanCache(); astCache != nil {
		s.planCache = astCache
	}
}

// SchemaVersion returns the monotonic schema modification counter.
func (s *Server) SchemaVersion() uint64 {
	s.mu.Lock()
	coord := s.coordinator
	s.mu.Unlock()
	if coord != nil {
		return coord.SchemaVersion()
	}
	return 0
}

// SetBytecodePlanCache sets or replaces the bytecode plan cache and updates the executor.
func (s *Server) SetBytecodePlanCache(cache *runtime.PlanCache) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cache == nil {
		cache = runtime.NewPlanCache()
	}
	s.byteCache = cache
	s.executor = runtime.NewExecutor(cache)
	if s.engine != nil {
		s.executor.SetTableGetter(s.engine.GetTable)
	}
	if s.coordinator != nil {
		if ip, ok := s.coordinator.(runtime.IdentityProvider); ok {
			s.executor.SetIdentityProvider(ip)
		}
	}
}

// BytecodePlanCache returns the active bytecode plan cache.
func (s *Server) BytecodePlanCache() *runtime.PlanCache {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byteCache != nil {
		return s.byteCache
	}
	if s.executor != nil {
		return s.executor.Cache()
	}
	return nil
}

// SetTLSConfig sets the TLS configuration for encrypted SSL connections.
func (s *Server) SetTLSConfig(cfg *tls.Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tlsConfig = cfg
}

// SetRequireSSL specifies whether plaintext connections should be rejected when SSL is enabled.
func (s *Server) SetRequireSSL(require bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requireSSL = require
}

// SetMaxPreparedPerSession configures the per-session LRU prepared statement cache capacity.
func (s *Server) SetMaxPreparedPerSession(max int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.maxPreparedPerSession = max
}

func (s *Server) getMaxPreparedPerSession() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.maxPreparedPerSession <= 0 {
		return DefaultMaxPreparedPerSession
	}
	return s.maxPreparedPerSession
}

// SetMaxConnections sets the maximum concurrent client connections limit.
func (s *Server) SetMaxConnections(max int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.maxConnections = max
}

func (s *Server) getMaxConnections() int {
	s.mu.Lock()
	explicit := s.maxConnections
	s.mu.Unlock()
	if explicit > 0 {
		return explicit
	}
	if s.coordinator != nil {
		return s.coordinator.MaxConnections()
	}
	return 200
}

// SetDevMode enables or disables developer debug logging for wire queries and parameters.
func (s *Server) SetDevMode(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.devMode = enabled
}

// DevMode reports whether developer debug logging is active.
func (s *Server) DevMode() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.devMode
}

// TLSConfig returns the current TLS configuration.
func (s *Server) TLSConfig() *tls.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tlsConfig
}

// Start begins listening on the configured TCP address.
func (s *Server) Start() error {
	l, err := net.Listen("tcp", s.addr)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = l.Close()
		return net.ErrClosed
	}
	s.listener = l
	s.mu.Unlock()

	s.wg.Add(1)
	go s.acceptLoop()
	return nil
}

// Addr returns the listener's network address.
func (s *Server) Addr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener != nil {
		return s.listener.Addr()
	}
	return nil
}

// Close gracefully terminates the listener and active connections within a 1-second bounded timeout.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	var err error
	if s.listener != nil {
		err = s.listener.Close()
	}
	for c := range s.clientConns {
		_ = c.Close()
	}
	s.mu.Unlock()

	waitCh := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(waitCh)
	}()

	select {
	case <-waitCh:
	case <-time.After(1 * time.Second):
	}

	return err
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			s.mu.Lock()
			isClosed := s.closed
			s.mu.Unlock()
			if isClosed {
				return
			}
			continue
		}
		if tcpConn, ok := conn.(*net.TCPConn); ok {
			_ = tcpConn.SetNoDelay(true)
			_ = tcpConn.SetKeepAlive(true)
			_ = tcpConn.SetKeepAlivePeriod(30 * time.Second)
		}

		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = conn.Close()
			return
		}
		maxConns := s.maxConnections
		if maxConns <= 0 && s.coordinator != nil {
			maxConns = s.coordinator.MaxConnections()
		}
		if maxConns <= 0 {
			maxConns = 200
		}
		if len(s.clientConns) >= maxConns {
			s.mu.Unlock()
			_ = WriteErrorWithCode(conn, "FATAL: sorry, too many clients already", "53300")
			_ = conn.Close()
			continue
		}
		if s.clientConns == nil {
			s.clientConns = make(map[net.Conn]struct{})
		}
		s.clientConns[conn] = struct{}{}
		s.mu.Unlock()

		s.wg.Add(1)
		go func(c net.Conn) {
			defer func() {
				s.mu.Lock()
				delete(s.clientConns, c)
				s.mu.Unlock()
				s.wg.Done()
			}()
			s.handleConnection(c)
		}(conn)
	}
}

type PreparedStatement struct {
	Name           string
	Query          string
	ParamTypes     []int32
	Program        *proc.Program
	ProcParamNames []string
	ProcParamSlots []int32
	Plan           *engine.PreparedPlan
	ColumnNames    []string
	ColumnOIDs     []int32
	NoData         bool
	SchemaVersion  uint64
}

type Portal struct {
	Name          string
	Statement     *PreparedStatement
	Params        []string
	ParamValues   []storage.Value
	ResultFormats []int16
	// Stateful execution for server-side portal cursor
	Result   *engine.QueryResult
	Pos      int
	Executed bool
}

// DefaultMaxPreparedPerSession is the maximum number of prepared statements retained per connection session.
const DefaultMaxPreparedPerSession = 1024

// MaxSessionPortals is the maximum number of active portals allowed per connection session ([RULE:BoundedBuffers]).
const MaxSessionPortals = 1024

// HandshakeTimeout defines the maximum duration allowed for client handshake & authentication before aborting Slowloris connections.
const HandshakeTimeout = 10 * time.Second

type pgPreparedEntry struct {
	name string
	stmt *PreparedStatement
}

// PreparedStatementCache implements a thread-safe bounded LRU cache for prepared statements in a PGWire session ([RULE:BoundedBuffers]).
type PreparedStatementCache struct {
	mu       sync.Mutex
	capacity int
	unnamed  *PreparedStatement
	items    map[string]*list.Element
	lruList  *list.List
}

// NewPreparedStatementCache creates a new bounded LRU cache for prepared statements.
func NewPreparedStatementCache(capacity int) *PreparedStatementCache {
	if capacity <= 0 {
		capacity = DefaultMaxPreparedPerSession
	}
	return &PreparedStatementCache{
		capacity: capacity,
		items:    make(map[string]*list.Element),
		lruList:  list.New(),
	}
}

// Put inserts or updates a prepared statement in the cache, evicting the least recently used statement if capacity is reached.
func (c *PreparedStatementCache) Put(name string, stmt *PreparedStatement) {
	if stmt == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if name == "" {
		c.unnamed = stmt
		return
	}

	if elem, exists := c.items[name]; exists {
		elem.Value.(*pgPreparedEntry).stmt = stmt
		c.lruList.MoveToFront(elem)
		return
	}

	if c.capacity > 0 && c.lruList.Len() >= c.capacity {
		back := c.lruList.Back()
		if back != nil {
			c.lruList.Remove(back)
			old := back.Value.(*pgPreparedEntry)
			delete(c.items, old.name)
		}
	}

	elem := c.lruList.PushFront(&pgPreparedEntry{
		name: name,
		stmt: stmt,
	})
	c.items[name] = elem
}

// Get retrieves a prepared statement by name and marks it as most recently used.
func (c *PreparedStatementCache) Get(name string) (*PreparedStatement, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if name == "" {
		if c.unnamed != nil {
			return c.unnamed, true
		}
		return nil, false
	}

	elem, exists := c.items[name]
	if !exists {
		return nil, false
	}
	c.lruList.MoveToFront(elem)
	return elem.Value.(*pgPreparedEntry).stmt, true
}

// Delete removes a prepared statement by name from the cache.
func (c *PreparedStatementCache) Delete(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if name == "" {
		c.unnamed = nil
		return
	}

	if elem, exists := c.items[name]; exists {
		c.lruList.Remove(elem)
		delete(c.items, name)
	}
}

// Clear removes all prepared statements from the cache.
func (c *PreparedStatementCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.unnamed = nil
	c.items = make(map[string]*list.Element)
	c.lruList.Init()
}

// Len returns the current number of cached prepared statements.
func (c *PreparedStatementCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.lruList.Len()
	if c.unnamed != nil {
		n++
	}
	return n
}

// Capacity returns the maximum capacity of the cache.
func (c *PreparedStatementCache) Capacity() int {
	return c.capacity
}

var (
	staticParamP      [64]string
	staticParamAt     [64]string
	staticParamDollar [64]string
)

func init() {
	for i := 0; i < 64; i++ {
		pIdx := i + 1
		staticParamP[i] = fmt.Sprintf("p%d", pIdx)
		staticParamAt[i] = fmt.Sprintf("@p%d", pIdx)
		staticParamDollar[i] = fmt.Sprintf("$%d", pIdx)
	}
}

func getParamNames(pIdx int) (string, string, string) {
	if pIdx >= 1 && pIdx <= 64 {
		return staticParamP[pIdx-1], staticParamAt[pIdx-1], staticParamDollar[pIdx-1]
	}
	return fmt.Sprintf("p%d", pIdx), fmt.Sprintf("@p%d", pIdx), fmt.Sprintf("$%d", pIdx)
}

func (s *Server) handleCancelRequest(conn net.Conn) {
	cancelBuf := make([]byte, 8)
	if _, err := io.ReadFull(conn, cancelBuf); err != nil {
		return
	}
	targetPID := binary.BigEndian.Uint32(cancelBuf[:4])
	targetKey := binary.BigEndian.Uint32(cancelBuf[4:8])

	s.mu.Lock()
	active, exists := s.activeConns[targetPID]
	var targetSessID string
	if exists && active.secretKey == targetKey {
		targetSessID = active.sessID
	}
	s.mu.Unlock()

	if targetSessID != "" {
		s.coordinator.CancelSessionQuery(targetSessID)
	}
}

func (s *Server) handleConnection(conn net.Conn) {
	defer func() { _ = conn.Close() }()

	connID := atomic.AddUint64(&s.connCounter, 1)
	sessID := fmt.Sprintf("pg-%d", connID)
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[pg-wire] recovered panic in handleConnection (%s): %v", sessID, r)
		}
	}()

	// Scope-100: Set finite read deadline on initial handshake to prevent Slowloris connection exhaustion
	_ = conn.SetReadDeadline(time.Now().Add(HandshakeTimeout))

	defer s.coordinator.CloseSession(sessID)

	// 1. Initial Handshake: SSL or GSSENC or Cancel or Startup
	buf := make([]byte, 8)
	if _, err := io.ReadFull(conn, buf); err != nil {
		return
	}

	code := binary.BigEndian.Uint32(buf[4:8])
	if code == 80877102 {
		s.handleCancelRequest(conn)
		return
	}

	// GSSENCRequest: 80877104 -> Reply 'N' (no GSS encryption)
	if code == 80877104 {
		if _, err := conn.Write([]byte{'N'}); err != nil {
			return
		}
		if _, err := io.ReadFull(conn, buf); err != nil {
			return
		}
		code = binary.BigEndian.Uint32(buf[4:8])
		if code == 80877102 {
			s.handleCancelRequest(conn)
			return
		}
	}

	if code == 80877103 {
		s.mu.Lock()
		tlsCfg := s.tlsConfig
		reqSSL := s.requireSSL
		s.mu.Unlock()

		if tlsCfg != nil {
			// Acknowledge SSL upgrade: Reply 'S'
			if _, err := conn.Write([]byte{'S'}); err != nil {
				return
			}
			tlsConn := tls.Server(conn, tlsCfg)
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn = tlsConn
		} else {
			// SSLRequest: Reply 'N' (no SSL)
			if _, err := conn.Write([]byte{'N'}); err != nil {
				return
			}
			if reqSSL {
				return
			}
		}

		// Read actual startup message: 4 bytes length + 4 bytes protocol version
		if _, err := io.ReadFull(conn, buf); err != nil {
			return
		}
		code = binary.BigEndian.Uint32(buf[4:8])
		if code == 80877102 {
			s.handleCancelRequest(conn)
			return
		}
	} else {
		s.mu.Lock()
		reqSSL := s.requireSSL
		s.mu.Unlock()

		if reqSSL {
			_ = WriteError(conn, "SSL is required to connect to this server")
			return
		}
	}

	var startupPayload []byte
	startupLen := binary.BigEndian.Uint32(buf[:4])
	if startupLen < 8 || startupLen > MaxPGStartupSize {
		_ = WriteError(conn, "invalid startup packet length")
		return
	}
	if startupLen > 8 {
		startupPayload = make([]byte, startupLen-8)
		if _, err := io.ReadFull(conn, startupPayload); err != nil {
			return
		}
	}

	startupParams := parseStartupParams(startupPayload)
	username := startupParams["user"]
	if username == "" {
		username = "postgres"
	}

	// 2. Authentication Handshake
	authSvc := s.coordinator.AuthService()
	needsPassword := false
	if authSvc != nil {
		if s.coordinator.IsAuthEnabled() {
			needsPassword = true
		} else if login, err := authSvc.GetLogin(username); err == nil && login != nil && login.PasswordHash != "" {
			needsPassword = true
		}
	}

	if needsPassword {
		// Request cleartext password from client
		if err := WriteAuthCleartextPassword(conn); err != nil {
			return
		}

		// Read client's PasswordMessage: 1 byte msgType ('p') + 4 bytes msgLen + password payload
		pwHeader := make([]byte, 5)
		if _, err := io.ReadFull(conn, pwHeader); err != nil {
			return
		}
		if pwHeader[0] != 'p' {
			_ = WriteErrorWithCode(conn, fmt.Sprintf("expected password response, got %q", string(pwHeader[0])), "08P01")
			return
		}
		pwLen := binary.BigEndian.Uint32(pwHeader[1:5])
		if pwLen < 4 || pwLen > MaxPGPasswordSize {
			_ = WriteErrorWithCode(conn, "password message exceeds maximum length", "54000")
			return
		}
		pwPayload := make([]byte, pwLen-4)
		if _, err := io.ReadFull(conn, pwPayload); err != nil {
			return
		}
		clientPassword := string(bytes.TrimRight(pwPayload, "\x00"))

		// Authenticate login
		if _, err := authSvc.AuthenticateLogin(username, clientPassword); err != nil {
			_ = WriteErrorWithCode(conn, fmt.Sprintf("password authentication failed for user %q", username), "28P01")
			return
		}
	}

	pid := uint32(connID)
	var secretBytes [4]byte
	if _, err := rand.Read(secretBytes[:]); err != nil {
		return
	}
	secretKey := binary.BigEndian.Uint32(secretBytes[:])
	if secretKey == 0 {
		secretKey = 1
	}
	s.mu.Lock()
	s.activeConns[pid] = &pgActiveConn{sessID: sessID, secretKey: secretKey}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.activeConns, pid)
		s.mu.Unlock()
	}()

	// Send Auth OK, BackendKeyData & Server Parameters
	if err := WriteAuthOK(conn); err != nil {
		return
	}
	if err := WriteBackendKeyData(conn, pid, secretKey); err != nil {
		return
	}

	// Create/bind session dialect, authenticated user, and startup database
	s.coordinator.SetSessionDialect(sessID, engine.DialectPostgres)
	bindUser := s.coordinator.IsAuthEnabled() || strings.EqualFold(username, "postgres") || strings.EqualFold(username, "sa") || strings.EqualFold(username, "dbo") || strings.EqualFold(username, "guest")
	if !bindUser && authSvc != nil {
		if login, err := authSvc.GetLogin(username); err == nil && login != nil {
			bindUser = true
		} else if authSvc.HasDBUser(username) {
			bindUser = true
		}
	}
	if bindUser {
		sessionUser := username
		if authSvc != nil {
			if resolved := authSvc.ResolveUserForLogin(username); resolved != "" {
				sessionUser = resolved
			}
		}
		s.coordinator.SetSessionUser(sessID, sessionUser)
	}
	if cs := s.coordinator.GetSession(sessID); cs != nil {
		cs.Mu.Lock()
		cs.SkipRowMaps = true
		if dbName := strings.TrimSpace(startupParams["database"]); dbName != "" {
			cs.Database = dbName
			if cs.Vars == nil {
				cs.Vars = make(map[string]any)
			}
			cs.Vars["current_database"] = dbName
		}
		cs.Mu.Unlock()
	}

	_ = WriteParameterStatus(conn, "server_version", "15.0 (LionSQL)")
	_ = WriteParameterStatus(conn, "server_encoding", "UTF8")
	_ = WriteParameterStatus(conn, "client_encoding", "UTF8")
	_ = WriteParameterStatus(conn, "application_name", startupParams["application_name"])
	isSuper := "off"
	if auth.IsBuiltinAdminLogin(username) {
		isSuper = "on"
	}
	_ = WriteParameterStatus(conn, "is_superuser", isSuper)
	_ = WriteParameterStatus(conn, "session_authorization", username)
	_ = WriteParameterStatus(conn, "integer_datetimes", "on")
	_ = WriteParameterStatus(conn, "DateStyle", "ISO, MDY")
	_ = WriteParameterStatus(conn, "IntervalStyle", "postgres")
	_ = WriteParameterStatus(conn, "standard_conforming_strings", "on")
	_ = WriteParameterStatus(conn, "TimeZone", "UTC")
	if err := WriteReadyForQuery(conn); err != nil {
		return
	}

	// Handshake and authentication complete: reset read deadline for interactive session
	_ = conn.SetReadDeadline(time.Time{})

	statements := NewPreparedStatementCache(s.getMaxPreparedPerSession())
	portals := make(map[string]*Portal)

	pgConn := newPgWireConn(conn)

	// 3. Message Loop
	msgHeader := make([]byte, 5)
	scratchPayload := make([]byte, 4096)
	for {
		if _, err := io.ReadFull(pgConn, msgHeader); err != nil {
			return
		}

		msgType := msgHeader[0]
		msgLen := binary.BigEndian.Uint32(msgHeader[1:5])

		if msgLen < 4 || msgLen > MaxPGMessageSize {
			_ = WriteErrorWithCode(pgConn, "message length exceeds maximum limit", "54000")
			_ = pgConn.Flush()
			return
		}
		payloadLen := int(msgLen - 4)
		var payload []byte
		if payloadLen <= len(scratchPayload) {
			payload = scratchPayload[:payloadLen]
		} else {
			payload = make([]byte, payloadLen)
		}
		if _, err := io.ReadFull(pgConn, payload); err != nil {
			return
		}

		switch msgType {
		case 'Q': // Simple Query
			pgConn.hasError = false
			query := string(bytes.TrimRight(payload, "\x00"))
			trimmed := strings.TrimSpace(query)
			if sqlutil.HasPrefixKeyword(trimmed, "COPY") {
				s.handleCopy(pgConn, trimmed, sessID)
			} else {
				s.handleSimpleQuery(pgConn, query, sessID, statements, portals)
			}
			// SimpleQuery always emits ReadyForQuery; never leave Extended-Query error-skip state armed.
			pgConn.hasError = false
			_ = pgConn.Flush()

		case 'P': // Parse
			if pgConn.hasError {
				continue
			}
			s.handleParse(pgConn, payload, statements, sessID)

		case 'B': // Bind
			if pgConn.hasError {
				continue
			}
			s.handleBind(pgConn, payload, statements, portals)

		case 'D': // Describe
			if pgConn.hasError {
				continue
			}
			s.handleDescribe(pgConn, payload, statements, portals, sessID)

		case 'E': // Execute
			if pgConn.hasError {
				continue
			}
			s.handleExecute(pgConn, payload, portals, sessID)

		case 'S': // Sync
			pgConn.hasError = false
			_ = WriteReadyForQueryStatus(pgConn, s.coordinator.GetSessionTxStatus(sessID))
			_ = pgConn.Flush()

		case 'C': // Close
			if pgConn.hasError {
				continue
			}
			s.handleClose(pgConn, payload, statements, portals)

		case 'H': // Flush
			_ = pgConn.Flush()

		case 'X': // Terminate
			return

		default:
			if pgConn.hasError {
				continue
			}
			// Stay ready
			_ = WriteReadyForQueryStatus(pgConn, s.coordinator.GetSessionTxStatus(sessID))
			_ = pgConn.Flush()
		}
	}
}

type pgWireConn struct {
	net.Conn
	br       *bufio.Reader
	bw       *bufio.Writer
	hasError bool
}

func newPgWireConn(conn net.Conn) *pgWireConn {
	return &pgWireConn{
		Conn: conn,
		br:   bufio.NewReaderSize(conn, 32*1024),
		bw:   bufio.NewWriterSize(conn, 32*1024),
	}
}

func (c *pgWireConn) Read(p []byte) (int, error) {
	if c.br.Buffered() == 0 && c.bw.Buffered() > 0 {
		_ = c.bw.Flush()
	}
	return c.br.Read(p)
}

func (c *pgWireConn) Write(p []byte) (int, error) {
	if len(p) > 0 && p[0] == MsgErrorResponse {
		c.hasError = true
	}
	return c.bw.Write(p)
}

func (c *pgWireConn) Flush() error {
	return c.bw.Flush()
}

func (s *Server) handleSimpleQuery(conn net.Conn, query string, sessID string, statements *PreparedStatementCache, portals map[string]*Portal) {
	if s.DevMode() {
		log.Printf("[DEV][PGWire][SimpleQuery] %s", strings.TrimSpace(query))
	}
	var readyWritten bool
	defer func() {
		if !readyWritten {
			_ = WriteReadyForQueryStatus(conn, s.coordinator.GetSessionTxStatus(sessID))
		}
	}()

	cleaned := stripSQLComments(query)
	trimmed := strings.TrimRight(strings.TrimSpace(cleaned), ";")
	upper := strings.ToUpper(strings.TrimSpace(trimmed))

	// Fast-Path for simple transaction control commands
	switch upper {
	case "BEGIN", "START TRANSACTION", "BEGIN WORK", "BEGIN TRANSACTION":
		if err := s.coordinator.BeginSessionTx(sessID, storage.TxOptions{}); err != nil {
			_ = WriteErrorFromErr(conn, err)
		} else {
			_ = WriteCommandComplete(conn, "BEGIN")
		}
		return

	case "COMMIT", "END", "COMMIT TRANSACTION", "COMMIT WORK":
		if err := s.coordinator.CommitSessionTx(sessID); err != nil {
			_ = WriteErrorFromErr(conn, err)
		} else {
			_ = WriteCommandComplete(conn, "COMMIT")
		}
		return

	case "ROLLBACK", "ABORT", "ROLLBACK TRANSACTION", "ROLLBACK WORK":
		if err := s.coordinator.RollbackSessionTx(sessID); err != nil && !errors.Is(err, storage.ErrNoActiveTx) {
			_ = WriteErrorFromErr(conn, err)
		} else {
			_ = WriteCommandComplete(conn, "ROLLBACK")
		}
		return

	// Connection Pool Reset commands
	case "DISCARD ALL", "RESET ALL", "DEALLOCATE ALL":
		if statements != nil {
			statements.Clear()
		}
		if portals != nil {
			clear(portals)
		}
		_ = s.coordinator.ResetSessionWithOptions(sessID, engine.ResetOptionsAll())
		_ = WriteCommandComplete(conn, upper)
		return

	case "DISCARD PLANS":
		if statements != nil {
			statements.Clear()
		}
		if portals != nil {
			clear(portals)
		}
		_ = s.coordinator.ResetSessionWithOptions(sessID, engine.ResetOptionsPlansOnly())
		_ = WriteCommandComplete(conn, "DISCARD PLANS")
		return

	case "DISCARD SEQUENCES":
		_ = WriteCommandComplete(conn, "DISCARD SEQUENCES")
		return

	case "DISCARD TEMP", "DISCARD TEMPORARY":
		_ = s.coordinator.ResetSessionWithOptions(sessID, engine.ResetOptionsTempOnly())
		_ = WriteCommandComplete(conn, "DISCARD TEMP")
		return
	}

	// Fast-Path for connection-pool health-checks (SELECT 1 / SELECT 1;)
	if isSelectOne(upper) {
		if s.coordinator.GetSessionTxStatus(sessID) == 'E' {
			_ = WriteError(conn, "current transaction is aborted, commands ignored until end of transaction block")
			return
		}
		_, _ = conn.Write(select1SimpleQueryResponse)
		return
	}

	readyWritten = s.runAndWriteQuery(conn, query, true, sessID)
}

func isVirtualCatalogQuery(query string, qc proc.QueryCharacteristics) bool {
	return engine.IsVirtualCatalogQuery(query, qc, nil)
}

func canCompileToVDBE(query string, qc proc.QueryCharacteristics) bool {
	return engine.CanCompileToVDBE(query, qc, nil)
}

func (s *Server) referencesCatalogView(qc proc.QueryCharacteristics) bool {
	return engine.IsVirtualCatalogQuery("", qc, s.catalog)
}

func (s *Server) compileQueryToProgram(query string) (*proc.Program, error) {
	translated := sqlutil.TranslatePgParamsToAtParams(query)
	if cache := s.BytecodePlanCache(); cache != nil {
		return cache.GetOrCompile(translated)
	}
	return proc.Compile(translated)
}

func (s *Server) compileQueryToProgramFromTokens(query string, tokens []proc.Token) (*proc.Program, error) {
	translated := sqlutil.TranslatePgParamsToAtParams(query)
	if cache := s.BytecodePlanCache(); cache != nil {
		if translated == query {
			return cache.GetOrCompileWithTokens(translated, tokens)
		}
		return cache.GetOrCompile(translated)
	}
	if translated == query {
		return proc.CompileFromTokens(translated, tokens)
	}
	return proc.Compile(translated)
}

func (s *Server) handleParse(conn net.Conn, payload []byte, statements *PreparedStatementCache, sessID string) {
	r := bytes.NewReader(payload)
	stmtName, err := readCString(r)
	if err != nil {
		_ = WriteErrorWithCode(conn, "invalid Parse message: unterminated statement name", "08P01")
		return
	}
	queryStr, err := readCString(r)
	if err != nil {
		_ = WriteErrorWithCode(conn, "invalid Parse message: unterminated query string", "08P01")
		return
	}
	if s.DevMode() {
		log.Printf("[DEV][PGWire][Parse] stmt=%q query=%s", stmtName, queryStr)
	}

	var numParamTypes int16
	if err := binary.Read(r, binary.BigEndian, &numParamTypes); err != nil {
		_ = WriteErrorWithCode(conn, "invalid Parse message: missing parameter type count", "08P01")
		return
	}
	if numParamTypes < 0 || numParamTypes > 10000 {
		_ = WriteErrorWithCode(conn, "invalid number of parameter types", "08P01")
		return
	}

	paramTypes := make([]int32, numParamTypes)
	for i := 0; i < int(numParamTypes); i++ {
		if err := binary.Read(r, binary.BigEndian, &paramTypes[i]); err != nil {
			_ = WriteErrorWithCode(conn, "invalid Parse message: truncated parameter types", "08P01")
			return
		}
	}

	// Infer parameter count if client passed 0 or fewer types than placeholders in queryStr
	maxIdx := sqlutil.MaxPgParamIndex(queryStr)
	if maxIdx > 10000 {
		_ = WriteError(conn, "parameter count exceeds maximum supported limit (10000)")
		return
	}
	if maxIdx > len(paramTypes) {
		expanded := make([]int32, maxIdx)
		copy(expanded, paramTypes)
		paramTypes = expanded
	}
	inferredTypes := s.inferParamTypes(queryStr, len(paramTypes))
	for i, pt := range paramTypes {
		if pt == 0 && i < len(inferredTypes) && inferredTypes[i] != 0 {
			paramTypes[i] = inferredTypes[i]
		}
	}

	prep := &PreparedStatement{
		Name:          stmtName,
		Query:         queryStr,
		ParamTypes:    paramTypes,
		SchemaVersion: s.SchemaVersion(),
	}

	if s.coordinator != nil {
		prep.Plan = s.coordinator.PrepareQueryPlanForSession(sessID, queryStr, engine.DialectPostgres)
		if prep.Plan != nil {
			prep.Program = prep.Plan.Program
			prep.ProcParamNames = prep.Plan.ProcParamNames
			prep.ProcParamSlots = prep.Plan.ProcParamSlots
			prep.SchemaVersion = prep.Plan.SchemaVersion
			if pl := prep.Plan.PointLookup; pl != nil && pl.Schema != nil {
				if pkCol, _ := pl.Schema.PrimaryKeyColumn(); pkCol != nil && pl.ParamIndex < len(prep.ParamTypes) && prep.ParamTypes[pl.ParamIndex] == 0 {
					prep.ParamTypes[pl.ParamIndex] = columnToPgOID(*pkCol)
				}
			}
			if len(prep.Plan.ProcParamTypes) > len(prep.ParamTypes) {
				expanded := make([]int32, len(prep.Plan.ProcParamTypes))
				copy(expanded, prep.ParamTypes)
				prep.ParamTypes = expanded
			}
			for i, dt := range prep.Plan.ProcParamTypes {
				if i < len(prep.ParamTypes) && prep.ParamTypes[i] == 0 {
					prep.ParamTypes[i] = typeToPgOID(dt)
				}
			}
		}
	}

	statements.Put(stmtName, prep)

	_ = WriteParseComplete(conn)
}

func (s *Server) handleBind(conn net.Conn, payload []byte, statements *PreparedStatementCache, portals map[string]*Portal) {
	r := bytes.NewReader(payload)
	portalName, err := readCString(r)
	if err != nil {
		_ = WriteErrorWithCode(conn, "invalid Bind message: unterminated portal name", "08P01")
		return
	}
	stmtName, err := readCString(r)
	if err != nil {
		_ = WriteErrorWithCode(conn, "invalid Bind message: unterminated statement name", "08P01")
		return
	}
	if s.DevMode() {
		log.Printf("[DEV][PGWire][Bind] portal=%q stmt=%q", portalName, stmtName)
	}

	stmt, exists := statements.Get(stmtName)
	if !exists {
		_ = WriteErrorWithCode(conn, fmt.Sprintf("prepared statement %q does not exist", stmtName), "26000")
		return
	}

	var numFormats int16
	if err := binary.Read(r, binary.BigEndian, &numFormats); err != nil {
		_ = WriteErrorWithCode(conn, "invalid Bind message: missing parameter format count", "08P01")
		return
	}
	if numFormats < 0 || numFormats > 10000 {
		_ = WriteErrorWithCode(conn, "invalid number of parameter formats", "08P01")
		return
	}
	formats := make([]int16, numFormats)
	for i := 0; i < int(numFormats); i++ {
		if err := binary.Read(r, binary.BigEndian, &formats[i]); err != nil {
			_ = WriteErrorWithCode(conn, "invalid Bind message: truncated parameter formats", "08P01")
			return
		}
	}

	var numParams int16
	if err := binary.Read(r, binary.BigEndian, &numParams); err != nil {
		_ = WriteErrorWithCode(conn, "invalid Bind message: missing parameter count", "08P01")
		return
	}
	if numParams < 0 || numParams > 10000 {
		_ = WriteErrorWithCode(conn, "invalid number of parameters", "08P01")
		return
	}
	paramVals := make([]string, numParams)
	paramStorageVals := make([]storage.Value, numParams)

	for i := 0; i < int(numParams); i++ {
		var paramLen int32
		if err := binary.Read(r, binary.BigEndian, &paramLen); err != nil {
			_ = WriteErrorWithCode(conn, "invalid Bind message: truncated parameter length", "08P01")
			return
		}
		if paramLen < -1 || paramLen > 64*1024*1024 || (paramLen != -1 && int(paramLen) > r.Len()) {
			_ = WriteErrorWithCode(conn, "invalid parameter length", "08P01")
			return
		}
		if paramLen == -1 {
			paramVals[i] = "NULL"
			paramStorageVals[i] = storage.NullValue(storage.TypeUnknown)
		} else {
			valBytes := make([]byte, paramLen)
			if _, err := io.ReadFull(r, valBytes); err != nil {
				_ = WriteErrorWithCode(conn, "invalid Bind message: truncated parameter value", "08P01")
				return
			}
			isBinary := false
			if len(formats) == 1 && formats[0] == 1 {
				isBinary = true
			} else if i < len(formats) && formats[i] == 1 {
				isBinary = true
			}
			var pType int32 = 0
			if i < len(stmt.ParamTypes) {
				pType = stmt.ParamTypes[i]
			}
			if isBinary || !utf8.Valid(valBytes) {
				stVal, err := decodeBinaryParamValueChecked(valBytes, pType)
				if err != nil {
					_ = WriteError(conn, err.Error())
					return
				}
				paramStorageVals[i] = stVal
				paramVals[i] = formatParamString(stVal)
			} else {
				strVal := string(valBytes)
				paramVals[i] = strVal
				paramStorageVals[i] = decodeTextParamValue(strVal, pType)
			}
		}
	}

	var numResultFormats int16
	var resultFormats []int16
	if r.Len() > 0 {
		if err := binary.Read(r, binary.BigEndian, &numResultFormats); err != nil {
			_ = WriteErrorWithCode(conn, "invalid Bind message: truncated result format count", "08P01")
			return
		}
		if numResultFormats < 0 || numResultFormats > 10000 {
			_ = WriteErrorWithCode(conn, "invalid number of result formats", "08P01")
			return
		}
		if numResultFormats > 0 {
			resultFormats = make([]int16, numResultFormats)
			for i := 0; i < int(numResultFormats); i++ {
				if err := binary.Read(r, binary.BigEndian, &resultFormats[i]); err != nil {
					_ = WriteErrorWithCode(conn, "invalid Bind message: truncated result formats", "08P01")
					return
				}
			}
		}
	}

	// Scope-097: Guard against unbounded portal accumulation ([RULE:BoundedBuffers])
	if len(portals) >= MaxSessionPortals {
		if _, exists := portals[portalName]; !exists {
			_ = WriteErrorWithCode(conn, fmt.Sprintf("portal limit exceeded: maximum %d active portals allowed per session", MaxSessionPortals), "54000")
			return
		}
	}

	portals[portalName] = &Portal{
		Name:          portalName,
		Statement:     stmt,
		Params:        paramVals,
		ParamValues:   paramStorageVals,
		ResultFormats: resultFormats,
	}

	_ = WriteBindComplete(conn)
}

func decodeBinaryParamValue(b []byte, oid int32) storage.Value {
	v, _ := decodeBinaryParamValueChecked(b, oid)
	return v
}

func decodeBinaryParamValueChecked(b []byte, oid int32) (storage.Value, error) {
	switch oid {
	case 23: // INT4
		if len(b) >= 4 {
			return storage.IntValue(int64(int32(binary.BigEndian.Uint32(b)))), nil
		}
		return storage.Value{}, fmt.Errorf("invalid binary INT4 length %d", len(b))
	case 26: // OID
		if len(b) >= 4 {
			return storage.IntValue(int64(binary.BigEndian.Uint32(b))), nil
		}
		return storage.Value{}, fmt.Errorf("invalid binary OID length %d", len(b))
	case 20: // INT8
		if len(b) >= 8 {
			return storage.IntValue(int64(binary.BigEndian.Uint64(b))), nil
		}
		return storage.Value{}, fmt.Errorf("invalid binary INT8 length %d", len(b))
	case 21: // INT2
		if len(b) >= 2 {
			return storage.IntValue(int64(int16(binary.BigEndian.Uint16(b)))), nil
		}
		return storage.Value{}, fmt.Errorf("invalid binary INT2 length %d", len(b))
	case 16: // BOOL
		if len(b) >= 1 {
			return storage.BoolValue(b[0] != 0), nil
		}
		return storage.Value{}, fmt.Errorf("invalid binary BOOL length %d", len(b))
	case 701: // FLOAT8
		if len(b) >= 8 {
			bits := binary.BigEndian.Uint64(b)
			return storage.FloatValue(math.Float64frombits(bits)), nil
		}
		return storage.Value{}, fmt.Errorf("invalid binary FLOAT8 length %d", len(b))
	case 700: // FLOAT4
		if len(b) >= 4 {
			bits := binary.BigEndian.Uint32(b)
			return storage.FloatValue(float64(math.Float32frombits(bits))), nil
		}
		return storage.Value{}, fmt.Errorf("invalid binary FLOAT4 length %d", len(b))
	case 1114, 1184: // TIMESTAMP / TIMESTAMPTZ
		if len(b) >= 8 {
			micros := int64(binary.BigEndian.Uint64(b))
			pgEpoch := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
			t := time.UnixMicro(pgEpoch.UnixMicro() + micros).UTC()
			return storage.DateTimeValue(t), nil
		}
		return storage.Value{}, fmt.Errorf("invalid binary TIMESTAMP length %d", len(b))
	case 1082: // DATE
		if len(b) >= 4 {
			days := int32(binary.BigEndian.Uint32(b))
			pgEpoch := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
			t := pgEpoch.AddDate(0, 0, int(days))
			return storage.DateValue(t), nil
		}
		return storage.Value{}, fmt.Errorf("invalid binary DATE length %d", len(b))
	case 17: // BYTEA
		return storage.BinaryValue(b), nil
	case 25, 1043: // TEXT, VARCHAR
		return storage.StringValue(string(b)), nil
	case 2950: // UUID
		if len(b) == 16 {
			return storage.UUIDValue(fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])), nil
		}
		return storage.Value{}, fmt.Errorf("invalid binary UUID length %d", len(b))
	case 1700: // NUMERIC / DECIMAL
		dec, err := decodePgBinaryNumeric(b)
		if err != nil {
			return storage.Value{}, err
		}
		return storage.DecimalValueFromDecimal(dec), nil
	case 1009, 1015, 1002, 1028, 1007, 1005, 1016, 1000, 1021, 1022, 1231, 2951: // array types: _text, _varchar, _char, _oid, _int4, _int2, _int8, _bool, _float4, _float8, _numeric, _uuid
		return storage.StringValue(decodeBinaryArray(b, oid)), nil
	default:
		return storage.BinaryValue(b), nil
	}
}

func decodeTextParamValue(s string, oid int32) storage.Value {
	switch oid {
	case 23, 20, 21: // INT4, INT8, INT2
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return storage.IntValue(i)
		}
	case 700, 701: // FLOAT4, FLOAT8
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return storage.FloatValue(f)
		}
	case 16: // BOOL
		if strings.EqualFold(s, "true") || s == "t" || s == "1" {
			return storage.BoolValue(true)
		} else if strings.EqualFold(s, "false") || s == "f" || s == "0" {
			return storage.BoolValue(false)
		}
	case 1114, 1184: // TIMESTAMP, TIMESTAMPTZ
		if dt, err := storage.DateTimeValueFromAny(storage.StringValue(s)); err == nil && !dt.IsNull {
			return dt
		}
	case 1082: // DATE
		if d, err := storage.ParseDate(s); err == nil {
			return storage.DateValue(d)
		}
	case 17: // BYTEA
		if b, err := storage.ParseBinaryBytes(s); err == nil {
			return storage.BinaryValue(b)
		}
	case 2950: // UUID
		return storage.UUIDValue(strings.TrimSpace(s))
	case 1700: // NUMERIC / DECIMAL
		if dec, err := storage.ParseDecimal(s); err == nil {
			return storage.DecimalValueFromDecimal(dec)
		}
		return storage.StringValue(s)
	case 0: // Untyped parameter (lib/pq default)
		trimmed := strings.TrimSpace(s)
		if strings.HasPrefix(trimmed, "\\x") || strings.HasPrefix(trimmed, "\\X") {
			if b, err := storage.ParseBinaryBytes(trimmed); err == nil {
				return storage.BinaryValue(b)
			}
		}
		if isPureIntegerString(trimmed) {
			if i, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
				return storage.IntValue(i)
			}
		}
		if isPureFloatString(trimmed) {
			if f, err := strconv.ParseFloat(trimmed, 64); err == nil {
				return storage.FloatValue(f)
			}
		}
		if strings.EqualFold(trimmed, "true") {
			return storage.BoolValue(true)
		} else if strings.EqualFold(trimmed, "false") {
			return storage.BoolValue(false)
		}
	}
	return storage.StringValue(s)
}

func formatParamString(val storage.Value) string {
	if val.IsNull {
		return "NULL"
	}
	switch val.Type {
	case storage.TypeInt:
		return strconv.FormatInt(val.IVal, 10)
	case storage.TypeReal:
		return strconv.FormatFloat(val.FVal, 'f', -1, 32)
	case storage.TypeFloat:
		return strconv.FormatFloat(val.FVal, 'f', -1, 64)
	case storage.TypeBool:
		if val.BVal {
			return "true"
		}
		return "false"
	case storage.TypeDateTime:
		return val.TVal.Format("2006-01-02 15:04:05.999999")
	case storage.TypeDate:
		return val.TVal.Format("2006-01-02")
	case storage.TypeBinary:
		return "\\x" + hex.EncodeToString([]byte(val.BinVal))
	default:
		return val.String()
	}
}

func decodeBinaryParam(b []byte, oid int32) string {
	val := decodeBinaryParamValue(b, oid)
	return formatParamString(val)
}

func buildPreviewSQL(query string, paramTypes []int32) string {
	return sqlutil.ReplacePgParams(query, func(idx int) string {
		paramOID := int32(0)
		if idx-1 >= 0 && idx-1 < len(paramTypes) {
			paramOID = paramTypes[idx-1]
		}
		switch paramOID {
		case 23, 20, 21:
			return "1"
		case 701, 700, 1700:
			return "1.0"
		case 16:
			return "true"
		case 25, 1043:
			return "'sample'"
		default:
			if hasArithmeticOperatorToken(query) {
				return "1"
			}
			return "'sample'"
		}
	})
}

func hasArithmeticOperatorToken(sql string) bool {
	lex := proc.NewLexer(sql)
	for {
		tok := lex.NextToken()
		switch tok.Type {
		case proc.TokenEOF, proc.TokenIllegal:
			return false
		case proc.TokenPlus, proc.TokenMinus, proc.TokenAsterisk, proc.TokenSlash:
			return true
		}
	}
}

func (s *Server) handleDescribe(conn net.Conn, payload []byte, statements *PreparedStatementCache, portals map[string]*Portal, sessID string) {
	if len(payload) < 2 {
		_ = WriteNoData(conn)
		return
	}

	targetType := payload[0]
	targetName := string(bytes.TrimRight(payload[1:], "\x00"))
	if s.DevMode() {
		log.Printf("[DEV][PGWire][Describe] type=%c name=%q", targetType, targetName)
	}

	if targetType == 'S' {
		stmt, exists := statements.Get(targetName)
		if !exists {
			_ = WriteErrorWithCode(conn, fmt.Sprintf("prepared statement %q does not exist", targetName), "26000")
			return
		}
		inferredTypes := s.inferParamTypes(stmt.Query, len(stmt.ParamTypes))
		for i, pt := range stmt.ParamTypes {
			if pt == 0 && i < len(inferredTypes) && inferredTypes[i] != 0 {
				stmt.ParamTypes[i] = inferredTypes[i]
			}
		}
		_ = WriteParameterDescription(conn, stmt.ParamTypes)
		s.writeSchemaDescription(conn, stmt.Query, stmt.ParamTypes, stmt, nil, sessID)
	} else if targetType == 'P' {
		portal, exists := portals[targetName]
		if !exists {
			if cp, ok := s.coordinator.(interface {
				GetSessionCursorQuery(string, string) (string, bool)
			}); ok {
				if curQuery, found := cp.GetSessionCursorQuery(sessID, targetName); found {
					s.writeSchemaDescription(conn, curQuery, nil, nil, nil, sessID)
					return
				}
			}
			_ = WriteErrorWithCode(conn, fmt.Sprintf("portal %q does not exist", targetName), "34000")
			return
		}
		var paramTypes []int32
		var stmt *PreparedStatement
		var portalQuery string
		if portal.Statement != nil {
			paramTypes = portal.Statement.ParamTypes
			stmt = portal.Statement
			portalQuery = portal.Statement.Query
		}
		s.writeSchemaDescription(conn, portalQuery, paramTypes, stmt, portal.ResultFormats, sessID)
	} else {
		_ = WriteNoData(conn)
	}
}

func (s *Server) writeSchemaDescription(conn net.Conn, query string, paramTypes []int32, stmt *PreparedStatement, resultFormats []int16, sessID string) {
	applyFormats := func(cols []ColumnMeta) {
		for i := range cols {
			fmtCode := int16(0)
			if len(resultFormats) == 1 && resultFormats[0] == 1 {
				fmtCode = 1
			} else if i < len(resultFormats) && resultFormats[i] == 1 {
				fmtCode = 1
			}
			cols[i].Format = fmtCode
		}
	}

	recordCols := func(cols []ColumnMeta) {
		if s.DevMode() {
			log.Printf("[DEV][PGWire][writeSchemaDescription] recording cols=%+v", cols)
		}
		if stmt != nil && len(cols) > 0 {
			stmt.ColumnNames = make([]string, len(cols))
			stmt.ColumnOIDs = make([]int32, len(cols))
			for i, c := range cols {
				stmt.ColumnNames[i] = c.Name
				stmt.ColumnOIDs[i] = c.DataType
			}
		}
	}

	if stmt != nil && stmt.NoData {
		_ = WriteNoData(conn)
		return
	}

	if stmt != nil && stmt.Plan != nil && stmt.Plan.PointLookup != nil {
		plan := stmt.Plan.PointLookup
		tbl := plan.Schema
		var cols []ColumnMeta
		isWildcard := len(plan.Projections) == 0 || (len(plan.Projections) == 1 && strings.TrimSpace(plan.Projections[0]) == "*")
		if isWildcard {
			cols = make([]ColumnMeta, len(tbl.Columns))
			for i, col := range tbl.Columns {
				cols[i] = ColumnMeta{Name: col.Name, DataType: columnToPgOID(col)}
			}
		} else {
			for _, p := range plan.Projections {
				expr, alias, hasAs := sqlutil.SplitAsAlias(p)
				var colTarget, aliasTarget string
				if hasAs {
					colTarget = cleanColumnIdentifier(expr)
					aliasTarget = cleanColumnIdentifier(alias)
				} else {
					colTarget = cleanColumnIdentifier(p)
					aliasTarget = colTarget
				}
				if col, _, ok := tbl.FindColumn(colTarget); ok {
					cols = append(cols, ColumnMeta{Name: aliasTarget, DataType: columnToPgOID(*col)})
				}
			}
		}
		if len(cols) > 0 {
			recordCols(cols)
			applyFormats(cols)
			_ = WriteRowDescription(conn, cols)
			return
		}
	}

	if stmt != nil && len(stmt.ColumnOIDs) > 0 {
		cols := make([]ColumnMeta, len(stmt.ColumnOIDs))
		for i, oid := range stmt.ColumnOIDs {
			name := "column"
			if i < len(stmt.ColumnNames) {
				name = stmt.ColumnNames[i]
			}
			cols[i] = ColumnMeta{Name: name, DataType: oid}
		}
		applyFormats(cols)
		_ = WriteRowDescription(conn, cols)
		return
	}

	if sqlutil.FindTopLevelKeyword(query, "RETURNING") != -1 {
		if dml, err := engine.ParseDMLCommand(query); err == nil && dml != nil {
			if cols := s.describeDMLReturningColumns(sessID, dml); len(cols) > 0 {
				recordCols(cols)
				applyFormats(cols)
				_ = WriteRowDescription(conn, cols)
				return
			}
		}
	}

	trimmedQ := strings.TrimSpace(query)
	if sqlutil.HasPrefixKeyword(trimmedQ, "SELECT") && !sqlutil.HasPrefixKeyword(trimmedQ, "WITH") {
		fromIdx := sqlutil.FindTopLevelKeyword(query, "FROM")
		if fromIdx != -1 {
			selectPart := strings.TrimSpace(query[:fromIdx])
			if sqlutil.HasPrefixKeyword(selectPart, "SELECT") {
				selectPart = strings.TrimSpace(selectPart[6:])
			}
			if sqlutil.HasPrefixKeyword(selectPart, "DISTINCT") {
				selectPart = strings.TrimSpace(selectPart[8:])
			} else if sqlutil.HasPrefixKeyword(selectPart, "ALL") {
				selectPart = strings.TrimSpace(selectPart[3:])
			}
			if sqlutil.HasPrefixKeyword(selectPart, "TOP") {
				rest := strings.TrimSpace(selectPart[3:])
				if strings.HasPrefix(rest, "(") {
					if endParen := sqlutil.FindMatchingParen(rest, 0); endParen != -1 {
						rest = strings.TrimSpace(rest[endParen+1:])
					}
				} else {
					sp := strings.IndexAny(rest, " \t\n\r")
					if sp != -1 {
						rest = strings.TrimSpace(rest[sp:])
					}
				}
				if sqlutil.HasPrefixKeyword(rest, "PERCENT") {
					rest = strings.TrimSpace(rest[7:])
				}
				selectPart = rest
			}
			qc := proc.ExtractQueryCharacteristics(query)
			if len(qc.TargetTables) > 0 && !qc.HasSubquery {
			tbl, err := s.getTableForSessionOrEngine(sessID, qc.TargetTables[0])
			if err != nil {
				tblName := cleanColumnIdentifier(qc.TargetTables[0])
				// Search all tables
				tables, _ := s.engine.ListTables()
				for _, t := range tables {
					if strings.EqualFold(t.Name, tblName) {
						tbl = t
						err = nil
						break
					}
				}
			}
			if err == nil && tbl != nil {
				if selectPart == "*" && !qc.HasJoin {
					var cols []ColumnMeta
					for _, c := range tbl.Columns {
						if c.Hidden || storage.IsSyntheticPKName(c.Name) {
							continue
						}
						cols = append(cols, ColumnMeta{
							Name:     c.Name,
							DataType: columnToPgOID(c),
						})
					}
					recordCols(cols)
					applyFormats(cols)
					_ = WriteRowDescription(conn, cols)
					return
				}

				rawCols := sqlutil.SplitTopLevel(selectPart, ',')
				var progCols []string
				if stmt != nil && stmt.Program != nil {
					progCols = stmt.Program.ResultColumns()
				}
				var cols []ColumnMeta
				canResolveStatic := true
				for colIdx, rawCol := range rawCols {
					colName := strings.TrimSpace(rawCol)
					if colName == "" {
						continue
					}
					if colName == "*" {
						if qc.HasJoin {
							canResolveStatic = false
							break
						}
						for _, c := range tbl.Columns {
							if c.Hidden || storage.IsSyntheticPKName(c.Name) {
								continue
							}
							cols = append(cols, ColumnMeta{
								Name:     c.Name,
								DataType: columnToPgOID(c),
							})
						}
						continue
					}
					if strings.HasSuffix(colName, ".*") {
						for _, c := range tbl.Columns {
							if c.Hidden || storage.IsSyntheticPKName(c.Name) {
								continue
							}
							cols = append(cols, ColumnMeta{
								Name:     c.Name,
								DataType: columnToPgOID(c),
							})
						}
						continue
					}
					var outColName string
					lookupName := colName
					rawExpr := colName
					isAggFunc := false
					if expr, alias, hasAs := sqlutil.SplitAsAlias(colName); hasAs {
						outColName = cleanColumnIdentifier(alias)
						rawExpr = strings.TrimSpace(expr)
						lookupName = cleanColumnIdentifier(expr)
					} else {
						trimmedCol := strings.TrimSpace(colName)
						if paren := strings.Index(trimmedCol, "("); paren != -1 {
							fn := strings.ToLower(strings.TrimSpace(trimmedCol[:paren]))
							switch fn {
							case "count", "sum", "avg", "min", "max", "total", "group_concat", "string_agg":
								outColName = fn
								isAggFunc = true
							default:
								outColName = cleanColumnIdentifier(colName)
							}
						} else {
							outColName = cleanColumnIdentifier(colName)
						}
						if !isAggFunc && len(progCols) == len(rawCols) && colIdx < len(progCols) && progCols[colIdx] != "" {
							outColName = cleanColumnIdentifier(progCols[colIdx])
						}
						lookupName = outColName
					}

					var oid int32 = 25
					found := false
					if qual, _, ok := proc.ParseQualifiedIdent(rawExpr); ok && qual != "" {
						aliasMap := s.buildQueryTableAliasMap(query)
						if qOID, ok := resolveQualifiedColOID(rawExpr, aliasMap); ok {
							oid = qOID
							found = true
						}
					}
					if !found {
						for _, c := range tbl.Columns {
							if strings.EqualFold(c.Name, lookupName) || strings.EqualFold(c.Name, colName) {
								oid = columnToPgOID(c)
								found = true
								break
							}
						}
					}
					if !found && qc.HasJoin {
						tables, _ := s.engine.ListTables()
						for _, jt := range tables {
							for _, target := range qc.TargetTables {
								if strings.EqualFold(jt.Name, cleanColumnIdentifier(target)) {
									for _, c := range jt.Columns {
										if strings.EqualFold(c.Name, lookupName) {
											oid = columnToPgOID(c)
											found = true
											break
										}
									}
								}
								if found {
									break
								}
							}
							if found {
								break
							}
						}
					}
					if !found {
						var joinTables []*storage.TableSchema
						if qc.HasJoin {
							tables, _ := s.engine.ListTables()
							for _, jt := range tables {
								for _, target := range qc.TargetTables {
									if strings.EqualFold(jt.Name, cleanColumnIdentifier(target)) {
										joinTables = append(joinTables, jt)
										break
									}
								}
							}
						}
						oid = inferExprPgOID(rawExpr, lookupName, tbl, joinTables, 0)
					} else if strings.EqualFold(rawExpr, "true") || strings.EqualFold(rawExpr, "false") {
						oid = 16 // bool
					}
					cols = append(cols, ColumnMeta{
						Name:     outColName,
						DataType: oid,
					})
				}
				if canResolveStatic && len(cols) > 0 {
					recordCols(cols)
					applyFormats(cols)
					_ = WriteRowDescription(conn, cols)
					return
				}
			}
		}
	}
}

	if sqlutil.HasPrefixKeyword(query, "SHOW") {
		if res, err := s.coordinator.ExecuteSessionSQL(sessID, query); err == nil && len(res.Columns) > 0 {
			cols := make([]ColumnMeta, len(res.Columns))
			for i, c := range res.Columns {
				cols[i] = ColumnMeta{Name: c, DataType: 25}
			}
			recordCols(cols)
			applyFormats(cols)
			_ = WriteRowDescription(conn, cols)
			return
		}
	}

	trimmedPrefix := strings.TrimLeft(trimmedQ, "( \t\n\r")
	if sqlutil.HasPrefixKeyword(query, "SELECT") || sqlutil.HasPrefixKeyword(query, "WITH") ||
		sqlutil.HasPrefixKeyword(trimmedPrefix, "SELECT") || sqlutil.HasPrefixKeyword(trimmedPrefix, "WITH") {
		if isStandaloneVersionQuery(query) {
			cols := []ColumnMeta{{Name: "version", DataType: 25}}
			recordCols(cols)
			applyFormats(cols)
			_ = WriteRowDescription(conn, cols)
			return
		}
		if sqlutil.HasPrefixKeyword(query, "WITH") && isWritableWithQuery(query) {
			cols, hasResult := s.describeWithQueryColumns(sessID, query)
			if !hasResult || len(cols) == 0 {
				if stmt != nil {
					stmt.ColumnOIDs = nil
				}
				_ = WriteNoData(conn)
				return
			}
			recordCols(cols)
			applyFormats(cols)
			_ = WriteRowDescription(conn, cols)
			return
		}
		hasSideEffect := sqlutil.ContainsKeyword(query, "NEXTVAL", false) ||
			sqlutil.ContainsKeyword(query, "SETVAL", false) ||
			sqlutil.ContainsKeyword(query, "SET_CONFIG", false) ||
			sqlutil.ContainsKeyword(query, "PG_ADVISORY", false)
		previewSQL := buildPreviewSQL(query, paramTypes)
		targetSess := sessID
		if targetSess == "" {
			targetSess = "default"
		}
		if !hasSideEffect {
			if res, err := s.coordinator.ExecuteSessionSQL(targetSess, previewSQL); err == nil && len(res.Columns) > 0 {
				var sampleRow map[string]any
				if len(res.Rows) > 0 {
					sampleRow = res.Rows[0]
				}
				colOIDs := s.resolveColumnOIDsWithTypesForSession(sessID, previewSQL, res.Columns, res.ColumnTypes, sampleRow, nil)
				widenInt4OIDsForRows(colOIDs, res.Columns, res.Rows, res.Values)
				cols := make([]ColumnMeta, len(res.Columns))
				for i, c := range res.Columns {
					var oid int32 = 25
					if i < len(colOIDs) {
						oid = colOIDs[i]
					}
					cols[i] = ColumnMeta{Name: c, DataType: oid}
				}
				recordCols(cols)
				applyFormats(cols)
				_ = WriteRowDescription(conn, cols)
				return
			}
		}
		if sqlutil.HasPrefixKeyword(query, "WITH") {
			if cols, hasResult := s.describeWithQueryColumns(sessID, query); hasResult && len(cols) > 0 {
				recordCols(cols)
				applyFormats(cols)
				_ = WriteRowDescription(conn, cols)
				return
			}
		}

		// Fallback: extract projected column names from query (or CTE main query)
		analysisSQL := query
		if sqlutil.HasPrefixKeyword(query, "WITH") {
			if _, main := planner.ParseCTEs(query); main != "" {
				analysisSQL = main
			}
		}
		if sqlutil.HasPrefixKeyword(analysisSQL, "SELECT") {
			fIdx := sqlutil.FindTopLevelKeyword(analysisSQL, "FROM")
			if fIdx == -1 {
				fIdx = len(analysisSQL)
			}
			if fIdx > 6 {
				sPart := strings.TrimSpace(analysisSQL[:fIdx])
				if sqlutil.HasPrefixKeyword(sPart, "SELECT") {
					sPart = strings.TrimSpace(sPart[6:])
				}
				if sqlutil.HasPrefixKeyword(sPart, "DISTINCT") {
					sPart = strings.TrimSpace(sPart[8:])
				}
				rawCols := sqlutil.SplitTopLevel(sPart, ',')
				var cols []ColumnMeta
				var colNames []string
				var exprParts []string
				for _, rawCol := range rawCols {
					rawCol = strings.TrimSpace(rawCol)
					if rawCol == "" {
						continue
					}
					exprPart := rawCol
					var outColName string
					if e, alias, hasAs := sqlutil.SplitAsAlias(rawCol); hasAs {
						exprPart = strings.TrimSpace(e)
						outColName = cleanColumnIdentifier(alias)
					} else {
						outColName = cleanColumnIdentifier(rawCol)
					}
					colNames = append(colNames, outColName)
					exprParts = append(exprParts, exprPart)
				}
				if len(colNames) > 0 {
					resolvedOIDs := s.resolveColumnOIDsForSession(sessID, analysisSQL, colNames, nil)
					for idx, outColName := range colNames {
						var oid int32
						if idx < len(resolvedOIDs) {
							oid = resolvedOIDs[idx]
						}
						if oid == 0 || oid == 25 {
							if exprOID := inferExprPgOID(exprParts[idx], outColName, nil, nil, 0); exprOID != 25 {
								oid = exprOID
							}
						}
						if oid == 0 {
							oid = 25
						}
						cols = append(cols, ColumnMeta{
							Name:     outColName,
							DataType: oid,
						})
					}
					recordCols(cols)
					applyFormats(cols)
					_ = WriteRowDescription(conn, cols)
					return
				}
			}
		}
	}

	if stmt != nil && stmt.Program != nil {
		if cols := stmt.Program.ResultColumns(); len(cols) > 0 {
			colOIDs := s.resolveColumnOIDsForSession(sessID, stmt.Query, cols, nil)
			colMetas := make([]ColumnMeta, len(cols))
			for i, c := range cols {
				var oid int32
				if i < len(colOIDs) {
					oid = colOIDs[i]
				}
				if oid == 0 {
					oid = 25
				}
				colMetas[i] = ColumnMeta{Name: c, DataType: oid}
			}
			recordCols(colMetas)
			applyFormats(colMetas)
			_ = WriteRowDescription(conn, colMetas)
			return
		}
	}

	if sqlutil.HasPrefixKeyword(query, "EXEC") || sqlutil.HasPrefixKeyword(query, "CALL") {
		procName, _ := engine.ParseProcArgs(query)
		if procName != "" {
			var prog *proc.Program
			if s.byteCache != nil {
				if p, found := s.byteCache.GetByName(procName); found && p != nil {
					prog = p
				} else if s.catalog != nil {
					if procMeta, err := s.catalog.GetProcedure(procName); err == nil && procMeta != nil {
						if compiled, err := s.byteCache.GetOrCompile(procMeta.Body); err == nil && compiled != nil {
							s.byteCache.PutByName(procName, compiled)
							prog = compiled
						}
					}
				}
			}

			if prog != nil {
				if cols := prog.ResultColumns(); len(cols) > 0 {
					querySQL := ""
					if s.catalog != nil {
						if procMeta, err := s.catalog.GetProcedure(procName); err == nil && procMeta != nil {
							querySQL = procMeta.Body
						}
					}
					colOIDs := s.resolveColumnOIDsForSession(sessID, querySQL, cols, nil)
					colMetas := make([]ColumnMeta, len(cols))
					for i, c := range cols {
						var oid int32
						if i < len(colOIDs) {
							oid = colOIDs[i]
						}
						if oid == 0 {
							oid = 25
						}
						colMetas[i] = ColumnMeta{Name: c, DataType: oid}
					}
					applyFormats(colMetas)
					_ = WriteRowDescription(conn, colMetas)
					return
				}
			}
		}
	}

	if stmt != nil {
		stmt.NoData = true
	}
	if s.DevMode() {
		log.Printf("[DEV][PGWire][writeSchemaDescription] sending WriteNoData for query=%s", query)
	}
	_ = WriteNoData(conn)
}

func (s *Server) handleExecute(conn net.Conn, payload []byte, portals map[string]*Portal, sessID string) {
	r := bytes.NewReader(payload)
	portalName, err := readCString(r)
	if err != nil {
		_ = WriteErrorWithCode(conn, "invalid Execute message: unterminated portal name", "08P01")
		return
	}
	var maxRows int32
	if err := binary.Read(r, binary.BigEndian, &maxRows); err != nil {
		_ = WriteErrorWithCode(conn, "invalid Execute message: missing maxRows", "08P01")
		return
	}

	if s.DevMode() {
		log.Printf("[DEV][PGWire][Execute] portal=%q maxRows=%d", portalName, maxRows)
	}

	portal, exists := portals[portalName]
	if !exists {
		_ = WriteErrorWithCode(conn, fmt.Sprintf("portal %q does not exist", portalName), "34000")
		return
	}

	if sessID == "" {
		sessID = "default"
	}

	// 1. If not yet executed, execute the query and cache the result in the portal
	if !portal.Executed {
		if s.coordinator != nil && s.coordinator.GetSessionTxStatus(sessID) == 'E' {
			q := ""
			if portal.Statement != nil {
				q = strings.TrimSpace(portal.Statement.Query)
			}
			if !sqlutil.HasPrefixKeyword(q, "ROLLBACK") && !sqlutil.HasPrefixKeyword(q, "END") &&
				!sqlutil.HasPrefixKeyword(q, "ABORT") && !sqlutil.HasPrefixKeyword(q, "COMMIT") {
				_ = WriteErrorWithCode(conn, "current transaction is aborted, commands ignored until end of transaction block", "25P02")
				return
			}
		}
		// [AUDIT-PLAN-CACHE-DDL-INVALIDATION-1] If schema version changed since parse/prepare,
		// validate schema and recompile query against current catalog schema.
		if portal.Statement != nil && portal.Statement.Query != "" && portal.Statement.SchemaVersion != s.SchemaVersion() {
			if s.coordinator != nil {
				if err := s.coordinator.ValidatePreparedStatementSchemaForSession(sessID, portal.Statement.Query, engine.DialectPostgres); err != nil {
					_ = WriteErrorFromErr(conn, err)
					return
				}
			}
			portal.Statement.Plan = nil
			portal.Statement.Program = nil
			portal.Statement.ColumnOIDs = nil
			portal.Statement.ColumnNames = nil
			portal.Statement.NoData = false
			if s.coordinator != nil {
				portal.Statement.Plan = s.coordinator.PrepareQueryPlanForSession(sessID, portal.Statement.Query, engine.DialectPostgres)
				if portal.Statement.Plan != nil {
					portal.Statement.Program = portal.Statement.Plan.Program
					portal.Statement.ProcParamNames = portal.Statement.Plan.ProcParamNames
					portal.Statement.ProcParamSlots = portal.Statement.Plan.ProcParamSlots
					portal.Statement.SchemaVersion = portal.Statement.Plan.SchemaVersion
				}
			}
		}

		// Fast-Path: Point Lookup directly to storage engine bypassing VDBE VM and Volcano CBO
		if portal.Statement != nil && portal.Statement.Plan != nil && portal.Statement.Plan.Tier == engine.PlanTierPointLookup && s.coordinator != nil {
			if res, handled, err := s.coordinator.ExecutePreparedNonVDBEPlan(sessID, portal.Statement.Plan, nil, portal.ParamValues, portal.Params); handled {
				if err != nil {
					_ = WriteErrorFromErr(conn, err)
					return
				}
				portal.Result = res
				portal.Pos = 0
				portal.Executed = true
			}
		}

		// Fast-Path: Execute via precompiled VDBE bytecode Program if available.
		// Supports both active session transaction (RunInTx) and autocommit session execution,
		// eliminating parameter string substitution and SQL re-parsing overhead (PERF-PGWIRE-PREP-TX).
		hasBeforePGTrig := false
		if portal.Statement != nil {
			if checker, ok := s.coordinator.(interface{ QueryHasBeforePGTrigger(string) bool }); ok {
				hasBeforePGTrig = checker.QueryHasBeforePGTrigger(portal.Statement.Query)
			}
		}
		if !portal.Executed && portal.Statement != nil && portal.Statement.Program != nil && !hasBeforePGTrig {
			cs := s.coordinator.GetSession(sessID)
			var execRes *runtime.ExecutionResult
			var txAborted bool
			var execErr error

			useSlotFastPath := len(portal.Params) == 0 || (len(portal.Statement.ProcParamSlots) >= len(portal.Params) && len(portal.ParamValues) >= len(portal.Params))
			if useSlotFastPath {
				for i := range portal.Params {
					if portal.Statement.ProcParamSlots[i] < 0 {
						useSlotFastPath = false
						break
					}
					pv := portal.ParamValues[i]
					if !pv.IsNull && pv.Type == storage.TypeUnknown {
						useSlotFastPath = false
						break
					}
				}
			}

			if useSlotFastPath {
				var slotsSlice []int32
				var valsSlice []storage.Value
				if len(portal.Params) > 0 {
					slotsSlice = portal.Statement.ProcParamSlots[:len(portal.Params)]
					valsSlice = portal.ParamValues[:len(portal.Params)]
				}
				execRes, txAborted, execErr = cs.ExecuteProgramWithSlots(context.Background(), portal.Statement.Program, s.executor, slotsSlice, valsSlice, s.engine, "PGWirePrepared")
				if s.DevMode() {
					var rowsAffected int64
					if execRes != nil {
						rowsAffected = execRes.RowsAffected
					}
					log.Printf("[DEV][PGWire][ExecuteVDBESlot] query=%s params=%d rowsAffected=%d err=%v", portal.Statement.Query, len(portal.Params), rowsAffected, execErr)
				}
			} else {
				paramMap := getParamMap()
				paramMap["__postgres_compat__"] = true
				for i, paramVal := range portal.Params {
					pIdx := i + 1
					pName, atName, dollarName := getParamNames(pIdx)
					var anyVal any = paramVal
					if i < len(portal.ParamValues) {
						pv := portal.ParamValues[i]
						if pv.IsNull {
							anyVal = nil
						} else if pv.Type != storage.TypeUnknown {
							anyVal = pv
						}
					} else if strings.EqualFold(paramVal, "NULL") {
						anyVal = nil
					}
					paramMap[pName] = anyVal
					paramMap[atName] = anyVal
					paramMap[dollarName] = anyVal

					if portal.Statement != nil && i < len(portal.Statement.ProcParamNames) {
						targetProcName := portal.Statement.ProcParamNames[i]
						if targetProcName != "" {
							clean := strings.TrimPrefix(targetProcName, "@")
							paramMap[targetProcName] = anyVal
							paramMap[clean] = anyVal
							paramMap["@"+clean] = anyVal
						}
					}
				}

				paramMap["identity_insert_all"] = true
				execRes, txAborted, execErr = cs.ExecuteProgram(context.Background(), portal.Statement.Program, s.executor, paramMap, s.engine, "PGWirePrepared")
				if s.DevMode() {
					var rowsAffected int64
					if execRes != nil {
						rowsAffected = execRes.RowsAffected
					}
					log.Printf("[DEV][PGWire][ExecuteVDBE] query=%s params=%+v rowsAffected=%d err=%v", portal.Statement.Query, paramMap, rowsAffected, execErr)
				}
				putParamMap(paramMap)
			}
			if txAborted {
				_ = WriteError(conn, "current transaction is aborted, commands ignored until end of transaction block")
				return
			}

			if execErr != nil {
				if s.DevMode() {
					log.Printf("[DEV][PGWire][ExecuteVDBEError] query=%s err=%v", portal.Statement.Query, execErr)
				}
				_ = WriteErrorFromErr(conn, execErr)
				return
			}
			cmd := portal.Statement.Program.Type
			if cmd == "" || cmd == "QUERY" || cmd == "INTERACTIVE_QUERY" || cmd == "DML" || cmd == "BLOCK" {
				cmd = portal.Statement.Query
			}
			if len(execRes.Rows) > 0 && (sqlutil.HasPrefixKeyword(cmd, "SELECT") || cmd == "") {
				cmd = "SELECT"
			}
			if len(execRes.ResultSets) > 1 {
				var headRes *engine.QueryResult
				var tailRes *engine.QueryResult
				for i, rs := range execRes.ResultSets {
					qr := &engine.QueryResult{
						Success:      true,
						Command:      cmd,
						Columns:      rs.Columns,
						Rows:         rs.Rows,
						Values:       rs.Values,
						RowsAffected: int64(len(rs.Rows)),
						Messages:     execRes.Logs,
					}
					if i == 0 {
						headRes = qr
						tailRes = qr
					} else {
						tailRes.Next = qr
						tailRes = qr
					}
				}
				portal.Result = headRes
			} else {
				portal.Result = &engine.QueryResult{
					Success:      true,
					Command:      cmd,
					Columns:      execRes.Columns,
					Rows:         execRes.Rows,
					Values:       execRes.Values,
					RowsAffected: execRes.RowsAffected,
					Messages:     execRes.Logs,
				}
			}
			portal.Pos = 0
			portal.Executed = true
		}

		// Fast-Path: Execute via unified PreparedPlan (SelectPlan or DMLPlan)
		if !portal.Executed && portal.Statement != nil && portal.Statement.Plan != nil && s.coordinator != nil {
			if res, handled, err := s.coordinator.ExecutePreparedNonVDBEPlan(sessID, portal.Statement.Plan, nil, portal.ParamValues, portal.Params); handled {
				if err != nil {
					_ = WriteErrorFromErr(conn, err)
					return
				}
				portal.Result = res
				portal.Pos = 0
				portal.Executed = true
			}
		}
	}

	if !portal.Executed {
		// Standard session SQL execution fallback
		if portal.Statement == nil {
			_ = WriteErrorWithCode(conn, fmt.Sprintf("portal %q has no bound statement", portalName), "34000")
			return
		}
		pTypes := portal.Statement.ParamTypes
		substitutedSQL := substituteParams(portal.Statement.Query, portal.Params, pTypes, portal.ParamValues)

		// Fast-Path for simple transaction control commands
		cleaned := stripSQLComments(substitutedSQL)
		trimmed := strings.TrimRight(strings.TrimSpace(cleaned), ";")
		upper := strings.ToUpper(strings.TrimSpace(trimmed))
		switch upper {
		case "BEGIN", "START TRANSACTION", "BEGIN WORK", "BEGIN TRANSACTION":
			if err := s.coordinator.BeginSessionTx(sessID, storage.TxOptions{}); err != nil {
				_ = WriteErrorFromErr(conn, err)
				return
			}
			_ = WriteCommandComplete(conn, "BEGIN")
			portal.Result = &engine.QueryResult{Success: true, Command: "BEGIN"}
			portal.Executed = true
			return

		case "COMMIT", "END", "COMMIT TRANSACTION", "COMMIT WORK":
			if err := s.coordinator.CommitSessionTx(sessID); err != nil {
				_ = WriteErrorFromErr(conn, err)
				return
			}
			_ = WriteCommandComplete(conn, "COMMIT")
			portal.Result = &engine.QueryResult{Success: true, Command: "COMMIT"}
			portal.Executed = true
			return

		case "ROLLBACK", "ABORT", "ROLLBACK TRANSACTION", "ROLLBACK WORK":
			if err := s.coordinator.RollbackSessionTx(sessID); err != nil && !errors.Is(err, storage.ErrNoActiveTx) {
				_ = WriteErrorFromErr(conn, err)
				return
			}
			_ = WriteCommandComplete(conn, "ROLLBACK")
			portal.Result = &engine.QueryResult{Success: true, Command: "ROLLBACK"}
			portal.Executed = true
			return
		}

		res, err := s.coordinator.ExecuteSessionSQL(sessID, substitutedSQL)
		if err != nil {
			log.Printf("[DEV][PGWire][ExecuteError] query=%s err=%v", substitutedSQL, err)
			_ = WriteErrorFromErr(conn, err)
			return
		}
		if s.DevMode() {
			log.Printf("[DEV][PGWire][ExecuteFallback] query=%s rows=%d cols=%v rows=%+v", substitutedSQL, res.RowCount(), res.Columns, res.Rows)
		}
		portal.Result = res
		portal.Pos = 0
		portal.Executed = true
	}

	res := portal.Result
	if res == nil {
		_ = WriteError(conn, "empty execution result")
		return
	}

	if len(res.Columns) == 0 || (portal.Statement != nil && portal.Statement.NoData) {
		if portal.Statement != nil {
			portal.Statement.NoData = true
		}
		cmd := res.Command
		if cmd == "" && portal.Statement != nil {
			cmd = portal.Statement.Query
		}
		_ = WriteCommandComplete(conn, formatPgCommandComplete(cmd, res.RowsAffected, res.RowCount()))

		if res.Next != nil {
			bw := getBufioWriter(conn)
			defer putBufioWriter(bw)
			defer func() { _ = bw.Flush() }()

			var queryForOIDs string
			if portal.Statement != nil {
				queryForOIDs = portal.Statement.Query
			}
			if sqlutil.HasPrefixKeyword(queryForOIDs, "EXEC") || sqlutil.HasPrefixKeyword(queryForOIDs, "CALL") {
				procName, _ := engine.ParseProcArgs(queryForOIDs)
				if procName != "" && s.catalog != nil {
					if procMeta, err := s.catalog.GetProcedure(procName); err == nil && procMeta != nil {
						queryForOIDs = procMeta.Body
					}
				}
			}

			for cur := res.Next; cur != nil; cur = cur.Next {
				if len(cur.Columns) > 0 {
					var curSampleRow map[string]any
					if len(cur.Rows) > 0 {
						curSampleRow = cur.Rows[0]
					}
					curOIDs := s.resolveColumnOIDsForSession(sessID, queryForOIDs, cur.Columns, curSampleRow)
			widenInt4OIDsForRows(curOIDs, cur.Columns, cur.Rows, cur.Values)
					curCols := make([]ColumnMeta, len(cur.Columns))
					for i, c := range cur.Columns {
						fmtCode := int16(0)
						if len(portal.ResultFormats) == 1 && portal.ResultFormats[0] == 1 {
							fmtCode = 1
						} else if i < len(portal.ResultFormats) && portal.ResultFormats[i] == 1 {
							fmtCode = 1
						}
						var oid int32 = 25
						if i < len(curOIDs) {
							oid = curOIDs[i]
						}
						curCols[i] = ColumnMeta{
							Name:     c,
							DataType: oid,
							Format:   fmtCode,
						}
					}
					_ = WriteRowDescription(bw, curCols)
					_ = bw.Flush()
					_ = writePgDataRows(bw, cur.Columns, curOIDs, portal.ResultFormats, cur.Rows, cur.Values, false)
					curTag := formatPgCommandComplete(cur.Command, cur.RowsAffected, len(cur.Rows))
					_ = WriteCommandComplete(bw, curTag)
				} else {
					curTag := formatPgCommandComplete(cur.Command, cur.RowsAffected, len(cur.Rows))
					_ = WriteCommandComplete(bw, curTag)
				}
			}
			_ = bw.Flush()
		}
		return
	}

	totalRows := res.RowCount()
	startIdx := portal.Pos
	endIdx := totalRows

	if maxRows > 0 {
		if startIdx+int(maxRows) < totalRows {
			endIdx = startIdx + int(maxRows)
		}
	}

	var batchRows []map[string]any
	var batchVals [][]any
	if startIdx < totalRows {
		if len(res.Rows) == totalRows {
			batchRows = res.Rows[startIdx:endIdx]
		}
		if len(res.Values) == totalRows {
			batchVals = res.Values[startIdx:endIdx]
		}
		portal.Pos = endIdx
	}

	var sampleRow map[string]any
	if len(res.Rows) > 0 {
		sampleRow = res.Rows[0]
	}
	var sampleVals []any
	if len(res.Values) > 0 {
		sampleVals = res.Values[0]
	}
	var queryForOIDs string
	if portal.Statement != nil {
		queryForOIDs = portal.Statement.Query
	}
	if sqlutil.HasPrefixKeyword(queryForOIDs, "EXEC") || sqlutil.HasPrefixKeyword(queryForOIDs, "CALL") {
		procName, _ := engine.ParseProcArgs(queryForOIDs)
		if procName != "" && s.catalog != nil {
			if procMeta, err := s.catalog.GetProcedure(procName); err == nil && procMeta != nil {
				queryForOIDs = procMeta.Body
			}
		}
	}

	var colOIDs []int32
	if portal.Statement != nil && len(portal.Statement.ColumnOIDs) == len(res.Columns) {
		colOIDs = portal.Statement.ColumnOIDs
	} else {
		colOIDs = s.resolveColumnOIDsWithTypesForSession(sessID, queryForOIDs, res.Columns, res.ColumnTypes, sampleRow, sampleVals)
		widenInt4OIDsForRows(colOIDs, res.Columns, batchRows, batchVals)
		if portal.Statement != nil && len(colOIDs) > 0 {
			portal.Statement.ColumnOIDs = colOIDs
			portal.Statement.ColumnNames = res.Columns
		}
	}

	bw := getBufioWriter(conn)
	defer putBufioWriter(bw)
	defer func() { _ = bw.Flush() }()
	if err := writePgDataRows(bw, res.Columns, colOIDs, portal.ResultFormats, batchRows, batchVals, s.DevMode()); err != nil {
		return
	}

	// 3. If there are still rows remaining and maxRows > 0, send PortalSuspended ('s')
	if maxRows > 0 && portal.Pos < totalRows {
		_ = bw.Flush()
		_ = WritePortalSuspended(conn)
		return
	}

	// 4. All rows delivered for initial result set; send CommandComplete ('C')
	tag := formatPgCommandComplete(res.Command, res.RowsAffected, totalRows)
	_ = WriteCommandComplete(bw, tag)

	// 5. If this portal execution produced multiple sequential result sets (e.g. stored procedure with multiple SELECTs),
	// stream each subsequent result set: RowDescription ('T') -> DataRow ('D') -> CommandComplete ('C')
	for cur := res.Next; cur != nil; cur = cur.Next {
		if len(cur.Columns) > 0 {
			var curSampleRow map[string]any
			if len(cur.Rows) > 0 {
				curSampleRow = cur.Rows[0]
			}
			curOIDs := s.resolveColumnOIDsForSession(sessID, queryForOIDs, cur.Columns, curSampleRow)
			widenInt4OIDsForRows(curOIDs, cur.Columns, cur.Rows, cur.Values)
			curCols := make([]ColumnMeta, len(cur.Columns))
			for i, c := range cur.Columns {
				fmtCode := int16(0)
				if len(portal.ResultFormats) == 1 && portal.ResultFormats[0] == 1 {
					fmtCode = 1
				} else if i < len(portal.ResultFormats) && portal.ResultFormats[i] == 1 {
					fmtCode = 1
				}
				var oid int32 = 25
				if i < len(curOIDs) {
					oid = curOIDs[i]
				}
				curCols[i] = ColumnMeta{
					Name:     c,
					DataType: oid,
					Format:   fmtCode,
				}
			}
			_ = WriteRowDescription(bw, curCols)
			_ = bw.Flush()
			if err := writePgDataRows(bw, cur.Columns, curOIDs, portal.ResultFormats, cur.Rows, cur.Values, false); err != nil {
				return
			}
			curTag := formatPgCommandComplete(cur.Command, cur.RowsAffected, len(cur.Rows))
			_ = WriteCommandComplete(bw, curTag)
		} else {
			curTag := formatPgCommandComplete(cur.Command, cur.RowsAffected, len(cur.Rows))
			_ = WriteCommandComplete(bw, curTag)
		}
	}

	_ = bw.Flush()
}

func (s *Server) writeExecutionResult(conn net.Conn, res *runtime.ExecutionResult, query string, resultFormats []int16, stmt *PreparedStatement) {
	if len(res.Columns) > 0 {
		var colOIDs []int32
		if stmt != nil && len(stmt.ColumnOIDs) == len(res.Columns) {
			colOIDs = stmt.ColumnOIDs
		} else {
			var sampleRow map[string]any
			if len(res.Rows) > 0 {
				sampleRow = res.Rows[0]
			}
			var sampleVals []any
			if len(res.Values) > 0 {
				sampleVals = res.Values[0]
			}
			colOIDs = s.resolveColumnOIDsWithVals(query, res.Columns, sampleRow, sampleVals)
			widenInt4OIDsForRows(colOIDs, res.Columns, res.Rows, res.Values)
		}

		bw := getBufioWriter(conn)
		defer putBufioWriter(bw)
		defer func() { _ = bw.Flush() }()
		if err := writePgDataRows(bw, res.Columns, colOIDs, resultFormats, res.Rows, res.Values, false); err != nil {
			return
		}
		rowCnt := res.RowCount()
		cmd := query
		if sqlutil.HasPrefixKeyword(cmd, "FETCH") {
			cmd = fmt.Sprintf("FETCH %d", rowCnt)
		}
		_ = WriteCommandComplete(bw, formatPgCommandComplete(cmd, int64(rowCnt), rowCnt))
		_ = bw.Flush()
		return
	}
	rowCnt := res.RowCount()
	rowsCount := int64(rowCnt)
	if rowsCount == 0 && res.RowsAffected > 0 {
		rowsCount = res.RowsAffected
	}
	_ = WriteCommandComplete(conn, formatPgCommandComplete(query, rowsCount, rowCnt))
}

func (s *Server) handleClose(conn net.Conn, payload []byte, statements *PreparedStatementCache, portals map[string]*Portal) {
	if len(payload) >= 2 {
		targetType := payload[0]
		targetName := string(bytes.TrimRight(payload[1:], "\x00"))
		if targetType == 'S' {
			statements.Delete(targetName)
		} else if targetType == 'P' {
			delete(portals, targetName)
		}
	}
	_ = WriteCloseComplete(conn)
}

func (s *Server) runAndWriteQuery(conn net.Conn, query string, writeRowDesc bool, sessID string) bool {
	return s.runAndWriteQueryWithFormats(conn, query, writeRowDesc, sessID, nil)
}

func stripSQLComments(query string) string {
	var sb strings.Builder
	sb.Grow(len(query))
	i := 0
	n := len(query)
	for i < n {
		if query[i] == '\'' {
			// Skip string literals without touching comments inside quotes
			sb.WriteByte('\'')
			i++
			for i < n && query[i] != '\'' {
				if query[i] == '\\' && i+1 < n {
					sb.WriteByte('\\')
					i++
				}
				sb.WriteByte(query[i])
				i++
			}
			if i < n {
				sb.WriteByte('\'')
				i++
			}
			continue
		}
		if i+1 < n && query[i] == '/' && query[i+1] == '*' {
			end := strings.Index(query[i+2:], "*/")
			if end != -1 {
				i += end + 4
			} else {
				break
			}
			continue
		}
		if i+1 < n && query[i] == '-' && query[i+1] == '-' {
			end := strings.IndexByte(query[i+2:], '\n')
			if end != -1 {
				i += end + 3
				sb.WriteByte('\n')
			} else {
				break
			}
			continue
		}
		sb.WriteByte(query[i])
		i++
	}
	return strings.TrimSpace(sb.String())
}

func (s *Server) runAndWriteQueryWithFormats(conn net.Conn, query string, writeRowDesc bool, sessID string, resultFormats []int16) bool {
	cleaned := stripSQLComments(query)
	if cleaned == "" || cleaned == ";" {
		if s.DevMode() {
			log.Printf("[DEV][PGWire][EmptyQuery] responding with EmptyQueryResponse ('I')")
		}
		_ = WriteEmptyQueryResponse(conn)
		return false
	}
	trimmed := cleaned
	upper := strings.ToUpper(trimmed)

	// Builtin pg check
	if isStandaloneVersionQuery(upper) {
		if s.coordinator != nil && s.coordinator.GetSessionTxStatus(sessID) == 'E' {
			_ = WriteErrorWithCode(conn, "current transaction is aborted, commands ignored until end of transaction block", "25P02")
			return false
		}
		cols := []ColumnMeta{{Name: "version", DataType: 25}}
		if writeRowDesc {
			_ = WriteRowDescription(conn, cols)
		}
		_ = WriteDataRow(conn, []string{"PostgreSQL 15.0 (LionSQL OLTP & Stored Procedure Server)"})
		_ = WriteCommandComplete(conn, "SELECT 1")
		return false
	}

	// Healthcheck / ping short-circuit (SELECT 1)
	if isSelectOne(strings.TrimRight(upper, ";")) {
		if s.coordinator.GetSessionTxStatus(sessID) == 'E' {
			_ = WriteError(conn, "current transaction is aborted, commands ignored until end of transaction block")
			return false
		}
		cols := []ColumnMeta{{Name: "?column?", DataType: 23}}
		if writeRowDesc {
			_ = WriteRowDescription(conn, cols)
		}
		_ = WriteDataRow(conn, []string{"1"})
		_ = WriteCommandComplete(conn, "SELECT 1")
		return false
	}

	if sessID == "" {
		sessID = "default"
	}

	// Fast-Path: Direct Point Lookup on single PK with literal value (Simple Query Protocol)
	if s.coordinator != nil && s.engine != nil {
		if cand := engine.ParsePointLookupCandidate(trimmed); cand != nil && cand.LiteralValue != "" {
			if s.coordinator.GetSessionTxStatus(sessID) == 'E' {
				_ = WriteError(conn, "current transaction is aborted, commands ignored until end of transaction block")
				return false
			}
			var pkVal storage.Value
			valPart := cand.LiteralValue
			if strings.HasPrefix(valPart, "'") && strings.HasSuffix(valPart, "'") && len(valPart) >= 2 {
				sVal := valPart[1 : len(valPart)-1]
				sVal = strings.ReplaceAll(sVal, "''", "'")
				pkVal = storage.StringValue(sVal)
			} else if iVal, err := strconv.ParseInt(valPart, 10, 64); err == nil {
				pkVal = storage.IntValue(iVal)
			}
			if pkVal.Type != storage.TypeUnknown {
				if sch, err := s.engine.GetTable(cand.TableName); err == nil && sch != nil && sch.HasPrimaryKey() && !sch.IsCompositePK() {
					if pkCol, _ := sch.PrimaryKeyColumn(); pkCol != nil && strings.EqualFold(pkCol.Name, cand.PKColumn) {
						type pointLookupWithSchemaExecutor interface {
							ExecutePointLookupWithSchema(sessID string, tableName string, schema *storage.TableSchema, pkVal storage.Value, projections []string) (*engine.QueryResult, error)
						}
						var res *engine.QueryResult
						var lookupErr error
						if withSchema, ok := s.coordinator.(pointLookupWithSchemaExecutor); ok {
							res, lookupErr = withSchema.ExecutePointLookupWithSchema(sessID, cand.TableName, sch, pkVal, cand.Projections)
						} else {
							res, lookupErr = s.coordinator.ExecutePointLookup(sessID, cand.TableName, pkVal, cand.Projections)
						}
						if lookupErr == nil && res != nil {
							txStatus := s.coordinator.GetSessionTxStatus(sessID)
							if res.Next == nil {
								if err := s.writeCombinedPointLookupResult(conn, res, trimmed, writeRowDesc, resultFormats, txStatus); err == nil {
									return true
								}
							}
							return s.writeQueryResult(conn, res, trimmed, writeRowDesc, resultFormats, txStatus)
						}
					}
				}
			}
		}
	}

	res, err := s.coordinator.ExecuteSessionSQL(sessID, trimmed)
	if err != nil {
		log.Printf("[DEV][PGWire][Error] query=%s err=%v", trimmed, err)
		_ = WriteErrorFromErr(conn, err)
		return false
	}
	if s.DevMode() {
		log.Printf("[DEV][PGWire][Success] query=%s cols=%v rows=%d duration=%dµs", trimmed, res.Columns, res.RowCount(), res.DurationUS)
	}

	return s.writeQueryResult(conn, res, trimmed, writeRowDesc, resultFormats, s.coordinator.GetSessionTxStatus(sessID))
}

func (s *Server) writeCombinedPointLookupResult(
	conn io.Writer,
	res *engine.QueryResult,
	query string,
	writeRowDesc bool,
	resultFormats []int16,
	txStatus byte,
) error {
	bp := getPgChunkBuf()
	buf := (*bp)[:0]

	var colOIDs []int32
	if len(res.Columns) > 0 {
		var sampleRow map[string]any
		if len(res.Rows) > 0 {
			sampleRow = res.Rows[0]
		}
		var sampleVals []any
		if len(res.Values) > 0 {
			sampleVals = res.Values[0]
		}
		colOIDs = s.resolveColumnOIDsWithTypes(query, res.Columns, res.ColumnTypes, sampleRow, sampleVals)
		widenInt4OIDsForRows(colOIDs, res.Columns, res.Rows, res.Values)
	}

	if writeRowDesc && len(res.Columns) > 0 {
		cols := make([]ColumnMeta, len(res.Columns))
		for i, c := range res.Columns {
			fmtCode := int16(0)
			if len(resultFormats) == 1 && resultFormats[0] == 1 {
				fmtCode = 1
			} else if i < len(resultFormats) && resultFormats[i] == 1 {
				fmtCode = 1
			}
			var oid int32 = 25
			if i < len(colOIDs) {
				oid = colOIDs[i]
			}
			cols[i] = ColumnMeta{Name: c, DataType: oid, Format: fmtCode}
		}
		buf = appendRowDescription(buf, cols)
	}

	rowCnt := res.RowCount()
	if rowCnt > 0 {
		var sampleRow map[string]any
		if len(res.Rows) > 0 {
			sampleRow = res.Rows[0]
		}
		var rowVals []any
		if len(res.Values) > 0 {
			rowVals = res.Values[0]
		}
		buf = appendDataRowFromRow(buf, res.Columns, colOIDs, resultFormats, sampleRow, rowVals)
	}

	cmdTag := res.Command
	if cmdTag == "" {
		cmdTag = fmt.Sprintf("SELECT %d", rowCnt)
	}
	tag := formatPgCommandComplete(cmdTag, res.RowsAffected, rowCnt)
	buf = appendCommandComplete(buf, tag)

	buf = appendReadyForQuery(buf, txStatus)

	_, err := conn.Write(buf)
	*bp = buf[:0]
	putPgChunkBuf(bp)
	return err
}

func (s *Server) writeQueryResult(conn io.Writer, res *engine.QueryResult, query string, writeRowDesc bool, resultFormats []int16, txStatus byte) bool {
	bp := getPgChunkBuf()
	buf := (*bp)[:0]
	defer func() {
		*bp = buf[:0]
		putPgChunkBuf(bp)
	}()

	rowsInChunk := 0
	flushIfNeeded := func() error {
		if len(buf) >= pgStreamFlushBytes || rowsInChunk >= pgStreamFlushRows {
			if _, err := conn.Write(buf); err != nil {
				return err
			}
			buf = buf[:0]
			rowsInChunk = 0
		}
		return nil
	}

	for cur := res; cur != nil; cur = cur.Next {
		rowCnt := cur.RowCount()
		if len(cur.Columns) > 0 {
			var sampleRow map[string]any
			if len(cur.Rows) > 0 {
				sampleRow = cur.Rows[0]
			}
			var sampleVals []any
			if len(cur.Values) > 0 {
				sampleVals = cur.Values[0]
			}
			colOIDs := s.resolveColumnOIDsWithVals(query, cur.Columns, sampleRow, sampleVals)

			if writeRowDesc {
				cols := make([]ColumnMeta, len(cur.Columns))
				for i, c := range cur.Columns {
					fmtCode := int16(0)
					if len(resultFormats) == 1 && resultFormats[0] == 1 {
						fmtCode = 1
					} else if i < len(resultFormats) && resultFormats[i] == 1 {
						fmtCode = 1
					}
					var oid int32 = 25
					if i < len(colOIDs) {
						oid = colOIDs[i]
					}
					cols[i] = ColumnMeta{Name: c, DataType: oid, Format: fmtCode}
				}
				buf = appendRowDescription(buf, cols)
			}

			for rIdx := 0; rIdx < rowCnt; rIdx++ {
				var row map[string]any
				if rIdx < len(cur.Rows) {
					row = cur.Rows[rIdx]
				}
				var rowVals []any
				if rIdx < len(cur.Values) {
					rowVals = cur.Values[rIdx]
				}
				buf = appendDataRowFromRow(buf, cur.Columns, colOIDs, resultFormats, row, rowVals)
				rowsInChunk++
				if err := flushIfNeeded(); err != nil {
					return false
				}
			}

			cmd := cur.Command
			if cmd == "" {
				cmd = fmt.Sprintf("SELECT %d", rowCnt)
			}
			tag := formatPgCommandComplete(cmd, cur.RowsAffected, rowCnt)
			buf = appendCommandComplete(buf, tag)
		} else {
			cmd := cur.Command
			if cmd == "" {
				cmd = query
			}
			buf = appendCommandComplete(buf, formatPgCommandComplete(cmd, cur.RowsAffected, rowCnt))
		}
	}

	if txStatus != 0 {
		buf = appendReadyForQuery(buf, txStatus)
	}
	if len(buf) > 0 {
		if _, err := conn.Write(buf); err != nil {
			return false
		}
	}
	return txStatus != 0
}

func cleanColumnIdentifier(s string) string {
	s = strings.TrimSpace(s)
	if _, ident, ok := proc.ParseQualifiedIdent(s); ok {
		return ident
	}
	if strings.Contains(s, "(") || strings.Contains(s, ")") {
		return s
	}
	s = strings.Trim(s, "[]\"'`()")
	return strings.TrimSpace(s)
}

func (s *Server) buildQueryTableAliasMap(query string) map[string]*storage.TableSchema {
	aliasMap := make(map[string]*storage.TableSchema)
	if s == nil || s.engine == nil || query == "" {
		return aliasMap
	}
	l := proc.AcquireLexer(query)
	defer proc.ReleaseLexer(l)

	var toks []proc.Token
	for {
		tok := l.NextToken()
		if tok.Type == proc.TokenEOF {
			break
		}
		toks = append(toks, tok)
	}

	isClauseStop := func(t proc.Token) bool {
		if t.Type == proc.TokenWhere || t.Type == proc.TokenOn || t.Type == proc.TokenJoin ||
			t.Type == proc.TokenInner || t.Type == proc.TokenLeft || t.Type == proc.TokenRight ||
			t.Type == proc.TokenFull || t.Type == proc.TokenCross || t.Type == proc.TokenGroup ||
			t.Type == proc.TokenOrder || t.Type == proc.TokenHaving || t.Type == proc.TokenLimit ||
			t.Type == proc.TokenSet || t.Type == proc.TokenRParen ||
			t.Type == proc.TokenSemicolon {
			return true
		}
		u := strings.ToUpper(t.Literal)
		return u == "UNION" || u == "USING" || u == "EXCEPT" || u == "INTERSECT" || u == "NATURAL" || u == "OUTER" || u == "OFFSET" || u == "FETCH"
	}

	lookupSchema := func(name string) *storage.TableSchema {
		clean := cleanColumnIdentifier(name)
		if t, err := s.engine.GetTable(clean); err == nil && t != nil {
			return t
		}
		if t, err := s.engine.GetTable(strings.ToLower(clean)); err == nil && t != nil {
			return t
		}
		return nil
	}

	for i := 0; i < len(toks); i++ {
		if toks[i].Type != proc.TokenFrom && toks[i].Type != proc.TokenJoin {
			continue
		}
		i++
		if i >= len(toks) || toks[i].Type == proc.TokenLParen {
			continue
		}
		tblName := toks[i].Literal
		if i+2 < len(toks) && toks[i+1].Literal == "." {
			tblName = toks[i+2].Literal
			i += 2
		}
		sch := lookupSchema(tblName)
		if sch != nil {
			aliasMap[strings.ToLower(cleanColumnIdentifier(tblName))] = sch
		}
		if i+1 < len(toks) && toks[i+1].Type == proc.TokenAs {
			i++
		}
		if i+1 < len(toks) && toks[i+1].Type == proc.TokenIdent && !isClauseStop(toks[i+1]) {
			alias := strings.ToLower(cleanColumnIdentifier(toks[i+1].Literal))
			if sch != nil && alias != "" {
				aliasMap[alias] = sch
			}
		}
	}
	return aliasMap
}

func resolveQualifiedColOID(rawExpr string, aliasMap map[string]*storage.TableSchema) (int32, bool) {
	if len(aliasMap) == 0 {
		return 0, false
	}
	qual, colName, ok := proc.ParseQualifiedIdent(rawExpr)
	if !ok || qual == "" || colName == "" {
		return 0, false
	}
	tblAlias := strings.ToLower(qual)
	if sch, ok := aliasMap[tblAlias]; ok && sch != nil {
		for _, c := range sch.Columns {
			if strings.EqualFold(c.Name, colName) {
				return columnToPgOID(c), true
			}
		}
	}
	return 0, false
}

func widenInt4OIDsForRows(colOIDs []int32, colNames []string, rows []map[string]any, vals [][]any) {
	if len(colOIDs) == 0 || len(colNames) == 0 {
		return
	}
	for i := range colOIDs {
		if colOIDs[i] != 23 {
			continue
		}
		if len(vals) > 0 {
			for r := range vals {
				if i < len(vals[r]) && vals[r][i] != nil && inferPgOID(vals[r][i]) == 20 {
					colOIDs[i] = 20
					break
				}
			}
			continue
		}
		if i < len(colNames) {
			name := colNames[i]
			clean := cleanColumnIdentifier(name)
			for _, row := range rows {
				v := getRowValue(row, name)
				if v == nil {
					v = getRowValue(row, clean)
				}
				if v != nil && inferPgOID(v) == 20 {
					colOIDs[i] = 20
					break
				}
			}
		}
	}
}

func (s *Server) resolveColumnOIDs(query string, colNames []string, sampleRow map[string]any) []int32 {
	return s.resolveColumnOIDsWithTypesForSession("", query, colNames, nil, sampleRow, nil)
}

func (s *Server) resolveColumnOIDsForSession(sessID, query string, colNames []string, sampleRow map[string]any) []int32 {
	return s.resolveColumnOIDsWithTypesForSession(sessID, query, colNames, nil, sampleRow, nil)
}

func (s *Server) resolveColumnOIDsWithVals(query string, colNames []string, sampleRow map[string]any, sampleVals []any) []int32 {
	return s.resolveColumnOIDsWithTypesForSession("", query, colNames, nil, sampleRow, sampleVals)
}

func (s *Server) resolveColumnOIDsWithTypes(query string, colNames []string, colTypes []storage.DataType, sampleRow map[string]any, sampleVals []any) []int32 {
	return s.resolveColumnOIDsWithTypesForSession("", query, colNames, colTypes, sampleRow, sampleVals)
}

// extractInnerAliasExprs resolves alias->rawExpr mappings from a derived subquery
// `FROM (SELECT ... AS alias) sub` or a single view's SELECT body so outer queries
// preserve exact PG OIDs (such as int2 21 and int8 20) across projections and views.
func (s *Server) extractInnerAliasExprs(fromRest string) map[string]string {
	rest := strings.TrimSpace(fromRest)
	if rest == "" {
		return nil
	}
	var innerSQL string
	if strings.HasPrefix(rest, "(") {
		closeIdx := sqlutil.FindMatchingParen(rest, 0)
		if closeIdx <= 1 {
			return nil
		}
		innerSQL = strings.TrimSpace(rest[1:closeIdx])
	} else {
		// Single table/view name before any JOIN/WHERE/GROUP/ORDER/LIMIT/semicolon
		tok := proc.NewLexer(rest).NextToken()
		if tok.Type != proc.TokenIdent || tok.Literal == "" {
			return nil
		}
		if s.catalog != nil {
			if v, err := s.catalog.GetView(cleanColumnIdentifier(tok.Literal)); err == nil && v != nil {
				innerSQL = strings.TrimSpace(v.Query)
			}
		}
	}
	if !sqlutil.HasPrefixKeyword(innerSQL, "SELECT") {
		return nil
	}
	fIdx := sqlutil.FindTopLevelKeyword(innerSQL, "FROM")
	if fIdx == -1 {
		fIdx = len(innerSQL)
	}
	if fIdx <= 6 {
		return nil
	}
	sPart := strings.TrimSpace(innerSQL[6:fIdx])
	if sqlutil.HasPrefixKeyword(sPart, "DISTINCT") {
		sPart = strings.TrimSpace(sPart[8:])
	}
	out := make(map[string]string)
	for _, rc := range sqlutil.SplitTopLevel(sPart, ',') {
		rc = strings.TrimSpace(rc)
		if e, alias, hasAs := sqlutil.SplitAsAlias(rc); hasAs {
			out[strings.ToLower(cleanColumnIdentifier(alias))] = strings.TrimSpace(e)
		}
	}
	return out
}

func (s *Server) getTableForSessionOrEngine(sessID, rawTbl string) (*storage.TableSchema, error) {
	if s.coordinator != nil && sessID != "" {
		if t, err := s.coordinator.GetTableForSession(sessID, rawTbl); err == nil && t != nil {
			return t, nil
		}
	}
	cleanTbl := cleanColumnIdentifier(rawTbl)
	if s.coordinator != nil {
		if t, err := s.coordinator.GetTableForSession(sessID, cleanTbl); err == nil && t != nil {
			return t, nil
		}
	}
	if t, err := s.engine.GetTable(cleanTbl); err == nil && t != nil {
		return t, nil
	}
	return s.engine.GetTable(strings.ToLower(cleanTbl))
}

func (s *Server) resolveColumnOIDsWithTypesForSession(sessID, query string, colNames []string, colTypes []storage.DataType, sampleRow map[string]any, sampleVals []any) []int32 {
	oids := make([]int32, len(colNames))
	tables := make([]*storage.TableSchema, 0)

	qc := proc.ExtractQueryCharacteristics(query)
	seenTbls := make(map[string]bool, len(qc.TargetTables))
	for _, tblName := range qc.TargetTables {
		if t, err := s.getTableForSessionOrEngine(sessID, tblName); err == nil && t != nil {
			tables = append(tables, t)
			seenTbls[strings.ToLower(t.Name)] = true
		}
	}
	// Also scan nested subqueries / CTEs for FROM/JOIN table references using deterministic lexer (Invariant 12).
	lex := proc.NewLexer(query)
	var prevTok proc.Token
	for {
		tok := lex.NextToken()
		if tok.Type == proc.TokenEOF {
			break
		}
		if (prevTok.Type == proc.TokenFrom || prevTok.Type == proc.TokenJoin ||
			strings.EqualFold(prevTok.Literal, "FROM") || strings.EqualFold(prevTok.Literal, "JOIN")) &&
			tok.Type == proc.TokenIdent {
			cand := tok.Literal
			if !seenTbls[strings.ToLower(cand)] {
				if t, err := s.getTableForSessionOrEngine(sessID, cand); err == nil && t != nil {
					tables = append(tables, t)
					seenTbls[strings.ToLower(t.Name)] = true
				}
			}
		}
		prevTok = tok
	}

	var rawProjExprs []string
	var innerAliasExprs map[string]string
	trimmedQ := strings.TrimSpace(query)
	if sqlutil.HasPrefixKeyword(trimmedQ, "WITH") {
		if _, mainQ := planner.ParseCTEs(trimmedQ); strings.TrimSpace(mainQ) != "" {
			trimmedQ = strings.TrimSpace(mainQ)
		}
	}
	if sqlutil.HasPrefixKeyword(trimmedQ, "SELECT") {
		fIdx := sqlutil.FindTopLevelKeyword(trimmedQ, "FROM")
		if fIdx == -1 {
			fIdx = len(trimmedQ)
		}
		if fIdx > 6 {
			sPart := strings.TrimSpace(trimmedQ[6:fIdx])
			if sqlutil.HasPrefixKeyword(sPart, "DISTINCT") {
				sPart = strings.TrimSpace(sPart[8:])
			}
			for _, rc := range sqlutil.SplitTopLevel(sPart, ',') {
				rc = strings.TrimSpace(rc)
				if e, _, hasAs := sqlutil.SplitAsAlias(rc); hasAs {
					rc = strings.TrimSpace(e)
				}
				rawProjExprs = append(rawProjExprs, rc)
			}
		}
		if fIdx < len(trimmedQ) {
			innerAliasExprs = s.extractInnerAliasExprs(trimmedQ[fIdx+4:])
		}
	}

	aliasMap := s.buildQueryTableAliasMap(query)
	for i, colName := range colNames {
		var oid int32 = 0
		cleanCol := cleanColumnIdentifier(colName)
		if len(rawProjExprs) == len(colNames) && i < len(rawProjExprs) {
			if qOID, ok := resolveQualifiedColOID(rawProjExprs[i], aliasMap); ok {
				oid = qOID
			}
		}
		if oid == 0 {
			if qOID, ok := resolveQualifiedColOID(colName, aliasMap); ok {
				oid = qOID
			}
		}
		bareCol := cleanCol
		if _, ident, ok := proc.ParseQualifiedIdent(bareCol); ok {
			bareCol = ident
		}
		if oid == 0 {
			for _, t := range tables {
				for _, c := range t.Columns {
					if strings.EqualFold(c.Name, cleanCol) || strings.EqualFold(c.Name, bareCol) || strings.EqualFold(c.Name, colName) {
						oid = columnToPgOID(c)
						break
					}
				}
				if oid != 0 {
					break
				}
			}
		}
		if oid == 0 && i < len(colTypes) && colTypes[i] != storage.TypeUnknown {
			oid = typeToPgOID(colTypes[i])
			if len(rawProjExprs) == len(colNames) && i < len(rawProjExprs) {
				exprOID := inferExprPgOID(rawProjExprs[i], cleanCol, nil, tables, 0)
				if (oid == 25 || oid == 1043) && (exprOID == 114 || exprOID == 3802) {
					oid = exprOID
				} else if oid == 23 && (exprOID == 20 || exprOID == 21) {
					oid = exprOID
				}
			}
			if oid == 23 && len(innerAliasExprs) > 0 {
				key := strings.ToLower(cleanCol)
				innerExpr, ok := innerAliasExprs[key]
				if !ok {
					innerExpr, ok = innerAliasExprs[strings.ToLower(bareCol)]
				}
				if ok {
					if exprOID := inferExprPgOID(innerExpr, cleanCol, nil, tables, 0); exprOID == 20 || exprOID == 21 {
						oid = exprOID
					}
				}
			}
		}
		if oid == 0 {
			switch strings.ToLower(cleanCol) {
			case "oid", "typelem", "typbasetype", "typrelid", "relnamespace", "attrelid", "conrelid":
				oid = 26
			case "typlen", "attlen":
				oid = 21
			case "typbyval", "typisdefined", "typispreferred", "attnotnull", "condeferrable", "exists":
				oid = 16
			case "typtype", "typcategory", "relkind", "contype":
				oid = 18
			case "typtypmod", "attnum", "numeric_version":
				oid = 23
			case "to_regclass", "regclass":
				oid = 2205 // regclass
			}
		}
		if oid == 0 && i < len(rawProjExprs) {
			if exprOID := inferExprPgOID(rawProjExprs[i], cleanCol, nil, tables, 0); exprOID != 25 {
				oid = exprOID
			}
		}
		if oid == 0 {
			if sqlutil.HasPrefixKeyword(cleanCol, "COUNT") || strings.EqualFold(cleanCol, "COUNT") {
				oid = 20 // int8
			} else if sampleRow != nil {
				val := getRowValue(sampleRow, colName)
				if val == nil {
					val = getRowValue(sampleRow, cleanCol)
				}
				if val != nil {
					oid = inferPgOID(val)
				}
			} else if i < len(sampleVals) && sampleVals[i] != nil {
				oid = inferPgOID(sampleVals[i])
			}
			if oid == 0 {
				oid = 25 // text
			}
		}
		if oid == 20 || oid == 23 {
			var sv any
			if i < len(sampleVals) {
				sv = sampleVals[i]
			} else if sampleRow != nil {
				sv = getRowValue(sampleRow, colName)
				if sv == nil {
					sv = getRowValue(sampleRow, cleanCol)
				}
			}
			if sv != nil {
				if isOverflowNumericSample(sv) {
					oid = 1700
				} else if oid == 23 && inferPgOID(sv) == 20 {
					oid = 20
				}
			}
		}
		oids[i] = oid
	}
	return oids
}

func isOverflowNumericSample(v any) bool {
	switch x := v.(type) {
	case storage.Decimal:
		return true
	case *storage.Decimal:
		return x != nil
	case storage.Value:
		return x.Type == storage.TypeDecimal && !x.IsNull
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return false
		}
		if _, err := strconv.ParseInt(s, 10, 64); err == nil {
			return false
		}
		_, err := strconv.ParseFloat(s, 64)
		return err == nil
	}
	return false
}

func isStandaloneVersionQuery(query string) bool {
	trimmed := strings.TrimRight(strings.TrimSpace(query), ";")
	if strings.EqualFold(trimmed, "SELECT VERSION()") ||
		strings.EqualFold(trimmed, "SELECT PG_CATALOG.VERSION()") ||
		strings.EqualFold(trimmed, "SELECT @@VERSION") ||
		strings.EqualFold(trimmed, "VALUES(VERSION())") ||
		strings.EqualFold(trimmed, "VALUES(PG_CATALOG.VERSION())") {
		return true
	}
	if sqlutil.HasPrefixKeyword(trimmed, "SELECT") &&
		sqlutil.FindTopLevelChar(trimmed, ',') == -1 &&
		!sqlutil.ContainsKeyword(trimmed, "FROM", false) &&
		!sqlutil.ContainsKeyword(trimmed, "WHERE", false) {
		rem := strings.TrimSpace(trimmed[6:])
		if strings.EqualFold(rem, "VERSION()") || strings.EqualFold(rem, "PG_CATALOG.VERSION()") || strings.EqualFold(rem, "@@VERSION") {
			return true
		}
	}
	return false
}

func decodeBinaryArray(b []byte, arrayOID int32) string {
	if len(b) < 12 {
		return "{}"
	}
	r := bytes.NewReader(b)
	var ndims, hasNull, elemType int32
	if err := binary.Read(r, binary.BigEndian, &ndims); err != nil {
		return "{}"
	}
	if err := binary.Read(r, binary.BigEndian, &hasNull); err != nil {
		return "{}"
	}
	if err := binary.Read(r, binary.BigEndian, &elemType); err != nil {
		return "{}"
	}
	if ndims <= 0 || ndims > 6 {
		return "{}"
	}
	// Support multi-dimensional headers by computing total element count across dimensions.
	totalElems := int64(1)
	for d := 0; d < int(ndims); d++ {
		var dim, lbound int32
		if err := binary.Read(r, binary.BigEndian, &dim); err != nil {
			return "{}"
		}
		if err := binary.Read(r, binary.BigEndian, &lbound); err != nil {
			return "{}"
		}
		if dim <= 0 || dim > 100000 {
			return "{}"
		}
		totalElems *= int64(dim)
		if totalElems > 100000 {
			return "{}"
		}
	}

	if elemType == 0 {
		switch arrayOID {
		case 1007:
			elemType = 23
		case 1016:
			elemType = 20
		case 1005:
			elemType = 21
		case 1000:
			elemType = 16
		case 1021:
			elemType = 700
		case 1022:
			elemType = 701
		case 1231:
			elemType = 1700
		case 2951:
			elemType = 2950
		case 1028:
			elemType = 26
		default:
			elemType = 25
		}
	}

	if totalElems*4 > int64(r.Len()) {
		return "{}"
	}
	elements := make([]string, 0, totalElems)
	nulls := make([]bool, 0, totalElems)
	for i := int64(0); i < totalElems; i++ {
		var elemLen int32
		if err := binary.Read(r, binary.BigEndian, &elemLen); err != nil {
			break
		}
		if elemLen == -1 {
			elements = append(elements, "")
			nulls = append(nulls, true)
			continue
		}
		if elemLen < 0 || int(elemLen) > r.Len() {
			break
		}
		elemBytes := make([]byte, elemLen)
		if _, err := io.ReadFull(r, elemBytes); err != nil {
			break
		}
		var elemStr string
		switch elemType {
		case 23: // INT4
			if len(elemBytes) == 4 {
				elemStr = strconv.FormatInt(int64(int32(binary.BigEndian.Uint32(elemBytes))), 10)
			} else {
				elemStr = string(elemBytes)
			}
		case 26: // OID
			if len(elemBytes) == 4 {
				elemStr = strconv.FormatUint(uint64(binary.BigEndian.Uint32(elemBytes)), 10)
			} else {
				elemStr = string(elemBytes)
			}
		case 20: // INT8
			if len(elemBytes) == 8 {
				elemStr = strconv.FormatInt(int64(binary.BigEndian.Uint64(elemBytes)), 10)
			} else {
				elemStr = string(elemBytes)
			}
		case 21: // INT2
			if len(elemBytes) == 2 {
				elemStr = strconv.FormatInt(int64(int16(binary.BigEndian.Uint16(elemBytes))), 10)
			} else {
				elemStr = string(elemBytes)
			}
		case 16: // BOOL
			if len(elemBytes) == 1 {
				if elemBytes[0] != 0 {
					elemStr = "true"
				} else {
					elemStr = "false"
				}
			} else {
				elemStr = string(elemBytes)
			}
		case 700: // FLOAT4
			if len(elemBytes) == 4 {
				elemStr = strconv.FormatFloat(float64(math.Float32frombits(binary.BigEndian.Uint32(elemBytes))), 'g', -1, 32)
			} else {
				elemStr = string(elemBytes)
			}
		case 701: // FLOAT8
			if len(elemBytes) == 8 {
				elemStr = strconv.FormatFloat(math.Float64frombits(binary.BigEndian.Uint64(elemBytes)), 'g', -1, 64)
			} else {
				elemStr = string(elemBytes)
			}
		case 1700: // NUMERIC
			if dec, err := decodePgBinaryNumeric(elemBytes); err == nil {
				elemStr = dec.String()
			} else {
				elemStr = string(elemBytes)
			}
		case 2950: // UUID
			if len(elemBytes) == 16 {
				elemStr = fmt.Sprintf("%x-%x-%x-%x-%x", elemBytes[0:4], elemBytes[4:6], elemBytes[6:8], elemBytes[8:10], elemBytes[10:16])
			} else {
				elemStr = string(elemBytes)
			}
		default:
			elemStr = string(elemBytes)
		}
		elements = append(elements, elemStr)
		nulls = append(nulls, false)
	}
	var sb strings.Builder
	sb.WriteString("{")
	for i, el := range elements {
		if i > 0 {
			sb.WriteString(",")
		}
		if nulls[i] {
			sb.WriteString("NULL")
		} else {
			escaped := strings.ReplaceAll(el, "\\", "\\\\")
			escaped = strings.ReplaceAll(escaped, "\"", "\\\"")
			sb.WriteString("\"" + escaped + "\"")
		}
	}
	sb.WriteString("}")
	return sb.String()
}

func getRowValue(row map[string]any, colName string) any {
	if val, ok := row[colName]; ok {
		return val
	}
	for k, v := range row {
		if strings.EqualFold(k, colName) {
			return v
		}
	}
	return nil
}

func formatColumnValue(val any, oid int32, isBinary bool) []byte {
	if val == nil {
		return nil
	}
	if !isBinary {
		// Preserve legacy UTC-string timestamp normalization and DATE/BOOL coercion edge cases
		// before delegating to the zero-alloc fast-path encoder.
		if s, ok := val.(string); ok && strings.HasSuffix(s, " UTC") {
			if t, err := time.Parse("2006-01-02 15:04:05.999999999 -0700 MST", s); err == nil {
				if oid == 1184 {
					return []byte(t.Format("2006-01-02 15:04:05.999999-07"))
				}
				return []byte(t.Format("2006-01-02 15:04:05.999999"))
			}
			if t, err := time.Parse("2006-01-02 15:04:05 -0700 MST", s); err == nil {
				if oid == 1184 {
					return []byte(t.Format("2006-01-02 15:04:05.999999-07"))
				}
				return []byte(t.Format("2006-01-02 15:04:05.999999"))
			}
		}
		if sv, ok := val.(storage.Value); ok {
			if !sv.IsNull && oid == 16 && sv.Type != storage.TypeBool {
				if sv.BVal {
					return []byte("t")
				}
				return []byte("f")
			}
		} else if sv, ok := val.(*storage.Value); ok && sv != nil && !sv.IsNull {
			if oid == 16 && sv.Type != storage.TypeBool {
				if sv.BVal {
					return []byte("t")
				}
				return []byte("f")
			}
		}
	}
	if out, handled, isNull := appendColumnValueFast(nil, val, oid, isBinary); handled {
		if isNull {
			return nil
		}
		return out
	}
	if !isBinary {
		if oid == 16 {
			str := strings.ToLower(fmt.Sprintf("%v", val))
			if str == "true" || str == "t" || str == "1" {
				return []byte("t")
			}
			return []byte("f")
		}
		return []byte(fmt.Sprintf("%v", val))
	}
	switch oid {
	case 23, 26: // INT4, OID fallback for non-standard numeric/string types
		i, err := strconv.ParseInt(fmt.Sprintf("%v", val), 10, 64)
		if err != nil || i < math.MinInt32 || i > math.MaxInt32 {
			log.Printf("[PGWIRE-ENCODE-ERROR] value %v overflows INT4/OID (%d)", val, oid)
			return nil
		}
		b := make([]byte, 4)
		binary.BigEndian.PutUint32(b, uint32(i))
		return b
	case 20: // INT8 fallback
		i, err := strconv.ParseInt(fmt.Sprintf("%v", val), 10, 64)
		if err != nil {
			log.Printf("[PGWIRE-ENCODE-ERROR] value %v invalid for INT8", val)
			return nil
		}
		b := make([]byte, 8)
		binary.BigEndian.PutUint64(b, uint64(i))
		return b
	case 21: // INT2 fallback
		var n int16
		if i, err := strconv.ParseInt(fmt.Sprintf("%v", val), 10, 16); err == nil {
			n = int16(i)
		}
		b := make([]byte, 2)
		binary.BigEndian.PutUint16(b, uint16(n))
		return b
	case 17: // BYTEA
		if b, ok := val.([]byte); ok {
			return b
		}
		if str, ok := val.(string); ok {
			if b, err := storage.ParseBinaryBytes(str); err == nil {
				return b
			}
		}
		return []byte(fmt.Sprintf("%v", val))
	case 16: // BOOL fallback
		str := strings.ToLower(fmt.Sprintf("%v", val))
		if str == "true" || str == "1" || str == "t" {
			return []byte{1}
		}
		return []byte{0}
	case 701: // FLOAT8 fallback
		var f float64
		if parsed, err := strconv.ParseFloat(fmt.Sprintf("%v", val), 64); err == nil {
			f = parsed
		}
		b := make([]byte, 8)
		binary.BigEndian.PutUint64(b, math.Float64bits(f))
		return b
	case 700: // FLOAT4 fallback
		var f float32
		if parsed, err := strconv.ParseFloat(fmt.Sprintf("%v", val), 32); err == nil {
			f = float32(parsed)
		}
		b := make([]byte, 4)
		binary.BigEndian.PutUint32(b, math.Float32bits(f))
		return b
	case 1114, 1184: // TIMESTAMP / TIMESTAMPTZ
		var t time.Time
		switch v := val.(type) {
		case time.Time:
			t = v
		case storage.Value:
			if v.Type == storage.TypeDateTime {
				t = v.TVal
			} else {
				if parsed, err := storage.DateTimeValueFromAny(v); err == nil && !parsed.IsNull {
					t = parsed.TVal
				}
			}
		case *storage.Value:
			if v != nil {
				if v.Type == storage.TypeDateTime {
					t = v.TVal
				} else {
					if parsed, err := storage.DateTimeValueFromAny(*v); err == nil && !parsed.IsNull {
						t = parsed.TVal
					}
				}
			}
		default:
			sv := storage.StringValue(fmt.Sprintf("%v", val))
			if parsed, err := storage.DateTimeValueFromAny(sv); err == nil && !parsed.IsNull {
				t = parsed.TVal
			}
		}
		pgEpoch := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
		micros := t.UTC().UnixMicro() - pgEpoch.UnixMicro()
		b := make([]byte, 8)
		binary.BigEndian.PutUint64(b, uint64(micros))
		return b
	case 1082: // DATE
		var t time.Time
		switch v := val.(type) {
		case time.Time:
			t = v
		default:
			parsed, _ := time.Parse("2006-01-02", fmt.Sprintf("%v", val))
			t = parsed
		}
		pgEpoch := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
		tUTC := t.UTC()
		midnight := time.Date(tUTC.Year(), tUTC.Month(), tUTC.Day(), 0, 0, 0, 0, time.UTC)
		days := int32((midnight.Unix() - pgEpoch.Unix()) / 86400)
		b := make([]byte, 4)
		binary.BigEndian.PutUint32(b, uint32(days))
		return b
	case 2950: // UUID (16 bytes binary)
		var uuidStr string
		switch v := val.(type) {
		case storage.Value:
			uuidStr = v.String()
		case *storage.Value:
			if v != nil {
				uuidStr = v.String()
			}
		case string:
			uuidStr = v
		case []byte:
			if len(v) == 16 {
				return v
			}
			uuidStr = string(v)
		default:
			uuidStr = fmt.Sprintf("%v", val)
		}
		cleanHex := strings.ReplaceAll(strings.Trim(strings.TrimSpace(uuidStr), "'\"{}"), "-", "")
		if len(cleanHex) == 32 {
			if decoded, err := hex.DecodeString(cleanHex); err == nil {
				return decoded
			}
		}
		return []byte(uuidStr)
	case 1700: // NUMERIC / DECIMAL
		return encodePgBinaryNumeric(val)
	case 1009, 1015, 1002, 1028, 1007, 1005, 1016, 1022, 1000: // PG arrays
		return encodePgBinaryArray(val, oid)
	case 25, 1043: // TEXT, VARCHAR
		return []byte(fmt.Sprintf("%v", val))
	default:
		return []byte(fmt.Sprintf("%v", val))
	}
}

func encodePgBinaryArray(val any, arrayOID int32) []byte {
	var elemOID int32 = 25
	switch arrayOID {
	case 1007:
		elemOID = 23 // _int4 -> int4
	case 1016:
		elemOID = 20 // _int8 -> int8
	case 1005:
		elemOID = 21 // _int2 -> int2
	case 1022:
		elemOID = 701 // _float8 -> float8
	case 1000:
		elemOID = 16 // _bool -> bool
	case 1028:
		elemOID = 26 // _oid -> oid
	}
	var elems []string
	if uSlice, ok := val.([]uint32); ok {
		elems = make([]string, len(uSlice))
		for i, u := range uSlice {
			elems[i] = strconv.FormatUint(uint64(u), 10)
		}
	} else {
		s := strings.TrimSpace(fmt.Sprintf("%v", val))
		if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
			s = s[1 : len(s)-1]
		}
		if s != "" {
			elems = sqlutil.SplitTopLevel(s, ',')
		}
	}
	var buf bytes.Buffer
	ndim := int32(1)
	if len(elems) == 0 {
		ndim = 0
	}
	hasNull := int32(0)
	for _, el := range elems {
		if strings.EqualFold(strings.TrimSpace(el), "NULL") {
			hasNull = 1
			break
		}
	}
	_ = binary.Write(&buf, binary.BigEndian, ndim)
	_ = binary.Write(&buf, binary.BigEndian, hasNull)
	_ = binary.Write(&buf, binary.BigEndian, elemOID)
	if ndim > 0 {
		_ = binary.Write(&buf, binary.BigEndian, int32(len(elems)))
		_ = binary.Write(&buf, binary.BigEndian, int32(1)) // lower bound
		for _, rawEl := range elems {
			el := strings.TrimSpace(rawEl)
			if strings.EqualFold(el, "NULL") {
				_ = binary.Write(&buf, binary.BigEndian, int32(-1))
				continue
			}
			if len(el) >= 2 && el[0] == '"' && el[len(el)-1] == '"' {
				el = strings.ReplaceAll(el[1:len(el)-1], `\"`, `"`)
			}
			var typed any = el
			switch elemOID {
			case 20, 23, 21, 26:
				if iv, err := strconv.ParseInt(el, 10, 64); err == nil {
					typed = iv
				}
			case 701:
				if fv, err := strconv.ParseFloat(el, 64); err == nil {
					typed = fv
				}
			case 16:
				typed = el == "t" || strings.EqualFold(el, "true")
			}
			eb := formatColumnValue(typed, elemOID, true)
			_ = binary.Write(&buf, binary.BigEndian, int32(len(eb)))
			_, _ = buf.Write(eb)
		}
	}
	return buf.Bytes()
}

func isPureIntegerString(s string) bool {
	if s == "" {
		return false
	}
	start := 0
	if s[0] == '-' || s[0] == '+' {
		start = 1
	}
	if start >= len(s) {
		return false
	}
	if len(s)-start > 1 && s[start] == '0' {
		return false // Leading zero: formatted string, zip code, or code ID
	}
	for i := start; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isPureFloatString(s string) bool {
	if s == "" {
		return false
	}
	start := 0
	if s[0] == '-' || s[0] == '+' {
		start = 1
	}
	if start >= len(s) {
		return false
	}
	dotCount := 0
	for i := start; i < len(s); i++ {
		if s[i] == '.' {
			dotCount++
			if dotCount > 1 {
				return false
			}
			continue
		}
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return dotCount == 1 && len(s)-start > 1
}

func formatParamForSQL(val string, pType int32, sv storage.Value) string {
	if sv.IsNull {
		return "NULL"
	}

	// 1. Check explicit OID type from statement description
	switch pType {
	case 20, 21, 23: // INT8, INT2, INT4
		if i, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64); err == nil {
			return fmt.Sprintf("%d", i)
		}
	case 700, 701: // FLOAT4, FLOAT8
		if f, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil {
			return fmt.Sprintf("%g", f)
		}
	case 1700: // NUMERIC / DECIMAL
		trimmed := strings.TrimSpace(val)
		if dec, err := storage.ParseDecimal(trimmed); err == nil {
			return dec.String()
		}
		if isPureIntegerString(trimmed) || isPureFloatString(trimmed) {
			return trimmed
		}
	case 16: // BOOL
		if strings.EqualFold(val, "true") || val == "t" || val == "1" {
			return "true"
		} else if strings.EqualFold(val, "false") || val == "f" || val == "0" {
			return "false"
		}
	case 25, 1043, 18, 1042, 1082, 1114, 1184, 2950, 114, 3802: // TEXT, VARCHAR, CHAR, BPCHAR, DATE, TIMESTAMP, UUID, JSON, JSONB
		escaped := strings.ReplaceAll(val, "'", "''")
		return fmt.Sprintf("'%s'", escaped)
	case 17: // BYTEA
		raw := val
		if !strings.HasPrefix(raw, "\\x") && !strings.HasPrefix(raw, "0x") {
			raw = "\\x" + hex.EncodeToString([]byte(val))
		}
		return fmt.Sprintf("'%s'", strings.ReplaceAll(raw, "'", "''"))
	}

	// 2. Check decoded storage.Value type
	switch sv.Type {
	case storage.TypeInt:
		return fmt.Sprintf("%d", sv.IVal)
	case storage.TypeReal:
		return fmt.Sprintf("%g", float32(sv.FVal))
	case storage.TypeFloat:
		return fmt.Sprintf("%g", sv.FVal)
	case storage.TypeDecimal:
		return sv.String()
	case storage.TypeBool:
		if sv.BVal {
			return "true"
		}
		return "false"
	case storage.TypeBinary:
		return fmt.Sprintf("'\\x%s'", hex.EncodeToString([]byte(sv.BinVal)))
	case storage.TypeVarChar, storage.TypeUUID, storage.TypeDateTime, storage.TypeDate, storage.TypeTime:
		escaped := strings.ReplaceAll(val, "'", "''")
		return fmt.Sprintf("'%s'", escaped)
	}

	// 3. Fallback for un-typed parameters (OID 0)
	trimmed := strings.TrimSpace(val)
	if strings.HasPrefix(trimmed, "\\x") || strings.HasPrefix(trimmed, "\\X") || strings.HasPrefix(trimmed, "0x") || strings.HasPrefix(trimmed, "0X") {
		return fmt.Sprintf("'%s'", strings.ReplaceAll(trimmed, "'", "''"))
	}
	if isPureIntegerString(trimmed) {
		return trimmed
	}
	if isPureFloatString(trimmed) {
		return trimmed
	}
	if strings.EqualFold(trimmed, "true") || strings.EqualFold(trimmed, "false") {
		return trimmed
	}

	// Default to safely quoted string literal
	escaped := strings.ReplaceAll(val, "'", "''")
	return fmt.Sprintf("'%s'", escaped)
}

func substituteParams(sql string, params []string, paramTypes []int32, paramValues []storage.Value) string {
	n := len(sql)
	if n == 0 || len(params) == 0 {
		return sql
	}

	// Pre-format parameters once
	formattedParams := make([]string, len(params))
	for i := 0; i < len(params); i++ {
		val := params[i]
		var pType int32
		if i < len(paramTypes) {
			pType = paramTypes[i]
		}
		var sv storage.Value
		if i < len(paramValues) {
			sv = paramValues[i]
		}
		formattedParams[i] = formatParamForSQL(val, pType, sv)
	}

	return sqlutil.ReplacePgParams(sql, func(idx int) string {
		if idx >= 1 && idx <= len(formattedParams) {
			return formattedParams[idx-1]
		}
		return fmt.Sprintf("$%d", idx)
	})
}

func unwrapBalancedCall(trimmed, upperRaw, fnPrefix string) (string, bool) {
	if !strings.HasPrefix(upperRaw, fnPrefix) || !strings.HasSuffix(upperRaw, ")") {
		return "", false
	}
	openIdx := len(fnPrefix) - 1
	if sqlutil.FindMatchingParen(trimmed, openIdx) != len(trimmed)-1 {
		return "", false
	}
	return trimmed[len(fnPrefix) : len(trimmed)-1], true
}

func inferExprPgOID(rawExpr, lookupName string, tbl *storage.TableSchema, extraTables []*storage.TableSchema, depth int) int32 {
	if depth > 8 {
		return 25
	}
	trimmed := strings.TrimSpace(rawExpr)
	upperRaw := strings.ToUpper(trimmed)
	upperLookup := strings.ToUpper(strings.TrimSpace(lookupName))

	lookupColOID := func(colRef string) (int32, bool) {
		clean := cleanColumnIdentifier(colRef)
		if tbl != nil {
			for _, c := range tbl.Columns {
				if strings.EqualFold(c.Name, clean) {
					return columnToPgOID(c), true
				}
			}
		}
		for _, jt := range extraTables {
			if jt == nil {
				continue
			}
			for _, c := range jt.Columns {
				if strings.EqualFold(c.Name, clean) {
					return columnToPgOID(c), true
				}
			}
		}
		return 25, false
	}

	if oid, ok := lookupColOID(trimmed); ok {
		return oid
	}

	if strings.HasPrefix(trimmed, "(") && strings.HasSuffix(trimmed, ")") && sqlutil.FindMatchingParen(trimmed, 0) == len(trimmed)-1 {
		inner := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
		if sqlutil.HasPrefixKeyword(inner, "SELECT") {
			rest := strings.TrimSpace(inner[6:])
			if sqlutil.HasPrefixKeyword(rest, "DISTINCT") {
				rest = strings.TrimSpace(rest[8:])
			}
			if fromIdx := sqlutil.FindTopLevelKeyword(rest, "FROM"); fromIdx > 0 {
				rest = strings.TrimSpace(rest[:fromIdx])
			}
			projs := sqlutil.SplitTopLevel(rest, ',')
			if len(projs) == 1 {
				projExpr := strings.TrimSpace(projs[0])
				if e, _, hasAs := sqlutil.SplitAsAlias(projExpr); hasAs {
					projExpr = strings.TrimSpace(e)
				}
				return inferExprPgOID(projExpr, lookupName, tbl, extraTables, depth+1)
			}
		}
		return inferExprPgOID(inner, lookupName, tbl, extraTables, depth+1)
	}

	if expr := proc.ParseExprLowest(trimmed); expr != nil {
		switch e := expr.(type) {
		case *proc.BinaryExpr:
			switch e.Op {
			case proc.TokenJSONContains, proc.TokenJSONContained, proc.TokenTSMatch,
				proc.TokenEq, proc.TokenAssign, proc.TokenNeq, proc.TokenLt, proc.TokenGt, proc.TokenLte, proc.TokenGte,
				proc.TokenAnd, proc.TokenOr:
				return 16
			case proc.TokenJSONExtractText, proc.TokenJSONPathText:
				return 25
			case proc.TokenJSONExtract, proc.TokenJSONPath:
				return 3802
			}
		case *proc.UnaryExpr:
			if e.Op == proc.TokenNot {
				return 16
			}
		case *proc.IsNullExpr, *proc.BetweenExpr, *proc.LikeExpr, *proc.InExpr, *proc.ExistsExpr, *proc.IsDistinctExpr:
			return 16
		}
	}

	if strings.HasSuffix(upperRaw, "::JSONB") {
		return 3802
	}
	if strings.HasSuffix(upperRaw, "::JSON") {
		return 114
	}
	if strings.HasSuffix(upperRaw, "::BIGINT") || strings.HasSuffix(upperRaw, "::INT8") {
		return 20
	}
	if strings.HasSuffix(upperRaw, "::SMALLINT") || strings.HasSuffix(upperRaw, "::INT2") {
		return 21
	}
	if inner, ok := unwrapBalancedCall(trimmed, upperRaw, "CAST("); ok {
		if asIdx := sqlutil.FindTopLevelKeyword(inner, "AS"); asIdx > 0 {
			target := strings.ToUpper(strings.TrimSpace(inner[asIdx+2:]))
			if target == "SMALLINT" || target == "INT2" {
				return 21
			}
			if target == "BIGINT" || target == "INT8" {
				return 20
			}
		}
	}
	if strings.HasSuffix(upperRaw, "::INT") || strings.HasSuffix(upperRaw, "::INT4") || strings.HasSuffix(upperRaw, "::INTEGER") {
		return 23
	}
	if strings.HasSuffix(upperRaw, "::DOUBLE PRECISION") || strings.HasSuffix(upperRaw, "::FLOAT8") || strings.HasSuffix(upperRaw, "::FLOAT") {
		return 701
	}
	if strings.HasSuffix(upperRaw, "::BOOLEAN") || strings.HasSuffix(upperRaw, "::BOOL") {
		return 16
	}

	for _, fnPrefix := range []string{"COALESCE(", "IFNULL(", "ISNULL(", "NULLIF("} {
		if inner, ok := unwrapBalancedCall(trimmed, upperRaw, fnPrefix); ok {
			args := sqlutil.SplitTopLevel(inner, ',')
			for _, arg := range args {
				a := strings.TrimSpace(arg)
				if a == "" || strings.EqualFold(a, "NULL") {
					continue
				}
				return inferExprPgOID(a, cleanColumnIdentifier(a), tbl, extraTables, depth+1)
			}
		}
	}

	if sqlutil.HasPrefixKeyword(upperLookup, "COUNT") || strings.HasPrefix(upperRaw, "COUNT(") ||
		strings.HasPrefix(upperRaw, "DENSE_RANK(") || strings.HasPrefix(upperRaw, "RANK(") || strings.HasPrefix(upperRaw, "ROW_NUMBER(") ||
		strings.HasPrefix(upperRaw, "NEXTVAL(") || strings.HasPrefix(upperRaw, "CURRVAL(") ||
		strings.HasPrefix(upperRaw, "LASTVAL(") || strings.HasPrefix(upperRaw, "SETVAL(") {
		return 20
	}
	if strings.HasPrefix(upperRaw, "BOOL_AND(") || strings.HasPrefix(upperRaw, "BOOL_OR(") || strings.HasPrefix(upperRaw, "EVERY(") {
		return 16
	}
	if strings.HasPrefix(upperRaw, "JSONB_AGG(") || strings.HasPrefix(upperRaw, "TO_JSONB(") ||
		strings.HasPrefix(upperRaw, "JSONB_BUILD_OBJECT(") || strings.HasPrefix(upperRaw, "JSONB_OBJECT(") ||
		strings.HasPrefix(upperRaw, "JSONB_ARRAY(") {
		return 3802
	}
	if strings.HasPrefix(upperRaw, "JSON_AGG(") || strings.HasPrefix(upperRaw, "TO_JSON(") ||
		strings.HasPrefix(upperRaw, "ROW_TO_JSON(") || strings.HasPrefix(upperRaw, "JSON_BUILD_OBJECT(") ||
		strings.HasPrefix(upperRaw, "JSON_OBJECT(") || strings.HasPrefix(upperRaw, "JSON_ARRAY(") {
		return 114
	}
	if inner, ok := unwrapBalancedCall(trimmed, upperRaw, "ARRAY_AGG("); ok {
		inner = strings.TrimSpace(inner)
		if orderIdx := sqlutil.FindTopLevelKeyword(inner, "ORDER"); orderIdx > 0 {
			inner = strings.TrimSpace(inner[:orderIdx])
		}
		switch inferExprPgOID(inner, cleanColumnIdentifier(inner), tbl, extraTables, depth+1) {
		case 20:
			return 1016 // _int8
		case 23:
			return 1007 // _int4
		case 21:
			return 1005 // _int2
		case 700, 701:
			return 1022 // _float8
		case 16:
			return 1000 // _bool
		default:
			if strings.EqualFold(cleanColumnIdentifier(inner), "attname") {
				return 1003 // _name (pg_attribute.attname[])
			}
			return 1009 // _text
		}
	}
	if strings.HasPrefix(upperRaw, "SUM(") {
		if closeIdx := sqlutil.FindMatchingParen(trimmed, 3); closeIdx > 4 {
			inner := strings.TrimSpace(trimmed[4:closeIdx])
			innerOID := inferExprPgOID(inner, cleanColumnIdentifier(inner), tbl, extraTables, depth+1)
			if innerOID == 700 || innerOID == 701 || innerOID == 1700 {
				return innerOID
			}
			if innerOID == 20 {
				return 1700
			}
		}
		return 20
	}
	if strings.HasPrefix(upperRaw, "AVG(") {
		return 701
	}
	for _, fn := range []string{"FIRST_VALUE(", "LAST_VALUE(", "NTH_VALUE(", "LAG(", "LEAD("} {
		if strings.HasPrefix(upperRaw, fn) {
			openIdx := len(fn) - 1
			if closeIdx := sqlutil.FindMatchingParen(trimmed, openIdx); closeIdx > openIdx+1 {
				args := sqlutil.SplitTopLevel(trimmed[openIdx+1:closeIdx], ',')
				if len(args) > 0 {
					firstArg := strings.TrimSpace(args[0])
					return inferExprPgOID(firstArg, cleanColumnIdentifier(firstArg), tbl, extraTables, depth+1)
				}
			}
		}
	}
	for _, fnPrefix := range []string{"MIN(", "MAX(", "ABS("} {
		if inner, ok := unwrapBalancedCall(trimmed, upperRaw, fnPrefix); ok {
			inner = strings.TrimSpace(inner)
			innerOID := inferExprPgOID(inner, cleanColumnIdentifier(inner), tbl, extraTables, depth+1)
			if fnPrefix == "ABS(" && (innerOID == 700 || innerOID == 701) {
				return 701
			}
			return innerOID
		}
	}
	if iv, errInt := strconv.ParseInt(trimmed, 10, 64); errInt == nil {
		if iv < -2147483648 || iv > 2147483647 {
			return 20
		}
		return 23
	}
	if strings.EqualFold(trimmed, "true") || strings.EqualFold(trimmed, "false") {
		return 16
	}
	unwrappedExpr := sqlutil.UnwrapOuterParens(trimmed)
	upperUnwrapped := strings.ToUpper(unwrappedExpr)
	if sqlutil.ContainsKeyword(unwrappedExpr, "DATE", false) &&
		!sqlutil.ContainsKeyword(unwrappedExpr, "INTERVAL", false) &&
		!sqlutil.ContainsKeyword(unwrappedExpr, "TIMESTAMP", false) &&
		strings.Contains(upperUnwrapped, "DATE '") &&
		strings.Count(upperUnwrapped, "DATE '") == 1 &&
		(sqlutil.FindTopLevelChar(unwrappedExpr, '+') != -1 || sqlutil.FindTopLevelChar(unwrappedExpr, '-') != -1) {
		return 1082
	}
	if pExpr := proc.NewParser(proc.NewLexer(unwrappedExpr)); pExpr != nil {
		if parsed := pExpr.ParseExpr(); parsed != nil && len(pExpr.Errors()) == 0 {
			if bin, isBin := parsed.(*proc.BinaryExpr); isBin {
				switch bin.Op {
				case proc.TokenJSONContains, proc.TokenJSONContained,
					proc.TokenJSONKeyExists, proc.TokenJSONKeyExistsAny, proc.TokenJSONKeyExistsAll,
					proc.TokenTSMatch,
					proc.TokenEq, proc.TokenNeq, proc.TokenLt, proc.TokenLte, proc.TokenGt, proc.TokenGte,
					proc.TokenAnd, proc.TokenOr:
					return 16
				case proc.TokenBitwiseXor:
					return 701
				case proc.TokenPlus:
					if isDateExpr(bin.Left) || isDateExpr(bin.Right) {
						return 1082
					}
					lOID := inferExprPgOID(bin.Left.String(), cleanColumnIdentifier(bin.Left.String()), tbl, extraTables, depth+1)
					rOID := inferExprPgOID(bin.Right.String(), cleanColumnIdentifier(bin.Right.String()), tbl, extraTables, depth+1)
					if (lOID == 20 || lOID == 23 || lOID == 21) && (rOID == 20 || rOID == 23 || rOID == 21) {
						if lOID == 20 || rOID == 20 {
							return 20
						}
						return 23
					}
				case proc.TokenMinus:
					lDate := isDateExpr(bin.Left)
					rDate := isDateExpr(bin.Right)
					if lDate && rDate {
						return 20
					}
					if lDate {
						return 1082
					}
					lOID := inferExprPgOID(bin.Left.String(), cleanColumnIdentifier(bin.Left.String()), tbl, extraTables, depth+1)
					rOID := inferExprPgOID(bin.Right.String(), cleanColumnIdentifier(bin.Right.String()), tbl, extraTables, depth+1)
					if (lOID == 20 || lOID == 23 || lOID == 21) && (rOID == 20 || rOID == 23 || rOID == 21) {
						if lOID == 20 || rOID == 20 {
							return 20
						}
						return 23
					}
				case proc.TokenAsterisk, proc.TokenSlash, proc.TokenPercent:
					lOID := inferExprPgOID(bin.Left.String(), cleanColumnIdentifier(bin.Left.String()), tbl, extraTables, depth+1)
					rOID := inferExprPgOID(bin.Right.String(), cleanColumnIdentifier(bin.Right.String()), tbl, extraTables, depth+1)
					if (lOID == 20 || lOID == 23 || lOID == 21) && (rOID == 20 || rOID == 23 || rOID == 21) {
						if lOID == 20 || rOID == 20 {
							return 20
						}
						return 23
					}
				}
			}
			if ce, isCast := parsed.(*proc.CastExpr); isCast && ce.TargetType == storage.TypeDate {
				return 1082
			}
			switch parsed.(type) {
			case *proc.CaseExpr:
				ce := parsed.(*proc.CaseExpr)
				var branchExprs []proc.Expr
				for _, w := range ce.Whens {
					if w.Result != nil {
						if lit, isLit := w.Result.(*proc.LiteralExpr); isLit && lit.Val.IsNull {
							continue
						}
						branchExprs = append(branchExprs, w.Result)
					}
				}
				if ce.Else != nil {
					if lit, isLit := ce.Else.(*proc.LiteralExpr); !isLit || !lit.Val.IsNull {
						branchExprs = append(branchExprs, ce.Else)
					}
				}
				bestOID := int32(0)
				rank := func(oid int32) int {
					switch oid {
					case 1700:
						return 6
					case 701:
						return 5
					case 700:
						return 4
					case 20:
						return 3
					case 23:
						return 2
					case 21:
						return 1
					default:
						return 0
					}
				}
				for _, be := range branchExprs {
					bStr := be.String()
					oid := inferExprPgOID(bStr, cleanColumnIdentifier(bStr), tbl, extraTables, depth+1)
					if bestOID == 0 {
						bestOID = oid
					} else if rank(oid) > rank(bestOID) {
						bestOID = oid
					}
				}
				if bestOID != 0 {
					return bestOID
				}
			case *proc.IsNullExpr, *proc.IsDistinctExpr, *proc.InExpr, *proc.BetweenExpr, *proc.LikeExpr, *proc.ExistsExpr:
				return 16
			}
		}
	}
	return 25
}

func isDateExpr(e proc.Expr) bool {
	if e == nil {
		return false
	}
	if ce, ok := e.(*proc.CastExpr); ok {
		return ce.TargetType == storage.TypeDate
	}
	return false
}

func columnToPgOID(c storage.Column) int32 {
	if c.Type == storage.TypeInt {
		switch c.Precision {
		case 1, 2:
			return 21 // INT2
		case 8:
			return 20 // INT8
		}
		return 23 // INT4
	}
	if c.Type == storage.TypeJSON && strings.EqualFold(strings.TrimSpace(c.RawType), "JSON") {
		return 114 // JSON
	}
	if c.Type == storage.TypeDateTime {
		rawUpper := strings.ToUpper(strings.TrimSpace(c.RawType))
		if rawUpper == "TIMESTAMPTZ" || rawUpper == "TIMESTAMP WITH TIME ZONE" || rawUpper == "DATETIMEOFFSET" {
			return 1184 // TIMESTAMPTZ
		}
		return 1114 // TIMESTAMP
	}
	return typeToPgOID(c.Type)
}

func typeToPgOID(t storage.DataType) int32 {
	switch t {
	case storage.TypeInt:
		return 23 // INT4
	case storage.TypeReal:
		return 700 // FLOAT4
	case storage.TypeFloat:
		return 701 // FLOAT8
	case storage.TypeDecimal:
		return 1700 // NUMERIC
	case storage.TypeBool:
		return 16 // BOOL
	case storage.TypeDateTime:
		return 1114 // TIMESTAMP (1114 = timestamp without tz, 1184 = timestamptz)
	case storage.TypeDate:
		return 1082 // DATE
	case storage.TypeTime:
		return 1083 // TIME
	case storage.TypeUUID:
		return 2950 // UUID
	case storage.TypeBinary:
		return 17 // BYTEA
	case storage.TypeJSON:
		return 3802 // JSONB
	default:
		return 1043 // VARCHAR
	}
}

func readCString(r *bytes.Reader) (string, error) {
	var buf []byte
	for {
		b, err := r.ReadByte()
		if err != nil {
			return string(buf), err
		}
		if b == 0 {
			break
		}
		buf = append(buf, b)
	}
	return string(buf), nil
}

func inferPgOID(v any) int32 {
	if v == nil {
		return 25 // text
	}
	switch val := v.(type) {
	case int8, int16, uint8, uint16:
		return 21 // int2
	case int, int32:
		return 23 // int4
	case uint, uint32:
		return 20 // int8
	case int64:
		if val >= -2147483648 && val <= 2147483647 {
			return 23 // int4
		}
		return 20 // int8
	case uint64:
		if val <= 2147483647 {
			return 23 // int4
		}
		return 20 // int8
	case float32:
		return 700 // float4
	case float64:
		return 701 // float8
	case bool:
		return 16 // bool
	case time.Time:
		return 1184 // timestamptz
	case []byte:
		return 17 // bytea
	case storage.Decimal:
		return 1700 // numeric
	case *storage.Decimal:
		return 1700 // numeric
	case storage.Value:
		if val.IsNull {
			return typeToPgOID(val.Type)
		}
		switch val.Type {
		case storage.TypeInt:
			if val.IVal >= -2147483648 && val.IVal <= 2147483647 {
				return 23
			}
			return 20
		case storage.TypeReal:
			return 700
		case storage.TypeFloat:
			return 701
		case storage.TypeBool:
			return 16
		case storage.TypeDateTime:
			return 1184
		case storage.TypeDate:
			return 1082
		case storage.TypeTime:
			return 1083
		case storage.TypeDecimal:
			return 1700
		case storage.TypeUUID:
			return 2950
		case storage.TypeBinary:
			return 17
		default:
			return 25
		}
	case string:
		if _, err := time.Parse("2006-01-02 15:04:05.999999", val); err == nil {
			return 1114
		}
		if _, err := time.Parse("2006-01-02 15:04:05", val); err == nil {
			return 1114
		}
		if _, err := time.Parse(time.RFC3339Nano, val); err == nil {
			return 1114
		}
		if _, err := time.Parse(time.RFC3339, val); err == nil {
			return 1114
		}
		return 25 // text
	default:
		return 25 // text
	}
}

func parseStartupParams(payload []byte) map[string]string {
	params := make(map[string]string)
	if len(payload) == 0 {
		return params
	}
	r := bytes.NewReader(payload)
	for {
		key, err := readCString(r)
		if err != nil || key == "" {
			break
		}
		val, err := readCString(r)
		if err != nil {
			break
		}
		params[key] = val
	}
	return params
}
