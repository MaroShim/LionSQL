package tx

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"lionsql/pkg/storage"
)

var (
	// ErrTxActive indicates an attempt to start a transaction when one is already active.
	ErrTxActive = errors.New("transaction is already active")
	// ErrTxIdle indicates an attempt to commit/rollback when no transaction is active.
	ErrTxIdle = errors.New("no active transaction to commit or rollback")
	// ErrTxInError indicates statements are rejected because the transaction is in an error state.
	ErrTxInError = errors.New("current transaction is aborted, commands ignored until end of transaction block")
)

// IsolationLevel defines transaction isolation level.
type IsolationLevel int

const (
	ReadCommitted IsolationLevel = iota
	RepeatableRead
	Snapshot
	Serializable
)

// String implements fmt.Stringer for IsolationLevel returning standard lowercase SQL representation.
func (lvl IsolationLevel) String() string {
	switch lvl {
	case ReadCommitted:
		return "read committed"
	case RepeatableRead:
		return "repeatable read"
	case Snapshot:
		return "snapshot"
	case Serializable:
		return "serializable"
	default:
		return "read committed"
	}
}

// Options specifies transaction configuration options.
type Options struct {
	Isolation IsolationLevel
	ReadOnly  bool
	XactAbort bool
}

// Context encapsulates the runtime state of a single physical transaction.
type Context struct {
	mu sync.RWMutex

	ID        uint64
	State     State
	Opts      Options
	Ephemeral bool

	// Storage handles
	Session   storage.Session
	StorageTx storage.Transaction

	// Savepoints & Checkpoints
	Savepoints *SavepointStack

	// Deferred actions executed upon successful physical commit (e.g., physical table deletion)
	DeferredActions []func() error

	// Rollback actions executed in LIFO order upon transaction abort/rollback (e.g., table drop on rollback)
	RollbackActions []func() error

	// ShadowCatalog overlay for transactional DDL
	ShadowCatalog   *ShadowCatalog
	ShadowSnapshots map[string]ShadowSnapshot

	// Error that placed the transaction into StateInError
	Err error

	// NestLevel represents transaction nesting depth (T-SQL @@TRANCOUNT parity, default 1)
	NestLevel int

	CreatedAt time.Time
}

// NewContext creates a new transaction context in StateActive.
func NewContext(id uint64, sess storage.Session, stx storage.Transaction, opts Options, ephemeral bool) *Context {
	return &Context{
		ID:            id,
		State:         StateActive,
		Opts:          opts,
		Ephemeral:     ephemeral,
		Session:       sess,
		StorageTx:     stx,
		Savepoints:    NewSavepointStack(),
		ShadowCatalog: NewShadowCatalog(),
		NestLevel:     1,
		CreatedAt:     time.Now(),
	}
}

// GetState returns the current state of the transaction.
func (c *Context) GetState() State {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.State
}

// SetState transitions the transaction state.
func (c *Context) SetState(s State) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.State = s
}

// SetError transitions the transaction into StateInError.
func (c *Context) SetError(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.State = StateInError
	c.Err = err
}

// GetError returns the error that caused StateInError.
func (c *Context) GetError() error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Err
}

// ClearError atomically transitions a StateInError transaction back to StateActive and clears Err.
func (c *Context) ClearError() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.State == StateInError {
		c.State = StateActive
		c.Err = nil
	}
}

// IsXactAbort reports whether XACT_ABORT is enabled for this transaction.
func (c *Context) IsXactAbort() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Opts.XactAbort
}

// SetXactAbort updates the transaction's XACT_ABORT flag.
func (c *Context) SetXactAbort(enabled bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Opts.XactAbort = enabled
}

// IsReadOnly reports whether this transaction is read-only.
func (c *Context) IsReadOnly() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Opts.ReadOnly
}

// SetReadOnly updates the read-only flag for this transaction.
func (c *Context) SetReadOnly(ro bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Opts.ReadOnly = ro
}

// Isolation returns the isolation level for this transaction.
func (c *Context) Isolation() IsolationLevel {
	if c == nil {
		return ReadCommitted
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Opts.Isolation
}

// SetIsolation updates the isolation level for this transaction.
func (c *Context) SetIsolation(lvl IsolationLevel) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Opts.Isolation = lvl
}

// AddDeferredAction enqueues an action to be executed upon successful commit.
func (c *Context) AddDeferredAction(fn func() error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.DeferredActions = append(c.DeferredActions, fn)
}

// ExecuteDeferredActions runs all enqueued deferred actions in order,
// continuing past individual failures so remaining cleanup actions still execute.
func (c *Context) ExecuteDeferredActions() error {
	c.mu.Lock()
	actions := c.DeferredActions
	c.DeferredActions = nil
	c.mu.Unlock()

	var errs []error
	for _, fn := range actions {
		if err := fn(); err != nil {
			errs = append(errs, fmt.Errorf("deferred action failed: %w", err))
		}
	}
	return errors.Join(errs...)
}

// ClearDeferredActions discards all deferred actions without executing them.
func (c *Context) ClearDeferredActions() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.DeferredActions = nil
}

// AddRollbackAction enqueues an action to be executed in LIFO order upon transaction rollback.
func (c *Context) AddRollbackAction(fn func() error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.RollbackActions = append(c.RollbackActions, fn)
}

// ExecuteRollbackActions runs all enqueued rollback actions in LIFO (reverse) order.
func (c *Context) ExecuteRollbackActions() error {
	c.mu.Lock()
	actions := c.RollbackActions
	c.RollbackActions = nil
	c.mu.Unlock()

	var firstErr error
	for i := len(actions) - 1; i >= 0; i-- {
		if err := actions[i](); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ClearRollbackActions discards all rollback actions without executing them (e.g. upon successful commit).
func (c *Context) ClearRollbackActions() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.RollbackActions = nil
}

// GetNestLevel returns the transaction nesting level.
func (c *Context) GetNestLevel() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.NestLevel
}

// IncNestLevel increments the transaction nesting depth (T-SQL BEGIN TRAN nesting).
func (c *Context) IncNestLevel() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.NestLevel++
	return c.NestLevel
}

// DecNestLevel decrements the transaction nesting depth (T-SQL COMMIT TRAN nesting).
func (c *Context) DecNestLevel() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.NestLevel > 0 {
		c.NestLevel--
	}
	return c.NestLevel
}

// SetNestLevel sets the transaction nesting depth directly.
func (c *Context) SetNestLevel(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.NestLevel = n
}
