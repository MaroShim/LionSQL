package memengine

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/metrics"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/dirlock"
)

// CurrentHeapBytes returns the current live heap memory allocated in bytes via runtime/metrics.
func CurrentHeapBytes() int64 {
	sample := [1]metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(sample[:])
	if sample[0].Value.Kind() == metrics.KindUint64 {
		return int64(sample[0].Value.Uint64())
	}
	return 0
}

func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

// MemoryMode defines the in-memory tuple layout representation.
type MemoryMode int

const (
	// MemoryCompact uses pointer-free flat byte buffers for 83% memory compaction and zero GC scan.
	// As of v0.94.0, MemoryCompact is the single unified in-memory engine architecture.
	MemoryCompact MemoryMode = 0

	// Legacy aliases for backward compatibility (all unified to MemoryCompact).
	MemoryPerformance  MemoryMode = MemoryCompact
	OCCModeFlat                   = MemoryCompact
	OCCModeCompact                = MemoryCompact
	OCCModePerformance            = MemoryCompact
	OCCModeRaw                    = MemoryCompact
)

// OCCMode is a legacy alias for MemoryMode.
type OCCMode = MemoryMode

// ParseMemoryMode parses a memory layout representation string into a MemoryMode.
func ParseMemoryMode(s string) (MemoryMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "compact", "flat", "performance", "raw", "fast", "speed", "":
		return MemoryCompact, nil
	default:
		return MemoryCompact, fmt.Errorf("unknown memory mode: %q (expected 'compact')", s)
	}
}

// ParseOCCMode is a legacy alias for ParseMemoryMode.
func ParseOCCMode(s string) (MemoryMode, error) {
	return ParseMemoryMode(s)
}

type Options struct {
	DataDir       string
	Mode          MemoryMode    // MemoryPerformance (0) or MemoryCompact (1)
	EnableAOF     bool          // Whether to write append-only log (wal.aof)
	EnableRDB     bool          // Whether to periodically save and load RDB snapshots (tables.mpk)
	FsyncPolicy   FsyncPolicy   // FsyncAlways, FsyncEverySec, FsyncNo
	AOFThreshold  int64         // Size in bytes to trigger automatic AOF rewrite compaction (default: 64MB)
	RDBInterval   time.Duration // Periodic RDB snapshot / AOF rewrite interval (default: 60s)
	RDBMinChanges int64         // Minimum mutation count to trigger snapshot (default: 1000)
	MaxDataBytes  int64         // Maximum memory budget for in-memory storage in bytes (0 for unlimited)
}

// DefaultOptions returns safe default persistence options based on directory.
func DefaultOptions(dir string) Options {
	return Options{
		DataDir:       dir,
		Mode:          MemoryCompact,
		EnableAOF:     dir != "",
		EnableRDB:     dir != "",
		FsyncPolicy:   FsyncEverySec,
		AOFThreshold:  64 * 1024 * 1024,
		RDBInterval:   60 * time.Second,
		RDBMinChanges: 1000,
	}
}

// ChildFKRef stores cached reverse foreign key reference metadata for parent tables.
type ChildFKRef struct {
	ChildTable string
	FK         storage.ForeignKeySchema
}

// Engine implements an in-memory OCC storage engine with optional Redis-style AOF/RDB durability.
type Engine struct {
	mu               sync.RWMutex
	opts             Options
	dataDir          string
	tables           map[string]*TableData
	tablesAtomic     atomic.Pointer[map[string]*TableData]
	fkCacheMu        sync.RWMutex
	fkCache          map[string][]ChildFKRef
	wal              *WALWriter
	dirLock          *dirlock.DirLock
	fsyncPolicy      FsyncPolicy
	nextLSN          atomic.Int64
	aofThreshold     int64 // Size threshold in bytes to trigger AOF rewrite compaction
	changesSinceSave atomic.Int64
	maxDataBytes     atomic.Int64
	cachedHeapBytes  atomic.Int64
	commitCounter    atomic.Uint64
	schemaVer        atomic.Uint64
	nextTxID         atomic.Uint64
	walHook          func(rec WALRecord)
	walHookMu        sync.Mutex
	walHookCallMu    sync.Mutex
	lastHookLSN      int64
	pendingHooks     map[int64]WALRecord
	stopCh           chan struct{}
	bgWg             sync.WaitGroup
	closed           bool
	isClosed         atomic.Bool
	compacting       atomic.Bool
	diskMu           sync.Mutex
	walOrderMu       sync.Mutex
	txPool           sync.Pool
}

// SetMaxDataBytes sets the maximum capacity in bytes allowed for storage in the in-memory engine.
// A value of 0 or negative disables the limit.
func (e *Engine) SetMaxDataBytes(bytes int64) {
	if bytes < 0 {
		bytes = 0
	}
	e.maxDataBytes.Store(bytes)
	if bytes > 0 {
		e.cachedHeapBytes.Store(CurrentHeapBytes())
	}
}

// MaxDataBytes returns the current maximum capacity limit in bytes (0 if unlimited).
func (e *Engine) MaxDataBytes() int64 {
	return e.maxDataBytes.Load()
}

// CurrentLSN returns the latest assigned Log Sequence Number.
func (e *Engine) CurrentLSN() int64 {
	return e.nextLSN.Load()
}

// SetWALHook registers a callback that is synchronously invoked whenever a new WAL record is committed.
func (e *Engine) SetWALHook(fn func(rec WALRecord)) {
	e.walHookMu.Lock()
	defer e.walHookMu.Unlock()
	if e.lastHookLSN < e.nextLSN.Load() && len(e.pendingHooks) == 0 {
		e.lastHookLSN = e.nextLSN.Load()
	}
	e.walHook = fn
}

// SetWALHooks sets custom low-level write and sync hooks for testing and fault injection.
func (e *Engine) SetWALHooks(writeFn func(*os.File, []byte) (int, error), syncFn func(*os.File) error) {
	e.diskMu.Lock()
	defer e.diskMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.wal != nil {
		e.wal.SetHooks(writeFn, syncFn)
	}
}

// AddWALHook registers an additional callback invoked whenever a new WAL record is committed.
func (e *Engine) AddWALHook(fn func(rec WALRecord)) {
	e.walHookMu.Lock()
	defer e.walHookMu.Unlock()
	if e.lastHookLSN < e.nextLSN.Load() && len(e.pendingHooks) == 0 {
		e.lastHookLSN = e.nextLSN.Load()
	}
	prev := e.walHook
	if prev == nil {
		e.walHook = fn
	} else {
		e.walHook = func(rec WALRecord) {
			prev(rec)
			fn(rec)
		}
	}
}

// appendWALFrameLocked atomically assigns the next monotonic LSN and writes the WAL frame
// to the OS file buffer. Group commit fsync and walHook notification are deferred to
// finishWALCommitLocked and notifyWALHook so shard locks are not held during disk sync and
// uncommitted records are never broadcast externally ([RULE:AtomicSaves]).
func (e *Engine) appendWALFrameLocked(ops []WALOp) (WALRecord, int64, error) {
	if len(ops) == 0 {
		return WALRecord{}, 0, nil
	}
	e.changesSinceSave.Add(int64(len(ops)))

	e.walOrderMu.Lock()
	rec := WALRecord{
		LSN:       e.nextLSN.Add(1),
		Timestamp: time.Now().UnixNano(),
		Ops:       ops,
	}
	var seq int64
	if e.wal != nil {
		var err error
		seq, err = e.wal.writeFrame(rec)
		if err != nil {
			e.walOrderMu.Unlock()
			return rec, 0, err
		}
	}
	// Note: walHook notification is intentionally omitted here to prevent premature broadcast
	// before disk fsync durability is confirmed.
	e.walOrderMu.Unlock()

	return rec, seq, nil
}

// finishWALCommitLocked performs group commit fsync (when FsyncAlways or forceSync is true) and triggers
// background-safe AOF compaction if the WAL file exceeds aofThreshold.
func (e *Engine) finishWALCommitLocked(seq int64, forceSync bool) error {
	if e.wal == nil {
		return nil
	}
	if err := e.wal.syncForPolicy(seq, forceSync); err != nil {
		return err
	}
	if e.aofThreshold > 0 && e.wal.Size() > e.aofThreshold {
		// Guard compaction with atomic CAS so concurrent committers do not trigger duplicate background rewrites.
		if e.compacting.CompareAndSwap(false, true) {
			e.bgWg.Add(1)
			go func() {
				defer e.bgWg.Done()
				defer e.compacting.Store(false)
				if err := e.RewriteAOF(); err != nil {
					log.Printf("[memengine] background AOF rewrite error: %v", err)
				}
			}()
		}
	}
	return nil
}

const maxPendingWALHooks = 4096

// notifyWALHook invokes the registered walHook callback in strict monotonic LSN order
// after a transaction has been durably committed to disk (fsynced).
func (e *Engine) notifyWALHook(rec WALRecord) {
	if rec.LSN <= 0 {
		return
	}
	e.walHookCallMu.Lock()
	defer e.walHookCallMu.Unlock()

	e.walHookMu.Lock()
	fn := e.walHook
	if fn == nil {
		if rec.LSN > e.lastHookLSN {
			e.lastHookLSN = rec.LSN
		}
		e.walHookMu.Unlock()
		return
	}

	if e.lastHookLSN == 0 {
		e.lastHookLSN = rec.LSN - 1
	}

	var toInvoke []WALRecord
	if rec.LSN == e.lastHookLSN+1 {
		toInvoke = append(toInvoke, rec)
		e.lastHookLSN = rec.LSN
		toInvoke = e.drainPendingHooksLocked(toInvoke)
	} else if rec.LSN > e.lastHookLSN+1 {
		if e.pendingHooks == nil {
			e.pendingHooks = make(map[int64]WALRecord)
		}
		if len(e.pendingHooks) >= maxPendingWALHooks {
			// Drop stale/out-of-order entries below rec.LSN so pendingHooks actually shrinks ([RULE:BoundedBuffers]).
			for k := range e.pendingHooks {
				if k < rec.LSN {
					delete(e.pendingHooks, k)
				}
			}
			e.lastHookLSN = rec.LSN - 1
			toInvoke = append(toInvoke, rec)
			e.lastHookLSN = rec.LSN
			toInvoke = e.drainPendingHooksLocked(toInvoke)
		} else {
			e.pendingHooks[rec.LSN] = rec
		}
	}
	e.walHookMu.Unlock()

	for _, r := range toInvoke {
		fn(r)
	}
}

func (e *Engine) drainPendingHooksLocked(dst []WALRecord) []WALRecord {
	for {
		nextLSN := e.lastHookLSN + 1
		nextRec, exists := e.pendingHooks[nextLSN]
		if !exists {
			break
		}
		delete(e.pendingHooks, nextLSN)
		dst = append(dst, nextRec)
		e.lastHookLSN = nextLSN
	}
	return dst
}

// skipWALHookLSN advances lastHookLSN past an LSN whose WAL write or fsync failed,
// preventing subsequent committed records from stalling indefinitely in pendingHooks.
func (e *Engine) skipWALHookLSN(lsn int64) {
	if lsn <= 0 {
		return
	}
	e.walHookCallMu.Lock()
	defer e.walHookCallMu.Unlock()

	e.walHookMu.Lock()
	fn := e.walHook
	if e.lastHookLSN == 0 {
		e.lastHookLSN = lsn
	} else if lsn == e.lastHookLSN+1 {
		e.lastHookLSN = lsn
	}
	var toInvoke []WALRecord
	if fn != nil {
		toInvoke = e.drainPendingHooksLocked(nil)
	}
	e.walHookMu.Unlock()

	for _, r := range toInvoke {
		fn(r)
	}
}

// recordWALLocked writes a WAL record, performs durable fsync, invokes walHook, and returns the assigned WALRecord.
func (e *Engine) recordWALLocked(ops []WALOp) (WALRecord, error) {
	rec, seq, err := e.appendWALFrameLocked(ops)
	if err != nil {
		e.skipWALHookLSN(rec.LSN)
		return rec, err
	}
	if err := e.finishWALCommitLocked(seq, false); err != nil {
		e.skipWALHookLSN(rec.LSN)
		return rec, err
	}
	e.notifyWALHook(rec)
	return rec, nil
}

// New creates a new in-memory storage engine.
func New() *Engine {
	return NewWithOptions(DefaultOptions(""))
}

// NewWithOptions creates a new in-memory storage engine with custom persistence and mode options.
func NewWithOptions(opts Options) *Engine {
	e := &Engine{
		opts:         opts,
		tables:       make(map[string]*TableData),
		fkCache:      make(map[string][]ChildFKRef),
		pendingHooks: make(map[int64]WALRecord),
		fsyncPolicy:  opts.FsyncPolicy,
		aofThreshold: opts.AOFThreshold,
	}
	if e.aofThreshold <= 0 {
		e.aofThreshold = 64 * 1024 * 1024
	}
	e.syncTablesAtomicLocked()
	return e
}

// syncTablesAtomicLocked creates an immutable copy of e.tables and stores it into tablesAtomic.
// Caller MUST hold e.mu.Lock() or be in initialization.
func (e *Engine) syncTablesAtomicLocked() {
	clone := make(map[string]*TableData, len(e.tables))
	for k, v := range e.tables {
		clone[k] = v
	}
	e.tablesAtomic.Store(&clone)
}

func (e *Engine) rebuildFKCacheLocked() {
	newCache := make(map[string][]ChildFKRef)
	for childName, td := range e.tables {
		for _, fk := range td.Schema.ForeignKeys {
			parentLower := strings.ToLower(fk.ParentTable)
			newCache[parentLower] = append(newCache[parentLower], ChildFKRef{
				ChildTable: childName,
				FK:         fk,
			})
		}
	}
	e.fkCacheMu.Lock()
	e.fkCache = newCache
	e.fkCacheMu.Unlock()

	e.syncTablesAtomicLocked()
}

// GetChildFKRefs returns cached foreign key references pointing to parentTable.
func (e *Engine) GetChildFKRefs(parentTable string) []ChildFKRef {
	e.fkCacheMu.RLock()
	defer e.fkCacheMu.RUnlock()
	if e.fkCache == nil {
		return nil
	}
	return e.fkCache[strings.ToLower(parentTable)]
}

// Type returns the human-readable storage engine backend name.
func (e *Engine) Type() string {
	return "In-Memory OCC"
}

// IsEphemeral returns true if persistence is completely disabled (pure in-memory mode).
func (e *Engine) IsEphemeral() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.dataDir == "" || (!e.opts.EnableAOF && !e.opts.EnableRDB)
}

// PersistenceSummary returns a descriptive string of the persistence mode.
func (e *Engine) PersistenceSummary() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.dataDir == "" || (!e.opts.EnableAOF && !e.opts.EnableRDB) {
		return "ephemeral"
	}
	var parts []string
	if e.opts.EnableAOF {
		parts = append(parts, "AOF")
	}
	if e.opts.EnableRDB {
		parts = append(parts, "RDB")
	}
	return strings.Join(parts, "+")
}

// TableRowCount returns the row count of a table in O(1) time across shards.
func (e *Engine) TableRowCount(tableName string) (int64, error) {
	e.mu.RLock()
	td, exists := e.tables[tableName]
	e.mu.RUnlock()
	if !exists {
		return 0, fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
	}
	return td.rowCount(), nil
}

// SetFsyncPolicy sets the disk synchronization policy for WAL/AOF.
func (e *Engine) SetFsyncPolicy(policy FsyncPolicy) {
	e.diskMu.Lock()
	defer e.diskMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.fsyncPolicy = policy
	if e.wal != nil {
		e.wal.SetPolicy(policy)
	}
}

// SetAOFThreshold sets the byte threshold for automatic AOF rewrite compaction.
func (e *Engine) SetAOFThreshold(bytes int64) {
	e.diskMu.Lock()
	defer e.diskMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.aofThreshold = bytes
}

// Open initializes the engine with default options based on directory.
func (e *Engine) Open(dir string) error {
	e.mu.RLock()
	thresh := e.aofThreshold
	policy := e.fsyncPolicy
	mode := e.opts.Mode
	e.mu.RUnlock()
	opts := DefaultOptions(dir)
	opts.Mode = mode
	if thresh > 0 {
		opts.AOFThreshold = thresh
	}
	if policy != 0 {
		opts.FsyncPolicy = policy
	}
	return e.OpenWithOptions(opts)
}

// hasWALHook reports whether a WAL hook callback is currently registered.
func (e *Engine) hasWALHook() bool {
	e.walHookMu.Lock()
	defer e.walHookMu.Unlock()
	return e.walHook != nil
}

// OpenWithOptions initializes the engine with explicit Redis-style persistence options.
func (e *Engine) OpenWithOptions(opts Options) (err error) {
	e.diskMu.Lock()
	defer e.diskMu.Unlock()
	e.mu.Lock()
	if e.stopCh != nil {
		close(e.stopCh)
		e.stopCh = nil
		e.mu.Unlock()
		e.bgWg.Wait()
		e.mu.Lock()
	}
	if e.wal != nil {
		_ = e.wal.Close()
		e.wal = nil
	}
	if e.dirLock != nil {
		_ = e.dirLock.Release()
		e.dirLock = nil
	}
	defer e.mu.Unlock()

	// [Handle Hygiene & Fail-Closed Guard] If initialization fails at any point,
	// ensure all opened resources (WAL writer, directory lock, background loop)
	// are closed and reset immediately to prevent dangling handles ([RULE:HandleHygiene]).
	defer func() {
		if err != nil {
			if e.wal != nil {
				_ = e.wal.Close()
				e.wal = nil
			}
			if e.dirLock != nil {
				_ = e.dirLock.Release()
				e.dirLock = nil
			}
			if e.stopCh != nil {
				close(e.stopCh)
				e.stopCh = nil
			}
		}
	}()

	e.closed = false
	e.isClosed.Store(false)
	e.opts = opts
	e.fsyncPolicy = opts.FsyncPolicy
	e.aofThreshold = opts.AOFThreshold
	if opts.MaxDataBytes > 0 {
		e.maxDataBytes.Store(opts.MaxDataBytes)
	}

	if opts.DataDir != "" {
		e.dataDir = filepath.Clean(opts.DataDir)
		if opts.EnableAOF || opts.EnableRDB {
			dl, lockErr := dirlock.Acquire(e.dataDir)
			if lockErr != nil {
				return fmt.Errorf("memengine: failed to acquire data directory lock: %w", lockErr)
			}
			e.dirLock = dl
		}
		if err := os.MkdirAll(e.dataDir, 0755); err != nil {
			return fmt.Errorf("failed to create data directory: %w", err)
		}

		// 1. Load baseline snapshot (RDB) if enabled or if AOF compaction snapshot exists
		var snapLSN int64
		if opts.EnableRDB || opts.EnableAOF {
			var loadErr error
			snapLSN, loadErr = e.loadDiskLocked()
			if loadErr != nil {
				return fmt.Errorf("RDB snapshot load error: %w", loadErr)
			}
			e.nextLSN.Store(snapLSN)
		}

		// 2. Replay subsequent AOF log records if enabled (SQLite WAL2 dual-file recovery)
		if opts.EnableAOF {
			compactingPath := filepath.Join(e.dataDir, "wal.aof.compacting")
			aofPath := filepath.Join(e.dataDir, "wal.aof")

			replayHandler := func(rec WALRecord) error {
				if rec.LSN <= snapLSN {
					return nil // Skip records already baked into tables.mpk
				}
				return e.applyWALRecordLocked(rec)
			}

			// If a crash occurred during AOF compaction, replay the compacting WAL first.
			// CRITICAL ([RULE:AtomicSaves]): Do NOT delete compactingPath until BOTH WAL files are replayed
			// AND the recovered state is durably persisted (fsynced + renamed + dir-synced) to tables.mpk.
			// Otherwise, a second crash during recovery would permanently lose compactingPath transactions!
			_, compactStatErr := os.Stat(compactingPath)
			if compactStatErr != nil && !os.IsNotExist(compactStatErr) && !errors.Is(compactStatErr, os.ErrNotExist) {
				return fmt.Errorf("failed to stat compacting WAL %q: %w", compactingPath, compactStatErr)
			}
			hadCompactingWAL := compactStatErr == nil
			if hadCompactingWAL {
				maxLSN, rErr := ReplayWAL(compactingPath, replayHandler)
				if rErr != nil {
					return fmt.Errorf("compacting WAL replay error: %w", rErr)
				}
				if maxLSN > e.nextLSN.Load() {
					e.nextLSN.Store(maxLSN)
				}
			}

			maxLSN, err := ReplayWAL(aofPath, replayHandler)
			if err != nil {
				return fmt.Errorf("WAL replay error: %w", err)
			}
			if maxLSN > e.nextLSN.Load() {
				e.nextLSN.Store(maxLSN)
			}

			// If we recovered from an interrupted compaction (wal.aof.compacting), durably persist the
			// combined recovered state to tables.mpk and fsync the directory BEFORE unlinking wal.aof.compacting.
			if hadCompactingWAL {
				if err := e.saveDiskSnapshotLocked(""); err != nil {
					return fmt.Errorf("failed to persist recovered snapshot before retiring compacting WAL: %w", err)
				}
				if err := os.Remove(compactingPath); err != nil && !os.IsNotExist(err) {
					return fmt.Errorf("failed to remove retired compacting WAL: %w", err)
				}
				if err := syncDir(e.dataDir); err != nil {
					return fmt.Errorf("failed to sync data directory after retiring compacting WAL: %w", err)
				}
			}

			// 3. Open WAL writer for future append-only logging
			walWriter, err := NewWALWriter(aofPath, e.fsyncPolicy)
			if err != nil {
				return fmt.Errorf("failed to initialize WAL writer: %w", err)
			}
			e.wal = walWriter

			// If AOF is already larger than threshold on startup, compact it
			if e.aofThreshold > 0 && e.wal.Size() > e.aofThreshold {
				if err := e.rewriteAOFLocked(); err != nil {
					return fmt.Errorf("failed to compact AOF on startup: %w", err)
				}
			}
		}
		e.rebuildFKCacheLocked()
	}

	// 4. Start Redis-style background snapshot / compaction timer
	if (opts.EnableRDB || opts.EnableAOF) && opts.RDBInterval > 0 && e.dataDir != "" {
		stopCh := make(chan struct{})
		e.stopCh = stopCh
		e.bgWg.Add(1)
		go e.bgSaveLoop(stopCh, opts.RDBInterval, opts.RDBMinChanges)
	}

	return nil
}

// Sync forces immediate synchronization of all pending write-ahead log buffers to disk ([RULE:ExplicitError], Scope-129).
func (e *Engine) Sync() error {
	e.mu.Lock()
	wal := e.wal
	e.mu.Unlock()
	if wal != nil {
		return wal.Sync()
	}
	return nil
}

func (e *Engine) Close() error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	e.isClosed.Store(true)

	stopCh := e.stopCh
	e.stopCh = nil
	if stopCh != nil {
		close(stopCh)
	}
	e.mu.Unlock()

	e.bgWg.Wait()

	e.diskMu.Lock()
	defer e.diskMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.syncTablesAtomicLocked()

	var saveErr, walErr, lockErr error
	if e.dataDir != "" && e.opts.EnableRDB {
		saveErr = e.saveDiskLocked()
	}
	if e.wal != nil {
		walErr = e.wal.Close()
		e.wal = nil
	}
	if e.dirLock != nil {
		lockErr = e.dirLock.Release()
		e.dirLock = nil
	}
	return errors.Join(saveErr, walErr, lockErr)
}

