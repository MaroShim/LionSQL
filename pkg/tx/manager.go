package tx

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"

	"lionsql/pkg/storage"
)

// SessionProvider is a function or interface that supplies or recreates storage sessions.
type SessionProvider interface {
	NewSession() (storage.Session, error)
}

// Manager orchestrates the transaction lifecycle for a single client session.
// It guarantees that each session maintains at most one active transaction context,
// enforces command serialization via its Mutex, and manages atomic commit/rollback.
type Manager struct {
	mu sync.Mutex

	sessID    string
	session   storage.Session
	provider  SessionProvider
	nextXID   *atomic.Uint64
	xactAbort bool
	readOnly  bool
	isolation IsolationLevel

	current *Context
}

// NewManager creates a transaction manager dedicated to a client session.
func NewManager(sessID string, session storage.Session, provider SessionProvider, nextXID *atomic.Uint64) *Manager {
	if nextXID == nil {
		nextXID = new(atomic.Uint64)
		nextXID.Store(1)
	}
	return &Manager{
		sessID:    sessID,
		session:   session,
		provider:  provider,
		nextXID:   nextXID,
		isolation: ReadCommitted,
	}
}

// Lock acquires the session's command execution lock.
// This guarantees strictly serial query execution on the session.
func (m *Manager) Lock() {
	m.mu.Lock()
}

// TryLock attempts to acquire the session's command execution lock without blocking.
func (m *Manager) TryLock() bool {
	return m.mu.TryLock()
}

// Unlock releases the session's command execution lock.
func (m *Manager) Unlock() {
	m.mu.Unlock()
}

// Current returns the current active transaction context (or nil if idle).
// Caller must hold Manager.Lock() or invoke within serialized session execution.
func (m *Manager) Current() *Context {
	return m.current
}

// State returns the current transaction state.
// Caller must hold Manager.Lock() or invoke within serialized session execution.
func (m *Manager) State() State {
	if m.current == nil {
		return StateIdle
	}
	return m.current.GetState()
}

// InTransaction reports whether an explicit, non-ephemeral transaction is active.
// Caller must hold Manager.Lock() or invoke within serialized session execution.
func (m *Manager) InTransaction() bool {
	return m.current != nil && !m.current.Ephemeral
}

// IsInError reports whether the current transaction has failed (PGWire 'E' state).
// Caller must hold Manager.Lock() or invoke within serialized session execution.
func (m *Manager) IsInError() bool {
	if m.current == nil {
		return false
	}
	return m.current.GetState() == StateInError
}

// IsXactAbort reports whether XACT_ABORT is enabled for this session or active transaction.
// Caller must hold Manager.Lock() or invoke within serialized session execution.
func (m *Manager) IsXactAbort() bool {
	if m.current != nil {
		return m.current.IsXactAbort()
	}
	return m.xactAbort
}

// SetXactAbort updates the session's and any active transaction's XACT_ABORT policy.
// Caller must hold Manager.Lock() or invoke within serialized session execution.
func (m *Manager) SetXactAbort(enabled bool) {
	m.xactAbort = enabled
	if m.current != nil {
		m.current.SetXactAbort(enabled)
	}
}

// IsReadOnly reports whether default transaction read-only mode is enabled for this session or active transaction.
// Caller must hold Manager.Lock() or invoke within serialized session execution.
func (m *Manager) IsReadOnly() bool {
	if m.current != nil {
		return m.current.IsReadOnly()
	}
	return m.readOnly
}

// SetReadOnly updates the session's and any active transaction's read-only policy.
// Caller must hold Manager.Lock() or invoke within serialized session execution.
func (m *Manager) SetReadOnly(ro bool) {
	m.readOnly = ro
	if m.current != nil {
		m.current.SetReadOnly(ro)
	}
}

// Isolation returns the default or active transaction isolation level.
// Caller must hold Manager.Lock() or invoke within serialized session execution.
func (m *Manager) Isolation() IsolationLevel {
	if m.current != nil {
		return m.current.Isolation()
	}
	return m.isolation
}

// SetIsolation updates the session's and any active transaction's isolation level.
// Caller must hold Manager.Lock() or invoke within serialized session execution.
func (m *Manager) SetIsolation(lvl IsolationLevel) {
	m.isolation = lvl
	if m.current != nil {
		m.current.SetIsolation(lvl)
	}
}

// ActiveStorageTx returns the active storage transaction if one exists.
// Caller must hold Manager.Lock() or invoke within serialized session execution.
func (m *Manager) ActiveStorageTx() storage.Transaction {
	cur := m.current
	if cur == nil {
		return nil
	}
	stx := cur.StorageTx
	if stx != nil {
		if checker, ok := stx.(interface{ IsClosed() bool }); ok && checker.IsClosed() {
			cur.StorageTx = nil
			return nil
		}
	}
	return stx
}

// SetActiveStorageTx updates the active storage transaction (e.g. after procedure execution or in VM subqueries).
// Caller must hold Manager.Lock() or invoke within serialized session execution.
func (m *Manager) SetActiveStorageTx(stx storage.Transaction) {
	if m.current != nil {
		m.current.StorageTx = stx
	} else if stx != nil {
		m.current = NewContext(m.nextXID.Add(1), m.session, stx, Options{}, false)
	}
}

// NestLevel returns the current transaction nesting level (T-SQL @@TRANCOUNT).
// Caller must hold Manager.Lock() or invoke within serialized session execution.
func (m *Manager) NestLevel() int {
	if m.current == nil || m.current.Ephemeral {
		return 0
	}
	return m.current.GetNestLevel()
}

// IncNestLevel increments the transaction nesting depth.
// Caller must hold Manager.Lock() or invoke within serialized session execution.
func (m *Manager) IncNestLevel() int {
	if m.current == nil {
		return 0
	}
	return m.current.IncNestLevel()
}

// DecNestLevel decrements the transaction nesting depth.
// Caller must hold Manager.Lock() or invoke within serialized session execution.
func (m *Manager) DecNestLevel() int {
	if m.current == nil {
		return 0
	}
	return m.current.DecNestLevel()
}

// SetNestLevel sets the transaction nesting depth.
// Caller must hold Manager.Lock() or invoke within serialized session execution.
func (m *Manager) SetNestLevel(n int) {
	if m.current != nil {
		m.current.SetNestLevel(n)
	}
}

// Session returns the underlying storage session.
func (m *Manager) Session() storage.Session {
	return m.session
}

// SetSession updates the underlying storage session (e.g. after session recreation).
func (m *Manager) SetSession(sess storage.Session) {
	m.session = sess
}

// Begin starts an explicit transaction on this session.
// Returns ErrTxActive if an explicit transaction is already in progress.
func (m *Manager) Begin(ctx context.Context, opts Options) (*Context, error) {
	if m.current != nil {
		if !m.current.Ephemeral {
			// In T-SQL / Postgres, starting a transaction when one is active is rejected or warned.
			return nil, ErrTxActive
		}
		// [RULE:CleanTeardown] Deterministically terminate and roll back any in-flight
		// ephemeral transaction before starting an explicit transaction to prevent orphan leaks.
		if err := m.Rollback(ctx); err != nil {
			return nil, fmt.Errorf("failed to clean up ephemeral transaction: %w", err)
		}
	}

	if !opts.ReadOnly && m.readOnly {
		opts.ReadOnly = true
	}
	if opts.Isolation == 0 && m.isolation != 0 {
		opts.Isolation = m.isolation
	}
	if !opts.XactAbort && m.xactAbort {
		opts.XactAbort = true
	}

	stx, sess, err := m.acquireStorageTx(opts)
	if err != nil {
		return nil, fmt.Errorf("failed to start storage transaction: %w", err)
	}

	xid := m.nextXID.Add(1)
	m.current = NewContext(xid, sess, stx, opts, false)
	return m.current, nil
}

// BeginEphemeral starts an autocommit single-statement transaction.
func (m *Manager) BeginEphemeral(ctx context.Context, opts Options) (*Context, error) {
	if m.current != nil {
		if m.current.GetState() == StateInError {
			return nil, ErrTxInError
		}
		// If an explicit transaction is already active, return the existing context.
		return m.current, nil
	}

	if !opts.ReadOnly && m.readOnly {
		opts.ReadOnly = true
	}
	if opts.Isolation == 0 && m.isolation != 0 {
		opts.Isolation = m.isolation
	}
	if !opts.XactAbort && m.xactAbort {
		opts.XactAbort = true
	}

	stx, sess, err := m.acquireStorageTx(opts)
	if err != nil {
		return nil, fmt.Errorf("failed to start ephemeral storage transaction: %w", err)
	}

	xid := m.nextXID.Add(1)
	m.current = NewContext(xid, sess, stx, opts, true)
	return m.current, nil
}

// Commit commits the current transaction.
// If the transaction is in StateInError, commit fails with ErrTxInError and aborts.
func (m *Manager) Commit(ctx context.Context) error {
	if m.current == nil {
		return ErrTxIdle
	}

	txCtx := m.current
	if txCtx.GetState() == StateInError {
		if rbErr := m.Rollback(ctx); rbErr != nil {
			return errors.Join(ErrTxInError, rbErr)
		}
		return ErrTxInError
	}

	// 1. Commit physical storage transaction
	if txCtx.StorageTx != nil {
		if err := txCtx.StorageTx.Commit(); err != nil {
			var rbErrs []error
			rbErrs = append(rbErrs, fmt.Errorf("storage commit failed: %w", err))
			if rerr := txCtx.StorageTx.Rollback(); rerr != nil {
				rbErrs = append(rbErrs, fmt.Errorf("storage rollback failed: %w", rerr))
			}
			txCtx.ClearDeferredActions()
			if rerr := txCtx.ExecuteRollbackActions(); rerr != nil {
				rbErrs = append(rbErrs, fmt.Errorf("rollback actions failed: %w", rerr))
			}
			txCtx.SetState(StateAborted)
			m.current = nil
			return errors.Join(rbErrs...)
		}
	}

	// 2. Clear rollback actions and finalize committed state immediately after durable storage commit
	txCtx.ClearRollbackActions()
	txCtx.SetState(StateCommitted)
	m.current = nil

	// 3. Execute deferred post-commit cleanup (e.g. drop tombstones, finalize DDL).
	// Physical commit has already succeeded; surface cleanup failures via explicit warning
	// without returning an error that could trigger duplicate client retries.
	if err := txCtx.ExecuteDeferredActions(); err != nil {
		log.Printf("[TX-POST-COMMIT-WARN] session=%s deferred cleanup failed after commit: %v", m.sessID, err)
	}

	return nil
}

// Rollback rolls back the current transaction.
// Cleanup runs synchronously to completion regardless of whether ctx is already cancelled or nil,
// preventing orphaned storage transactions or skipped DDL rollback actions.
func (m *Manager) Rollback(_ context.Context) error {
	if m.current == nil {
		return ErrTxIdle
	}

	txCtx := m.current
	var rollErr error

	// 1. Roll back physical storage transaction
	if txCtx.StorageTx != nil {
		rollErr = txCtx.StorageTx.Rollback()
	}

	// 2. Clear deferred actions without executing them
	txCtx.ClearDeferredActions()

	// 3. Execute rollback actions in LIFO order (e.g. drop created tables, restore tombstones)
	if err := txCtx.ExecuteRollbackActions(); err != nil {
		rollErr = errors.Join(rollErr, err)
	}

	txCtx.SetState(StateAborted)
	m.current = nil
	return rollErr
}

// SetInError marks the current transaction as aborted/in-error (Postgres 'E' state).
func (m *Manager) SetInError(err error) {
	if m.current != nil {
		m.current.SetError(err)
	}
}

// ClearInError recovers the current transaction from StateInError back to StateActive.
func (m *Manager) ClearInError() {
	if m.current != nil {
		m.current.ClearError()
	}
}

// Savepoint creates a savepoint marker within the active transaction.
func (m *Manager) Savepoint(name string) error {
	if m.current == nil {
		return ErrTxIdle
	}
	if m.current.GetState() == StateInError {
		return ErrTxInError
	}
	// [RULE:BoundedBuffers] Enforce explicit savepoint count limit per transaction (MaxSavepointsPerTx = 128)
	if m.current.Savepoints.Count() >= MaxSavepointsPerTx && !m.current.Savepoints.Contains(name) {
		return ErrTooManySavepoints
	}
	if m.current.StorageTx != nil {
		if err := m.current.StorageTx.Savepoint(name); err != nil {
			return err
		}
	}
	m.current.mu.Lock()
	defOffset := len(m.current.DeferredActions)
	rbOffset := len(m.current.RollbackActions)
	if m.current.ShadowCatalog != nil {
		if m.current.ShadowSnapshots == nil {
			m.current.ShadowSnapshots = make(map[string]ShadowSnapshot)
		}
		m.current.ShadowSnapshots[strings.ToLower(strings.TrimSpace(name))] = m.current.ShadowCatalog.Snapshot()
	}
	m.current.mu.Unlock()
	m.current.Savepoints.PushWithOffsets(name, 0, defOffset, rbOffset)
	return nil
}

// RollbackTo rolls back the active transaction to the specified savepoint.
func (m *Manager) RollbackTo(name string) error {
	if m.current == nil {
		return ErrTxIdle
	}

	// 1. Verify savepoint exists before mutating any state ([B.2])
	sp, err := m.current.Savepoints.Peek(name)
	if err != nil {
		return err
	}

	// 2. Roll back physical storage DML mutations to the savepoint first (strict LIFO order)
	if m.current.StorageTx != nil {
		if err := m.current.StorageTx.RollbackTo(name); err != nil {
			m.current.SetError(err)
			return err
		}
	}

	// 3. [TX-001] Execute rollback actions recorded after this savepoint in LIFO order
	m.current.mu.Lock()
	var actionsToRun []func() error
	if sp.RollbackOffset < len(m.current.RollbackActions) {
		actionsToRun = append(actionsToRun, m.current.RollbackActions[sp.RollbackOffset:]...)
	}
	m.current.mu.Unlock()

	var firstErr error
	for i := len(actionsToRun) - 1; i >= 0; i-- {
		if err := actionsToRun[i](); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		// [RULE:ExplicitError] Fail-closed: Transition transaction to StateInError on DDL undo failure
		m.current.SetError(firstErr)
		return fmt.Errorf("rollback to savepoint DDL undo error: %w", firstErr)
	}

	// 4. Physical storage and DDL undo succeeded: commit memory stack transition atomically
	m.current.mu.Lock()
	if sp.DeferredOffset <= len(m.current.DeferredActions) {
		m.current.DeferredActions = m.current.DeferredActions[:sp.DeferredOffset]
	}
	if sp.RollbackOffset <= len(m.current.RollbackActions) {
		m.current.RollbackActions = m.current.RollbackActions[:sp.RollbackOffset]
	}
	normName := strings.ToLower(strings.TrimSpace(name))
	if m.current.ShadowCatalog != nil && m.current.ShadowSnapshots != nil {
		if snap, ok := m.current.ShadowSnapshots[normName]; ok {
			m.current.ShadowCatalog.Restore(snap)
		}
	}
	m.current.mu.Unlock()

	if _, err := m.current.Savepoints.RollbackTo(name); err != nil {
		m.current.SetError(err)
		return err
	}

	m.current.mu.Lock()
	if m.current.ShadowSnapshots != nil {
		active := make(map[string]struct{}, len(m.current.Savepoints.savepoints))
		for _, entry := range m.current.Savepoints.savepoints {
			active[strings.ToLower(strings.TrimSpace(entry.Name))] = struct{}{}
		}
		for k := range m.current.ShadowSnapshots {
			if _, keep := active[k]; !keep {
				delete(m.current.ShadowSnapshots, k)
			}
		}
	}
	m.current.mu.Unlock()

	// If transaction was in StateInError, rolling back to a valid savepoint recovers it to StateActive
	m.current.ClearError()
	return nil
}

// ReleaseSavepoint releases/destroys the specified savepoint.
func (m *Manager) ReleaseSavepoint(name string) error {
	if m.current == nil {
		return ErrTxIdle
	}
	if m.current.GetState() == StateInError {
		return ErrTxInError
	}
	// 1. Verify savepoint exists before mutating physical storage
	if _, err := m.current.Savepoints.Peek(name); err != nil {
		return err
	}
	// 2. Release in physical storage first ([B.2])
	if m.current.StorageTx != nil {
		if err := m.current.StorageTx.ReleaseSavepoint(name); err != nil {
			return err
		}
	}
	// 3. Commit memory savepoint stack release
	return m.current.Savepoints.Release(name)
}

// Close closes the manager and rolls back any uncommitted transaction cleanly.
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	var errs []error
	if m.current != nil {
		if rerr := m.Rollback(context.Background()); rerr != nil && !errors.Is(rerr, ErrTxIdle) {
			errs = append(errs, rerr)
		}
	}
	if m.session != nil {
		if serr := m.session.Close(); serr != nil {
			errs = append(errs, serr)
		}
		m.session = nil
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}

func (m *Manager) acquireStorageTx(opts Options) (storage.Transaction, storage.Session, error) {
	if m.session == nil && m.provider != nil {
		sess, err := m.provider.NewSession()
		if err != nil {
			return nil, nil, err
		}
		m.session = sess
	}
	if m.session == nil {
		return nil, nil, fmt.Errorf("no storage session available")
	}

	stxOpts := storage.TxOptions{
		ReadOnly: opts.ReadOnly,
	}
	stx, err := m.session.BeginTx(stxOpts)
	if err != nil {
		return nil, nil, err
	}
	return stx, m.session, nil
}
