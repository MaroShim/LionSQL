package engine

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lionsql/pkg/proc"
	"lionsql/pkg/proc/runtime"
	"lionsql/pkg/storage"
	"lionsql/pkg/tx"
)

// SessionRollbackTimeout is the maximum duration permitted for session teardown rollback ([RULE:CleanTeardown]).
const SessionRollbackTimeout = 1500 * time.Millisecond

// PreparedStatement stores compiled bytecode and parameter definitions for repeated execution.
type PreparedStatement struct {
	Name          string
	Query         string
	Program       *proc.Program
	ParamNames    []string
	SchemaVersion uint64
}

// SessionCursor maintains stateful row iteration for server-side SQL cursors.
type SessionCursor struct {
	Name       string
	Query      string
	Columns    []string
	Rows       []map[string]any
	Pos         int // next row index to fetch (0-indexed)
	IsOpen      bool
	IsOpening   bool
	OpenGen     uint64
	EverOpened  bool // true once OPEN has been executed
	IsClosed    bool // true once CLOSE has been executed
	WithHold    bool
	Scroll     bool
	Binary     bool
	DeclaredAt time.Time
}

// EphemeralTable represents an in-memory session-isolated table (such as a materialized CTE result).
type EphemeralTable struct {
	Schema *storage.TableSchema
	Rows   []storage.Row
	Recs   []storage.Record
}

// SystemRegisters stores first-class T-SQL system register values for a client session.
type SystemRegisters struct {
	LastIdentity  int64
	ScopeIdentity int64
	RowsAffected  int64
	LastError     int64
	FetchStatus   int64
}

// Dialect represents client wire protocol and SQL semantics family.
type Dialect int

const (
	// DialectDefault is the default Microsoft T-SQL dialect (TDS, Web Studio).
	DialectDefault Dialect = iota
	// DialectTSQL is Microsoft SQL Server T-SQL dialect.
	DialectTSQL
	// DialectPostgres is PostgreSQL wire protocol v3 dialect.
	DialectPostgres
	// DialectMySQL is MySQL client compatibility dialect.
	DialectMySQL
)

// DDLUndoKind defines the undo operation kind for transactional DDL rollback.
type DDLUndoKind int

// ClientSession maintains interactive connection state: open transaction, session variables, and query cancellation context.
type ClientSession struct {
	ID              string
	InstanceID      uint64 // monotonically increasing lifecycle generation ID for session isolation
	SPID            int
	Dialect         Dialect
	SkipRowMaps     bool // When true (Wire sessions), skip allocating per-row map[string]any when Values is populated
	stateMu         sync.RWMutex // Pure leaf lock for Dialect, Database, and SkipRowMaps; never held across calls
	Session         storage.Session
	TxMgr           *tx.Manager // dedicated transaction manager and command serializer (SSOT)
	sysRegs         SystemRegisters
	arithAbort      bool // SET ARITHABORT (default: true)
	Vars            map[string]any
	LocalVars       map[string]any              // transaction-local variables (set via set_config(..., true) or SET LOCAL), wiped on COMMIT/ROLLBACK
	VarTypes        map[string]storage.DataType // @var -> declared storage data type (e.g. TypeInt)
	VarLengths      map[string]int              // @var -> max length constraint (e.g. VARCHAR(1))
	TableVars       map[string]string           // @table_var -> physical table name
	TempTableMap    map[string]string // user #temp_table name -> physical __temp_<sessionID>_tableName (SSOT)
	TempTableGen    map[string]uint64 // per-temp-table drop generation to avoid in-tx write-set collisions on recreate
	EphemeralTables map[string]*EphemeralTable // session-local in-memory ephemeral tables (e.g. materialized CTEs)
	PreparedStmts   map[string]*PreparedStatement
	nextPrepHandle  int64
	Cursors         map[string]*SessionCursor // server-side cursor state
	User               string                    // active database user principal for RBAC
	OriginalUser       string                    // original user prior to SETUSER / EXECUTE AS
	ImpersonationStack []string                  // execution context stack for nested EXECUTE AS / SETUSER / REVERT
	Database           string                    // active virtual database context (default: "master")
	QueryCtx        context.Context
	CancelFunc      context.CancelFunc
	RunningQuery    string
	QueryStartTime  time.Time
	CancelRequested bool
	IsReadOnlyFn    func() bool // reports whether the engine/host is running in read-only replica mode
	pool            *SessionPool          // bounded storage session pool for ephemeral autocommit leases
	sessInUse       bool                  // whether Session is currently leased to an active autocommit execution
	activeQueries   int                   // number of active top-level queries on this session
	closed          bool                  // whether CloseSession has been called on this session
	idleInTxTimeout time.Duration         // per-session idle_in_transaction_session_timeout override
	lastUsedAt      time.Time             // last query/transaction activity timestamp for idle session reclamation
	releaseOnDrain  func(storage.Session) // callback to release storage session when in-flight queries drain
	lastSeqVals     map[string]int64      // session-scoped sequence current values for currval()
	lastAnySeqVal   int64                 // most recent sequence value returned by nextval/setval for lastval()
	hasNextSeqVal   bool                  // whether any nextval/setval has been called in this session
	cancelMu        sync.Mutex            // dedicated lock for cooperative cancellation to avoid deadlocks with cs.Mu
	Mu              sync.Mutex
}

// IdleInTxTimeout returns the session-specific idle transaction timeout, or defaultTTL if not explicitly configured.
func (cs *ClientSession) IdleInTxTimeout(defaultTTL time.Duration) time.Duration {
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	if cs.idleInTxTimeout > 0 {
		return cs.idleInTxTimeout
	}
	return defaultTTL
}

// SetIdleInTxTimeout sets the session-specific idle transaction timeout.
func (cs *ClientSession) SetIdleInTxTimeout(d time.Duration) {
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	cs.idleInTxTimeout = d
}

// SetLastUsedAtForTest overrides lastUsedAt for deterministic time-travel testing.
func (cs *ClientSession) SetLastUsedAtForTest(t time.Time) {
	if cs == nil {
		return
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	cs.lastUsedAt = t
}

// checkAndDrainClosedLocked checks whether the session was marked closed while queries were in-flight,
// and if all queries have completed, detaches the session and returns a drain callback that rolls back
// any active transaction via TxMgr (SSOT) outside cs.Mu before releasing the storage session.
// MUST be called while holding cs.Mu; the returned drainFn MUST be invoked after cs.Mu.Unlock().
func (cs *ClientSession) checkAndDrainClosedLocked(txMgrLocked bool) (storage.Session, func(storage.Session)) {
	if cs.closed && cs.activeQueries <= 0 && !cs.sessInUse {
		txMgr := cs.TxMgr
		rawTx := cs.Tx()
		drainSess := cs.Session
		origDrainFn := cs.releaseOnDrain
		cs.Session = nil
		cs.releaseOnDrain = nil
		if txMgr == nil && rawTx == nil && origDrainFn == nil {
			return nil, nil
		}
		return drainSess, func(s storage.Session) {
			if txMgr != nil {
				if !txMgrLocked {
					txMgr.Lock()
				}
				ctx, cancel := context.WithTimeout(context.Background(), SessionRollbackTimeout)
				_ = txMgr.Rollback(ctx)
				cancel()
				txMgr.SetSession(nil)
				if !txMgrLocked {
					txMgr.Unlock()
				}
			} else if rawTx != nil {
				_ = rawTx.Rollback()
			}
			if origDrainFn != nil {
				origDrainFn(s)
			}
		}
	}
	return nil, nil
}

func (cs *ClientSession) beginActiveQueryLocked() error {
	if cs.closed {
		return fmt.Errorf("session is closed")
	}
	cs.activeQueries++
	return nil
}

func (cs *ClientSession) endActiveQuery() {
	cs.Mu.Lock()
	cs.activeQueries--
	if cs.activeQueries < 0 {
		cs.activeQueries = 0
	}
	cs.lastUsedAt = time.Now()
	drainSess, drainFn := cs.checkAndDrainClosedLocked(false)
	cs.Mu.Unlock()
	if drainFn != nil {
		drainFn(drainSess)
	}
}

// GetQueryContext safely returns the active query context for this session, or context.Background() if none is set.
func (cs *ClientSession) GetQueryContext() context.Context {
	if cs == nil {
		return context.Background()
	}
	cs.Mu.Lock()
	ctx := cs.QueryCtx
	cs.Mu.Unlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

// SetVarTypeLocked records the declared DataType of a variable. MUST be called with cs.Mu held.
func (cs *ClientSession) SetVarTypeLocked(name string, dt storage.DataType) {
	if cs.VarTypes == nil {
		cs.VarTypes = make(map[string]storage.DataType)
	}
	clean := strings.TrimPrefix(name, "@")
	lower := strings.ToLower(clean)
	cs.VarTypes["@"+clean] = dt
	cs.VarTypes[clean] = dt
	cs.VarTypes["@"+lower] = dt
	cs.VarTypes[lower] = dt
}

// CoerceAndSetVarLocked coerces val according to the variable's declared DataType (if any)
// and length constraint, storing it across canonical aliases. MUST be called with cs.Mu held.
func (cs *ClientSession) CoerceAndSetVarLocked(name string, val any) error {
	if cs.Vars == nil {
		cs.Vars = make(map[string]any)
	}
	clean := strings.TrimPrefix(name, "@")
	lower := strings.ToLower(clean)

	var dt storage.DataType = storage.TypeUnknown
	if cs.VarTypes != nil {
		if t, ok := cs.VarTypes["@"+lower]; ok {
			dt = t
		} else if t, ok := cs.VarTypes[lower]; ok {
			dt = t
		}
	}

	if dt != storage.TypeUnknown && val != nil {
		coerced, err := coerceAnyToDataType(val, dt)
		if err != nil {
			return err
		}
		val = coerced
	}

	if maxLen, ok := cs.VarLengths["@"+lower]; ok && maxLen > 0 {
		if sVal, ok := val.(string); ok && len(sVal) > maxLen {
			val = sVal[:maxLen]
		}
	} else if maxLen, ok := cs.VarLengths[lower]; ok && maxLen > 0 {
		if sVal, ok := val.(string); ok && len(sVal) > maxLen {
			val = sVal[:maxLen]
		}
	}

	cs.Vars["@"+clean] = val
	cs.Vars[clean] = val
	cs.Vars["@"+lower] = val
	cs.Vars[lower] = val
	return nil
}

// CoerceAndSetVar is a thread-safe wrapper around CoerceAndSetVarLocked.
func (cs *ClientSession) CoerceAndSetVar(name string, val any) error {
	if cs == nil {
		return nil
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	return cs.CoerceAndSetVarLocked(name, val)
}

func coerceAnyToDataType(val any, dt storage.DataType) (any, error) {
	if val == nil {
		return nil, nil
	}
	if sv, ok := val.(storage.Value); ok {
		if sv.IsNull {
			return nil, nil
		}
		val = sv.Interface()
	}
	switch dt {
	case storage.TypeInt:
		switch v := val.(type) {
		case int:
			return int64(v), nil
		case int8:
			return int64(v), nil
		case int16:
			return int64(v), nil
		case int32:
			return int64(v), nil
		case int64:
			return v, nil
		case uint:
			return int64(v), nil
		case uint8:
			return int64(v), nil
		case uint16:
			return int64(v), nil
		case uint32:
			return int64(v), nil
		case uint64:
			return int64(v), nil
		case float32:
			return int64(v), nil
		case float64:
			return int64(v), nil
		case bool:
			if v {
				return int64(1), nil
			}
			return int64(0), nil
		case storage.Decimal:
			return v.Int64(), nil
		case *storage.Decimal:
			if v != nil {
				return v.Int64(), nil
			}
			return int64(0), nil
		case string:
			s := strings.TrimSpace(v)
			if i, err := strconv.ParseInt(s, 10, 64); err == nil {
				return i, nil
			}
			return nil, fmt.Errorf("%w: conversion failed when converting the varchar value %q to data type int", storage.ErrInvalidDataType, v)
		default:
			return nil, fmt.Errorf("%w: cannot convert value of type %T to int", storage.ErrInvalidDataType, val)
		}
	case storage.TypeFloat, storage.TypeReal:
		switch v := val.(type) {
		case float32:
			if dt == storage.TypeReal {
				return v, nil
			}
			return float64(v), nil
		case float64:
			if dt == storage.TypeReal {
				return float32(v), nil
			}
			return v, nil
		case int:
			return float64(v), nil
		case int64:
			return float64(v), nil
		case storage.Decimal:
			if dt == storage.TypeReal {
				return float32(v.Float64()), nil
			}
			return v.Float64(), nil
		case *storage.Decimal:
			if v != nil {
				if dt == storage.TypeReal {
					return float32(v.Float64()), nil
				}
				return v.Float64(), nil
			}
			return float64(0), nil
		case string:
			if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
				if dt == storage.TypeReal {
					return float32(f), nil
				}
				return f, nil
			}
			return nil, fmt.Errorf("%w: conversion failed when converting the varchar value %q to float/real", storage.ErrInvalidDataType, v)
		default:
			return nil, fmt.Errorf("%w: cannot convert value of type %T to float/real", storage.ErrInvalidDataType, val)
		}
	case storage.TypeDecimal:
		switch v := val.(type) {
		case storage.Decimal:
			return v, nil
		case *storage.Decimal:
			if v != nil {
				return *v, nil
			}
			return storage.ZeroDecimal(0), nil
		case int:
			return storage.NewDecimalFromInt(int64(v), 0), nil
		case int64:
			return storage.NewDecimalFromInt(v, 0), nil
		case float64:
			return storage.NewDecimalFromFloat(v, 4), nil
		case string:
			if dec, err := storage.ParseDecimal(v); err == nil {
				return dec, nil
			}
			return nil, fmt.Errorf("%w: conversion failed when converting the varchar value %q to decimal", storage.ErrInvalidDataType, v)
		default:
			return nil, fmt.Errorf("%w: cannot convert value of type %T to decimal", storage.ErrInvalidDataType, val)
		}
	case storage.TypeBool:
		switch v := val.(type) {
		case bool:
			return v, nil
		case int:
			return v != 0, nil
		case int64:
			return v != 0, nil
		case float64:
			return v != 0, nil
		case string:
			s := strings.Trim(strings.TrimSpace(v), "'\"")
			if strings.EqualFold(s, "true") || s == "1" {
				return true, nil
			}
			if strings.EqualFold(s, "false") || s == "0" {
				return false, nil
			}
			return nil, fmt.Errorf("%w: conversion failed when converting the varchar value %q to bit/boolean", storage.ErrInvalidDataType, v)
		default:
			return nil, fmt.Errorf("%w: cannot convert value of type %T to bit/boolean", storage.ErrInvalidDataType, val)
		}
	case storage.TypeVarChar:
		switch v := val.(type) {
		case string:
			return v, nil
		case []byte:
			return string(v), nil
		default:
			return fmt.Sprintf("%v", v), nil
		}
	default:
		return val, nil
	}
}

// GetUser safely returns the active database user principal under cs.Mu.
func (cs *ClientSession) GetUser() string {
	if cs == nil {
		return ""
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	return cs.User
}

// GetShadowCatalog returns the active transaction's ShadowCatalog overlay, or nil if none.
func (cs *ClientSession) GetShadowCatalog() *tx.ShadowCatalog {
	if cs == nil || cs.TxMgr == nil {
		return nil
	}
	ctx := cs.TxMgr.Current()
	if ctx == nil {
		return nil
	}
	return ctx.ShadowCatalog
}

// HasCancelFunc reports whether an active statement cancellation function is set under cancelMu.
func (cs *ClientSession) HasCancelFunc() bool {
	if cs == nil {
		return false
	}
	cs.cancelMu.Lock()
	has := cs.CancelFunc != nil
	cs.cancelMu.Unlock()
	return has
}

// SetCancel sets the active statement cancellation function under cancelMu.
func (cs *ClientSession) SetCancel(cancel context.CancelFunc) {
	if cs == nil {
		return
	}
	cs.cancelMu.Lock()
	cs.CancelFunc = cancel
	cs.CancelRequested = false
	cs.cancelMu.Unlock()
}

// ClearCancel resets the active cancellation function under cancelMu.
func (cs *ClientSession) ClearCancel() {
	if cs == nil {
		return
	}
	cs.cancelMu.Lock()
	cs.CancelFunc = nil
	cs.cancelMu.Unlock()
}

// IsCancelRequested safely reports whether statement cancellation was requested.
func (cs *ClientSession) IsCancelRequested() bool {
	if cs == nil {
		return false
	}
	cs.cancelMu.Lock()
	req := cs.CancelRequested
	cs.cancelMu.Unlock()
	return req
}

// CancelQuery invokes the active statement cancelFunc without holding cs.Mu.
func (cs *ClientSession) CancelQuery() bool {
	if cs == nil {
		return false
	}
	cs.cancelMu.Lock()
	defer cs.cancelMu.Unlock()
	if cs.CancelFunc != nil {
		cs.CancelRequested = true
		cs.CancelFunc()
		return true
	}
	return false
}

// isReadOnlyLocked returns true if the session or host node was configured as read-only.
// Caller must hold cs.Mu.
func (cs *ClientSession) isReadOnlyLocked() bool {
	if cs == nil {
		return false
	}
	if cs.IsReadOnlyFn != nil && cs.IsReadOnlyFn() {
		return true
	}
	if cs.TxMgr != nil && cs.TxMgr.IsReadOnly() {
		return true
	}
	return false
}

// IsReadOnly returns true if the session or host node was configured as read-only.
func (cs *ClientSession) IsReadOnly() bool {
	if cs == nil {
		return false
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	return cs.isReadOnlyLocked()
}

// SetReadOnly updates the read-only policy on the session and its transaction manager.
func (cs *ClientSession) SetReadOnly(ro bool) {
	if cs == nil {
		return
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	if cs.TxMgr != nil {
		cs.TxMgr.SetReadOnly(ro)
	}
}

// Isolation returns the active transaction isolation level.
func (cs *ClientSession) Isolation() tx.IsolationLevel {
	if cs == nil {
		return tx.ReadCommitted
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	if cs.TxMgr != nil {
		return cs.TxMgr.Isolation()
	}
	return tx.ReadCommitted
}

// SetIsolation updates the active transaction isolation level.
func (cs *ClientSession) SetIsolation(lvl tx.IsolationLevel) {
	if cs == nil {
		return
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	if cs.TxMgr != nil {
		cs.TxMgr.SetIsolation(lvl)
	}
}

// TxOptions returns the configured transaction options for this session.
func (cs *ClientSession) TxOptions() storage.TxOptions {
	return storage.TxOptions{
		ReadOnly: cs.IsReadOnly(),
	}
}

// GetQueryTimeout returns the configured query or statement timeout for this session.
func (cs *ClientSession) GetQueryTimeout() time.Duration {
	if cs == nil {
		return 0
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()

	if v, ok := cs.Vars["query_timeout"]; ok && v != nil {
		return parseTimeoutDurationVal(v)
	} else if v, ok := cs.Vars["statement_timeout"]; ok && v != nil {
		return parseTimeoutDurationVal(v)
	}
	return 0
}

func parseTimeoutDurationVal(v any) time.Duration {
	switch val := v.(type) {
	case int:
		if val > 0 {
			return time.Duration(val) * time.Millisecond
		}
	case int64:
		if val > 0 {
			return time.Duration(val) * time.Millisecond
		}
	case float64:
		if val > 0 {
			return time.Duration(val) * time.Millisecond
		}
	case string:
		if d, err := ParseTimeoutDuration(val); err == nil && d > 0 {
			return d
		}
	case time.Duration:
		if val > 0 {
			return val
		}
	}
	return 0
}

// MangleSessionIDForIdent converts an arbitrary session ID into a safe, collision-free SQL identifier.
// Rule:
// 1. Alphanumeric [a-zA-Z0-9] characters are preserved as-is.
// 2. All other characters (including '_' and '-') are encoded as '_' followed by 2 lowercase hex digits.
// This guarantees an injective (1-to-1) mapping with zero collisions and 100% valid SQL identifier tokens.
func MangleSessionIDForIdent(sessID string) string {
	if sessID == "" {
		return "default"
	}
	var b strings.Builder
	for i := 0; i < len(sessID); i++ {
		ch := sessID[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') {
			b.WriteByte(ch)
		} else {
			b.WriteByte('_')
			b.WriteString(fmt.Sprintf("%02x", ch))
		}
	}
	return b.String()
}

// ResolveTempTableName returns the physical table name for a session-scoped temporary table without registering it.
// If it is not a local temporary table (e.g. ##global_temp, or ordinary table), it returns the input unchanged.
func (cs *ClientSession) ResolveTempTableName(tbl string) string {
	if cs == nil {
		return tbl
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	lower := strings.ToLower(tbl)
	if cs.TempTableMap != nil {
		if phys, exists := cs.TempTableMap[lower]; exists {
			return phys
		}
	}
	if !strings.HasPrefix(tbl, "#") || strings.HasPrefix(tbl, "##") || strings.HasPrefix(tbl, "#__") {
		return tbl
	}
	// Deterministically compute mangled physical name without phantom registration
	clean := strings.TrimPrefix(lower, "#")
	sessID := MangleSessionIDForIdent(cs.ID)
	if gen := cs.TempTableGen[clean]; gen > 0 {
		return fmt.Sprintf("__temp_%s_g%d_%s", sessID, gen, clean)
	}
	return fmt.Sprintf("__temp_%s_%s", sessID, clean)
}

func stripTempGenPrefix(s string) string {
	if len(s) < 3 || s[0] != 'g' {
		return s
	}
	i := 1
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i > 1 && i < len(s) && s[i] == '_' {
		return s[i+1:]
	}
	return s
}

// RegisterTempTable registers a newly created local temporary table (either #name, __temp_<sessID>_<name>, or bare temp table name).
func (cs *ClientSession) RegisterTempTable(tbl string) string {
	if cs == nil {
		return tbl
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	if cs.TempTableMap == nil {
		cs.TempTableMap = make(map[string]string)
	}
	sessID := MangleSessionIDForIdent(cs.ID)
	prefix := fmt.Sprintf("__temp_%s_", strings.ToLower(sessID))
	lower := strings.ToLower(tbl)
	var userKey, phys string
	if strings.HasPrefix(lower, prefix) {
		clean := stripTempGenPrefix(strings.TrimPrefix(lower, prefix))
		userKey = "#" + clean
		phys = lower
	} else if strings.HasPrefix(lower, "#") && !strings.HasPrefix(lower, "##") && !strings.HasPrefix(lower, "#__") {
		userKey = lower
		clean := strings.TrimPrefix(lower, "#")
		if gen := cs.TempTableGen[clean]; gen > 0 {
			phys = fmt.Sprintf("__temp_%s_g%d_%s", sessID, gen, clean)
		} else {
			phys = fmt.Sprintf("__temp_%s_%s", sessID, clean)
		}
	} else {
		// Bare temporary table name (e.g. Postgres CREATE TEMP TABLE tbl)
		userKey = lower
		if gen := cs.TempTableGen[lower]; gen > 0 {
			phys = fmt.Sprintf("__temp_%s_g%d_%s", sessID, gen, lower)
		} else {
			phys = fmt.Sprintf("__temp_%s_%s", sessID, lower)
		}
	}
	cs.TempTableMap[userKey] = phys
	return phys
}

// GetTempTablePhysical returns the registered physical table name for a local #temp table if registered.
func (cs *ClientSession) GetTempTablePhysical(tbl string) (string, bool) {
	if cs == nil || strings.HasPrefix(tbl, "##") || strings.HasPrefix(tbl, "#__") {
		return tbl, false
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	if cs.TempTableMap == nil {
		return "", false
	}
	lower := strings.ToLower(tbl)
	if phys, exists := cs.TempTableMap[lower]; exists {
		return phys, true
	}
	if !strings.HasPrefix(lower, "#") {
		if phys, exists := cs.TempTableMap["#"+lower]; exists {
			return phys, true
		}
	} else {
		if phys, exists := cs.TempTableMap[strings.TrimPrefix(lower, "#")]; exists {
			return phys, true
		}
	}
	return "", false
}

// UnregisterTempTable unregisters a dropped local temporary table.
func (cs *ClientSession) UnregisterTempTable(tbl string) {
	if cs == nil {
		return
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	if cs.TempTableMap == nil {
		return
	}
	lower := strings.ToLower(tbl)
	sessID := MangleSessionIDForIdent(cs.ID)
	prefix := fmt.Sprintf("__temp_%s_", strings.ToLower(sessID))
	if cs.TempTableGen == nil {
		cs.TempTableGen = make(map[string]uint64)
	}
	if strings.HasPrefix(lower, prefix) {
		clean := stripTempGenPrefix(strings.TrimPrefix(lower, prefix))
		delete(cs.TempTableMap, "#"+clean)
		delete(cs.TempTableMap, clean)
		cs.TempTableGen[clean]++
		return
	}
	clean := strings.TrimPrefix(lower, "#")
	delete(cs.TempTableMap, lower)
	delete(cs.TempTableMap, "#"+clean)
	delete(cs.TempTableMap, clean)
	cs.TempTableGen[clean]++
}

// RegisterTableVar associates a table variable name (e.g. "@tbl") with its physical storage table name.
func (cs *ClientSession) RegisterTableVar(name, phys string) {
	if cs == nil {
		return
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	if cs.TableVars == nil {
		cs.TableVars = make(map[string]string)
	}
	clean := "@" + strings.TrimPrefix(strings.ToLower(name), "@")
	cs.TableVars[clean] = phys
}

// GetTableVarPhysical returns the physical storage table name for a table variable if registered.
func (cs *ClientSession) GetTableVarPhysical(name string) (string, bool) {
	if cs == nil {
		return "", false
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	if cs.TableVars == nil {
		return "", false
	}
	clean := "@" + strings.TrimPrefix(strings.ToLower(name), "@")
	phys, exists := cs.TableVars[clean]
	return phys, exists
}

// drainStorageTablesToDropLocked extracts all unique physical table names from TableVars and TempTableMap,
// resets session-scoped temporary objects (TableVars, TempTableMap, EphemeralTables, PreparedStmts, Cursors),
// and returns the physical table names to drop. Caller must hold cs.Mu.
func (cs *ClientSession) drainStorageTablesToDropLocked() []string {
	if cs == nil {
		return nil
	}
	totalCap := len(cs.TableVars) + len(cs.TempTableMap)
	if totalCap == 0 {
		cs.EphemeralTables = nil
		cs.PreparedStmts = nil
		if cs.Cursors != nil {
			clear(cs.Cursors)
		}
		return nil
	}
	seen := make(map[string]struct{}, totalCap)
	toDrop := make([]string, 0, totalCap)

	for _, phys := range cs.TableVars {
		if _, ok := seen[phys]; !ok {
			seen[phys] = struct{}{}
			toDrop = append(toDrop, phys)
		}
	}
	for _, phys := range cs.TempTableMap {
		if _, ok := seen[phys]; !ok {
			seen[phys] = struct{}{}
			toDrop = append(toDrop, phys)
		}
	}

	cs.TableVars = nil
	cs.TempTableMap = nil
	cs.EphemeralTables = nil
	cs.PreparedStmts = nil
	if cs.Cursors != nil {
		clear(cs.Cursors)
	}
	return toDrop
}

// drainTempTablesOnlyLocked extracts all unique physical table names from TableVars, TempTableMap, and EphemeralTables,
// resets only those temporary table collections, and leaves PreparedStmts and Cursors intact. Caller must hold cs.Mu.
func (cs *ClientSession) drainTempTablesOnlyLocked() []string {
	if cs == nil {
		return nil
	}
	totalCap := len(cs.TableVars) + len(cs.TempTableMap)
	if totalCap == 0 {
		cs.EphemeralTables = nil
		return nil
	}
	seen := make(map[string]struct{}, totalCap)
	toDrop := make([]string, 0, totalCap)

	for _, phys := range cs.TableVars {
		if _, ok := seen[phys]; !ok {
			seen[phys] = struct{}{}
			toDrop = append(toDrop, phys)
		}
	}
	for _, phys := range cs.TempTableMap {
		if _, ok := seen[phys]; !ok {
			seen[phys] = struct{}{}
			toDrop = append(toDrop, phys)
		}
	}

	cs.TableVars = nil
	cs.TempTableMap = nil
	cs.EphemeralTables = nil
	return toDrop
}

// DrainStorageTablesToDrop safely locks the session, extracts all registered temporary storage table names,
// resets ephemeral session objects, and returns the physical table names to drop.
func (cs *ClientSession) DrainStorageTablesToDrop() []string {
	if cs == nil {
		return nil
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	return cs.drainStorageTablesToDropLocked()
}

// TempTablePhysicalNames returns a slice of all unique physical table names currently registered for this session.
func (cs *ClientSession) TempTablePhysicalNames() []string {
	if cs == nil {
		return nil
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	if len(cs.TempTableMap) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(cs.TempTableMap))
	physList := make([]string, 0, len(cs.TempTableMap))
	for _, phys := range cs.TempTableMap {
		if _, ok := seen[phys]; !ok {
			seen[phys] = struct{}{}
			physList = append(physList, phys)
		}
	}
	return physList
}

// IsTxFailed reports whether the session's active transaction has aborted ('E' status in PGWire).
func (cs *ClientSession) IsTxFailed() bool {
	if cs == nil || cs.TxMgr == nil {
		return false
	}
	return cs.TxMgr.IsInError()
}

// MarkTxFailed marks the session's active transaction as aborted after an execution failure.
func (cs *ClientSession) MarkTxFailed() {
	if cs == nil || cs.TxMgr == nil {
		return
	}
	cs.TxMgr.SetInError(errors.New("transaction aborted by execution failure"))
}

// ClearTxFailed resets the transaction aborted status.
func (cs *ClientSession) ClearTxFailed() {
	if cs == nil || cs.TxMgr == nil {
		return
	}
	cs.TxMgr.ClearInError()
}

// TranCount returns the transaction nesting depth (T-SQL @@TRANCOUNT).
func (cs *ClientSession) TranCount() int {
	if cs == nil || cs.TxMgr == nil {
		return 0
	}
	return cs.TxMgr.NestLevel()
}

// TranCountVal returns the transaction nesting depth (alias for TranCount).
func (cs *ClientSession) TranCountVal() int {
	return cs.TranCount()
}

// IncTranCount increments the transaction nesting depth.
func (cs *ClientSession) IncTranCount() int {
	if cs == nil || cs.TxMgr == nil {
		return 0
	}
	return cs.TxMgr.IncNestLevel()
}

// DecTranCount decrements the transaction nesting depth.
func (cs *ClientSession) DecTranCount() int {
	if cs == nil || cs.TxMgr == nil {
		return 0
	}
	return cs.TxMgr.DecNestLevel()
}

// ResetTranCount resets the transaction nesting depth to 0.
func (cs *ClientSession) ResetTranCount() {
	if cs == nil || cs.TxMgr == nil {
		return
	}
	cs.TxMgr.SetNestLevel(0)
}

// InTransaction reports whether the session is currently in an active transaction block.
func (cs *ClientSession) InTransaction() bool {
	if cs == nil || cs.TxMgr == nil {
		return false
	}
	return cs.TxMgr.InTransaction()
}

// Tx returns the active storage transaction if one is open, or nil if none.
// All transaction state is strictly mediated via cs.TxMgr (SSOT).
func (cs *ClientSession) Tx() storage.Transaction {
	if cs == nil || cs.TxMgr == nil {
		return nil
	}
	stx := cs.TxMgr.ActiveStorageTx()
	if stx == nil {
		return nil
	}
	if checker, ok := stx.(interface{ IsClosed() bool }); ok && checker.IsClosed() {
		cs.TxMgr.SetActiveStorageTx(nil)
		return nil
	}
	return stx
}

// ActiveTx returns the active storage transaction if one is open, or nil if none.
func (cs *ClientSession) ActiveTx() storage.Transaction {
	return cs.Tx()
}

// TxStatus returns the transaction status indicator for PGWire ('I' = idle, 'T' = in transaction, 'E' = aborted transaction).
func (cs *ClientSession) TxStatus() byte {
	if cs == nil || cs.TxMgr == nil {
		return 'I'
	}
	if cs.TxMgr.IsInError() {
		return 'E'
	}
	if cs.TxMgr.InTransaction() {
		return 'T'
	}
	return 'I'
}

// SetDialect safely updates the session SQL dialect.
func (cs *ClientSession) SetDialect(d Dialect) {
	if cs == nil {
		return
	}
	cs.stateMu.Lock()
	cs.Dialect = d
	cs.stateMu.Unlock()
}

// GetDialect safely reads the session SQL dialect.
func (cs *ClientSession) GetDialect() Dialect {
	if cs == nil {
		return DialectDefault
	}
	cs.stateMu.RLock()
	d := cs.Dialect
	cs.stateMu.RUnlock()
	return d
}

// SetDatabase safely updates the session active virtual database name.
func (cs *ClientSession) SetDatabase(db string) {
	if cs == nil {
		return
	}
	cs.stateMu.Lock()
	cs.Database = db
	cs.stateMu.Unlock()
}

// GetDatabase safely reads the session active virtual database name.
func (cs *ClientSession) GetDatabase() string {
	if cs == nil {
		return ""
	}
	cs.stateMu.RLock()
	db := cs.Database
	cs.stateMu.RUnlock()
	return db
}

// IsPostgres reports whether the session operates under PostgreSQL dialect semantics.
func (cs *ClientSession) IsPostgres() bool {
	if cs == nil {
		return false
	}
	return cs.GetDialect() == DialectPostgres
}

// IsTSQL reports whether the session operates under Microsoft T-SQL dialect semantics.
func (cs *ClientSession) IsTSQL() bool {
	if cs == nil {
		return true
	}
	d := cs.GetDialect()
	return d == DialectTSQL || d == DialectDefault
}

// IsArithAbortOff reports whether ARITHABORT has been explicitly disabled for the session (via SET ARITHABORT OFF).
// When disabled, arithmetic overflow and divide-by-zero errors in T-SQL return NULL instead of failing.
func (cs *ClientSession) IsArithAbortOff() bool {
	if cs == nil {
		return false
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	return !cs.arithAbort
}

// IsArithAbort reports whether ARITHABORT is enabled for this session.
func (cs *ClientSession) IsArithAbort() bool {
	if cs == nil {
		return true
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	return cs.arithAbort
}

// SetArithAbort sets the ARITHABORT flag for this session.
func (cs *ClientSession) SetArithAbort(enabled bool) {
	if cs == nil {
		return
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	cs.setArithAbortLocked(enabled)
}

func (cs *ClientSession) setArithAbortLocked(enabled bool) {
	cs.arithAbort = enabled
}

// LastIdentity returns the value of @@IDENTITY for this session.
func (cs *ClientSession) LastIdentity() int64 {
	if cs == nil {
		return 0
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	return cs.sysRegs.LastIdentity
}

// ScopeIdentity returns the value of SCOPE_IDENTITY() for this session.
func (cs *ClientSession) ScopeIdentity() int64 {
	if cs == nil {
		return 0
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	return cs.sysRegs.ScopeIdentity
}

// SetIdentity updates @@IDENTITY and SCOPE_IDENTITY() for this session.
func (cs *ClientSession) SetIdentity(last, scope int64) {
	if cs == nil {
		return
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	cs.setIdentityLocked(last, scope)
}

func (cs *ClientSession) setIdentityLocked(last, scope int64) {
	if last > 0 {
		cs.sysRegs.LastIdentity = last
	}
	if scope > 0 {
		cs.sysRegs.ScopeIdentity = scope
	}
}

// SetLastSequenceVal records the latest value returned by nextval/setval for the given sequence in this session.
func (cs *ClientSession) SetLastSequenceVal(seqName string, val int64) {
	if cs == nil {
		return
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	if cs.lastSeqVals == nil {
		cs.lastSeqVals = make(map[string]int64)
	}
	cs.lastSeqVals[normalizeSessionSeqKey(seqName)] = val
	cs.lastAnySeqVal = val
	cs.hasNextSeqVal = true
}

// GetLastSequenceVal retrieves the value most recently obtained by nextval for the given sequence in this session.
func (cs *ClientSession) GetLastSequenceVal(seqName string) (int64, bool) {
	if cs == nil {
		return 0, false
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	if cs.lastSeqVals == nil {
		return 0, false
	}
	val, ok := cs.lastSeqVals[normalizeSessionSeqKey(seqName)]
	return val, ok
}

func normalizeSessionSeqKey(seqName string) string {
	if _, ident, ok := proc.ParseQualifiedIdent(seqName); ok {
		return strings.ToLower(ident)
	}
	return strings.ToLower(cleanIdentifier(seqName))
}

// GetLastAnySequenceVal retrieves the value most recently obtained by nextval across all sequences in this session.
func (cs *ClientSession) GetLastAnySequenceVal() (int64, bool) {
	if cs == nil {
		return 0, false
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	return cs.lastAnySeqVal, cs.hasNextSeqVal
}

// RowsAffected returns the value of @@ROWCOUNT for this session.
func (cs *ClientSession) RowsAffected() int64 {
	if cs == nil {
		return 0
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	return cs.sysRegs.RowsAffected
}

// SetRowsAffected updates @@ROWCOUNT for this session.
func (cs *ClientSession) SetRowsAffected(n int64) {
	if cs == nil {
		return
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	cs.setRowsAffectedLocked(n)
}

func (cs *ClientSession) setRowsAffectedLocked(n int64) {
	cs.sysRegs.RowsAffected = n
}

// LastError returns the value of @@ERROR for this session.
func (cs *ClientSession) LastError() int64 {
	if cs == nil {
		return 0
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	return cs.sysRegs.LastError
}

// SetLastError updates @@ERROR for this session.
func (cs *ClientSession) SetLastError(errCode int64) {
	if cs == nil {
		return
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	cs.setLastErrorLocked(errCode)
}

func (cs *ClientSession) setLastErrorLocked(errCode int64) {
	cs.sysRegs.LastError = errCode
}

// FetchStatus returns the value of @@FETCH_STATUS for this session.
func (cs *ClientSession) FetchStatus() int64 {
	if cs == nil {
		return -1
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	return cs.sysRegs.FetchStatus
}

// SetFetchStatus updates @@FETCH_STATUS for this session.
func (cs *ClientSession) SetFetchStatus(status int64) {
	if cs == nil {
		return
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	cs.setFetchStatusLocked(status)
}

func (cs *ClientSession) setFetchStatusLocked(status int64) {
	cs.sysRegs.FetchStatus = status
}

// IsXactAbortOn reports whether XACT_ABORT is enabled for this session or its active transaction.
func (cs *ClientSession) IsXactAbortOn() bool {
	if cs == nil {
		return false
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	if cs.TxMgr != nil {
		return cs.TxMgr.IsXactAbort()
	}
	return false
}

// SetXactAbort updates the session's XACT_ABORT configuration in TxMgr.
func (cs *ClientSession) SetXactAbort(enabled bool) {
	if cs == nil {
		return
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	if cs.TxMgr != nil {
		cs.TxMgr.SetXactAbort(enabled)
	}
}

// GetVar retrieves a session variable or system option by name,
// synthesizing first-class registers dynamically without duplicate map storage.
func (cs *ClientSession) GetVar(name string) (any, bool) {
	if cs == nil {
		return nil, false
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	return cs.getVarLocked(name)
}

func (cs *ClientSession) getVarLocked(name string) (any, bool) {
	norm := strings.ToLower(strings.TrimSpace(name))
	clean := strings.TrimPrefix(norm, "@")
	clean = strings.TrimPrefix(clean, "@")

	switch clean {
	case "arithabort":
		return cs.arithAbort, true
	case "xact_abort":
		if cs.TxMgr != nil {
			return cs.TxMgr.IsXactAbort(), true
		}
		return false, true
	case "identity":
		return cs.sysRegs.LastIdentity, true
	case "scope_identity":
		return cs.sysRegs.ScopeIdentity, true
	case "rowcount":
		return cs.sysRegs.RowsAffected, true
	case "fetch_status":
		return cs.sysRegs.FetchStatus, true
	case "error":
		return cs.sysRegs.LastError, true
	case "transaction_isolation", "transaction_isolation_level", "default_transaction_isolation":
		if cs.TxMgr != nil {
			return cs.TxMgr.Isolation().String(), true
		}
		return "read committed", true
	case "transaction_read_only":
		if cs.TxMgr != nil {
			return cs.TxMgr.IsReadOnly(), true
		}
		return false, true
	}

	if cs.Vars == nil {
		return nil, false
	}
	v, ok := cs.Vars[norm]
	if !ok && clean != norm {
		v, ok = cs.Vars[clean]
	}
	if !ok && !strings.HasPrefix(norm, "@") {
		v, ok = cs.Vars["@"+norm]
	}
	return v, ok
}

// SystemOptions returns an on-demand synthesized map of active session system options.
func (cs *ClientSession) SystemOptions() map[string]any {
	if cs == nil {
		return nil
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()

	opts := make(map[string]any, len(cs.Vars)+16)
	opts["arithabort"] = cs.arithAbort
	if cs.TxMgr != nil {
		opts["xact_abort"] = cs.TxMgr.IsXactAbort()
		opts["transaction_isolation"] = cs.TxMgr.Isolation().String()
		opts["transaction_isolation_level"] = cs.TxMgr.Isolation().String()
		opts["default_transaction_isolation"] = cs.TxMgr.Isolation().String()
		opts["transaction_read_only"] = cs.TxMgr.IsReadOnly()
	} else {
		opts["xact_abort"] = false
		opts["transaction_isolation"] = "read committed"
		opts["transaction_isolation_level"] = "read committed"
		opts["default_transaction_isolation"] = "read committed"
		opts["transaction_read_only"] = false
	}
	opts["identity"] = cs.sysRegs.LastIdentity
	opts["@@identity"] = cs.sysRegs.LastIdentity
	opts["scope_identity"] = cs.sysRegs.ScopeIdentity
	opts["rowcount"] = cs.sysRegs.RowsAffected
	opts["@@rowcount"] = cs.sysRegs.RowsAffected
	opts["fetch_status"] = cs.sysRegs.FetchStatus
	opts["@@fetch_status"] = cs.sysRegs.FetchStatus
	opts["error"] = cs.sysRegs.LastError
	opts["@@error"] = cs.sysRegs.LastError

	for k, v := range cs.Vars {
		opts[k] = v
	}
	return opts
}

// EvalContextMap returns a snapshot map of session options and variables
// for expression evaluation and volcano executor context ([RULE:RadicalKISS]).
func (cs *ClientSession) EvalContextMap() map[string]any {
	if cs == nil {
		return nil
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()

	m := make(map[string]any, len(cs.Vars)+16)
	m["__session_id__"] = cs.ID
	m["arithabort"] = cs.arithAbort
	if cs.IsPostgres() {
		m["__postgres_compat__"] = true
	}
	if cs.TxMgr != nil {
		m["xact_abort"] = cs.TxMgr.IsXactAbort()
		m["transaction_isolation"] = cs.TxMgr.Isolation().String()
		m["transaction_read_only"] = cs.TxMgr.IsReadOnly()
	}
	m["identity"] = cs.sysRegs.LastIdentity
	m["@@identity"] = cs.sysRegs.LastIdentity
	m["scope_identity"] = cs.sysRegs.ScopeIdentity
	m["rowcount"] = cs.sysRegs.RowsAffected
	m["@@rowcount"] = cs.sysRegs.RowsAffected
	m["fetch_status"] = cs.sysRegs.FetchStatus
	m["error"] = cs.sysRegs.LastError

	for k, v := range cs.Vars {
		m[k] = v
	}
	return m
}

// ExecuteProgram executes a compiled program in the session's active transaction if present,
// or in an autocommit session. Mutex synchronization, transaction failure flags, and session
// life cycles are completely encapsulated within this method.
// getSkipRowMaps safely reads SkipRowMaps under stateMu.
func (cs *ClientSession) getSkipRowMaps() bool {
	if cs == nil {
		return false
	}
	cs.stateMu.RLock()
	v := cs.SkipRowMaps
	cs.stateMu.RUnlock()
	return v
}

// withoutSkipRowMaps temporarily disables SkipRowMaps for internal sub-executors
// that consume QueryResult.Rows directly, returning a restore closure.
func (cs *ClientSession) withoutSkipRowMaps() func() {
	if cs == nil {
		return func() {}
	}
	cs.stateMu.Lock()
	if !cs.SkipRowMaps {
		cs.stateMu.Unlock()
		return func() {}
	}
	cs.SkipRowMaps = false
	cs.stateMu.Unlock()
	return func() {
		cs.stateMu.Lock()
		cs.SkipRowMaps = true
		cs.stateMu.Unlock()
	}
}

// ExecuteProgramWithSlots executes a precompiled program using pre-resolved
// positional VDBE slot bindings, avoiding per-call paramMap boxing ([RULE:ZeroAllocation]).
func (cs *ClientSession) ExecuteProgramWithSlots(
	ctx context.Context,
	prog *proc.Program,
	exec *runtime.Executor,
	slots []int32,
	vals []storage.Value,
	eng storage.Engine,
	stmtLabel string,
) (res *runtime.ExecutionResult, txAborted bool, err error) {
	var env runtime.ProgramExecEnv
	if cs != nil {
		isPG := cs.IsPostgres()
		env.IsPostgres = isPG
		env.IdentityInsertAll = isPG
		env.ParamSlots = slots
		env.ParamValues = vals

		cs.Mu.Lock()
		if len(cs.TempTableMap) > 0 {
			tempCopy := make(map[string]string, len(cs.TempTableMap))
			for k, v := range cs.TempTableMap {
				tempCopy[k] = v
			}
			env.SessionTempTables = tempCopy
		}
		if cs.sysRegs.LastIdentity > 0 {
			env.LastIdentity = cs.sysRegs.LastIdentity
		}
		if (stmtLabel == "AnonymousBlock" || stmtLabel == "PGWirePrepared") && cs.sysRegs.ScopeIdentity > 0 {
			env.ScopeIdentity = cs.sysRegs.ScopeIdentity
		}
		env.ArithAbortOff = !cs.arithAbort
		cs.Mu.Unlock()
		env.SkipRowMaps = cs.getSkipRowMaps()
		env.CurrentDatabase = cs.GetDatabase()
	} else {
		env.ParamSlots = slots
		env.ParamValues = vals
	}
	return cs.executeProgramCore(ctx, prog, exec, nil, &env, eng, stmtLabel)
}

func (cs *ClientSession) ExecuteProgram(
	ctx context.Context,
	prog *proc.Program,
	exec *runtime.Executor,
	paramMap map[string]any,
	eng storage.Engine,
	stmtLabel string,
) (res *runtime.ExecutionResult, txAborted bool, err error) {
	if cs != nil && cs.IsPostgres() && paramMap != nil {
		paramMap["identity_insert_all"] = true
	}
	if cs != nil {
		cs.Mu.Lock()
		if len(cs.TempTableMap) > 0 {
			if paramMap == nil {
				paramMap = make(map[string]any)
			}
			tempCopy := make(map[string]string, len(cs.TempTableMap))
			for k, v := range cs.TempTableMap {
				tempCopy[k] = v
			}
			paramMap["__session_temp_tables__"] = tempCopy
		}
		if cs.sysRegs.LastIdentity > 0 {
			if paramMap == nil {
				paramMap = make(map[string]any)
			}
			if _, exists := paramMap["identity"]; !exists {
				paramMap["identity"] = cs.sysRegs.LastIdentity
			}
		}
		if (stmtLabel == "AnonymousBlock" || stmtLabel == "PGWirePrepared") && cs.sysRegs.ScopeIdentity > 0 {
			if paramMap == nil {
				paramMap = make(map[string]any)
			}
			if _, exists := paramMap["scope_identity"]; !exists {
				paramMap["scope_identity"] = cs.sysRegs.ScopeIdentity
			}
		}
		if paramMap == nil {
			paramMap = make(map[string]any)
		}
		if _, exists := paramMap["arithabort"]; !exists {
			paramMap["arithabort"] = cs.arithAbort
		}
		cs.Mu.Unlock()
		if cs.getSkipRowMaps() {
			if _, exists := paramMap["__skip_row_maps__"]; !exists {
				paramMap["__skip_row_maps__"] = true
			}
		}
		if curDB := cs.GetDatabase(); curDB != "" {
			if _, exists := paramMap["current_database"]; !exists {
				paramMap["current_database"] = curDB
			}
			if _, exists := paramMap["db_name"]; !exists {
				paramMap["db_name"] = curDB
			}
		}
	}
	return cs.executeProgramCore(ctx, prog, exec, paramMap, nil, eng, stmtLabel)
}

func (cs *ClientSession) executeProgramCore(
	ctx context.Context,
	prog *proc.Program,
	exec *runtime.Executor,
	paramMap map[string]any,
	env *runtime.ProgramExecEnv,
	eng storage.Engine,
	stmtLabel string,
) (res *runtime.ExecutionResult, txAborted bool, err error) {
	if cs == nil {
		if eng == nil || exec == nil {
			return nil, false, fmt.Errorf("storage engine or executor not configured")
		}
		sess, err := eng.NewSession()
		if err != nil {
			return nil, false, err
		}
		defer func() { _ = sess.Close() }()
		if env != nil {
			res, err = exec.RunContextWithEnv(ctx, prog, stmtLabel, env, wrapSessionForTTL(cs, sess), storage.TxOptions{})
		} else {
			res, err = exec.RunContext(ctx, prog, stmtLabel, paramMap, wrapSessionForTTL(cs, sess))
		}
		return res, false, err
	}

	syncIdentity := func(r *runtime.ExecutionResult) {
		if r == nil {
			return
		}
		if r.LastIdentity > 0 || r.ScopeIdentity > 0 {
			cs.setIdentityLocked(r.LastIdentity, r.ScopeIdentity)
		}
	}

	activeDB := cs.GetDatabase()
	cs.Mu.Lock()
	if err := cs.beginActiveQueryLocked(); err != nil {
		cs.Mu.Unlock()
		return nil, false, err
	}
	defer cs.endActiveQuery()
	cs.lastUsedAt = time.Now()
	ctx = runtime.WithTableResolver(ctx, func(raw string) string {
		return ResolveTableInActiveDB(activeDB, raw)
	})
	if cs.IsTxFailed() {
		hasRollback := prog != nil && prog.HasOp(proc.OpTxRollback)
		if !hasRollback {
			cs.Mu.Unlock()
			return nil, true, nil
		}
	}

	if cs.Tx() != nil {
		tx := cs.Tx()
		sess := cs.Session
		cs.sessInUse = true
		cs.Mu.Unlock()

		wrappedTx := wrapSessionTx(cs, tx)
		if env != nil {
			res, err = exec.ExecuteInTxWithEnvContext(ctx, prog, env, wrappedTx, wrapSessionForTTL(cs, sess))
		} else {
			res, err = exec.ExecuteInTxWithSessionContext(ctx, prog, paramMap, wrappedTx, wrapSessionForTTL(cs, sess), nil)
		}

		cs.Mu.Lock()
		needRollback := false
		needCommit := false
		if res != nil {
			if res.TranCount == 0 || (res.ActiveTx == nil && tx != nil) {
				if cs.TxMgr != nil {
					if res.ActiveTx != nil && res.ActiveTx != wrappedTx {
						cs.TxMgr.SetActiveStorageTx(res.ActiveTx)
					}
					if res.Committed && err == nil {
						needCommit = true
					} else {
						needRollback = true
					}
				}
				cs.ClearTxFailed()
				cs.ResetTranCount()
			} else if cs.TxMgr != nil {
				cs.TxMgr.SetActiveStorageTx(res.ActiveTx)
			}
			syncIdentity(res)
		}
		if needCommit || needRollback {
			// [RULE:LockHierarchy] Invoke TxMgr.Commit/Rollback outside cs.Mu to prevent
			// self-deadlock on temp-table DDL actions.
			mgr := cs.TxMgr
			cs.Mu.Unlock()
			if needCommit {
				if commitErr := mgr.Commit(context.Background()); commitErr != nil && !errors.Is(commitErr, storage.ErrTxClosed) && err == nil {
					err = commitErr
				}
			} else {
				if rbErr := mgr.Rollback(context.Background()); rbErr != nil && !errors.Is(rbErr, storage.ErrTxClosed) && err == nil {
					err = rbErr
				}
			}
			cs.Mu.Lock()
		}
		cs.sessInUse = false
		cs.lastUsedAt = time.Now()
		if err != nil {
			isTimeoutOrCancel := errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
			if cs.IsPostgres() || isTimeoutOrCancel {
				if cs.TxMgr != nil {
					cs.TxMgr.SetInError(err)
				}
			}
		}
		drainSess, drainFn := cs.checkAndDrainClosedLocked(false)
		cs.Mu.Unlock()
		if drainFn != nil {
			drainFn(drainSess)
		}
		return res, false, err
	}

	// Autocommit under existing or temporary session
	if cs.Session != nil && !cs.sessInUse {
		cs.sessInUse = true
		sess := cs.Session
		cs.Mu.Unlock()
		defer func() {
			cs.Mu.Lock()
			cs.sessInUse = false
			cs.lastUsedAt = time.Now()
			syncIdentity(res)
			drainSess, drainFn := cs.checkAndDrainClosedLocked(false)
			cs.Mu.Unlock()
			if drainFn != nil {
				drainFn(drainSess)
			}
		}()
		var txOpts storage.TxOptions
		if cs != nil {
			txOpts = cs.TxOptions()
		}
		if env != nil {
			res, err = exec.RunContextWithEnv(ctx, prog, stmtLabel, env, wrapSessionForTTL(cs, sess), txOpts)
		} else {
			res, err = exec.RunContextWithOptions(ctx, prog, stmtLabel, paramMap, wrapSessionForTTL(cs, sess), txOpts)
		}
		return res, false, err
	}
	pool := cs.pool
	cs.Mu.Unlock()
	txOpts := cs.TxOptions()

	if pool != nil {
		sess, err := pool.AcquireSessionContext(ctx)
		if err != nil {
			return nil, false, err
		}
		var runErr error
		completed := false
		defer func() {
			if !completed || runErr != nil {
				pool.ReleaseSession(sess)
			} else {
				pool.ReleaseCleanSession(sess)
			}
		}()
		if env != nil {
			res, runErr = exec.RunContextWithEnv(ctx, prog, stmtLabel, env, wrapSessionForTTL(cs, sess), txOpts)
		} else {
			res, runErr = exec.RunContextWithOptions(ctx, prog, stmtLabel, paramMap, wrapSessionForTTL(cs, sess), txOpts)
		}
		completed = true
		cs.Mu.Lock()
		syncIdentity(res)
		cs.Mu.Unlock()
		return res, false, runErr
	}

	if eng != nil {
		sess, err := eng.NewSession()
		if err != nil {
			return nil, false, err
		}
		defer func() { _ = sess.Close() }()
		if env != nil {
			res, err = exec.RunContextWithEnv(ctx, prog, stmtLabel, env, wrapSessionForTTL(cs, sess), txOpts)
		} else {
			res, err = exec.RunContextWithOptions(ctx, prog, stmtLabel, paramMap, wrapSessionForTTL(cs, sess), txOpts)
		}
		cs.Mu.Lock()
		syncIdentity(res)
		cs.Mu.Unlock()
		return res, false, err
	}

	return nil, false, fmt.Errorf("no active storage session")
}

// RegisterEphemeralTable registers or replaces an in-memory session-isolated table.
func (cs *ClientSession) RegisterEphemeralTable(name string, schema *storage.TableSchema, rows []storage.Row, recs []storage.Record) {
	if cs == nil {
		return
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	if cs.EphemeralTables == nil {
		cs.EphemeralTables = make(map[string]*EphemeralTable)
	}
	cs.EphemeralTables[strings.ToLower(name)] = &EphemeralTable{
		Schema: schema,
		Rows:   rows,
		Recs:   recs,
	}
}

// AppendEphemeralRows appends additional rows/records to an existing ephemeral table (used by recursive CTEs).
func (cs *ClientSession) AppendEphemeralRows(name string, rows []storage.Row, recs []storage.Record) {
	if cs == nil {
		return
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	if cs.EphemeralTables == nil {
		return
	}
	tbl, ok := cs.EphemeralTables[strings.ToLower(name)]
	if !ok {
		return
	}
	if len(rows) > 0 {
		tbl.Rows = append(tbl.Rows, rows...)
	}
	if len(recs) > 0 {
		tbl.Recs = append(tbl.Recs, recs...)
	}
}

// GetEphemeralTable retrieves an in-memory session-isolated table by name if present.
func (cs *ClientSession) GetEphemeralTable(name string) *EphemeralTable {
	if cs == nil {
		return nil
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	if cs.EphemeralTables == nil {
		return nil
	}
	return cs.EphemeralTables[strings.ToLower(name)]
}

// UnregisterEphemeralTable removes an in-memory ephemeral table by name.
func (cs *ClientSession) UnregisterEphemeralTable(name string) {
	if cs == nil {
		return
	}
	cs.Mu.Lock()
	defer cs.Mu.Unlock()
	if cs.EphemeralTables == nil {
		return
	}
	delete(cs.EphemeralTables, strings.ToLower(name))
}

// sessionTxWrapper intercepts table scans and lookups for in-memory session ephemeral tables.
type sessionTxWrapper struct {
	storage.Transaction
	cs         *ClientSession
	rolledBack atomic.Bool
}

func (w *sessionTxWrapper) isDropped(tableName string) bool {
	if w.cs != nil {
		if shadow := w.cs.GetShadowCatalog(); shadow != nil && shadow.IsTableDropped(tableName) {
			return true
		}
	}
	return false
}

func (w *sessionTxWrapper) GetTable(name string) (*storage.TableSchema, error) {
	if w.cs != nil {
		if eph := w.cs.GetEphemeralTable(name); eph != nil {
			return eph.Schema, nil
		}
		if shadow := w.cs.GetShadowCatalog(); shadow != nil {
			if shadow.IsTableDropped(name) {
				return nil, fmt.Errorf("%w: %s", storage.ErrTableNotFound, name)
			}
			if sch, ok := shadow.GetTable(name); ok {
				return sch, nil
			}
		}
	}
	if w.Transaction != nil {
		if tg, ok := w.Transaction.(interface{ GetTable(string) (*storage.TableSchema, error) }); ok {
			return tg.GetTable(name)
		}
	}
	return nil, storage.ErrTableNotFound
}

func (w *sessionTxWrapper) wrapTTLCursor(tableName string, cur storage.Cursor) storage.Cursor {
	if cur == nil {
		return nil
	}
	sch, err := w.GetTable(tableName)
	if err != nil {
		return cur
	}
	return wrapTTLCursorForSchema(sch, cur)
}

func (w *sessionTxWrapper) Scan(tableName string) (storage.Cursor, error) {
	if w.isDropped(tableName) {
		return nil, fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
	}
	if w.cs != nil {
		if eph := w.cs.GetEphemeralTable(tableName); eph != nil {
			return w.wrapTTLCursor(tableName, storage.NewSliceCursor(eph.Schema, eph.Rows, eph.Recs)), nil
		}
	}
	cur, err := w.Transaction.Scan(tableName)
	if err != nil {
		return nil, err
	}
	return w.wrapTTLCursor(tableName, cur), nil
}

func (w *sessionTxWrapper) ScanPartitions(tableName string, partitions []string) (storage.Cursor, error) {
	if w.isDropped(tableName) {
		return nil, fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
	}
	if w.cs != nil {
		if eph := w.cs.GetEphemeralTable(tableName); eph != nil {
			return w.wrapTTLCursor(tableName, storage.NewSliceCursor(eph.Schema, eph.Rows, eph.Recs)), nil
		}
	}
	cur, err := w.Transaction.ScanPartitions(tableName, partitions)
	if err != nil {
		return nil, err
	}
	return w.wrapTTLCursor(tableName, cur), nil
}

func (w *sessionTxWrapper) Get(tableName string, pk storage.Value) (storage.Record, error) {
	if w.isDropped(tableName) {
		return nil, fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
	}
	var rec storage.Record
	var err error
	if w.cs != nil {
		if eph := w.cs.GetEphemeralTable(tableName); eph != nil {
			pkStr := pk.String()
			for _, r := range eph.Recs {
				if val, ok := r.FirstValue(); ok && val.String() == pkStr {
					rec = r
					break
				}
			}
			if rec == nil {
				return nil, storage.ErrKeyNotFound
			}
		}
	}
	if rec == nil {
		rec, err = w.Transaction.Get(tableName, pk)
		if err != nil {
			return nil, err
		}
	}
	if sch, gErr := w.GetTable(tableName); gErr == nil && sch != nil && sch.TTLColumn != "" {
		if isRecordExpired(rec, sch.TTLColumn, time.Now().UTC()) {
			return nil, storage.ErrKeyNotFound
		}
	}
	return rec, nil
}

func (w *sessionTxWrapper) GetRow(tableName string, pk storage.Value) (storage.Row, error) {
	if w.isDropped(tableName) {
		return storage.Row{}, fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
	}
	var row storage.Row
	var err error
	var found bool
	if w.cs != nil {
		if eph := w.cs.GetEphemeralTable(tableName); eph != nil {
			pkStr := pk.String()
			for _, r := range eph.Rows {
				if len(r.Values) > 0 && r.Values[0].String() == pkStr {
					row = r
					found = true
					break
				}
			}
			if !found {
				return storage.Row{}, storage.ErrKeyNotFound
			}
		}
	}
	if !found {
		row, err = w.Transaction.GetRow(tableName, pk)
		if err != nil {
			return storage.Row{}, err
		}
	}
	if sch, gErr := w.GetTable(tableName); gErr == nil && sch != nil && sch.TTLColumn != "" {
		if _, ttlIdx, ok := sch.FindColumn(sch.TTLColumn); ok {
			if isRowExpiredByIdx(row, ttlIdx, time.Now().UTC()) {
				return storage.Row{}, storage.ErrKeyNotFound
			}
		}
	}
	return row, nil
}

func (w *sessionTxWrapper) GetRows(tableName string, pks []storage.Value) ([]storage.Row, error) {
	if w.isDropped(tableName) {
		return nil, fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
	}
	if len(pks) == 0 {
		return nil, nil
	}
	var rows []storage.Row
	var err error
	if w.cs != nil {
		if eph := w.cs.GetEphemeralTable(tableName); eph != nil {
			rows = make([]storage.Row, 0, len(pks))
			for i := range pks {
				pkStr := pks[i].String()
				for _, r := range eph.Rows {
					if len(r.Values) > 0 && r.Values[0].String() == pkStr {
						rows = append(rows, r)
						break
					}
				}
			}
			goto checkTTL
		}
	}
	rows, err = w.Transaction.GetRows(tableName, pks)
	if err != nil {
		return nil, err
	}

checkTTL:
	if len(rows) > 0 {
		if sch, gErr := w.GetTable(tableName); gErr == nil && sch != nil && sch.TTLColumn != "" {
			if _, ttlIdx, ok := sch.FindColumn(sch.TTLColumn); ok {
				now := time.Now().UTC()
				kept := rows[:0]
				for _, r := range rows {
					if !isRowExpiredByIdx(r, ttlIdx, now) {
						kept = append(kept, r)
					}
				}
				rows = kept
			}
		}
	}
	return rows, nil
}

func (w *sessionTxWrapper) SupportsRawPKRangeBatch() bool {
	if batcher, ok := w.Transaction.(storage.RawPKRangeBatcher); ok {
		return batcher.SupportsRawPKRangeBatch()
	}
	return false
}

func (w *sessionTxWrapper) GetIntPKRangeRawBatch(tableName string, startPK, step int64, numKeys int, dstSlab *[]byte, dstOffsets *[]uint32) (int, int, error) {
	if w.isDropped(tableName) {
		return 0, 0, fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
	}
	if batcher, ok := w.Transaction.(storage.RawPKRangeBatcher); ok {
		return batcher.GetIntPKRangeRawBatch(tableName, startPK, step, numKeys, dstSlab, dstOffsets)
	}
	return 0, 0, fmt.Errorf("underlying transaction does not support RawPKRangeBatcher")
}

func (w *sessionTxWrapper) IndexScan(tableName string, indexName string, low, high *storage.Value) (storage.Cursor, error) {
	if w.isDropped(tableName) {
		return nil, fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
	}
	cur, err := w.Transaction.IndexScan(tableName, indexName, low, high)
	if err != nil {
		return nil, err
	}
	return w.wrapTTLCursor(tableName, cur), nil
}

func (w *sessionTxWrapper) IndexOnlyScan(tableName string, indexName string, low, high *storage.Value) (storage.Cursor, error) {
	if w.isDropped(tableName) {
		return nil, fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
	}
	if sch, err := w.GetTable(tableName); err == nil && sch != nil && sch.TTLColumn != "" {
		return w.IndexScan(tableName, indexName, low, high)
	}
	return w.Transaction.IndexOnlyScan(tableName, indexName, low, high)
}

func (w *sessionTxWrapper) IndexScanDesc(tableName string, indexName string, low, high *storage.Value) (storage.Cursor, error) {
	if w.isDropped(tableName) {
		return nil, fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
	}
	cur, err := w.Transaction.IndexScanDesc(tableName, indexName, low, high)
	if err != nil {
		return nil, err
	}
	return w.wrapTTLCursor(tableName, cur), nil
}

func (w *sessionTxWrapper) Insert(tableName string, record storage.Record) error {
	if w.isDropped(tableName) {
		return fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
	}
	return w.Transaction.Insert(tableName, record)
}

func (w *sessionTxWrapper) InsertRow(tableName string, row storage.Row) error {
	if w.isDropped(tableName) {
		return fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
	}
	return w.Transaction.InsertRow(tableName, row)
}

func (w *sessionTxWrapper) BatchInsert(tableName string, records []storage.Record) error {
	if w.isDropped(tableName) {
		return fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
	}
	return w.Transaction.BatchInsert(tableName, records)
}

func (w *sessionTxWrapper) BatchInsertRows(tableName string, rows []storage.Row) error {
	if w.isDropped(tableName) {
		return fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
	}
	return w.Transaction.BatchInsertRows(tableName, rows)
}

func (w *sessionTxWrapper) Update(tableName string, pk storage.Value, record storage.Record) error {
	if w.isDropped(tableName) {
		return fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
	}
	return w.Transaction.Update(tableName, pk, record)
}

func (w *sessionTxWrapper) UpdateRow(tableName string, pk storage.Value, row storage.Row) error {
	if w.isDropped(tableName) {
		return fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
	}
	return w.Transaction.UpdateRow(tableName, pk, row)
}

func (w *sessionTxWrapper) Delete(tableName string, pk storage.Value) error {
	if w.isDropped(tableName) {
		return fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
	}
	return w.Transaction.Delete(tableName, pk)
}

// wrapSessionTx wraps a storage.Transaction with session ephemeral table interception.
func wrapSessionTx(cs *ClientSession, tx storage.Transaction) storage.Transaction {
	if tx == nil || cs == nil {
		return tx
	}
	if existing, already := tx.(*sessionTxWrapper); already {
		if existing.cs == cs {
			return tx
		}
		return &sessionTxWrapper{Transaction: existing.Transaction, cs: cs}
	}
	return &sessionTxWrapper{Transaction: tx, cs: cs}
}

func (w *sessionTxWrapper) Rollback() error {
	if w == nil || w.Transaction == nil {
		return nil
	}
	// Guard against double-Rollback closing a recycled pooled memengine.Transaction ([RULE:DoubleCloseSafety]).
	if w.rolledBack.Swap(true) {
		return storage.ErrTxClosed
	}
	return w.Transaction.Rollback()
}

func (w *sessionTxWrapper) IsClosed() bool {
	if w == nil || w.Transaction == nil || w.rolledBack.Load() {
		return true
	}
	if checker, ok := w.Transaction.(interface{ IsClosed() bool }); ok {
		return checker.IsClosed()
	}
	return false
}



