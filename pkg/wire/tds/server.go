package tds

import (
	"bufio"
	"bytes"
	"container/list"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	stdlibRuntime "runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/proc"
	"lionsql/pkg/proc/runtime"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
	"lionsql/pkg/tlsutil"
)

// Server implements a native Microsoft SQL Server TDS 7.x/8.0 wire protocol listener.
type Server struct {
	addr        string
	listener    net.Listener
	engine      storage.Engine
	catalog     *catalog.Catalog
	coordinator engine.SQLCoordinator
	planCache   *proc.PlanCache
	byteCache   *runtime.PlanCache
	executor    *runtime.Executor
	spidCounter uint32
	connSeq     uint64
	txCounter   uint64
	tlsConfig   *tls.Config
	requireSSL  bool
	devMode     bool
	mu          sync.Mutex
	closed                bool
	maxConnections       int
	wg                    sync.WaitGroup
	activeConns           map[net.Conn]struct{}
	maxPreparedPerSession int
}

// NewServer creates a new TDS wire protocol server.
func NewServer(addr string, cat *catalog.Catalog, eng storage.Engine) *Server {
	return NewServerWithCache(addr, cat, eng, nil)
}

// NewServerWithCache creates a new TDS wire protocol server with an existing bytecode PlanCache.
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
		spidCounter: 50, // Standard MSSQL user SPIDs begin at 51
		txCounter:   1000,
	}
}

// NewServerWithCoordinator creates a TDS wire protocol server with an explicit SQLCoordinator.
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

// Coordinator returns the underlying SQLCoordinator used by the TDS server.
func (s *Server) Coordinator() engine.SQLCoordinator {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.coordinator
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
	for c := range s.activeConns {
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

// SetTLSConfig sets the TLS configuration for encrypted SSL/TLS connections.
func (s *Server) SetTLSConfig(cfg *tls.Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tlsConfig = cfg
}

// SetRequireSSL specifies whether unencrypted connections should be rejected when TLS is enabled.
func (s *Server) SetRequireSSL(require bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requireSSL = require
}

// TLSConfig returns the current TLS configuration.
func (s *Server) TLSConfig() *tls.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tlsConfig
}

// RequireSSL returns whether SSL/TLS is strictly required.
func (s *Server) RequireSSL() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requireSSL
}

// SetDevMode enables or disables developer debug logging for TDS wire batches and RPCs.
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
		if len(s.activeConns) >= maxConns {
			s.mu.Unlock()
			_ = conn.Close()
			continue
		}
		if s.activeConns == nil {
			s.activeConns = make(map[net.Conn]struct{})
		}
		s.activeConns[conn] = struct{}{}
		s.mu.Unlock()

		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			defer func() {
				s.mu.Lock()
				delete(s.activeConns, c)
				s.mu.Unlock()
			}()
			s.handleConnection(c)
		}(conn)
	}
}

// TdsPreparedStatement stores metadata for a prepared TDS statement.
type TdsPreparedStatement struct {
	Handle        int32
	Params        string
	Query         string
	Plan          *engine.PreparedPlan
	SchemaVersion uint64
}

// DefaultMaxPreparedPerSession is the maximum number of prepared statements retained per connection session.
const DefaultMaxPreparedPerSession = 1024

type tdsPreparedEntry struct {
	handle int32
	stmt   *TdsPreparedStatement
}

// TdsPreparedStatementCache implements a thread-safe bounded LRU cache for prepared statements ([RULE:BoundedBuffers]).
type TdsPreparedStatementCache struct {
	mu       sync.Mutex
	capacity int
	items    map[int32]*list.Element
	lruList  *list.List
}

// NewTdsPreparedStatementCache creates a new bounded LRU cache for prepared statements.
func NewTdsPreparedStatementCache(capacity int) *TdsPreparedStatementCache {
	if capacity <= 0 {
		capacity = DefaultMaxPreparedPerSession
	}
	return &TdsPreparedStatementCache{
		capacity: capacity,
		items:    make(map[int32]*list.Element),
		lruList:  list.New(),
	}
}

// Put inserts or updates a prepared statement in the cache, evicting the least recently used statement if capacity is reached.
func (c *TdsPreparedStatementCache) Put(stmt *TdsPreparedStatement) {
	if stmt == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if elem, exists := c.items[stmt.Handle]; exists {
		elem.Value.(*tdsPreparedEntry).stmt = stmt
		c.lruList.MoveToFront(elem)
		return
	}

	if c.capacity > 0 && c.lruList.Len() >= c.capacity {
		back := c.lruList.Back()
		if back != nil {
			c.lruList.Remove(back)
			old := back.Value.(*tdsPreparedEntry)
			delete(c.items, old.handle)
		}
	}

	elem := c.lruList.PushFront(&tdsPreparedEntry{
		handle: stmt.Handle,
		stmt:   stmt,
	})
	c.items[stmt.Handle] = elem
}

// Get retrieves a prepared statement by handle and marks it as most recently used.
func (c *TdsPreparedStatementCache) Get(handle int32) (*TdsPreparedStatement, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	elem, exists := c.items[handle]
	if !exists {
		return nil, false
	}
	c.lruList.MoveToFront(elem)
	return elem.Value.(*tdsPreparedEntry).stmt, true
}

// Delete removes a prepared statement by handle from the cache.
func (c *TdsPreparedStatementCache) Delete(handle int32) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if elem, exists := c.items[handle]; exists {
		c.lruList.Remove(elem)
		delete(c.items, handle)
	}
}

// Len returns the current number of cached prepared statements.
func (c *TdsPreparedStatementCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lruList.Len()
}

// Capacity returns the maximum capacity of the cache.
func (c *TdsPreparedStatementCache) Capacity() int {
	return c.capacity
}

var (
	staticParamP  [64]string
	staticParamAt [64]string
)

func init() {
	for i := 0; i < 64; i++ {
		pIdx := i + 1
		staticParamP[i] = fmt.Sprintf("p%d", pIdx)
		staticParamAt[i] = fmt.Sprintf("@p%d", pIdx)
	}
}

func getParamNames(pIdx int) (string, string) {
	if pIdx >= 1 && pIdx <= 64 {
		return staticParamP[pIdx-1], staticParamAt[pIdx-1]
	}
	return fmt.Sprintf("p%d", pIdx), fmt.Sprintf("@p%d", pIdx)
}

// RPCParam describes a parameter passed in an RPC call.
type RPCParam struct {
	Name     string
	IsOutput bool
	Type     byte
	Value    any
}

type parsedRPC struct {
	ProcID      uint16
	ProcName    string
	OptionFlags uint16
	Params      []RPCParam
}

// ConnectionSession holds state for a single active TDS client connection.
type ConnectionSession struct {
	SPID          uint16
	SessionID     string
	HostName      string
	UserName      string
	Password      string
	AppName       string
	Database      string
	LoginDatabase string
	PacketSize    uint32
	TDSVersion    uint32
	authenticated bool
	inTx          bool
	txDescriptor  uint64
	prepMu        sync.Mutex
	prepCounter   int32
	prepared      *TdsPreparedStatementCache
	clientSession *engine.ClientSession
	bulkTable     string
	bulkCols      []string
}

var tdsReaderPool = sync.Pool{
	New: func() any {
		return bufio.NewReaderSize(nil, 8192)
	},
}

func (s *Server) getClientSession(sess *ConnectionSession) *engine.ClientSession {
	if sess.clientSession != nil {
		return sess.clientSession
	}
	if s.coordinator != nil && sess.SessionID != "" {
		cs := s.coordinator.GetSession(sess.SessionID)
		if cs != nil {
			cs.Mu.Lock()
			cs.SkipRowMaps = true
			cs.Mu.Unlock()
		}
		sess.clientSession = cs
		return cs
	}
	return nil
}

func tdsResultRowCount(rows []map[string]any, values [][]any) int {
	if len(values) > 0 {
		return len(values)
	}
	return len(rows)
}

func tdsSampleRowVal(res *engine.QueryResult, rowIdx, colIdx int, colName string) any {
	if rowIdx < len(res.Values) {
		row := res.Values[rowIdx]
		if colIdx >= 0 && colIdx < len(row) {
			return row[colIdx]
		}
	}
	if rowIdx < len(res.Rows) {
		return res.Rows[rowIdx][colName]
	}
	return nil
}

var tdsParamMapPool = sync.Pool{
	New: func() any {
		return make(map[string]any, 32)
	},
}

func getParamMap() map[string]any {
	return tdsParamMapPool.Get().(map[string]any)
}

func putParamMap(m map[string]any) {
	if m == nil {
		return
	}
	clear(m)
	tdsParamMapPool.Put(m)
}

func cleanProcedureName(name string) string {
	name = strings.TrimSpace(name)
	if _, ident, ok := proc.ParseQualifiedIdent(name); ok {
		return ident
	}
	return strings.Trim(name, "[]\"`")
}

func (s *Server) executeVDBEPreparedFastPath(
	ctx context.Context,
	conn net.Conn,
	prog *proc.Program,
	boundParams []RPCParam,
	sess *ConnectionSession,
	extraTokens func(*bytes.Buffer),
	procParamNames []string,
	procParamSlots []int32,
) bool {
	// Validate explicit named RPC parameters against declared procedure params upfront.
	for _, p := range boundParams {
		if p.Name != "" && prog != nil && len(prog.Params) > 0 && procParamNames == nil {
			cleanName := strings.TrimPrefix(p.Name, "@")
			matched := false
			for _, pd := range prog.Params {
				if strings.EqualFold(strings.TrimPrefix(pd.Name, "@"), cleanName) {
					matched = true
					break
				}
			}
			if !matched {
				var buf bytes.Buffer
				msg := fmt.Sprintf("@%s is not a parameter for procedure %s.", cleanName, prog.Name)
				buf.Write(BuildError(8145, 1, 16, msg, "LionSQL", prog.Name, 1))
				buf.Write(BuildDoneProc(DoneFinal|DoneError, 0, 0))
				_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
				return true
			}
		}
	}

	cs := s.getClientSession(sess)
	var res *runtime.ExecutionResult
	var txAborted bool
	var runErr error

	// Try zero-allocation slot binding fast-path ([RULE:ZeroAllocation]).
	var slotBuf [16]int32
	var valBuf [16]storage.Value
	var slots []int32
	var vals []storage.Value
	if len(boundParams) <= len(slotBuf) {
		slots = slotBuf[:len(boundParams)]
		vals = valBuf[:len(boundParams)]
	} else {
		slots = make([]int32, len(boundParams))
		vals = make([]storage.Value, len(boundParams))
	}

	useSlotFastPath := prog != nil
	if useSlotFastPath {
		for i, p := range boundParams {
			var slot int32
			if p.Name != "" {
				slot = prog.ResolveVarSlot(p.Name)
			} else if i < len(procParamSlots) {
				slot = procParamSlots[i]
			} else {
				var fallbackName string
				if i < len(procParamNames) && procParamNames[i] != "" {
					fallbackName = procParamNames[i]
				} else {
					fallbackName = fmt.Sprintf("p%d", i+1)
				}
				slot = prog.ResolveVarSlot(fallbackName)
				if slot < 0 && i < len(prog.Params) && prog.Params[i].Name != "" {
					slot = prog.ResolveVarSlot(prog.Params[i].Name)
				}
			}
			if slot < 0 {
				useSlotFastPath = false
				break
			}
			slots[i] = slot
			vals[i] = runtime.ToStorageValue(p.Value)
		}
	}

	if useSlotFastPath {
		res, txAborted, runErr = cs.ExecuteProgramWithSlots(ctx, prog, s.executor, slots, vals, s.engine, "TdsPrepared")
	} else {
		paramMap := getParamMap()
		for i, p := range boundParams {
			if p.Name != "" {
				cleanName := strings.TrimPrefix(p.Name, "@")
				paramMap[cleanName] = p.Value
				paramMap["@"+cleanName] = p.Value
				paramMap[strings.ToLower(cleanName)] = p.Value
				paramMap["@"+strings.ToLower(cleanName)] = p.Value
			}
			pIdx := i + 1
			pName, atName := getParamNames(pIdx)
			paramMap[pName] = p.Value
			paramMap[atName] = p.Value

			if procParamNames != nil && i < len(procParamNames) {
				targetProcName := procParamNames[i]
				if targetProcName != "" {
					clean := strings.TrimPrefix(targetProcName, "@")
					paramMap[targetProcName] = p.Value
					paramMap[clean] = p.Value
					paramMap["@"+clean] = p.Value
					paramMap[strings.ToLower(clean)] = p.Value
					paramMap["@"+strings.ToLower(clean)] = p.Value
				}
			}
		}
		res, txAborted, runErr = cs.ExecuteProgram(ctx, prog, s.executor, paramMap, s.engine, "TdsPrepared")
		putParamMap(paramMap)
	}
	if ctx.Err() != nil {
		// Query canceled via Attention packet; do not write error packet
		return true
	}
	if txAborted {
		var buf bytes.Buffer
		buf.Write(BuildError(3903, 1, 16, "The current transaction cannot be committed and cannot support operations that write to the log file. Roll back the transaction.", "LionSQL", "", 1))
		buf.Write(BuildDoneProc(DoneFinal|DoneError, 0, 0))
		_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
		return true
	}

	if runErr != nil {
		var buf bytes.Buffer
		num, state, sev, msg := extractTdsErrorInfo(runErr)
		buf.Write(BuildError(num, state, sev, msg, "LionSQL", "", 1))
		buf.Write(BuildDoneProc(DoneFinal|DoneError, 0, 0))
		_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
		return true
	}

	if res != nil {
		s.respondExecutionResult(conn, res, sess, withOutputParams(extraTokens, boundParams, procParamNames, res.Vars), prog)
		return true
	}

	return false
}

func (sess *ConnectionSession) writePacket(w io.Writer, pType byte, payload []byte) error {
	pktSize := sess.PacketSize
	if pktSize == 0 {
		pktSize = DefaultPacketSize
	}
	return WritePacketWithSize(w, pType, sess.SPID, payload, pktSize)
}

// HandshakeTimeout defines the maximum duration allowed for TDS prelogin/login before aborting.
const HandshakeTimeout = 10 * time.Second

func (s *Server) handleConnection(conn net.Conn) {
	origConn := conn
	defer func() {
		if conn != nil {
			_ = conn.Close()
		} else if origConn != nil {
			_ = origConn.Close()
		}
	}()

	var remoteAddr string
	if conn != nil && conn.RemoteAddr() != nil {
		remoteAddr = conn.RemoteAddr().String()
	}

	// Scope-101/104: Handshake read deadline to prevent Slowloris connection starvation
	_ = conn.SetReadDeadline(time.Now().Add(HandshakeTimeout))

	s.mu.Lock()
	tlsCfg := s.tlsConfig
	s.mu.Unlock()

	// 1. Detect direct TLS (TDS 8.0) vs TDS 7.x prelogin
	var firstByte [1]byte
	if _, err := io.ReadFull(conn, firstByte[:]); err != nil {
		if s.DevMode() {
			log.Printf("[DEV][TDS][ConnError] failed to read initial byte from %s: %v", remoteAddr, err)
		}
		return
	}

	conn = &bufferedConn{
		Conn: conn,
		r:    io.MultiReader(bytes.NewReader(firstByte[:]), conn),
	}

	if firstByte[0] == 0x16 {
		// TDS 8.0: Direct TLS Handshake
		if tlsCfg == nil {
			return
		}
		tlsConn := tls.Server(conn, tlsCfg)
		if err := tlsConn.Handshake(); err != nil {
			return
		}
		conn = tlsConn
	}

	connID := atomic.AddUint64(&s.connSeq, 1)
	spid := uint16(atomic.AddUint32(&s.spidCounter, 1))
	sess := &ConnectionSession{
		SPID:          spid,
		SessionID:     fmt.Sprintf("tds-%d", connID),
		Database:      "master",
		LoginDatabase: "master",
		PacketSize:    DefaultPacketSize,
		TDSVersion: 0x74000004, // Default to TDS 7.4
		prepared:   NewTdsPreparedStatementCache(s.getMaxPreparedPerSession()),
	}
	defer s.coordinator.CloseSession(sess.SessionID)

	// 2. Read initial packet (usually PacketPrelogin or direct Login7)
	firstPkt, err := ReadPacket(conn)
	if err != nil {
		return
	}

	if firstPkt.Type == PacketPrelogin {
		conn, err = s.handlePrelogin(conn, firstPkt, sess)
		if err != nil {
			if s.DevMode() {
				log.Printf("[DEV][TDS][PreloginError] handlePrelogin failed for %s: %v", remoteAddr, err)
			}
			return
		}
	}

	stopChan := make(chan struct{})
	defer close(stopChan)

	packetChan := make(chan *Packet, 8)
	errChan := make(chan error, 1)

	// If the initial packet was not Prelogin, queue it for processing
	if firstPkt.Type != PacketPrelogin {
		packetChan <- firstPkt
	}

	go func() {
		br := tdsReaderPool.Get().(*bufio.Reader)
		br.Reset(conn)
		defer func() {
			br.Reset(nil)
			tdsReaderPool.Put(br)
		}()

		for {
			p, err := ReadPacket(br)
			if err != nil {
				select {
				case <-stopChan:
				case errChan <- err:
				}
				return
			}
			select {
			case <-stopChan:
				return
			case packetChan <- p:
			}
		}
	}()

	var pendingPkt *Packet
	for {
		var p *Packet
		if pendingPkt != nil {
			p = pendingPkt
			pendingPkt = nil
		} else {
			select {
			case <-errChan: //nolint:errcheck // EOF or read error terminates connection loop
				return
			case p = <-packetChan:
			}
		}

		if sess.authenticated {
			if p.Status&StatusResetConnection != 0 {
				s.resetTDSSession(sess, engine.ResetOptionsAll())
			} else if p.Status&StatusResetConnectionSkipTran != 0 {
				s.resetTDSSession(sess, engine.ResetOptionsSkipTran())
			}
		}

		switch p.Type {
		case PacketPrelogin:
			// Prelogin is only valid as the initial handshake packet before the reader goroutine starts.
			return

		case PacketLogin7:
			if !s.handleLogin7(conn, p, sess) {
				return
			}
			// Reset read deadline after successful login for normal interactive session
			_ = conn.SetReadDeadline(time.Time{})

		case PacketSQLBatch:
			if !sess.authenticated {
				s.rejectUnauthenticated(conn, sess)
				return
			}
			var ok bool
			pendingPkt, ok = s.runQueryWithAttention(conn, p, sess, packetChan, errChan, func(ctx context.Context) {
				s.handleSQLBatch(conn, p, sess, ctx)
			})
			if !ok {
				return
			}

		case PacketRPC:
			if !sess.authenticated {
				s.rejectUnauthenticated(conn, sess)
				return
			}
			var ok bool
			pendingPkt, ok = s.runQueryWithAttention(conn, p, sess, packetChan, errChan, func(ctx context.Context) {
				s.handleRPC(conn, p, sess, ctx)
			})
			if !ok {
				return
			}

		case PacketTransactionManager:
			if !sess.authenticated {
				s.rejectUnauthenticated(conn, sess)
				return
			}
			s.handleTransactionManager(conn, p, sess)

		case PacketAttention:
			s.handleAttention(conn, p, sess)

		case PacketBulkLoad:
			if !sess.authenticated {
				s.rejectUnauthenticated(conn, sess)
				return
			}
			s.handleBulkLoad(conn, p, sess)

		default:
			// Fallback: send simple DONE
			doneBytes := BuildDone(TokenDone, DoneFinal, 0, 0)
			_ = sess.writePacket(conn, PacketTabular, doneBytes)
		}
	}
}

func (s *Server) runQueryWithAttention(
	conn net.Conn,
	pkt *Packet,
	sess *ConnectionSession,
	packetChan <-chan *Packet,
	errChan <-chan error,
	execFn func(ctx context.Context),
) (*Packet, bool) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	queryDone := make(chan struct{})
	go func() {
		defer close(queryDone)
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[PANIC-RECOVERY][TDS] session %s recovered from query panic: %v\nstack:\n%s", sess.SessionID, r, debug.Stack())
				var buf bytes.Buffer
				num, state, sev, msg := extractTdsErrorInfo(fmt.Errorf("internal query error: %v", r))
				buf.Write(BuildError(num, state, sev, msg, "LionSQL", "", 1))
				buf.Write(BuildDone(TokenDone, DoneFinal|DoneError, 0, 0))
				_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
			}
		}()
		execFn(ctx)
	}()

	select {
	case <-queryDone:
		return nil, true

	case nextPkt := <-packetChan:
		// Prioritize checking if query was already finished
		select {
		case <-queryDone:
			if nextPkt.Type == PacketAttention {
				s.handleAttention(conn, nextPkt, sess)
				return nil, true
			}
			return nextPkt, true
		default:
		}

		if nextPkt.Type == PacketAttention {
			cancel()
			<-queryDone
			s.handleAttention(conn, nextPkt, sess)
			return nil, true
		}

		// A subsequent command packet arrived before queryDone unblocked; wait for completion and preserve packet
		<-queryDone
		return nextPkt, true

	case <-errChan: //nolint:errcheck // EOF or read error cancels active query
		cancel()
		<-queryDone
		return nil, false
	}
}

func (s *Server) handlePrelogin(conn net.Conn, pkt *Packet, sess *ConnectionSession) (net.Conn, error) {
	var remoteAddr string
	if conn != nil && conn.RemoteAddr() != nil {
		remoteAddr = conn.RemoteAddr().String()
	}

	s.mu.Lock()
	tlsCfg := s.tlsConfig
	requireSSL := s.requireSSL
	s.mu.Unlock()

	// If connection is already wrapped with TLS (e.g. TDS 8.0 direct TLS)
	if _, isTLS := conn.(*tls.Conn); isTLS {
		respPayload := BuildPreloginResponse(EncryptOn)
		if err := sess.writePacket(conn, PacketTabular, respPayload); err != nil {
			return nil, err
		}
		return conn, nil
	}

	opts := ParsePrelogin(pkt.Payload)
	clientEncrypt := EncryptNotSup
	if enc, ok := opts[PreloginOptionEncryption]; ok && len(enc) > 0 {
		clientEncrypt = enc[0]
	}

	var serverEncrypt byte
	shouldDoTLS := false

	if tlsCfg == nil {
		// Like Microsoft SQL Server, if client requests encryption and no custom certificate was configured,
		// automatically provision a self-signed TLS certificate to enable encrypted credentials/session.
		if clientEncrypt == EncryptReq || clientEncrypt == EncryptOn || requireSSL {
			autoCfg, autoErr := tlsutil.NewSelfSignedTLSConfig()
			if autoErr == nil {
				s.mu.Lock()
				s.tlsConfig = autoCfg
				tlsCfg = autoCfg
				s.mu.Unlock()
			}
		}
	}

	if tlsCfg == nil {
		if requireSSL || clientEncrypt == EncryptReq {
			return nil, fmt.Errorf("encryption required but server does not support TLS")
		}
		serverEncrypt = EncryptNotSup
	} else {
		// Server has TLS enabled
		if requireSSL {
			if clientEncrypt == EncryptNotSup {
				return nil, fmt.Errorf("server requires SSL but client does not support encryption")
			}
			serverEncrypt = EncryptReq
			shouldDoTLS = true
		} else {
			switch clientEncrypt {
			case EncryptOn, EncryptReq:
				serverEncrypt = EncryptOn
				shouldDoTLS = true
			case EncryptOff:
				// Client explicitly requested unencrypted connection (Encrypt=False/Optional).
				// Do not force TLS tunnel when requireSSL is false, avoiding untrusted cert rejection.
				serverEncrypt = EncryptNotSup
				shouldDoTLS = false
			default:
				// EncryptNotSup
				serverEncrypt = EncryptNotSup
			}
		}
	}

	// 1. Respond with PRELOGIN options: Version, Encryption, MARS
	respPayload := BuildPreloginResponse(serverEncrypt)
	if err := sess.writePacket(conn, PacketTabular, respPayload); err != nil {
		return nil, err
	}

	// 2. Perform TDS 7.x TLS Handshake if encryption was negotiated.
	// Cap at TLS 1.2 for TDS 7.x Prelogin-encapsulated handshakes: in TLS 1.3,
	// clients (e.g., Node.js tedious / Beekeeper Studio) exit Prelogin framing
	// immediately upon ServerFinished before sending ClientFinished, deadlocking the server.
	if shouldDoTLS {
		tds7TLS := tlsCfg.Clone()
		if tds7TLS.MaxVersion == 0 || tds7TLS.MaxVersion > tls.VersionTLS12 {
			tds7TLS.MaxVersion = tls.VersionTLS12
		}
		handshakeConn := NewTDSHandshakeConn(conn, sess.SPID)
		tlsConn := tls.Server(handshakeConn, tds7TLS)
		if err := tlsConn.Handshake(); err != nil {
			if s.DevMode() {
				log.Printf("[DEV][TDS][PreloginError] TLS handshake failed for %s (spid=%d): %v", remoteAddr, sess.SPID, err)
			}
			return nil, fmt.Errorf("TDS TLS handshake failed: %w", err)
		}
		handshakeConn.FinishHandshake()
		conn = tlsConn
	}

	return conn, nil
}

func (s *Server) rejectUnauthenticated(conn net.Conn, sess *ConnectionSession) {
	errMsg := "Login failed for user. Session is not authenticated."
	errToken := BuildError(18456, 1, 14, errMsg, "LionSQL", "", 1)
	doneToken := BuildDone(TokenDone, DoneError, 0, 0)

	var errResp bytes.Buffer
	errResp.Write(errToken)
	errResp.Write(doneToken)
	_ = sess.writePacket(conn, PacketTabular, errResp.Bytes())
}

func (s *Server) handleLogin7(conn net.Conn, pkt *Packet, sess *ConnectionSession) bool {
	if s.RequireSSL() {
		if _, isTLS := conn.(*tls.Conn); !isTLS {
			errToken := BuildError(18456, 1, 14, "SSL/TLS connection is required.", "LionSQL", "", 1)
			doneToken := BuildDone(TokenDone, DoneError, 0, 0)
			var errResp bytes.Buffer
			errResp.Write(errToken)
			errResp.Write(doneToken)
			_ = sess.writePacket(conn, PacketTabular, errResp.Bytes())
			return false
		}
	}
	if err := s.parseLogin7(pkt.Payload, sess); err != nil {
		var errResp bytes.Buffer
		errResp.Write(BuildError(18456, 1, 14, err.Error(), "LionSQL", "", 1))
		errResp.Write(BuildDone(TokenDone, DoneFinal|DoneError, 0, 0))
		_ = sess.writePacket(conn, PacketTabular, errResp.Bytes())
		return false
	}
	if sess.UserName == "" {
		sess.UserName = "sa"
	}

	// Verify authentication if coordinator auth is enabled or login requires password
	if s.coordinator != nil {
		authSvc := s.coordinator.AuthService()
		if authSvc != nil {
			needsAuth := false
			if s.coordinator.IsAuthEnabled() {
				needsAuth = true
			} else if login, err := authSvc.GetLogin(sess.UserName); err == nil && login != nil && login.PasswordHash != "" {
				needsAuth = true
			}

			if needsAuth {
				authErr := func() error {
					defer func() { sess.Password = "" }()
					if _, err := authSvc.AuthenticateLogin(sess.UserName, sess.Password); err != nil {
						if s.DevMode() {
							log.Printf("[DEV][TDS][LoginFailed] user=%s password_len=%d err=%v", sess.UserName, len(sess.Password), err)
						}
						return err
					}
					return nil
				}()
				if authErr != nil {
					errMsg := fmt.Sprintf("Login failed for user '%s'.", sess.UserName)
					errToken := BuildError(18456, 1, 14, errMsg, "LionSQL", "", 1)
					doneToken := BuildDone(TokenDone, DoneError, 0, 0)

					var errResp bytes.Buffer
					errResp.Write(errToken)
					errResp.Write(doneToken)
					_ = sess.writePacket(conn, PacketTabular, errResp.Bytes())
					return false
				}
				if s.DevMode() {
					log.Printf("[DEV][TDS][LoginSuccess] user=%s", sess.UserName)
				}
			}
		}
		s.coordinator.SetSessionDialect(sess.SessionID, engine.DialectTSQL)
		sessionUser := sess.UserName
		if authSvc != nil {
			if resolved := authSvc.ResolveUserForLogin(sess.UserName); resolved != "" {
				sessionUser = resolved
			}
		}
		s.coordinator.SetSessionUser(sess.SessionID, sessionUser)
		sess.clientSession = s.coordinator.GetSession(sess.SessionID)
		if sess.clientSession != nil && sess.Database != "" {
			sess.clientSession.Mu.Lock()
			sess.clientSession.Database = sess.Database
			if sess.clientSession.Vars != nil {
				sess.clientSession.Vars["current_database"] = sess.Database
			}
			sess.clientSession.Mu.Unlock()
		}
	}

	sess.authenticated = true

	var resp bytes.Buffer

	// 1. LOGINACK token (0xAD)
	loginAck := BuildLoginAck("LionSQL", 15, 0, 2000)
	resp.Write(loginAck)

	// 2. ENVCHANGE for Database (0xE3)
	envDB := BuildEnvChangeDatabase(sess.Database, "master")
	resp.Write(envDB)

	// 3. ENVCHANGE for Collation (0xE3)
	envCollation := BuildEnvChangeCollation(DefaultCollation)
	resp.Write(envCollation)

	// 4. ENVCHANGE for PacketSize (0xE3)
	pktSizeStr := fmt.Sprintf("%d", sess.PacketSize)
	envPkt := BuildEnvChangePacketSize(pktSizeStr, "4096")
	resp.Write(envPkt)

	// 5. DONE token (0xFD)
	done := BuildDone(TokenDone, DoneFinal, 0, 0)
	resp.Write(done)

	_ = sess.writePacket(conn, PacketTabular, resp.Bytes())
	return true
}

func (s *Server) parseLogin7(payload []byte, sess *ConnectionSession) error {
	if len(payload) < 94 {
		return fmt.Errorf("truncated Login7 packet (length %d < 94)", len(payload))
	}

	// TDS Version negotiated by client (offset 4..8, DWORD Big-Endian per MS-TDS 2.2.6.4)
	tdsVer := binary.BigEndian.Uint32(payload[4:8])
	if tdsVer != 0 {
		sess.TDSVersion = tdsVer
	}

	// Packet Size requested by client
	packetSize := binary.LittleEndian.Uint32(payload[8:12])
	if packetSize >= 512 && packetSize <= 32768 {
		sess.PacketSize = packetSize
	}

	// Extract UTF-16LE strings using offset/length pairs
	sess.HostName = readLoginString(payload, 36)
	sess.UserName = readLoginString(payload, 40)
	sess.Password = readLoginPassword(payload, 44)
	sess.AppName = readLoginString(payload, 48)
	dbName := readLoginString(payload, 68)
	if dbName != "" {
		sess.Database = dbName
		sess.LoginDatabase = dbName
	}
	return nil
}

func (s *Server) resetTDSSession(sess *ConnectionSession, opts engine.SessionResetOptions) {
	if s.coordinator != nil {
		_ = s.coordinator.ResetSessionWithOptions(sess.SessionID, opts)
	}
	if sess.LoginDatabase != "" {
		sess.Database = sess.LoginDatabase
		if sess.clientSession != nil {
			sess.clientSession.Mu.Lock()
			sess.clientSession.Database = sess.LoginDatabase
			sess.clientSession.Mu.Unlock()
		}
	}
}

// buildRow formats a row of column values, choosing NBCROW (0xD2) when the negotiated
// TDS version is 7.3 or newer and the row contains one or more NULL values,
// or ROW (0xD1) otherwise.
func (sess *ConnectionSession) buildRow(cols []ColumnInfo, values []any) []byte {
	if sess != nil && sess.TDSVersion >= 0x73000000 {
		for _, v := range values {
			if isNilTdsValue(v) {
				return BuildNBCRow(cols, values)
			}
		}
	}
	return BuildRow(cols, values)
}

// writeRowDirect formats and appends a row to destBuf, choosing NBCROW (0xD2) when negotiated
// TDS version is 7.3 or newer, or ROW (0xD1) otherwise, with zero intermediate []any boxing (P-3).
func (sess *ConnectionSession) writeRowDirect(destBuf *bytes.Buffer, cols []ColumnInfo, row map[string]any, scratchVals []any) {
	sess.writeRowValuesDirect(destBuf, cols, row, nil, scratchVals)
}

func readLoginString(payload []byte, offsetPos int) string {
	if offsetPos+4 > len(payload) {
		return ""
	}
	ib := int(binary.LittleEndian.Uint16(payload[offsetPos : offsetPos+2]))
	cch := int(binary.LittleEndian.Uint16(payload[offsetPos+2 : offsetPos+4]))
	byteLen := cch * 2

	if ib == 0 || cch == 0 || ib+byteLen > len(payload) {
		return ""
	}

	return DecodeUTF16LE(payload[ib : ib+byteLen])
}

// readLoginPassword extracts and de-obfuscates the TDS Login7 password per MS-TDS 2.2.6.4.
func readLoginPassword(payload []byte, offsetPos int) string {
	if offsetPos+4 > len(payload) {
		return ""
	}
	ib := int(binary.LittleEndian.Uint16(payload[offsetPos : offsetPos+2]))
	cch := int(binary.LittleEndian.Uint16(payload[offsetPos+2 : offsetPos+4]))
	byteLen := cch * 2

	if ib == 0 || cch == 0 || ib+byteLen > len(payload) {
		return ""
	}

	raw := payload[ib : ib+byteLen]
	decrypted := make([]byte, len(raw))
	for i, b := range raw {
		b1 := b ^ 0xA5
		decrypted[i] = ((b1 >> 4) & 0x0F) | ((b1 << 4) & 0xF0)
	}

	return DecodeUTF16LE(decrypted)
}

func (s *Server) handleSQLBatch(conn net.Conn, pkt *Packet, sess *ConnectionSession, ctx context.Context) {
	query := extractSQLBatchQuery(pkt.Payload)
	if s.DevMode() {
		log.Printf("[DEV][TDS][SQLBatch] %s", query)
	}
	s.executeQueryAndRespond(conn, query, sess, ctx)
}

// parseAllHeaders checks if payload starts with a valid [MS-TDS] 2.2.5.3 ALL_HEADERS structure.
// If valid, it returns the total header length and true; otherwise it returns 0 and false.
func parseAllHeaders(payload []byte) (int, bool) {
	if len(payload) < 10 {
		return 0, false
	}
	totalLen := int(binary.LittleEndian.Uint32(payload[:4]))
	if totalLen < 10 || totalLen > len(payload) {
		return 0, false
	}
	hdrLen := int(binary.LittleEndian.Uint32(payload[4:8]))
	if hdrLen < 6 || hdrLen > totalLen-4 {
		return 0, false
	}
	hdrType := binary.LittleEndian.Uint16(payload[8:10])
	// HeaderType: 1 = Query Notifications, 2 = Transaction Descriptor, 3 = Trace Activity
	if hdrType != 1 && hdrType != 2 && hdrType != 3 {
		return 0, false
	}
	return totalLen, true
}

func extractSQLBatchQuery(payload []byte) string {
	if len(payload) == 0 {
		return ""
	}

	// Check for ALL_HEADERS (TDS 7.2+)
	if totalHeadersLen, ok := parseAllHeaders(payload); ok {
		sqlBytes := payload[totalHeadersLen:]
		return strings.TrimSpace(strings.Trim(DecodeUTF16LE(sqlBytes), "\x00"))
	}

	// Direct UTF-16LE payload
	return strings.TrimSpace(strings.Trim(DecodeUTF16LE(payload), "\x00"))
}

func (s *Server) handleRPC(conn net.Conn, pkt *Packet, sess *ConnectionSession, ctx context.Context) {
	rpc, err := parseRPCRequest(pkt.Payload)
	if err != nil || rpc == nil {
		errMsg := "invalid or truncated TDS RPC request"
		if err != nil {
			errMsg = err.Error()
		}
		if s.DevMode() {
			log.Printf("[DEV][TDS][RPCParseError] err=%s payloadLen=%d", errMsg, len(pkt.Payload))
		}
		var errResp bytes.Buffer
		errResp.Write(BuildError(102, 1, 15, errMsg, "LionSQL", "", 1))
		errResp.Write(BuildDone(TokenDone, DoneFinal|DoneError, 0, 0))
		_ = sess.writePacket(conn, PacketTabular, errResp.Bytes())
		return
	}

	if s.DevMode() {
		log.Printf("[DEV][TDS][RPC] procID=%d procName=%q params=%d", rpc.ProcID, rpc.ProcName, len(rpc.Params))
	}
	procID := rpc.ProcID
	switch strings.ToLower(rpc.ProcName) {
	case "sp_reset_connection":
		s.resetTDSSession(sess, engine.ResetOptionsAll())
		done := BuildDone(TokenDone, DoneFinal, 0, 0)
		_ = sess.writePacket(conn, PacketTabular, done)
		return
	case "sp_executesql":
		if procID == 0 {
			procID = 10
		}
	case "sp_prepare":
		if procID == 0 {
			procID = 11
		}
	case "sp_execute":
		if procID == 0 {
			procID = 12
		}
	case "sp_prepexec":
		if procID == 0 {
			procID = 13
		}
	case "sp_unprepare":
		if procID == 0 {
			procID = 15
		}
	}

	switch procID {
	case 10: // sp_executesql
		s.handleRPCExecuteSQL(conn, rpc, sess, ctx)
	case 11: // sp_prepare
		s.handleRPCPrepare(conn, rpc, sess)
	case 12: // sp_execute
		s.handleRPCExecute(conn, rpc, sess, ctx)
	case 13: // sp_prepexec
		s.handleRPCPrepExec(conn, rpc, sess, ctx)
	case 15: // sp_unprepare
		s.handleRPCUnprepare(conn, rpc, sess)
	default:
		if rpc.ProcName != "" {
			procName := cleanProcedureName(rpc.ProcName)
			if strings.EqualFold(procName, "sp_reset_connection") {
				s.resetTDSSession(sess, engine.ResetOptionsAll())
				done := BuildDone(TokenDone, DoneFinal, 0, 0)
				_ = sess.writePacket(conn, PacketTabular, done)
				return
			}
			if s.catalog != nil {
				if pMeta, err := s.catalog.GetProcedure(procName); err == nil && pMeta != nil && pMeta.Body != "" {
					if cache := s.BytecodePlanCache(); cache != nil {
						if prog, err := cache.GetOrCompile(pMeta.Body); err == nil && prog != nil {
							// Positional (unnamed) RPC parameters bind by declaration order; named ones bind by name.
							var declared []string
							if !rpcHasNamedParam(rpc.Params) {
								declared = make([]string, len(prog.Params))
								for i, pd := range prog.Params {
									declared[i] = pd.Name
								}
							}
							if s.executeVDBEPreparedFastPath(ctx, conn, prog, rpc.Params, sess, nil, declared, nil) {
								return
							}
						}
					}
				}
			}

			query, qErr := buildSafeExecRPCQuery(rpc.ProcName, rpc.Params)
			if qErr != nil {
				var buf bytes.Buffer
				buf.Write(BuildError(2812, 1, 16, qErr.Error(), "LionSQL", "", 1))
				buf.Write(BuildReturnStatus(-1))
				buf.Write(BuildDoneProc(DoneFinal|DoneError, 0, 0))
				_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
				return
			}
			s.executeRPCAndRespond(conn, query, sess, nil, ctx)
		} else {
			if rpc.ProcID != 0 && rpc.ProcName == "" {
				var buf bytes.Buffer
				buf.Write(BuildError(2812, 1, 16, fmt.Sprintf("Could not find stored procedure 'ProcID %d'.", rpc.ProcID), "LionSQL", "", 1))
				buf.Write(BuildReturnStatus(-1))
				buf.Write(BuildDoneProc(DoneFinal|DoneError, 0, 0))
				_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
				return
			}
			done := BuildDoneProc(DoneFinal, 0, 0)
			_ = sess.writePacket(conn, PacketTabular, done)
		}
	}
}

func isSafeProcSegment(seg string) bool {
	if seg == "" || len(seg) > 128 {
		return false
	}
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '#' && c != '$' {
			return false
		}
	}
	return true
}

func isSafeRPCParamName(name string) bool {
	if len(name) < 2 || len(name) > 128 || name[0] != '@' {
		return false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func buildSafeExecRPCQuery(procName string, params []RPCParam) (string, error) {
	trimmed := strings.TrimSpace(procName)
	if trimmed == "" {
		return "", fmt.Errorf("empty procedure name")
	}
	rawParts := strings.Split(trimmed, ".")
	if len(rawParts) > 3 {
		return "", fmt.Errorf("invalid procedure name %q", procName)
	}
	quotedParts := make([]string, len(rawParts))
	for i, part := range rawParts {
		p := strings.TrimSpace(part)
		if strings.HasPrefix(p, "[") && strings.HasSuffix(p, "]") && len(p) >= 2 {
			p = p[1 : len(p)-1]
		}
		if !isSafeProcSegment(p) {
			return "", fmt.Errorf("invalid procedure identifier segment %q", part)
		}
		quotedParts[i] = "[" + p + "]"
	}
	safeProc := strings.Join(quotedParts, ".")
	if len(params) == 0 {
		return "EXEC " + safeProc, nil
	}
	argStrs := make([]string, 0, len(params))
	for _, p := range params {
		valStr := formatSQLValue(p.Value)
		if p.Name != "" {
			if !isSafeRPCParamName(p.Name) {
				return "", fmt.Errorf("invalid RPC parameter name %q", p.Name)
			}
			argStrs = append(argStrs, fmt.Sprintf("%s = %s", p.Name, valStr))
		} else {
			argStrs = append(argStrs, valStr)
		}
	}
	return fmt.Sprintf("EXEC %s %s", safeProc, strings.Join(argStrs, ", ")), nil
}

func (s *Server) populateTdsPreparedPlans(prep *TdsPreparedStatement) {
	if prep == nil || prep.Query == "" || s.coordinator == nil {
		return
	}
	normalized := replaceQuestionPlaceholders(strings.TrimSpace(prep.Query))
	prep.Plan = s.coordinator.PrepareQueryPlan(normalized)
	if prep.Plan != nil {
		prep.SchemaVersion = prep.Plan.SchemaVersion
	}
}

func rpcParamsToStorageArgs(boundParams []RPCParam) ([]string, []storage.Value, []string) {
	paramNames := make([]string, len(boundParams))
	paramVals := make([]storage.Value, len(boundParams))
	paramStrs := make([]string, len(boundParams))
	for i, bp := range boundParams {
		paramNames[i] = strings.TrimSpace(bp.Name)
		if bp.Value == nil {
			paramVals[i] = storage.NullValue(storage.TypeUnknown)
			paramStrs[i] = "NULL"
			continue
		}
		switch v := bp.Value.(type) {
		case int64:
			paramVals[i] = storage.IntValue(v)
		case int32:
			paramVals[i] = storage.IntValue(int64(v))
		case int16:
			paramVals[i] = storage.IntValue(int64(v))
		case int8:
			paramVals[i] = storage.IntValue(int64(v))
		case uint8:
			paramVals[i] = storage.IntValue(int64(v))
		case int:
			paramVals[i] = storage.IntValue(int64(v))
		case float64:
			paramVals[i] = storage.FloatValue(v)
		case float32:
			paramVals[i] = storage.FloatValue(float64(v))
		case bool:
			paramVals[i] = storage.BoolValue(v)
		case time.Time:
			paramVals[i] = storage.DateTimeValue(v)
		case string:
			paramVals[i] = storage.StringValue(v)
			paramStrs[i] = v
		default:
			paramStrs[i] = fmt.Sprintf("%v", v)
		}
	}
	return paramNames, paramVals, paramStrs
}

func (s *Server) executeTdsPreparedFastPath(
	ctx context.Context,
	conn net.Conn,
	prep *TdsPreparedStatement,
	boundParams []RPCParam,
	sess *ConnectionSession,
	extraTokens func(buf *bytes.Buffer),
) bool {
	if prep == nil || prep.Plan == nil || s.coordinator == nil {
		return false
	}
	if prep.Plan.Tier == engine.PlanTierVDBE && prep.Plan.Program != nil {
		return s.executeVDBEPreparedFastPath(ctx, conn, prep.Plan.Program, boundParams, sess, extraTokens, prep.Plan.ProcParamNames, prep.Plan.ProcParamSlots)
	}
	paramNames, paramVals, paramStrs := rpcParamsToStorageArgs(boundParams)
	res, handled, err := s.coordinator.ExecutePreparedNonVDBEPlan(sess.SessionID, prep.Plan, paramNames, paramVals, paramStrs)
	if !handled {
		return false
	}
	if err != nil {
		s.respondRPCError(conn, sess, err)
		return true
	}
	s.respondRPCQueryResult(conn, res, sess, extraTokens)
	return true
}

func (s *Server) handleRPCPrepare(conn net.Conn, rpc *parsedRPC, sess *ConnectionSession) {
	var paramsDecl string
	var stmt string

	if len(rpc.Params) == 2 {
		if str, ok := rpc.Params[1].Value.(string); ok {
			stmt = str
		}
	} else if len(rpc.Params) >= 3 {
		for _, p := range rpc.Params {
			name := strings.ToLower(strings.TrimSpace(p.Name))
			if name == "@params" {
				if str, ok := p.Value.(string); ok {
					paramsDecl = str
				}
			} else if name == "@stmt" {
				if str, ok := p.Value.(string); ok {
					stmt = str
				}
			}
		}
		if paramsDecl == "" {
			if str, ok := rpc.Params[1].Value.(string); ok {
				paramsDecl = str
			}
		}
		if stmt == "" {
			if str, ok := rpc.Params[2].Value.(string); ok {
				stmt = str
			}
		}
	}

	sess.prepMu.Lock()
	sess.prepCounter++
	handle := sess.prepCounter
	prep := &TdsPreparedStatement{
		Handle:        handle,
		Params:        paramsDecl,
		Query:         stmt,
		SchemaVersion: s.SchemaVersion(),
	}
	s.populateTdsPreparedPlans(prep)
	sess.prepared.Put(prep)
	sess.prepMu.Unlock()

	var buf bytes.Buffer
	WriteReturnStatusDirect(&buf, 0)
	WriteReturnValueIntDirect(&buf, 1, "@handle", handle)
	WriteDoneDirect(&buf, TokenDoneProc, DoneFinal, 0, 0)
	_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
}

func (s *Server) handleRPCExecute(conn net.Conn, rpc *parsedRPC, sess *ConnectionSession, ctx context.Context) {
	var handle int32
	if len(rpc.Params) > 0 {
		handle = toInt32(rpc.Params[0].Value)
	}

	prep, exists := sess.prepared.Get(handle)

	if !exists {
		var buf bytes.Buffer
		buf.Write(BuildError(8179, 1, 16, fmt.Sprintf("Could not find prepared statement with handle %d.", handle), "LionSQL", "", 1))
		buf.Write(BuildReturnStatus(-1))
		buf.Write(BuildDoneProc(DoneFinal|DoneError, 0, 0))
		_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
		return
	}

	var boundParams []RPCParam
	if len(rpc.Params) > 1 {
		boundParams = rpc.Params[1:]
	}

	// [AUDIT-PLAN-CACHE-DDL-INVALIDATION-1] If schema version changed since prepare,
	// validate columns and recompile query against current catalog schema.
	currSchemaVer := s.SchemaVersion()
	if prep.Query != "" && prep.SchemaVersion != currSchemaVer {
		if s.coordinator != nil {
			if err := s.coordinator.ValidatePreparedStatementSchemaForSession(sess.SessionID, prep.Query, engine.DialectDefault); err != nil {
				var buf bytes.Buffer
				buf.Write(BuildError(207, 1, 16, err.Error(), "LionSQL", "", 1))
				buf.Write(BuildReturnStatus(-1))
				buf.Write(BuildDoneProc(DoneFinal|DoneError, 0, 0))
				_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
				return
			}
		}
		prep.Plan = nil
		s.populateTdsPreparedPlans(prep)
		prep.SchemaVersion = currSchemaVer
	}

	// Fast-path: Execute via unified engine.PreparedPlan (PointLookup, VDBE, SelectPlan, DMLPlan)
	if s.executeTdsPreparedFastPath(ctx, conn, prep, boundParams, sess, nil) {
		return
	}

	execSQL := s.buildBoundSQL(prep.Query, prep.Params, boundParams)
	s.executeRPCAndRespond(conn, execSQL, sess, nil, ctx)
}

func (s *Server) handleRPCPrepExec(conn net.Conn, rpc *parsedRPC, sess *ConnectionSession, ctx context.Context) {
	var paramsDecl string
	var stmt string

	if len(rpc.Params) == 2 {
		if str, ok := rpc.Params[1].Value.(string); ok {
			stmt = str
		}
	} else if len(rpc.Params) >= 3 {
		for _, p := range rpc.Params {
			name := strings.ToLower(strings.TrimSpace(p.Name))
			if name == "@params" {
				if str, ok := p.Value.(string); ok {
					paramsDecl = str
				}
			} else if name == "@stmt" {
				if str, ok := p.Value.(string); ok {
					stmt = str
				}
			}
		}
		if paramsDecl == "" {
			if str, ok := rpc.Params[1].Value.(string); ok {
				paramsDecl = str
			}
		}
		if stmt == "" {
			if str, ok := rpc.Params[2].Value.(string); ok {
				stmt = str
			}
		}
	}

	sess.prepMu.Lock()
	sess.prepCounter++
	handle := sess.prepCounter
	prep := &TdsPreparedStatement{
		Handle:        handle,
		Params:        paramsDecl,
		Query:         stmt,
		SchemaVersion: s.SchemaVersion(),
	}
	s.populateTdsPreparedPlans(prep)
	sess.prepared.Put(prep)
	sess.prepMu.Unlock()

	var boundParams []RPCParam
	if len(rpc.Params) > 3 {
		boundParams = rpc.Params[3:]
	}

	// Fast-path: Execute via PointLookupPlan, VDBE Program, or pre-planned SelectPlan
	if s.executeTdsPreparedFastPath(ctx, conn, prep, boundParams, sess, func(buf *bytes.Buffer) {
		WriteReturnValueIntDirect(buf, 1, "@handle", handle)
	}) {
		return
	}

	execSQL := s.buildBoundSQL(stmt, paramsDecl, boundParams)
	s.executeRPCAndRespond(conn, execSQL, sess, func(buf *bytes.Buffer) {
		WriteReturnValueIntDirect(buf, 1, "@handle", handle)
	}, ctx)
}

type tdsCachedMetadata struct {
	schemaVersion uint64
	cols          []ColumnInfo
	metaBytes     []byte
}

func (s *Server) respondExecutionResult(
	conn net.Conn,
	res *runtime.ExecutionResult,
	sess *ConnectionSession,
	extraTokens func(buf *bytes.Buffer),
	prog *proc.Program,
) {
	stream := sess.newStreamWriter(conn, PacketTabular)
	defer func() { _ = stream.Close() }()
	buf := stream.Buffer()

	for _, msg := range res.Logs {
		WriteInfoDirect(buf, 0, 1, 0, msg, "LionSQL", "", 1)
	}

	returnStatus := engine.ReturnStatusFromValue(res.ReturnValue)

	if len(res.ResultSets) > 1 {
		var lastRowCount uint64
		for _, rs := range res.ResultSets {
			if len(rs.Columns) == 0 {
				continue
			}
			qr := &engine.QueryResult{
				Columns: rs.Columns,
				Rows:    rs.Rows,
				Values:  rs.Values,
				Success: true,
			}
			cols := s.inferColumnInfos(qr)
			buf.Write(BuildColMetaData(cols))

			if streamErr := s.streamQueryRows(stream, sess, cols, rs.Rows, rs.Values); streamErr != nil {
				num, state, sev, msg := extractTdsErrorInfo(streamErr)
				buf.Write(BuildError(num, state, sev, msg, "LionSQL", "", 1))
				WriteDoneDirect(buf, TokenDoneInProc, DoneFinal|DoneError, 0xC1, 0)
				_ = stream.Close()
				return
			}

			lastRowCount = uint64(tdsResultRowCount(rs.Rows, rs.Values))
			WriteDoneDirect(buf, TokenDoneInProc, DoneMore|DoneCount, 0xC1, lastRowCount)
		}

		doneStatus := DoneFinal
		if sess.inTx {
			doneStatus |= DoneInXact
		}
		WriteReturnStatusDirect(buf, returnStatus)
		if extraTokens != nil {
			extraTokens(buf)
		}
		WriteDoneDirect(buf, TokenDoneProc, doneStatus, 0xC1, lastRowCount)
	} else if len(res.Columns) > 0 {
		var cols []ColumnInfo
		var metaBytes []byte

		currSchemaVer := s.SchemaVersion()
		if prog != nil {
			if cachedVal := prog.WireColMeta.Load(); cachedVal != nil {
				if cached, ok := cachedVal.(*tdsCachedMetadata); ok && cached != nil && cached.schemaVersion == currSchemaVer && len(cached.cols) == len(res.Columns) {
					cols = cached.cols
					metaBytes = cached.metaBytes
				}
			}
		}

		if metaBytes == nil {
			qr := &engine.QueryResult{
				Columns: res.Columns,
				Rows:    res.Rows,
				Values:  res.Values,
				Success: true,
			}
			cols = s.inferColumnInfos(qr)
			metaBytes = BuildColMetaData(cols)
			if prog != nil {
				prog.WireColMeta.Store(&tdsCachedMetadata{
					schemaVersion: currSchemaVer,
					cols:          cols,
					metaBytes:     metaBytes,
				})
			}
		}

		buf.Write(metaBytes)

		if streamErr := s.streamQueryRows(stream, sess, cols, res.Rows, res.Values); streamErr != nil {
			num, state, sev, msg := extractTdsErrorInfo(streamErr)
			buf.Write(BuildError(num, state, sev, msg, "LionSQL", "", 1))
			WriteDoneDirect(buf, TokenDoneInProc, DoneFinal|DoneError, 0xC1, 0)
			_ = stream.Close()
			return
		}

		doneStatus := DoneFinal
		if sess.inTx {
			doneStatus |= DoneInXact
		}
		doneRowCount := uint64(tdsResultRowCount(res.Rows, res.Values))
		WriteDoneDirect(buf, TokenDoneInProc, DoneMore|DoneCount, 0xC1, doneRowCount)
		WriteReturnStatusDirect(buf, returnStatus)
		if extraTokens != nil {
			extraTokens(buf)
		}
		WriteDoneDirect(buf, TokenDoneProc, doneStatus, 0xC1, doneRowCount)
	} else {
		WriteReturnStatusDirect(buf, returnStatus)
		if extraTokens != nil {
			extraTokens(buf)
		}
		rowCount := uint64(tdsResultRowCount(res.Rows, res.Values))
		if rowCount == 0 && res.RowsAffected > 0 {
			rowCount = uint64(res.RowsAffected)
		}
		doneStatus := DoneFinal
		if sess.inTx {
			doneStatus |= DoneInXact
		}
		WriteDoneDirect(buf, TokenDoneProc, doneStatus|DoneCount, 0xC1, rowCount)
	}

	_ = stream.Close()
}

func (s *Server) handleRPCUnprepare(conn net.Conn, rpc *parsedRPC, sess *ConnectionSession) {
	var handle int32
	if len(rpc.Params) > 0 {
		handle = toInt32(rpc.Params[0].Value)
	}

	sess.prepared.Delete(handle)

	var buf bytes.Buffer
	buf.Write(BuildReturnStatus(0))
	buf.Write(BuildDoneProc(DoneFinal, 0, 0))
	_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
}

func (s *Server) handleRPCExecuteSQL(conn net.Conn, rpc *parsedRPC, sess *ConnectionSession, ctx context.Context) {
	if len(rpc.Params) == 0 {
		done := BuildDoneProc(DoneFinal, 0, 0)
		_ = sess.writePacket(conn, PacketTabular, done)
		return
	}

	var stmt string
	var paramsDecl string
	var boundParams []RPCParam

	stmtFound := false
	paramsFound := false

	// First pass: check for explicitly named @stmt and @params
	for _, p := range rpc.Params {
		name := strings.ToLower(strings.TrimSpace(p.Name))
		if name == "@stmt" {
			if str, ok := p.Value.(string); ok {
				stmt = str
				stmtFound = true
			}
		} else if name == "@params" {
			if str, ok := p.Value.(string); ok {
				paramsDecl = str
				paramsFound = true
			}
		}
	}

	// Second pass: ordinal positional assignment
	// In MS SQL Server sp_executesql, parameter 0 is the statement text regardless of
	// whether the client sent an empty name, @stmt, or an arbitrary driver identifier.
	for i, p := range rpc.Params {
		name := strings.ToLower(strings.TrimSpace(p.Name))
		if name == "@stmt" || name == "@params" {
			continue
		}
		if !stmtFound && i == 0 {
			if str, ok := p.Value.(string); ok {
				stmt = str
				stmtFound = true
				continue
			}
		}
		if !paramsFound && i == 1 {
			if str, ok := p.Value.(string); ok {
				paramsDecl = str
				paramsFound = true
				continue
			}
		}
		boundParams = append(boundParams, p)
	}

	// Fast-path: Execute via unified engine.PreparedPlan (PointLookup, VDBE, SelectPlan, DMLPlan)
	trimmedStmt := strings.TrimSpace(stmt)
	if trimmedStmt != "" && s.coordinator != nil {
		normalizedStmt := replaceQuestionPlaceholders(trimmedStmt)
		plan := s.coordinator.PrepareQueryPlanForSession(sess.SessionID, normalizedStmt, engine.DialectDefault)
		if plan != nil {
			if plan.Program != nil {
				procParamNames := plan.ProcParamNames
				if len(procParamNames) == 0 && paramsDecl != "" {
					decls := parseParamDeclarations(paramsDecl)
					if len(decls) > 0 {
						procParamNames = make([]string, len(decls))
						for i, d := range decls {
							procParamNames[i] = d.Name
						}
					}
				}
				if s.executeVDBEPreparedFastPath(ctx, conn, plan.Program, boundParams, sess, nil, procParamNames, plan.ProcParamSlots) {
					return
				}
			} else if plan.Tier != engine.PlanTierFallback {
				paramNames, paramVals, paramStrs := rpcParamsToStorageArgs(boundParams)
				res, handled, err := s.coordinator.ExecutePreparedNonVDBEPlan(sess.SessionID, plan, paramNames, paramVals, paramStrs)
				if handled {
					if err != nil {
						s.respondRPCError(conn, sess, err)
						return
					}
					s.respondRPCQueryResult(conn, res, sess, nil)
					return
				}
			}
		}
	}

	execSQL := s.buildBoundSQL(stmt, paramsDecl, boundParams)
	s.executeRPCAndRespond(conn, execSQL, sess, nil, ctx)
}

func (s *Server) executeRPCAndRespond(conn net.Conn, query string, sess *ConnectionSession, extraTokens func(buf *bytes.Buffer), ctx context.Context) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		var buf bytes.Buffer
		buf.Write(BuildReturnStatus(0))
		if extraTokens != nil {
			extraTokens(&buf)
		}
		buf.Write(BuildDoneProc(DoneFinal, 0, 0))
		_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
		return
	}

	// Fast-path ping / health check for SELECT 1 via sp_executesql
	if isTdsSelectOne(trimmed) && extraTokens == nil {
		if s.DevMode() {
			log.Printf("[DEV][TDS][FastPathPingRPC] query=%s inTx=%v", trimmed, sess.inTx)
		}
		payload := tdsSelect1RPCPayloadNonTx
		if sess.inTx {
			payload = tdsSelect1RPCPayloadInTx
		}
		_ = sess.writePacket(conn, PacketTabular, payload)
		return
	}

	// SSMS connection environment batch short-circuit (returns 3 result sets: server info, host_platform, connection protocol)
	if s.handleSsmsEnvironmentBatch(conn, trimmed, sess, extraTokens, true) {
		return
	}

	// SSMS SMO Root Server Object Explorer Initialization Batch (#SVer + xp_msver + Server_Urn)
	if s.handleSsmsServerInitBatch(conn, trimmed, sess, extraTokens, true) {
		return
	}

	// SSMS SMO Server Properties & Facets Batch (@HkeyLocal + xp_instance_regread + ServerType)
	if s.handleSsmsServerPropertiesBatch(conn, trimmed, sess, extraTokens, true) {
		return
	}

	// SSMS SMO Server Facet Batch (@MasterPath + IsCaseSensitive + MasterDBPath)
	if s.handleSsmsServerFacetBatch(conn, trimmed, sess, extraTokens, true) {
		return
	}

	// Azure Data Studio / SSMS SMO Database Properties Batch (#temp_data_retention_property + master.sys.databases + AnsiNullDefault)
	if s.handleSsmsDatabasePropertiesBatch(conn, trimmed, sess, extraTokens, true) {
		return
	}



	// System function / version short-circuit
	if cols, vals, ok := matchVersionQuery(trimmed); ok {
		if s.DevMode() {
			log.Printf("[DEV][TDS][Query] %s", trimmed)
		}
		var buf bytes.Buffer
		buf.Write(BuildColMetaData(cols))
		buf.Write(sess.buildRow(cols, vals))
		doneStatus := DoneFinal
		if sess.inTx {
			doneStatus |= DoneInXact
		}
		buf.Write(BuildDone(TokenDoneInProc, DoneMore|DoneCount, 0xC1, 1))
		buf.Write(BuildReturnStatus(0))
		if extraTokens != nil {
			extraTokens(&buf)
		}
		buf.Write(BuildDoneProc(doneStatus, 0xC1, 1))
		_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
		if s.DevMode() {
			colNames := make([]string, len(cols))
			for i, c := range cols {
				colNames[i] = c.Name
			}
			log.Printf("[DEV][TDS][Success] query=%s cols=%v rows=1", trimmed, colNames)
		}
		return
	}

	if s.DevMode() {
		log.Printf("[DEV][TDS][Query] %s", trimmed)
	}

	if ctx == nil {
		ctx = context.Background()
	}
	res, err := s.coordinator.ExecuteSessionSQLContext(ctx, sess.SessionID, trimmed)
	if err != nil {
		if ctx.Err() != nil {
			// Query canceled via Attention packet; do not write error packet
			return
		}
		if s.DevMode() {
			log.Printf("[DEV][TDS][Error] query=%s err=%v", trimmed, err)
		}
		s.respondRPCError(conn, sess, err)
		return
	}
	if s.DevMode() {
		log.Printf("[DEV][TDS][Success] query=%s cols=%v rows=%d duration=%dµs", trimmed, res.Columns, len(res.Rows), res.DurationUS)
	}
	s.respondRPCQueryResult(conn, res, sess, extraTokens, trimmed)
}

func (s *Server) respondRPCError(conn net.Conn, sess *ConnectionSession, err error) {
	var buf bytes.Buffer
	num, state, sev, msg := extractTdsErrorInfo(err)
	buf.Write(BuildError(num, state, sev, msg, "LionSQL", "", 1))
	buf.Write(BuildReturnStatus(-1))
	buf.Write(BuildDoneProc(DoneFinal|DoneError, 0, 0))
	_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
}

func (s *Server) respondRPCQueryResult(conn net.Conn, res *engine.QueryResult, sess *ConnectionSession, extraTokens func(buf *bytes.Buffer), queryOpt ...string) {
	queryStr := ""
	if len(queryOpt) > 0 {
		queryStr = queryOpt[0]
	}
	stream := sess.newStreamWriter(conn, PacketTabular)
	defer func() { _ = stream.Close() }()
	buf := stream.Buffer()

	upperCmd := strings.ToUpper(res.Command)
	for _, msg := range res.Messages {
		if strings.HasPrefix(msg, "Return code: ") || strings.HasPrefix(msg, "Database context set to ") {
			continue
		}
		WriteInfoDirect(buf, 0, 1, 0, msg, "LionSQL", "", 1)
	}
	checkAndWriteEnvChangeDatabase(buf, res, sess)
	if upperCmd == "BEGIN" {
		sess.inTx = true
		sess.txDescriptor = atomic.AddUint64(&s.txCounter, 1)
		buf.Write(BuildEnvChangeBeginTransaction(sess.txDescriptor))
	} else if upperCmd == "COMMIT" {
		if sess.inTx {
			buf.Write(BuildEnvChangeCommitTransaction(sess.txDescriptor))
			sess.inTx = false
			sess.txDescriptor = 0
		}
	} else if upperCmd == "ROLLBACK" {
		if sess.inTx {
			buf.Write(BuildEnvChangeRollbackTransaction(sess.txDescriptor))
			sess.inTx = false
			sess.txDescriptor = 0
		}
	}

	doneStatus := DoneFinal
	if sess.inTx {
		doneStatus |= DoneInXact
	}

	returnStatus := int32(0)
	if res.HasReturnStatus {
		returnStatus = res.ReturnStatus
	}

	for cur := res; cur != nil; cur = cur.Next {
		if len(cur.Columns) > 0 {
			cols := s.inferColumnInfosWithQuery(cur, queryStr)
			buf.Write(BuildColMetaData(cols))

			if streamErr := s.streamQueryRows(stream, sess, cols, cur.Rows, cur.Values); streamErr != nil {
				num, state, sev, msg := extractTdsErrorInfo(streamErr)
				buf.Write(BuildError(num, state, sev, msg, "LionSQL", "", 1))
				WriteDoneDirect(buf, TokenDoneInProc, DoneFinal|DoneError, 0xC1, 0)
				_ = stream.Close()
				return
			}

			WriteDoneDirect(buf, TokenDoneInProc, DoneMore|DoneCount, 0xC1, uint64(tdsResultRowCount(cur.Rows, cur.Values)))
		} else if cur.Next != nil {
			curCmdCode := uint16(0)
			switch strings.ToUpper(cur.Command) {
			case "SELECT":
				curCmdCode = 0xC1
			case "INSERT":
				curCmdCode = 0xC3
			case "DELETE":
				curCmdCode = 0xC4
			case "UPDATE":
				curCmdCode = 0xC5
			default:
				curCmdCode = 0x00
			}
			WriteDoneDirect(buf, TokenDoneInProc, DoneMore|DoneCount, curCmdCode, uint64(cur.RowsAffected))
		}
	}

	cmdCode := uint16(0)
	switch upperCmd {
	case "SELECT":
		cmdCode = 0xC1
	case "INSERT":
		cmdCode = 0xC3
	case "DELETE":
		cmdCode = 0xC4
	case "UPDATE":
		cmdCode = 0xC5
	default:
		cmdCode = 0x00
	}
	WriteReturnStatusDirect(buf, returnStatus)
	if extraTokens != nil {
		extraTokens(buf)
	}

	if len(res.Columns) > 0 {
		WriteDoneDirect(buf, TokenDoneProc, doneStatus, 0xC1, uint64(tdsResultRowCount(res.Rows, res.Values)))
	} else {
		WriteDoneDirect(buf, TokenDoneProc, doneStatus|DoneCount, cmdCode, uint64(res.RowsAffected))
	}

	_ = stream.Close()
}

func (s *Server) buildBoundSQL(query string, paramsDecl string, params []RPCParam) string {
	query = strings.TrimSpace(query)
	query = replaceQuestionPlaceholders(query)
	if len(params) == 0 && strings.TrimSpace(paramsDecl) == "" {
		return query
	}

	decls := parseParamDeclarations(paramsDecl)
	usedParams := make(map[int]bool)
	paramBindings := make(map[string]string)

	// 1. Bind parameters declared in paramsDecl
	for i, decl := range decls {
		cleanName := strings.TrimPrefix(decl.Name, "@")
		var val any = nil
		found := false

		for pIdx, p := range params {
			pClean := strings.TrimPrefix(p.Name, "@")
			if strings.EqualFold(cleanName, pClean) {
				val = p.Value
				found = true
				usedParams[pIdx] = true
				break
			}
		}

		if !found && i < len(params) && !usedParams[i] {
			val = params[i].Value
			found = true
			usedParams[i] = true
		}

		key := strings.ToLower(decl.Name)
		if !strings.HasPrefix(key, "@") {
			key = "@" + key
		}
		paramBindings[key] = formatSQLValue(val)
	}

	// 2. Bind any remaining parameters that weren't in paramsDecl
	for pIdx, p := range params {
		if usedParams[pIdx] {
			continue
		}
		paramName := p.Name
		if paramName == "" {
			paramName = fmt.Sprintf("@P%d", pIdx+1)
		}
		if !strings.HasPrefix(paramName, "@") {
			paramName = "@" + paramName
		}
		paramBindings[strings.ToLower(paramName)] = formatSQLValue(p.Value)
	}

	if len(paramBindings) == 0 {
		return query
	}

	return substituteParamsSinglePass(query, paramBindings)
}

func substituteParamsSinglePass(query string, bindings map[string]string) string {
	return sqlutil.SubstituteParamsSinglePass(query, bindings)
}

func substituteParamOutsideQuotes(query string, paramName string, formattedVal string) string {
	return sqlutil.SubstituteParamOutsideQuotes(query, paramName, formattedVal)
}

func parseParamDeclarations(decl string) []struct{ Name, Type string } {
	var res []struct{ Name, Type string }
	decl = strings.TrimSpace(decl)
	if decl == "" {
		return res
	}

	parts := splitDeclParts(decl)
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		fields := strings.Fields(p)
		if len(fields) >= 2 {
			name := fields[0]
			typeName := strings.Join(fields[1:], " ")
			res = append(res, struct{ Name, Type string }{Name: name, Type: typeName})
		}
	}
	return res
}

func splitDeclParts(s string) []string {
	var parts []string
	var cur strings.Builder
	parenDepth := 0
	for _, r := range s {
		switch r {
		case '(':
			parenDepth++
			cur.WriteRune(r)
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
			cur.WriteRune(r)
		case ',':
			if parenDepth == 0 {
				parts = append(parts, cur.String())
				cur.Reset()
			} else {
				cur.WriteRune(r)
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		parts = append(parts, cur.String())
	}
	return parts
}

func formatSQLValue(v any) string {
	if isNilTdsValue(v) {
		return "NULL"
	}
	v = unwrapTdsOutputValue(v)
	switch val := v.(type) {
	case string:
		return "'" + strings.ReplaceAll(val, "'", "''") + "'"
	case []byte:
		return "0x" + hex.EncodeToString(val)
	case bool:
		if val {
			return "1"
		}
		return "0"
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return fmt.Sprintf("%d", val)
	case float32, float64:
		return fmt.Sprintf("%g", val)
	case time.Time:
		return "'" + val.Format("2006-01-02 15:04:05.999") + "'"
	default:
		return fmt.Sprintf("'%v'", val)
	}
}

func inferSQLType(v any) string {
	if isNilTdsValue(v) {
		return "NVARCHAR(MAX)"
	}
	v = unwrapTdsOutputValue(v)
	switch v.(type) {
	case int, int32:
		return "INT"
	case int64:
		return "BIGINT"
	case int16:
		return "SMALLINT"
	case int8, uint8:
		return "TINYINT"
	case float32:
		return "REAL"
	case float64:
		return "FLOAT"
	case bool:
		return "BIT"
	case time.Time:
		return "DATETIME2"
	case []byte:
		return "VARBINARY(MAX)"
	default:
		return "NVARCHAR(MAX)"
	}
}

func replaceQuestionPlaceholders(query string) string {
	if !strings.Contains(query, "?") {
		return query
	}
	var b strings.Builder
	paramIdx := 1
	inString := false
	var quoteChar rune

	runes := []rune(query)
	for i := 0; i < len(runes); i++ {
		ch := runes[i]
		if inString {
			b.WriteRune(ch)
			if ch == quoteChar {
				if i+1 < len(runes) && runes[i+1] == quoteChar {
					b.WriteRune(runes[i+1])
					i++
				} else {
					inString = false
				}
			}
		} else {
			if ch == '\'' || ch == '"' {
				inString = true
				quoteChar = ch
				b.WriteRune(ch)
			} else if ch == '?' {
				b.WriteString(fmt.Sprintf("@P%d", paramIdx))
				paramIdx++
			} else {
				b.WriteRune(ch)
			}
		}
	}
	return b.String()
}

func toInt32(v any) int32 {
	switch val := v.(type) {
	case int32:
		return val
	case int:
		return int32(val)
	case int64:
		return int32(val)
	case int16:
		return int32(val)
	case int8:
		return int32(val)
	case uint32:
		return int32(val)
	case uint64:
		return int32(val)
	case uint:
		return int32(val)
	default:
		return 0
	}
}

func parseRPCRequest(payload []byte) (*parsedRPC, error) {
	if len(payload) < 2 {
		return nil, io.ErrUnexpectedEOF
	}

	r := bytes.NewReader(payload)

	// Check for ALL_HEADERS in RPC
	if totalHeadersLen, ok := parseAllHeaders(payload); ok {
		_, _ = r.Seek(int64(totalHeadersLen), io.SeekStart)
	}

	var nameLen uint16
	if err := binary.Read(r, binary.LittleEndian, &nameLen); err != nil {
		return nil, err
	}

	res := &parsedRPC{}
	if nameLen == 0xFFFF {
		if err := binary.Read(r, binary.LittleEndian, &res.ProcID); err != nil {
			return nil, err
		}
	} else if nameLen > 0 {
		byteCount := int(nameLen) * 2
		if byteCount > r.Len() {
			return nil, io.ErrUnexpectedEOF
		}
		nameBytes := make([]byte, byteCount)
		if _, err := io.ReadFull(r, nameBytes); err != nil {
			return nil, err
		}
		res.ProcName = DecodeUTF16LE(nameBytes)
	}

	if err := binary.Read(r, binary.LittleEndian, &res.OptionFlags); err != nil {
		return nil, err
	}

	for r.Len() > 0 {
		param, err := readRPCParam(r)
		if err != nil {
			off := len(payload) - r.Len()
			start := max(0, off-16)
			end := min(len(payload), off+16)
			p0 := ""
			if len(res.Params) > 0 {
				p0 = fmt.Sprintf("p0=(name=%q type=0x%02x valType=%T)", res.Params[0].Name, res.Params[0].Type, res.Params[0].Value)
			}
			return nil, fmt.Errorf("%w (proc=%q id=%d offset=%d/%d params=%d %s head=%x ctx=%x)", err, res.ProcName, res.ProcID, off, len(payload), len(res.Params), p0, payload[:min(48, len(payload))], payload[start:end])
		}
		res.Params = append(res.Params, *param)
	}

	return res, nil
}

func readRPCParam(r *bytes.Reader) (*RPCParam, error) {
	paramName, err := ReadBVarChar(r)
	if err != nil {
		return nil, err
	}

	statusFlag, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	isOutput := (statusFlag & 0x01) != 0

	typeByte, err := r.ReadByte()
	if err != nil {
		return nil, err
	}

	val, err := readRPCValue(r, typeByte)
	if err != nil {
		return nil, err
	}

	return &RPCParam{
		Name:     paramName,
		IsOutput: isOutput,
		Type:     typeByte,
		Value:    val,
	}, nil
}

func readRPCValue(r *bytes.Reader, typeByte byte) (any, error) {
	switch typeByte {
	case TypeNull:
		return nil, nil

	case TypeInt1:
		b, err := r.ReadByte()
		return int8(b), err

	case TypeInt2:
		var v int16
		err := binary.Read(r, binary.LittleEndian, &v)
		return v, err

	case TypeInt4:
		var v int32
		err := binary.Read(r, binary.LittleEndian, &v)
		return v, err

	case TypeInt8:
		var v int64
		err := binary.Read(r, binary.LittleEndian, &v)
		return v, err

	case TypeIntN:
		_, err := r.ReadByte() // maxLen
		if err != nil {
			return nil, err
		}
		actualLen, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		switch actualLen {
		case 0:
			return nil, nil
		case 1:
			b, err := r.ReadByte()
			return int8(b), err
		case 2:
			var v int16
			err := binary.Read(r, binary.LittleEndian, &v)
			return v, err
		case 4:
			var v int32
			err := binary.Read(r, binary.LittleEndian, &v)
			return v, err
		case 8:
			var v int64
			err := binary.Read(r, binary.LittleEndian, &v)
			return v, err
		default:
			buf := make([]byte, actualLen)
			if _, err := io.ReadFull(r, buf); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("invalid TDS variable length %d", actualLen)
		}

	case TypeBit:
		b, err := r.ReadByte()
		return b != 0, err

	case TypeBitN:
		_, _ = r.ReadByte() // maxLen
		actualLen, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if actualLen == 0 {
			return nil, nil
		}
		b, err := r.ReadByte()
		return b != 0, err

	case TypeFlt4:
		var v float32
		err := binary.Read(r, binary.LittleEndian, &v)
		return float64(v), err

	case TypeFlt8:
		var v float64
		err := binary.Read(r, binary.LittleEndian, &v)
		return v, err

	case TypeFltN:
		_, _ = r.ReadByte() // maxLen
		actualLen, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		switch actualLen {
		case 0:
			return nil, nil
		case 4:
			var v float32
			err := binary.Read(r, binary.LittleEndian, &v)
			return float64(v), err
		case 8:
			var v float64
			err := binary.Read(r, binary.LittleEndian, &v)
			return v, err
		default:
			buf := make([]byte, actualLen)
			if _, err := io.ReadFull(r, buf); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("invalid TDS variable length %d", actualLen)
		}

	case TypeVarChar: // 0xA7 (also TypeBigVarChar)
		var maxLen uint16
		if err := binary.Read(r, binary.LittleEndian, &maxLen); err != nil {
			return nil, err
		}
		var collation [5]byte
		if _, err := io.ReadFull(r, collation[:]); err != nil {
			return nil, err
		}
		if maxLen == 0xFFFF {
			var plpLen uint64
			if err := binary.Read(r, binary.LittleEndian, &plpLen); err != nil {
				return nil, err
			}
			if plpLen == 0xFFFFFFFFFFFFFFFF {
				return nil, nil
			}
			var plpBuf bytes.Buffer
			for {
				var chunkLen uint32
				if err := binary.Read(r, binary.LittleEndian, &chunkLen); err != nil {
					return nil, err
				}
				if chunkLen == 0 {
					break
				}
				if int64(chunkLen) > int64(r.Len()) || int64(plpBuf.Len())+int64(chunkLen) > MaxTDSMessageSize {
					return nil, io.ErrUnexpectedEOF
				}
				chunk := make([]byte, chunkLen)
				if _, err := io.ReadFull(r, chunk); err != nil {
					return nil, err
				}
				plpBuf.Write(chunk)
			}
			return plpBuf.String(), nil
		}
		var valLen uint16
		if err := binary.Read(r, binary.LittleEndian, &valLen); err != nil {
			return nil, err
		}
		if valLen == 0xFFFF {
			return nil, nil
		}
		if int(valLen) > r.Len() {
			return nil, io.ErrUnexpectedEOF
		}
		buf := make([]byte, valLen)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		return string(buf), nil

	case TypeNVarChar: // 0xE7
		var maxLen uint16
		if err := binary.Read(r, binary.LittleEndian, &maxLen); err != nil {
			return nil, err
		}
		var collation [5]byte
		if _, err := io.ReadFull(r, collation[:]); err != nil {
			return nil, err
		}
		if maxLen == 0xFFFF {
			var plpLen uint64
			if err := binary.Read(r, binary.LittleEndian, &plpLen); err != nil {
				return nil, err
			}
			if plpLen == 0xFFFFFFFFFFFFFFFF {
				return nil, nil
			}
			var plpBuf bytes.Buffer
			for {
				var chunkLen uint32
				if err := binary.Read(r, binary.LittleEndian, &chunkLen); err != nil {
					return nil, err
				}
				if chunkLen == 0 {
					break
				}
				if int64(chunkLen) > int64(r.Len()) || int64(plpBuf.Len())+int64(chunkLen) > MaxTDSMessageSize {
					return nil, io.ErrUnexpectedEOF
				}
				chunk := make([]byte, chunkLen)
				if _, err := io.ReadFull(r, chunk); err != nil {
					return nil, err
				}
				plpBuf.Write(chunk)
			}
			return DecodeUTF16LE(plpBuf.Bytes()), nil
		}
		var valLen uint16
		if err := binary.Read(r, binary.LittleEndian, &valLen); err != nil {
			return nil, err
		}
		if valLen == 0xFFFF {
			return nil, nil
		}
		if int(valLen) > r.Len() {
			return nil, io.ErrUnexpectedEOF
		}
		buf := make([]byte, valLen)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		return DecodeUTF16LE(buf), nil

	case TypeBigBinary, TypeBigVarBin: // 0xAD, 0xA5
		var maxLen uint16
		if err := binary.Read(r, binary.LittleEndian, &maxLen); err != nil {
			return nil, err
		}
		if maxLen == 0xFFFF {
			var plpLen uint64
			if err := binary.Read(r, binary.LittleEndian, &plpLen); err != nil {
				return nil, err
			}
			if plpLen == 0xFFFFFFFFFFFFFFFF {
				return nil, nil
			}
			var plpBuf bytes.Buffer
			for {
				var chunkLen uint32
				if err := binary.Read(r, binary.LittleEndian, &chunkLen); err != nil {
					return nil, err
				}
				if chunkLen == 0 {
					break
				}
				if int64(chunkLen) > int64(r.Len()) || int64(plpBuf.Len())+int64(chunkLen) > MaxTDSMessageSize {
					return nil, io.ErrUnexpectedEOF
				}
				chunk := make([]byte, chunkLen)
				if _, err := io.ReadFull(r, chunk); err != nil {
					return nil, err
				}
				plpBuf.Write(chunk)
			}
			return plpBuf.Bytes(), nil
		}
		var valLen uint16
		if err := binary.Read(r, binary.LittleEndian, &valLen); err != nil {
			return nil, err
		}
		if valLen == 0xFFFF {
			return nil, nil
		}
		if int(valLen) > r.Len() {
			return nil, io.ErrUnexpectedEOF
		}
		buf := make([]byte, valLen)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		return buf, nil

	case TypeGuid: // 0x24
		_, _ = r.ReadByte() // maxLen (16)
		actualLen, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if actualLen == 0 {
			return nil, nil
		}
		buf := make([]byte, actualLen)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		if len(buf) == 16 {
			return fmt.Sprintf("%02x%02x%02x%02x-%02x%02x-%02x%02x-%02x%02x-%02x%02x%02x%02x%02x%02x",
				buf[3], buf[2], buf[1], buf[0],
				buf[5], buf[4],
				buf[7], buf[6],
				buf[8], buf[9],
				buf[10], buf[11], buf[12], buf[13], buf[14], buf[15]), nil
		}
		return string(buf), nil

	case TypeDateN: // 0x28
		actualLen, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if actualLen == 0 {
			return nil, nil
		}
		var buf [3]byte
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			return nil, err
		}
		days := int(buf[0]) | int(buf[1])<<8 | int(buf[2])<<16
		t := time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, days)
		return t.Format("2006-01-02"), nil

	case TypeTimeN: // 0x29
		scale, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if scale > 7 {
			return nil, io.ErrUnexpectedEOF
		}
		actualLen, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if actualLen == 0 {
			return nil, nil
		}
		if int(actualLen) > r.Len() || actualLen > 5 {
			return nil, io.ErrUnexpectedEOF
		}
		buf := make([]byte, actualLen)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		var ticks uint64
		for i := 0; i < int(actualLen); i++ {
			ticks |= uint64(buf[i]) << (8 * i)
		}
		pow10 := uint64(1)
		for s := byte(0); s < scale; s++ {
			pow10 *= 10
		}
		totalSecs := ticks / pow10
		frac := ticks % pow10
		hh := totalSecs / 3600
		mm := (totalSecs % 3600) / 60
		ss := totalSecs % 60
		if scale == 0 {
			return fmt.Sprintf("%02d:%02d:%02d", hh, mm, ss), nil
		}
		return fmt.Sprintf("%02d:%02d:%02d.%0*d", hh, mm, ss, int(scale), frac), nil

	case TypeDateTime2N: // 0x2A
		scale, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		actualLen, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if actualLen == 0 {
			return nil, nil
		}
		if int(actualLen) > r.Len() {
			return nil, io.ErrUnexpectedEOF
		}
		buf := make([]byte, actualLen)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		if actualLen >= 6 {
			timeLen := int(actualLen) - 3
			var ticks uint64
			for i := 0; i < timeLen; i++ {
				ticks |= uint64(buf[i]) << (8 * i)
			}
			var mult uint64 = 1
			for i := int(scale); i < 9; i++ {
				mult *= 10
			}
			dateBytes := buf[timeLen:]
			days := int(dateBytes[0]) | int(dateBytes[1])<<8 | int(dateBytes[2])<<16
			d := time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, days).Add(time.Duration(ticks * mult))
			if d.Nanosecond() > 0 {
				return d.Format("2006-01-02 15:04:05.9999999"), nil
			}
			return d.Format("2006-01-02 15:04:05"), nil
		}
		return string(buf), nil

	case TypeDateTimeOffsetN: // 0x2B
		scale, _ := r.ReadByte()
		actualLen, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if actualLen == 0 {
			return nil, nil
		}
		if int(actualLen) > r.Len() {
			return nil, io.ErrUnexpectedEOF
		}
		buf := make([]byte, actualLen)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		if actualLen >= 8 && actualLen <= 10 {
			timeLen := int(actualLen) - 5
			var ticks uint64
			for i := 0; i < timeLen; i++ {
				ticks |= uint64(buf[i]) << (8 * i)
			}
			nanos := ticks
			for s := int(scale); s < 9; s++ {
				nanos *= 10
			}
			dateBytes := buf[timeLen : timeLen+3]
			days := int(dateBytes[0]) | int(dateBytes[1])<<8 | int(dateBytes[2])<<16
			offsetMins := int16(binary.LittleEndian.Uint16(buf[timeLen+3:]))
			loc := time.FixedZone("", int(offsetMins)*60)
			// TDS DATETIMEOFFSET stores UTC time components + offset
			t := time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, days).Add(time.Duration(nanos)).In(loc)
			return t.Format("2006-01-02 15:04:05"), nil
		}
		return string(buf), nil

	case TypeDateTime4: // 0x3A
		var days, mins uint16
		if err := binary.Read(r, binary.LittleEndian, &days); err != nil {
			return nil, err
		}
		if err := binary.Read(r, binary.LittleEndian, &mins); err != nil {
			return nil, err
		}
		t := epoch1900.AddDate(0, 0, int(days)).Add(time.Duration(mins) * time.Minute)
		return t.Format("2006-01-02 15:04:05"), nil

	case TypeDateTime: // 0x3D
		var days int32
		var ticks uint32
		if err := binary.Read(r, binary.LittleEndian, &days); err != nil {
			return nil, err
		}
		if err := binary.Read(r, binary.LittleEndian, &ticks); err != nil {
			return nil, err
		}
		t := epoch1900.AddDate(0, 0, int(days)).Add(time.Duration(float64(ticks)*10.0/3.0) * time.Millisecond)
		return t.Format("2006-01-02 15:04:05"), nil

	case TypeDateTimeN: // 0x6F
		if _, err := r.ReadByte(); err != nil { // maxLen
			return nil, err
		}
		actualLen, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if actualLen == 0 {
			return nil, nil
		}
		if actualLen == 4 {
			var days, mins uint16
			if err := binary.Read(r, binary.LittleEndian, &days); err != nil {
				return nil, err
			}
			if err := binary.Read(r, binary.LittleEndian, &mins); err != nil {
				return nil, err
			}
			t := epoch1900.AddDate(0, 0, int(days)).Add(time.Duration(mins) * time.Minute)
			return t.Format("2006-01-02 15:04:05"), nil
		}
		if actualLen != 8 {
			return nil, fmt.Errorf("invalid TDS DATETIMEN length: %d", actualLen)
		}
		var days int32
		var ticks uint32
		if err := binary.Read(r, binary.LittleEndian, &days); err != nil {
			return nil, err
		}
		if err := binary.Read(r, binary.LittleEndian, &ticks); err != nil {
			return nil, err
		}
		t := epoch1900.AddDate(0, 0, int(days)).Add(time.Duration(float64(ticks)*10.0/3.0) * time.Millisecond)
		return t.Format("2006-01-02 15:04:05"), nil

	case TypeDecimalN, TypeNumericN: // 0x6A, 0x6C
		_, _ = r.ReadByte() // maxLen
		_, _ = r.ReadByte() // precision
		scale, _ := r.ReadByte()
		actualLen, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if actualLen == 0 {
			return nil, nil
		}
		if int(actualLen) > r.Len() || actualLen > 17 || scale > 38 {
			return nil, io.ErrUnexpectedEOF
		}
		sign, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		intBytes := make([]byte, actualLen-1)
		if _, err := io.ReadFull(r, intBytes); err != nil {
			return nil, err
		}
		beBytes := make([]byte, len(intBytes))
		for i, b := range intBytes {
			beBytes[len(intBytes)-1-i] = b
		}
		bi := new(big.Int).SetBytes(beBytes)
		if sign == 0 {
			bi.Neg(bi)
		}
		return storage.NewDecimal(bi, int32(scale)), nil

	case TypeMoney: // 0x3C
		var high int32
		var low uint32
		if err := binary.Read(r, binary.LittleEndian, &high); err != nil {
			return nil, err
		}
		if err := binary.Read(r, binary.LittleEndian, &low); err != nil {
			return nil, err
		}
		val := (int64(high) << 32) | int64(low)
		return float64(val) / 10000.0, nil

	case TypeMoney4: // 0x7A
		var v int32
		if err := binary.Read(r, binary.LittleEndian, &v); err != nil {
			return nil, err
		}
		return float64(v) / 10000.0, nil

	case TypeMoneyN: // 0x6E
		if _, err := r.ReadByte(); err != nil { // maxLen
			return nil, err
		}
		actualLen, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if actualLen == 0 {
			return nil, nil
		}
		if actualLen == 4 {
			var v int32
			if err := binary.Read(r, binary.LittleEndian, &v); err != nil {
				return nil, err
			}
			return float64(v) / 10000.0, nil
		}
		var high int32
		var low uint32
		if err := binary.Read(r, binary.LittleEndian, &high); err != nil {
			return nil, err
		}
		if err := binary.Read(r, binary.LittleEndian, &low); err != nil {
			return nil, err
		}
		val := (int64(high) << 32) | int64(low)
		return float64(val) / 10000.0, nil

	case 0x63, 0x23: // TypeNText (0x63), TypeText (0x23)
		var maxLen int32
		if err := binary.Read(r, binary.LittleEndian, &maxLen); err != nil {
			return nil, err
		}
		var collation [5]byte
		if _, err := io.ReadFull(r, collation[:]); err != nil {
			return nil, err
		}
		var valLen int32
		if err := binary.Read(r, binary.LittleEndian, &valLen); err != nil {
			return nil, err
		}
		if valLen < 0 {
			return nil, nil
		}
		if int(valLen) > r.Len() {
			return nil, io.ErrUnexpectedEOF
		}
		buf := make([]byte, valLen)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		if typeByte == 0x63 {
			return DecodeUTF16LE(buf), nil
		}
		return string(buf), nil

	case 0x22: // TypeImage (0x22)
		var maxLen int32
		if err := binary.Read(r, binary.LittleEndian, &maxLen); err != nil {
			return nil, err
		}
		var valLen int32
		if err := binary.Read(r, binary.LittleEndian, &valLen); err != nil {
			return nil, err
		}
		if valLen < 0 {
			return nil, nil
		}
		if int(valLen) > r.Len() {
			return nil, io.ErrUnexpectedEOF
		}
		buf := make([]byte, valLen)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		return buf, nil

	default:
		return nil, fmt.Errorf("unsupported TDS RPC type: 0x%02x", typeByte)
	}
}

func (s *Server) handleAttention(conn net.Conn, pkt *Packet, sess *ConnectionSession) {
	done := BuildDone(TokenDone, DoneFinal|DoneAttn, 0, 0)
	_ = sess.writePacket(conn, PacketTabular, done)
}

func (s *Server) handleTransactionManager(conn net.Conn, pkt *Packet, sess *ConnectionSession) {
	payload := pkt.Payload
	if len(payload) < 4 {
		done := BuildDone(TokenDone, DoneFinal, 0, 0)
		_ = sess.writePacket(conn, PacketTabular, done)
		return
	}

	body := payload
	if totalHeadersLen, ok := parseAllHeaders(payload); ok {
		body = payload[totalHeadersLen:]
	}

	if len(body) < 2 {
		done := BuildDone(TokenDone, DoneFinal, 0, 0)
		_ = sess.writePacket(conn, PacketTabular, done)
		return
	}

	rqType := binary.LittleEndian.Uint16(body[:2])
	switch rqType {
	case 5: // tmBeginXact
		err := s.coordinator.BeginSessionTx(sess.SessionID, storage.TxOptions{})
		if err != nil {
			var buf bytes.Buffer
			num, state, sev, msg := extractTdsErrorInfo(err)
			buf.Write(BuildError(num, state, sev, msg, "LionSQL", "", 1))
			buf.Write(BuildDone(TokenDone, DoneFinal|DoneError, 0, 0))
			_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
			return
		}
		sess.inTx = true
		sess.txDescriptor = atomic.AddUint64(&s.txCounter, 1)

		var buf bytes.Buffer
		buf.Write(BuildEnvChangeBeginTransaction(sess.txDescriptor))
		buf.Write(BuildDone(TokenDone, DoneFinal|DoneInXact, 0, 0))
		_ = sess.writePacket(conn, PacketTabular, buf.Bytes())

	case 7: // tmCommitXact
		txDesc := sess.txDescriptor
		err := s.coordinator.CommitSessionTx(sess.SessionID)
		if err != nil {
			var buf bytes.Buffer
			num, state, sev, msg := extractTdsErrorInfo(err)
			buf.Write(BuildError(num, state, sev, msg, "LionSQL", "", 1))
			buf.Write(BuildDone(TokenDone, DoneFinal|DoneError, 0, 0))
			_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
			return
		}
		sess.inTx = false
		sess.txDescriptor = 0

		var buf bytes.Buffer
		buf.Write(BuildEnvChangeCommitTransaction(txDesc))
		buf.Write(BuildDone(TokenDone, DoneFinal, 0, 0))
		_ = sess.writePacket(conn, PacketTabular, buf.Bytes())

	case 8: // tmRollbackXact
		txDesc := sess.txDescriptor
		err := s.coordinator.RollbackSessionTx(sess.SessionID)
		if err != nil {
			var buf bytes.Buffer
			num, state, sev, msg := extractTdsErrorInfo(err)
			buf.Write(BuildError(num, state, sev, msg, "LionSQL", "", 1))
			buf.Write(BuildDone(TokenDone, DoneFinal|DoneError, 0, 0))
			_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
			return
		}
		sess.inTx = false
		sess.txDescriptor = 0

		var buf bytes.Buffer
		buf.Write(BuildEnvChangeRollbackTransaction(txDesc))
		buf.Write(BuildDone(TokenDone, DoneFinal, 0, 0))
		_ = sess.writePacket(conn, PacketTabular, buf.Bytes())

	default:
		done := BuildDone(TokenDone, DoneFinal, 0, 0)
		_ = sess.writePacket(conn, PacketTabular, done)
	}
}

// checkAndWriteEnvChangeDatabase inspects a QueryResult for virtual database context switches
// and writes an ENVCHANGE (0xE3) token to the TDS stream to synchronize client UI context.
func checkAndWriteEnvChangeDatabase(buf *bytes.Buffer, res *engine.QueryResult, sess *ConnectionSession) {
	if res == nil || sess == nil || buf == nil {
		return
	}
	upperCmd := strings.ToUpper(res.Command)
	var newDB string
	for _, msg := range res.Messages {
		if strings.HasPrefix(msg, "Database context set to ") {
			newDB = strings.TrimSuffix(strings.TrimPrefix(msg, "Database context set to "), ".")
			break
		}
	}
	if newDB == "" && upperCmd == "USE" {
		newDB = "master"
	}
	if newDB != "" {
		oldDB := sess.Database
		if oldDB == "" {
			oldDB = "master"
		}
		if newDB != oldDB || upperCmd == "USE" {
			sess.Database = newDB
			buf.Write(BuildEnvChangeDatabase(newDB, oldDB))
		}
	}
}

func (s *Server) executeQueryAndRespond(conn net.Conn, query string, sess *ConnectionSession, ctx context.Context) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		done := BuildDone(TokenDone, DoneFinal, 0, 0)
		_ = sess.writePacket(conn, PacketTabular, done)
		return
	}

	// Fast-path ping / health check for SELECT 1
	if isTdsSelectOne(trimmed) {
		if s.DevMode() {
			log.Printf("[DEV][TDS][FastPathPing] query=%s inTx=%v", trimmed, sess.inTx)
		}
		payload := tdsSelect1PayloadNonTx
		if sess.inTx {
			payload = tdsSelect1PayloadInTx
		}
		_ = sess.writePacket(conn, PacketTabular, payload)
		return
	}

	// SSMS connection environment batch short-circuit (returns 3 result sets: server info, host_platform, connection protocol)
	if s.handleSsmsEnvironmentBatch(conn, trimmed, sess, nil, false) {
		return
	}

	// SSMS SMO Root Server Object Explorer Initialization Batch (#SVer + xp_msver + Server_Urn)
	if s.handleSsmsServerInitBatch(conn, trimmed, sess, nil, false) {
		return
	}

	// SSMS SMO Server Properties & Facets Batch (@HkeyLocal + xp_instance_regread + ServerType)
	if s.handleSsmsServerPropertiesBatch(conn, trimmed, sess, nil, false) {
		return
	}

	// SSMS SMO Server Facet Batch (@MasterPath + IsCaseSensitive + MasterDBPath)
	if s.handleSsmsServerFacetBatch(conn, trimmed, sess, nil, false) {
		return
	}

	// Azure Data Studio / SSMS SMO Database Properties Batch (#temp_data_retention_property + master.sys.databases + AnsiNullDefault)
	if s.handleSsmsDatabasePropertiesBatch(conn, trimmed, sess, nil, false) {
		return
	}

	// Azure Data Studio / SMO cleanup batch may emit `drop table #temp_data_retention_property`
	// even when data retention temp table initialization was skipped.
	if strings.EqualFold(strings.TrimRight(strings.TrimSpace(trimmed), ";"), "drop table #temp_data_retention_property") {
		doneStatus := DoneFinal
		if sess.inTx {
			doneStatus |= DoneInXact
		}
		_ = sess.writePacket(conn, PacketTabular, BuildDone(TokenDone, doneStatus, 0, 0))
		return
	}

	// INSERT BULK statement detection (bcp.exe / SqlBulkCopy preparation)
	if tblName, cols, ok := parseInsertBulkStmt(trimmed); ok {
		sess.bulkTable = tblName
		sess.bulkCols = cols
		doneStatus := DoneFinal
		if sess.inTx {
			doneStatus |= DoneInXact
		}
		done := BuildDone(TokenDone, doneStatus, 0xC1, 0)
		_ = sess.writePacket(conn, PacketTabular, done)
		return
	}



	// System function / version short-circuit
	if cols, vals, ok := matchVersionQuery(trimmed); ok {
		if s.DevMode() {
			log.Printf("[DEV][TDS][Query] %s", trimmed)
		}
		var buf bytes.Buffer
		buf.Write(BuildColMetaData(cols))
		buf.Write(sess.buildRow(cols, vals))
		doneStatus := DoneFinal
		if sess.inTx {
			doneStatus |= DoneInXact
		}
		buf.Write(BuildDone(TokenDone, doneStatus|DoneCount, 0xC1, 1))
		_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
		if s.DevMode() {
			colNames := make([]string, len(cols))
			for i, c := range cols {
				colNames[i] = c.Name
			}
			log.Printf("[DEV][TDS][Success] query=%s cols=%v rows=1", trimmed, colNames)
		}
		return
	}

	if s.DevMode() {
		log.Printf("[DEV][TDS][Query] %s", trimmed)
	}

	if ctx == nil {
		ctx = context.Background()
	}
	res, err := s.coordinator.ExecuteSessionSQLContext(ctx, sess.SessionID, trimmed)
	if err != nil {
		if ctx.Err() != nil {
			// Query canceled via Attention packet; do not write error packet
			return
		}
		if s.DevMode() {
			log.Printf("[DEV][TDS][Error] query=%s err=%v", trimmed, err)
		}
		var buf bytes.Buffer
		num, state, sev, msg := extractTdsErrorInfo(err)
		buf.Write(BuildError(num, state, sev, msg, "LionSQL", "", 1))
		buf.Write(BuildDone(TokenDone, DoneFinal|DoneError, 0, 0))
		_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
		return
	}
	if s.DevMode() {
		log.Printf("[DEV][TDS][Success] query=%s cols=%v rows=%d duration=%dµs", trimmed, res.Columns, len(res.Rows), res.DurationUS)
	}

	stream := sess.newStreamWriter(conn, PacketTabular)
	defer func() { _ = stream.Close() }()
	buf := stream.Buffer()

	upperCmd := strings.ToUpper(res.Command)
	for _, msg := range res.Messages {
		if strings.HasPrefix(msg, "Return code: ") || strings.HasPrefix(msg, "Database context set to ") {
			continue
		}
		WriteInfoDirect(buf, 0, 1, 0, msg, "LionSQL", "", 1)
	}
	checkAndWriteEnvChangeDatabase(buf, res, sess)
	if upperCmd == "BEGIN" {
		sess.inTx = true
		sess.txDescriptor = atomic.AddUint64(&s.txCounter, 1)
		buf.Write(BuildEnvChangeBeginTransaction(sess.txDescriptor))
	} else if upperCmd == "COMMIT" {
		if sess.inTx {
			buf.Write(BuildEnvChangeCommitTransaction(sess.txDescriptor))
			sess.inTx = false
			sess.txDescriptor = 0
		}
	} else if upperCmd == "ROLLBACK" {
		if sess.inTx {
			buf.Write(BuildEnvChangeRollbackTransaction(sess.txDescriptor))
			sess.inTx = false
			sess.txDescriptor = 0
		}
	}

	for cur := res; cur != nil; cur = cur.Next {
		isFinal := (cur.Next == nil)

		doneStatus := DoneFinal
		if !isFinal {
			doneStatus = DoneMore
		}
		if sess.inTx {
			doneStatus |= DoneInXact
		}

		if len(cur.Columns) > 0 {
			cols := s.inferColumnInfosWithQuery(cur, trimmed)
			buf.Write(BuildColMetaData(cols))

			if streamErr := s.streamQueryRows(stream, sess, cols, cur.Rows, cur.Values); streamErr != nil {
				num, state, sev, msg := extractTdsErrorInfo(streamErr)
				buf.Write(BuildError(num, state, sev, msg, "LionSQL", "", 1))
				WriteDoneDirect(buf, TokenDone, DoneFinal|DoneError, 0xC1, 0)
				_ = stream.Close()
				return
			}

			WriteDoneDirect(buf, TokenDone, doneStatus|DoneCount, 0xC1, uint64(len(cur.Rows)))
		} else {
			cmdCode := uint16(0)
			switch strings.ToUpper(cur.Command) {
			case "SELECT":
				cmdCode = 0xC1
			case "INSERT":
				cmdCode = 0xC3
			case "DELETE":
				cmdCode = 0xC4
			case "UPDATE":
				cmdCode = 0xC5
			default:
				cmdCode = 0x00
			}
			WriteDoneDirect(buf, TokenDone, doneStatus|DoneCount, cmdCode, uint64(cur.RowsAffected))
		}
	}

	_ = stream.Close()
}

func (s *Server) inferColumnInfos(res *engine.QueryResult) []ColumnInfo {
	return s.inferColumnInfosWithQuery(res, "")
}

func extractForceStringProjections(query string, numCols int) []bool {
	if query == "" || numCols <= 0 || !sqlutil.HasPrefixKeyword(query, "SELECT") {
		return nil
	}
	selIdx := sqlutil.FindTopLevelKeyword(query, "SELECT")
	if selIdx == -1 {
		return nil
	}
	rest := strings.TrimSpace(query[selIdx+len("SELECT"):])
	if fromIdx := sqlutil.FindTopLevelKeyword(rest, "FROM"); fromIdx != -1 {
		rest = rest[:fromIdx]
	}
	parts := sqlutil.SplitTopLevel(rest, ',')
	if len(parts) != numCols {
		return nil
	}
	flags := make([]bool, numCols)
	for i, p := range parts {
		exprPart := strings.TrimSpace(p)
		if expr, _, hasAlias := sqlutil.SplitProjectionAlias(exprPart); hasAlias {
			exprPart = strings.TrimSpace(expr)
		}
		parser := proc.NewParser(proc.NewLexer(exprPart))
		ast := parser.ParseExpr()
		if ast == nil || len(parser.Errors()) > 0 {
			continue
		}
		switch e := ast.(type) {
		case *proc.CastExpr:
			if e.TargetType == storage.TypeVarChar {
				flags[i] = true
			}
		case *proc.FunctionCallExpr:
			fn := strings.ToUpper(e.Name)
			switch fn {
			case "UPPER", "LOWER", "LTRIM", "RTRIM", "TRIM", "CONCAT", "CONCAT_WS", "FORMAT", "STR", "QUOTENAME",
				"LEFT", "RIGHT", "SUBSTRING", "SUBSTR", "REPLACE", "STUFF", "REVERSE", "REPLICATE", "SPACE", "TRANSLATE":
				flags[i] = true
			case "CONVERT":
				if len(e.Args) >= 1 && sqlutil.ContainsKeyword(e.Args[0].String(), "CHAR", true) {
					flags[i] = true
				}
			}
		}
	}
	return flags
}

// lookupDecimalColumnMeta resolves a result column back to its underlying table schema
// DECIMAL/NUMERIC column when QueryResult.ColumnTypes does not carry the type (e.g.
// subqueries, ABS(col), NULLIF(col, 0), COALESCE(col, ...), OUTPUT INSERTED.col).
func (s *Server) lookupDecimalColumnMeta(query string, colIdx int, colName string, colCount int) (int, int, bool) {
	if s == nil || s.engine == nil || query == "" {
		return 0, 0, false
	}
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return 0, 0, false
	}

	// Skip multi-table JOIN queries where picking the first FROM table could misbind aliases.
	if sqlutil.ContainsKeyword(trimmed, "JOIN", true) {
		return 0, 0, false
	}
	var tblName string
	lex := proc.NewLexer(trimmed)
	var prev proc.Token
	for {
		tok := lex.NextToken()
		if tok.Type == proc.TokenEOF {
			break
		}
		if (prev.Type == proc.TokenFrom || prev.Type == proc.TokenInto || prev.Type == proc.TokenUpdate ||
			strings.EqualFold(prev.Literal, "FROM") || strings.EqualFold(prev.Literal, "INTO") || strings.EqualFold(prev.Literal, "UPDATE")) &&
			tok.Type == proc.TokenIdent && tok.Literal != "" {
			tblName = strings.Trim(tok.Literal, "[]\"'`")
			if _, bare, ok := proc.ParseQualifiedIdent(tblName); ok {
				tblName = bare
			}
			break
		}
		prev = tok
	}
	if tblName == "" {
		return 0, 0, false
	}
	schema, err := s.engine.GetTable(tblName)
	if err != nil || schema == nil {
		return 0, 0, false
	}

	cand := strings.Trim(strings.TrimSpace(colName), "[]\"'`")
	if _, bare, ok := proc.ParseQualifiedIdent(cand); ok {
		cand = bare
	}
	if col, _, found := schema.FindColumn(cand); found && col.Type == storage.TypeDecimal {
		p := col.Precision
		if p < 1 || p > 38 {
			p = 38
		}
		return p, col.Scale, true
	}

	if !sqlutil.HasPrefixKeyword(trimmed, "SELECT") {
		return 0, 0, false
	}
	fIdx := sqlutil.FindTopLevelKeyword(trimmed, "FROM")
	if fIdx <= 6 {
		return 0, 0, false
	}
	sPart := strings.TrimSpace(trimmed[6:fIdx])
	if sqlutil.HasPrefixKeyword(sPart, "DISTINCT") {
		sPart = strings.TrimSpace(sPart[8:])
	}
	projs := sqlutil.SplitTopLevel(sPart, ',')
	if len(projs) != colCount || colIdx < 0 || colIdx >= len(projs) {
		return 0, 0, false
	}
	expr := strings.TrimSpace(projs[colIdx])
	if e, _, hasAs := sqlutil.SplitAsAlias(expr); hasAs {
		expr = strings.TrimSpace(e)
	}
	expr = unwrapDecimalWrapperExpr(expr)
	if _, bare, ok := proc.ParseQualifiedIdent(expr); ok {
		expr = bare
	}
	if col, _, found := schema.FindColumn(strings.Trim(expr, "[]\"'`")); found && col.Type == storage.TypeDecimal {
		p := col.Precision
		if p < 1 || p > 38 {
			p = 38
		}
		return p, col.Scale, true
	}
	return 0, 0, false
}

func unwrapDecimalWrapperExpr(expr string) string {
	cur := strings.TrimSpace(expr)
	for depth := 0; depth < 4; depth++ {
		upper := strings.ToUpper(cur)
		unwrapped := false
		for _, fn := range []string{"ABS(", "NULLIF(", "COALESCE(", "ISNULL("} {
			if strings.HasPrefix(upper, fn) {
				openIdx := len(fn) - 1
				if closeIdx := sqlutil.FindMatchingParen(cur, openIdx); closeIdx == len(cur)-1 {
					args := sqlutil.SplitTopLevel(cur[openIdx+1:closeIdx], ',')
					if len(args) > 0 {
						cur = strings.TrimSpace(args[0])
						unwrapped = true
						break
					}
				}
			}
		}
		if !unwrapped {
			break
		}
	}
	return cur
}

func (s *Server) inferColumnInfosWithQuery(res *engine.QueryResult, query string) []ColumnInfo {
	cols := make([]ColumnInfo, len(res.Columns))
	forceString := extractForceStringProjections(query, len(res.Columns))

	for i, colName := range res.Columns {
		colType := TypeNVarChar
		colSize := 4000
		scale := 0
		precision := 0
		nullable := true

		lowerCol := strings.ToLower(colName)
		isSchemaDecimal := i < len(res.ColumnTypes) && res.ColumnTypes[i] == storage.TypeDecimal
		if isSchemaDecimal {
			colType = TypeNumericN
			colSize = 17
			precision = 38
		} else if p, sc, ok := s.lookupDecimalColumnMeta(query, i, colName, len(res.Columns)); ok {
			isSchemaDecimal = true
			colType = TypeNumericN
			colSize = 17
			precision = p
			scale = sc
		} else if lowerCol == "create_date" || lowerCol == "modify_date" || lowerCol == "createdate" || lowerCol == "modifydate" {
			colType = TypeDateTimeN
			colSize = 8
		} else if strings.Contains(lowerCol, "datetimeoffset") || strings.Contains(lowerCol, "offset") {
			colType = TypeDateTimeOffsetN
			colSize = 10
			scale = 7
		} else if strings.Contains(lowerCol, "datetime2") {
			colType = TypeDateTime2N
			colSize = 8
			scale = 7
		} else if lowerCol == "getdate" || lowerCol == "now" || lowerCol == "current_timestamp" || lowerCol == "getutcdate" || lowerCol == "sysdatetime" || lowerCol == "sysutcdatetime" || strings.HasSuffix(lowerCol, "datetime") || strings.HasSuffix(lowerCol, "timestamp") {
			colType = TypeDateTimeN
			colSize = 8
		} else if strings.HasSuffix(lowerCol, "date") {
			colType = TypeDateN
			colSize = 3
		} else if lowerCol == "time" || strings.HasSuffix(lowerCol, "_time") || strings.HasSuffix(lowerCol, "time_only") {
			colType = TypeTimeN
			colSize = 5
			scale = 7
		} else if strings.HasSuffix(lowerCol, "time") || lowerCol == "created" || lowerCol == "modified" || strings.HasSuffix(lowerCol, "_at") {
			colType = TypeDateTimeN
			colSize = 8
		} else if strings.HasSuffix(lowerCol, "guid") || strings.HasSuffix(lowerCol, "uuid") || lowerCol == "uniqueidentifier" {
			colType = TypeGuid
			colSize = 16
		} else if lowerCol == "number" || lowerCol == "colid" || strings.Contains(lowerCol, "smallint") {
			colType = TypeIntN
			colSize = 2
		} else if lowerCol == "object_id" || lowerCol == "objectid" || lowerCol == "column_id" || lowerCol == "columnid" || lowerCol == "schema_id" || lowerCol == "schemaid" || lowerCol == "parent_object_id" || lowerCol == "parentobjectid" || lowerCol == "principal_id" || lowerCol == "principalid" || lowerCol == "index_id" || lowerCol == "indexid" {
			colType = TypeIntN
			colSize = 4
		} else if lowerCol == "type" {
			colType = TypeVarChar
			colSize = 255
		} else if strings.Contains(lowerCol, "varbinary") || strings.Contains(lowerCol, "binary") || strings.Contains(lowerCol, "image") || strings.Contains(lowerCol, "_bin") || strings.HasSuffix(lowerCol, "bin") {
			colType = TypeBigVarBin
			colSize = 8000
		} else if isBoolMetadataColName(lowerCol) {
			colType = TypeBitN
			colSize = 1
		}

		// Scan non-null sample values from rows (skip heuristic override when schema type is already DECIMAL)
		numSampleRows := tdsResultRowCount(res.Rows, res.Values)
		for rowIdx := 0; !isSchemaDecimal && rowIdx < numSampleRows; rowIdx++ {
			if rawV := tdsSampleRowVal(res, rowIdx, i, colName); rawV != nil {
				v := unwrapTdsOutputValue(rawV)
				if v == nil {
					continue
				}
				switch val := v.(type) {
				case int, int64, int32, int16, int8:
					colType = TypeIntN
					intVal := toInt64(val)
					// In SQL Server & ADO.NET (Microsoft.Data.SqlClient), standard integer is 4-byte INT (SqlDbType.Int / System.Int32).
					// Default to 4 bytes unless the value exceeds 32-bit range or column name explicitly denotes 64-bit bigint,
					// preventing System.InvalidCastException in SqlBuffer.get_Int32() when client callers invoke reader.GetInt32().
					// Smallint (colSize = 2) is required for SMO stored procedure Number / colid to prevent DataProvider.GetInt16 InvalidCastException.
					if intVal > 2147483647 || intVal < -2147483648 ||
						strings.Contains(lowerCol, "bigint") || strings.Contains(lowerCol, "bytes") ||
						strings.Contains(lowerCol, "lsn") || strings.Contains(lowerCol, "sequence") ||
						lowerCol == "editionid" {
						colSize = 8
					} else if lowerCol == "number" || lowerCol == "colid" || strings.Contains(lowerCol, "smallint") {
						colSize = 2
					} else if colSize != 8 {
						colSize = 4
					}
				case float32:
					colType = TypeFltN
					colSize = 4
				case float64:
					colType = TypeFltN
					colSize = 8
				case storage.Decimal:
					colType = TypeNumericN
					colSize = 17
					precision = 38
					scale = int(val.Scale())
				case *storage.Decimal:
					colType = TypeNumericN
					colSize = 17
					precision = 38
					scale = int(val.Scale())
				case bool:
					colType = TypeBitN
					colSize = 1
				case time.Time:
					if strings.Contains(lowerCol, "datetimeoffset") || strings.Contains(lowerCol, "offset") {
						colType = TypeDateTimeOffsetN
						colSize = 10
						scale = 7
					} else if strings.Contains(lowerCol, "datetime2") {
						colType = TypeDateTime2N
						colSize = 8
						scale = 7
					} else if lowerCol == "time" || strings.HasSuffix(lowerCol, "_time") || strings.HasSuffix(lowerCol, "time_only") {
						colType = TypeTimeN
						colSize = 5
						scale = 7
					} else if lowerCol == "getdate" || lowerCol == "now" || lowerCol == "current_timestamp" || lowerCol == "getutcdate" || lowerCol == "sysdatetime" || lowerCol == "sysutcdatetime" || lowerCol == "create_date" || lowerCol == "modify_date" || lowerCol == "createdate" || lowerCol == "modifydate" || strings.HasSuffix(lowerCol, "datetime") || strings.HasSuffix(lowerCol, "timestamp") || lowerCol == "created" || lowerCol == "modified" {
						colType = TypeDateTimeN
						colSize = 8
					} else if strings.HasSuffix(lowerCol, "date") {
						colType = TypeDateN
						colSize = 3
					} else {
						colType = TypeDateTimeN
						colSize = 8
					}
				case string:
					if i < len(forceString) && forceString[i] {
						colType = TypeNVarChar
						if len(val) > 4000 {
							colSize = -1
						} else {
							colSize = 4000
						}
					} else if isUUIDString(val) {
						colType = TypeGuid
						colSize = 16
					} else if lowerCol == "create_date" || lowerCol == "modify_date" || lowerCol == "createdate" || lowerCol == "modifydate" {
						colType = TypeDateTimeN
						colSize = 8
					} else if isDateTimeString(val) && (strings.Contains(lowerCol, "datetimeoffset") || strings.Contains(lowerCol, "offset")) && (strings.Contains(val, "+") || strings.Contains(val, "-") || strings.HasSuffix(strings.ToUpper(val), "Z")) {
						colType = TypeDateTimeOffsetN
						colSize = 10
						scale = 7
					} else if strings.Contains(lowerCol, "datetime2") {
						colType = TypeDateTime2N
						colSize = 8
						scale = 7
					} else if isDateString(val) {
						colType = TypeDateN
						colSize = 3
					} else if isDateTimeString(val) || strings.HasSuffix(lowerCol, "_at") {
						colType = TypeDateTimeN
						colSize = 8
					} else if isTimeString(val) {
						colType = TypeTimeN
						colSize = 5
						scale = 7
					} else if lowerCol == "type" {
						colType = TypeVarChar
						colSize = 255
						if len(val) > colSize {
							colSize = len(val)
						}
					} else if decodedBin, ok := decodeHexBinaryString(val); ok {
						colType = TypeBigVarBin
						if len(decodedBin) > 8000 || strings.Contains(lowerCol, "max") || strings.Contains(lowerCol, "lob") {
							colSize = -1
						} else if len(decodedBin) > 0 {
							colSize = len(decodedBin)
						} else {
							colSize = 50
						}
					} else if strings.Contains(lowerCol, "varbinary") || strings.Contains(lowerCol, "binary") || strings.Contains(lowerCol, "image") || strings.Contains(lowerCol, "_bin") || strings.HasSuffix(lowerCol, "bin") {
						colType = TypeBigVarBin
						if len(val) > 8000 || strings.Contains(lowerCol, "max") || strings.Contains(lowerCol, "lob") {
							colSize = -1
						} else if len(val) > 0 {
							colSize = len(val)
						} else {
							colSize = 50
						}
					} else {
						scale = 0
						if len(val) > 4000 || strings.Contains(lowerCol, "max") || strings.Contains(lowerCol, "lob") {
							colType = TypeNVarChar
							colSize = -1
						} else {
							colType = TypeNVarChar
							colSize = 4000
						}
					}
				case []byte:
					if len(val) > 8000 || strings.Contains(lowerCol, "max") || strings.Contains(lowerCol, "lob") {
						colType = TypeBigVarBin
						colSize = -1
					} else {
						colType = TypeBigVarBin
						colSize = len(val)
					}
				}
				break
			}
		}

		// Prevent TypeGuid / Date / Time silent data corruption when a VARCHAR column has mixed string values
		if colType == TypeGuid || colType == TypeDateN || colType == TypeTimeN || colType == TypeDateTimeN || colType == TypeDateTime2N {
			for rowIdx := 0; rowIdx < numSampleRows; rowIdx++ {
				rawV := tdsSampleRowVal(res, rowIdx, i, colName)
				if rawV == nil {
					continue
				}
				if strVal, isStr := unwrapTdsOutputValue(rawV).(string); isStr {
					s := strings.TrimSpace(strVal)
					if s == "" {
						continue
					}
					switch colType {
					case TypeGuid:
						if !isUUIDString(s) {
							colType = TypeNVarChar
							colSize = 4000
						}
					case TypeDateN:
						if !isDateString(s) {
							colType = TypeNVarChar
							colSize = 4000
						}
					case TypeTimeN:
						if !isTimeString(s) {
							colType = TypeNVarChar
							colSize = 4000
						}
					case TypeDateTimeN, TypeDateTime2N:
						if !isDateString(s) && !isDateTimeString(s) {
							colType = TypeNVarChar
							colSize = 4000
						}
					}
					if colType == TypeNVarChar {
						break
					}
				}
			}
		}

		// Compute max scale across all rows for TypeNumericN/TypeDecimalN and demote on non-numeric values.
		if colType == TypeNumericN || colType == TypeDecimalN {
			for rowIdx := 0; rowIdx < numSampleRows; rowIdx++ {
				rawV := tdsSampleRowVal(res, rowIdx, i, colName)
				if rawV == nil {
					continue
				}
				u := unwrapTdsOutputValue(rawV)
				if u == nil {
					continue
				}
				switch v := u.(type) {
				case storage.Decimal:
					if int(v.Scale()) > scale {
						scale = int(v.Scale())
					}
				case *storage.Decimal:
					if v != nil && int(v.Scale()) > scale {
						scale = int(v.Scale())
					}
				case int, int64, int32, int16, int8:
					// Integers convert cleanly into DECIMAL/NUMERIC
				case string:
					if d, err := storage.ParseDecimal(strings.TrimSpace(v)); err == nil {
						if int(d.Scale()) > scale {
							scale = int(d.Scale())
						}
					} else {
						colType = TypeNVarChar
						colSize = 4000
						precision = 0
						scale = 0
					}
				default:
					colType = TypeNVarChar
					colSize = 4000
					precision = 0
					scale = 0
				}
				if colType == TypeNVarChar {
					break
				}
			}
			if colType == TypeNumericN || colType == TypeDecimalN {
				if scale > 38 {
					scale = 38
				}
				if precision < 1 || precision > 38 {
					precision = 38
				}
				if precision < scale {
					precision = scale
				}
			}
		}

		// Prevent TypeBitN / TypeIntN truncation when later rows promote to int, float, datetime, decimal, or string.
		if colType == TypeIntN || colType == TypeBitN {
			for rowIdx := 0; rowIdx < numSampleRows; rowIdx++ {
				rawV := tdsSampleRowVal(res, rowIdx, i, colName)
				if rawV == nil {
					continue
				}
				u := unwrapTdsOutputValue(rawV)
				if u == nil {
					continue
				}
				switch v := u.(type) {
				case int, int64, int32, int16, int8:
					iv := toInt64(v)
					if colType == TypeBitN {
						colType = TypeIntN
						colSize = 4
					}
					if colSize < 8 && (iv > 2147483647 || iv < -2147483648) {
						colSize = 8
					}
				case time.Time:
					colType = TypeDateTimeN
					colSize = 8
				case float32, float64:
					colType = TypeFltN
					colSize = 8
				case storage.Decimal:
					colType = TypeNumericN
					colSize = 17
					precision = 38
					scale = int(v.Scale())
				case *storage.Decimal:
					if v != nil {
						colType = TypeNumericN
						colSize = 17
						precision = 38
						scale = int(v.Scale())
					}
				case string:
					s := strings.TrimSpace(v)
					if s == "" {
						continue
					}
					if iv, err := strconv.ParseInt(s, 10, 64); err != nil {
						colType = TypeNVarChar
						colSize = 4000
					} else {
						if colType == TypeBitN {
							colType = TypeIntN
							colSize = 4
						}
						if colSize < 8 && (iv > 2147483647 || iv < -2147483648) {
							colSize = 8
						}
					}
				}
				if colType != TypeIntN && colType != TypeBitN {
					break
				}
			}
		}

		// Ensure any later row exceeding the non-PLP 8000-byte limit promotes the column to PLP (-1).
		if colSize != -1 && (colType == TypeNVarChar || colType == TypeVarChar || colType == TypeBigVarBin) {
			maxBytes := 8000
			if colType == TypeNVarChar {
				maxBytes = 4000
			}
			for rowIdx := 0; rowIdx < numSampleRows; rowIdx++ {
				rawV := tdsSampleRowVal(res, rowIdx, i, colName)
				if rawV == nil {
					continue
				}
				u := unwrapTdsOutputValue(rawV)
				if u == nil {
					continue
				}
				switch v := u.(type) {
				case string:
					if len(v) > maxBytes {
						colSize = -1
					}
				case []byte:
					if len(v) > 8000 {
						colSize = -1
					}
				}
				if colSize == -1 {
					break
				}
			}
		}

		cleanCol := CleanTDSColumnName(colName)
		if cleanCol == "" {
			cleanCol = colName
		}

		cols[i] = ColumnInfo{
			Name:      cleanCol,
			Type:      colType,
			Size:      colSize,
			Scale:     scale,
			Precision: precision,
			Nullable:  nullable,
			IsPLP:     colSize == -1,
		}
	}

	return cols
}

func isUUIDString(s string) bool {
	cleaned := strings.Trim(strings.TrimSpace(s), "'\"{}")
	if len(cleaned) == 36 && cleaned[8] == '-' && cleaned[13] == '-' && cleaned[18] == '-' && cleaned[23] == '-' {
		for i, c := range cleaned {
			if i == 8 || i == 13 || i == 18 || i == 23 {
				continue
			}
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false
			}
		}
		return true
	}
	return false
}

func isDateString(s string) bool {
	if len(s) == 10 && s[4] == '-' && s[7] == '-' {
		for i, c := range s {
			if i == 4 || i == 7 {
				continue
			}
			if c < '0' || c > '9' {
				return false
			}
		}
		return true
	}
	return false
}

func isDateTimeString(s string) bool {
	if len(s) >= 19 && s[4] == '-' && s[7] == '-' && (s[10] == ' ' || s[10] == 'T') && s[13] == ':' && s[16] == ':' {
		return true
	}
	return false
}

func isTimeString(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) >= 8 && s[2] == ':' && s[5] == ':' {
		for i, c := range s {
			if i == 2 || i == 5 || (i == 8 && c == '.') {
				continue
			}
			if c < '0' || c > '9' {
				return false
			}
		}
		return true
	}
	return false
}

func matchVersionQuery(trimmed string) ([]ColumnInfo, []any, bool) {
	if !sqlutil.ContainsKeyword(trimmed, "SELECT", false) {
		return nil, nil, false
	}

	// 1. DbGate 4-column version & edition detection query (requires @@VERSION, PRODUCTVERSION, ENGINEEDITION, and VERSIONTEXT)
	if sqlutil.ContainsKeyword(trimmed, "@@VERSION", false) && sqlutil.ContainsKeyword(trimmed, "PRODUCTVERSION", false) && sqlutil.ContainsKeyword(trimmed, "ENGINEEDITION", false) && sqlutil.ContainsKeyword(trimmed, "VERSIONTEXT", false) {
		cols := []ColumnInfo{
			{Name: "version", Type: TypeNVarChar, Size: 4000, Nullable: false},
			{Name: "productVersion", Type: TypeNVarChar, Size: 128, Nullable: false},
			{Name: "engineEdition", Type: TypeIntN, Size: 4, Nullable: true},
			{Name: "versionText", Type: TypeNVarChar, Size: 128, Nullable: false},
		}
		vals := []any{
			"Microsoft SQL Server 2019 (RTM) - 15.0.2000.5 (X64) - LionSQL Engine",
			"15.0.2000.5",
			int32(3),
			"SQL Server 2019",
		}
		return cols, vals, true
	}

	// 2. Standard standalone single @@VERSION probe
	if sqlutil.ContainsKeyword(trimmed, "@@VERSION", false) && sqlutil.FindTopLevelChar(trimmed, ',') == -1 && !sqlutil.ContainsKeyword(trimmed, "FROM", false) {
		colName := "version"
		if asIdx := sqlutil.FindTopLevelKeyword(trimmed, "AS"); asIdx != -1 {
			alias := strings.TrimSpace(trimmed[asIdx+len("AS"):])
			if commaIdx := sqlutil.FindTopLevelChar(alias, ','); commaIdx != -1 {
				alias = alias[:commaIdx]
			}
			alias = strings.Trim(alias, ";, []\"'\r\n\t")
			if alias != "" {
				colName = alias
			}
		}
		cols := []ColumnInfo{
			{Name: colName, Type: TypeNVarChar, Size: 4000, Nullable: false},
		}
		vals := []any{
			"Microsoft SQL Server 2019 (RTM) - 15.0.2000.5 (X64) - LionSQL Engine",
		}
		return cols, vals, true
	}

	// 2.1. Standard standalone single @@MICROSOFTVERSION probe
	if sqlutil.ContainsKeyword(trimmed, "@@MICROSOFTVERSION", false) && sqlutil.FindTopLevelChar(trimmed, ',') == -1 && !sqlutil.ContainsKeyword(trimmed, "FROM", false) {
		colName := "MicrosoftVersion"
		if asIdx := sqlutil.FindTopLevelKeyword(trimmed, "AS"); asIdx != -1 {
			alias := strings.TrimSpace(trimmed[asIdx+len("AS"):])
			if commaIdx := sqlutil.FindTopLevelChar(alias, ','); commaIdx != -1 {
				alias = alias[:commaIdx]
			}
			alias = strings.Trim(alias, ";, []\"'\r\n\t")
			if alias != "" {
				colName = alias
			}
		}
		cols := []ColumnInfo{
			{Name: colName, Type: TypeIntN, Size: 4, Nullable: false},
		}
		vals := []any{int32(251660240)}
		return cols, vals, true
	}

	// 3. Standalone single-expression SERVERPROPERTY(...) probe only
	if sqlutil.ContainsKeyword(trimmed, "SERVERPROPERTY", false) && sqlutil.FindTopLevelChar(trimmed, ',') == -1 && !sqlutil.ContainsKeyword(trimmed, "FROM", false) {
		colName := "property"
		propName := ""
		if asIdx := sqlutil.FindTopLevelKeyword(trimmed, "AS"); asIdx != -1 {
			alias := strings.TrimSpace(trimmed[asIdx+len("AS"):])
			if commaIdx := sqlutil.FindTopLevelChar(alias, ','); commaIdx != -1 {
				alias = alias[:commaIdx]
			}
			alias = strings.Trim(alias, ";, []\"'\r\n\t")
			if alias != "" {
				colName = alias
			}
		}
		if spIdx := sqlutil.FindTopLevelKeyword(trimmed, "SERVERPROPERTY"); spIdx != -1 {
			if openParen := sqlutil.FindTopLevelChar(trimmed[spIdx:], '('); openParen != -1 {
				absOpen := spIdx + openParen
				if closeParen := sqlutil.FindMatchingParen(trimmed, absOpen); closeParen != -1 {
					argStr := trimmed[absOpen+1 : closeParen]
					arg := strings.TrimSpace(argStr)
					if (strings.HasPrefix(arg, "N'") || strings.HasPrefix(arg, "n'")) && strings.HasSuffix(arg, "'") && len(arg) >= 3 {
						arg = arg[2 : len(arg)-1]
					} else if (strings.HasPrefix(arg, "'") || strings.HasPrefix(arg, "\"")) && len(arg) >= 2 {
						arg = arg[1 : len(arg)-1]
					}
					arg = strings.TrimSpace(arg)
					if arg != "" {
						propName = arg
						if colName == "property" {
							colName = arg
						}
					}
				}
			}
		}
		var val any = "15.0.2000.5"
		colType := TypeNVarChar
		colSize := 128
		switch strings.ToUpper(propName) {
		case "DATABASEENGINETYPE":
			val = int32(1)
			colType = TypeIntN
			colSize = 4
		case "EDITIONID":
			val = int64(-2117995310)
			colType = TypeIntN
			colSize = 8
		case "ENGINEEDITION":
			val = int32(3)
			colType = TypeIntN
			colSize = 4
		case "COLLATION":
			val = "SQL_Latin1_General_CP1_CI_AS"
		case "EDITION":
			val = "Developer Edition (64-bit)"
		case "PRODUCTLEVEL":
			val = "RTM"
		case "SERVERNAME", "MACHINENAME", "INSTANCENAME", "COMPUTERNAMEPHYSICALNETBIOS":
			val = "MSSQLSERVER"
		case "PRODUCTVERSION":
			val = "15.0.2000.5"
		case "BUILDCLRVERSION":
			val = "v4.0.30319"
		case "ISCLUSTERED", "ISHADRENABLED", "ISINTEGRATEDSECURITYONLY":
			val = int32(0)
			colType = TypeIntN
			colSize = 4
		case "ISSINGLEUSER", "ISXTPSUPPORTED":
			val = false
			colType = TypeBitN
			colSize = 1
		}
		cols := []ColumnInfo{
			{Name: colName, Type: colType, Size: colSize, Nullable: true},
		}
		vals := []any{val}
		return cols, vals, true
	}

	return nil, nil, false
}

func isBoolMetadataColName(lowerCol string) bool {
	if strings.HasPrefix(lowerCol, "is_") || strings.HasPrefix(lowerCol, "has_") {
		return true
	}
	switch lowerCol {
	case "nullable", "identity", "computed", "rowguidcol",
		"isnullable", "isidentity", "issystemobject", "issystemnamed",
		"isprimarykey", "isunique", "isuniqueconstraint", "hasfilter",
		"issparse", "iscolumnset", "ispersisted", "isdeterministic",
		"isaccessible", "isclustered", "ismemoryoptimized", "ispartitioned",
		"isencrypted", "isdisabled", "isfilestream", "isfiletable", "isexternal":
		return true
	}
	return false
}

// handleSsmsEnvironmentBatch detects and answers the multi-result-set handshake batch
// executed by SSMS (SQL Server Management Studio 18/19/20) Object Explorer upon connection.
// SSMS expects 3 distinct result sets in a single response stream:
// 1. Server metadata (DatabaseEngineType, Edition, EditionID, DatabaseEngineEdition, ProductVersion, MicrosoftVersion, IsFabricServer, Collation)
// 2. Operating system host platform (host_platform from sys.dm_os_host_info)
// 3. Connection network protocol (ConnectionProtocol from CONNECTIONPROPERTY('net_transport'))
func (s *Server) handleSsmsEnvironmentBatch(conn net.Conn, trimmed string, sess *ConnectionSession, extraTokens func(buf *bytes.Buffer), isRPC bool) bool {
	upper := strings.ToUpper(trimmed)
	if !(strings.Contains(upper, "DATABASEENGINETYPE") && (strings.Contains(upper, "SYS.DM_OS_HOST_INFO") || strings.Contains(upper, "ISFABRICSERVER") || strings.Contains(upper, "CONNECTIONPROTOCOL"))) {
		return false
	}

	if s.DevMode() {
		log.Printf("[DEV][TDS][Query] SSMS Environment Detection Batch")
	}

	// Result Set 1: Server and Engine Metadata
	cols1 := []ColumnInfo{
		{Name: "DatabaseEngineType", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "Edition", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "EditionID", Type: TypeIntN, Size: 8, Nullable: true},
		{Name: "DatabaseEngineEdition", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "ProductVersion", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "MicrosoftVersion", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "IsFabricServer", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "Collation", Type: TypeNVarChar, Size: 128, Nullable: true},
	}
	vals1 := []any{
		int32(1),                         // Standalone SQL Server (1)
		"Developer Edition (64-bit)",     // Edition
		int64(-2117995310),               // EditionID (Developer Edition 64-bit)
		int32(3),                         // DatabaseEngineEdition (3 = Enterprise / Developer)
		"15.0.2000.5",                    // ProductVersion (SQL Server 2019)
		int32(251660240),                 // MicrosoftVersion (0x0F0007D0)
		int32(0),                         // IsFabricServer
		"SQL_Latin1_General_CP1_CI_AS",   // Collation
	}

	// Result Set 2: host_platform
	// [RULE:Invariant11] Permanent "Windows" Host Platform Invariant:
	// Client tools (SSMS, SMO, ADO.NET) have no enum or handling for macOS and break on non-Windows
	// host_platform in ObjectExplorerControl.BuildDataModel. Unconditionally return "Windows" regardless of host OS.
	platform := "Windows"
	cols2 := []ColumnInfo{
		{Name: "host_platform", Type: TypeNVarChar, Size: 128, Nullable: true},
	}
	vals2 := []any{platform}

	// Result Set 3: ConnectionProtocol
	cols3 := []ColumnInfo{
		{Name: "ConnectionProtocol", Type: TypeNVarChar, Size: 128, Nullable: true},
	}
	vals3 := []any{"TCP"}

	var buf bytes.Buffer

	doneType := TokenDone
	if isRPC {
		doneType = TokenDoneInProc
	}

	// Result Set 1: Metadata + Row + Done (DoneMore)
	buf.Write(BuildColMetaData(cols1))
	buf.Write(sess.buildRow(cols1, vals1))
	buf.Write(BuildDone(doneType, DoneMore|DoneCount, 0xC1, 1))

	// Result Set 2: Metadata + Row + Done (DoneMore)
	buf.Write(BuildColMetaData(cols2))
	buf.Write(sess.buildRow(cols2, vals2))
	buf.Write(BuildDone(doneType, DoneMore|DoneCount, 0xC1, 1))

	// Result Set 3: Metadata + Row + Final Done
	buf.Write(BuildColMetaData(cols3))
	buf.Write(sess.buildRow(cols3, vals3))

	doneStatus := DoneFinal
	if sess.inTx {
		doneStatus |= DoneInXact
	}

	if isRPC {
		buf.Write(BuildDone(TokenDoneInProc, DoneMore|DoneCount, 0xC1, 1))
		buf.Write(BuildReturnStatus(0))
		if extraTokens != nil {
			extraTokens(&buf)
		}
		buf.Write(BuildDoneProc(doneStatus, 0xC1, 1))
	} else {
		buf.Write(BuildDone(TokenDone, doneStatus|DoneCount, 0xC1, 1))
	}

	_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
	if s.DevMode() {
		log.Printf("[DEV][TDS][Success] query=SSMS Environment Detection Batch cols=[DatabaseEngineType,...], [host_platform], [ConnectionProtocol] rows=3 result sets duration=0µs")
	}
	return true
}

// handleSsmsServerInitBatch handles the canonical Microsoft SMO Root Server Object Explorer Initialization batch.
// SSMS Object Explorer executes this multi-statement batch (#SVer temp table + xp_msver + sys.dm_os_host_info + SELECT [Server_Name]...)
// to construct the root server hierarchy in ObjectExplorerControl.BuildDataModel(SqlOlapConnectionInfoBase ci).
func (s *Server) handleSsmsServerInitBatch(conn net.Conn, trimmed string, sess *ConnectionSession, extraTokens func(*bytes.Buffer), isRPC bool) bool {
	upper := strings.ToUpper(trimmed)
	if !strings.Contains(upper, "#SVER") || !strings.Contains(upper, "XP_MSVER") {
		return false
	}

	if !strings.Contains(upper, "SERVER_URN") {
		// Standalone SMO property discovery batch (#SVer + xp_msver + SELECT ... drop table #SVer)
		dropIdx := strings.LastIndex(upper, "DROP TABLE #SVER")
		searchTarget := trimmed
		if dropIdx != -1 {
			searchTarget = trimmed[:dropIdx]
		}
		selectIdx := strings.LastIndex(strings.ToUpper(searchTarget), "SELECT")
		if selectIdx == -1 {
			return false
		}
		selectBody := searchTarget[selectIdx+6:]

		var cols []ColumnInfo
		var vals []any

		aliases := extractSelectAliases(selectBody)
		for _, alias := range aliases {
			switch strings.ToUpper(alias) {
			case "PROCESSORS", "PROCESSORCOUNT":
				cols = append(cols, ColumnInfo{Name: "Processors", Type: TypeIntN, Size: 4, Nullable: true})
				numCPU := stdlibRuntime.NumCPU()
				if numCPU <= 0 {
					numCPU = 4
				}
				vals = append(vals, int32(numCPU))
			case "HOSTPLATFORM", "HOST_PLATFORM":
				cols = append(cols, ColumnInfo{Name: "HostPlatform", Type: TypeNVarChar, Size: 128, Nullable: true})
				vals = append(vals, "Windows")
			case "PHYSICALMEMORY":
				cols = append(cols, ColumnInfo{Name: "PhysicalMemory", Type: TypeIntN, Size: 4, Nullable: true})
				vals = append(vals, int32(16384))
			case "PLATFORM":
				cols = append(cols, ColumnInfo{Name: "Platform", Type: TypeNVarChar, Size: 128, Nullable: true})
				vals = append(vals, "NT INTEL X64")
			default:
				cols = append(cols, ColumnInfo{Name: alias, Type: TypeNVarChar, Size: 256, Nullable: true})
				vals = append(vals, "")
			}
		}

		if len(cols) == 0 {
			if strings.Contains(selectBody, "PROCESSOR") {
				cols = []ColumnInfo{
					{Name: "Processors", Type: TypeIntN, Size: 4, Nullable: true},
				}
				numCPU := stdlibRuntime.NumCPU()
				if numCPU <= 0 {
					numCPU = 4
				}
				vals = []any{int32(numCPU)}
			} else {
				cols = []ColumnInfo{
					{Name: "HostPlatform", Type: TypeNVarChar, Size: 128, Nullable: true},
				}
				vals = []any{"Windows"}
			}
		}

		var buf bytes.Buffer
		buf.Write(BuildColMetaData(cols))
		buf.Write(sess.buildRow(cols, vals))

		doneStatus := DoneFinal
		if sess.inTx {
			doneStatus |= DoneInXact
		}

		if isRPC {
			buf.Write(BuildDone(TokenDoneInProc, DoneMore|DoneCount, 0xC1, 1))
			if extraTokens != nil {
				extraTokens(&buf)
			}
			buf.Write(BuildReturnStatus(0))
			buf.Write(BuildDoneProc(doneStatus, 0xC1, 1))
		} else {
			buf.Write(BuildDone(TokenDone, doneStatus|DoneCount, 0xC1, 1))
		}

		_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
		if s.DevMode() {
			var colNames []string
			for _, c := range cols {
				colNames = append(colNames, c.Name)
			}
			log.Printf("[DEV][TDS][Success] query=SSMS SMO Property Batch cols=%v rows=1 duration=0µs", colNames)
		}
		return true
	}

	cols := []ColumnInfo{
		{Name: "Server_Name", Type: TypeNVarChar, Size: 256, Nullable: true},
		{Name: "Server_Urn", Type: TypeNVarChar, Size: 512, Nullable: true},
		{Name: "Server_ServerType", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "Server_Status", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "Server_IsContainedAuthentication", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "VersionMajor", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "VersionMinor", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "BuildNumber", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "IsSingleUser", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "Edition", Type: TypeNVarChar, Size: 256, Nullable: true},
		{Name: "EngineEdition", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "IsXTPSupported", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "VersionString", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "HostPlatform", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "IsFullTextInstalled", Type: TypeBitN, Size: 1, Nullable: true},
	}

	serverName := "MSSQLSERVER"
	vals := []any{
		serverName,                                    // Server_Name
		fmt.Sprintf("Server[@Name='%s']", serverName), // Server_Urn
		nil,                                           // Server_ServerType
		int32(1),                                      // Server_Status (0x0001 = Online)
		int32(0),                                      // Server_IsContainedAuthentication
		int32(15),                                     // VersionMajor (SQL Server 2019)
		int32(0),                                      // VersionMinor
		int32(2000),                                   // BuildNumber
		false,                                         // IsSingleUser
		"Developer Edition (64-bit)",                  // Edition
		int32(3),                                      // EngineEdition (3 = Enterprise / Developer)
		false,                                         // IsXTPSupported
		"15.0.2000.5",                                 // VersionString
		"Windows",                                     // HostPlatform (Invariant 11)
		false,                                         // IsFullTextInstalled
	}

	var buf bytes.Buffer
	buf.Write(BuildColMetaData(cols))
	buf.Write(sess.buildRow(cols, vals))

	doneStatus := DoneFinal
	if sess.inTx {
		doneStatus |= DoneInXact
	}

	if isRPC {
		buf.Write(BuildDone(TokenDoneInProc, DoneMore|DoneCount, 0xC1, 1))
		buf.Write(BuildReturnStatus(0))
		if extraTokens != nil {
			extraTokens(&buf)
		}
		buf.Write(BuildDoneProc(doneStatus, 0xC1, 1))
	} else {
		buf.Write(BuildDone(TokenDone, doneStatus|DoneCount, 0xC1, 1))
	}

	_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
	if s.DevMode() {
		log.Printf("[DEV][TDS][Success] query=SSMS SMO Server Discovery Batch cols=[Server_Name, Server_Urn, ... HostPlatform] rows=1 duration=0µs")
	}
	return true
}

// extractSelectAliases parses aliases (e.g. AS [Name] or AS Name) from a SELECT clause.
func extractSelectAliases(body string) []string {
	var aliases []string
	tokens := strings.Fields(body)
	for i := 0; i < len(tokens)-1; i++ {
		if strings.EqualFold(tokens[i], "AS") {
			alias := tokens[i+1]
			alias = strings.Trim(alias, "[],;\"'")
			if alias != "" {
				aliases = append(aliases, alias)
			}
		}
	}
	return aliases
}

// handleSsmsServerPropertiesBatch handles the Microsoft SMO Server Properties & Facets batch.
// SSMS Object Explorer executes this multi-statement batch (declaring @HkeyLocal, xp_instance_regread, sys.dm_hadr_cluster)
// whenever an object or node is expanded to populate server properties and facets.
func (s *Server) handleSsmsServerPropertiesBatch(conn net.Conn, trimmed string, sess *ConnectionSession, extraTokens func(*bytes.Buffer), isRPC bool) bool {
	upper := strings.ToUpper(trimmed)
	if !strings.Contains(upper, "@HKEYLOCAL") || (!strings.Contains(upper, "SMOAUDITLEVEL") && !strings.Contains(upper, "AUDITLEVEL") && !strings.Contains(upper, "XP_INSTANCE_REGREAD")) {
		return false
	}
	if !strings.Contains(upper, "SERVERTYPE") && !strings.Contains(upper, "ISCONTAINEDAUTHENTICATION") {
		return false
	}

	cols := []ColumnInfo{
		{Name: "AuditLevel", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "NumberOfLogFiles", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "LoginMode", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "MailProfile", Type: TypeNVarChar, Size: 512, Nullable: true},
		{Name: "BackupDirectory", Type: TypeNVarChar, Size: 512, Nullable: true},
		{Name: "PerfMonMode", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "InstallDataDirectory", Type: TypeNVarChar, Size: 512, Nullable: true},
		{Name: "ServiceName", Type: TypeNVarChar, Size: 256, Nullable: true},
		{Name: "ErrorLogPath", Type: TypeNVarChar, Size: 512, Nullable: true},
		{Name: "RootDirectory", Type: TypeNVarChar, Size: 512, Nullable: true},
		{Name: "IsCaseSensitive", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "MaxPrecision", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "IsFullTextInstalled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "VersionString", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "Edition", Type: TypeNVarChar, Size: 256, Nullable: true},
		{Name: "ProductLevel", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "ProductUpdateLevel", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "IsSingleUser", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "EngineEdition", Type: TypeIntN, Size: 4, Nullable: true},
	}
	hasCollationCol := strings.Contains(upper, "AS [COLLATION]") || strings.Contains(upper, "AS COLLATION")
	if hasCollationCol {
		cols = append(cols, ColumnInfo{Name: "Collation", Type: TypeNVarChar, Size: 128, Nullable: true})
	}
	cols = append(cols, []ColumnInfo{
		{Name: "IsClustered", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "NetName", Type: TypeNVarChar, Size: 256, Nullable: true},
		{Name: "ComputerNamePhysicalNetBIOS", Type: TypeNVarChar, Size: 256, Nullable: true},
		{Name: "ServiceStartMode", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "MasterDBLogPath", Type: TypeNVarChar, Size: 512, Nullable: true},
		{Name: "MasterDBPath", Type: TypeNVarChar, Size: 512, Nullable: true},
		{Name: "DefaultFile", Type: TypeNVarChar, Size: 512, Nullable: true},
		{Name: "DefaultLog", Type: TypeNVarChar, Size: 512, Nullable: true},
		{Name: "ResourceVersionString", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "ResourceLastUpdateDateTime", Type: TypeDateTimeN, Size: 8, Nullable: true},
		{Name: "CollationID", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "ComparisonStyle", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "SqlCharSet", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "SqlCharSetName", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "SqlSortOrder", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "SqlSortOrderName", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "BuildClrVersionString", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "ServiceAccount", Type: TypeNVarChar, Size: 256, Nullable: true},
		{Name: "NamedPipesEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "TcpEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "InstallSharedDirectory", Type: TypeNVarChar, Size: 512, Nullable: true},
		{Name: "SqlDomainGroup", Type: TypeNVarChar, Size: 256, Nullable: true},
		{Name: "PolicyHealthState", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "FilestreamLevel", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "FilestreamShareName", Type: TypeNVarChar, Size: 256, Nullable: true},
		{Name: "TapeLoadWaitTime", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "IsHadrEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "HadrManagerStatus", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "ClusterName", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "ClusterQuorumType", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "ClusterQuorumState", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "ServiceAccountSid", Type: TypeBigVarBin, Size: 128, Nullable: true},
		{Name: "IsPolyBaseInstalled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "Name", Type: TypeNVarChar, Size: 256, Nullable: true},
		{Name: "InstanceName", Type: TypeNVarChar, Size: 256, Nullable: true},
		{Name: "Status", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "PathSeparator", Type: TypeNVarChar, Size: 8, Nullable: true},
		{Name: "IsContainedAuthentication", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "ServerType", Type: TypeIntN, Size: 4, Nullable: true},
	}...)

	vals := []any{
		int32(0),                             // AuditLevel
		int32(-1),                            // NumberOfLogFiles
		int32(2),                             // LoginMode (Mixed)
		"",                                   // MailProfile
		"C:\\data",                           // BackupDirectory
		int32(1000),                         // PerfMonMode
		"C:\\data",                           // InstallDataDirectory
		"MSSQLSERVER",                        // ServiceName
		"C:\\data",                           // ErrorLogPath
		"C:\\LionSQL",                        // RootDirectory
		false,                                // IsCaseSensitive
		int32(38),                            // MaxPrecision
		false,                                // IsFullTextInstalled
		"15.0.2000.5",                        // VersionString
		"Developer Edition (64-bit)",         // Edition
		"RTM",                                // ProductLevel
		"",                                   // ProductUpdateLevel
		false,                                // IsSingleUser
		int32(3),                             // EngineEdition
	}
	if hasCollationCol {
		vals = append(vals, "SQL_Latin1_General_CP1_CI_AS") // Collation
	}
	vals = append(vals, []any{
		false,                                // IsClustered
		"MSSQLSERVER",                        // NetName
		"MSSQLSERVER",                        // ComputerNamePhysicalNetBIOS
		int32(2),                             // ServiceStartMode
		"C:\\data",                           // MasterDBLogPath
		"C:\\data",                           // MasterDBPath
		"C:\\data",                           // DefaultFile
		"C:\\data",                           // DefaultLog
		"15.0.2000.5",                        // ResourceVersionString
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), // ResourceLastUpdateDateTime
		int32(872479760),                     // CollationID
		int32(196609),                        // ComparisonStyle
		int32(0),                             // SqlCharSet
		"iso_1",                              // SqlCharSetName
		int32(0),                             // SqlSortOrder
		"nocase",                             // SqlSortOrderName
		"v4.0.30319",                         // BuildClrVersionString
		"NT AUTHORITY\\SYSTEM",               // ServiceAccount
		false,                                // NamedPipesEnabled
		true,                                 // TcpEnabled
		"C:\\LionSQL",                        // InstallSharedDirectory
		"",                                   // SqlDomainGroup
		int32(0),                             // PolicyHealthState
		int32(0),                             // FilestreamLevel
		"",                                   // FilestreamShareName
		int32(-1),                            // TapeLoadWaitTime
		false,                                // IsHadrEnabled
		int32(0),                             // HadrManagerStatus
		"",                                   // ClusterName
		int32(4),                             // ClusterQuorumType
		int32(3),                             // ClusterQuorumState
		[]byte{0x01, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x05, 0x12, 0x00, 0x00, 0x00}, // ServiceAccountSid
		false,                                // IsPolyBaseInstalled
		"MSSQLSERVER",                        // Name
		"",                                   // InstanceName
		int32(1),                             // Status (0x0001)
		"\\",                                 // PathSeparator
		int32(0),                             // IsContainedAuthentication
		nil,                                  // ServerType
	}...)

	var buf bytes.Buffer
	buf.Write(BuildColMetaData(cols))
	buf.Write(sess.buildRow(cols, vals))

	doneStatus := DoneFinal
	if sess.inTx {
		doneStatus |= DoneInXact
	}

	if isRPC {
		buf.Write(BuildDone(TokenDoneInProc, DoneMore|DoneCount, 0xC1, 1))
		buf.Write(BuildReturnStatus(0))
		if extraTokens != nil {
			extraTokens(&buf)
		}
		buf.Write(BuildDoneProc(doneStatus, 0xC1, 1))
	} else {
		buf.Write(BuildDone(TokenDone, doneStatus|DoneCount, 0xC1, 1))
	}

	_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
	if s.DevMode() {
		log.Printf("[DEV][TDS][Success] query=SSMS SMO Server Properties Batch cols=[AuditLevel, ... ServerType] rows=1 duration=0µs")
	}
	return true
}

// handleSsmsServerFacetBatch handles the Microsoft SMO Server Configuration Facets Batch (declare @MasterPath ... SELECT CAST(case when 'a' <> 'A' ...)).
// SSMS and Azure Data Studio Object Explorer execute this multi-statement batch to populate server-level properties, collation, and root paths.
func (s *Server) handleSsmsServerFacetBatch(conn net.Conn, trimmed string, sess *ConnectionSession, extraTokens func(*bytes.Buffer), isRPC bool) bool {
	upper := strings.ToUpper(trimmed)
	if !strings.Contains(upper, "@MASTERPATH") || !strings.Contains(upper, "ISCASESENSITIVE") || !strings.Contains(upper, "MASTERDBPATH") {
		return false
	}

	cols := []ColumnInfo{
		{Name: "IsCaseSensitive", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "MaxPrecision", Type: TypeIntN, Size: 1, Nullable: true},
		{Name: "ErrorLogPath", Type: TypeNVarChar, Size: 512, Nullable: true},
		{Name: "RootDirectory", Type: TypeNVarChar, Size: 512, Nullable: true},
		{Name: "PathSeparator", Type: TypeNVarChar, Size: 10, Nullable: true},
		{Name: "IsFullTextInstalled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "MasterDBLogPath", Type: TypeNVarChar, Size: 512, Nullable: true},
		{Name: "MasterDBPath", Type: TypeNVarChar, Size: 512, Nullable: true},
		{Name: "VersionString", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "Edition", Type: TypeNVarChar, Size: 256, Nullable: true},
		{Name: "ProductLevel", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "IsSingleUser", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "EngineEdition", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "Collation", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "NetName", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "IsClustered", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "ResourceVersionString", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "ResourceLastUpdateDateTime", Type: TypeDateTimeN, Size: 8, Nullable: true},
		{Name: "CollationID", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "ComparisonStyle", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "SqlCharSet", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "SqlCharSetName", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "SqlSortOrder", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "SqlSortOrderName", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "BuildClrVersionString", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "ComputerNamePhysicalNetBIOS", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "IsPolyBaseInstalled", Type: TypeBitN, Size: 1, Nullable: true},
	}

	vals := []any{
		false,                                                                      // IsCaseSensitive
		int32(38),                                                                  // MaxPrecision
		"C:\\Program Files\\Microsoft SQL Server\\MSSQL15.MSSQLSERVER\\MSSQL\\Log", // ErrorLogPath
		"C:\\Program Files\\Microsoft SQL Server\\MSSQL15.MSSQLSERVER\\MSSQL",      // RootDirectory
		"\\",                                                                       // PathSeparator
		false,                                                                      // IsFullTextInstalled
		"C:\\Program Files\\Microsoft SQL Server\\MSSQL15.MSSQLSERVER\\MSSQL\\DATA", // MasterDBLogPath
		"C:\\Program Files\\Microsoft SQL Server\\MSSQL15.MSSQLSERVER\\MSSQL\\DATA", // MasterDBPath
		"15.0.2000.5",                                                              // VersionString
		"Developer Edition (64-bit)",                                               // Edition
		"RTM",                                                                      // ProductLevel
		false,                                                                      // IsSingleUser
		int32(3),                                                                   // EngineEdition
		"SQL_Latin1_General_CP1_CI_AS",                                             // Collation
		"MSSQLSERVER",                                                              // NetName
		false,                                                                      // IsClustered
		"15.0.2000.5",                                                              // ResourceVersionString
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),                               // ResourceLastUpdateDateTime
		int32(872479760),                                                           // CollationID
		int32(196609),                                                              // ComparisonStyle
		int32(1),                                                                   // SqlCharSet
		"iso_1",                                                                    // SqlCharSetName
		int32(52),                                                                  // SqlSortOrder
		"nocase_iso",                                                               // SqlSortOrderName
		"v4.0.30319",                                                               // BuildClrVersionString
		"MSSQLSERVER",                                                              // ComputerNamePhysicalNetBIOS
		false,                                                                      // IsPolyBaseInstalled
	}

	var buf bytes.Buffer
	buf.Write(BuildColMetaData(cols))
	buf.Write(sess.buildRow(cols, vals))

	doneStatus := DoneFinal
	if sess.inTx {
		doneStatus |= DoneInXact
	}

	if isRPC {
		buf.Write(BuildDone(TokenDoneInProc, DoneMore|DoneCount, 0xC1, 1))
		if extraTokens != nil {
			extraTokens(&buf)
		}
		buf.Write(BuildReturnStatus(0))
		buf.Write(BuildDoneProc(doneStatus, 0xC1, 1))
	} else {
		buf.Write(BuildDone(TokenDone, doneStatus|DoneCount, 0xC1, 1))
	}

	_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
	if s.DevMode() {
		log.Printf("[DEV][TDS][Success] query=SSMS SMO Server Facet Batch cols=[IsCaseSensitive, ... IsPolyBaseInstalled] rows=1 duration=0µs")
	}
	return true
}

// handleSsmsDatabasePropertiesBatch handles the Microsoft SMO Database Properties Batch
// (create table #temp_data_retention_property ... SELECT dtb.is_ansi_null_default_on AS [AnsiNullDefault] ... drop table #temp_data_retention_property).
// Because the trailing DROP TABLE has no result set, standard single-result batch execution would otherwise discard the SELECT result set.
func (s *Server) handleSsmsDatabasePropertiesBatch(conn net.Conn, trimmed string, sess *ConnectionSession, extraTokens func(*bytes.Buffer), isRPC bool) bool {
	upper := strings.ToUpper(trimmed)
	if !strings.Contains(upper, "#TEMP_DATA_RETENTION_PROPERTY") || !strings.Contains(upper, "ANSINULLDEFAULT") || !strings.Contains(upper, "SYS.DATABASES") {
		return false
	}

	cols := []ColumnInfo{
		{Name: "AnsiNullDefault", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "AnsiNullsEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "AnsiPaddingEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "AnsiWarningsEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "ArithmeticAbortEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "AutoShrink", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "CloseCursorsOnCommitEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "ConcatenateNullYieldsNull", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "NumericRoundAbortEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "QuotedIdentifiersEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "ReadOnly", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "RecursiveTriggersEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "UserAccess", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "DatabaseOwnershipChaining", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "AutoUpdateStatisticsAsync", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "DateCorrelationOptimization", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "Trustworthy", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "Name", Type: TypeNVarChar, Size: 256, Nullable: true},
		{Name: "ID", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "CreateDate", Type: TypeDateTimeN, Size: 8, Nullable: true},
		{Name: "AutoCreateStatisticsEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "AutoUpdateStatisticsEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "IsParameterizationForced", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "IsReadCommittedSnapshotOn", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "IsDatabaseSnapshot", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "DatabaseSnapshotBaseName", Type: TypeNVarChar, Size: 256, Nullable: true},
		{Name: "IsFullTextEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "ServiceBrokerGuid", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "SnapshotIsolationState", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "ReplicationOptions", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "LocalCursorsDefault", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "PageVerify", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "RecoveryModel", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "AutoClose", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "BrokerEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "Owner", Type: TypeNVarChar, Size: 256, Nullable: true},
		{Name: "LogReuseWaitStatus", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "RecoveryForkGuid", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "DatabaseGuid", Type: TypeNVarChar, Size: 128, Nullable: true},
		{Name: "HasFullBackup", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "IsSystemObject", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "ChangeTrackingEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "ChangeTrackingAutoCleanUp", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "ChangeTrackingRetentionPeriod", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "ChangeTrackingRetentionPeriodUnits", Type: TypeIntN, Size: 1, Nullable: true},
		{Name: "ContainmentType", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "DefaultLanguageLcid", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "DefaultLanguageName", Type: TypeNVarChar, Size: 256, Nullable: true},
		{Name: "DefaultFullTextLanguageLcid", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "DefaultFullTextLanguageName", Type: TypeNVarChar, Size: 256, Nullable: true},
		{Name: "NestedTriggersEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "TransformNoiseWords", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "TwoDigitYearCutoff", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "TargetRecoveryTime", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "DelayedDurability", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "AutoCreateIncrementalStatisticsEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "Status", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "IsUpdateable", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "EncryptionEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "HonorBrokerPriority", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "IsSqlDw", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "IsAccessible", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "FilestreamDirectoryName", Type: TypeNVarChar, Size: 512, Nullable: true},
		{Name: "FilestreamNonTransactedAccess", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "RemoteDataArchiveEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "MaxDop", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "MaxDopForSecondary", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "LegacyCardinalityEstimation", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "LegacyCardinalityEstimationForSecondary", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "ParameterSniffing", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "ParameterSniffingForSecondary", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "QueryOptimizerHotfixes", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "QueryOptimizerHotfixesForSecondary", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "CatalogCollation", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "LastGoodCheckDbTime", Type: TypeDateTimeN, Size: 8, Nullable: true},
		{Name: "AcceleratedRecoveryEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "DataRetentionEnabled", Type: TypeBitN, Size: 1, Nullable: true},
		{Name: "DatabaseName2", Type: TypeNVarChar, Size: 256, Nullable: true},
		{Name: "ContainmentType2", Type: TypeIntN, Size: 4, Nullable: true},
		{Name: "DatabaseName6", Type: TypeNVarChar, Size: 256, Nullable: true},
	}

	type dbEntry struct {
		name string
		id   int
		sys  bool
	}
	candidates := []dbEntry{
		{"master", 1, true},
		{"tempdb", 2, true},
		{"model", 3, true},
		{"msdb", 4, true},
		{"lionsql", 5, false},
	}

	// Filter if WHERE dtb.name='...' is present
	filterName := ""
	if idx := strings.Index(upper, "DTB.NAME='"); idx != -1 {
		rest := trimmed[idx+len("DTB.NAME='"):]
		if end := strings.IndexByte(rest, '\''); end != -1 {
			filterName = rest[:end]
		}
	}

	var matched []dbEntry
	for _, c := range candidates {
		if filterName != "" && !strings.EqualFold(c.name, filterName) {
			continue
		}
		matched = append(matched, c)
	}
	if len(matched) == 0 && filterName != "" {
		matched = append(matched, dbEntry{filterName, 5, false})
	}

	var buf bytes.Buffer
	buf.Write(BuildColMetaData(cols))
	createDate := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	lastCheck := time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
	zeroGUID := "00000000-0000-0000-0000-000000000000"

	for _, db := range matched {
		vals := []any{
			true, true, true, true, true, false, false, true, false, true,
			false, false, 0, false, false, false, false,
			db.name, db.id, createDate,
			true, true, false, true, false, "", false, zeroGUID,
			1, 0, false, 2, 1, false, false, "sa", 0, zeroGUID, zeroGUID,
			false, db.sys, false, false, 0, 0, 0, 1033, "us_english", 1033, "English",
			true, false, 2049, 60, 0, false,
			1, true, false, false, false, true, "", 0, false,
			0, nil, 0, 2, 0, 2, 0, 2, 0, lastCheck, false, false,
			db.name, 0, db.name,
		}
		buf.Write(sess.buildRow(cols, vals))
	}

	doneStatus := DoneFinal
	if sess.inTx {
		doneStatus |= DoneInXact
	}
	if isRPC {
		buf.Write(BuildDone(TokenDoneInProc, DoneMore|DoneCount, 0xC1, uint64(len(matched))))
		if extraTokens != nil {
			extraTokens(&buf)
		}
		buf.Write(BuildReturnStatus(0))
		buf.Write(BuildDoneProc(doneStatus, 0xC1, uint64(len(matched))))
	} else {
		buf.Write(BuildDone(TokenDone, doneStatus|DoneCount, 0xC1, uint64(len(matched))))
	}

	_ = sess.writePacket(conn, PacketTabular, buf.Bytes())
	if s.DevMode() {
		log.Printf("[DEV][TDS][Success] query=SSMS SMO Database Properties Batch cols=80 rows=%d duration=0µs", len(matched))
	}
	return true
}



// tdsErrorDescriber is an interface implemented by errors providing structured TDS error information.
type tdsErrorDescriber interface {
	TdsErrorInfo() (int32, byte, byte)
}

// extractTdsErrorInfo extracts TDS error fields: number, state, severity (class), and message.
// It maps LionSQL and Go storage/engine errors to official Microsoft SQL Server error numbers.
func extractTdsErrorInfo(err error) (int32, byte, byte, string) {
	if err == nil {
		return 0, 0, 0, ""
	}
	var desc tdsErrorDescriber
	if errors.As(err, &desc) {
		num, sev, state := desc.TdsErrorInfo()
		return num, state, sev, err.Error()
	}

	if spec, ok := storage.LookupErrorCode(err); ok {
		return spec.MSSQLNumber, spec.MSSQLState, spec.MSSQLClass, err.Error()
	}

	// Deadlock / Serialization failure / Concurrent update conflict -> Msg 1205, Level 13, State 51
	if storage.IsWriteConflict(err) {
		return 1205, 51, 13, err.Error()
	}

	// Fallback heuristic based on error message substrings for unwrapped errors or engine messages:
	errLower := strings.ToLower(err.Error())
	if strings.Contains(errLower, "primary key constraint") || strings.Contains(errLower, "violates primary key") {
		return 2627, 1, 14, err.Error()
	}
	if strings.Contains(errLower, "unique constraint") || strings.Contains(errLower, "unique index") {
		return 2601, 1, 14, err.Error()
	}
	if strings.Contains(errLower, "foreign key constraint") || strings.Contains(errLower, "violates foreign key") {
		return 547, 0, 16, err.Error()
	}
	if strings.Contains(errLower, "check constraint") || strings.Contains(errLower, "violates check constraint") {
		return 547, 0, 16, err.Error()
	}
	if strings.Contains(errLower, "not null constraint") || strings.Contains(errLower, "cannot insert null") || strings.Contains(errLower, "contains null values") {
		return 515, 2, 16, err.Error()
	}
	if strings.Contains(errLower, "invalid object name") || strings.Contains(errLower, "table not found") {
		return 208, 1, 16, err.Error()
	}
	if strings.Contains(errLower, "invalid column name") || strings.Contains(errLower, "column not found") {
		return 207, 1, 16, err.Error()
	}
	if strings.Contains(errLower, "already exists") && (strings.Contains(errLower, "table") || strings.Contains(errLower, "object")) {
		return 2714, 6, 16, err.Error()
	}
	if strings.Contains(errLower, "write conflict") || strings.Contains(errLower, "deadlock") || strings.Contains(errLower, "serialization failure") {
		return 1205, 51, 13, err.Error()
	}
	if strings.Contains(errLower, "read-only") {
		return 3906, 1, 16, err.Error()
	}
	if strings.Contains(errLower, "divide by zero") || strings.Contains(errLower, "division by zero") {
		return 8134, 1, 16, err.Error()
	}
	if strings.Contains(errLower, "msg 245") || strings.Contains(errLower, "conversion failed when converting") {
		return 245, 1, 16, err.Error()
	}
	if strings.Contains(errLower, "permission denied") || strings.Contains(errLower, "insufficient privilege") || strings.Contains(errLower, "permission was denied") {
		return 229, 1, 14, err.Error()
	}
	if strings.Contains(errLower, "arithmetic overflow") || strings.Contains(errLower, "out of range") {
		return 8115, 1, 16, err.Error()
	}
	if strings.Contains(errLower, "string or binary data would be truncated") || strings.Contains(errLower, "data would be truncated") {
		return 8152, 14, 16, err.Error()
	}
	if strings.Contains(errLower, "is not a parameter for procedure") || strings.Contains(errLower, "8145") {
		return 8145, 1, 16, err.Error()
	}
	if strings.Contains(errLower, "has too many arguments specified") || strings.Contains(errLower, "8144") {
		return 8144, 2, 16, err.Error()
	}
	if strings.Contains(errLower, "could not find stored procedure") {
		return 2812, 62, 16, err.Error()
	}
	if strings.Contains(errLower, "syntax error") || strings.Contains(errLower, "incorrect syntax") {
		return 102, 1, 15, err.Error()
	}

	return 50000, 1, 16, err.Error()
}

// ExtractTdsErrorInfoForTest exposes extractTdsErrorInfo for cross-package wire hardening tests.
func ExtractTdsErrorInfoForTest(err error) (int32, byte, byte, string) {
	return extractTdsErrorInfo(err)
}

var (
	tdsSelect1PayloadNonTx    []byte
	tdsSelect1PayloadInTx     []byte
	tdsSelect1RPCPayloadNonTx []byte
	tdsSelect1RPCPayloadInTx  []byte
)

func init() {
	cols := []ColumnInfo{{Name: "", Type: TypeIntN, Size: 4, Nullable: false}}
	meta := BuildColMetaData(cols)
	row := (&ConnectionSession{}).buildRow(cols, []any{int32(1)})

	// SQLBatch responses
	var b1 bytes.Buffer
	b1.Write(meta)
	b1.Write(row)
	b1.Write(BuildDone(TokenDone, DoneFinal|DoneCount, 0xC1, 1))
	tdsSelect1PayloadNonTx = b1.Bytes()

	var b2 bytes.Buffer
	b2.Write(meta)
	b2.Write(row)
	b2.Write(BuildDone(TokenDone, DoneFinal|DoneInXact|DoneCount, 0xC1, 1))
	tdsSelect1PayloadInTx = b2.Bytes()

	// RPC (sp_executesql) responses
	var b3 bytes.Buffer
	b3.Write(meta)
	b3.Write(row)
	b3.Write(BuildDone(TokenDoneInProc, DoneMore|DoneCount, 0xC1, 1))
	b3.Write(BuildReturnStatus(0))
	b3.Write(BuildDoneProc(DoneFinal, 0xC1, 1))
	tdsSelect1RPCPayloadNonTx = b3.Bytes()

	var b4 bytes.Buffer
	b4.Write(meta)
	b4.Write(row)
	b4.Write(BuildDone(TokenDoneInProc, DoneMore|DoneCount, 0xC1, 1))
	b4.Write(BuildReturnStatus(0))
	b4.Write(BuildDoneProc(DoneFinal|DoneInXact, 0xC1, 1))
	tdsSelect1RPCPayloadInTx = b4.Bytes()
}

func isTdsSelectOne(query string) bool {
	trimmed := strings.TrimRight(strings.TrimSpace(query), ";")
	fields := strings.Fields(trimmed)
	return len(fields) == 2 && strings.EqualFold(fields[0], "SELECT") && fields[1] == "1"
}
