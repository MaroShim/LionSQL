package runtime

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lionsql/pkg/execution"
	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// VMResultSet captures the output tuples and column metadata of an individual SELECT statement.
type VMResultSet struct {
	Columns []string
	Rows    []map[string]any
	Values  [][]any
}

// ExecutionResult captures the output and metrics of a procedure, function, or query execution.
type ExecutionResult struct {
	ReturnValue   any
	Logs          []string
	Duration      time.Duration
	Rows          []map[string]any // Relational result tuples for OpRelQuery
	Columns       []string         // Result projection column names
	Values        [][]any          // Positional values per row for duplicate column preservation
	RowsAffected  int64
	LastIdentity  int64 // @@IDENTITY (session-wide, updated by current frame and any fired triggers/sub-frames)
	ScopeIdentity int64 // SCOPE_IDENTITY() (isolated to current execution frame scope)
	Vars          map[string]any // Final variable states after execution
	ResultSets    []VMResultSet  // Sequential result sets for multiple SELECT queries
	ActiveTx      storage.Transaction
	TranCount     int
	Committed     bool
}

// RowCount returns the number of result rows regardless of whether Rows or Values is populated.
func (r *ExecutionResult) RowCount() int {
	if r == nil {
		return 0
	}
	if len(r.Rows) > len(r.Values) {
		return len(r.Rows)
	}
	return len(r.Values)
}

// TriggerEntry holds metadata and precompiled bytecode for a trigger.
type TriggerEntry struct {
	Name      string
	TableName string
	Event     string // "INSERT", "UPDATE", "DELETE"
	Program   *proc.Program
}

// UDFEntry holds metadata and precompiled bytecode for a user-defined function.
type UDFEntry struct {
	Name    string
	Program *proc.Program
}

// DefaultPlanCacheCapacity defines the maximum number of compiled bytecode plans retained in memory.
const DefaultPlanCacheCapacity = 1024

type planCacheEntry struct {
	hash    string
	program *proc.Program
}

// PlanCache stores precompiled native T-SQL bytecode programs with bounded LRU eviction ([RULE:BoundedBuffers]).
type PlanCache struct {
	mu       sync.RWMutex
	capacity int
	programs map[string]*list.Element
	lruList  *list.List
	byName   map[string]*proc.Program
}

// NewPlanCache creates an execution plan cache with DefaultPlanCacheCapacity (1024).
func NewPlanCache() *PlanCache {
	return NewPlanCacheWithCapacity(DefaultPlanCacheCapacity)
}

// NewPlanCacheWithCapacity creates an execution plan cache with a custom bounded capacity.
func NewPlanCacheWithCapacity(capacity int) *PlanCache {
	if capacity <= 0 {
		capacity = DefaultPlanCacheCapacity
	}
	return &PlanCache{
		capacity: capacity,
		programs: make(map[string]*list.Element),
		lruList:  list.New(),
		byName:   make(map[string]*proc.Program),
	}
}

// GetOrCompile retrieves a cached bytecode program or compiles and caches the T-SQL script with LRU promotion.
func (c *PlanCache) GetOrCompile(script string) (*proc.Program, error) {
	return c.GetOrCompileWithTokens(script, nil)
}

// GetOrCompileWithTokens retrieves a cached bytecode program or compiles it using
// pre-tokenized tokens when available to avoid re-lexing on cache miss.
func (c *PlanCache) GetOrCompileWithTokens(script string, tokens []proc.Token) (*proc.Program, error) {
	key := script

	c.mu.Lock()
	if elem, exists := c.programs[key]; exists {
		c.lruList.MoveToFront(elem)
		prog := elem.Value.(*planCacheEntry).program
		c.mu.Unlock()
		return prog, nil
	}
	c.mu.Unlock()

	var prog *proc.Program
	var err error
	if len(tokens) > 0 {
		prog, err = proc.CompileFromTokens(script, tokens)
	} else {
		prog, err = proc.Compile(script)
	}
	if err != nil {
		return nil, fmt.Errorf("bytecode compilation error: %w", err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	// Double-check under lock in case another goroutine compiled it concurrently
	if elem, exists := c.programs[key]; exists {
		c.lruList.MoveToFront(elem)
		return elem.Value.(*planCacheEntry).program, nil
	}

	// LRU eviction if capacity reached
	if c.capacity > 0 && c.lruList.Len() >= c.capacity {
		back := c.lruList.Back()
		if back != nil {
			c.lruList.Remove(back)
			oldEntry := back.Value.(*planCacheEntry)
			delete(c.programs, oldEntry.hash)
			if oldEntry.program != nil && oldEntry.program.Name != "" {
				nKey := strings.ToLower(cleanSymbol(oldEntry.program.Name))
				if c.byName[nKey] == oldEntry.program {
					delete(c.byName, nKey)
				}
			}
		}
	}

	elem := c.lruList.PushFront(&planCacheEntry{
		hash:    key,
		program: prog,
	})
	c.programs[key] = elem
	if prog.Name != "" {
		c.byName[strings.ToLower(cleanSymbol(prog.Name))] = prog
	}

	return prog, nil
}

// PutByName stores a compiled bytecode program indexed by procedure or function name.
func (c *PlanCache) PutByName(name string, prog *proc.Program) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := strings.ToLower(cleanSymbol(name))
	if c.capacity > 0 {
		if _, exists := c.byName[key]; !exists && len(c.byName) >= c.capacity {
			for k := range c.byName {
				delete(c.byName, k)
				break
			}
		}
	}
	c.byName[key] = prog
}

// Invalidate removes a compiled bytecode program by procedure or function name
// from both the name index and the script-keyed LRU cache.
func (c *PlanCache) Invalidate(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := strings.ToLower(cleanSymbol(name))
	oldProg := c.byName[key]
	delete(c.byName, key)
	for elem := c.lruList.Front(); elem != nil; {
		next := elem.Next()
		entry := elem.Value.(*planCacheEntry)
		if entry.program == oldProg || (entry.program != nil && strings.EqualFold(cleanSymbol(entry.program.Name), key)) {
			c.lruList.Remove(elem)
			delete(c.programs, entry.hash)
		}
		elem = next
	}
}

// GetByName retrieves a compiled bytecode program by procedure or function name.
func (c *PlanCache) GetByName(name string) (*proc.Program, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	prog, ok := c.byName[strings.ToLower(cleanSymbol(name))]
	return prog, ok
}

// Names returns all procedure or function names currently cached.
func (c *PlanCache) Names() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	res := make([]string, 0, len(c.byName))
	for k := range c.byName {
		res = append(res, k)
	}
	return res
}

// Len returns the current number of cached script programs.
func (c *PlanCache) Len() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.programs)
}

// Capacity returns the maximum capacity of the plan cache.
func (c *PlanCache) Capacity() int {
	return c.capacity
}

// Clear flushes all cached bytecode programs.
func (c *PlanCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.programs = make(map[string]*list.Element)
	c.lruList = list.New()
	c.byName = make(map[string]*proc.Program)
}

// TableManager defines the storage interface for managing physical tables for table variables.
type TableManager interface {
	CreateTable(schema *storage.TableSchema) error
	DropTable(tableName string) error
	GetTable(tableName string) (*storage.TableSchema, error)
}

// IdentityProvider defines the interface for reading and updating table identity/sequence values.
type IdentityProvider interface {
	GetTableLastIdentity(tableName string) (int64, bool)
	SetTableLastIdentity(tableName string, id int64)
	AllocTableIdentity(tableName string, count int64, initFn func() int64) int64
	AllocTableIdentityWithStep(tableName string, count int64, seed int64, step int64, initFn func() (int64, bool)) int64
}

// DefaultMaxConflictSpinRetries is the default number of zero-sleep micro-yield retries
// performed on transient write-write conflicts for retry-safe ambient executions.
const DefaultMaxConflictSpinRetries = 3

// ConflictRetryEvent identifies lifecycle events during spin/yield conflict retries.
type ConflictRetryEvent int

const (
	ConflictRetryAttempt ConflictRetryEvent = iota
	ConflictRetryRecovered
	ConflictRetryExhausted
)

// ConflictRetryHook receives lock-free notifications of spin/yield conflict retry outcomes.
type ConflictRetryHook func(event ConflictRetryEvent)

// Executor manages execution of compiled stored procedures, functions, and triggers within ambient ACID transactions.
type Executor struct {
	cache                  *PlanCache
	mu                     sync.RWMutex
	udfs                   map[string]*UDFEntry
	triggers               map[string]map[string][]*TriggerEntry // table (lower) -> event (upper) -> entries
	framePool              sync.Pool
	tableGetter            execution.TableGetter
	tableExists            func(string) bool
	schemaVerGetter        func() uint64
	schemaCacheMu          sync.RWMutex
	sharedSchemaVer        uint64
	sharedSchemas          map[string]*storage.TableSchema
	tableManager           TableManager
	queryExecutor          QueryExecutor
	viewRewriter           ViewRewriter
	procGetter             ProcedureGetter
	identProvider          IdentityProvider
	identMu                sync.RWMutex
	lastIdentities         map[string]int64
	prepMu                 sync.RWMutex
	prepStmts              map[string]*prepStmtEntry
	nextPrepID             atomic.Int64
	maxConflictSpinRetries atomic.Int32
	commitSeq              atomic.Int64
	rowLockQueue           *storage.RowLockQueue
	retryHook              atomic.Pointer[ConflictRetryHook]
}

type prepStmtEntry struct {
	prog       *proc.Program
	paramNames []string
}

// NewExecutor creates a procedure and trigger executor.
func NewExecutor(cache *PlanCache) *Executor {
	if cache == nil {
		cache = NewPlanCache()
	}
	exec := &Executor{
		cache:          cache,
		udfs:           make(map[string]*UDFEntry),
		triggers:       make(map[string]map[string][]*TriggerEntry),
		lastIdentities: make(map[string]int64),
		prepStmts:      make(map[string]*prepStmtEntry),
		framePool: sync.Pool{
			New: func() any {
				return &VMFrame{
					regs:            make([]storage.Value, 64),
					slots:           make([]storage.Value, 16),
					rowScratch:      make([]storage.Value, 32),
					vars:            make(map[string]storage.Value, 16),
					evalCtx:         make(map[string]any, 32),
					cursors:         make(map[string]*cursorState),
					transientTables: make(map[string][]map[string]any),
					schemaCache:     make(map[string]*storage.TableSchema, 16),
					resolvedCache:   make(map[string]string, 16),
					catchStack:      make([]int, 0, 8),
					logs:            make([]string, 0, 8),
				}
			},
		},
	}
	exec.maxConflictSpinRetries.Store(DefaultMaxConflictSpinRetries)
	return exec
}

// SetMaxConflictSpinRetries configures the bounded zero-sleep spin/yield retry budget
// for ambient retry-safe procedures. Values <= 0 disable automatic retries.
func (e *Executor) SetMaxConflictSpinRetries(n int) {
	if n < 0 {
		n = 0
	}
	e.maxConflictSpinRetries.Store(int32(n))
}

// MaxConflictSpinRetries returns the configured zero-sleep spin/yield retry budget.
func (e *Executor) MaxConflictSpinRetries() int {
	return int(e.maxConflictSpinRetries.Load())
}

// SetConflictRetryHook registers an optional lock-free callback for retry observability.
func (e *Executor) SetConflictRetryHook(fn ConflictRetryHook) {
	if fn == nil {
		e.retryHook.Store(nil)
		return
	}
	e.retryHook.Store(&fn)
}

// SetRowLockQueue attaches a shared Passive FIFO RowLockQueue for hotspot conflict serialization.
func (e *Executor) SetRowLockQueue(q *storage.RowLockQueue) {
	e.rowLockQueue = q
}

func (e *Executor) emitRetryEvent(ev ConflictRetryEvent) {
	if h := e.retryHook.Load(); h != nil && *h != nil {
		(*h)(ev)
	}
}

// QueryExecutor defines a callback to execute a full SQL SELECT statement in an existing transaction.
type QueryExecutor func(ctx context.Context, sql string, tx storage.Transaction, vars map[string]storage.Value) ([]map[string]any, []string, error)

// ViewRewriter defines a callback to expand catalog views in a SQL query into CTEs.
type ViewRewriter func(query string) (string, bool)

// SetQueryExecutor registers a subquery execution callback for evaluation inside the VDBE VM.
func (e *Executor) SetQueryExecutor(qe QueryExecutor) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.queryExecutor = qe
}

// GetQueryExecutor returns the registered subquery execution callback.
func (e *Executor) GetQueryExecutor() QueryExecutor {
	return e.getQueryExecutor()
}

func (e *Executor) getQueryExecutor() QueryExecutor {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.queryExecutor
}

// SetViewRewriter registers a view expansion callback.
func (e *Executor) SetViewRewriter(vr ViewRewriter) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.viewRewriter = vr
}

func (e *Executor) getViewRewriter() ViewRewriter {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.viewRewriter
}

// SetIdentityProvider registers an external IdentityProvider (such as Coordinator).
func (e *Executor) SetIdentityProvider(p IdentityProvider) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.identProvider = p
}

// GetLastIdentity retrieves the last generated identity value for a table.
func (e *Executor) GetLastIdentity(tableName string) (int64, bool) {
	e.mu.RLock()
	p := e.identProvider
	e.mu.RUnlock()
	if p != nil {
		return p.GetTableLastIdentity(tableName)
	}
	e.identMu.RLock()
	defer e.identMu.RUnlock()
	if e.lastIdentities == nil {
		return 0, false
	}
	v, ok := e.lastIdentities[strings.ToLower(tableName)]
	return v, ok
}

// SetLastIdentity records the last generated identity value for a table.
func (e *Executor) SetLastIdentity(tableName string, id int64) {
	e.mu.RLock()
	p := e.identProvider
	e.mu.RUnlock()
	if p != nil {
		p.SetTableLastIdentity(tableName, id)
		return
	}
	e.identMu.Lock()
	defer e.identMu.Unlock()
	if e.lastIdentities == nil {
		e.lastIdentities = make(map[string]int64)
	}
	e.lastIdentities[strings.ToLower(tableName)] = id
}

// AllocIdentity atomically allocates a contiguous block of count IDs for tableName.
func (e *Executor) AllocIdentity(tableName string, count int64, initFn func() int64) int64 {
	return e.AllocIdentityWithStep(tableName, count, 1, 1, func() (int64, bool) {
		if initFn == nil {
			return 0, false
		}
		val := initFn()
		return val, val > 0
	})
}

// AllocIdentityWithStep atomically allocates a contiguous block of count IDs for tableName with custom seed and step.
func (e *Executor) AllocIdentityWithStep(tableName string, count int64, seed int64, step int64, initFn func() (int64, bool)) int64 {
	if count <= 0 {
		count = 1
	}
	if step == 0 {
		step = 1
	}
	e.mu.RLock()
	p := e.identProvider
	e.mu.RUnlock()
	if p != nil {
		return p.AllocTableIdentityWithStep(tableName, count, seed, step, initFn)
	}
	e.identMu.Lock()
	defer e.identMu.Unlock()
	if e.lastIdentities == nil {
		e.lastIdentities = make(map[string]int64)
	}
	lower := strings.ToLower(tableName)
	cur, exists := e.lastIdentities[lower]
	if !exists {
		cur = seed - step
		if initFn != nil {
			if maxVal, hasRows := initFn(); hasRows {
				cur = maxVal
			}
		}
	}
	start := cur + step
	e.lastIdentities[lower] = cur + (count * step)
	return start
}

// ProcedureGetter defines a callback to retrieve a compiled procedure program by name (e.g. from catalog).
type ProcedureGetter func(name string) (*proc.Program, error)

// SetProcedureGetter registers an external procedure lookup callback (e.g. catalog compiler).
func (e *Executor) SetProcedureGetter(pg ProcedureGetter) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.procGetter = pg
}

func (e *Executor) getProcedureGetter() ProcedureGetter {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.procGetter
}

func (e *Executor) allocPrepHandle() int64 {
	return e.nextPrepID.Add(1)
}

const maxPreparedStmts = 8192

func (e *Executor) savePreparedStmt(handle string, prog *proc.Program, paramNames []string) {
	e.prepMu.Lock()
	defer e.prepMu.Unlock()
	if e.prepStmts == nil {
		e.prepStmts = make(map[string]*prepStmtEntry)
	}
	e.prepStmts[handle] = &prepStmtEntry{prog: prog, paramNames: paramNames}
}

func (e *Executor) trySavePreparedStmt(handle string, prog *proc.Program, paramNames []string) error {
	e.prepMu.Lock()
	defer e.prepMu.Unlock()
	if e.prepStmts == nil {
		e.prepStmts = make(map[string]*prepStmtEntry)
	}
	if _, exists := e.prepStmts[handle]; !exists && len(e.prepStmts) >= maxPreparedStmts {
		return fmt.Errorf("prepared statement limit (%d) exceeded; call sp_unprepare to release unused handles", maxPreparedStmts)
	}
	e.prepStmts[handle] = &prepStmtEntry{prog: prog, paramNames: paramNames}
	return nil
}

func (e *Executor) deletePreparedStmt(handle string) {
	e.prepMu.Lock()
	defer e.prepMu.Unlock()
	delete(e.prepStmts, handle)
}

func (e *Executor) getPreparedStmt(handle string) (*proc.Program, []string) {
	e.prepMu.RLock()
	defer e.prepMu.RUnlock()
	if entry, ok := e.prepStmts[handle]; ok && entry != nil {
		return entry.prog, entry.paramNames
	}
	return nil, nil
}

// SetTableGetter configures the schema lookup function for relational queries.
func (e *Executor) SetTableGetter(tg execution.TableGetter) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tableGetter = tg
}

func (e *Executor) getTableGetter() execution.TableGetter {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.tableGetter
}

// SetTableExists configures a zero-allocation table existence check for resolveTable.
func (e *Executor) SetTableExists(fn func(string) bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tableExists = fn
}

func (e *Executor) getTableExists() func(string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.tableExists
}

// SetSchemaVersionGetter configures an atomic DDL version source for cross-frame schema caching.
func (e *Executor) SetSchemaVersionGetter(fn func() uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.schemaVerGetter = fn
}

func (e *Executor) getSharedSchema(resolved string) (*storage.TableSchema, uint64, bool) {
	if e == nil || e.schemaVerGetter == nil {
		return nil, 0, false
	}
	ver := e.schemaVerGetter()
	e.schemaCacheMu.RLock()
	if e.sharedSchemaVer == ver && e.sharedSchemas != nil {
		if s, ok := e.sharedSchemas[resolved]; ok && s != nil {
			e.schemaCacheMu.RUnlock()
			return s, ver, true
		}
	}
	e.schemaCacheMu.RUnlock()
	return nil, ver, false
}

func (e *Executor) putSharedSchema(resolved string, ver uint64, schema *storage.TableSchema) {
	if e == nil || e.schemaVerGetter == nil || schema == nil {
		return
	}
	// Only cache if ver is still current to avoid racing with concurrent DDL.
	if e.schemaVerGetter() != ver {
		return
	}
	e.schemaCacheMu.Lock()
	if e.sharedSchemas == nil {
		e.sharedSchemas = make(map[string]*storage.TableSchema, 32)
	} else if e.sharedSchemaVer != ver {
		clear(e.sharedSchemas)
	}
	e.sharedSchemaVer = ver
	e.sharedSchemas[resolved] = schema
	e.schemaCacheMu.Unlock()
}

// SetTableManager configures the physical table lifecycle manager for table variables.
func (e *Executor) SetTableManager(tm TableManager) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tableManager = tm
}

func (e *Executor) getTableManager() TableManager {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.tableManager
}

// Cache returns the underlying bytecode PlanCache.
func (e *Executor) Cache() *PlanCache {
	return e.cache
}

// RegisterUDF registers a user-defined function for preloading into execution runtimes.
func (e *Executor) RegisterUDF(name string, prog *proc.Program) {
	e.mu.Lock()
	defer e.mu.Unlock()
	sym := cleanSymbol(name)
	e.udfs[sym] = &UDFEntry{
		Name:    sym,
		Program: prog,
	}
}

// UnregisterUDF removes a user-defined function from execution runtimes.
func (e *Executor) UnregisterUDF(name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	sym := cleanSymbol(name)
	delete(e.udfs, sym)
}

// RegisterTrigger registers a trigger for the specified table and event.
func (e *Executor) RegisterTrigger(name string, tableName string, event string, prog *proc.Program) {
	e.mu.Lock()
	defer e.mu.Unlock()

	sym := cleanSymbol(name)
	tbl := strings.ToLower(tableName)
	evt := strings.ToUpper(event)

	if e.triggers[tbl] == nil {
		e.triggers[tbl] = make(map[string][]*TriggerEntry)
	}

	entry := &TriggerEntry{
		Name:      sym,
		TableName: tbl,
		Event:     evt,
		Program:   prog,
	}

	existing := e.triggers[tbl][evt]
	found := false
	for i, t := range existing {
		if t.Name == sym {
			existing[i] = entry
			found = true
			break
		}
	}
	if !found {
		e.triggers[tbl][evt] = append(existing, entry)
	}
}

// UnregisterTrigger removes all triggers registered under the specified name.
func (e *Executor) UnregisterTrigger(name string) {
	e.mu.Lock()
	defer e.mu.Unlock()

	sym := cleanSymbol(name)
	for tbl, evtMap := range e.triggers {
		for evt, entries := range evtMap {
			filtered := entries[:0]
			for _, entry := range entries {
				if entry.Name != sym {
					filtered = append(filtered, entry)
				}
			}
			e.triggers[tbl][evt] = filtered
		}
	}
}

// GetTriggers retrieves all registered triggers for a table and event.
func (e *Executor) GetTriggers(tableName string, event string) []*TriggerEntry {
	e.mu.RLock()
	defer e.mu.RUnlock()

	tbl := strings.ToLower(tableName)
	evt := strings.ToUpper(event)

	if tblMap, ok := e.triggers[tbl]; ok {
		if trgs, ok := tblMap[evt]; ok {
			result := make([]*TriggerEntry, len(trgs))
			copy(result, trgs)
			return result
		}
	}
	return nil
}

// HasTriggers returns true if there is at least one trigger registered for tableName and event.
func (e *Executor) HasTriggers(tableName, event string) bool {
	if e == nil {
		return false
	}
	e.mu.RLock()
	defer e.mu.RUnlock()

	tbl := strings.ToLower(tableName)
	evt := strings.ToUpper(event)

	if tblMap, ok := e.triggers[tbl]; ok {
		if trgs, ok := tblMap[evt]; ok && len(trgs) > 0 {
			return true
		}
	}
	return false
}

// FireRecordTriggers executes all triggers registered for tableName and event within the given transaction,
// converting storage.Record slices into transient inserted/deleted table maps.
func (e *Executor) FireRecordTriggers(ctx context.Context, tx storage.Transaction, sess storage.Session, tableName, event string, insertedRecs, deletedRecs []storage.Record) error {
	if e == nil || !e.HasTriggers(tableName, event) {
		return nil
	}
	var insMaps []map[string]any
	if len(insertedRecs) > 0 {
		insMaps = make([]map[string]any, len(insertedRecs))
		for i, r := range insertedRecs {
			insMaps[i] = recordToMap(r)
		}
	}
	var delMaps []map[string]any
	if len(deletedRecs) > 0 {
		delMaps = make([]map[string]any, len(deletedRecs))
		for i, r := range deletedRecs {
			delMaps[i] = recordToMap(r)
		}
	}
	f := e.newFrame(&proc.Program{}, tx)
	f.session = sess
	f.ctx = ctx
	f.currentDatabase = extractLogicalDBFromTableName(tableName)
	err := f.fireTriggers(tableName, event, insMaps, delMaps)
	e.releaseFrame(f)
	return err
}

func extractLogicalDBFromTableName(tableName string) string {
	const prefix = "__db_"
	if len(tableName) <= len(prefix) || !strings.HasPrefix(strings.ToLower(tableName), prefix) {
		return ""
	}
	rest := tableName[len(prefix):]
	lowerRest := strings.ToLower(rest)
	for _, marker := range []string{"_dbo_", "_public_"} {
		if idx := strings.Index(lowerRest, marker); idx > 0 {
			return rest[:idx]
		}
	}
	return ""
}

// VMFrame maintains the execution context for a bytecode invocation.
type VMFrame struct {
	executor        *Executor
	session         storage.Session
	tx              storage.Transaction
	prog            *proc.Program
	regs            []storage.Value
	slots           []storage.Value // Fast O(1) indexed variable slots
	rowScratch      []storage.Value // Reusable scratch buffer for DML Row mutations (Phase 2)
	evalCtxDirty    bool            // True when f.slots or f.vars have been modified since last evalCtx sync
	vars            map[string]storage.Value
	evalCtx         map[string]any
	rowScratchMap   map[string]any // Reusable scratch map for per-row expression evaluation ([RULE:ZeroAllocation])
	cursors         map[string]*cursorState
	transientTables   map[string][]map[string]any
	schemaCache       map[string]*storage.TableSchema
	resolvedCache     map[string]string
	tableVars         map[string]string
	sessionTempTables map[string]string
	skipRowMaps       bool
	catchStack        []int
	logs            []string
	rows            []map[string]any
	columns         []string
	values          [][]any
	resultSets      []VMResultSet
	rowCount        int64
	cursorRows       int64
	lastOpenedCursor string
	fetchStatus     int
	tranCount       int
	txCommitted     bool
	txFailed        bool
	lastIdentity    int64
	scopeIdentity   int64
	lastError       int
	lastErrorMsg    string
	lastErrorLine   int
	callDepth       int
	isPostgres        bool
	arithAbortOff     bool
	identityInsertAll bool
	currentDatabase   string
	ctx               context.Context
	lastWriteTable  string
	lastWritePK     []byte
	skipContendLock bool
	contendedLock   storage.RowLockToken
}

func (f *VMFrame) recordWriteTarget(tableName string, pkVal storage.Value) {
	f.lastWriteTable = tableName
	f.lastWritePK = append(f.lastWritePK[:0], pkVal.String()...)
}

// ProgramExecEnv holds pre-resolved session environment flags and optional
// positional parameter slot bindings to bypass map[string]any allocation ([RULE:ZeroAllocation]).
type ProgramExecEnv struct {
	IsPostgres        bool
	ArithAbortOff     bool
	SkipRowMaps       bool
	IdentityInsertAll bool
	LastIdentity      int64
	ScopeIdentity     int64
	RowCount          int64
	TranCount         int
	CurrentDatabase   string
	SessionTempTables map[string]string
	ParamSlots        []int32
	ParamValues       []storage.Value
}

// ToStorageValue converts a Go or wire parameter value into a canonical storage.Value.
func ToStorageValue(v any) storage.Value {
	return toStorageValue(v)
}

func (f *VMFrame) bindExecEnv(env *ProgramExecEnv) {
	if env == nil {
		return
	}
	f.isPostgres = env.IsPostgres
	f.arithAbortOff = env.ArithAbortOff
	f.skipRowMaps = env.SkipRowMaps
	f.identityInsertAll = env.IdentityInsertAll
	f.currentDatabase = env.CurrentDatabase
	if len(env.SessionTempTables) > 0 {
		f.sessionTempTables = env.SessionTempTables
	}
	if env.LastIdentity > 0 && f.lastIdentity == 0 {
		f.lastIdentity = env.LastIdentity
	}
	if env.ScopeIdentity > 0 && f.scopeIdentity == 0 {
		f.scopeIdentity = env.ScopeIdentity
	}
	if env.RowCount != 0 {
		f.rowCount = env.RowCount
	}
	if env.TranCount != 0 {
		f.tranCount = env.TranCount
	}
	bound := false
	for i, val := range env.ParamValues {
		if i >= len(env.ParamSlots) {
			break
		}
		slot := env.ParamSlots[i]
		if slot >= 0 && int(slot) < len(f.slots) {
			f.slots[slot] = val
			bound = true
		}
	}
	if f.prog != nil && len(f.prog.Params) > 0 {
		f.bindDeclaredDefaultsFromEnv(env)
	}
	if bound || env.CurrentDatabase != "" {
		f.evalCtxDirty = true
	}
}

func (f *VMFrame) bindDeclaredDefaultsFromEnv(env *ProgramExecEnv) {
	if f.prog == nil {
		return
	}
	for _, pd := range f.prog.Params {
		if pd.Default == nil {
			continue
		}
		targetSlot := f.prog.ResolveVarSlot(pd.Name)
		provided := false
		if targetSlot >= 0 {
			for i := 0; i < len(env.ParamValues) && i < len(env.ParamSlots); i++ {
				if env.ParamSlots[i] == targetSlot {
					provided = true
					break
				}
			}
		}
		if provided {
			continue
		}
		val, err := proc.EvalRowExpr(pd.Default, nil, nil)
		if err != nil {
			continue
		}
		f.setParamVar(cleanSymbol(pd.Name), toStorageValue(val))
		f.evalCtxDirty = true
	}
}

func (f *VMFrame) bindParams(params map[string]any) {
	if pgAny, ok := params["__postgres_compat__"]; ok {
		if b, ok := pgAny.(bool); ok {
			f.isPostgres = b
		}
	}
	if abAny, ok := params["arithabort"]; ok {
		if b, ok := abAny.(bool); ok {
			f.arithAbortOff = !b
		} else if s, ok := abAny.(string); ok && strings.EqualFold(s, "off") {
			f.arithAbortOff = true
		}
	}
	if sttAny, ok := params["__session_temp_tables__"]; ok {
		if sttMap, ok := sttAny.(map[string]string); ok {
			f.sessionTempTables = sttMap
		}
	}
	if srmAny, ok := params["__skip_row_maps__"]; ok {
		if b, ok := srmAny.(bool); ok {
			f.skipRowMaps = b
		}
	}
	// 1. First pass: bare keys without '@' prefix
	for k, v := range params {
		if strings.HasPrefix(k, "__") {
			continue
		}
		if !strings.HasPrefix(k, "@") {
			f.setParamVar(cleanSymbol(k), toStorageValue(v))
		}
	}
	// 2. Second pass: explicit '@' prefixed keys (canonical session variables override bare keys)
	for k, v := range params {
		if strings.HasPrefix(k, "__") {
			continue
		}
		if strings.HasPrefix(k, "@") {
			f.setParamVar(cleanSymbol(k), toStorageValue(v))
		}
	}
	f.bindDeclaredDefaults(params)
	if idAny, ok := params["identity"]; ok {
		if idVal := toStorageValue(idAny); idVal.Type == storage.TypeInt && idVal.IVal > 0 && f.lastIdentity == 0 {
			f.lastIdentity = idVal.IVal
		}
	}
	if scopeAny, ok := params["scope_identity"]; ok {
		if scopeVal := toStorageValue(scopeAny); scopeVal.Type == storage.TypeInt && scopeVal.IVal > 0 && f.scopeIdentity == 0 {
			f.scopeIdentity = scopeVal.IVal
		}
	}
	if rcAny, ok := params["rowcount"]; ok {
		if rcVal := toStorageValue(rcAny); rcVal.Type == storage.TypeInt {
			f.rowCount = rcVal.IVal
		}
	}
	if tcAny, ok := params["__trancount__"]; ok {
		if tcVal := toStorageValue(tcAny); tcVal.Type == storage.TypeInt {
			f.tranCount = int(tcVal.IVal)
		}
	}
	if len(params) > 0 {
		f.evalCtxDirty = true
	}
}

// setParamVar stores a bound parameter into its compiled slot, falling back to the named variable map.
func (f *VMFrame) setParamVar(clean string, stVal storage.Value) {
	slot := int32(-1)
	if f.prog != nil && f.prog.VarSlots != nil {
		if s, ok := f.prog.VarSlots[clean]; ok {
			slot = s
		} else if s, ok := f.prog.VarSlots[strings.ToLower(clean)]; ok {
			slot = s
		}
	}
	if slot >= 0 && int(slot) < len(f.slots) {
		f.slots[slot] = stVal
		return
	}
	if f.vars == nil {
		f.vars = make(map[string]storage.Value, 8)
	}
	f.vars[clean] = stVal
	f.vars[strings.ToLower(clean)] = stVal
}

// bindDeclaredDefaults applies `@p type = default` expressions for procedure parameters the caller omitted.
func (f *VMFrame) bindDeclaredDefaults(provided map[string]any) {
	if f.prog == nil {
		return
	}
	for _, pd := range f.prog.Params {
		if pd.Default == nil {
			continue
		}
		clean := cleanSymbol(pd.Name)
		if paramProvided(provided, clean) {
			continue
		}
		val, err := proc.EvalRowExpr(pd.Default, nil, nil)
		if err != nil {
			continue
		}
		f.setParamVar(clean, toStorageValue(val))
		f.evalCtxDirty = true
	}
}

func paramProvided(provided map[string]any, clean string) bool {
	for k := range provided {
		if strings.EqualFold(cleanSymbol(k), clean) {
			return true
		}
	}
	return false
}


func (f *VMFrame) getStorageVarsMap() map[string]storage.Value {
	varEst := len(f.vars)
	if f.prog != nil {
		varEst += len(f.prog.VarNames)
	}
	vars := make(map[string]storage.Value, varEst)
	if f.vars != nil {
		for k, v := range f.vars {
			vars[k] = v
		}
	}
	if f.prog != nil && len(f.prog.VarNames) > 0 {
		for slot, varName := range f.prog.VarNames {
			if slot < len(f.slots) {
				stVal := f.slots[slot]
				if !stVal.IsNull || stVal.Type != storage.TypeUnknown {
					vars[varName] = stVal
				}
			}
		}
	}
	return vars
}

func (f *VMFrame) resolveTable(name string) string {
	if f.resolvedCache != nil {
		if cached, ok := f.resolvedCache[name]; ok {
			return cached
		}
	}
	res := f.resolveTableUncached(name)
	if f.resolvedCache == nil {
		f.resolvedCache = make(map[string]string, 16)
	}
	f.resolvedCache[name] = res
	return res
}

func (f *VMFrame) resolveTableUncached(name string) string {
	raw := strings.TrimSpace(name)
	lower := strings.ToLower(raw)
	if f.tableVars != nil {
		if phys, ok := f.tableVars[lower]; ok {
			return phys
		}
		if !strings.HasPrefix(lower, "@") {
			if phys, ok := f.tableVars["@"+lower]; ok {
				return phys
			}
		}
	}
	if f.sessionTempTables != nil {
		if phys, ok := f.sessionTempTables[lower]; ok {
			return phys
		}
		if strings.HasPrefix(lower, "#") {
			clean := strings.TrimPrefix(lower, "#")
			if phys, ok := f.sessionTempTables[clean]; ok {
				return phys
			}
		} else {
			if phys, ok := f.sessionTempTables["#"+lower]; ok {
				return phys
			}
		}
	}
	if resolver := TableResolverFromContext(f.ctx); resolver != nil {
		if resolved := resolver(raw); resolved != "" && f.hasTable(resolved) {
			return resolved
		}
	}
	if parts := strings.Split(raw, "."); len(parts) == 3 && !strings.HasPrefix(lower, "__db_") {
		db := strings.ToLower(strings.Trim(parts[0], "[]\"`"))
		sch := strings.ToLower(strings.Trim(parts[1], "[]\"`"))
		tbl := strings.ToLower(strings.Trim(parts[2], "[]\"`"))
		if db != "" && sch != "" && tbl != "" {
			cand := "__db_" + db + "_" + sch + "_" + tbl
			if f.hasTable(cand) {
				return cand
			}
		}
	}
	if f.currentDatabase != "" && !strings.HasPrefix(lower, "__db_") && !strings.HasPrefix(lower, "#") && !strings.HasPrefix(lower, "@") {
		cand := "__db_" + strings.ToLower(f.currentDatabase) + "_dbo_" + strings.ToLower(proc.CleanSchemaPrefix(raw))
		if f.hasTable(cand) {
			return cand
		}
	}
	cleaned := proc.CleanSchemaPrefix(raw)
	if f.hasTable(cleaned) {
		return cleaned
	}
	return cleanSymbol(raw)
}

func (f *VMFrame) hasTable(candidate string) bool {
	if f.schemaCache != nil {
		if s, ok := f.schemaCache[candidate]; ok && s != nil {
			return true
		}
	}
	if f.tx != nil {
		if ht, ok := f.tx.(interface{ HasTable(string) bool }); ok {
			return ht.HasTable(candidate)
		}
	}
	if f.session != nil {
		if se, ok := f.session.(interface{ Engine() storage.Engine }); ok && se.Engine() != nil {
			if ht, ok := se.Engine().(interface{ HasTable(string) bool }); ok {
				return ht.HasTable(candidate)
			}
		}
	}
	if f.executor != nil {
		if te := f.executor.getTableExists(); te != nil {
			return te(candidate)
		}
		if tm := f.executor.getTableManager(); tm != nil {
			if ht, ok := tm.(interface{ HasTable(string) bool }); ok {
				return ht.HasTable(candidate)
			}
		}
		if tg := f.executor.getTableGetter(); tg != nil {
			if schema, err := tg(candidate); err == nil && schema != nil {
				if f.schemaCache == nil {
					f.schemaCache = make(map[string]*storage.TableSchema, 16)
				}
				f.schemaCache[candidate] = schema
				return true
			}
		}
	}
	return false
}

func (f *VMFrame) invalidateSchemaCache() {
	if len(f.schemaCache) > 0 {
		clear(f.schemaCache)
	}
	if len(f.resolvedCache) > 0 {
		clear(f.resolvedCache)
	}
}

func (f *VMFrame) getTableSchema(tableName string) (*storage.TableSchema, error) {
	if f.schemaCache != nil {
		if schema, ok := f.schemaCache[tableName]; ok && schema != nil {
			return schema, nil
		}
	}
	resolved := f.resolveTable(tableName)
	if f.schemaCache != nil {
		if schema, ok := f.schemaCache[resolved]; ok && schema != nil {
			f.schemaCache[tableName] = schema
			return schema, nil
		}
	}
	cacheSchema := func(schema *storage.TableSchema) *storage.TableSchema {
		if f.schemaCache == nil {
			f.schemaCache = make(map[string]*storage.TableSchema, 16)
		}
		f.schemaCache[tableName] = schema
		if resolved != tableName {
			f.schemaCache[resolved] = schema
		}
		return schema
	}
	canShare := f.executor != nil && !strings.HasPrefix(resolved, "#") && !strings.HasPrefix(resolved, "@") && !storage.IsTemporaryTable(resolved)
	var shareVer uint64
	if canShare {
		if shared, ver, ok := f.executor.getSharedSchema(resolved); ok {
			return cacheSchema(shared), nil
		} else {
			shareVer = ver
		}
	}
	fetchAndCache := func(schema *storage.TableSchema) (*storage.TableSchema, error) {
		if canShare {
			f.executor.putSharedSchema(resolved, shareVer, schema)
		}
		return cacheSchema(schema), nil
	}
	if f.tx != nil {
		if tg, ok := f.tx.(interface{ GetTable(string) (*storage.TableSchema, error) }); ok {
			if schema, err := tg.GetTable(resolved); err == nil && schema != nil {
				return fetchAndCache(schema)
			}
		}
	}
	if f.session != nil {
		if se, ok := f.session.(interface{ Engine() storage.Engine }); ok && se.Engine() != nil {
			if schema, err := se.Engine().GetTable(resolved); err == nil && schema != nil {
				return fetchAndCache(schema)
			}
		}
	}
	if f.executor != nil {
		if tm := f.executor.getTableManager(); tm != nil {
			if schema, err := tm.GetTable(resolved); err == nil && schema != nil {
				return fetchAndCache(schema)
			}
		}
		if tg := f.executor.getTableGetter(); tg != nil {
			schema, err := tg(resolved)
			if err == nil && schema != nil {
				return fetchAndCache(schema)
			}
			return schema, err
		}
	}
	return nil, storage.ErrTableNotFound
}

func (f *VMFrame) getTableGetter() execution.TableGetter {
	return func(name string) (*storage.TableSchema, error) {
		return f.getTableSchema(name)
	}
}

type cursorState struct {
	name      string
	table     string
	columns   []string
	whereExpr proc.Expr
	orderBy   []proc.OrderByItem
	querySQL  string
	rows      []storage.Record
	idx       int
	isOpen    bool
}

// Run executes a precompiled bytecode program with ambient transaction semantics.
func (e *Executor) Run(prog *proc.Program, procName string, params map[string]any, session storage.Session) (*ExecutionResult, error) {
	return e.RunContext(context.Background(), prog, procName, params, session)
}

// RunContext executes a precompiled bytecode program with ambient transaction and cancellation semantics.
func (e *Executor) RunContext(ctx context.Context, prog *proc.Program, procName string, params map[string]any, session storage.Session) (*ExecutionResult, error) {
	return e.RunContextWithOptions(ctx, prog, procName, params, session, storage.TxOptions{})
}

// RunContextWithOptions executes a precompiled bytecode program with ambient transaction and explicit transaction options.
// extractDMLKeyFromInst extracts the target table name and primary-key bytes from a single
// DML instruction when its WHERE clause binds a non-null literal or parameter PK value.
func (e *Executor) extractDMLKeyFromInst(inst *proc.Instruction, prog *proc.Program, params map[string]any) (string, []byte, bool) {
	if int(inst.Aux) <= 0 || int(inst.Aux) >= len(prog.AuxData) {
		return "", nil, false
	}
	data, ok := prog.AuxData[inst.Aux].(*proc.DMLData)
	if !ok || data == nil {
		return "", nil, false
	}
	tblName := strings.Trim(data.Table, "[]\"`")
	var valExpr proc.Expr
	if data.WhereVal != nil {
		valExpr = data.WhereVal
	} else if data.WhereExpr != nil {
		if _, ve, eqOK := extractSimpleEq(data.WhereExpr); eqOK {
			valExpr = ve
		} else {
			eqs := extractAllEqConditions(data.WhereExpr)
			if len(eqs) > 0 {
				if tg := e.getTableGetter(); tg != nil {
					if schema, sErr := tg(tblName); sErr == nil && schema != nil && !schema.IsCompositePK() {
						if pkCol, pkErr := schema.PrimaryKeyColumn(); pkErr == nil && pkCol != nil {
							if ve, found := eqs[strings.ToLower(pkCol.Name)]; found {
								valExpr = ve
							}
						}
					}
				}
			}
		}
	}
	if valExpr == nil {
		return "", nil, false
	}
	if v, isVar := valExpr.(*proc.VariableExpr); isVar {
		if params != nil {
			clean := strings.TrimPrefix(v.Name, "@")
			for _, key := range []string{v.Name, "@" + clean, clean, strings.ToLower(clean), strings.ToLower("@" + clean)} {
				if raw, exists := params[key]; exists && raw != nil {
					sv := toStorageValue(raw)
					if !sv.IsNull {
						return tblName, []byte(sv.String()), true
					}
				}
			}
		}
	} else if lit, isLit := valExpr.(*proc.LiteralExpr); isLit && !lit.Val.IsNull {
		return tblName, []byte(lit.Val.String()), true
	}
	return "", nil, false
}

func (e *Executor) extractDMLKeyFromInstEnv(inst *proc.Instruction, prog *proc.Program, env *ProgramExecEnv) (string, []byte, bool) {
	if env == nil || int(inst.Aux) <= 0 || int(inst.Aux) >= len(prog.AuxData) {
		return "", nil, false
	}
	if tbl, pkBytes, ok := e.extractDMLKeyFromInst(inst, prog, nil); ok {
		return tbl, pkBytes, true
	}
	data, ok := prog.AuxData[inst.Aux].(*proc.DMLData)
	if !ok || data == nil {
		return "", nil, false
	}
	tblName := strings.Trim(data.Table, "[]\"`")
	var valExpr proc.Expr
	if data.WhereVal != nil {
		valExpr = data.WhereVal
	} else if data.WhereExpr != nil {
		if _, ve, eqOK := extractSimpleEq(data.WhereExpr); eqOK {
			valExpr = ve
		}
	}
	if v, isVar := valExpr.(*proc.VariableExpr); isVar {
		targetSlot := prog.ResolveVarSlot(v.Name)
		if targetSlot >= 0 {
			for i := 0; i < len(env.ParamValues) && i < len(env.ParamSlots); i++ {
				if env.ParamSlots[i] == targetSlot && !env.ParamValues[i].IsNull {
					return tblName, []byte(env.ParamValues[i].String()), true
				}
			}
		}
	}
	return "", nil, false
}

// If the program is marked RetrySafe at compile time and encounters a transient write-write conflict,
// it performs bounded zero-sleep micro-yield retries (runtime.Gosched) with a fresh transaction snapshot.
func (e *Executor) extractAmbientDMLKey(prog *proc.Program, params map[string]any, env *ProgramExecEnv) (string, []byte, bool) {
	if prog == nil {
		return "", nil, false
	}
	for i := range prog.Instructions {
		inst := &prog.Instructions[i]
		if inst.Op == proc.OpUpdateWhere || inst.Op == proc.OpUpdate || inst.Op == proc.OpDelete {
			if env != nil {
				if tbl, pkBytes, ok := e.extractDMLKeyFromInstEnv(inst, prog, env); ok {
					return tbl, pkBytes, true
				}
			}
			if tbl, pkBytes, ok := e.extractDMLKeyFromInst(inst, prog, params); ok {
				return tbl, pkBytes, true
			}
			break
		}
	}
	return "", nil, false
}

// RunContextWithEnv executes a precompiled program using pre-resolved slot bindings ([RULE:ZeroAllocation]).
func (e *Executor) RunContextWithEnv(ctx context.Context, prog *proc.Program, procName string, env *ProgramExecEnv, session storage.Session, opts storage.TxOptions) (*ExecutionResult, error) {
	return e.runContextCore(ctx, prog, procName, nil, env, session, opts)
}

func (e *Executor) RunContextWithOptions(ctx context.Context, prog *proc.Program, procName string, params map[string]any, session storage.Session, opts storage.TxOptions) (*ExecutionResult, error) {
	return e.runContextCore(ctx, prog, procName, params, nil, session, opts)
}

func (e *Executor) runContextCore(ctx context.Context, prog *proc.Program, procName string, params map[string]any, env *ProgramExecEnv, session storage.Session, opts storage.TxOptions) (*ExecutionResult, error) {
	maxRetries := 0
	if prog != nil && prog.RetrySafe {
		if budget := int(e.maxConflictSpinRetries.Load()); budget > 0 {
			maxRetries = budget
		}
	}

	var heldLock storage.RowLockToken
	defer func() {
		if e.rowLockQueue != nil {
			e.rowLockQueue.Release(heldLock)
		}
	}()

	effectiveMaxRetries := maxRetries
	commitsAtStart := e.commitSeq.Load()
	for attempt := 0; attempt <= effectiveMaxRetries; attempt++ {
		if attempt == 0 && e.rowLockQueue != nil && e.rowLockQueue.HasActiveOrHot() {
			if tbl, pkBytes, ok := e.extractAmbientDMLKey(prog, params, env); ok {
				tok, lockErr := e.rowLockQueue.AcquireIfContended(ctx, tbl, pkBytes, storage.DefaultRowLockTimeout)
				if lockErr != nil {
					return nil, lockErr
				}
				heldLock = tok
			}
		}
		if attempt > 0 {
			if ctx != nil && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			e.emitRetryEvent(ConflictRetryAttempt)
			if err := storage.WaitConflictRetryBackoff(ctx, heldLock, attempt); err != nil {
				return nil, err
			}
		}

		res, conflictTbl, conflictPK, err := e.runAmbientOnce(ctx, prog, params, env, session, opts, heldLock.Acquired())
		if err == nil {
			if attempt > 0 {
				e.emitRetryEvent(ConflictRetryRecovered)
			}
			return res, nil
		}
		if !storage.IsWriteConflict(err) {
			return nil, err
		}
		// [ARCH-SAME-ROW-LOCK-QUEUE-1] Passive FIFO lock queue on first conflict for pure ambient SPs.
		if attempt == 0 && !heldLock.Acquired() && e.rowLockQueue != nil && conflictTbl != "" && len(conflictPK) > 0 {
			if maxRetries > 0 {
				tok, lockErr := e.rowLockQueue.Acquire(ctx, conflictTbl, conflictPK, storage.DefaultRowLockTimeout)
				if lockErr != nil {
					return nil, lockErr
				}
				heldLock = tok
			} else {
				e.rowLockQueue.MarkHot(conflictTbl, conflictPK)
			}
		}
		if e.rowLockQueue.ShouldExtendRetry(heldLock, e.commitSeq.Load() > commitsAtStart) && effectiveMaxRetries == maxRetries {
			// Allow cold-start unqueued attempt-0 burst stragglers (e.g. 24-50 workers) to drain ([RULE:BoundedBuffers]).
			effectiveMaxRetries = maxRetries + 48
		}
		if attempt == effectiveMaxRetries {
			if maxRetries > 0 {
				e.emitRetryEvent(ConflictRetryExhausted)
			}
			return nil, err
		}
	}

	return nil, storage.ErrSerializationFailure
}

func (e *Executor) runAmbientOnce(ctx context.Context, prog *proc.Program, params map[string]any, env *ProgramExecEnv, session storage.Session, opts storage.TxOptions, skipContendLock bool) (*ExecutionResult, string, []byte, error) {
	start := time.Now()

	tx, err := session.BeginTx(opts)
	if err != nil {
		return nil, "", nil, fmt.Errorf("failed to begin ambient transaction: %w", err)
	}

	frame := e.newFrame(prog, tx)
	frame.session = session
	frame.ctx = ctx
	frame.lastWriteTable = ""
	frame.lastWritePK = frame.lastWritePK[:0]
	frame.skipContendLock = skipContendLock
	frame.contendedLock = storage.RowLockToken{}
	if tx != nil {
		frame.tranCount = 1
	}
	defer func() {
		if e.rowLockQueue != nil {
			e.rowLockQueue.Release(frame.contendedLock)
			frame.contendedLock = storage.RowLockToken{}
		}
		e.releaseFrame(frame)
	}()

	// Bind parameters
	if env != nil {
		frame.bindExecEnv(env)
	} else {
		frame.bindParams(params)
	}

	retVal, err := frame.Execute(0)
	if err != nil {
		if frame.tx != nil {
			_ = frame.tx.Rollback()
		}
		var pkCopy []byte
		if len(frame.lastWritePK) > 0 && storage.IsWriteConflict(err) {
			pkCopy = append([]byte(nil), frame.lastWritePK...)
		}
		return nil, frame.lastWriteTable, pkCopy, fmt.Errorf("execution error (rolled back): %w", err)
	}

	if frame.tx != nil {
		if err := frame.tx.Commit(); err != nil && !errors.Is(err, storage.ErrTxClosed) {
			_ = frame.tx.Rollback()
			var pkCopy []byte
			if len(frame.lastWritePK) > 0 && storage.IsWriteConflict(err) {
				pkCopy = append([]byte(nil), frame.lastWritePK...)
			}
			return nil, frame.lastWriteTable, pkCopy, fmt.Errorf("failed to commit ambient transaction: %w", err)
		}
		e.commitSeq.Add(1)
		_ = frame.tx.Rollback()
	}

	res, commitErr := frame.buildExecutionResult(start, retVal)
	if commitErr != nil {
		return nil, "", nil, commitErr
	}
	return res, "", nil, nil
}

// RunInTx executes a program within an existing transaction context.
func (e *Executor) RunInTx(prog *proc.Program, params map[string]any, tx storage.Transaction, transientTables map[string][]map[string]any) (any, []string, error) {
	frame := e.newFrame(prog, tx)
	defer e.releaseFrame(frame)

	if transientTables != nil {
		for k, v := range transientTables {
			frame.transientTables[k] = v
		}
	}

	frame.bindParams(params)

	retVal, err := frame.Execute(0)
	var logsCopy []string
	if len(frame.logs) > 0 {
		logsCopy = make([]string, len(frame.logs))
		copy(logsCopy, frame.logs)
	}
	return retVal, logsCopy, err
}

// ExecuteInTx executes a program within an existing transaction context and returns an ExecutionResult with Rows and Columns.
func (e *Executor) ExecuteInTx(prog *proc.Program, params map[string]any, tx storage.Transaction, transientTables map[string][]map[string]any) (*ExecutionResult, error) {
	return e.ExecuteInTxContext(context.Background(), prog, params, tx, transientTables)
}

// ExecuteInTxContext executes a program within an existing transaction and cancellation context.
func (e *Executor) ExecuteInTxContext(ctx context.Context, prog *proc.Program, params map[string]any, tx storage.Transaction, transientTables map[string][]map[string]any) (*ExecutionResult, error) {
	return e.ExecuteInTxWithSessionContext(ctx, prog, params, tx, nil, transientTables)
}

func (f *VMFrame) childCtx() context.Context {
	if f != nil && f.ctx != nil {
		return f.ctx
	}
	return context.Background()
}

// ExecuteInTxWithSessionContext executes a program within an existing transaction, optional session, and cancellation context.
func (e *Executor) ExecuteInTxWithSessionContext(ctx context.Context, prog *proc.Program, params map[string]any, tx storage.Transaction, session storage.Session, transientTables map[string][]map[string]any) (*ExecutionResult, error) {
	return e.executeInTxChild(ctx, prog, params, tx, session, transientTables, 0)
}

// ExecuteInTxWithEnvContext executes a program in an existing transaction using pre-resolved slot bindings ([RULE:ZeroAllocation]).
func (e *Executor) ExecuteInTxWithEnvContext(ctx context.Context, prog *proc.Program, env *ProgramExecEnv, tx storage.Transaction, session storage.Session) (*ExecutionResult, error) {
	return e.executeInTxChildWithEnv(ctx, prog, nil, env, tx, session, nil, 0)
}

func (e *Executor) executeInTxChild(ctx context.Context, prog *proc.Program, params map[string]any, tx storage.Transaction, session storage.Session, transientTables map[string][]map[string]any, callDepth int) (*ExecutionResult, error) {
	return e.executeInTxChildWithEnv(ctx, prog, params, nil, tx, session, transientTables, callDepth)
}

func (e *Executor) executeInTxChildWithEnv(ctx context.Context, prog *proc.Program, params map[string]any, env *ProgramExecEnv, tx storage.Transaction, session storage.Session, transientTables map[string][]map[string]any, callDepth int) (*ExecutionResult, error) {
	if callDepth >= 64 {
		return nil, fmt.Errorf("maximum procedure recursion depth (64) exceeded")
	}
	start := time.Now()
	frame := e.newFrame(prog, tx)
	frame.session = session
	frame.ctx = ctx
	frame.callDepth = callDepth
	if tx != nil {
		frame.tranCount = 1
	}
	defer e.releaseFrame(frame)

	if transientTables != nil {
		for k, v := range transientTables {
			frame.transientTables[k] = v
		}
	}

	if env != nil {
		frame.bindExecEnv(env)
	} else {
		frame.bindParams(params)
	}

	retVal, err := frame.Execute(0)
	if err != nil {
		var activeTx storage.Transaction
		if frame.tranCount > 0 {
			activeTx = frame.tx
		}
		return &ExecutionResult{ActiveTx: activeTx, TranCount: frame.tranCount}, err
	}

	return frame.buildExecutionResult(start, retVal)
}

func (frame *VMFrame) buildExecutionResult(start time.Time, retVal any) (*ExecutionResult, error) {
	var resultSets []VMResultSet
	if len(frame.resultSets) > 0 {
		resultSets = append(resultSets, frame.resultSets...)
		if len(frame.columns) > 0 {
			resultSets = append(resultSets, VMResultSet{
				Columns: frame.columns,
				Rows:    frame.rows,
				Values:  frame.values,
			})
		}
	} else if len(frame.columns) > 0 {
		resultSets = []VMResultSet{{
			Columns: frame.columns,
			Rows:    frame.rows,
			Values:  frame.values,
		}}
	}

	rows := frame.rows
	columns := frame.columns
	values := frame.values
	rowCount := frame.rowCount
	if len(resultSets) > 0 {
		rows = resultSets[0].Rows
		columns = resultSets[0].Columns
		values = resultSets[0].Values
		rowCount = int64(len(rows))
	}

	var activeTx storage.Transaction
	if frame.session != nil {
		if frame.tranCount > 0 {
			activeTx = frame.tx
		} else if frame.tx != nil {
			commitErr := frame.tx.Commit()
			if commitErr != nil && !errors.Is(commitErr, storage.ErrTxClosed) {
				_ = frame.tx.Rollback()
				return nil, fmt.Errorf("procedure commit failed: %w", commitErr)
			}
			activeTx = nil
		}
	} else {
		// When session is nil, the transaction lifecycle is managed by caller (e.g. ExecuteInTxContext)
		activeTx = frame.tx
	}

	var logsCopy []string
	if len(frame.logs) > 0 {
		logsCopy = make([]string, len(frame.logs))
		copy(logsCopy, frame.logs)
	}

	return &ExecutionResult{
		ReturnValue:  retVal,
		Logs:         logsCopy,
		Duration:     time.Since(start),
		Rows:         rows,
		Columns:      columns,
		Values:       values,
		RowsAffected:  rowCount,
		LastIdentity:  frame.lastIdentity,
		ScopeIdentity: frame.scopeIdentity,
		Vars:          collectFrameVars(frame),
		ResultSets:   resultSets,
		ActiveTx:     activeTx,
		TranCount:    frame.tranCount,
		Committed:    frame.txCommitted,
	}, nil
}

func collectFrameVars(frame *VMFrame) map[string]any {
	varEst := len(frame.vars)
	if frame.prog != nil {
		varEst += len(frame.prog.VarNames)
	}
	if varEst == 0 {
		return nil
	}
	vars := make(map[string]any, varEst)
	if frame.vars != nil {
		for k, v := range frame.vars {
			clean := cleanSymbol(k)
			vars[clean] = valToAny(v)
		}
	}
	if frame.prog != nil && len(frame.prog.VarNames) > 0 {
		for slot, varName := range frame.prog.VarNames {
			if slot < len(frame.slots) {
				stVal := frame.slots[slot]
				if !stVal.IsNull || stVal.Type != storage.TypeUnknown {
					vars[varName] = valToAny(stVal)
				}
			}
		}
	}
	return vars
}

const (
	// MaxRegistersPerFrame caps the maximum register allocation per execution frame ([RULE:BoundedBuffers]).
	MaxRegistersPerFrame = 65536
	// MaxSlotsPerFrame caps the maximum slot allocation per execution frame ([RULE:BoundedBuffers]).
	MaxSlotsPerFrame = 65536
)

func (e *Executor) newFrame(prog *proc.Program, tx storage.Transaction) *VMFrame {
	// Exact-Size Register Slicing (PERF-VDBE-FRAME-SLIM-1):
	// Allocate exact program register demand with conservative safety margin,
	// bounded by MaxRegistersPerFrame ([RULE:BoundedBuffers]).
	numRegs := int(prog.NumRegisters) + 8
	if numRegs > MaxRegistersPerFrame {
		numRegs = MaxRegistersPerFrame
	}
	if numRegs < 16 {
		numRegs = 16
	}

	numSlots := int(prog.SlotCount)
	if numSlots > MaxSlotsPerFrame {
		numSlots = MaxSlotsPerFrame
	}
	if numSlots < 8 {
		numSlots = 8
	}

	f := e.framePool.Get().(*VMFrame)
	if cap(f.regs) < numRegs {
		f.regs = make([]storage.Value, numRegs)
	} else {
		f.regs = f.regs[:numRegs]
	}

	if cap(f.slots) < numSlots {
		f.slots = make([]storage.Value, numSlots)
	} else {
		f.slots = f.slots[:numSlots]
	}
	for i := range f.slots {
		f.slots[i] = storage.NullValue(storage.TypeUnknown)
	}

	// Reset structures for clean re-execution
	if f.vars != nil {
		clear(f.vars)
	}
	f.evalCtxDirty = true
	f.rowScratch = f.rowScratch[:0]
	clear(f.cursors)
	clear(f.transientTables)
	f.invalidateSchemaCache()
	if f.tableVars == nil {
		f.tableVars = make(map[string]string)
	} else {
		clear(f.tableVars)
	}
	f.sessionTempTables = nil
	f.catchStack = f.catchStack[:0]
	f.logs = f.logs[:0]

	f.executor = e
	f.tx = tx
	f.prog = prog
	f.ctx = nil
	f.isPostgres = false
	f.arithAbortOff = false
	f.identityInsertAll = false
	f.currentDatabase = ""
	f.rows = nil
	f.columns = nil
	f.values = nil
	f.rowCount = 0
	f.tranCount = 0
	f.txCommitted = false
	f.txFailed = false
	f.skipRowMaps = false
	f.lastIdentity = 0
	f.scopeIdentity = 0
	f.lastError = 0
	f.lastErrorMsg = ""
	f.lastErrorLine = 0
	f.fetchStatus = -1
	for i := range f.regs {
		f.regs[i] = storage.NullValue(storage.TypeUnknown)
	}

	return f
}

// ensureReg ensures that f.regs has capacity to index idx, dynamically expanding if needed ([RULE:DefensiveIndexing]).
func (f *VMFrame) ensureReg(idx int) {
	if idx < 0 || idx >= MaxRegistersPerFrame {
		return
	}
	if idx >= len(f.regs) {
		newCap := idx + 8
		if newCap > MaxRegistersPerFrame {
			newCap = MaxRegistersPerFrame
		}
		newRegs := make([]storage.Value, newCap)
		copy(newRegs, f.regs)
		for i := len(f.regs); i < newCap; i++ {
			newRegs[i] = storage.NullValue(storage.TypeUnknown)
		}
		f.regs = newRegs
	}
}

func (f *VMFrame) resetForPool() {
	if f == nil {
		return
	}
	// 1. Clear slice backing arrays up to capacity to prevent GC leaks of previous pointers ([RULE:ZeroAllocation])
	if cap(f.regs) > 0 {
		clear(f.regs[:cap(f.regs)])
		f.regs = f.regs[:0]
	}
	if cap(f.slots) > 0 {
		clear(f.slots[:cap(f.slots)])
		f.slots = f.slots[:0]
	}
	if cap(f.rowScratch) > 0 {
		clear(f.rowScratch[:cap(f.rowScratch)])
		f.rowScratch = f.rowScratch[:0]
	}

	// 2. Clear or downsize maps if oversized ([RULE:BoundedBuffers])
	if len(f.vars) > 64 {
		f.vars = make(map[string]storage.Value, 16)
	} else if f.vars != nil {
		clear(f.vars)
	}

	if len(f.evalCtx) > 64 {
		f.evalCtx = make(map[string]any, 32)
	} else if f.evalCtx != nil {
		clear(f.evalCtx)
	}

	if len(f.rowScratchMap) > 64 {
		f.rowScratchMap = make(map[string]any, 32)
	} else if f.rowScratchMap != nil {
		clear(f.rowScratchMap)
	}

	// 3. Clean up open cursors and transient tables ([RULE:HandleHygiene])
	clear(f.cursors)
	clear(f.transientTables)
	f.invalidateSchemaCache()

	// Clean up table variables and drop physical tables ([RULE:CleanTeardown])
	if len(f.tableVars) > 0 {
		if f.executor != nil {
			if tm := f.executor.getTableManager(); tm != nil {
				for _, phys := range f.tableVars {
					_ = tm.DropTable(phys)
				}
			}
		}
		clear(f.tableVars)
	}
	f.sessionTempTables = nil

	// 4. Detach all execution results, sessions, and contexts
	f.rows = nil
	f.columns = nil
	f.values = nil
	f.resultSets = nil
	f.ctx = nil
	f.tx = nil
	f.session = nil
	f.prog = nil
	f.executor = nil
	f.catchStack = f.catchStack[:0]
	f.logs = f.logs[:0]
	f.rowCount = 0
	f.tranCount = 0
	f.txCommitted = false
	f.txFailed = false
	f.skipRowMaps = false
	f.lastIdentity = 0
	f.scopeIdentity = 0
	f.lastError = 0
	f.lastErrorMsg = ""
	f.lastErrorLine = 0
	f.fetchStatus = -1
	f.cursorRows = 0
	f.lastOpenedCursor = ""
	f.evalCtxDirty = true
}

func (e *Executor) releaseFrame(frame *VMFrame) {
	if frame == nil {
		return
	}
	frame.resetForPool()
	e.framePool.Put(frame)
}

// (VMFrame.Execute is implemented in vm_dispatcher.go as a single flattened direct dispatch loop)

func (f *VMFrame) bindWhereVariables(where string) string {
	allVars := f.getStorageVarsMap()
	if where == "" || (len(allVars) == 0 && len(f.tableVars) == 0 && len(f.sessionTempTables) == 0) {
		return where
	}
	res := where
	type varBinding struct {
		name string
		val  string
	}
	seen := make(map[string]bool)
	var bindings []varBinding

	for k, v := range allVars {
		var valStr string
		if v.IsNull {
			valStr = "NULL"
		} else {
			valStr = v.String()
			switch v.Type {
			case storage.TypeVarChar, storage.TypeUUID, storage.TypeDateTime, storage.TypeDate, storage.TypeTime, storage.TypeJSON:
				valStr = "'" + strings.ReplaceAll(v.String(), "'", "''") + "'"
			case storage.TypeBinary:
				valStr = "0x" + hex.EncodeToString([]byte(v.BinVal))
			}
		}

		clean := cleanSymbol(k)
		if clean != "" {
			varName := "@" + clean
			lower := strings.ToLower(varName)
			if !seen[lower] {
				seen[lower] = true
				bindings = append(bindings, varBinding{name: varName, val: valStr})
			}

			dollarName := "$" + clean
			lowerDollar := strings.ToLower(dollarName)
			if !seen[lowerDollar] {
				seen[lowerDollar] = true
				bindings = append(bindings, varBinding{name: dollarName, val: valStr})
			}
		}

		if strings.HasPrefix(k, "$") {
			lowerK := strings.ToLower(k)
			if !seen[lowerK] {
				seen[lowerK] = true
				bindings = append(bindings, varBinding{name: k, val: valStr})
			}
		}
	}

	for tblKey, physName := range f.tableVars {
		lowerK := strings.ToLower(tblKey)
		if !seen[lowerK] {
			seen[lowerK] = true
			bindings = append(bindings, varBinding{name: tblKey, val: physName})
		}
	}

	for tblKey, physName := range f.sessionTempTables {
		lowerK := strings.ToLower(tblKey)
		if !seen[lowerK] {
			seen[lowerK] = true
			bindings = append(bindings, varBinding{name: tblKey, val: physName})
		}
	}

	sort.Slice(bindings, func(i, j int) bool {
		return len(bindings[i].name) > len(bindings[j].name)
	})

	for _, b := range bindings {
		res = replaceVariableBoundaries(res, b.name, b.val)
	}
	return res
}

func isVarBoundaryChar(b byte) bool {
	return sqlutil.IsIdentChar(b) || b == '@' || b == '#' || b == '$'
}

func replaceVariableBoundaries(s, target, replacement string) string {
	n := len(s)
	tLen := len(target)
	if n < tLen {
		return s
	}

	var sb strings.Builder
	inSingleQuote := false
	inDoubleQuote := false
	inBracket := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < n; i++ {
		ch := s[i]

		// Active comments
		if inLineComment {
			sb.WriteByte(ch)
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			sb.WriteByte(ch)
			if ch == '*' && i+1 < n && s[i+1] == '/' {
				sb.WriteByte('/')
				i++
				inBlockComment = false
			}
			continue
		}

		// Active quotes/brackets must be checked before starting comments
		if inSingleQuote {
			sb.WriteByte(ch)
			if ch == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					sb.WriteByte('\'')
					i++
					continue
				}
				inSingleQuote = false
			}
			continue
		}
		if inDoubleQuote {
			sb.WriteByte(ch)
			if ch == '"' {
				if i+1 < n && s[i+1] == '"' {
					sb.WriteByte('"')
					i++
					continue
				}
				inDoubleQuote = false
			}
			continue
		}
		if inBracket {
			sb.WriteByte(ch)
			if ch == ']' {
				inBracket = false
			}
			continue
		}

		// Start comments
		if ch == '-' && i+1 < n && s[i+1] == '-' {
			sb.WriteString("--")
			i++
			inLineComment = true
			continue
		}
		if ch == '/' && i+1 < n && s[i+1] == '*' {
			sb.WriteString("/*")
			i++
			inBlockComment = true
			continue
		}

		// Start quotes/brackets
		if ch == '\'' {
			inSingleQuote = true
			sb.WriteByte(ch)
			continue
		}
		if ch == '"' {
			inDoubleQuote = true
			sb.WriteByte(ch)
			continue
		}
		if ch == '[' {
			inBracket = true
			sb.WriteByte(ch)
			continue
		}

		// Check word boundary matching
		if i+tLen <= n && strings.EqualFold(s[i:i+tLen], target) {
			// Boundary before: start of string or non-ident (including @/#/$ to preserve @@VAR)
			leftOk := (i == 0 || !isVarBoundaryChar(s[i-1]))
			// Boundary after: end of string or non-ident
			rightOk := (i+tLen == n || !sqlutil.IsIdentChar(s[i+tLen]))
			if leftOk && rightOk {
				sb.WriteString(replacement)
				i += tLen - 1
				continue
			}
		}

		sb.WriteByte(ch)
	}

	return sb.String()
}

func (f *VMFrame) hasTransientTableRef(qInfo *planner.QueryInfo) bool {
	if len(f.transientTables) == 0 || qInfo == nil {
		return false
	}
	if _, ok := f.transientTables[strings.ToLower(cleanSymbol(qInfo.TableName))]; ok {
		return true
	}
	for _, j := range qInfo.Joins {
		if j != nil {
			if _, ok := f.transientTables[strings.ToLower(cleanSymbol(j.Table))]; ok {
				return true
			}
		}
	}
	if qInfo.Join != nil {
		if _, ok := f.transientTables[strings.ToLower(cleanSymbol(qInfo.Join.Table))]; ok {
			return true
		}
	}
	return false
}

func (f *VMFrame) tryExecViaQueryExecutor(sql string) ([]map[string]any, []string, [][]any, error) {
	if f.executor == nil {
		return nil, nil, nil, fmt.Errorf("executor not initialized")
	}
	qe := f.executor.getQueryExecutor()
	if qe == nil {
		return nil, nil, nil, fmt.Errorf("query executor not configured")
	}
	qeCtx := f.ctx
	if len(f.transientTables) > 0 {
		qeCtx = WithTransientTables(qeCtx, f.transientTables)
	}
	rows, cols, err := qe(qeCtx, sql, f.tx, f.getStorageVarsMap())
	if err != nil {
		return nil, nil, nil, err
	}
	var vals [][]any
	for _, r := range rows {
		rowVals := make([]any, len(cols))
		for ci, col := range cols {
			rowVals[ci] = r[col]
		}
		vals = append(vals, rowVals)
	}
	return rows, cols, vals, nil
}

func (f *VMFrame) execRelQuery(sql string, queryData *proc.RelQueryData) ([]map[string]any, []string, [][]any, error) {
	if strings.Contains(sql, "@") || strings.Contains(sql, "#") {
		sql = f.bindWhereVariables(sql)
		queryData = nil
	}

	if f.executor != nil {
		if rw := f.executor.getViewRewriter(); rw != nil {
			if rewritten, ok := rw(sql); ok {
				sql = rewritten
				queryData = nil
			}
		}
	}

	isCTE := sqlutil.HasPrefixKeyword(sql, "WITH")
	setQuery, isSetOp := planner.FindTopLevelSetOps(sql)
	hasSetOps := isSetOp && setQuery != nil && len(setQuery.Segments) >= 2

	if isCTE || hasSetOps {
		return f.tryExecViaQueryExecutor(sql)
	}

	p := planner.NewPlanner()
	if f.isPostgres {
		p.Dialect = planner.DialectPostgres
	}
	var qInfo *planner.QueryInfo
	if queryData != nil {
		if cached, ok := queryData.GetCachedQueryInfo().(*planner.QueryInfo); ok && cached != nil {
			qInfo = cached.Clone()
		}
	}
	if qInfo == nil {
		parsed, err := p.ParseSelect(sql)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("planner parse error in OpRelQuery: %w", err)
		}
		if queryData != nil {
			queryData.SetCachedQueryInfo(parsed.Clone())
		}
		qInfo = parsed
	}

	if len(qInfo.CTEs) > 0 {
		return f.tryExecViaQueryExecutor(sql)
	}

	if qInfo.WhereClause != "" {
		qInfo.WhereClause = f.bindWhereVariables(qInfo.WhereClause)
	}

	getTable := f.getTableGetter()
	if getTable == nil {
		return nil, nil, nil, fmt.Errorf("no table getter configured for relational queries")
	}

	if f.hasTransientTableRef(qInfo) {
		return f.tryExecViaQueryExecutor(sql)
	}

	rawLeft := cleanSymbol(qInfo.TableName)
	leftTable := f.resolveTable(rawLeft)
	tableRewritten := false
	if qInfo.TableName != leftTable {
		if qInfo.TableAlias == "" {
			qInfo.TableAlias = rawLeft
		}
		qInfo.TableName = leftTable
		tableRewritten = true
	}
	leftSchema, err := getTable(leftTable)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("table %q not found: %w", leftTable, err)
	}

	// Fast-path Point-Lookup Shortcut: bypass Volcano CBO and iterators for single-row PK lookups
	if f.tx != nil && len(qInfo.Joins) == 0 && qInfo.Join == nil && len(qInfo.GroupByCols) == 0 &&
		!qInfo.HasAggregates && !qInfo.Distinct && len(qInfo.WindowDefs) == 0 && len(qInfo.CTEs) == 0 &&
		qInfo.OrderByClause == "" && leftSchema.HasPrimaryKey() {
		if rows, cols, ok := tryPointLookup(f.tx, qInfo, leftSchema); ok {
			var vals [][]any
			for _, r := range rows {
				rowVals := make([]any, len(cols))
				for ci, col := range cols {
					rowVals[ci] = r[col]
				}
				vals = append(vals, rowVals)
			}
			return rows, cols, vals, nil
		}
	}

	rightSchemas := make(map[string]*storage.TableSchema)
	var joins []*planner.JoinInfo
	if len(qInfo.Joins) > 0 {
		joins = qInfo.Joins
	} else if qInfo.Join != nil {
		joins = []*planner.JoinInfo{qInfo.Join}
	}

	for _, j := range joins {
		rawRight := cleanSymbol(j.Table)
		rightTable := f.resolveTable(rawRight)
		if j.Table != rightTable {
			if j.Alias == "" {
				j.Alias = rawRight
			}
			j.Table = rightTable
			tableRewritten = true
		}
		rSchema, err := getTable(rightTable)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("joined table %q not found: %w", rightTable, err)
		}
		rightSchemas[j.Table] = rSchema
		rightSchemas[rightTable] = rSchema
		if j.Alias != "" {
			rightSchemas[j.Alias] = rSchema
			rightSchemas[cleanSymbol(j.Alias)] = rSchema
		}
	}

	var plan *planner.PlanNode
	// Do not share CachedPlan across logical databases or when table names were rewritten by resolveTable.
	canCachePlan := queryData != nil && qInfo.WhereClause == "" && f.currentDatabase == "" && !tableRewritten
	if canCachePlan {
		if cachedPlan, ok := queryData.GetCachedPlan().(*planner.PlanNode); ok && cachedPlan != nil {
			plan = cachedPlan.Clone()
		}
	}

	if plan == nil {
		plan = p.BuildMultiJoinPlanWithStats(qInfo, leftSchema, nil, rightSchemas, nil)
		if canCachePlan {
			queryData.SetCachedPlan(plan.Clone())
		}
	}

	opts := execution.DefaultExecutorOptions()
	if f.isPostgres || f.arithAbortOff {
		opts.SessionVars = make(map[string]any, 2)
		if f.isPostgres {
			opts.SessionVars["__postgres_compat__"] = true
		}
		if f.arithAbortOff {
			opts.SessionVars["arithabort"] = false
		}
	}
	if f.executor != nil {
		if qe := f.executor.getQueryExecutor(); qe != nil {
			opts.SubqueryExecutor = func(subSQL string) ([]map[string]any, []string, error) {
				rows, cols, err := qe(f.ctx, subSQL, f.tx, f.getStorageVarsMap())
				return rows, cols, err
			}
		}
	}
	exec, err := execution.BuildExecutorWithOptions(plan, f.tx, getTable, opts)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("failed to build volcano executor: %w", err)
	}

	ctx := context.Background()
	if err := exec.Open(ctx); err != nil {
		return nil, nil, nil, fmt.Errorf("volcano execution open error: %w", err)
	}
	defer func() { _ = exec.Close() }()

	skipRowMaps := f.skipRowMaps && (queryData == nil || queryData.IntoVar == "") && !qInfo.Distinct
	var rows []map[string]any
	var values [][]any
	for {
		tuple, err := exec.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, nil, err
		}
		tuple.Materialize()
		vals := make([]any, len(tuple.Values))
		copy(vals, tuple.Values)
		for vi, v := range vals {
			if dec, ok := v.(storage.Decimal); ok {
				vals[vi] = dec.String()
			}
		}
		values = append(values, vals)
		if !skipRowMaps {
			rows = append(rows, tuple.ToMap())
		}
	}

	if qInfo.Distinct {
		rows, values = sqlutil.DeduplicateRowsAndValues(rows, values)
	}

	cols := exec.Schema()
	rows, values = execution.ApplyTopLimit(rows, values, cols, qInfo.LimitCount, qInfo.IsTopPercent, qInfo.IsTopWithTies, qInfo.OrderByClause)
	if len(cols) == 0 && len(rows) > 0 {
		for k := range rows[0] {
			cols = append(cols, k)
		}
		sort.Strings(cols)
	}

	return rows, cols, values, nil
}

func (f *VMFrame) getVar(name string) (storage.Value, bool) {
	if strings.HasPrefix(name, "@@") {
		clean := cleanSymbol(name)
		if strings.EqualFold(name, "@@ROWCOUNT") || strings.EqualFold(clean, "ROWCOUNT") || strings.EqualFold(clean, "@ROWCOUNT") {
			return storage.IntValue(f.rowCount), true
		}
		if strings.EqualFold(name, "@@FETCH_STATUS") || strings.EqualFold(clean, "FETCH_STATUS") || strings.EqualFold(clean, "@FETCH_STATUS") {
			return storage.IntValue(int64(f.fetchStatus)), true
		}
		if strings.EqualFold(name, "@@CURSOR_ROWS") || strings.EqualFold(clean, "CURSOR_ROWS") || strings.EqualFold(clean, "@CURSOR_ROWS") {
			return storage.IntValue(f.cursorRows), true
		}
		if strings.EqualFold(name, "@@TRANCOUNT") || strings.EqualFold(clean, "TRANCOUNT") || strings.EqualFold(clean, "@TRANCOUNT") {
			return storage.IntValue(int64(f.tranCount)), true
		}
		if strings.EqualFold(name, "@@SPID") || strings.EqualFold(clean, "SPID") || strings.EqualFold(clean, "@SPID") {
			return storage.IntValue(50), true
		}
		if strings.EqualFold(name, "@@ERROR") || strings.EqualFold(clean, "ERROR") || strings.EqualFold(clean, "@ERROR") {
			return storage.IntValue(int64(f.lastError)), true
		}
		if strings.EqualFold(name, "@@SERVERNAME") || strings.EqualFold(clean, "SERVERNAME") || strings.EqualFold(clean, "@SERVERNAME") ||
			strings.EqualFold(name, "@@SERVICENAME") || strings.EqualFold(clean, "SERVICENAME") || strings.EqualFold(clean, "@SERVICENAME") {
			return storage.StringValue("MSSQLSERVER"), true
		}
		if strings.EqualFold(name, "@@VERSION") || strings.EqualFold(clean, "VERSION") || strings.EqualFold(clean, "@VERSION") {
			return storage.StringValue("Microsoft SQL Server 2019 (RTM) - 15.0.2000.5 (X64) - LionSQL Engine"), true
		}
		if strings.EqualFold(name, "@@IDENTITY") || strings.EqualFold(clean, "IDENTITY") || strings.EqualFold(clean, "@IDENTITY") {
			if f.lastIdentity > 0 {
				return storage.IntValue(f.lastIdentity), true
			}
			return storage.NullValue(storage.TypeInt), true
		}
		if strings.EqualFold(name, "@@DATEFIRST") || strings.EqualFold(clean, "DATEFIRST") || strings.EqualFold(clean, "@DATEFIRST") {
			return storage.IntValue(7), true
		}
		if strings.EqualFold(name, "@@MAX_PRECISION") || strings.EqualFold(clean, "MAX_PRECISION") || strings.EqualFold(clean, "@MAX_PRECISION") {
			return storage.IntValue(38), true
		}
		if strings.EqualFold(name, "@@DBTS") || strings.EqualFold(clean, "DBTS") || strings.EqualFold(clean, "@DBTS") {
			return storage.BinaryValue(proc.GetCurrentDBTS()), true
		}
	} else if strings.EqualFold(name, "SCOPE_IDENTITY") || strings.EqualFold(name, "SCOPE_IDENTITY()") {
		if f.scopeIdentity > 0 {
			return storage.IntValue(f.scopeIdentity), true
		}
		return storage.NullValue(storage.TypeInt), true
	} else if strings.EqualFold(name, "ERROR_NUMBER()") || strings.EqualFold(name, "ERROR_NUMBER") {
		return storage.IntValue(int64(f.lastError)), true
	}

	clean := cleanSymbol(name)
	if f.prog != nil && f.prog.VarSlots != nil {
		if slot, ok := f.prog.VarSlots[clean]; ok && int(slot) >= 0 && int(slot) < len(f.slots) {
			val := f.slots[slot]
			if !val.IsNull || val.Type != storage.TypeUnknown {
				return val, true
			}
		}
		lower := strings.ToLower(clean)
		if slot, ok := f.prog.VarSlots[lower]; ok && int(slot) >= 0 && int(slot) < len(f.slots) {
			val := f.slots[slot]
			if !val.IsNull || val.Type != storage.TypeUnknown {
				return val, true
			}
		}
	}

	if f.vars != nil {
		if v, ok := f.vars[clean]; ok {
			return v, true
		}
		if v, ok := f.vars[strings.ToLower(clean)]; ok {
			return v, true
		}
	}
	return storage.NullValue(storage.TypeUnknown), false
}

func (f *VMFrame) setVar(name string, val storage.Value) {
	clean := cleanSymbol(name)
	slot := int32(-1)
	if f.prog != nil && f.prog.VarSlots != nil {
		if s, ok := f.prog.VarSlots[clean]; ok {
			slot = s
		} else if s, ok := f.prog.VarSlots[strings.ToLower(clean)]; ok {
			slot = s
		}
	}

	if slot >= 0 && int(slot) < len(f.slots) {
		f.slots[slot] = val
		f.evalCtxDirty = true
		return
	}

	if f.vars == nil {
		f.vars = make(map[string]storage.Value, 8)
	}
	f.vars[clean] = val
	lower := strings.ToLower(clean)
	f.vars[lower] = val
	f.evalCtxDirty = true
}

func (f *VMFrame) fireTriggers(tableName, event string, inserted, deleted []map[string]any) error {
	if isTransientTable(tableName) {
		return nil
	}
	if f.callDepth >= 32 {
		return fmt.Errorf("maximum trigger recursion depth (32) exceeded on table %q", tableName)
	}
	trgs := f.executor.GetTriggers(tableName, event)
	if len(trgs) == 0 {
		return nil
	}

	transients := map[string][]map[string]any{
		"inserted": sanitizeTransientRows(inserted),
		"deleted":  sanitizeTransientRows(deleted),
	}

	affected := len(inserted)
	if len(deleted) > affected {
		affected = len(deleted)
	}
	if f.rowCount > 0 && affected == 0 {
		affected = int(f.rowCount)
	}

	for _, trg := range trgs {
		subFrame := f.executor.newFrame(trg.Program, f.tx)
		subFrame.callDepth = f.callDepth + 1
		subFrame.arithAbortOff = f.arithAbortOff
		subFrame.session = f.session
		subFrame.ctx = f.ctx
		subFrame.currentDatabase = f.currentDatabase
		subFrame.tranCount = f.tranCount
		subFrame.txFailed = f.txFailed
		subFrame.lastIdentity = f.lastIdentity // pass ambient session @@IDENTITY
		subFrame.rowCount = int64(affected)   // [R1-08]: Propagate triggering DML affected rows to trigger scope @@ROWCOUNT
		for k, v := range transients {
			subFrame.transientTables[k] = v
		}
		var logs []string
		var err error
		func() {
			defer f.executor.releaseFrame(subFrame)
			_, err = subFrame.Execute(0)
			f.tx = subFrame.tx
			f.tranCount = subFrame.tranCount
			f.txFailed = subFrame.txFailed
			if subFrame.lastIdentity > 0 {
				f.lastIdentity = subFrame.lastIdentity // @@IDENTITY updated by trigger execution
			}
			// Notice: f.scopeIdentity is strictly NOT updated by triggers (Scope Identity Isolation)
			logs = subFrame.logs
		}()

		if len(logs) > 0 {
			f.logs = append(f.logs, logs...)
		}
		if err != nil {
			return fmt.Errorf("trigger %s error: %w", trg.Name, err)
		}
	}
	return nil
}

// transientTablesForChild returns a copy of transientTables excluding trigger pseudo-tables
// ("inserted", "deleted") so they do not leak into child stored procedures or UDFs.
func (f *VMFrame) transientTablesForChild() map[string][]map[string]any {
	if f.transientTables == nil {
		return nil
	}
	res := make(map[string][]map[string]any, len(f.transientTables))
	for k, v := range f.transientTables {
		if k != "inserted" && k != "deleted" {
			res[k] = v
		}
	}
	return res
}

func sanitizeTransientRows(rows []map[string]any) []map[string]any {
	if len(rows) == 0 {
		return rows
	}
	res := make([]map[string]any, len(rows))
	for i, r := range rows {
		clean := make(map[string]any, len(r))
		for k, v := range r {
			if strings.HasPrefix(k, "_") {
				continue
			}
			clean[k] = v
		}
		res[i] = clean
	}
	return res
}

type transientTablesCtxKey struct{}
type dmlRowsAffectedCtxKey struct{}
type callerUserCtxKey struct{}

// WithCallerUser attaches the authenticated SQL caller identity to ctx so
// QueryExecutor callbacks enforce the caller's RBAC privileges rather than escalating to sa.
func WithCallerUser(ctx context.Context, user string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, callerUserCtxKey{}, user)
}

// CallerUserFromContext retrieves the caller identity attached by WithCallerUser.
func CallerUserFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	u, _ := ctx.Value(callerUserCtxKey{}).(string)
	return u
}

// WithDMLRowsAffectedOut attaches an output pointer so QueryExecutor DML calls can report affected row counts to VDBE.
func WithDMLRowsAffectedOut(ctx context.Context, out *int64) context.Context {
	if out == nil {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, dmlRowsAffectedCtxKey{}, out)
}

// DMLRowsAffectedOutFromContext retrieves the output pointer attached by WithDMLRowsAffectedOut.
func DMLRowsAffectedOutFromContext(ctx context.Context) *int64 {
	if ctx == nil {
		return nil
	}
	out, _ := ctx.Value(dmlRowsAffectedCtxKey{}).(*int64)
	return out
}

func (f *VMFrame) execRawDMLViaQueryExecutor(rawSQL string) (int64, bool, error) {
	if rawSQL == "" || f.executor == nil {
		return 0, false, nil
	}
	qe := f.executor.getQueryExecutor()
	if qe == nil {
		return 0, false, nil
	}
	var affected int64
	qeCtx := WithTransientTables(f.ctx, f.transientTables)
	qeCtx = WithDMLRowsAffectedOut(qeCtx, &affected)
	_, _, err := qe(qeCtx, rawSQL, f.tx, f.getStorageVarsMap())
	return affected, true, err
}
type tableResolverCtxKey struct{}

// WithTableResolver attaches a logical-database table name resolver to ctx for VDBE VM execution.
func WithTableResolver(ctx context.Context, resolver func(string) string) context.Context {
	if resolver == nil {
		return ctx
	}
	return context.WithValue(ctx, tableResolverCtxKey{}, resolver)
}

// TableResolverFromContext retrieves the logical-database table name resolver from ctx, if any.
func TableResolverFromContext(ctx context.Context) func(string) string {
	if ctx == nil {
		return nil
	}
	fn, _ := ctx.Value(tableResolverCtxKey{}).(func(string) string)
	return fn
}

// WithTransientTables attaches trigger/VM transient tables to a context for QueryExecutor calls.
func WithTransientTables(ctx context.Context, tables map[string][]map[string]any) context.Context {
	if len(tables) == 0 {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, transientTablesCtxKey{}, tables)
}

// TransientTablesFromContext retrieves transient tables attached by WithTransientTables.
func TransientTablesFromContext(ctx context.Context) map[string][]map[string]any {
	if ctx == nil {
		return nil
	}
	t, _ := ctx.Value(transientTablesCtxKey{}).(map[string][]map[string]any)
	return t
}

func (f *VMFrame) execInsertSelect(data *proc.DMLData) (int64, error) {
	if data.Select == nil {
		return 0, nil
	}
	if f.executor == nil {
		return 0, fmt.Errorf("executor not initialized")
	}
	qe := f.executor.getQueryExecutor()
	if qe == nil {
		return 0, fmt.Errorf("query executor not configured for INSERT INTO ... SELECT in VM")
	}

	selectSQL := data.Select.String()
	if len(f.tableVars) > 0 || len(f.sessionTempTables) > 0 {
		for varName, physTable := range f.tableVars {
			if strings.HasPrefix(varName, "#") {
				selectSQL = sqlutil.SubstituteParamOutsideQuotes(selectSQL, varName, "["+physTable+"]")
			} else {
				selectSQL = sqlutil.SubstituteParamOutsideQuotes(selectSQL, "@"+strings.TrimPrefix(varName, "@"), "["+physTable+"]")
			}
		}
		for varName, physTable := range f.sessionTempTables {
			if _, overridden := f.tableVars[strings.ToLower(varName)]; !overridden {
				if strings.HasPrefix(varName, "#") {
					selectSQL = sqlutil.SubstituteParamOutsideQuotes(selectSQL, varName, "["+physTable+"]")
				} else {
					selectSQL = sqlutil.SubstituteParamOutsideQuotes(selectSQL, "#"+varName, "["+physTable+"]")
				}
			}
		}
	}
	qeCtx := WithTransientTables(f.ctx, f.transientTables)
	rows, cols, err := qe(qeCtx, selectSQL, f.tx, f.getStorageVarsMap())
	if err != nil {
		return 0, fmt.Errorf("INSERT INTO ... SELECT query execution failed: %w", err)
	}

	if len(rows) == 0 {
		return 0, nil
	}

	targetTable := f.resolveTable(data.Table)
	tableSchema, err := f.getTableSchema(targetTable)
	if err != nil {
		return 0, fmt.Errorf("table %q not found: %w", data.Table, err)
	}

	var identityCol *storage.Column
	for idx := range tableSchema.Columns {
		if tableSchema.Columns[idx].Identity {
			identityCol = &tableSchema.Columns[idx]
			break
		}
	}

	targetCols := data.Columns
	hasIdentityInTarget := false
	if len(targetCols) == 0 {
		for _, c := range tableSchema.Columns {
			if !c.Identity {
				targetCols = append(targetCols, c.Name)
			}
		}
	} else if identityCol != nil {
		for _, c := range targetCols {
			if strings.EqualFold(c, identityCol.Name) {
				hasIdentityInTarget = true
				break
			}
		}
	}

	if len(cols) != len(targetCols) {
		return 0, storage.ClassErrorf(storage.ErrSemanticError, "column count mismatch: target table %q expects %d columns, but SELECT produced %d columns", data.Table, len(targetCols), len(cols))
	}

	var nextAllocID int64 = 0
	if identityCol != nil && !hasIdentityInTarget && len(rows) > 0 {
		count := int64(len(rows))
		seed := identityCol.GetIdentitySeed()
		step := identityCol.GetIdentityIncrement()
		if f.executor != nil {
			nextAllocID = f.executor.AllocIdentityWithStep(tableSchema.Name, count, seed, step, func() (int64, bool) {
				var maxID int64 = 0
				hasRows := false
				if cur, err := f.tx.Scan(data.Table); err == nil {
					for cur.Next() {
						if r, err := cur.Record(); err == nil {
							if v, ok := r.Get(identityCol.Name); ok && v.Type == storage.TypeInt && !v.IsNull {
								if !hasRows || v.IVal > maxID {
									maxID = v.IVal
								}
								hasRows = true
							}
						}
					}
					if cErr := cur.Err(); cErr != nil {
						// Fail-closed visibility on cursor iteration error ([RULE:ExplicitError])
						maxID = 0
						hasRows = false
					}
					_ = cur.Close()
				}
				return maxID, hasRows
			})
		}
	}

	hasTriggers := f.executor != nil && f.executor.HasTriggers(targetTable, "INSERT")
	var newRows []map[string]any
	var insertedPKs []storage.Value
	if hasTriggers {
		newRows = make([]map[string]any, 0, len(rows))
	}

	insertedCount := int64(0)
	for _, row := range rows {
		rec := make(storage.Record, len(targetCols))
		rowMap := make(map[string]any, len(targetCols))

		for i, targetCol := range targetCols {
			srcCol := cols[i]
			val := row[srcCol]
			stVal := toStorageValue(val)
			if colSchema, _, ok := tableSchema.FindColumn(targetCol); ok {
				targetCol = colSchema.Name
				if colSchema.Type != stVal.Type {
					stVal = proc.ParseLiteralDefault(stVal.String(), colSchema.Type)
				}
			}
			rec.Set(targetCol, stVal)
			if hasTriggers {
				rowMap[targetCol] = valToAny(stVal)
			}
		}

		// Apply default values for missing columns
		for _, col := range tableSchema.Columns {
			if _, exists := rec[col.Name]; !exists && col.Default != "" {
				rec[col.Name] = proc.ParseLiteralDefault(col.Default, col.Type)
			}
		}

		if identityCol != nil && !hasIdentityInTarget && nextAllocID != 0 {
			curID := nextAllocID
			step := identityCol.GetIdentityIncrement()
			nextAllocID += step
			rec.Set(identityCol.Name, storage.IntValue(curID))
			if hasTriggers {
				rowMap[identityCol.Name] = curID
			}
			f.lastIdentity = curID
			f.scopeIdentity = curID
			if f.vars != nil {
				f.vars["identity"] = storage.IntValue(curID)
				f.vars["scope_identity"] = storage.IntValue(curID)
			}
		}

		if tableSchema.HasCheckConstraints() {
			if err := proc.ValidateRecordChecks(tableSchema, rec); err != nil {
				return insertedCount, err
			}
		}

		if err := f.tx.Insert(targetTable, rec); err != nil {
			return insertedCount, fmt.Errorf("insert error into %s: %w", data.Table, err)
		}
		insertedCount++
		if len(data.OutputCols) > 0 {
			if err := f.routeOutputRow(data, nil, rec, nil, tableSchema); err != nil {
				return insertedCount, err
			}
		}
		if hasTriggers {
			if pkCol, err := tableSchema.PrimaryKeyColumn(); err == nil && pkCol != nil {
				if pkVal, ok := rec.Get(pkCol.Name); ok {
					insertedPKs = append(insertedPKs, pkVal)
				}
			}
			newRows = append(newRows, rowMap)
		}
	}

	if hasTriggers && len(newRows) > 0 {
		if err := f.fireTriggers(data.Table, "INSERT", newRows, nil); err != nil {
			if f.tx != nil {
				for _, pk := range insertedPKs {
					_ = f.tx.Delete(targetTable, pk)
				}
			}
			return 0, storage.ClassErrorf(storage.ErrTriggerError, "trigger error on %s: %w", data.Table, err)
		}
	}

	return insertedCount, nil
}

func (f *VMFrame) execInsertExec(data *proc.DMLData) (int64, error) {
	if data.Exec == nil {
		return 0, nil
	}
	if f.callDepth >= 64 {
		return 0, fmt.Errorf("maximum stored procedure call depth (64) exceeded (possible infinite recursion)")
	}
	if f.executor == nil {
		return 0, fmt.Errorf("executor not initialized")
	}

	execStmt := data.Exec
	procName := execStmt.ProcName

	var rows []map[string]any
	var cols []string

	if strings.EqualFold(procName, "sp_executesql") {
		// Evaluate arguments in current frame
		var argVals []storage.Value
		for _, a := range execStmt.Args {
			val, _ := proc.EvalRowExpr(a, f.buildRowEvalMap(nil), nil)
			argVals = append(argVals, toStorageValue(val))
		}
		if len(argVals) == 0 {
			return 0, fmt.Errorf("sp_executesql requires at least 1 parameter (@stmt)")
		}
		sqlStr := argVals[0].String()
		if argVals[0].Type == storage.TypeVarChar {
			sqlStr = argVals[0].SVal
		}
		sqlStr = strings.TrimSpace(sqlStr)
		if sqlStr != "" {
			prog, err := f.executor.Cache().GetOrCompile(sqlStr)
			if err != nil {
				prog, err = proc.Compile(sqlStr)
				if err != nil {
					return 0, fmt.Errorf("sp_executesql compile error: %w", err)
				}
			}
			paramMap := make(map[string]any)
			if len(argVals) > 2 {
				for i, val := range argVals[2:] {
					pVal := valToAny(val)
					pIdx := i + 1
					paramMap[fmt.Sprintf("p%d", pIdx)] = pVal
					paramMap[fmt.Sprintf("@p%d", pIdx)] = pVal
				}
			}
			res, err := f.executor.executeInTxChild(f.childCtx(), prog, paramMap, f.tx, f.session, f.transientTablesForChild(), f.callDepth+1)
			if err != nil {
				return 0, err
			}
			if res != nil {
				if len(res.Logs) > 0 {
					f.logs = append(f.logs, res.Logs...)
				}
				rows = res.Rows
				cols = res.Columns
			}
		}
	} else if strings.EqualFold(procName, "sp_prepare") {
		if len(execStmt.Args) >= 3 {
			paramDefVal, _ := proc.EvalRowExpr(execStmt.Args[1], f.buildRowEvalMap(nil), nil)
			batchVal, _ := proc.EvalRowExpr(execStmt.Args[2], f.buildRowEvalMap(nil), nil)
			paramDefStr := fmt.Sprintf("%v", paramDefVal)
			batchStr := fmt.Sprintf("%v", batchVal)

			prog, err := f.executor.Cache().GetOrCompile(batchStr)
			if err != nil {
				var compileErr error
				prog, compileErr = proc.Compile(batchStr)
				if compileErr != nil {
					var featErr *proc.FeatureNotSupportedError
					if !errors.As(compileErr, &featErr) {
						return 0, fmt.Errorf("sp_prepare compile failed: %w", compileErr)
					}
					prog = nil
				}
			}
			paramNames := parseSpParamNames(paramDefStr)
			handle := f.executor.allocPrepHandle()
			handleStr := strconv.FormatInt(handle, 10)
			if err := f.executor.trySavePreparedStmt(handleStr, prog, paramNames); err != nil {
				return 0, err
			}

			if varExpr, ok := execStmt.Args[0].(*proc.VariableExpr); ok {
				f.setVar(varExpr.Name, storage.IntValue(handle))
			}
		}
		return 0, nil
	} else if strings.EqualFold(procName, "sp_execute") {
		if len(execStmt.Args) >= 1 {
			handleVal, _ := proc.EvalRowExpr(execStmt.Args[0], f.buildRowEvalMap(nil), nil)
			handleStr := fmt.Sprintf("%v", handleVal)
			prog, paramNames := f.executor.getPreparedStmt(handleStr)
			if prog != nil {
				paramMap := make(map[string]any)
				for i, arg := range execStmt.Args[1:] {
					vAny, _ := proc.EvalRowExpr(arg, f.buildRowEvalMap(nil), nil)
					if i < len(paramNames) {
						paramMap[paramNames[i]] = vAny
						paramMap[strings.TrimPrefix(paramNames[i], "@")] = vAny
					}
					paramMap[fmt.Sprintf("p%d", i+1)] = vAny
					paramMap[fmt.Sprintf("@p%d", i+1)] = vAny
				}
				res, err := f.executor.executeInTxChild(f.childCtx(), prog, paramMap, f.tx, f.session, f.transientTablesForChild(), f.callDepth+1)
				if err != nil {
					return 0, err
				}
				if res != nil {
					if len(res.Logs) > 0 {
						f.logs = append(f.logs, res.Logs...)
					}
					rows = res.Rows
					cols = res.Columns
				}
			}
		}
	} else if strings.EqualFold(procName, "sp_unprepare") {
		if len(execStmt.Args) >= 1 {
			handleVal, _ := proc.EvalRowExpr(execStmt.Args[0], f.buildRowEvalMap(nil), nil)
			handleStr := fmt.Sprintf("%v", handleVal)
			f.executor.deletePreparedStmt(handleStr)
		}
		return 0, nil
	} else {
		prog, found := f.executor.Cache().GetByName(procName)
		if !found {
			if pg := f.executor.getProcedureGetter(); pg != nil {
				if p, err := pg(procName); err == nil && p != nil {
					prog = p
					found = true
					f.executor.Cache().PutByName(procName, prog)
				}
			}
		}
		if !found {
			return 0, fmt.Errorf("procedure %s not found", procName)
		}

		params := make(map[string]any)
		for i, p := range prog.Params {
			if i < len(execStmt.Args) {
				vAny, _ := proc.EvalRowExpr(execStmt.Args[i], f.buildRowEvalMap(nil), nil)
				params[p.Name] = vAny
			}
		}

		subFrame := f.executor.newFrame(prog, f.tx)
		subFrame.callDepth = f.callDepth + 1
		subFrame.arithAbortOff = f.arithAbortOff
		subFrame.session = f.session
		subFrame.ctx = f.ctx
		subFrame.currentDatabase = f.currentDatabase
		subFrame.tranCount = f.tranCount
		subFrame.txFailed = f.txFailed
		if childTransients := f.transientTablesForChild(); childTransients != nil {
			for k, v := range childTransients {
				subFrame.transientTables[k] = v
			}
		}
		subFrame.bindParams(params)
		_, err := subFrame.Execute(0)
		f.tx = subFrame.tx
		f.tranCount = subFrame.tranCount
		f.txFailed = subFrame.txFailed
		if err != nil {
			f.executor.releaseFrame(subFrame)
			return 0, err
		}
		rows = subFrame.rows
		cols = subFrame.columns
		if len(subFrame.logs) > 0 {
			f.logs = append(f.logs, subFrame.logs...)
		}
		f.executor.releaseFrame(subFrame)
	}

	if len(rows) == 0 {
		return 0, nil
	}

	targetTable := f.resolveTable(data.Table)
	tableSchema, err := f.getTableSchema(targetTable)
	if err != nil {
		return 0, fmt.Errorf("table %q not found: %w", data.Table, err)
	}

	var identityCol *storage.Column
	for idx := range tableSchema.Columns {
		if tableSchema.Columns[idx].Identity {
			identityCol = &tableSchema.Columns[idx]
			break
		}
	}

	targetCols := data.Columns
	hasIdentityInTarget := false
	if len(targetCols) == 0 {
		for _, c := range tableSchema.Columns {
			if !c.Identity {
				targetCols = append(targetCols, c.Name)
			}
		}
	} else if identityCol != nil {
		for _, c := range targetCols {
			if strings.EqualFold(c, identityCol.Name) {
				hasIdentityInTarget = true
				break
			}
		}
	}

	if len(cols) != len(targetCols) {
		return 0, storage.ClassErrorf(storage.ErrSemanticError, "column count mismatch: target table %q expects %d columns, but EXEC produced %d columns", data.Table, len(targetCols), len(cols))
	}

	var nextAllocID int64 = 0
	if identityCol != nil && !hasIdentityInTarget && len(rows) > 0 {
		count := int64(len(rows))
		seed := identityCol.GetIdentitySeed()
		step := identityCol.GetIdentityIncrement()
		if f.executor != nil {
			nextAllocID = f.executor.AllocIdentityWithStep(tableSchema.Name, count, seed, step, func() (int64, bool) {
				var maxID int64 = 0
				hasRows := false
				if cur, err := f.tx.Scan(data.Table); err == nil {
					for cur.Next() {
						if r, err := cur.Record(); err == nil {
							if v, ok := r.Get(identityCol.Name); ok && v.Type == storage.TypeInt && !v.IsNull {
								if !hasRows || v.IVal > maxID {
									maxID = v.IVal
								}
								hasRows = true
							}
						}
					}
					if cErr := cur.Err(); cErr != nil {
						// Fail-closed visibility on cursor iteration error ([RULE:ExplicitError])
						maxID = 0
						hasRows = false
					}
					_ = cur.Close()
				}
				return maxID, hasRows
			})
		}
	}

	hasTriggers := f.executor != nil && f.executor.HasTriggers(targetTable, "INSERT")
	var newRows []map[string]any
	var insertedPKs []storage.Value
	if hasTriggers {
		newRows = make([]map[string]any, 0, len(rows))
	}

	insertedCount := int64(0)
	for _, row := range rows {
		rec := make(storage.Record, len(targetCols))
		rowMap := make(map[string]any, len(targetCols))

		for i, targetCol := range targetCols {
			srcCol := cols[i]
			val := row[srcCol]
			stVal := toStorageValue(val)
			if colSchema, _, ok := tableSchema.FindColumn(targetCol); ok {
				targetCol = colSchema.Name
				if colSchema.Type != stVal.Type {
					stVal = proc.ParseLiteralDefault(stVal.String(), colSchema.Type)
				}
			}
			rec.Set(targetCol, stVal)
			if hasTriggers {
				rowMap[targetCol] = valToAny(stVal)
			}
		}

		// Apply default values for missing columns
		for _, col := range tableSchema.Columns {
			if _, exists := rec[col.Name]; !exists && col.Default != "" {
				rec[col.Name] = proc.ParseLiteralDefault(col.Default, col.Type)
			}
		}

		if identityCol != nil && !hasIdentityInTarget && nextAllocID != 0 {
			curID := nextAllocID
			step := identityCol.GetIdentityIncrement()
			nextAllocID += step
			rec.Set(identityCol.Name, storage.IntValue(curID))
			if hasTriggers {
				rowMap[identityCol.Name] = curID
			}
			f.lastIdentity = curID
			f.scopeIdentity = curID
			if f.vars != nil {
				f.vars["identity"] = storage.IntValue(curID)
				f.vars["scope_identity"] = storage.IntValue(curID)
			}
		}

		if tableSchema.HasCheckConstraints() {
			if err := proc.ValidateRecordChecks(tableSchema, rec); err != nil {
				return insertedCount, err
			}
		}

		if err := f.tx.Insert(targetTable, rec); err != nil {
			return insertedCount, fmt.Errorf("insert error into %s: %w", data.Table, err)
		}
		insertedCount++
		if len(data.OutputCols) > 0 {
			if err := f.routeOutputRow(data, nil, rec, nil, tableSchema); err != nil {
				return insertedCount, err
			}
		}
		if hasTriggers {
			if pkCol, err := tableSchema.PrimaryKeyColumn(); err == nil && pkCol != nil {
				if pkVal, ok := rec.Get(pkCol.Name); ok {
					insertedPKs = append(insertedPKs, pkVal)
				}
			}
			newRows = append(newRows, rowMap)
		}
	}

	if hasTriggers && len(newRows) > 0 {
		if err := f.fireTriggers(data.Table, "INSERT", newRows, nil); err != nil {
			if f.tx != nil {
				for _, pk := range insertedPKs {
					_ = f.tx.Delete(targetTable, pk)
				}
			}
			return 0, storage.ClassErrorf(storage.ErrTriggerError, "trigger error on %s: %w", data.Table, err)
		}
	}

	return insertedCount, nil
}

func (f *VMFrame) validateExprCols(e proc.Expr, schema *storage.TableSchema) error {
	if e == nil || schema == nil {
		return nil
	}
	switch node := e.(type) {
	case *proc.ColumnRefExpr:
		cName := strings.Trim(node.Name, "[]\"'`")
		if dotIdx := strings.Index(cName, "."); dotIdx != -1 {
			cName = cName[dotIdx+1:]
		}
		cName = strings.Trim(cName, "[]\"'`")
		if _, _, ok := schema.FindColumn(cName); !ok {
			if !proc.IsBuiltinFunction(node.Name) && !strings.HasPrefix(node.Name, "@") {
				return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist", node.Name)
			}
		}
	case *proc.BinaryExpr:
		if err := f.validateExprCols(node.Left, schema); err != nil {
			return err
		}
		return f.validateExprCols(node.Right, schema)
	case *proc.UnaryExpr:
		return f.validateExprCols(node.Expr, schema)
	case *proc.FunctionCallExpr:
		fnUpper := strings.ToUpper(node.Name)
		isDatePartFn := fnUpper == "DATEPART" || fnUpper == "DATE_PART" || fnUpper == "DATENAME" ||
			fnUpper == "DATEADD" || fnUpper == "DATEDIFF" || fnUpper == "DATEDIFF_BIG" ||
			fnUpper == "DATE_BUCKET" || fnUpper == "DATEBUCKET" || fnUpper == "DATETRUNC" || fnUpper == "DATE_TRUNC" ||
			fnUpper == "EXTRACT"
		for idx, arg := range node.Args {
			if idx == 0 && isDatePartFn {
				if colRef, ok := arg.(*proc.ColumnRefExpr); ok && proc.IsDatePart(colRef.Name) {
					continue
				}
			}
			if err := f.validateExprCols(arg, schema); err != nil {
				return err
			}
		}
	case *proc.CastExpr:
		return f.validateExprCols(node.Expr, schema)
	case *proc.CaseExpr:
		if node.Operand != nil {
			if err := f.validateExprCols(node.Operand, schema); err != nil {
				return err
			}
		}
		for _, w := range node.Whens {
			if err := f.validateExprCols(w.Condition, schema); err != nil {
				return err
			}
			if err := f.validateExprCols(w.Result, schema); err != nil {
				return err
			}
		}
		if node.Else != nil {
			if err := f.validateExprCols(node.Else, schema); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f *VMFrame) evalFastLeafValue(expr proc.Expr) (storage.Value, bool) {
	switch e := expr.(type) {
	case *proc.VariableExpr:
		return f.getVar(e.Name)
	case *proc.LiteralExpr:
		return e.Val, true
	default:
		return storage.Value{}, false
	}
}

func stripQualColName(col string) string {
	if _, ident, ok := proc.ParseQualifiedIdent(col); ok {
		return ident
	}
	return col
}

func (f *VMFrame) execUpdateWhere(data *proc.DMLData) (int64, error) {
	if affected, ok, err := f.execRawDMLViaQueryExecutor(data.RawSQL); ok {
		return affected, err
	}
	targetTable := f.resolveTable(data.Table)
	tableSchema, schemaErr := f.getTableSchema(targetTable)
	hasTriggers := f.executor != nil && f.executor.HasTriggers(targetTable, "UPDATE")
	if schemaErr == nil && tableSchema != nil {
		for _, a := range data.Assignments {
			if _, _, ok := tableSchema.FindColumn(stripQualColName(a.Column)); !ok {
				return 0, storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist in table %q", a.Column, targetTable)
			}
			if err := f.validateExprCols(a.Value, tableSchema); err != nil {
				return 0, err
			}
		}
	}

	var pkValExpr proc.Expr
	if colName, valExpr, ok := extractSimpleEq(data.WhereExpr); ok && f.isPKCol(targetTable, colName) {
		pkValExpr = valExpr
	} else if data.WhereExpr != nil {
		eqs := extractAllEqConditions(data.WhereExpr)
		for col, expr := range eqs {
			if f.isPKCol(targetTable, col) {
				pkValExpr = expr
				break
			}
		}
	}

	if pkValExpr != nil {
		var pkVal storage.Value
		if fastPK, ok := f.evalFastLeafValue(pkValExpr); ok {
			pkVal = fastPK
		} else {
			evalCtx := f.buildRowEvalMap(nil)
			pkAny, _ := proc.EvalRowExpr(pkValExpr, evalCtx, nil)
			pkVal = toStorageValue(pkAny)
		}
		pkVal = f.normalizePKVal(targetTable, pkVal)
		oldRec, err := f.tx.Get(targetTable, pkVal)
		if err != nil {
			if errors.Is(err, storage.ErrKeyNotFound) {
				return 0, nil
			}
			return 0, err
		}
		if oldRec != nil {
			oldRowMap := recordToMap(oldRec)
			rowCtx := f.buildRowEvalMap(oldRowMap)
			if data.WhereExpr != nil && !proc.EvalBoolExpr(data.WhereExpr, rowCtx, nil) {
				return 0, nil
			}
			recUpdates := make(storage.Record, len(data.Assignments))
			var newRowMap map[string]any
			if hasTriggers {
				newRowMap = make(map[string]any, len(oldRowMap))
				for k, v := range oldRowMap {
					newRowMap[k] = v
				}
			}
			for _, a := range data.Assignments {
				vAny, err := proc.EvalUpdateRowExpr(a.Value, rowCtx, nil)
				if err != nil {
					return 0, err
				}
				stVal := toStorageValue(vAny)
				colName := stripQualColName(a.Column)
				if tableSchema != nil {
					if colSchema, _, ok := tableSchema.FindColumn(colName); ok {
						colName = colSchema.Name
						if colSchema.Type == storage.TypeBinary && stVal.Type == storage.TypeVarChar {
							stVal = storage.BinaryValueFromString(stVal.SVal)
						}
					}
				} else {
					for k := range oldRowMap {
						if sqlutil.EqualFoldIdent(k, colName) {
							colName = k
							break
						}
					}
				}
				recUpdates.Set(colName, stVal)
				if newRowMap != nil {
					newRowMap[colName] = valToAny(stVal)
				}
			}
			if tableSchema != nil && tableSchema.HasCheckConstraints() {
				merged := make(storage.Record, len(oldRec)+len(recUpdates))
				for k, v := range oldRec {
					merged[k] = v
				}
				for k, v := range recUpdates {
					merged[k] = v
				}
				if err := proc.ValidateRecordChecks(tableSchema, merged); err != nil {
					return 0, err
				}
			}
			f.recordWriteTarget(targetTable, pkVal)
			if err := f.tx.Update(targetTable, pkVal, recUpdates); err != nil {
				return 0, fmt.Errorf("update error on %s: %w", targetTable, err)
			}
			if len(data.OutputCols) > 0 {
				newRec := make(storage.Record, len(oldRec)+len(recUpdates))
				for k, v := range oldRec {
					newRec[k] = v
				}
				for k, v := range recUpdates {
					newRec[k] = v
				}
				if err := f.routeOutputRow(data, oldRec, newRec, nil, tableSchema); err != nil {
					return 0, err
				}
			}
			if hasTriggers {
				if err := f.fireTriggers(targetTable, "UPDATE", []map[string]any{newRowMap}, []map[string]any{oldRowMap}); err != nil {
					return 0, storage.ClassErrorf(storage.ErrTriggerError, "trigger error on %s: %w", targetTable, err)
				}
			}
			return 1, nil
		}
		return 0, nil
	}

	var cursor storage.Cursor
	var err error

	if idxName, lowVal, highVal, ok := f.findMatchingIndex(targetTable, data.WhereExpr); ok {
		cursor, err = f.tx.IndexScan(targetTable, idxName, lowVal, highVal)
	}

	if cursor == nil || err != nil {
		cursor, err = f.tx.Scan(targetTable)
		if err != nil {
			return 0, fmt.Errorf("updateWhere scan error on %s: %w", targetTable, err)
		}
	}
	defer func() { _ = cursor.Close() }()

	tableSchema, _ = f.getTableSchema(targetTable)
	hasTriggers = f.executor != nil && f.executor.HasTriggers(targetTable, "UPDATE")

	type updateItem struct {
		pk      storage.Value
		updates storage.Record
		orig    storage.Record
		oldRow  map[string]any
		newRow  map[string]any
	}
	var toUpdate []updateItem

	// P-2 Optimization: Lazy decoding & selective filter for RawTupleCursor
	fastChecks := f.extractFastEqConditions(tableSchema, data.WhereExpr)
	rawCur, hasRaw := cursor.(storage.RawTupleCursor)

	f.syncEvalCtx()
	var scratchCtx map[string]any
	var checkMerged storage.Record

	for cursor.Next() {
		if hasRaw && canSkipRawTuple(rawCur, tableSchema, fastChecks) {
			continue
		}

		rec, err := cursor.Record()
		if err != nil {
			return 0, fmt.Errorf("failed to read record during UPDATE scan: %w", err)
		}

		var rowContext map[string]any
		if data.WhereExpr != nil {
			scratchCtx = f.fillRowEvalMapFromRecord(scratchCtx, rec)
			rowContext = scratchCtx
			if !proc.EvalBoolExpr(data.WhereExpr, rowContext, nil) {
				continue
			}
		}

		var pkVal storage.Value
		var hasPk bool
		if tableSchema != nil {
			pkVal, hasPk = tableSchema.ResolveRecordPK(rec)
		}
		if !hasPk {
			if v, ok := rec.Get("id"); ok {
				pkVal = v
				hasPk = true
			} else if v, ok := rec.Get(storage.SyntheticPKRowIDName); ok {
				pkVal = v
				hasPk = true
			}
		}

		if rowContext == nil {
			scratchCtx = f.fillRowEvalMapFromRecord(scratchCtx, rec)
			rowContext = scratchCtx
		}

		var rowMap map[string]any
		var newRowMap map[string]any
		if hasTriggers {
			rowMap = recordToMap(rec)
			newRowMap = make(map[string]any, len(rowMap))
			for k, v := range rowMap {
				newRowMap[k] = v
			}
		}

		recUpdates := make(storage.Record, len(data.Assignments))

		for _, assign := range data.Assignments {
			val, err := proc.EvalUpdateRowExpr(assign.Value, rowContext, nil)
			if err != nil {
				return 0, err
			}
			stVal := toStorageValue(val)
			colName := stripQualColName(assign.Column)
			if tableSchema != nil {
				if colSchema, _, ok := tableSchema.FindColumn(colName); ok {
					colName = colSchema.Name
					if colSchema.Type == storage.TypeBinary && stVal.Type == storage.TypeVarChar {
						stVal = storage.BinaryValueFromString(stVal.SVal)
					}
				}
			} else {
				for k := range rec {
					if sqlutil.EqualFoldIdent(k, colName) {
						colName = k
						break
					}
				}
			}
			recUpdates.Set(colName, stVal)
			if hasTriggers {
				newRowMap[colName] = valToAny(stVal)
			}
		}

		if hasPk {
			if tableSchema != nil && tableSchema.HasCheckConstraints() {
				if checkMerged == nil {
					checkMerged = make(storage.Record, len(rec)+len(recUpdates))
				} else {
					clear(checkMerged)
				}
				for k, v := range rec {
					checkMerged[k] = v
				}
				for k, v := range recUpdates {
					checkMerged[k] = v
				}
				if err := proc.ValidateRecordChecks(tableSchema, checkMerged); err != nil {
					return 0, err
				}
			}
			item := updateItem{
				pk:      pkVal,
				updates: recUpdates,
				orig:    rec.Clone(),
			}
			if hasTriggers {
				item.oldRow = rowMap
				item.newRow = newRowMap
			}
			toUpdate = append(toUpdate, item)
		}
	}
	if err := cursor.Err(); err != nil {
		return 0, fmt.Errorf("failed during UPDATE scan on %s: %w", targetTable, err)
	}

	updatedCount := int64(0)
	var oldRows []map[string]any
	var newRows []map[string]any
	if hasTriggers {
		oldRows = make([]map[string]any, 0, len(toUpdate))
		newRows = make([]map[string]any, 0, len(toUpdate))
	}
	rollbackUpdatedRows := func(upto int) {
		for j := upto - 1; j >= 0; j-- {
			if toUpdate[j].orig != nil {
				_ = f.tx.Update(targetTable, toUpdate[j].pk, toUpdate[j].orig)
			}
		}
	}
	for i, item := range toUpdate {
		f.recordWriteTarget(targetTable, item.pk)
		if err := f.tx.Update(targetTable, item.pk, item.updates); err != nil {
			if errors.Is(err, storage.ErrKeyNotFound) {
				continue
			}
			rollbackUpdatedRows(i)
			return 0, fmt.Errorf("update error on %s: %w", targetTable, err)
		}
		updatedCount++
		if len(data.OutputCols) > 0 {
			newRec := make(storage.Record, len(item.orig)+len(item.updates))
			for k, v := range item.orig {
				newRec[k] = v
			}
			for k, v := range item.updates {
				newRec[k] = v
			}
			if err := f.routeOutputRow(data, item.orig, newRec, nil, tableSchema); err != nil {
				rollbackUpdatedRows(i + 1)
				return 0, err
			}
		}
		if hasTriggers {
			oldRows = append(oldRows, item.oldRow)
			newRows = append(newRows, item.newRow)
		}
	}

	if hasTriggers && updatedCount > 0 {
		if err := f.fireTriggers(targetTable, "UPDATE", newRows, oldRows); err != nil {
			rollbackUpdatedRows(len(toUpdate))
			return 0, storage.ClassErrorf(storage.ErrTriggerError, "trigger error on %s: %w", targetTable, err)
		}
	}
	return updatedCount, nil
}

func (f *VMFrame) execDeleteWhere(data *proc.DMLData) (int64, error) {
	if affected, ok, err := f.execRawDMLViaQueryExecutor(data.RawSQL); ok {
		return affected, err
	}
	targetTable := f.resolveTable(data.Table)
	if colName, valExpr, ok := extractSimpleEq(data.WhereExpr); ok && f.isPKCol(targetTable, colName) {
		evalCtx := f.buildRowEvalMap(nil)
		pkAny, _ := proc.EvalRowExpr(valExpr, evalCtx, nil)
		pkVal := f.normalizePKVal(targetTable, toStorageValue(pkAny))
		oldRec, err := f.tx.Get(targetTable, pkVal)
		if err != nil {
			if errors.Is(err, storage.ErrKeyNotFound) {
				return 0, nil
			}
			return 0, err
		}
		if oldRec != nil {
			if err := f.tx.Delete(targetTable, pkVal); err != nil {
				return 0, fmt.Errorf("delete error on %s: %w", targetTable, err)
			}
			if len(data.OutputCols) > 0 {
				tableSchema, _ := f.getTableSchema(targetTable)
				if err := f.routeOutputRow(data, oldRec, nil, nil, tableSchema); err != nil {
					return 0, err
				}
			}
			if err := f.fireTriggers(targetTable, "DELETE", nil, []map[string]any{recordToMap(oldRec)}); err != nil {
				return 0, storage.ClassErrorf(storage.ErrTriggerError, "trigger error on %s: %w", targetTable, err)
			}
			return 1, nil
		}
		return 0, nil
	}

	var cursor storage.Cursor
	var err error

	if idxName, lowVal, highVal, ok := f.findMatchingIndex(targetTable, data.WhereExpr); ok {
		cursor, err = f.tx.IndexScan(targetTable, idxName, lowVal, highVal)
	}

	if cursor == nil || err != nil {
		cursor, err = f.tx.Scan(targetTable)
		if err != nil {
			return 0, fmt.Errorf("deleteWhere scan error on %s: %w", targetTable, err)
		}
	}
	defer func() { _ = cursor.Close() }()

	tableSchema, _ := f.getTableSchema(targetTable)
	hasTriggers := f.executor != nil && f.executor.HasTriggers(targetTable, "DELETE")

	type delItem struct {
		pk   storage.Value
		orig storage.Record
		row  map[string]any
	}
	var toDelete []delItem

	// P-2 Optimization: Lazy decoding & selective filter for RawTupleCursor
	fastChecks := f.extractFastEqConditions(tableSchema, data.WhereExpr)
	rawCur, hasRaw := cursor.(storage.RawTupleCursor)

	f.syncEvalCtx()
	var scratchCtx map[string]any

	for cursor.Next() {
		if hasRaw && canSkipRawTuple(rawCur, tableSchema, fastChecks) {
			continue
		}

		rec, err := cursor.Record()
		if err != nil {
			return 0, fmt.Errorf("failed to read record during DELETE scan: %w", err)
		}

		if data.WhereExpr != nil {
			scratchCtx = f.fillRowEvalMapFromRecord(scratchCtx, rec)
			if !proc.EvalBoolExpr(data.WhereExpr, scratchCtx, nil) {
				continue
			}
		}

		var pkVal storage.Value
		var hasPk bool
		if tableSchema != nil {
			pkVal, hasPk = tableSchema.ResolveRecordPK(rec)
		}
		if !hasPk {
			if v, ok := rec.Get("id"); ok {
				pkVal = v
				hasPk = true
			} else if v, ok := rec.Get(storage.SyntheticPKRowIDName); ok {
				pkVal = v
				hasPk = true
			}
		}
		if hasPk {
			item := delItem{pk: pkVal, orig: rec.Clone()}
			if hasTriggers {
				item.row = recordToMap(rec)
			}
			toDelete = append(toDelete, item)
		}
	}

	deletedCount := int64(0)
	var deletedRows []map[string]any
	if err := cursor.Err(); err != nil {
		return 0, fmt.Errorf("failed during DELETE scan on %s: %w", targetTable, err)
	}
	if hasTriggers {
		deletedRows = make([]map[string]any, 0, len(toDelete))
	}
	rollbackDeletedRows := func(upto int) {
		for j := upto - 1; j >= 0; j-- {
			if toDelete[j].orig != nil {
				_ = f.tx.Insert(targetTable, toDelete[j].orig)
			}
		}
	}
	for i, item := range toDelete {
		if err := f.tx.Delete(targetTable, item.pk); err != nil {
			if errors.Is(err, storage.ErrKeyNotFound) {
				continue
			}
			rollbackDeletedRows(i)
			return 0, fmt.Errorf("delete error on %s: %w", targetTable, err)
		}
		deletedCount++
		if len(data.OutputCols) > 0 && item.orig != nil {
			if err := f.routeOutputRow(data, item.orig, nil, nil, tableSchema); err != nil {
				rollbackDeletedRows(i + 1)
				return 0, err
			}
		}
		if hasTriggers {
			deletedRows = append(deletedRows, item.row)
		}
	}

	if hasTriggers && len(deletedRows) > 0 {
		if err := f.fireTriggers(targetTable, "DELETE", nil, deletedRows); err != nil {
			rollbackDeletedRows(len(toDelete))
			return 0, storage.ClassErrorf(storage.ErrTriggerError, "trigger error on %s: %w", targetTable, err)
		}
	}
	return deletedCount, nil
}

func (f *VMFrame) execTruncate(tableName string) error {
	tblName := cleanSymbol(tableName)
	if f.tx == nil {
		return fmt.Errorf("no active transaction to truncate %s", tblName)
	}

	cursor, err := f.tx.Scan(tblName)
	if err != nil {
		return fmt.Errorf("truncate scan error on %s: %w", tblName, err)
	}
	defer func() { _ = cursor.Close() }()

	tableSchema, _ := f.getTableSchema(tblName)

	var pks []storage.Value
	for cursor.Next() {
		if row, rerr := cursor.Row(); rerr == nil && len(row.Values) > 0 && tableSchema != nil {
			if pkVal, ok := tableSchema.ResolveRowPK(row); ok {
				pks = append(pks, pkVal)
				continue
			}
		}
		rec, err := cursor.Record()
		if err != nil {
			return fmt.Errorf("failed to read record during TRUNCATE scan: %w", err)
		}
		if rec == nil {
			continue
		}
		if tableSchema != nil {
			if pkVal, ok := tableSchema.ResolveRecordPK(rec); ok {
				pks = append(pks, pkVal)
				continue
			}
		}
		if v, ok := rec.Get(storage.SyntheticPKRowIDName); ok {
			pks = append(pks, v)
			continue
		}
		if v, ok := rec.Get("id"); ok {
			pks = append(pks, v)
			continue
		}
	}
	if err := cursor.Err(); err != nil {
		return fmt.Errorf("failed during TRUNCATE scan on %s: %w", tblName, err)
	}

	for _, pk := range pks {
		if err := f.tx.Delete(tblName, pk); err != nil {
			return fmt.Errorf("truncate delete error on %s: %w", tblName, err)
		}
	}

	if f.executor != nil {
		f.executor.SetLastIdentity(tblName, 0)
	}
	f.rowCount = int64(len(pks))
	return nil
}

func (f *VMFrame) execSelectInto(data *proc.SelectIntoData) (storage.Value, error) {
	if data.Table == "" {
		if data.WhereVal != nil {
			rowCtx := f.buildRowEvalMap(nil)
			if !proc.EvalBoolExpr(data.WhereVal, rowCtx, nil) {
				return storage.NullValue(storage.TypeUnknown), nil
			}
		}
		if expr, ok := proc.ParseExpr(data.Column); ok {
			val, err := proc.EvalRowExpr(expr, f.buildRowEvalMap(nil), nil)
			if err != nil {
				return storage.NullValue(storage.TypeUnknown), err
			}
			return toStorageValue(val), nil
		}
		return storage.StringValue(data.Column), nil
	}
	targetTable := f.resolveTable(data.Table)
	lowerTable := strings.ToLower(data.Table)

	if rows, isTransient := f.transientTables[lowerTable]; isTransient {
		found := false
		result := storage.NullValue(storage.TypeUnknown)
		for _, r := range rows {
			if data.WhereVal != nil {
				rowContext := f.buildRowEvalMap(r)
				if !proc.EvalBoolExpr(data.WhereVal, rowContext, nil) {
					continue
				}
			}
			if found {
				return storage.NullValue(storage.TypeUnknown), fmt.Errorf("Msg 512, Level 16, State 4: Subquery returned more than 1 value. This is not permitted when the subquery follows =, !=, <, <= , >, >= or when the subquery is used as an expression.")
			}
			if data.Column == "1" || data.Column == "*" || data.Column == "" {
				result = storage.IntValue(1)
			} else if val, ok := r[data.Column]; ok {
				result = toStorageValue(val)
			} else {
				for k, v := range r {
					if strings.EqualFold(k, data.Column) {
						result = toStorageValue(v)
						break
					}
				}
			}
			if !data.EnforceScalar {
				return result, nil
			}
			found = true
		}
		return result, nil
	}

	if data.WhereCol != "" && data.WhereVal != nil {
		var pkVal storage.Value
		if v, ok := f.evalRowExprFast(data.WhereVal); ok {
			pkVal = v
		} else {
			evalCtx := f.buildRowEvalMap(nil)
			pkAny, _ := proc.EvalRowExpr(data.WhereVal, evalCtx, nil)
			pkVal = toStorageValue(pkAny)
		}
		if f.isPKCol(targetTable, data.WhereCol) {
			pkVal = f.normalizePKVal(targetTable, pkVal)
			if rec, err := f.tx.Get(targetTable, pkVal); err == nil && rec != nil {
				if data.Column == "1" || data.Column == "*" || data.Column == "" {
					return storage.IntValue(1), nil
				}
				if v, ok := rec[data.Column]; ok {
					return v, nil
				}
				for k, v := range rec {
					if strings.EqualFold(k, data.Column) {
						return v, nil
					}
				}
			}
			return storage.NullValue(storage.TypeUnknown), nil
		}
	}

	cursor, err := f.tx.Scan(targetTable)
	if err != nil {
		return storage.NullValue(storage.TypeUnknown), err
	}
	defer func() { _ = cursor.Close() }()

	// P-2 Optimization: Lazy decoding & selective filter for RawTupleCursor
	tableSchema, _ := f.getTableSchema(targetTable)
	fastChecks := f.extractFastEqConditions(tableSchema, data.WhereVal)
	rawCur, hasRaw := cursor.(storage.RawTupleCursor)

	found := false
	result := storage.NullValue(storage.TypeUnknown)
	for cursor.Next() {
		if hasRaw && canSkipRawTuple(rawCur, tableSchema, fastChecks) {
			continue
		}

		rec, err := cursor.Record()
		if err != nil {
			return storage.NullValue(storage.TypeUnknown), fmt.Errorf("failed to read record during scan: %w", err)
		}
		rowMap := recordToMap(rec)

		if data.WhereVal != nil {
			rowContext := f.buildRowEvalMap(rowMap)
			if !proc.EvalBoolExpr(data.WhereVal, rowContext, nil) {
				continue
			}
		}

		if found {
			return storage.NullValue(storage.TypeUnknown), fmt.Errorf("Msg 512, Level 16, State 4: Subquery returned more than 1 value. This is not permitted when the subquery follows =, !=, <, <= , >, >= or when the subquery is used as an expression.")
		}
		if data.Column == "1" || data.Column == "*" || data.Column == "" {
			result = storage.IntValue(1)
		} else if v, ok := rec[data.Column]; ok {
			result = v
		} else {
			for k, v := range rec {
				if strings.EqualFold(k, data.Column) {
					result = v
					break
				}
			}
		}
		if !data.EnforceScalar {
			return result, nil
		}
		found = true
	}
	if err := cursor.Err(); err != nil {
		return storage.NullValue(storage.TypeUnknown), fmt.Errorf("failed during scan: %w", err)
	}
	return result, nil
}

func (f *VMFrame) execSelectAssign(data *proc.SelectAssignData) error {
	if data == nil || len(data.Assignments) == 0 {
		return nil
	}

	cleaned := strings.TrimRight(strings.TrimSpace(data.SQL), ";")
	fromIdx := sqlutil.FindTopLevelKeyword(cleaned, "FROM")
	if fromIdx == -1 {
		return fmt.Errorf("OpSelectAssign requires a FROM clause")
	}

	fromClause := strings.TrimSpace(cleaned[fromIdx:])

	hasAtVar := false
	var projParts []string
	for i, a := range data.Assignments {
		if strings.Contains(a.ExprStr, "@") {
			hasAtVar = true
		}
		projParts = append(projParts, fmt.Sprintf("%s AS __assign_%d", a.ExprStr, i))
	}
	var rewrittenSQL string
	if hasAtVar {
		rewrittenSQL = fmt.Sprintf("SELECT *, %s %s", strings.Join(projParts, ", "), fromClause)
	} else {
		rewrittenSQL = fmt.Sprintf("SELECT %s %s", strings.Join(projParts, ", "), fromClause)
	}

	rows, _, _, err := f.execRelQuery(rewrittenSQL, nil)
	if err != nil {
		return err
	}

	for _, row := range rows {
		rowCtx := f.buildRowEvalMap(row)

		for i, a := range data.Assignments {
			aliasKey := fmt.Sprintf("__assign_%d", i)
			var finalVal any

			if strings.Contains(a.ExprStr, "@") {
				p := proc.NewParser(proc.NewLexer(a.ExprStr))
				if ast := p.ParseExpr(); ast != nil {
					if res, err := proc.EvalRowExpr(ast, rowCtx, nil); err == nil && res != nil {
						finalVal = res
					}
				}
			}

			if finalVal == nil {
				if v, ok := row[aliasKey]; ok {
					finalVal = v
				} else {
					p := proc.NewParser(proc.NewLexer(a.ExprStr))
					if ast := p.ParseExpr(); ast != nil {
						if res, err := proc.EvalRowExpr(ast, rowCtx, nil); err == nil {
							finalVal = res
						}
					}
				}
			}

			stVal := toStorageValue(finalVal)
			clean := cleanSymbol(a.VarName)
			if a.Slot >= 0 && int(a.Slot) < len(f.slots) {
				f.slots[a.Slot] = stVal
				f.evalCtxDirty = true
			}
			f.setVar(clean, stVal)

			rowCtx["@"+clean] = finalVal
			rowCtx[clean] = finalVal
			rowCtx["@"+strings.ToLower(clean)] = finalVal
			rowCtx[strings.ToLower(clean)] = finalVal
		}
	}

	f.rowCount = int64(len(rows))
	f.rows = nil
	f.columns = nil
	f.values = nil
	return nil
}

func extractSimpleEq(expr proc.Expr) (string, proc.Expr, bool) {
	if expr == nil {
		return "", nil, false
	}
	if bin, ok := expr.(*proc.BinaryExpr); ok && bin.Op == proc.TokenEq {
		if colRef, ok := bin.Left.(*proc.ColumnRefExpr); ok {
			return cleanSymbol(colRef.Name), bin.Right, true
		} else if colRef, ok := bin.Right.(*proc.ColumnRefExpr); ok {
			return cleanSymbol(colRef.Name), bin.Left, true
		}
	}
	return "", nil, false
}

func (f *VMFrame) isPKCol(tableName, colName string) bool {
	clean := cleanSymbol(colName)
	if schema, err := f.getTableSchema(tableName); err == nil && schema != nil {
		if schema.IsCompositePK() {
			return false
		}
		for _, c := range schema.Columns {
			if c.PrimaryKey {
				return strings.EqualFold(c.Name, clean)
			}
		}
	}
	return strings.EqualFold(clean, "id")
}

func (f *VMFrame) normalizePKVal(tableName string, pkVal storage.Value) storage.Value {
	if pkVal.IsNull || (pkVal.Type != storage.TypeVarChar && pkVal.Type != storage.TypeUUID) {
		return pkVal
	}
	if schema, err := f.getTableSchema(tableName); err == nil && schema != nil && !schema.IsCompositePK() {
		if pkCol, err := schema.PrimaryKeyColumn(); err == nil && pkCol != nil && pkCol.Type == storage.TypeUUID {
			return storage.UUIDValue(pkVal.SVal)
		}
	}
	return pkVal
}

func extractAllEqConditions(expr proc.Expr) map[string]proc.Expr {
	res := make(map[string]proc.Expr)
	var walk func(e proc.Expr)
	walk = func(e proc.Expr) {
		if e == nil {
			return
		}
		if bin, ok := e.(*proc.BinaryExpr); ok {
			if bin.Op == proc.TokenAnd {
				walk(bin.Left)
				walk(bin.Right)
				return
			}
			if bin.Op == proc.TokenEq {
				if colRef, ok := bin.Left.(*proc.ColumnRefExpr); ok {
					res[sqlutil.CanonicalIdent(colRef.Name)] = bin.Right
				} else if colRef, ok := bin.Right.(*proc.ColumnRefExpr); ok {
					res[sqlutil.CanonicalIdent(colRef.Name)] = bin.Left
				}
			}
		}
	}
	walk(expr)
	return res
}

func (f *VMFrame) findMatchingIndex(tableName string, whereExpr proc.Expr) (string, *storage.Value, *storage.Value, bool) {
	if whereExpr == nil {
		return "", nil, nil, false
	}
	tg := f.executor.getTableGetter()
	if tg == nil {
		return "", nil, nil, false
	}
	schema, err := tg(tableName)
	if err != nil || schema == nil || len(schema.Indexes) == 0 {
		return "", nil, nil, false
	}

	evalCtx := f.buildRowEvalMap(nil)

	// 1. Check composite indexes when all composite columns have equality conditions
	eqMap := extractAllEqConditions(whereExpr)
	if len(eqMap) > 1 {
		for _, idx := range schema.Indexes {
			if idx.Disabled {
				continue
			}
			if len(idx.Columns) > 1 {
				allMatched := true
				var vals []storage.Value
				for _, col := range idx.Columns {
					valExpr, ok := eqMap[sqlutil.CanonicalIdent(col)]
					if !ok {
						allMatched = false
						break
					}
					vAny, err := proc.EvalRowExpr(valExpr, evalCtx, nil)
					if err != nil {
						allMatched = false
						break
					}
					vals = append(vals, toStorageValue(vAny))
				}
				if allMatched && len(vals) == len(idx.Columns) {
					var sb strings.Builder
					for i, v := range vals {
						if i > 0 {
							sb.WriteByte(0)
						}
						sb.WriteString(storage.EncodeIndexKeyPart(v))
					}
					encVal := storage.StringValue(sb.String())
					return idx.Name, &encVal, &encVal, true
				}
			}
		}
	}

	// 2. Check single-column indexes (len(idx.Columns) == 1) for equality or BETWEEN
	switch e := whereExpr.(type) {
	case *proc.BinaryExpr:
		if e.Op == proc.TokenEq {
			var colName string
			var valExpr proc.Expr
			if leftCol, ok := e.Left.(*proc.ColumnRefExpr); ok {
				colName = cleanSymbol(leftCol.Name)
				valExpr = e.Right
			} else if rightCol, ok := e.Right.(*proc.ColumnRefExpr); ok {
				colName = cleanSymbol(rightCol.Name)
				valExpr = e.Left
			}
			if colName != "" && valExpr != nil {
				for _, idx := range schema.Indexes {
					if idx.Disabled {
						continue
					}
					if len(idx.Columns) == 1 && sqlutil.EqualFoldIdent(idx.Columns[0], colName) {
						if vAny, err := proc.EvalRowExpr(valExpr, evalCtx, nil); err == nil {
							stVal := toStorageValue(vAny)
							return idx.Name, &stVal, &stVal, true
						}
					}
				}
			}
		}
	case *proc.BetweenExpr:
		if e.Not {
			return "", nil, nil, false
		}
		if colRef, ok := e.Expr.(*proc.ColumnRefExpr); ok {
			colName := cleanSymbol(colRef.Name)
			for _, idx := range schema.Indexes {
				if idx.Disabled {
					continue
				}
				if len(idx.Columns) == 1 && sqlutil.EqualFoldIdent(idx.Columns[0], colName) {
					var lowVal, highVal *storage.Value
					if vLow, err := proc.EvalRowExpr(e.Low, evalCtx, nil); err == nil {
						sv := toStorageValue(vLow)
						lowVal = &sv
					}
					if vHigh, err := proc.EvalRowExpr(e.High, evalCtx, nil); err == nil {
						sv := toStorageValue(vHigh)
						highVal = &sv
					}
					return idx.Name, lowVal, highVal, true
				}
			}
		}
	}

	return "", nil, nil, false
}

func (f *VMFrame) scanCursorRows(tableName string, whereExpr proc.Expr, userCols []string) ([]storage.Record, []string, error) {
	var cursor storage.Cursor
	var err error

	if idxName, lowVal, highVal, ok := f.findMatchingIndex(tableName, whereExpr); ok {
		cursor, err = f.tx.IndexScan(tableName, idxName, lowVal, highVal)
	}

	if cursor == nil || err != nil {
		cursor, err = f.tx.Scan(tableName)
		if err != nil {
			return nil, nil, err
		}
	}
	defer func() { _ = cursor.Close() }()

	// P-2 Optimization: Lazy decoding & selective filter for RawTupleCursor
	tableSchema, _ := f.getTableSchema(tableName)
	fastChecks := f.extractFastEqConditions(tableSchema, whereExpr)
	rawCur, hasRaw := cursor.(storage.RawTupleCursor)

	var result []storage.Record
	for cursor.Next() {
		if hasRaw && canSkipRawTuple(rawCur, tableSchema, fastChecks) {
			continue
		}

		rec, err := cursor.Record()
		if err != nil {
			return nil, nil, fmt.Errorf("failed to read record during cursor scan: %w", err)
		}
		if whereExpr != nil {
			rowContext := f.buildRowEvalMap(recordToMap(rec))
			if !proc.EvalBoolExpr(whereExpr, rowContext, nil) {
				continue
			}
		}
		cp := make(storage.Record)
		for k, v := range rec {
			cp[k] = v
		}
		result = append(result, cp)
	}
	if err := cursor.Err(); err != nil {
		return nil, nil, fmt.Errorf("failed during cursor scan: %w", err)
	}

	cols := userCols
	if len(cols) == 0 || (len(cols) == 1 && cols[0] == "*") {
		if f.executor != nil {
			if tg := f.executor.getTableGetter(); tg != nil {
				if schema, err := tg(tableName); err == nil && schema != nil {
					cols = make([]string, len(schema.Columns))
					for i, c := range schema.Columns {
						cols[i] = c.Name
					}
				}
			}
		}
		if (len(cols) == 0 || (len(cols) == 1 && cols[0] == "*")) && len(result) > 0 {
			cols = make([]string, 0, len(result[0]))
			for k := range result[0] {
				cols = append(cols, k)
			}
			sort.Strings(cols)
		}
	}

	return result, cols, nil
}

func (f *VMFrame) sortCursorRows(rows []storage.Record, orderBy []proc.OrderByItem) {
	if len(rows) <= 1 || len(orderBy) == 0 {
		return
	}
	f.syncEvalCtx()
	mapA := make(map[string]any, len(f.evalCtx)+16)
	mapB := make(map[string]any, len(f.evalCtx)+16)
	sort.SliceStable(rows, func(i, j int) bool {
		rA := rows[i]
		rB := rows[j]
		clear(mapA)
		for k, v := range f.evalCtx {
			mapA[k] = v
		}
		for k, v := range rA {
			anyVal := valToAny(v)
			mapA[k] = anyVal
			mapA[strings.ToLower(k)] = anyVal
		}
		clear(mapB)
		for k, v := range f.evalCtx {
			mapB[k] = v
		}
		for k, v := range rB {
			anyVal := valToAny(v)
			mapB[k] = anyVal
			mapB[strings.ToLower(k)] = anyVal
		}
		for _, ob := range orderBy {
			rawA, _ := proc.EvalRowExpr(ob.Expr, mapA, nil)
			rawB, _ := proc.EvalRowExpr(ob.Expr, mapB, nil)
			valA := toStorageValue(rawA)
			valB := toStorageValue(rawB)
			if valA.IsNull != valB.IsNull {
				if ob.NullsFirst != nil {
					return *ob.NullsFirst == valA.IsNull
				}
				if f.isPostgres {
					// PostgreSQL default: ASC -> NULLS LAST, DESC -> NULLS FIRST
					return ob.Desc == valA.IsNull
				}
			}
			cmp := valA.Compare(valB)
			if cmp != 0 {
				if ob.Desc {
					return cmp > 0
				}
				return cmp < 0
			}
		}
		return false
	})
}

func (f *VMFrame) syncEvalCtx() {
	if !f.evalCtxDirty {
		return
	}
	f.evalCtxDirty = false
	if f.evalCtx == nil {
		f.evalCtx = make(map[string]any, 32)
	} else {
		clear(f.evalCtx)
	}
	if f.isPostgres {
		f.evalCtx["__postgres_compat__"] = true
	}
	// 1. Populate from slots
	if f.prog != nil && len(f.prog.VarNames) > 0 {
		for slot, varName := range f.prog.VarNames {
			if slot < len(f.slots) {
				stVal := f.slots[slot]
				if !stVal.IsNull || stVal.Type != storage.TypeUnknown || slot < len(f.prog.Params) {
					anyVal := valToAny(stVal)
					clean := cleanSymbol(varName)
					lower := strings.ToLower(clean)
					f.evalCtx["@"+clean] = anyVal
					f.evalCtx["@"+lower] = anyVal
					f.evalCtx[clean] = anyVal
					f.evalCtx[lower] = anyVal
				}
			}
		}
	}
	// 2. Populate from unslotted vars
	if f.vars != nil {
		for k, v := range f.vars {
			anyVal := valToAny(v)
			clean := cleanSymbol(k)
			lower := strings.ToLower(clean)
			f.evalCtx["@"+clean] = anyVal
			f.evalCtx["@"+lower] = anyVal
			f.evalCtx[clean] = anyVal
			f.evalCtx[lower] = anyVal
		}
	}
}

func (f *VMFrame) buildRowEvalMap(row map[string]any) map[string]any {
	f.syncEvalCtx()
	if len(row) == 0 {
		return f.evalCtx
	}
	if f.rowScratchMap == nil {
		f.rowScratchMap = make(map[string]any, len(f.evalCtx)+len(row)*2)
	} else {
		clear(f.rowScratchMap)
	}
	for k, v := range f.evalCtx {
		f.rowScratchMap[k] = v
	}
	for k, v := range row {
		f.rowScratchMap[k] = v
		f.rowScratchMap[strings.ToLower(k)] = v
	}
	return f.rowScratchMap
}

// fillRowEvalMapFromRecord populates a reusable scratch map directly from a storage.Record
// and f.evalCtx without per-row map allocations ([RULE:ZeroAllocation]).
func (f *VMFrame) fillRowEvalMapFromRecord(dst map[string]any, rec storage.Record) map[string]any {
	f.syncEvalCtx()
	if dst == nil {
		dst = make(map[string]any, len(f.evalCtx)+len(rec)*2)
	} else {
		clear(dst)
	}
	for k, v := range f.evalCtx {
		dst[k] = v
	}
	for k, v := range rec {
		anyVal := valToAny(v)
		dst[k] = anyVal
		dst[strings.ToLower(k)] = anyVal
	}
	return dst
}

// evalRowExprFast evaluates simple literal or variable expressions directly without building evalCtx map.
func (f *VMFrame) evalRowExprFast(expr proc.Expr) (storage.Value, bool) {
	if expr == nil {
		return storage.NullValue(storage.TypeUnknown), false
	}
	switch e := expr.(type) {
	case *proc.LiteralExpr:
		return e.Val, true
	case *proc.VariableExpr:
		return f.getVar(e.Name)
	default:
		return storage.NullValue(storage.TypeUnknown), false
	}
}

// evalUpdateExprFast evaluates common arithmetic assignment expressions (col = col +/- val, col = val)
// directly against oldRow values and VM slots without allocating rowCtx maps or interface boxing.
func (f *VMFrame) evalUpdateExprFast(expr proc.Expr, tableSchema *storage.TableSchema, oldRow storage.Row) (storage.Value, bool) {
	if expr == nil {
		return storage.NullValue(storage.TypeUnknown), false
	}
	switch e := expr.(type) {
	case *proc.LiteralExpr:
		return e.Val, true

	case *proc.VariableExpr:
		return f.getVar(e.Name)

	case *proc.UnaryExpr:
		sub, okSub := f.evalUpdateExprFast(e.Expr, tableSchema, oldRow)
		if !okSub {
			return storage.NullValue(storage.TypeUnknown), false
		}
		switch e.Op {
		case proc.TokenMinus:
			if sub.Type == storage.TypeInt {
				if sub.IVal == math.MinInt64 {
					return storage.NullValue(storage.TypeUnknown), false
				}
				return storage.IntValue(-sub.IVal), true
			}
			if sub.Type == storage.TypeFloat {
				return storage.FloatValue(-sub.FVal), true
			}
			if sub.Type == storage.TypeReal {
				return storage.RealValue(-float32(sub.FVal)), true
			}
			if sub.Type == storage.TypeDecimal {
				return storage.DecimalValueFromDecimal(sub.DVal.Neg()), true
			}
		case proc.TokenPlus:
			return sub, true
		}
		return storage.NullValue(storage.TypeUnknown), false

	case *proc.ColumnRefExpr:
		if tableSchema != nil {
			if _, colIdx, ok := tableSchema.FindColumn(e.Name); ok && colIdx >= 0 && colIdx < len(oldRow.Values) {
				return oldRow.Values[colIdx], true
			}
		}
		return storage.NullValue(storage.TypeUnknown), false

	case *proc.BinaryExpr:
		left, okL := f.evalUpdateExprFast(e.Left, tableSchema, oldRow)
		if !okL {
			return storage.NullValue(storage.TypeUnknown), false
		}
		right, okR := f.evalUpdateExprFast(e.Right, tableSchema, oldRow)
		if !okR {
			return storage.NullValue(storage.TypeUnknown), false
		}

		// Fast integer arithmetic — fall back to full evaluator on int64 overflow ([RULE:DefensiveIndexing])
		if left.Type == storage.TypeInt && right.Type == storage.TypeInt && !left.IsNull && !right.IsNull {
			switch e.Op {
			case proc.TokenPlus:
				if (right.IVal > 0 && left.IVal > math.MaxInt64-right.IVal) || (right.IVal < 0 && left.IVal < math.MinInt64-right.IVal) {
					return storage.NullValue(storage.TypeUnknown), false
				}
				return storage.IntValue(left.IVal + right.IVal), true
			case proc.TokenMinus:
				if (right.IVal < 0 && left.IVal > math.MaxInt64+right.IVal) || (right.IVal > 0 && left.IVal < math.MinInt64+right.IVal) {
					return storage.NullValue(storage.TypeUnknown), false
				}
				return storage.IntValue(left.IVal - right.IVal), true
			case proc.TokenAsterisk:
				if left.IVal != 0 && right.IVal != 0 {
					if (left.IVal == -1 && right.IVal == math.MinInt64) || (right.IVal == -1 && left.IVal == math.MinInt64) || (left.IVal*right.IVal)/right.IVal != left.IVal {
						return storage.NullValue(storage.TypeUnknown), false
					}
				}
				return storage.IntValue(left.IVal * right.IVal), true
			case proc.TokenSlash, proc.TokenDiv:
				if right.IVal == 0 || (left.IVal == math.MinInt64 && right.IVal == -1) {
					return storage.NullValue(storage.TypeUnknown), false
				}
				return storage.IntValue(left.IVal / right.IVal), true
			case proc.TokenPercent:
				if right.IVal == 0 || (left.IVal == math.MinInt64 && right.IVal == -1) {
					return storage.NullValue(storage.TypeUnknown), false
				}
				return storage.IntValue(left.IVal % right.IVal), true
			}
		}

		// Fast float arithmetic
		leftIsFloat := left.Type == storage.TypeFloat || left.Type == storage.TypeReal
		rightIsFloat := right.Type == storage.TypeFloat || right.Type == storage.TypeReal
		if (leftIsFloat || rightIsFloat || left.Type == storage.TypeInt || right.Type == storage.TypeInt) && !left.IsNull && !right.IsNull {
			if leftIsFloat || rightIsFloat {
				lVal := left.FVal
				if left.Type == storage.TypeInt {
					lVal = float64(left.IVal)
				}
				rVal := right.FVal
				if right.Type == storage.TypeInt {
					rVal = float64(right.IVal)
				}
				switch e.Op {
				case proc.TokenPlus:
					return storage.FloatValue(lVal + rVal), true
				case proc.TokenMinus:
					return storage.FloatValue(lVal - rVal), true
				case proc.TokenAsterisk:
					return storage.FloatValue(lVal * rVal), true
				case proc.TokenSlash, proc.TokenDiv:
					if rVal == 0 {
						return storage.NullValue(storage.TypeUnknown), false
					}
					return storage.FloatValue(lVal / rVal), true
				}
			}
		}

		// Decimal arithmetic
		if left.Type == storage.TypeDecimal || right.Type == storage.TypeDecimal {
			lDec := left.Decimal()
			rDec := right.Decimal()
			switch e.Op {
			case proc.TokenPlus:
				return storage.DecimalValueFromDecimal(lDec.Add(rDec)), true
			case proc.TokenMinus:
				return storage.DecimalValueFromDecimal(lDec.Sub(rDec)), true
			case proc.TokenAsterisk:
				return storage.DecimalValueFromDecimal(lDec.Mul(rDec)), true
			case proc.TokenSlash, proc.TokenDiv:
				if rDec.IsZero() {
					return storage.NullValue(storage.TypeUnknown), false
				}
				if divDec, err := lDec.Div(rDec, lDec.Scale()); err == nil {
					return storage.DecimalValueFromDecimal(divDec), true
				}
				return storage.NullValue(storage.TypeUnknown), false
			}
		}

		// JSONB delete key operator: jsonb - text / jsonb - int
		if e.Op == proc.TokenMinus {
			leftStr := left.String()
			if storage.IsValidJSON(leftStr) {
				rightVal := any(right.SVal)
				if right.Type == storage.TypeInt {
					rightVal = right.IVal
				}
				res, err := storage.DeleteJSONKey(leftStr, rightVal)
				if err == nil {
					return storage.StringValue(res), true
				}
			}
		}

		return storage.NullValue(storage.TypeUnknown), false

	default:
		return storage.NullValue(storage.TypeUnknown), false
	}
}

func (f *VMFrame) callUDF(fnName string, argRegs []int32) (storage.Value, error) {
	if f.callDepth >= 64 {
		return storage.NullValue(storage.TypeUnknown), fmt.Errorf("maximum UDF call depth (64) exceeded (possible infinite recursion)")
	}

	f.executor.mu.RLock()
	udf, ok := f.executor.udfs[cleanSymbol(fnName)]
	f.executor.mu.RUnlock()

	if !ok {
		return storage.NullValue(storage.TypeUnknown), fmt.Errorf("UDF %s not found", fnName)
	}

	params := make(map[string]any)
	for i, p := range udf.Program.Params {
		if i < len(argRegs) {
			regIdx := argRegs[i]
			if regIdx >= 0 && int(regIdx) < len(f.regs) {
				params[p.Name] = valToAny(f.regs[regIdx])
			}
		}
	}

	subFrame := f.executor.newFrame(udf.Program, f.tx)
	subFrame.callDepth = f.callDepth + 1
	subFrame.session = f.session
	subFrame.ctx = f.ctx
	subFrame.arithAbortOff = f.arithAbortOff
	subFrame.isPostgres = f.isPostgres
	subFrame.currentDatabase = f.currentDatabase
	subFrame.identityInsertAll = f.identityInsertAll
	subFrame.lastIdentity = f.lastIdentity
	if childTransients := f.transientTablesForChild(); childTransients != nil {
		for k, v := range childTransients {
			subFrame.transientTables[k] = v
		}
	}
	subFrame.bindParams(params)
	retVal, err := subFrame.Execute(0)
	if subFrame.lastIdentity > 0 {
		f.lastIdentity = subFrame.lastIdentity
	}
	if len(subFrame.logs) > 0 {
		f.logs = append(f.logs, subFrame.logs...)
	}
	f.executor.releaseFrame(subFrame)
	if err != nil {
		return storage.NullValue(storage.TypeUnknown), err
	}
	return toStorageValue(retVal), nil
}

func (f *VMFrame) callProc(procName string, argRegs []int32, argNames []string, outSlots []int32) (storage.Value, error) {
	if f.callDepth >= 64 {
		return storage.NullValue(storage.TypeUnknown), fmt.Errorf("maximum stored procedure call depth (64) exceeded (possible infinite recursion)")
	}

	if strings.EqualFold(procName, "sp_executesql") {
		err := f.callSpExecuteSql(argRegs)
		return storage.Value{Type: storage.TypeInt, IVal: 0}, err
	}

	if strings.EqualFold(procName, "sp_prepare") {
		if len(argRegs) >= 3 {
			paramDefStr := ""
			batchStr := ""
			if argRegs[1] >= 0 && int(argRegs[1]) < len(f.regs) {
				paramDefStr = f.regs[argRegs[1]].String()
				if f.regs[argRegs[1]].Type == storage.TypeVarChar {
					paramDefStr = f.regs[argRegs[1]].SVal
				}
			}
			if argRegs[2] >= 0 && int(argRegs[2]) < len(f.regs) {
				batchStr = f.regs[argRegs[2]].String()
				if f.regs[argRegs[2]].Type == storage.TypeVarChar {
					batchStr = f.regs[argRegs[2]].SVal
				}
			}
			prog, err := f.executor.Cache().GetOrCompile(batchStr)
			if err != nil {
				var compileErr error
				prog, compileErr = proc.Compile(batchStr)
				if compileErr != nil {
					var featErr *proc.FeatureNotSupportedError
					if !errors.As(compileErr, &featErr) {
						return storage.Value{IsNull: true}, fmt.Errorf("sp_prepare compile failed: %w", compileErr)
					}
					prog = nil
				}
			}
			paramNames := parseSpParamNames(paramDefStr)
			handle := f.executor.allocPrepHandle()
			handleStr := strconv.FormatInt(handle, 10)
			if err := f.executor.trySavePreparedStmt(handleStr, prog, paramNames); err != nil {
				return storage.Value{IsNull: true}, err
			}

			if len(outSlots) > 0 && outSlots[0] >= 0 && int(outSlots[0]) < len(f.slots) {
				f.slots[outSlots[0]] = storage.IntValue(handle)
			}
			if argRegs[0] >= 0 && int(argRegs[0]) < len(f.regs) {
				f.regs[argRegs[0]] = storage.IntValue(handle)
			}
		}
		return storage.Value{Type: storage.TypeInt, IVal: 0}, nil
	}

	if strings.EqualFold(procName, "sp_execute") {
		if len(argRegs) >= 1 {
			handleVal := int64(0)
			if argRegs[0] >= 0 && int(argRegs[0]) < len(f.regs) {
				handleVal = f.regs[argRegs[0]].IVal
				if f.regs[argRegs[0]].Type == storage.TypeVarChar {
					if n, err := strconv.ParseInt(f.regs[argRegs[0]].SVal, 10, 64); err == nil {
						handleVal = n
					}
				}
			}
			handleStr := strconv.FormatInt(handleVal, 10)
			prog, paramNames := f.executor.getPreparedStmt(handleStr)
			if prog != nil {
				paramMap := make(map[string]any)
				for i, regIdx := range argRegs[1:] {
					if regIdx >= 0 && int(regIdx) < len(f.regs) {
						vAny := valToAny(f.regs[regIdx])
						if i < len(paramNames) {
							paramMap[paramNames[i]] = vAny
							paramMap[strings.TrimPrefix(paramNames[i], "@")] = vAny
						}
						paramMap[fmt.Sprintf("p%d", i+1)] = vAny
						paramMap[fmt.Sprintf("@p%d", i+1)] = vAny
					}
				}
				res, err := f.executor.executeInTxChild(f.childCtx(), prog, paramMap, f.tx, f.session, f.transientTablesForChild(), f.callDepth+1)
				if err != nil {
					return storage.NullValue(storage.TypeUnknown), err
				}
				if res != nil {
					f.tx = res.ActiveTx
					f.tranCount = res.TranCount
					if len(res.Logs) > 0 {
						f.logs = append(f.logs, res.Logs...)
					}
				}
			}
		}
		return storage.Value{Type: storage.TypeInt, IVal: 0}, nil
	}

	if strings.EqualFold(procName, "sp_unprepare") {
		if len(argRegs) >= 1 && argRegs[0] >= 0 && int(argRegs[0]) < len(f.regs) {
			handleStr := strconv.FormatInt(f.regs[argRegs[0]].IVal, 10)
			f.executor.deletePreparedStmt(handleStr)
		}
		return storage.Value{Type: storage.TypeInt, IVal: 0}, nil
	}

	prog, found := f.executor.Cache().GetByName(procName)
	if !found {
		if pg := f.executor.getProcedureGetter(); pg != nil {
			if p, err := pg(procName); err == nil && p != nil {
				prog = p
				found = true
				f.executor.Cache().PutByName(procName, prog)
			}
		}
	}
	if !found {
		return storage.NullValue(storage.TypeUnknown), fmt.Errorf("procedure %s not found", procName)
	}

	paramMapByName := make(map[string]int, len(prog.Params))
	for idx, p := range prog.Params {
		cleanName := strings.ToLower(strings.TrimPrefix(p.Name, "@"))
		paramMapByName[cleanName] = idx
	}

	params := make(map[string]any)
	outSlotByParamIndex := make(map[int]int32, len(outSlots))

	hasNamedArgs := false
	for k, regIdx := range argRegs {
		var targetParamIndex int
		var targetParam *proc.ParamDef

		isNamed := k < len(argNames) && argNames[k] != ""
		if isNamed {
			hasNamedArgs = true
			cleanArg := strings.ToLower(strings.TrimPrefix(argNames[k], "@"))
			idx, exists := paramMapByName[cleanArg]
			if !exists {
				return storage.NullValue(storage.TypeUnknown), fmt.Errorf("procedure %s has no parameter named %s", procName, argNames[k])
			}
			targetParamIndex = idx
			targetParam = &prog.Params[idx]
		} else {
			if hasNamedArgs {
				return storage.NullValue(storage.TypeUnknown), fmt.Errorf("positional argument cannot follow named argument in call to %s", procName)
			}
			if k >= len(prog.Params) {
				return storage.NullValue(storage.TypeUnknown), fmt.Errorf("too many arguments provided for procedure %s", procName)
			}
			targetParamIndex = k
			targetParam = &prog.Params[k]
		}

		if k < len(outSlots) && outSlots[k] >= 0 {
			outSlotByParamIndex[targetParamIndex] = outSlots[k]
		}

		if regIdx == -1 {
			if targetParam.Default == nil {
				return storage.NullValue(storage.TypeUnknown), fmt.Errorf("procedure %s parameter %s has no DEFAULT value declared", procName, targetParam.Name)
			}
			continue
		}

		if regIdx >= 0 && int(regIdx) < len(f.regs) {
			params[targetParam.Name] = valToAny(f.regs[regIdx])
		}
	}

	subFrame := f.executor.newFrame(prog, f.tx)
	subFrame.callDepth = f.callDepth + 1
	subFrame.session = f.session
	subFrame.ctx = f.ctx
	subFrame.arithAbortOff = f.arithAbortOff
	subFrame.isPostgres = f.isPostgres
	subFrame.currentDatabase = f.currentDatabase
	subFrame.identityInsertAll = f.identityInsertAll
	subFrame.tranCount = f.tranCount
	subFrame.txFailed = f.txFailed
	if childTransients := f.transientTablesForChild(); childTransients != nil {
		for k, v := range childTransients {
			subFrame.transientTables[k] = v
		}
	}
	subFrame.lastIdentity = f.lastIdentity // ambient session @@IDENTITY
	subFrame.bindParams(params)
	retVal, err := subFrame.Execute(0)
	f.tx = subFrame.tx
	f.tranCount = subFrame.tranCount
	f.txFailed = subFrame.txFailed
	if subFrame.lastIdentity > 0 {
		f.lastIdentity = subFrame.lastIdentity // @@IDENTITY updated by proc execution
	}
	if err == nil && len(outSlotByParamIndex) > 0 {
		for pIdx, callerSlot := range outSlotByParamIndex {
			if callerSlot >= 0 && int(callerSlot) < len(f.slots) && pIdx < len(prog.Params) {
				p := prog.Params[pIdx]
				cleanP := cleanSymbol(p.Name)
				subSlot := int32(-1)
				if prog.VarSlots != nil {
					if s, ok := prog.VarSlots[cleanP]; ok {
						subSlot = s
					} else if s, ok := prog.VarSlots[strings.ToLower(cleanP)]; ok {
						subSlot = s
					}
				}
				if subSlot >= 0 && int(subSlot) < len(subFrame.slots) {
					f.slots[callerSlot] = subFrame.slots[subSlot]
					f.evalCtxDirty = true
				} else if subVal, ok := subFrame.vars[cleanP]; ok {
					f.slots[callerSlot] = subVal
					f.evalCtxDirty = true
				}
			}
		}
	}
	if len(subFrame.logs) > 0 {
		f.logs = append(f.logs, subFrame.logs...)
	}
	if len(subFrame.rows) > 0 {
		f.rows = append(f.rows, subFrame.rows...)
		f.columns = subFrame.columns
		f.rowCount += subFrame.rowCount
	}
	if len(subFrame.values) > 0 {
		f.values = append(f.values, subFrame.values...)
	}
	f.executor.releaseFrame(subFrame)
	if retVal == nil {
		return storage.IntValue(0), err
	}
	return toStorageValue(retVal), err
}

func (f *VMFrame) callSpExecuteSql(argRegs []int32) error {
	if len(argRegs) == 0 {
		return fmt.Errorf("sp_executesql requires at least 1 parameter (@stmt)")
	}
	regIdx := argRegs[0]
	if regIdx < 0 || int(regIdx) >= len(f.regs) {
		return fmt.Errorf("invalid register for sp_executesql statement")
	}
	val := f.regs[regIdx]
	stmt := val.String()
	if val.Type == storage.TypeVarChar {
		stmt = val.SVal
	}
	stmt = strings.TrimSpace(stmt)
	if stmt == "" {
		return nil
	}

	prog, err := f.executor.Cache().GetOrCompile(stmt)
	if err != nil {
		prog, err = proc.Compile(stmt)
		if err != nil {
			return fmt.Errorf("sp_executesql compile error: %w", err)
		}
	}

	paramMap := make(map[string]any)
	if len(argRegs) > 2 {
		for i, reg := range argRegs[2:] {
			if reg >= 0 && int(reg) < len(f.regs) {
				pVal := valToAny(f.regs[reg])
				pIdx := i + 1
				paramMap[fmt.Sprintf("p%d", pIdx)] = pVal
				paramMap[fmt.Sprintf("@p%d", pIdx)] = pVal
			}
		}
	}

	res, err := f.executor.executeInTxChild(f.childCtx(), prog, paramMap, f.tx, f.session, f.transientTables, f.callDepth+1)
	if err != nil {
		return err
	}
	if res != nil {
		if len(res.Logs) > 0 {
			f.logs = append(f.logs, res.Logs...)
		}
		if len(res.Rows) > 0 {
			f.rows = res.Rows
			f.columns = res.Columns
			f.rowCount = int64(len(res.Rows))
		}
	}
	return nil
}

// Storage arithmetic & comparison helpers

func storageAdd(a, b storage.Value) storage.Value {
	if a.IsNull || b.IsNull {
		return storage.NullValue(storage.TypeUnknown)
	}
	if (a.Type == storage.TypeDate || a.Type == storage.TypeDateTime) && b.Type == storage.TypeInt {
		return storage.Value{Type: a.Type, TVal: a.TVal.AddDate(0, 0, int(b.IVal))}
	}
	if (b.Type == storage.TypeDate || b.Type == storage.TypeDateTime) && a.Type == storage.TypeInt {
		return storage.Value{Type: b.Type, TVal: b.TVal.AddDate(0, 0, int(a.IVal))}
	}
	if (a.Type == storage.TypeDecimal || b.Type == storage.TypeDecimal) && a.Type != storage.TypeFloat && b.Type != storage.TypeFloat && a.Type != storage.TypeReal && b.Type != storage.TypeReal {
		da := a.Decimal()
		db := b.Decimal()
		return storage.DecimalValueFromDecimal(da.Add(db))
	}
	n1, ok1 := toFloatNum(a)
	n2, ok2 := toFloatNum(b)
	if ok1 && ok2 {
		return floatToStorageNum(n1 + n2)
	}
	return storage.StringValue(valToString(a) + valToString(b))
}

func storageSub(a, b storage.Value) storage.Value {
	if a.IsNull || b.IsNull {
		return storage.NullValue(storage.TypeUnknown)
	}
	if (a.Type == storage.TypeDate || a.Type == storage.TypeDateTime) && (b.Type == storage.TypeDate || b.Type == storage.TypeDateTime) {
		d1 := time.Date(a.TVal.Year(), a.TVal.Month(), a.TVal.Day(), 0, 0, 0, 0, time.UTC)
		d2 := time.Date(b.TVal.Year(), b.TVal.Month(), b.TVal.Day(), 0, 0, 0, 0, time.UTC)
		return storage.IntValue(int64(d1.Sub(d2) / (24 * time.Hour)))
	}
	if (a.Type == storage.TypeDate || a.Type == storage.TypeDateTime) && b.Type == storage.TypeInt {
		return storage.Value{Type: a.Type, TVal: a.TVal.AddDate(0, 0, -int(b.IVal))}
	}
	if (a.Type == storage.TypeDecimal || b.Type == storage.TypeDecimal) && a.Type != storage.TypeFloat && b.Type != storage.TypeFloat && a.Type != storage.TypeReal && b.Type != storage.TypeReal {
		da := a.Decimal()
		db := b.Decimal()
		return storage.DecimalValueFromDecimal(da.Sub(db))
	}
	n1, _ := toFloatNum(a)
	n2, _ := toFloatNum(b)
	return floatToStorageNum(n1 - n2)
}

func storageMul(a, b storage.Value) storage.Value {
	if a.IsNull || b.IsNull {
		return storage.NullValue(storage.TypeUnknown)
	}
	if (a.Type == storage.TypeDecimal || b.Type == storage.TypeDecimal) && a.Type != storage.TypeFloat && b.Type != storage.TypeFloat && a.Type != storage.TypeReal && b.Type != storage.TypeReal {
		da := a.Decimal()
		db := b.Decimal()
		return storage.DecimalValueFromDecimal(da.Mul(db))
	}
	n1, _ := toFloatNum(a)
	n2, _ := toFloatNum(b)
	return floatToStorageNum(n1 * n2)
}

func storageDiv(a, b storage.Value) (storage.Value, error) {
	if a.IsNull || b.IsNull {
		return storage.NullValue(storage.TypeUnknown), nil
	}
	if (a.Type == storage.TypeDecimal || b.Type == storage.TypeDecimal) && a.Type != storage.TypeFloat && b.Type != storage.TypeFloat && a.Type != storage.TypeReal && b.Type != storage.TypeReal {
		da := a.Decimal()
		db := b.Decimal()
		if db.IsZero() {
			return storage.NullValue(storage.TypeUnknown), storage.ClassErrorf(storage.ErrDivisionByZero, "division by zero: divide by zero error encountered")
		}
		targetScale := da.Scale()
		if db.Scale() > targetScale {
			targetScale = db.Scale()
		}
		if targetScale < 4 {
			targetScale = 4
		}
		divDec, err := da.Div(db, targetScale)
		if err != nil {
			return storage.NullValue(storage.TypeUnknown), err
		}
		return storage.DecimalValueFromDecimal(divDec), nil
	}
	if a.Type == storage.TypeInt && b.Type == storage.TypeInt {
		if b.IVal == 0 {
			return storage.NullValue(storage.TypeUnknown), storage.ClassErrorf(storage.ErrDivisionByZero, "division by zero: divide by zero error encountered")
		}
		if a.IVal == math.MinInt64 && b.IVal == -1 {
			return storage.NullValue(storage.TypeUnknown), storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error: bigint out of range")
		}
		return storage.IntValue(a.IVal / b.IVal), nil
	}
	n1, ok1 := toFloatNum(a)
	n2, ok2 := toFloatNum(b)
	if !ok1 || !ok2 {
		return storage.NullValue(storage.TypeUnknown), fmt.Errorf("conversion failed when converting varchar value to numeric: invalid input syntax")
	}
	if n2 == 0 {
		return storage.NullValue(storage.TypeUnknown), storage.ClassErrorf(storage.ErrDivisionByZero, "division by zero: divide by zero error encountered")
	}
	return floatToStorageNum(n1 / n2), nil
}

func storageIntDiv(a, b storage.Value) (storage.Value, error) {
	if a.IsNull || b.IsNull {
		return storage.NullValue(storage.TypeUnknown), nil
	}
	n1, ok1 := toFloatNum(a)
	n2, ok2 := toFloatNum(b)
	if !ok1 || !ok2 {
		return storage.NullValue(storage.TypeUnknown), fmt.Errorf("conversion failed when converting varchar value to numeric: invalid input syntax")
	}
	i1 := int64(n1)
	i2 := int64(n2)
	if i2 == 0 {
		return storage.NullValue(storage.TypeUnknown), storage.ClassErrorf(storage.ErrDivisionByZero, "divide by zero error encountered")
	}
	if i1 == math.MinInt64 && i2 == -1 {
		return storage.NullValue(storage.TypeUnknown), storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error encountered")
	}
	return storage.IntValue(i1 / i2), nil
}

func storageMod(a, b storage.Value) (storage.Value, error) {
	if a.IsNull || b.IsNull {
		return storage.NullValue(storage.TypeUnknown), nil
	}
	n1, ok1 := toFloatNum(a)
	n2, ok2 := toFloatNum(b)
	if !ok1 || !ok2 {
		return storage.NullValue(storage.TypeUnknown), fmt.Errorf("conversion failed when converting varchar value to numeric: invalid input syntax")
	}
	i1 := int64(n1)
	i2 := int64(n2)
	if i2 == 0 {
		return storage.NullValue(storage.TypeUnknown), storage.ClassErrorf(storage.ErrDivisionByZero, "divide by zero error encountered")
	}
	if i1 == math.MinInt64 && i2 == -1 {
		return storage.IntValue(0), nil
	}
	return storage.IntValue(i1 % i2), nil
}

func floatToStorageNum(f float64) storage.Value {
	if f == math.Trunc(f) && f >= float64(math.MinInt64) && f < float64(math.MaxInt64) {
		return storage.IntValue(int64(f))
	}
	return storage.FloatValue(f)
}

func storageNegErr(a storage.Value) (storage.Value, error) {
	if a.IsNull {
		return a, nil
	}
	if a.Type == storage.TypeInt {
		if a.IVal == math.MinInt64 {
			return storage.NullValue(storage.TypeUnknown), storage.ClassErrorf(storage.ErrArithmeticOverflow, "arithmetic overflow error: bigint out of range")
		}
		return storage.IntValue(-a.IVal), nil
	}
	if a.Type == storage.TypeDecimal {
		return storage.DecimalValueFromDecimal(a.Decimal().Neg()), nil
	}
	if n, ok := toFloatNum(a); ok {
		return floatToStorageNum(-n), nil
	}
	return a, nil
}

func storageEq(a, b storage.Value) bool {
	return storageEqCS(a, b, false)
}

func storageEqCS(a, b storage.Value, cs bool) bool {
	if a.IsNull && b.IsNull {
		return true
	}
	if a.IsNull || b.IsNull {
		return false
	}
	if a.Type == storage.TypeBool || b.Type == storage.TypeBool {
		if b1, okB1 := storage.ToBoolValue(a); okB1 {
			if b2, okB2 := storage.ToBoolValue(b); okB2 {
				return b1 == b2
			}
		}
	}
	n1, ok1 := toFloatNum(a)
	n2, ok2 := toFloatNum(b)
	if ok1 && ok2 {
		return n1 == n2
	}
	if a.Type == storage.TypeBinary && b.Type == storage.TypeBinary {
		return bytes.Equal(a.Bytes(), b.Bytes())
	}
	s1 := strings.TrimRight(valToString(a), " ")
	s2 := strings.TrimRight(valToString(b), " ")
	if (strings.HasPrefix(s1, "0x") || strings.HasPrefix(s1, "0X")) &&
		(strings.HasPrefix(s2, "0x") || strings.HasPrefix(s2, "0X")) {
		return strings.EqualFold(s1, s2)
	}
	if a.Type == storage.TypeUUID || b.Type == storage.TypeUUID {
		return strings.EqualFold(s1, s2)
	}
	if cs {
		return s1 == s2
	}
	return strings.EqualFold(s1, s2)
}

func storageLt(a, b storage.Value) bool {
	if a.IsNull || b.IsNull {
		return false
	}
	n1, ok1 := toFloatNum(a)
	n2, ok2 := toFloatNum(b)
	if ok1 && ok2 {
		return n1 < n2
	}
	return strings.TrimRight(valToString(a), " ") < strings.TrimRight(valToString(b), " ")
}

func storageLte(a, b storage.Value) bool {
	if a.IsNull || b.IsNull {
		return false
	}
	n1, ok1 := toFloatNum(a)
	n2, ok2 := toFloatNum(b)
	if ok1 && ok2 {
		return n1 <= n2
	}
	return strings.TrimRight(valToString(a), " ") <= strings.TrimRight(valToString(b), " ")
}

func storageGt(a, b storage.Value) bool {
	if a.IsNull || b.IsNull {
		return false
	}
	n1, ok1 := toFloatNum(a)
	n2, ok2 := toFloatNum(b)
	if ok1 && ok2 {
		return n1 > n2
	}
	return strings.TrimRight(valToString(a), " ") > strings.TrimRight(valToString(b), " ")
}

func storageGte(a, b storage.Value) bool {
	if a.IsNull || b.IsNull {
		return false
	}
	n1, ok1 := toFloatNum(a)
	n2, ok2 := toFloatNum(b)
	if ok1 && ok2 {
		return n1 >= n2
	}
	return strings.TrimRight(valToString(a), " ") >= strings.TrimRight(valToString(b), " ")
}

func toFloatNum(v storage.Value) (float64, bool) {
	if v.IsNull {
		return 0, false
	}
	switch v.Type {
	case storage.TypeInt:
		return float64(v.IVal), true
	case storage.TypeFloat, storage.TypeReal:
		return v.FVal, true
	case storage.TypeDecimal:
		return v.Decimal().Float64(), true
	case storage.TypeBool:
		if v.BVal {
			return 1, true
		}
		return 0, true
	case storage.TypeVarChar:
		if f, err := strconv.ParseFloat(v.SVal, 64); err == nil {
			return f, true
		}
	}
	return 0, false
}

func isTruthy(v storage.Value) bool {
	if v.IsNull {
		return false
	}
	switch v.Type {
	case storage.TypeBool:
		return v.BVal
	case storage.TypeInt:
		return v.IVal != 0
	case storage.TypeFloat, storage.TypeReal, storage.TypeDecimal:
		return v.FVal != 0
	case storage.TypeVarChar:
		return len(v.SVal) > 0 && !strings.EqualFold(v.SVal, "false") && v.SVal != "0"
	default:
		return true
	}
}

func valToString(v storage.Value) string {
	if v.IsNull {
		return "NULL"
	}
	switch v.Type {
	case storage.TypeInt:
		return strconv.FormatInt(v.IVal, 10)
	case storage.TypeFloat, storage.TypeReal:
		return strconv.FormatFloat(v.FVal, 'f', -1, 64)
	case storage.TypeBool:
		return strconv.FormatBool(v.BVal)
	case storage.TypeDate:
		return v.TVal.Format("2006-01-02")
	case storage.TypeDateTime:
		return v.TVal.Format("2006-01-02 15:04:05")
	default:
		return v.SVal
	}
}

func valToAny(v storage.Value) any {
	if v.IsNull {
		return nil
	}
	switch v.Type {
	case storage.TypeInt:
		return v.IVal
	case storage.TypeFloat, storage.TypeReal:
		return v.FVal
	case storage.TypeBool:
		return v.BVal
	case storage.TypeDate, storage.TypeDateTime:
		return v.TVal
	case storage.TypeBinary:
		return v.Interface()
	case storage.TypeDecimal:
		return v.Decimal()
	default:
		return v.SVal
	}
}

func toStorageValue(v any) storage.Value {
	if v == nil {
		return storage.NullValue(storage.TypeUnknown)
	}
	switch val := v.(type) {
	case storage.Value:
		return val
	case storage.Decimal:
		return storage.DecimalValueFromDecimal(val)
	case *storage.Decimal:
		if val != nil {
			return storage.DecimalValueFromDecimal(*val)
		}
		return storage.NullValue(storage.TypeDecimal)
	case int64:
		return storage.IntValue(val)
	case int:
		return storage.IntValue(int64(val))
	case float64:
		if val == math.Trunc(val) && val >= float64(math.MinInt64) && val < float64(math.MaxInt64) {
			return storage.Value{Type: storage.TypeInt, IVal: int64(val), FVal: val}
		}
		return storage.FloatValue(val)
	case float32:
		return storage.RealValue(val)
	case string:
		return storage.StringValue(val)
	case bool:
		return storage.BoolValue(val)
	case []byte:
		return storage.BinaryValue(val)
	case time.Time:
		return storage.DateTimeValue(val)
	default:
		return storage.StringValue(fmt.Sprintf("%v", v))
	}
}

func recordToMap(rec storage.Record) map[string]any {
	if rec == nil {
		return nil
	}
	m := make(map[string]any, len(rec))
	for k, v := range rec {
		if strings.HasPrefix(k, "_") {
			continue
		}
		m[k] = valToAny(v)
	}
	return m
}

func matchLike(str, pattern, escape string) bool {
	return sqlutil.MatchLikeEscape(pattern, str, escape, true)
}

func isTransientTable(name string) bool {
	lower := strings.ToLower(name)
	return lower == "inserted" || lower == "deleted"
}

func hashScript(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func cleanSymbol(name string) string {
	name = strings.TrimSpace(name)
	if strings.HasPrefix(name, "@@") {
		return name
	}
	name = strings.TrimPrefix(name, "@")
	if strings.IndexByte(name, '.') == -1 && strings.IndexByte(name, '[') == -1 && strings.IndexByte(name, '"') == -1 && strings.IndexByte(name, '`') == -1 {
		return name
	}
	cleaned := proc.CleanSchemaPrefix(name)
	if dot := strings.IndexByte(cleaned, '.'); dot != -1 {
		lower := strings.ToLower(cleaned[:dot+1])
		if lower == "sys." || lower == "information_schema." || lower == "pg_catalog." || lower == "system." {
			return cleaned
		}
		return cleaned[strings.LastIndexByte(cleaned, '.')+1:]
	}
	return cleaned
}

var pointLookupDisallowedKeywords = []string{
	"AND", "OR", "LIKE", "IN", "BETWEEN",
}

func tryPointLookup(tx storage.Transaction, qInfo *planner.QueryInfo, schema *storage.TableSchema) ([]map[string]any, []string, bool) {
	if qInfo.LimitCount == 0 || qInfo.OffsetCount > 0 {
		return nil, nil, false
	}
	where := strings.TrimSpace(qInfo.WhereClause)
	if where == "" {
		return nil, nil, false
	}
	for _, kw := range pointLookupDisallowedKeywords {
		if sqlutil.ContainsKeyword(where, kw, true) {
			return nil, nil, false
		}
	}
	if sqlutil.FindTopLevelChar(where, '<') != -1 ||
		sqlutil.FindTopLevelChar(where, '>') != -1 ||
		sqlutil.FindTopLevelChar(where, '!') != -1 {
		return nil, nil, false
	}

	eqIdx := sqlutil.FindTopLevelChar(where, '=')
	if eqIdx == -1 {
		return nil, nil, false
	}
	if sqlutil.FindTopLevelChar(where[eqIdx+1:], '=') != -1 {
		return nil, nil, false
	}

	colPart := strings.TrimSpace(where[:eqIdx])
	valPart := strings.TrimSpace(where[eqIdx+1:])

	if schema.IsCompositePK() {
		return nil, nil, false
	}

	pkCol, err := schema.PrimaryKeyColumn()
	if err != nil || pkCol == nil {
		return nil, nil, false
	}

	if !sqlutil.EqualFoldIdent(cleanSymbol(colPart), pkCol.Name) {
		if sqlutil.EqualFoldIdent(cleanSymbol(valPart), pkCol.Name) {
			colPart, valPart = valPart, colPart
		} else {
			return nil, nil, false
		}
	}

	var pkVal storage.Value
	if strings.HasPrefix(valPart, "'") && strings.HasSuffix(valPart, "'") && len(valPart) >= 2 {
		sVal := valPart[1 : len(valPart)-1]
		sVal = strings.ReplaceAll(sVal, "''", "'")
		pkVal = storage.StringValue(sVal)
	} else if iVal, err := strconv.ParseInt(valPart, 10, 64); err == nil {
		pkVal = storage.IntValue(iVal)
	} else {
		return nil, nil, false
	}

	row, err := tx.GetRow(schema.Name, pkVal)
	if err != nil {
		if errors.Is(err, storage.ErrKeyNotFound) {
			return nil, qInfo.Projections, true
		}
		return nil, nil, false
	}

	if len(row.Values) == 0 {
		return nil, qInfo.Projections, true
	}

	rowMap := make(map[string]any, len(qInfo.Projections))
	cols := make([]string, 0, len(qInfo.Projections))
	for _, proj := range qInfo.Projections {
		projTrim := strings.TrimSpace(proj)
		if projTrim == "*" {
			for i, col := range schema.Columns {
				if i < len(row.Values) {
					rowMap[col.Name] = valToAny(row.Values[i])
					cols = append(cols, col.Name)
				}
			}
			continue
		}

		expr, alias, hasAs := sqlutil.SplitAsAlias(projTrim)
		var colTarget string
		var aliasTarget string
		if hasAs {
			colTarget = cleanSymbol(expr)
			aliasTarget = cleanSymbol(alias)
		} else {
			colTarget = cleanSymbol(projTrim)
			aliasTarget = colTarget
		}

		if col, idx, ok := schema.FindColumn(colTarget); ok && idx >= 0 && idx < len(row.Values) {
			val := valToAny(row.Values[idx])
			rowMap[col.Name] = val
			if aliasTarget != "" && aliasTarget != col.Name {
				rowMap[aliasTarget] = val
			}
			cols = append(cols, aliasTarget)
		} else {
			// Cannot resolve projection via simple point lookup (e.g. expressions or functions);
			// fall back to Volcano CBO execution engine
			return nil, nil, false
		}
	}

	return []map[string]any{rowMap}, cols, true
}

func parseSpParamNames(declStr string) []string {
	declStr = strings.TrimSpace(declStr)
	if declStr == "" {
		return nil
	}
	parts := sqlutil.SplitTopLevel(declStr, ',')
	var names []string
	for _, p := range parts {
		fields := strings.Fields(strings.TrimSpace(p))
		if len(fields) > 0 && strings.HasPrefix(fields[0], "@") {
			names = append(names, fields[0])
		}
	}
	return names
}
