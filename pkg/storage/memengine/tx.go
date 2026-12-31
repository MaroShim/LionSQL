package memengine

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/fkengine"
)

func (e *Engine) NewSession() (storage.Session, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed {
		return nil, fmt.Errorf("engine is closed")
	}
	return &Session{engine: e}, nil
}

// Session represents a client session.
type Session struct {
	engine *Engine
}

// Engine returns the underlying storage engine.
func (s *Session) Engine() storage.Engine {
	return s.engine
}

// Reset implements the SessionPool reset interface for idle sessions.
func (s *Session) Reset() error {
	return nil
}

// GetTable returns the table schema for the specified table from the underlying engine.
func (tx *Transaction) GetTable(name string) (*storage.TableSchema, error) {
	if tx.engine == nil {
		return nil, storage.ErrTableNotFound
	}
	return tx.engine.GetTable(name)
}

func (s *Session) BeginTx(opts storage.TxOptions) (storage.Transaction, error) {
	if s.engine.isClosed.Load() {
		return nil, fmt.Errorf("engine is closed")
	}

	snapLSN := opts.SnapshotLSN
	if snapLSN == 0 {
		snapLSN = s.engine.CurrentLSN()
	}
	snapTS := opts.SnapshotTimestamp
	if snapTS == 0 {
		snapTS = time.Now().UnixNano()
	}

	var sc *txScratch
	if v := s.engine.txPool.Get(); v != nil {
		sc = v.(*txScratch)
	} else {
		sc = newTxScratch()
	}

	tx := &Transaction{
		engine:            s.engine,
		txID:              s.engine.nextTxID.Add(1),
		opts:              opts,
		snapshotLSN:       snapLSN,
		snapshotTimestamp: snapTS,
		scratch:           sc,
		tableCache:        sc.tableCache,
		baseVers:          sc.baseVers,
		local:             sc.local,
		localUnique:       sc.localUnique,
		deleted:           sc.deleted,
		changes:           sc.changes,
		savepoints:        sc.savepoints,
		spNames:           sc.spNames,
		tableSet:          sc.tableSet,
		shardMasks:        sc.shardMasks,
		tableNames:        sc.tableNames,
		neededShards:      sc.neededShards,
		acquiredLocks:     sc.acquiredLocks,
		acquiredRefLocks:  sc.acquiredRefLocks,
		readCache:         sc.readCache,
	}
	if opts.ReadOnly {
		tx.snapTables = s.engine.tablesAtomic.Load()
	}
	return tx, nil
}

func (s *Session) Close() error {
	return nil
}

type changeType int

const (
	changeInsert changeType = iota
	changeUpdate
	changeDelete
)

type rowChange struct {
	kind     changeType
	table    string
	key      string
	baseVer  int64
	row      storage.Row
	rec      storage.Record
	td       *TableData
	schema   *storage.TableSchema
	shardIdx int
	walData  []byte
}

type savepointState struct {
	local       map[string]map[string]storage.Row
	baseVers    map[string]map[string]int64
	deleted     map[string]map[string]bool
	localUnique map[string]map[string]string
	changes     map[string]rowChange
	numLocks    int
	numRefLocks int
}

func cloneLocalUniqueMap(src map[string]map[string]string) map[string]map[string]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]map[string]string, len(src))
	for tbl, m := range src {
		cp := make(map[string]string, len(m))
		for k, v := range m {
			cp[k] = v
		}
		dst[tbl] = cp
	}
	return dst
}

type shardRef struct {
	tableName string
	shardIdx  int
	td        *TableData
}

type lockRef struct {
	td       *TableData
	shardIdx int
	key      string
}

type shardMask [numTableShards / 64]uint64

type txScratch struct {
	tableCache       map[string]*TableData
	baseVers         map[string]map[string]int64
	local            map[string]map[string]storage.Row
	localUnique      map[string]map[string]string
	deleted          map[string]map[string]bool
	changes          map[string]rowChange
	savepoints       map[string]savepointState
	spNames          []string
	tableSet         map[string]*TableData
	shardMasks       map[string]shardMask
	tableNames       []string
	neededShards     []shardRef
	acquiredLocks    []lockRef
	acquiredRefLocks []lockRef
	readCache        *storage.TxReadCache
}

func newTxScratch() *txScratch {
	return &txScratch{
		tableCache:    make(map[string]*TableData, 4),
		baseVers:      make(map[string]map[string]int64, 4),
		local:         make(map[string]map[string]storage.Row, 4),
		localUnique:   make(map[string]map[string]string, 4),
		deleted:       make(map[string]map[string]bool, 4),
		changes:       make(map[string]rowChange, 16),
		savepoints:    make(map[string]savepointState, 2),
		tableSet:      make(map[string]*TableData, 4),
		shardMasks:    make(map[string]shardMask, 4),
		tableNames:    make([]string, 0, 4),
		neededShards:  make([]shardRef, 0, 16),
		acquiredLocks: make([]lockRef, 0, 16),
		readCache:     storage.NewTxReadCache(16),
	}
}

// Transaction handles copy-on-write delta mutations with zero start overhead, OCC validation, and atomic commit.
type Transaction struct {
	mu                sync.Mutex
	engine            *Engine
	txID              uint64
	opts              storage.TxOptions
	snapshotLSN       int64
	snapshotTimestamp int64
	commitLSN         int64
	commitTimestamp   int64
	local             map[string]map[string]storage.Row // tableName -> key -> row
	localUnique       map[string]map[string]string      // tableName -> "idxName:keyVal" -> pkKey
	baseVers          map[string]map[string]int64       // tableName -> key -> baseVersion
	deleted           map[string]map[string]bool        // tableName -> key -> bool
	changes           map[string]rowChange              // "table:key" -> rowChange
	tableCache        map[string]*TableData             // Cached table metadata pointers per transaction
	snapTables        *map[string]*TableData            // Immutable snapshot of tables at BeginTx time
	savepoints        map[string]savepointState
	spNames           []string
	tableSet          map[string]*TableData
	shardMasks        map[string]shardMask
	tableNames        []string
	neededShards      []shardRef
	acquiredLocks     []lockRef
	acquiredRefLocks  []lockRef
	readCache         *storage.TxReadCache              // Transaction-local read cache ([RULE:ModularAbstraction])
	scratch           *txScratch
	closed            bool
	committed         bool
	inPool            bool
}

func (tx *Transaction) resetForPoolLocked() *txScratch {
	tx.engine = nil
	tx.snapshotLSN = 0
	tx.snapshotTimestamp = 0
	tx.committed = false
	tx.snapTables = nil

	// Downsize maps if oversized, else clear() to prevent GC memory retention ([RULE:BoundedBuffers])
	if len(tx.tableCache) > 64 {
		tx.tableCache = make(map[string]*TableData, 4)
	} else if tx.tableCache != nil {
		clear(tx.tableCache)
	}

	for _, m := range tx.baseVers {
		clear(m)
	}
	clear(tx.baseVers)

	for _, m := range tx.local {
		clear(m)
	}
	clear(tx.local)

	for _, m := range tx.localUnique {
		clear(m)
	}
	clear(tx.localUnique)

	for _, m := range tx.deleted {
		clear(m)
	}
	clear(tx.deleted)

	if len(tx.changes) > 128 {
		tx.changes = make(map[string]rowChange, 16)
	} else if tx.changes != nil {
		clear(tx.changes)
	}

	if tx.readCache != nil {
		tx.readCache.Reset()
	}

	clear(tx.savepoints)
	tx.spNames = tx.spNames[:0]
	clear(tx.tableSet)
	clear(tx.shardMasks)
	tx.tableNames = tx.tableNames[:0]
	tx.neededShards = tx.neededShards[:0]
	tx.releaseAcquiredLocksLocked()
	if cap(tx.acquiredLocks) > 128 {
		tx.acquiredLocks = make([]lockRef, 0, 16)
	}

	sc := tx.scratch
	if sc != nil {
		sc.tableCache = tx.tableCache
		sc.baseVers = tx.baseVers
		sc.local = tx.local
		sc.localUnique = tx.localUnique
		sc.deleted = tx.deleted
		sc.changes = tx.changes
		sc.savepoints = tx.savepoints
		sc.spNames = tx.spNames
		sc.tableSet = tx.tableSet
		sc.shardMasks = tx.shardMasks
		sc.tableNames = tx.tableNames
		sc.neededShards = tx.neededShards
		sc.acquiredLocks = tx.acquiredLocks
		sc.acquiredRefLocks = tx.acquiredRefLocks
		sc.readCache = tx.readCache
	}
	// Detach pooled containers so a stale Transaction pointer can never mutate a recycled scratch ([RULE:DoubleCloseSafety]).
	tx.scratch = nil
	tx.tableCache = nil
	tx.baseVers = nil
	tx.local = nil
	tx.localUnique = nil
	tx.deleted = nil
	tx.changes = nil
	tx.savepoints = nil
	tx.spNames = nil
	tx.tableSet = nil
	tx.shardMasks = nil
	tx.tableNames = nil
	tx.neededShards = nil
	tx.acquiredLocks = nil
	tx.acquiredRefLocks = nil
	tx.readCache = nil
	return sc
}

func (tx *Transaction) tryAcquireWriteLockLocked(td *TableData, pkKey string) error {
	return tx.tryAcquireWriteLockInternal(td, pkKey, false)
}

func (tx *Transaction) tryAcquireDeleteLockLocked(td *TableData, pkKey string) error {
	return tx.tryAcquireWriteLockInternal(td, pkKey, true)
}

func (tx *Transaction) tryAcquireWriteLockInternal(td *TableData, pkKey string, isDelete bool) error {
	if td == nil {
		return nil
	}
	td.ensureShardsInit()
	sIdx := hashShard(pkKey)
	sh := &td.shards[sIdx]
	sh.mu.Lock()
	defer sh.mu.Unlock()

	if sh.activeWriters == nil {
		sh.activeWriters = make(map[string]uint64)
	}
	if owner, exists := sh.activeWriters[pkKey]; exists && owner != tx.txID {
		return storage.ErrSerializationFailure
	}
	// Shared foreign key reference lock on parent rows only conflicts with DELETE / PK-mutation (isDelete = true).
	// Non-PK column UPDATEs (e.g. warehouse.w_ytd, district.d_next_o_id) do not orphan child rows and can safely proceed concurrently.
	if isDelete && sh.activeReaders != nil {
		if readers, hasReaders := sh.activeReaders[pkKey]; hasReaders {
			for rTxID := range readers {
				if rTxID != tx.txID {
					return storage.ErrSerializationFailure
				}
			}
		}
	}
	if _, exists := sh.activeWriters[pkKey]; !exists {
		sh.activeWriters[pkKey] = tx.txID
		tx.acquiredLocks = append(tx.acquiredLocks, lockRef{
			td:       td,
			shardIdx: sIdx,
			key:      pkKey,
		})
	}
	return nil
}

func (tx *Transaction) tryAcquireRefLockLocked(td *TableData, pkKey string) error {
	if td == nil {
		return nil
	}
	td.ensureShardsInit()
	sIdx := hashShard(pkKey)
	sh := &td.shards[sIdx]
	sh.mu.Lock()
	defer sh.mu.Unlock()

	// If another transaction is actively mutating this parent row, conflict
	if sh.activeWriters != nil {
		if owner, exists := sh.activeWriters[pkKey]; exists && owner != tx.txID {
			return storage.ErrSerializationFailure
		}
	}
	if sh.activeReaders == nil {
		sh.activeReaders = make(map[string]map[uint64]struct{})
	}
	readers, ok := sh.activeReaders[pkKey]
	if !ok {
		readers = make(map[uint64]struct{})
		sh.activeReaders[pkKey] = readers
	}
	if _, exists := readers[tx.txID]; !exists {
		readers[tx.txID] = struct{}{}
		tx.acquiredRefLocks = append(tx.acquiredRefLocks, lockRef{
			td:       td,
			shardIdx: sIdx,
			key:      pkKey,
		})
	}
	return nil
}

func (tx *Transaction) checkRefLockConflictLocked(td *TableData, pkKey string) error {
	if td == nil {
		return nil
	}
	td.ensureShardsInit()
	sIdx := hashShard(pkKey)
	sh := &td.shards[sIdx]
	sh.mu.Lock()
	defer sh.mu.Unlock()

	if sh.activeReaders != nil {
		if readers, hasReaders := sh.activeReaders[pkKey]; hasReaders {
			for rTxID := range readers {
				if rTxID != tx.txID {
					return storage.ErrSerializationFailure
				}
			}
		}
	}
	return nil
}

func (tx *Transaction) releaseAcquiredLocksLocked() {
	nLocks := len(tx.acquiredLocks)
	shrinkMap := nLocks > 128
	for _, ref := range tx.acquiredLocks {
		if ref.td != nil && ref.shardIdx >= 0 && ref.shardIdx < numTableShards {
			sh := &ref.td.shards[ref.shardIdx]
			sh.mu.Lock()
			if sh.activeWriters != nil && sh.activeWriters[ref.key] == tx.txID {
				delete(sh.activeWriters, ref.key)
				if shrinkMap && len(sh.activeWriters) == 0 {
					sh.activeWriters = nil
				}
			}
			sh.mu.Unlock()
		}
	}
	if shrinkMap {
		tx.acquiredLocks = nil
	} else {
		tx.acquiredLocks = tx.acquiredLocks[:0]
	}

	nRefLocks := len(tx.acquiredRefLocks)
	shrinkRefMap := nRefLocks > 128
	for _, ref := range tx.acquiredRefLocks {
		if ref.td != nil && ref.shardIdx >= 0 && ref.shardIdx < numTableShards {
			sh := &ref.td.shards[ref.shardIdx]
			sh.mu.Lock()
			if sh.activeReaders != nil {
				if readers, ok := sh.activeReaders[ref.key]; ok {
					delete(readers, tx.txID)
					if len(readers) == 0 {
						delete(sh.activeReaders, ref.key)
					}
				}
				if shrinkRefMap && len(sh.activeReaders) == 0 {
					sh.activeReaders = nil
				}
			}
			sh.mu.Unlock()
		}
	}
	if shrinkRefMap {
		tx.acquiredRefLocks = nil
	} else {
		tx.acquiredRefLocks = tx.acquiredRefLocks[:0]
	}
}

// releaseLocksSinceLocked releases locks acquired after the specified indices (for Savepoint rollback).
func (tx *Transaction) releaseLocksSinceLocked(savedLocks, savedRefLocks int) {
	if savedLocks >= 0 && savedLocks < len(tx.acquiredLocks) {
		toRelease := tx.acquiredLocks[savedLocks:]
		for _, ref := range toRelease {
			if ref.td != nil && ref.shardIdx >= 0 && ref.shardIdx < numTableShards {
				sh := &ref.td.shards[ref.shardIdx]
				sh.mu.Lock()
				if sh.activeWriters != nil && sh.activeWriters[ref.key] == tx.txID {
					delete(sh.activeWriters, ref.key)
				}
				sh.mu.Unlock()
			}
		}
		tx.acquiredLocks = tx.acquiredLocks[:savedLocks]
	}

	if savedRefLocks >= 0 && savedRefLocks < len(tx.acquiredRefLocks) {
		toReleaseRef := tx.acquiredRefLocks[savedRefLocks:]
		for _, ref := range toReleaseRef {
			if ref.td != nil && ref.shardIdx >= 0 && ref.shardIdx < numTableShards {
				sh := &ref.td.shards[ref.shardIdx]
				sh.mu.Lock()
				if sh.activeReaders != nil {
					if readers, ok := sh.activeReaders[ref.key]; ok {
						delete(readers, tx.txID)
						if len(readers) == 0 {
							delete(sh.activeReaders, ref.key)
						}
					}
				}
				sh.mu.Unlock()
			}
		}
		tx.acquiredRefLocks = tx.acquiredRefLocks[:savedRefLocks]
	}
}

func (tx *Transaction) releaseToPoolLocked() {
	if tx.inPool {
		return
	}
	eng := tx.engine
	sc := tx.resetForPoolLocked()
	tx.inPool = true
	if eng != nil && sc != nil {
		eng.txPool.Put(sc)
	}
}

// SnapshotLSN captures the engine LSN at transaction start for replication boundary and metadata purposes.
// It does not provide historical data visibility, snapshot isolation, or time-travel reads.
func (tx *Transaction) SnapshotLSN() int64 {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	return tx.snapshotLSN
}

// SnapshotTimestamp returns the snapshot unix nano timestamp bound at transaction start.
func (tx *Transaction) SnapshotTimestamp() int64 {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	return tx.snapshotTimestamp
}

// CommitLSN returns the committed LSN (0 if uncommitted or rolled back).
func (tx *Transaction) CommitLSN() int64 {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	return tx.commitLSN
}

// CommitTimestamp returns the committed unix nano timestamp (0 if uncommitted or rolled back).
func (tx *Transaction) CommitTimestamp() int64 {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	return tx.commitTimestamp
}

// SetReadOnly dynamically toggles the ReadOnly status of an active transaction.
func (tx *Transaction) SetReadOnly(ro bool) {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	tx.opts.ReadOnly = ro
}

// getTableLocked retrieves a *TableData, caching it per-transaction using an atomic snapshot to eliminate engine.mu RLock contention.
func (tx *Transaction) getTableLocked(tableName string) (*TableData, error) {
	if td, cached := sqlutil.MapGetFold(tx.tableCache, tableName); cached {
		if strings.EqualFold(td.SnapshotSchema().Name, tableName) {
			return td, nil
		}
		sqlutil.MapDeleteFold(tx.tableCache, tableName)
	}
	snap := tx.snapTables
	if snap == nil && tx.engine != nil {
		snap = tx.engine.tablesAtomic.Load()
	}
	if snap != nil {
		if td, exists := sqlutil.MapGetFold(*snap, tableName); exists {
			if strings.EqualFold(td.SnapshotSchema().Name, tableName) {
				tx.tableCache[tableName] = td
				return td, nil
			}
		}
	}
	// Fallback for tables created dynamically during this transaction (e.g. temporary derived tables #__dt_*,
	// or tables created by concurrent/inner operations).
	if tx.engine != nil {
		if curSnap := tx.engine.tablesAtomic.Load(); curSnap != nil {
			if td, exists := sqlutil.MapGetFold(*curSnap, tableName); exists {
				tx.tableCache[tableName] = td
				return td, nil
			}
		}
		tx.engine.mu.RLock()
		td, exists := sqlutil.MapGetFold(tx.engine.tables, tableName)
		tx.engine.mu.RUnlock()
		if exists {
			tx.tableCache[tableName] = td
			return td, nil
		}
	}
	return nil, fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
}

// getTableReadOnly retrieves a *TableData without acquiring tx.mu or engine.mu, safe for ReadOnly transactions.
func (tx *Transaction) getTableReadOnly(tableName string) (*TableData, error) {
	snap := tx.snapTables
	if snap == nil && tx.engine != nil {
		snap = tx.engine.tablesAtomic.Load()
	}
	if snap != nil {
		if td, exists := sqlutil.MapGetFold(*snap, tableName); exists {
			return td, nil
		}
	}
	if tx.engine != nil {
		if curSnap := tx.engine.tablesAtomic.Load(); curSnap != nil {
			if td, exists := sqlutil.MapGetFold(*curSnap, tableName); exists {
				return td, nil
			}
		}
		tx.engine.mu.RLock()
		td, exists := sqlutil.MapGetFold(tx.engine.tables, tableName)
		tx.engine.mu.RUnlock()
		if exists {
			return td, nil
		}
	}
	return nil, fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
}

// ListTables returns the list of table schemas visible to this transaction snapshot ([RULE:BoundedLookup]).
func (tx *Transaction) ListTables() ([]*storage.TableSchema, error) {
	snap := tx.snapTables
	if snap == nil && tx.engine != nil {
		snap = tx.engine.tablesAtomic.Load()
	}
	if snap == nil {
		return nil, nil
	}
	res := make([]*storage.TableSchema, 0, len(*snap))
	for _, td := range *snap {
		cp := td.SnapshotSchema().Clone()
		res = append(res, &cp)
	}
	sort.Slice(res, func(i, j int) bool {
		return res[i].Name < res[j].Name
	})
	return res, nil
}

func (tx *Transaction) Insert(tableName string, record storage.Record) error {
	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.closed {
		return storage.ErrTxClosed
	}
	if tx.opts.ReadOnly {
		return storage.ErrReadOnlyTransaction
	}

	return tx.insertLocked(tableName, record)
}

func (tx *Transaction) BatchInsert(tableName string, records []storage.Record) error {
	if len(records) == 0 {
		return nil
	}
	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.closed {
		return storage.ErrTxClosed
	}
	if tx.opts.ReadOnly {
		return storage.ErrReadOnlyTransaction
	}

	for _, rec := range records {
		if err := tx.insertLocked(tableName, rec); err != nil {
			return err
		}
	}
	return nil
}

func (tx *Transaction) BatchInsertRows(tableName string, rows []storage.Row) error {
	if len(rows) == 0 {
		return nil
	}
	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.closed {
		return storage.ErrTxClosed
	}
	if tx.opts.ReadOnly {
		return storage.ErrReadOnlyTransaction
	}

	td, err := tx.getTableLocked(tableName)
	if err != nil {
		return err
	}
	schema := *td.SnapshotSchema()

	for _, r := range rows {
		row := cloneRow(r)
		row, err = storage.ValidateAndNormalizeRow(&schema, row)
		if err != nil {
			return err
		}
		if _, rvIdx, hasRV := schema.RowVersionColumn(); hasRV {
			if rvIdx >= 0 && rvIdx < len(row.Values) {
				row.Values[rvIdx] = storage.BinaryValue(storage.NextRowVersion())
			}
		}
		rec := schema.RowToRecord(row)
		if err := tx.insertLocked(tableName, rec); err != nil {
			return err
		}
	}
	return nil
}

func (tx *Transaction) InsertRow(tableName string, row storage.Row) error {
	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.closed {
		return storage.ErrTxClosed
	}
	if tx.opts.ReadOnly {
		return storage.ErrReadOnlyTransaction
	}

	td, err := tx.getTableLocked(tableName)
	if err != nil {
		return err
	}
	schema := *td.SnapshotSchema()

	// Defensive copy: isolate row to eliminate caller slice mutation side-effects ([RULE:DefensiveIndexing])
	row = cloneRow(row)

	var normErr error
	row, normErr = storage.ValidateAndNormalizeRow(&schema, row)
	if normErr != nil {
		return normErr
	}

	if _, rvIdx, hasRV := schema.RowVersionColumn(); hasRV {
		if rvIdx >= 0 && rvIdx < len(row.Values) {
			row.Values[rvIdx] = storage.BinaryValue(storage.NextRowVersion())
		}
	}

	// Fast-path for tables without secondary indexes, foreign keys, composite PKs, or partitioning
	if len(schema.Indexes) == 0 && len(schema.ForeignKeys) == 0 && !schema.IsPartitioned() && !schema.IsCompositePK() {
		pkIdx := schema.PrimaryKeyIndex()
		if pkIdx >= 0 && pkIdx < len(row.Values) {
			pkVal := row.Values[pkIdx]
			if !pkVal.IsNull {
				pkKey := pkVal.String()
				if err := tx.tryAcquireWriteLockLocked(td, pkKey); err != nil {
					return err
				}
				wasDeletedLocally := tx.isLocallyDeleted(schema.Name, pkKey)
				origBaseVer := tx.getBaseVer(schema.Name, pkKey)
				if wasDeletedLocally {
				} else if _, inLocal := tx.getLocal(schema.Name, pkKey); inLocal {
					return fmt.Errorf("%w: key %q in table %q", storage.ErrKeyExists, pkKey, schema.Name)
				} else if td.hasKey(pkKey) {
					return fmt.Errorf("%w: key %q in table %q", storage.ErrKeyExists, pkKey, schema.Name)
				}
				changeKind := changeInsert
				changeBaseVer := int64(0)
				if wasDeletedLocally && origBaseVer > 0 {
					changeKind = changeUpdate
					changeBaseVer = origBaseVer
				}
				tx.putLocal(schema.Name, pkKey, row, changeBaseVer)
				tx.unmarkDeleted(schema.Name, pkKey)
				tx.changes[schema.Name+":"+pkKey] = rowChange{
					kind:     changeKind,
					table:    schema.Name,
					key:      pkKey,
					baseVer:  changeBaseVer,
					row:      row,
					td:       td,
					schema:   td.SnapshotSchema(),
					shardIdx: hashShard(pkKey),
				}
				return nil
			}
		}
	}

	rec := schema.RowToRecord(row)
	return tx.insertLocked(tableName, rec)
}

func (tx *Transaction) insertLocked(tableName string, record storage.Record) error {
	td, err := tx.getTableLocked(tableName)
	if err != nil {
		return err
	}
	snap := td.SnapshotSchema()
	tableName = snap.Name
	schema := *snap

	normalized := make(storage.Record, len(record))
	for k, v := range record {
		if col, _, ok := schema.FindColumn(k); ok {
			normalized.Set(col.Name, v)
		} else {
			normalized.Set(k, v)
		}
	}
	record = normalized

	var normErr error
	record, normErr = storage.ValidateAndNormalizeRecord(&schema, record)
	if normErr != nil {
		return normErr
	}

	if rvCol, _, hasRV := schema.RowVersionColumn(); hasRV {
		record[rvCol.Name] = storage.BinaryValue(storage.NextRowVersion())
	}

	if _, err := schema.PrimaryKeyColumn(); err != nil {
		return err
	}

	pkVal, hasPk := schema.ResolveRecordPK(record)
	if !hasPk || pkVal.IsNull {
		pkCol, _ := schema.PrimaryKeyColumn()
		colName := ""
		if pkCol != nil {
			colName = pkCol.Name
		}
		return fmt.Errorf("%w: missing primary key %q", storage.ErrNotNullViolation, colName)
	}

	pkKey := pkVal.String()
	if err := tx.tryAcquireWriteLockLocked(td, pkKey); err != nil {
		return err
	}

	// Check if key exists in local writes or engine
	if tx.isLocallyDeleted(tableName, pkKey) {
		// Was deleted locally, so insert is allowed
	} else if _, inLocal := tx.getLocal(tableName, pkKey); inLocal {
		return fmt.Errorf("%w: key %q in table %q", storage.ErrKeyExists, pkKey, tableName)
	} else {
		if td.hasKey(pkKey) {
			return fmt.Errorf("%w: key %q in table %q", storage.ErrKeyExists, pkKey, tableName)
		}
	}

	// Validate unique index constraints
	td.mu.RLock()
	for _, idxData := range td.Indexes {
		if idxData.Schema.Disabled {
			continue
		}
		if idxData.Schema.Unique && storage.MatchPartialIndexRecord(&idxData.Schema, record) {
			keyVal := extractIndexKeyFromRecord(record, &idxData.Schema)
			if !keyVal.ContainsNull() {
				existing := idxData.ScanRange(&keyVal, &keyVal)
				for _, epk := range existing {
					if epk != pkKey && !tx.isIndexKeyLocallyReleased(tableName, epk, td, &idxData.Schema, keyVal) {
						td.mu.RUnlock()
						return fmt.Errorf("%w: duplicate key %q in unique index %q", storage.ErrUniqueViolation, keyVal.String(), idxData.Schema.Name)
					}
				}
			}
		}
	}
	td.mu.RUnlock()

	hasUniqueIndex := false
	for _, idx := range schema.Indexes {
		if idx.Unique && !idx.Disabled {
			hasUniqueIndex = true
			break
		}
	}

	var pendingInsertUnique []string
	if hasUniqueIndex {
		tableUnique := tx.localUnique[tableName]
		for _, idx := range schema.Indexes {
			if idx.Disabled || !idx.Unique || !storage.MatchPartialIndexRecord(&idx, record) {
				continue
			}
			keyVal := extractIndexKeyFromRecord(record, &idx)
			if keyVal.ContainsNull() {
				continue
			}
			idxKey := localUniqueKey(idx.Name, keyVal)
			if tableUnique != nil {
				if epk, exists := tableUnique[idxKey]; exists && epk != pkKey && !tx.isLocallyDeleted(tableName, epk) {
					return fmt.Errorf("%w: duplicate key %q in unique index %q", storage.ErrUniqueViolation, keyVal.String(), idx.Name)
				}
			}
			pendingInsertUnique = append(pendingInsertUnique, idxKey)
		}
	}

	// Validate columns and types
	for _, col := range schema.Columns {
		val, found := record[col.Name]
		if !found || val.IsNull {
			if !col.Nullable && !col.PrimaryKey {
				return fmt.Errorf("%w: column %q", storage.ErrNotNullViolation, col.Name)
			}
			continue
		}
		if val.Type != col.Type {
			if col.Type == storage.TypeFloat && (val.Type == storage.TypeInt || val.Type == storage.TypeReal) {
				if val.Type == storage.TypeInt {
					val = storage.FloatValue(float64(val.IVal))
				} else {
					val = storage.FloatValue(val.FVal)
				}
				record[col.Name] = val
			} else if col.Type == storage.TypeReal && (val.Type == storage.TypeInt || val.Type == storage.TypeFloat) {
				if val.Type == storage.TypeInt {
					val = storage.RealValue(float32(val.IVal))
				} else {
					val = storage.RealValue(float32(val.FVal))
				}
				record[col.Name] = val
			} else if col.Type == storage.TypeInt && (val.Type == storage.TypeFloat || val.Type == storage.TypeReal) && val.FVal == math.Trunc(val.FVal) && val.FVal >= float64(math.MinInt64) && val.FVal < float64(math.MaxInt64) {
				val = storage.IntValue(int64(val.FVal))
				record[col.Name] = val
			} else if col.Type == storage.TypeDecimal && (val.Type == storage.TypeInt || val.Type == storage.TypeFloat || val.Type == storage.TypeReal || val.Type == storage.TypeVarChar) {
				val = storage.DecimalValue(val.String())
				if col.Scale > 0 {
					val = storage.DecimalValueFromDecimal(val.DVal.Rescale(int32(col.Scale)))
				}
				record[col.Name] = val
			} else if col.Type == storage.TypeJSON && (val.Type == storage.TypeVarChar || val.Type == storage.TypeJSON) {
				if !storage.IsValidJSON(val.SVal) {
					return fmt.Errorf("%w: column %q has invalid JSON syntax", storage.ErrInvalidJSON, col.Name)
				}
				val = storage.JSONValue(val.SVal)
				record[col.Name] = val
			} else if col.Type == storage.TypeUUID && (val.Type == storage.TypeVarChar || val.Type == storage.TypeUUID) {
				val = storage.UUIDValue(val.SVal)
				record[col.Name] = val
			} else if col.Type == storage.TypeBinary && (val.Type == storage.TypeVarChar || val.Type == storage.TypeBinary) {
				val = storage.BinaryValueFromString(val.String())
				record[col.Name] = val
			} else if col.Type == storage.TypeDate && (val.Type == storage.TypeVarChar || val.Type == storage.TypeDateTime || val.Type == storage.TypeDate) {
				dVal, err := storage.DateValueFromAnyStrict(val)
				if err != nil {
					return fmt.Errorf("%w: column %q expects date: %v", storage.ErrInvalidDataType, col.Name, err)
				}
				val = dVal
				record[col.Name] = val
			} else if col.Type == storage.TypeTime && (val.Type == storage.TypeVarChar || val.Type == storage.TypeDateTime || val.Type == storage.TypeTime) {
				val = storage.TimeValueFromAny(val)
				record[col.Name] = val
			} else if col.Type == storage.TypeBool && (val.Type == storage.TypeInt || val.Type == storage.TypeFloat || val.Type == storage.TypeVarChar || val.Type == storage.TypeDecimal) {
				val = storage.BoolValueFromAny(val)
				record[col.Name] = val
			} else if col.Type == storage.TypeDateTime && (val.Type == storage.TypeVarChar || val.Type == storage.TypeDate) {
				dt, err := storage.DateTimeValueFromAny(val)
				if err != nil {
					return fmt.Errorf("%w: column %q expects %s, got %s: %v",
						storage.ErrInvalidDataType, col.Name, col.Type, val.Type, err)
				}
				record[col.Name] = dt
			} else {
				return fmt.Errorf("%w: column %q expects %s, got %s",
					storage.ErrInvalidDataType, col.Name, col.Type, val.Type)
			}
		} else if col.Type == storage.TypeDecimal && col.Scale > 0 {
			val = storage.DecimalValueFromDecimal(val.DVal.Rescale(int32(col.Scale)))
			record[col.Name] = val
		} else if col.Type == storage.TypeJSON {
			if !storage.IsValidJSON(val.SVal) {
				return fmt.Errorf("%w: column %q has invalid JSON syntax", storage.ErrInvalidJSON, col.Name)
			}
		}
	}

	// Validate foreign keys
	if len(schema.ForeignKeys) > 0 {
		if err := tx.validateForeignKeysUnderLock(tableName, record, &schema); err != nil {
			return err
		}
	}

	wasDeletedLocally := tx.isLocallyDeleted(tableName, pkKey)
	origBaseVer := tx.getBaseVer(tableName, pkKey)

	recCopy := cloneRecord(record)
	rowCopy := schema.RecordToRow(record)

	changeKind := changeInsert
	changeBaseVer := int64(0)
	if wasDeletedLocally && origBaseVer > 0 {
		changeKind = changeUpdate
		changeBaseVer = origBaseVer
	}

	if len(pendingInsertUnique) > 0 {
		if tx.localUnique == nil {
			tx.localUnique = make(map[string]map[string]string)
		}
		tableUnique, ok := tx.localUnique[tableName]
		if !ok {
			tableUnique = make(map[string]string)
			tx.localUnique[tableName] = tableUnique
		}
		for _, idxKey := range pendingInsertUnique {
			tableUnique[idxKey] = pkKey
		}
	}

	tx.putLocal(tableName, pkKey, rowCopy, changeBaseVer)
	tx.unmarkDeleted(tableName, pkKey)

	changeKey := tableName + ":" + pkKey
	tx.changes[changeKey] = rowChange{
		kind:     changeKind,
		table:    tableName,
		key:      pkKey,
		baseVer:  changeBaseVer,
		row:      rowCopy,
		rec:      recCopy,
		td:       td,
		schema:   td.SnapshotSchema(),
		shardIdx: hashShard(pkKey),
	}

	return nil
}

func (tx *Transaction) Update(tableName string, pk storage.Value, record storage.Record) error {
	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.closed {
		return storage.ErrTxClosed
	}
	if tx.opts.ReadOnly {
		return storage.ErrReadOnlyTransaction
	}

	return tx.updateLocked(tableName, pk, record, 0)
}

func (tx *Transaction) UpdateRow(tableName string, pk storage.Value, row storage.Row) error {
	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.closed {
		return storage.ErrTxClosed
	}
	if tx.opts.ReadOnly {
		return storage.ErrReadOnlyTransaction
	}

	td, err := tx.getTableLocked(tableName)
	if err != nil {
		return err
	}
	schema := *td.SnapshotSchema()

	// Fast-path for tables without secondary indexes, foreign keys, child FK refs, or partitioning
	if len(schema.Indexes) == 0 && len(schema.ForeignKeys) == 0 && len(tx.engine.GetChildFKRefs(schema.Name)) == 0 && !schema.IsPartitioned() {
		pkKey := pk.String()
		// Primary-key mutations must move the row between keys via updateLocked (delete + insert).
		if newPkVal, ok := schema.ResolveRecordPK(schema.RowToRecord(row)); ok && !newPkVal.IsNull && newPkVal.String() != pkKey {
			return tx.updateLocked(tableName, pk, schema.RowToRecord(row), 0)
		}
		if err := tx.tryAcquireWriteLockLocked(td, pkKey); err != nil {
			return err
		}
		_, ver, err := tx.getRowAndVerUnderLock(schema.Name, pkKey, false)
		if err != nil {
			return err
		}
		tx.setBaseVer(schema.Name, pkKey, ver)
		originalBaseVer := tx.getBaseVer(schema.Name, pkKey)

		rowClone := cloneRow(row)
		var normErr error
		rowClone, normErr = storage.ValidateAndNormalizeRow(&schema, rowClone)
		if normErr != nil {
			return normErr
		}
		if _, rvIdx, hasRV := schema.RowVersionColumn(); hasRV {
			if rvIdx >= 0 && rvIdx < len(rowClone.Values) {
				rowClone.Values[rvIdx] = storage.BinaryValue(storage.NextRowVersion())
			}
		}
		for i, col := range schema.Columns {
			if i < len(rowClone.Values) && rowClone.Values[i].Type != col.Type && !rowClone.Values[i].IsNull {
				if col.Type == storage.TypeFloat && (rowClone.Values[i].Type == storage.TypeInt || rowClone.Values[i].Type == storage.TypeReal) {
					if rowClone.Values[i].Type == storage.TypeInt {
						rowClone.Values[i] = storage.FloatValue(float64(rowClone.Values[i].IVal))
					} else {
						rowClone.Values[i] = storage.FloatValue(rowClone.Values[i].FVal)
					}
				} else if col.Type == storage.TypeReal && (rowClone.Values[i].Type == storage.TypeInt || rowClone.Values[i].Type == storage.TypeFloat) {
					if rowClone.Values[i].Type == storage.TypeInt {
						rowClone.Values[i] = storage.RealValue(float32(rowClone.Values[i].IVal))
					} else {
						rowClone.Values[i] = storage.RealValue(float32(rowClone.Values[i].FVal))
					}
				} else if col.Type == storage.TypeInt && (rowClone.Values[i].Type == storage.TypeFloat || rowClone.Values[i].Type == storage.TypeReal) && rowClone.Values[i].FVal == math.Trunc(rowClone.Values[i].FVal) && rowClone.Values[i].FVal >= float64(math.MinInt64) && rowClone.Values[i].FVal < float64(math.MaxInt64) {
					rowClone.Values[i] = storage.IntValue(int64(rowClone.Values[i].FVal))
				}
			}
		}
		tx.putLocal(schema.Name, pkKey, rowClone, originalBaseVer)
		tx.unmarkDeleted(schema.Name, pkKey)
		tx.changes[schema.Name+":"+pkKey] = rowChange{
			kind:     changeUpdate,
			table:    schema.Name,
			key:      pkKey,
			baseVer:  originalBaseVer,
			row:      rowClone,
			td:       td,
			schema:   td.SnapshotSchema(),
			shardIdx: hashShard(pkKey),
		}
		return nil
	}

	rec := schema.RowToRecord(row)
	return tx.updateLocked(tableName, pk, rec, 0)
}

func (tx *Transaction) updateLocked(tableName string, pk storage.Value, record storage.Record, depth int) error {
	if depth > 16 {
		return fmt.Errorf("foreign key cascade recursion limit exceeded (max 16)")
	}

	td, err := tx.getTableLocked(tableName)
	if err != nil {
		return err
	}
	snap := td.SnapshotSchema()
	tableName = snap.Name
	schema := *snap

	pkKey := pk.String()
	if err := tx.tryAcquireWriteLockLocked(td, pkKey); err != nil {
		return err
	}
	base, ver, err := tx.getRecordAndVerUnderLock(tableName, pkKey, false)
	if err != nil {
		return err
	}

	origBaseVer := tx.getBaseVer(tableName, pkKey)
	if origBaseVer > 0 && ver != origBaseVer {
		return storage.ErrSerializationFailure
	}
	if origBaseVer == 0 {
		tx.setBaseVer(tableName, pkKey, ver)
		origBaseVer = ver
	}

	updated := make(storage.Record, len(base))
	for col, val := range base {
		updated[col] = val
	}
	for col, val := range record {
		if colSchema, _, ok := schema.FindColumn(col); ok {
			updated.Set(colSchema.Name, val)
		} else {
			updated.Set(col, val)
		}
	}

	if rvCol, _, hasRV := schema.RowVersionColumn(); hasRV {
		updated[rvCol.Name] = storage.BinaryValue(storage.NextRowVersion())
	}

	var normErr error
	updated, normErr = storage.ValidateAndNormalizeRecord(&schema, updated)
	if normErr != nil {
		return normErr
	}

	// Validate columns and types for updated row
	for _, col := range schema.Columns {
		val, found := updated[col.Name]
		if !found || val.IsNull {
			if !col.Nullable && !col.PrimaryKey {
				return fmt.Errorf("%w: column %q", storage.ErrNotNullViolation, col.Name)
			}
			continue
		}
		if val.Type != col.Type {
			if col.Type == storage.TypeFloat && (val.Type == storage.TypeInt || val.Type == storage.TypeReal) {
				if val.Type == storage.TypeInt {
					val = storage.FloatValue(float64(val.IVal))
				} else {
					val = storage.FloatValue(val.FVal)
				}
				updated[col.Name] = val
			} else if col.Type == storage.TypeReal && (val.Type == storage.TypeInt || val.Type == storage.TypeFloat) {
				if val.Type == storage.TypeInt {
					val = storage.RealValue(float32(val.IVal))
				} else {
					val = storage.RealValue(float32(val.FVal))
				}
				updated[col.Name] = val
			} else if col.Type == storage.TypeInt && (val.Type == storage.TypeFloat || val.Type == storage.TypeReal) && val.FVal == math.Trunc(val.FVal) && val.FVal >= float64(math.MinInt64) && val.FVal < float64(math.MaxInt64) {
				val = storage.IntValue(int64(val.FVal))
				updated[col.Name] = val
			} else if col.Type == storage.TypeDecimal && (val.Type == storage.TypeInt || val.Type == storage.TypeFloat || val.Type == storage.TypeReal || val.Type == storage.TypeVarChar) {
				val = storage.DecimalValue(val.String())
				if col.Scale > 0 {
					val = storage.DecimalValueFromDecimal(val.DVal.Rescale(int32(col.Scale)))
				}
				updated[col.Name] = val
			} else if col.Type == storage.TypeJSON && (val.Type == storage.TypeVarChar || val.Type == storage.TypeJSON) {
				if !storage.IsValidJSON(val.SVal) {
					return fmt.Errorf("%w: column %q has invalid JSON syntax", storage.ErrInvalidJSON, col.Name)
				}
				val = storage.JSONValue(val.SVal)
				updated[col.Name] = val
			} else if col.Type == storage.TypeUUID && (val.Type == storage.TypeVarChar || val.Type == storage.TypeUUID) {
				val = storage.UUIDValue(val.SVal)
				updated[col.Name] = val
			} else if col.Type == storage.TypeBinary && (val.Type == storage.TypeVarChar || val.Type == storage.TypeBinary) {
				val = storage.BinaryValueFromString(val.String())
				updated[col.Name] = val
			} else if col.Type == storage.TypeDate && (val.Type == storage.TypeVarChar || val.Type == storage.TypeDateTime || val.Type == storage.TypeDate) {
				val = storage.DateValueFromAny(val)
				updated[col.Name] = val
			} else if col.Type == storage.TypeTime && (val.Type == storage.TypeVarChar || val.Type == storage.TypeDateTime || val.Type == storage.TypeTime) {
				val = storage.TimeValueFromAny(val)
				updated[col.Name] = val
			} else if col.Type == storage.TypeBool && (val.Type == storage.TypeInt || val.Type == storage.TypeFloat || val.Type == storage.TypeVarChar || val.Type == storage.TypeDecimal) {
				val = storage.BoolValueFromAny(val)
				updated[col.Name] = val
			} else if col.Type == storage.TypeDateTime && (val.Type == storage.TypeVarChar || val.Type == storage.TypeDate) {
				dt, err := storage.DateTimeValueFromAny(val)
				if err != nil {
					return fmt.Errorf("%w: column %q expects %s, got %s",
						storage.ErrInvalidDataType, col.Name, col.Type, val.Type)
				}
				updated[col.Name] = dt
			} else {
				return fmt.Errorf("%w: column %q expects %s, got %s",
					storage.ErrInvalidDataType, col.Name, col.Type, val.Type)
			}
		} else if col.Type == storage.TypeDecimal && col.Scale > 0 {
			val = storage.DecimalValueFromDecimal(val.DVal.Rescale(int32(col.Scale)))
			updated[col.Name] = val
		} else if col.Type == storage.TypeJSON {
			if !storage.IsValidJSON(val.SVal) {
				return fmt.Errorf("%w: column %q has invalid JSON syntax", storage.ErrInvalidJSON, col.Name)
			}
		}
	}

	// Validate unique index constraints on updated record
	td.mu.RLock()
	for _, idxData := range td.Indexes {
		if idxData.Schema.Disabled {
			continue
		}
		if idxData.Schema.Unique && storage.MatchPartialIndexRecord(&idxData.Schema, updated) {
			keyVal := extractIndexKeyFromRecord(updated, &idxData.Schema)
			if !keyVal.ContainsNull() {
				existing := idxData.ScanRange(&keyVal, &keyVal)
				for _, epk := range existing {
					if epk != pkKey && !tx.isIndexKeyLocallyReleased(tableName, epk, td, &idxData.Schema, keyVal) {
						td.mu.RUnlock()
						return fmt.Errorf("%w: duplicate key %q in unique index %q", storage.ErrUniqueViolation, keyVal.String(), idxData.Schema.Name)
					}
				}
			}
		}
	}
	td.mu.RUnlock()

	hasUniqueUpdateIndex := false
	for _, idx := range schema.Indexes {
		if idx.Unique && !idx.Disabled {
			hasUniqueUpdateIndex = true
			break
		}
	}

	var pendingUpdateUnique []string
	if hasUniqueUpdateIndex {
		tableUnique := tx.localUnique[tableName]
		for _, idx := range schema.Indexes {
			if idx.Disabled || !idx.Unique || !storage.MatchPartialIndexRecord(&idx, updated) {
				continue
			}
			keyVal := extractIndexKeyFromRecord(updated, &idx)
			if keyVal.ContainsNull() {
				continue
			}
			idxKey := localUniqueKey(idx.Name, keyVal)
			if tableUnique != nil {
				if epk, exists := tableUnique[idxKey]; exists && epk != pkKey && !tx.isLocallyDeleted(tableName, epk) {
					return fmt.Errorf("%w: duplicate key %q in unique index %q", storage.ErrUniqueViolation, keyVal.String(), idx.Name)
				}
			}
			pendingUpdateUnique = append(pendingUpdateUnique, idxKey)
		}
	}

	// Validate foreign keys on the updated record
	if len(schema.ForeignKeys) > 0 {
		if err := tx.validateForeignKeysUnderLock(tableName, updated, &schema); err != nil {
			return err
		}
	}

	// If this table is referenced by child tables, check if any referenced columns changed
	childRefs := tx.engine.GetChildFKRefs(tableName)
	var preCascadeState *savepointState
	if depth == 0 && len(childRefs) > 0 {
		preCascadeState = &savepointState{
			local:       cloneLocalMap(tx.local),
			baseVers:    cloneBaseVersMap(tx.baseVers),
			deleted:     cloneDeletedMap(tx.deleted),
			localUnique: cloneLocalUniqueMap(tx.localUnique),
			changes:     cloneChangesMap(tx.changes),
			numLocks:    len(tx.acquiredLocks),
			numRefLocks: len(tx.acquiredRefLocks),
		}
	}
	restorePreCascade := func() {
		if preCascadeState != nil {
			tx.local = preCascadeState.local
			tx.baseVers = preCascadeState.baseVers
			tx.deleted = preCascadeState.deleted
			tx.localUnique = preCascadeState.localUnique
			tx.changes = preCascadeState.changes
			if tx.readCache != nil {
				tx.readCache.Clear()
			}
			tx.releaseLocksSinceLocked(preCascadeState.numLocks, preCascadeState.numRefLocks)
		}
	}

	// Stage local update before cascading so that child updates see the new parent row
	newPkKey := pkKey
	if newPkVal, ok := schema.ResolveRecordPK(updated); ok && !newPkVal.IsNull {
		newPkKey = newPkVal.String()
	}

	// [C.3 / T4: RULE:ConflictPrevention] If PK or referenced parent FK columns mutated, conflict with active child refLocks
	parentKeyChanged := newPkKey != pkKey
	if !parentKeyChanged && len(childRefs) > 0 {
		for _, cr := range childRefs {
			pCols := cr.FK.ParentColumns
			if len(pCols) == 0 {
				if pkCol, err := schema.PrimaryKeyColumn(); err == nil && pkCol != nil {
					pCols = []string{pkCol.Name}
				}
			}
			for _, pCol := range pCols {
				oldVal, hasOld := base.Get(pCol)
				newVal, hasNew := updated.Get(pCol)
				if hasOld != hasNew || !oldVal.Equal(newVal) {
					parentKeyChanged = true
					break
				}
			}
			if parentKeyChanged {
				break
			}
		}
	}

	if parentKeyChanged {
		if err := tx.checkRefLockConflictLocked(td, pkKey); err != nil {
			return err
		}
	}
	if newPkKey != pkKey {
		if _, existsLocal := tx.getLocal(tableName, newPkKey); existsLocal && !tx.isLocallyDeleted(tableName, newPkKey) {
			return storage.ErrKeyExists
		}
		if err := tx.tryAcquireWriteLockLocked(td, newPkKey); err != nil {
			return err
		}
	}

	// Commit local unique index updates only after all validations, snapshots, and lock checks pass.
	if len(schema.Indexes) > 0 {
		if tableUnique := tx.localUnique[tableName]; tableUnique != nil {
			for k, v := range tableUnique {
				if v == pkKey {
					delete(tableUnique, k)
				}
			}
		}
		if len(pendingUpdateUnique) > 0 {
			if tx.localUnique == nil {
				tx.localUnique = make(map[string]map[string]string)
			}
			tableUnique, ok := tx.localUnique[tableName]
			if !ok {
				tableUnique = make(map[string]string)
				tx.localUnique[tableName] = tableUnique
			}
			for _, idxKey := range pendingUpdateUnique {
				tableUnique[idxKey] = newPkKey
			}
		}
	}

	originalBaseVer := origBaseVer

	updatedRow := schema.RecordToRow(updated)
	if newPkKey != pkKey {
		tx.removeLocal(tableName, pkKey)
		tx.markDeleted(tableName, pkKey)
		tx.changes[tableName+":"+pkKey] = rowChange{
			kind:     changeDelete,
			table:    tableName,
			key:      pkKey,
			baseVer:  originalBaseVer,
			td:       td,
			shardIdx: hashShard(pkKey),
		}

		tx.putLocal(tableName, newPkKey, updatedRow, 0)
		tx.unmarkDeleted(tableName, newPkKey)
		tx.changes[tableName+":"+newPkKey] = rowChange{
			kind:     changeInsert,
			table:    tableName,
			key:      newPkKey,
			baseVer:  0,
			row:      updatedRow,
			rec:      updated,
			td:       td,
			schema:   td.SnapshotSchema(),
			shardIdx: hashShard(newPkKey),
		}
	} else {
		tx.putLocal(tableName, pkKey, updatedRow, originalBaseVer)
		tx.unmarkDeleted(tableName, pkKey)

		changeKey := tableName + ":" + pkKey
		tx.changes[changeKey] = rowChange{
			kind:     changeUpdate,
			table:    tableName,
			key:      pkKey,
			baseVer:  originalBaseVer,
			row:      updatedRow,
			rec:      updated,
			td:       td,
			schema:   td.SnapshotSchema(),
			shardIdx: hashShard(pkKey),
		}
	}

	// Handle cascading updates to child tables if any parent referenced column changed
	adapter := &memFkAdapter{tx: tx}
	fke := fkengine.New(adapter)
	if err := fke.HandleParentUpdate(tableName, base, updated, toFkChildRefs(childRefs), depth); err != nil {
		restorePreCascade()
		return err
	}

	return nil
}

func (tx *Transaction) Delete(tableName string, pk storage.Value) error {
	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.closed {
		return storage.ErrTxClosed
	}
	if tx.opts.ReadOnly {
		return storage.ErrReadOnlyTransaction
	}

	return tx.deleteLocked(tableName, pk, 0)
}

func (tx *Transaction) deleteLocked(tableName string, pk storage.Value, depth int) error {
	if depth > 16 {
		return fmt.Errorf("foreign key cascade recursion limit exceeded (max 16)")
	}

	td, err := tx.getTableLocked(tableName)
	if err != nil {
		return err
	}
	tableName = td.SnapshotSchema().Name

	pkKey := pk.String()
	if err := tx.tryAcquireDeleteLockLocked(td, pkKey); err != nil {
		return err
	}
	base, ver, err := tx.getRecordAndVerUnderLock(tableName, pkKey, false)
	if err != nil {
		return err
	}

	origBaseVer := tx.getBaseVer(tableName, pkKey)
	if origBaseVer > 0 && ver != origBaseVer {
		return storage.ErrSerializationFailure
	}
	if origBaseVer == 0 {
		tx.setBaseVer(tableName, pkKey, ver)
		origBaseVer = ver
	}

	// Find all child tables that have a foreign key referencing tableName
	childRefs := tx.engine.GetChildFKRefs(tableName)
	var preCascadeState *savepointState
	if depth == 0 && len(childRefs) > 0 {
		preCascadeState = &savepointState{
			local:       cloneLocalMap(tx.local),
			baseVers:    cloneBaseVersMap(tx.baseVers),
			deleted:     cloneDeletedMap(tx.deleted),
			localUnique: cloneLocalUniqueMap(tx.localUnique),
			changes:     cloneChangesMap(tx.changes),
			numLocks:    len(tx.acquiredLocks),
			numRefLocks: len(tx.acquiredRefLocks),
		}
	}
	restorePreCascade := func() {
		if preCascadeState != nil {
			tx.local = preCascadeState.local
			tx.baseVers = preCascadeState.baseVers
			tx.deleted = preCascadeState.deleted
			tx.localUnique = preCascadeState.localUnique
			tx.changes = preCascadeState.changes
			if tx.readCache != nil {
				tx.readCache.Clear()
			}
			tx.releaseLocksSinceLocked(preCascadeState.numLocks, preCascadeState.numRefLocks)
		}
	}

	// For each referencing child table, find rows that reference this parent row
	adapter := &memFkAdapter{tx: tx}
	fke := fkengine.New(adapter)
	if err := fke.HandleParentDelete(tableName, base, toFkChildRefs(childRefs), depth); err != nil {
		restorePreCascade()
		return err
	}

	originalBaseVer := origBaseVer

	tx.removeLocal(tableName, pkKey)
	tx.markDeleted(tableName, pkKey)

	changeKey := tableName + ":" + pkKey
	tx.changes[changeKey] = rowChange{
		kind:     changeDelete,
		table:    tableName,
		key:      pkKey,
		baseVer:  originalBaseVer,
		td:       td,
		shardIdx: hashShard(pkKey),
	}

	return nil
}

func (tx *Transaction) validateForeignKeysUnderLock(childTable string, record storage.Record, schema *storage.TableSchema) error {
	adapter := &memFkAdapter{tx: tx}
	fke := fkengine.New(adapter)
	return fke.ValidateChildInsertOrUpdate(schema, record)
}

func (tx *Transaction) parentRecordExistsUnderLock(fk storage.ForeignKeySchema, childRecord storage.Record) (bool, error) {
	parentTd, err := tx.getTableLocked(fk.ParentTable)
	if err != nil {
		return false, fmt.Errorf("%w: referenced table %q not found", storage.ErrTableNotFound, fk.ParentTable)
	}
	parentSchema := parentTd.SnapshotSchema()

	parentCols := fk.ParentColumns
	if len(parentCols) == 0 {
		pkCol, err := parentSchema.PrimaryKeyColumn()
		if err != nil || pkCol == nil {
			return false, fmt.Errorf("referenced table %q has no primary key", fk.ParentTable)
		}
		parentCols = []string{pkCol.Name}
	}

	childVals := make([]storage.Value, len(fk.ChildColumns))
	for i, cCol := range fk.ChildColumns {
		val, ok := childRecord.Get(cCol)
		if !ok || val.IsNull {
			return true, nil
		}
		childVals[i] = val
	}

	parentPkCol, _ := parentSchema.PrimaryKeyColumn()
	if parentPkCol != nil && len(parentCols) == 1 && strings.EqualFold(parentCols[0], parentPkCol.Name) {
		parentKey := childVals[0].String()
		if tx.isLocallyDeleted(fk.ParentTable, parentKey) {
			return false, nil
		}
		if _, inLocal := tx.getLocal(fk.ParentTable, parentKey); inLocal {
			return true, nil
		}
		if !parentTd.hasKey(parentKey) {
			return false, nil
		}
		// Enforce reference share lock on parent row to prevent concurrent parent deletion [FIX-FK-CONCURRENT-PARENT-LOCK-1]
		if err := tx.tryAcquireRefLockLocked(parentTd, parentKey); err != nil {
			return false, err
		}
		return true, nil
	}

	// Fast path: Check if parent table has a matching index on parentCols for O(log N) lookup
	var matchingIdx *IndexData
	parentTd.mu.RLock()
	for _, idxData := range parentTd.Indexes {
		if idxData.Schema.Disabled {
			continue
		}
		if len(idxData.Schema.Columns) == len(parentCols) {
			matchAll := true
			for ci, pCol := range parentCols {
				if !strings.EqualFold(idxData.Schema.Columns[ci], pCol) {
					matchAll = false
					break
				}
			}
			if matchAll {
				matchingIdx = idxData
				break
			}
		}
	}
	parentTd.mu.RUnlock()

	if matchingIdx != nil {
		var searchKey storage.Value
		if len(childVals) == 1 {
			searchKey = childVals[0]
		} else {
			var sb strings.Builder
			for i, v := range childVals {
				if i > 0 {
					sb.WriteByte(0)
				}
				sb.WriteString(storage.EncodeIndexKeyPart(v))
			}
			searchKey = storage.StringValue(sb.String())
		}
		pks := matchingIdx.ScanRange(&searchKey, &searchKey)
		for _, parentKey := range pks {
			if tx.isLocallyDeleted(fk.ParentTable, parentKey) {
				continue
			}
			if _, inLocal := tx.getLocal(fk.ParentTable, parentKey); inLocal {
				return true, nil
			}
			if parentTd.hasKey(parentKey) {
				// Enforce reference share lock on parent row to prevent concurrent parent deletion/mutation
				if err := tx.tryAcquireRefLockLocked(parentTd, parentKey); err != nil {
					return false, err
				}
				return true, nil
			}
		}
	}

	// Fallback scan across all rows if no matching secondary index is present
	var matchedPK string
	scanErr := parentTd.forEachRow(func(pkStr string, row storage.Row) bool {
		if tx.isLocallyDeleted(fk.ParentTable, pkStr) {
			return true
		}
		if _, inLocal := tx.getLocal(fk.ParentTable, pkStr); inLocal {
			return true
		}
		if rowMatchesFK(parentSchema, row, parentCols, childVals) {
			matchedPK = pkStr
			return false
		}
		return true
	})
	if scanErr != nil {
		return false, scanErr
	}
	if matchedPK != "" {
		// Enforce reference share lock on parent row to prevent concurrent parent deletion/mutation
		if err := tx.tryAcquireRefLockLocked(parentTd, matchedPK); err != nil {
			return false, err
		}
		return true, nil
	}

	if localRows, ok := tx.local[fk.ParentTable]; ok {
		for pkStr, row := range localRows {
			if tx.isLocallyDeleted(fk.ParentTable, pkStr) {
				continue
			}
			if rowMatchesFK(parentSchema, row, parentCols, childVals) {
				return true, nil
			}
		}
	}

	return false, nil
}

func (tx *Transaction) findMatchingChildPKsUnderLock(childTable string, fk storage.ForeignKeySchema, parentRecord storage.Record) ([]storage.Value, error) {
	childTd, err := tx.getTableLocked(childTable)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", storage.ErrTableNotFound, childTable)
	}
	childSchema := childTd.SnapshotSchema()
	if _, err := childSchema.PrimaryKeyColumn(); err != nil {
		return nil, err
	}

	pCols := fk.ParentColumns
	if len(pCols) == 0 {
		if parentTd, err := tx.getTableLocked(fk.ParentTable); err == nil && parentTd != nil {
			parentSchema := parentTd.SnapshotSchema()
			if pkCol, err := parentSchema.PrimaryKeyColumn(); err == nil && pkCol != nil {
				pCols = []string{pkCol.Name}
			}
		}
	}

	parentValues := make([]storage.Value, len(pCols))
	for i, pCol := range pCols {
		val, ok := parentRecord.Get(pCol)
		if !ok || val.IsNull {
			return nil, nil
		}
		parentValues[i] = val
	}

	var matchingPKs []storage.Value
	scanErr := childTd.forEachRow(func(pkStr string, row storage.Row) bool {
		if tx.isLocallyDeleted(childTable, pkStr) {
			return true
		}
		if _, inLocal := tx.getLocal(childTable, pkStr); inLocal {
			return true
		}
		if rowMatchesFK(childSchema, row, fk.ChildColumns, parentValues) {
			if childPK, ok := childSchema.ResolveRowPK(row); ok {
				matchingPKs = append(matchingPKs, childPK)
			}
		}
		return true
	})
	if scanErr != nil {
		return nil, scanErr
	}

	if localRows, ok := tx.local[childTable]; ok {
		for pkStr, row := range localRows {
			if tx.isLocallyDeleted(childTable, pkStr) {
				continue
			}
			if rowMatchesFK(childSchema, row, fk.ChildColumns, parentValues) {
				if childPK, ok := childSchema.ResolveRowPK(row); ok {
					matchingPKs = append(matchingPKs, childPK)
				}
			}
		}
	}

	return matchingPKs, nil
}

func recordMatchesFK(rec storage.Record, cols []string, vals []storage.Value) bool {
	if len(cols) != len(vals) {
		return false
	}
	for i, col := range cols {
		v, ok := rec[col]
		if !ok || v.IsNull {
			return false
		}
		if !valuesEqual(v, vals[i]) {
			return false
		}
	}
	return true
}

func valuesEqual(a, b storage.Value) bool {
	if a.Equal(b) {
		return true
	}
	if (a.Type == storage.TypeFloat || a.Type == storage.TypeReal) && b.Type == storage.TypeInt {
		return a.FVal == float64(b.IVal)
	}
	if a.Type == storage.TypeInt && (b.Type == storage.TypeFloat || b.Type == storage.TypeReal) {
		return float64(a.IVal) == b.FVal
	}
	if (a.Type == storage.TypeFloat && b.Type == storage.TypeReal) || (a.Type == storage.TypeReal && b.Type == storage.TypeFloat) {
		return a.FVal == b.FVal || math.Abs(a.FVal-b.FVal) < 1e-9
	}
	return false
}

func (tx *Transaction) Get(tableName string, pk storage.Value) (storage.Record, error) {
	if tx.opts.ReadOnly {
		tx.mu.Lock()
		closed := tx.closed
		tx.mu.Unlock()
		if closed {
			return nil, storage.ErrTxClosed
		}
		td, err := tx.getTableReadOnly(tableName)
		if err != nil {
			return nil, err
		}
		pkKey := pk.String()
		row, _, err := td.getRowAndVer(pkKey)
		if err != nil {
			if errors.Is(err, storage.ErrKeyNotFound) {
				return nil, fmt.Errorf("%w: key %q in table %q", storage.ErrKeyNotFound, pkKey, tableName)
			}
			return nil, err
		}
		return td.SnapshotSchema().RowToRecord(row), nil
	}

	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.closed {
		return nil, storage.ErrTxClosed
	}

	td, err := tx.getTableLocked(tableName)
	if err != nil {
		return nil, err
	}
	tableName = td.SnapshotSchema().Name

	pkKey := pk.String()
	clone := !tx.opts.ReadOnly
	rec, ver, err := tx.getRecordAndVerUnderLock(tableName, pkKey, clone)
	if err == nil && !tx.opts.ReadOnly {
		tx.setBaseVer(tableName, pkKey, ver)
	}
	return rec, err
}

func (tx *Transaction) GetRow(tableName string, pk storage.Value) (storage.Row, error) {
	if tx.opts.ReadOnly {
		tx.mu.Lock()
		closed := tx.closed
		tx.mu.Unlock()
		if closed {
			return storage.Row{}, storage.ErrTxClosed
		}
		td, err := tx.getTableReadOnly(tableName)
		if err != nil {
			return storage.Row{}, err
		}
		pkKey := pk.String()
		row, _, err := td.getRowAndVer(pkKey)
		if err != nil {
			if errors.Is(err, storage.ErrKeyNotFound) {
				return storage.Row{}, fmt.Errorf("%w: key %q in table %q", storage.ErrKeyNotFound, pkKey, tableName)
			}
			return storage.Row{}, err
		}
		return row, nil
	}

	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.closed {
		return storage.Row{}, storage.ErrTxClosed
	}

	td, err := tx.getTableLocked(tableName)
	if err != nil {
		return storage.Row{}, err
	}
	tableName = td.SnapshotSchema().Name

	pkKey := pk.String()
	clone := !tx.opts.ReadOnly
	row, ver, err := tx.getRowAndVerUnderLock(tableName, pkKey, clone)
	if err == nil && !tx.opts.ReadOnly {
		tx.setBaseVer(tableName, pkKey, ver)
	}
	return row, err
}

// GetRows retrieves multiple rows by primary key within a single lock/table resolution pass.
// Missing keys (ErrKeyNotFound) are omitted from the returned slice.
func (tx *Transaction) GetRows(tableName string, pks []storage.Value) ([]storage.Row, error) {
	if tx.opts.ReadOnly {
		tx.mu.Lock()
		closed := tx.closed
		tx.mu.Unlock()
		if closed {
			return nil, storage.ErrTxClosed
		}
		td, err := tx.getTableReadOnly(tableName)
		if err != nil {
			return nil, err
		}
		if len(pks) == 0 {
			return nil, nil
		}
		rows := make([]storage.Row, 0, len(pks))
		for i := range pks {
			pkKey := pks[i].String()
			row, _, err := td.getRowAndVer(pkKey)
			if err != nil {
				if errors.Is(err, storage.ErrKeyNotFound) {
					continue
				}
				return nil, err
			}
			rows = append(rows, row)
		}
		return rows, nil
	}

	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.closed {
		return nil, storage.ErrTxClosed
	}
	if _, err := tx.getTableLocked(tableName); err != nil {
		return nil, err
	}
	if len(pks) == 0 {
		return nil, nil
	}
	rows := make([]storage.Row, 0, len(pks))
	for i := range pks {
		pkKey := pks[i].String()
		row, ver, err := tx.getRowAndVerUnderLock(tableName, pkKey, true)
		if err != nil {
			if errors.Is(err, storage.ErrKeyNotFound) {
				continue
			}
			return nil, err
		}
		tx.setBaseVer(tableName, pkKey, ver)
		rows = append(rows, row)
	}
	return rows, nil
}

func (tx *Transaction) getRowAndVerUnderLock(tableName, pkKey string, clone bool) (storage.Row, int64, error) {
	if !tx.opts.ReadOnly {
		if tx.isLocallyDeleted(tableName, pkKey) {
			return storage.Row{}, 0, fmt.Errorf("%w: key %q in table %q", storage.ErrKeyNotFound, pkKey, tableName)
		}

		if row, found := tx.getLocal(tableName, pkKey); found {
			ver := tx.getBaseVer(tableName, pkKey)
			if td, err := tx.getTableLocked(tableName); err == nil {
				remapped, rErr := tx.remapLocalRowToSchema(tableName, pkKey, row, td.SnapshotSchema())
				if rErr != nil {
					return storage.Row{}, 0, rErr
				}
				row = remapped
			}
			if clone {
				return cloneRow(row), ver, nil
			}
			return row, ver, nil
		}

		// Check transaction-local read cache ([RULE:ZeroAllocation])
		if cached, ok := tx.readCache.Get(tableName, pkKey); ok {
			if clone {
				return cloneRow(cached.Row), cached.Ver, nil
			}
			return cached.Row, cached.Ver, nil
		}
	}

	td, err := tx.getTableLocked(tableName)
	if err != nil {
		return storage.Row{}, 0, err
	}
	row, ver, err := td.getRowAndVer(pkKey)
	if err != nil {
		if errors.Is(err, storage.ErrKeyNotFound) {
			return storage.Row{}, 0, fmt.Errorf("%w: key %q in table %q", storage.ErrKeyNotFound, pkKey, tableName)
		}
		return storage.Row{}, 0, err
	}

	if !tx.opts.ReadOnly && tx.readCache != nil {
		tx.readCache.PutRow(tableName, pkKey, row, ver)
	}

	if clone {
		return cloneRow(row), ver, nil
	}
	return row, ver, nil
}

func (tx *Transaction) getRecordAndVerUnderLock(tableName, pkKey string, clone bool) (storage.Record, int64, error) {
	row, ver, err := tx.getRowAndVerUnderLock(tableName, pkKey, false)
	if err != nil {
		return nil, 0, err
	}
	td, err := tx.getTableLocked(tableName)
	if err != nil {
		return nil, 0, err
	}
	rec := td.SnapshotSchema().RowToRecord(row)
	return rec, ver, nil
}

func (tx *Transaction) Scan(tableName string) (storage.Cursor, error) {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	return tx.scanLocked(tableName)
}

func (tx *Transaction) scanLocked(tableName string) (storage.Cursor, error) {
	if tx.closed {
		return nil, storage.ErrTxClosed
	}

	td, err := tx.getTableLocked(tableName)
	if err != nil {
		return nil, err
	}
	snapSchema, _ := td.snapshotSchemaAndLayout()
	tableName = snapSchema.Name

	tx.engine.mu.RLock()
	var keys []string
	var entries []shardEntry
	var snapLayout *FlatRecordLayout
	if tx.opts.ReadOnly || (len(tx.local[tableName]) == 0 && len(tx.deleted[tableName]) == 0) {
		keys, entries, snapSchema, snapLayout = td.snapshotEntriesAndKeysWithLayout(nil)
		tx.engine.mu.RUnlock()
		return &memCursor{
			tx:         tx,
			tableName:  tableName,
			td:         td,
			snapSchema: snapSchema,
			snapLayout: snapLayout,
			keys:       keys,
			entries:    entries,
			idx:        -1,
		}, nil
	}

	// Non-readonly with uncommitted local mutations: snapshot base entries and overlay local changes
	keys, entries, snapSchema, snapLayout = td.snapshotEntriesAndKeysWithLayout(func(k string) bool {
		return !tx.isLocallyDeleted(tableName, k)
	})
	tx.engine.mu.RUnlock()

	itemMap := make(map[string]shardEntry, len(keys))
	for i, k := range keys {
		if locRow, ok := tx.getLocal(tableName, k); ok {
			var flatBuf []byte
			if snapLayout != nil && snapSchema != nil {
				remapped, rErr := tx.remapLocalRowToSchema(tableName, k, locRow, snapSchema)
				if rErr != nil {
					return nil, rErr
				}
				var encErr error
				flatBuf, encErr = snapLayout.EncodeRowToFlat(snapSchema, remapped)
				if encErr != nil {
					return nil, fmt.Errorf("memengine: scan encode failed on table %q: %w", tableName, encErr)
				}
			}
			itemMap[k] = shardEntry{flatBuf: flatBuf}
		} else {
			itemMap[k] = entries[i]
		}
	}
	if localRows, ok := tx.local[tableName]; ok {
		for k, r := range localRows {
			if !tx.isLocallyDeleted(tableName, k) {
				var flatBuf []byte
				if snapLayout != nil && snapSchema != nil {
					remapped, rErr := tx.remapLocalRowToSchema(tableName, k, r, snapSchema)
					if rErr != nil {
						return nil, rErr
					}
					var encErr error
					flatBuf, encErr = snapLayout.EncodeRowToFlat(snapSchema, remapped)
					if encErr != nil {
						return nil, fmt.Errorf("memengine: scan encode failed on table %q: %w", tableName, encErr)
					}
				}
				itemMap[k] = shardEntry{flatBuf: flatBuf}
			}
		}
	}

	mergedKeys := make([]string, 0, len(itemMap))
	for k := range itemMap {
		mergedKeys = append(mergedKeys, k)
	}
	sort.Strings(mergedKeys)

	mergedEntries := make([]shardEntry, len(mergedKeys))
	for i, k := range mergedKeys {
		mergedEntries[i] = itemMap[k]
	}

	return &memCursor{
		tx:         tx,
		tableName:  tableName,
		td:         td,
		snapSchema: snapSchema,
		snapLayout: snapLayout,
		keys:       mergedKeys,
		entries:    mergedEntries,
		idx:        -1,
	}, nil
}

func (tx *Transaction) ScanPartitions(tableName string, partitions []string) (storage.Cursor, error) {
	if len(partitions) == 0 {
		return tx.Scan(tableName)
	}

	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.closed {
		return nil, storage.ErrTxClosed
	}

	td, err := tx.getTableLocked(tableName)
	if err != nil {
		return nil, err
	}
	snapSchema, snapLayout := td.snapshotSchemaAndLayout()
	tableName = snapSchema.Name

	if !snapSchema.IsPartitioned() {
		return tx.scanLocked(tableName)
	}

	tx.engine.mu.RLock()

	td.partMu.RLock()
	partSet := make(map[string]bool, len(partitions))
	for _, p := range partitions {
		partSet[p] = true
	}

	keySet := make(map[string]struct{})
	for p := range partSet {
		if pks, ok := td.Partitions[p]; ok {
			for pk := range pks {
				if tx.opts.ReadOnly || !tx.isLocallyDeleted(tableName, pk) {
					keySet[pk] = struct{}{}
				}
			}
		}
	}
	td.partMu.RUnlock()
	tx.engine.mu.RUnlock()

	// Check uncommitted local rows in transaction
	if !tx.opts.ReadOnly {
		if localRows, ok := tx.local[tableName]; ok {
			for pk, locRow := range localRows {
				if tx.isLocallyDeleted(tableName, pk) {
					continue
				}
				partID, err := snapSchema.ComputePartitionKeyFromRow(locRow)
				if err == nil && partSet[partID] {
					keySet[pk] = struct{}{}
				}
			}
		}
	}

	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	return &memCursor{
		tx:         tx,
		tableName:  tableName,
		td:         td,
		snapSchema: snapSchema,
		snapLayout: snapLayout,
		keys:       keys,
		idx:        -1,
	}, nil
}

func (tx *Transaction) IndexScan(tableName string, indexName string, low, high *storage.Value) (storage.Cursor, error) {
	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.closed {
		return nil, storage.ErrTxClosed
	}

	td, err := tx.getTableLocked(tableName)
	if err != nil {
		return nil, err
	}
	snapSchema, snapLayout := td.snapshotSchemaAndLayout()
	tableName = snapSchema.Name

	tx.engine.mu.RLock()
	idxData, exists := td.Indexes[indexName]
	if !exists {
		idxData, exists = sqlutil.MapGetFold(td.Indexes, indexName)
	}
	if !exists {
		tx.engine.mu.RUnlock()
		return nil, fmt.Errorf("%w: %s on table %s", storage.ErrIndexNotFound, indexName, tableName)
	}
	if idxData.Schema.Disabled {
		tx.engine.mu.RUnlock()
		return nil, fmt.Errorf("%w: index %q on table %s is disabled", storage.ErrIndexDisabled, indexName, tableName)
	}

	if tx.opts.ReadOnly || (len(tx.local[tableName]) == 0 && len(tx.deleted[tableName]) == 0) {
		candidatePKs := idxData.ScanRange(low, high)
		tx.engine.mu.RUnlock()
		return &memCursor{
			tx:         tx,
			tableName:  tableName,
			td:         td,
			snapSchema: snapSchema,
			snapLayout: snapLayout,
			keys:       candidatePKs,
			idx:        -1,
		}, nil
	}

	candidateEntries := idxData.ScanRangeEntries(low, high)
	tx.engine.mu.RUnlock()

	type indexScanItem struct {
		pk     string
		idxKey storage.Value
	}

	items := make([]indexScanItem, 0, len(candidateEntries))
	seen := make(map[string]bool, len(candidateEntries))

	for _, entry := range candidateEntries {
		pk := entry.PK
		if seen[pk] {
			continue
		}
		seen[pk] = true

		if tx.isLocallyDeleted(tableName, pk) {
			continue
		}

		if locRow, inLocal := tx.getLocal(tableName, pk); inLocal {
			idxVal := extractIndexKeyFromRowWithSchema(snapSchema, locRow, &idxData.Schema)
			if (low == nil || idxVal.Compare(*low) >= 0) && (high == nil || idxVal.Compare(*high) <= 0) {
				items = append(items, indexScanItem{pk: pk, idxKey: idxVal})
			}
			continue
		}

		items = append(items, indexScanItem{pk: pk, idxKey: entry.Key})
	}

	if localRows, ok := tx.local[tableName]; ok {
		for pk, locRow := range localRows {
			if seen[pk] || tx.isLocallyDeleted(tableName, pk) {
				continue
			}
			seen[pk] = true
			if !storage.MatchPartialIndexRow(snapSchema, &idxData.Schema, locRow) {
				continue
			}
			idxVal := extractIndexKeyFromRowWithSchema(snapSchema, locRow, &idxData.Schema)
			if (low == nil || idxVal.Compare(*low) >= 0) && (high == nil || idxVal.Compare(*high) <= 0) {
				items = append(items, indexScanItem{pk: pk, idxKey: idxVal})
			}
		}
	}

	sort.Slice(items, func(i, j int) bool {
		cmp := items[i].idxKey.Compare(items[j].idxKey)
		if cmp != 0 {
			return cmp < 0
		}
		return items[i].pk < items[j].pk
	})

	pks := make([]string, len(items))
	for i, item := range items {
		pks[i] = item.pk
	}

	return &memCursor{
		tx:         tx,
		tableName:  tableName,
		td:         td,
		snapSchema: snapSchema,
		snapLayout: snapLayout,
		keys:       pks,
		idx:        -1,
	}, nil
}

// IndexScanDesc scans the secondary index in descending order.
func (tx *Transaction) IndexScanDesc(tableName string, indexName string, low, high *storage.Value) (storage.Cursor, error) {
	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.closed {
		return nil, storage.ErrTxClosed
	}

	td, err := tx.getTableLocked(tableName)
	if err != nil {
		return nil, err
	}
	snapSchema, snapLayout := td.snapshotSchemaAndLayout()
	tableName = snapSchema.Name

	tx.engine.mu.RLock()
	idxData, exists := td.Indexes[indexName]
	if !exists {
		idxData, exists = sqlutil.MapGetFold(td.Indexes, indexName)
	}
	if !exists {
		tx.engine.mu.RUnlock()
		return nil, fmt.Errorf("%w: %s on table %s", storage.ErrIndexNotFound, indexName, tableName)
	}
	if idxData.Schema.Disabled {
		tx.engine.mu.RUnlock()
		return nil, fmt.Errorf("%w: index %q on table %s is disabled", storage.ErrIndexDisabled, indexName, tableName)
	}

	// Fast-path: When there are no local writes or in read-only transaction,
	// utilize SkipList's level-0 backward pointer for direct zero-alloc reverse iteration.
	if tx.opts.ReadOnly || (len(tx.local[tableName]) == 0 && len(tx.deleted[tableName]) == 0) {
		candidatePKs := idxData.ScanRangeDesc(low, high)
		tx.engine.mu.RUnlock()
		return &memCursor{
			tx:         tx,
			tableName:  tableName,
			td:         td,
			snapSchema: snapSchema,
			snapLayout: snapLayout,
			keys:       candidatePKs,
			idx:        -1,
		}, nil
	}

	candidateEntries := idxData.ScanRangeDescEntries(low, high)
	tx.engine.mu.RUnlock()

	type indexScanItem struct {
		pk     string
		idxKey storage.Value
	}

	items := make([]indexScanItem, 0, len(candidateEntries))
	seen := make(map[string]bool, len(candidateEntries))

	for _, entry := range candidateEntries {
		pk := entry.PK
		if seen[pk] {
			continue
		}
		seen[pk] = true

		if tx.isLocallyDeleted(tableName, pk) {
			continue
		}

		if locRow, inLocal := tx.getLocal(tableName, pk); inLocal {
			idxVal := extractIndexKeyFromRowWithSchema(snapSchema, locRow, &idxData.Schema)
			if (low == nil || idxVal.Compare(*low) >= 0) && (high == nil || idxVal.Compare(*high) <= 0) {
				items = append(items, indexScanItem{pk: pk, idxKey: idxVal})
			}
			continue
		}

		items = append(items, indexScanItem{pk: pk, idxKey: entry.Key})
	}

	if localRows, ok := tx.local[tableName]; ok {
		for pk, locRow := range localRows {
			if seen[pk] || tx.isLocallyDeleted(tableName, pk) {
				continue
			}
			seen[pk] = true
			if !storage.MatchPartialIndexRow(snapSchema, &idxData.Schema, locRow) {
				continue
			}
			idxVal := extractIndexKeyFromRowWithSchema(snapSchema, locRow, &idxData.Schema)
			if (low == nil || idxVal.Compare(*low) >= 0) && (high == nil || idxVal.Compare(*high) <= 0) {
				items = append(items, indexScanItem{pk: pk, idxKey: idxVal})
			}
		}
	}

	// Sort items descending by index key, then descending by PK
	sort.Slice(items, func(i, j int) bool {
		cmp := items[i].idxKey.Compare(items[j].idxKey)
		if cmp != 0 {
			return cmp > 0
		}
		return items[i].pk > items[j].pk
	})

	pks := make([]string, len(items))
	for i, item := range items {
		pks[i] = item.pk
	}

	return &memCursor{
		tx:         tx,
		tableName:  tableName,
		td:         td,
		snapSchema: snapSchema,
		snapLayout: snapLayout,
		keys:       pks,
		idx:        -1,
	}, nil
}

// ParsePKValue parses a string-encoded primary key back into a storage.Value.
func ParsePKValue(s string, dt storage.DataType) storage.Value {
	return storage.ParsePKValue(s, dt)
}

func (tx *Transaction) IndexOnlyScan(tableName string, indexName string, low, high *storage.Value) (storage.Cursor, error) {
	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.closed {
		return nil, storage.ErrTxClosed
	}

	td, err := tx.getTableLocked(tableName)
	if err != nil {
		return nil, err
	}
	snapSchema, snapLayout := td.snapshotSchemaAndLayout()
	tableName = snapSchema.Name

	tx.engine.mu.RLock()
	idxData, exists := td.Indexes[indexName]
	if !exists {
		idxData, exists = sqlutil.MapGetFold(td.Indexes, indexName)
	}
	if !exists {
		tx.engine.mu.RUnlock()
		return nil, fmt.Errorf("%w: %s on table %s", storage.ErrIndexNotFound, indexName, tableName)
	}
	if idxData.Schema.Disabled {
		tx.engine.mu.RUnlock()
		return nil, fmt.Errorf("%w: index %q on table %s is disabled", storage.ErrIndexDisabled, indexName, tableName)
	}

	pkCol, _ := snapSchema.PrimaryKeyColumn()
	candidateEntries := idxData.ScanRangeEntries(low, high)
	tx.engine.mu.RUnlock()

	type indexOnlyPayload struct {
		key         storage.Value
		includeVals []storage.Value
	}

	pks := make([]string, 0, len(candidateEntries))
	keyMap := make(map[string]indexOnlyPayload, len(candidateEntries))
	seen := make(map[string]bool, len(candidateEntries))

	for _, entry := range candidateEntries {
		pk := entry.PK
		if seen[pk] {
			continue
		}
		seen[pk] = true

		if !tx.opts.ReadOnly {
			if tx.isLocallyDeleted(tableName, pk) {
				continue
			}

			if locRow, inLocal := tx.getLocal(tableName, pk); inLocal {
				if !storage.MatchPartialIndexRow(snapSchema, &idxData.Schema, locRow) {
					continue
				}
				idxVal := extractIndexKeyFromRowWithSchema(snapSchema, locRow, &idxData.Schema)
				if (low == nil || idxVal.Compare(*low) >= 0) && (high == nil || idxVal.Compare(*high) <= 0) {
					pks = append(pks, pk)
					keyMap[pk] = indexOnlyPayload{
						key:         idxVal,
						includeVals: extractIncludeValuesFromRow(snapSchema, locRow, idxData.Schema.IncludeCols),
					}
				}
				continue
			}
		}

		pks = append(pks, pk)
		keyMap[pk] = indexOnlyPayload{
			key:         entry.Key,
			includeVals: entry.IncludeValues,
		}
	}

	if !tx.opts.ReadOnly {
		if localRows, ok := tx.local[tableName]; ok {
			for pk, locRow := range localRows {
				if seen[pk] || tx.isLocallyDeleted(tableName, pk) {
					continue
				}
				if !storage.MatchPartialIndexRow(snapSchema, &idxData.Schema, locRow) {
					continue
				}
				idxVal := extractIndexKeyFromRowWithSchema(snapSchema, locRow, &idxData.Schema)
				if (low == nil || idxVal.Compare(*low) >= 0) && (high == nil || idxVal.Compare(*high) <= 0) {
					pks = append(pks, pk)
					seen[pk] = true
					keyMap[pk] = indexOnlyPayload{
						key:         idxVal,
						includeVals: extractIncludeValuesFromRow(snapSchema, locRow, idxData.Schema.IncludeCols),
					}
				}
			}
		}
	}

	if !tx.opts.ReadOnly && (len(tx.local[tableName]) > 0 || len(tx.deleted[tableName]) > 0) {
		sort.Slice(pks, func(i, j int) bool {
			cmp := keyMap[pks[i]].key.Compare(keyMap[pks[j]].key)
			if cmp != 0 {
				return cmp < 0
			}
			return pks[i] < pks[j]
		})
	}

	resolver := func(pk string) (storage.Record, bool) {
		payload, ok := keyMap[pk]
		if !ok {
			return nil, false
		}
		if len(idxData.Schema.Columns) > 1 {
			if td != nil {
				if entry, curSch, curLay, exists := td.getEntryWithLayout(pk); exists {
					row, err := entry.materializeWithLayout(td.mode, curSch, curLay, nil)
					if err != nil {
						return nil, false
					}
					return curSch.RowToRecord(row), true
				}
			}
			return nil, false
		}
		rec := make(storage.Record, len(idxData.Schema.Columns)+len(idxData.Schema.IncludeCols)+1)
		if len(idxData.Schema.Columns) == 1 {
			rec[idxData.Schema.Columns[0]] = payload.key
		}
		for i, incCol := range idxData.Schema.IncludeCols {
			if i < len(payload.includeVals) {
				rec[incCol] = payload.includeVals[i]
			}
		}
		if pkCol != nil {
			rec[pkCol.Name] = ParsePKValue(pk, pkCol.Type)
		}
		return rec, true
	}

	return &memCursor{
		tx:         tx,
		tableName:  tableName,
		td:         td,
		snapSchema: snapSchema,
		snapLayout: snapLayout,
		keys:       pks,
		idx:        -1,
		resolver:   resolver,
	}, nil
}

// Validate performs pre-commit validation (OCC conflict check, unique constraint check,
// memory limit guard) without modifying in-memory shards or committing.
func (tx *Transaction) Validate() error {
	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.closed {
		return storage.ErrTxClosed
	}

	if tx.opts.ReadOnly || len(tx.changes) == 0 {
		return nil
	}

	// 1. Collect distinct table names and affected shards
	if tx.tableSet == nil {
		tx.tableSet = make(map[string]*TableData, 4)
	} else {
		clear(tx.tableSet)
	}
	if tx.shardMasks == nil {
		tx.shardMasks = make(map[string]shardMask, 4)
	} else {
		clear(tx.shardMasks)
	}
	tx.tableNames = tx.tableNames[:0]
	tx.neededShards = tx.neededShards[:0]

	for _, ch := range tx.changes {
		td := ch.td
		sIdx := ch.shardIdx
		if td == nil {
			var err error
			td, err = tx.getTableLocked(ch.table)
			if err != nil {
				if storage.IsTemporaryTable(ch.table) {
					continue
				}
				return err
			}
			sIdx = hashShard(ch.key)
		}
		if td != nil && td.dropped && storage.IsTemporaryTable(ch.table) {
			continue
		}
		tx.tableSet[ch.table] = td
		m := tx.shardMasks[ch.table]
		m[sIdx/64] |= (uint64(1) << (sIdx % 64))
		tx.shardMasks[ch.table] = m
	}

	for name := range tx.tableSet {
		tx.tableNames = append(tx.tableNames, name)
	}
	sort.Strings(tx.tableNames)

	for _, tName := range tx.tableNames {
		td := tx.tableSet[tName]
		mask := tx.shardMasks[tName]
		for sIdx := 0; sIdx < numTableShards; sIdx++ {
			if (mask[sIdx/64] & (uint64(1) << (sIdx % 64))) != 0 {
				tx.neededShards = append(tx.neededShards, shardRef{
					tableName: tName,
					shardIdx:  sIdx,
					td:        td,
				})
			}
		}
	}

	for _, tName := range tx.tableNames {
		tx.tableSet[tName].mu.RLock()
	}
	defer func() {
		for i := len(tx.neededShards) - 1; i >= 0; i-- {
			tx.neededShards[i].td.shards[tx.neededShards[i].shardIdx].mu.RUnlock()
		}
		for i := len(tx.tableNames) - 1; i >= 0; i-- {
			tx.tableSet[tx.tableNames[i]].mu.RUnlock()
		}
	}()

	for i := range tx.neededShards {
		tx.neededShards[i].td.shards[tx.neededShards[i].shardIdx].mu.RLock()
	}

	return tx.verifyOCCAndConstraintsLocked()
}

func (tx *Transaction) verifyOCCAndConstraintsLocked() error {
	var seenUniqueKeys map[string]map[string]string // lazy allocated only when unique indexes exist

	for _, ch := range tx.changes {
		td := ch.td
		sIdx := ch.shardIdx
		if td == nil {
			var err error
			td, err = tx.getTableLocked(ch.table)
			if err != nil {
				if storage.IsTemporaryTable(ch.table) {
					continue
				}
				return err
			}
			sIdx = hashShard(ch.key)
		}
		if td != nil && td.dropped && storage.IsTemporaryTable(ch.table) {
			continue
		}
		sh := &td.shards[sIdx]
		entry, exists := sh.entries[ch.key]
		curVer := entry.ver
		if ch.kind == changeInsert {
			if exists {
				return storage.ErrSerializationFailure
			}
			for _, idxData := range td.Indexes {
				if idxData.Schema.Disabled {
					continue
				}
				if idxData.Schema.Unique && storage.MatchPartialIndexRow(&td.Schema, &idxData.Schema, ch.row) {
					keyVal := extractIndexKeyFromRowWithSchema(&td.Schema, ch.row, &idxData.Schema)
					if !keyVal.ContainsNull() {
						if seenUniqueKeys == nil {
							seenUniqueKeys = make(map[string]map[string]string)
						}
						mapID := td.Schema.Name + ":" + strings.ToLower(idxData.Schema.Name)
						if seenUniqueKeys[mapID] == nil {
							seenUniqueKeys[mapID] = make(map[string]string)
						}
						encodedKey := normalizeUniqueKeyValue(keyVal)
						if otherPK, collides := seenUniqueKeys[mapID][encodedKey]; collides && otherPK != ch.key {
							return fmt.Errorf("%w: duplicate key %q in unique index %q", storage.ErrUniqueViolation, keyVal.String(), idxData.Schema.Name)
						}
						seenUniqueKeys[mapID][encodedKey] = ch.key

						existing := idxData.ScanRange(&keyVal, &keyVal)
						for _, epk := range existing {
							if epk != ch.key && !tx.isIndexKeyLocallyReleased(td.Schema.Name, epk, td, &idxData.Schema, keyVal) {
								return fmt.Errorf("%w: duplicate key %q in unique index %q", storage.ErrUniqueViolation, keyVal.String(), idxData.Schema.Name)
							}
						}
					}
				}
			}
		} else {
			if curVer != ch.baseVer {
				return storage.ErrSerializationFailure
			}
			if ch.kind == changeUpdate {
				for _, idxData := range td.Indexes {
					if idxData.Schema.Disabled {
						continue
					}
					if idxData.Schema.Unique && storage.MatchPartialIndexRow(&td.Schema, &idxData.Schema, ch.row) {
						keyVal := extractIndexKeyFromRowWithSchema(&td.Schema, ch.row, &idxData.Schema)
						if !keyVal.ContainsNull() {
							if seenUniqueKeys == nil {
								seenUniqueKeys = make(map[string]map[string]string)
							}
							mapID := td.Schema.Name + ":" + strings.ToLower(idxData.Schema.Name)
							if seenUniqueKeys[mapID] == nil {
								seenUniqueKeys[mapID] = make(map[string]string)
							}
							encodedKey := normalizeUniqueKeyValue(keyVal)
							if otherPK, collides := seenUniqueKeys[mapID][encodedKey]; collides && otherPK != ch.key {
								return fmt.Errorf("%w: duplicate key %q in unique index %q", storage.ErrUniqueViolation, keyVal.String(), idxData.Schema.Name)
							}
							seenUniqueKeys[mapID][encodedKey] = ch.key

							existing := idxData.ScanRange(&keyVal, &keyVal)
							for _, epk := range existing {
								if epk != ch.key && !tx.isIndexKeyLocallyReleased(td.Schema.Name, epk, td, &idxData.Schema, keyVal) {
									return fmt.Errorf("%w: duplicate key %q in unique index %q", storage.ErrUniqueViolation, keyVal.String(), idxData.Schema.Name)
								}
							}
						}
					}
				}
			}
		}
	}

	// Enforce in-memory engine storage memory limit guard (MEM-3)
	return tx.checkMemoryLimitLocked()
}

// checkMemoryLimitLocked enforces in-memory engine storage memory limit guard (MEM-3).
func (tx *Transaction) checkMemoryLimitLocked() error {
	if maxLimit := tx.engine.maxDataBytes.Load(); maxLimit > 0 {
		hasInsertOrUpdate := false
		for _, ch := range tx.changes {
			if ch.kind == changeInsert || ch.kind == changeUpdate {
				hasInsertOrUpdate = true
				break
			}
		}
		if hasInsertOrUpdate {
			cnt := tx.engine.commitCounter.Add(1)
			currHeap := tx.engine.cachedHeapBytes.Load()
			if cnt&127 == 0 || currHeap == 0 {
				currHeap = CurrentHeapBytes()
				tx.engine.cachedHeapBytes.Store(currHeap)
			}
			if currHeap >= maxLimit {
				currHeap = CurrentHeapBytes()
				tx.engine.cachedHeapBytes.Store(currHeap)
				if currHeap >= maxLimit {
					return fmt.Errorf("%w: in-memory engine storage memory limit exceeded (%s >= %s)",
						storage.ErrTableFull, formatBytes(currHeap), formatBytes(maxLimit))
				}
			}
		}
	}
	return nil
}

func (tx *Transaction) Commit() error {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	defer tx.releaseAcquiredLocksLocked()

	if tx.closed {
		return storage.ErrTxClosed
	}
	tx.closed = true

	if tx.opts.ReadOnly || len(tx.changes) == 0 {
		tx.committed = true
		return nil
	}

	// Enforce in-memory engine storage memory limit guard on commit path (MEM-3)
	if err := tx.checkMemoryLimitLocked(); err != nil {
		return err
	}

	defer func() {
		if !tx.committed {
			_ = tx.commitTableVariablesLocked()
			if tx.changes != nil {
				clear(tx.changes)
			}
		}
	}()

	// 1. Collect distinct table names and affected shards using 64-bit masks (zero nested map allocations)
	if tx.tableSet == nil {
		tx.tableSet = make(map[string]*TableData, 4)
	} else {
		clear(tx.tableSet)
	}
	if tx.shardMasks == nil {
		tx.shardMasks = make(map[string]shardMask, 4)
	} else {
		clear(tx.shardMasks)
	}
	tx.tableNames = tx.tableNames[:0]
	tx.neededShards = tx.neededShards[:0]

	for _, ch := range tx.changes {
		td := ch.td
		sIdx := ch.shardIdx
		if td == nil {
			var err error
			td, err = tx.getTableLocked(ch.table)
			if err != nil {
				if storage.IsTemporaryTable(ch.table) {
					continue
				}
				return err
			}
			sIdx = hashShard(ch.key)
		}
		if td != nil && td.dropped && storage.IsTemporaryTable(ch.table) {
			continue
		}
		tx.tableSet[ch.table] = td
		m := tx.shardMasks[ch.table]
		m[sIdx/64] |= (uint64(1) << (sIdx % 64))
		tx.shardMasks[ch.table] = m
	}

	for name := range tx.tableSet {
		tx.tableNames = append(tx.tableNames, name)
	}
	sort.Strings(tx.tableNames) // Strict Lock Hierarchy to prevent deadlocks ([RULE:LockHierarchy])

	for _, tName := range tx.tableNames {
		td := tx.tableSet[tName]
		mask := tx.shardMasks[tName]
		// Invariant: Iterating bit 0 to numTableShards-1 naturally guarantees ascending canonical shard order ([RULE:LockHierarchy])
		for sIdx := 0; sIdx < numTableShards; sIdx++ {
			if (mask[sIdx/64] & (uint64(1) << (sIdx % 64))) != 0 {
				tx.neededShards = append(tx.neededShards, shardRef{
					tableName: tName,
					shardIdx:  sIdx,
					td:        td,
				})
			}
		}
	}

	// 2. Acquire Intent-Shared RLock on affected tables (prevents concurrent DDL DROP/TRUNCATE)
	for i, tName := range tx.tableNames {
		td := tx.tableSet[tName]
		td.mu.RLock()
		if td.dropped {
			if !storage.IsTemporaryTable(tName) {
				td.mu.RUnlock()
				for j := i - 1; j >= 0; j-- {
					tx.tableSet[tx.tableNames[j]].mu.RUnlock()
				}
				return fmt.Errorf("%w: table %q was dropped concurrently", storage.ErrTableNotFound, tName)
			}
		}
	}

	// 2.1 Serialize concurrent commits on tables with unique indexes in canonical sorted order
	// so two transactions inserting the same unique key cannot both pass validation and write to WAL.
	var uniqueLocked []*TableData
	for _, tName := range tx.tableNames {
		td := tx.tableSet[tName]
		hasUnique := false
		for _, idx := range td.Schema.Indexes {
			if idx.Unique && !idx.Disabled {
				hasUnique = true
				break
			}
		}
		if hasUnique {
			td.uniqueMu.Lock()
			uniqueLocked = append(uniqueLocked, td)
		}
	}

	var shardsLocked bool
	var unlocked bool
	unlockAll := func() {
		if unlocked {
			return
		}
		unlocked = true
		if shardsLocked {
			for i := len(tx.neededShards) - 1; i >= 0; i-- {
				tx.neededShards[i].td.shards[tx.neededShards[i].shardIdx].mu.Unlock()
			}
		}
		for i := len(uniqueLocked) - 1; i >= 0; i-- {
			uniqueLocked[i].uniqueMu.Unlock()
		}
		for i := len(tx.tableNames) - 1; i >= 0; i-- {
			tx.tableSet[tx.tableNames[i]].mu.RUnlock()
		}
	}
	defer unlockAll()

	// 3.1 Remap rows to current table schema and pre-encode WAL payloads BEFORE acquiring shard exclusive locks
	needWAL := (tx.engine.wal != nil || tx.engine.hasWALHook())
	if len(tx.changes) > 0 {
		for chKey, ch := range tx.changes {
			if ch.kind == changeDelete {
				continue
			}
			td := ch.td
			if td == nil {
				td = tx.tableSet[ch.table]
			}
			if td != nil {
				remapped, rErr := remapRowToSchema(ch.row, ch.schema, &td.Schema)
				if rErr != nil {
					return rErr
				}
				ch.row = remapped
				if td.snapSchema != nil {
					ch.schema = td.snapSchema
				} else {
					ch.schema = &td.Schema
				}
				if needWAL && !storage.IsTemporaryTable(ch.table) {
					rawData, err := storage.EncodeRow(&td.Schema, ch.row)
					if err != nil {
						return fmt.Errorf("memengine: failed to serialize row for WAL table %s: %w", td.Schema.Name, err)
					}
					ch.walData = rawData
				}
				tx.changes[chKey] = ch
			}
		}
	}

	// 4. Acquire exclusive lock on each affected shard in strict canonical order
	for i := range tx.neededShards {
		tx.neededShards[i].td.shards[tx.neededShards[i].shardIdx].mu.Lock()
	}
	shardsLocked = true

	// 5. Verify OCC version conflicts and unique constraints
	if err := tx.verifyOCCAndConstraintsLocked(); err != nil {
		return err
	}

	// 5.1 Pre-build in-memory change items, encode flat buffers, and enforce MaxPartitionsPerTable
	// BEFORE appending/fsyncing WAL so no fallible check can abort after WAL persistence.
	type changeItem struct {
		ch        rowChange
		td        *TableData
		sh        *tableShard
		sIdx      int
		hadOld    bool
		oldEntry  shardEntry
		oldRow    storage.Row
		flatBuf   []byte
		newPartID string
		oldPartID string
	}
	items := make([]changeItem, 0, len(tx.changes))
	for _, ch := range tx.changes {
		td := ch.td
		sIdx := ch.shardIdx
		if td == nil {
			var err error
			td, err = tx.getTableLocked(ch.table)
			if err != nil {
				if storage.IsTemporaryTable(ch.table) {
					continue
				}
				return err
			}
			sIdx = hashShard(ch.key)
		}
		if td != nil && td.dropped && storage.IsTemporaryTable(ch.table) {
			continue
		}
		sh := &td.shards[sIdx]
		oldEntry, hadOld := sh.entries[ch.key]
		oldRow, err := oldEntry.materialize(td)
		if err != nil {
			return err
		}

		var flatBuf []byte
		if td.mode == MemoryCompact && td.layout != nil && (ch.kind == changeInsert || ch.kind == changeUpdate) {
			var err error
			flatBuf, err = td.layout.EncodeRowToFlat(&td.Schema, ch.row)
			if err != nil {
				return err
			}
		}

		var newPartID, oldPartID string
		if td.Schema.IsPartitioned() {
			if ch.kind == changeInsert || ch.kind == changeUpdate {
				var err error
				newPartID, err = td.Schema.ComputePartitionKeyFromRow(ch.row)
				if err != nil {
					return err
				}
			}
			if (ch.kind == changeUpdate || ch.kind == changeDelete) && hadOld {
				var err error
				oldPartID, err = td.Schema.ComputePartitionKeyFromRow(oldRow)
				if err != nil {
					return err
				}
			}
		}

		items = append(items, changeItem{
			ch:        ch,
			td:        td,
			sh:        sh,
			sIdx:      sIdx,
			hadOld:    hadOld,
			oldEntry:  oldEntry,
			oldRow:    oldRow,
			flatBuf:   flatBuf,
			newPartID: newPartID,
			oldPartID: oldPartID,
		})
	}

	// Guardrail: enforce MaxPartitionsPerTable (1024) before persisting WAL or mutating any shard.
	var pendingPartsByTable map[*TableData]map[string]struct{}
	for _, item := range items {
		if !item.td.Schema.IsPartitioned() || item.newPartID == "" {
			continue
		}
		if pendingPartsByTable == nil {
			pendingPartsByTable = make(map[*TableData]map[string]struct{})
		}
		set := pendingPartsByTable[item.td]
		if set == nil {
			set = make(map[string]struct{})
			pendingPartsByTable[item.td] = set
		}
		set[item.newPartID] = struct{}{}
	}
	for td, newSet := range pendingPartsByTable {
		td.partMu.Lock()
		newCount := 0
		for pID := range newSet {
			if _, exists := td.Partitions[pID]; !exists {
				newCount++
			}
		}
		overLimit := len(td.Partitions)+newCount > storage.MaxPartitionsPerTable
		td.partMu.Unlock()
		if overLimit {
			return storage.ErrTooManyPartitions
		}
	}

	// 6. Assign monotonic LSN and persist WAL frame while shard locks are still held (Point of No Return)
	// Crucial: WAL fsync MUST succeed before modifying in-memory shards or secondary index entries.
	// This guarantees that:
	// a) If WAL append or fsync fails, in-memory state is 100% clean with zero need for complex rollbacks.
	// b) Existing unique index entries are NOT prematurely deleted during long disk I/O / fsync windows,
	//    preventing concurrent transactions from stealing unique keys during a failing or in-flight commit.
	var walRec WALRecord
	var walSeq int64
	var forceSync bool
	if needWAL && len(tx.changes) > 0 {
		ops := make([]WALOp, 0, len(tx.changes))
		for _, ch := range tx.changes {
			if storage.IsTemporaryTable(ch.table) {
				continue
			}
			chTD := ch.td
			if chTD == nil {
				var err error
				chTD, err = tx.getTableLocked(ch.table)
				if err != nil {
					return err
				}
			}
			walTableName := ch.table
			if chTD != nil {
				if chTD.Schema.Name != "" {
					walTableName = chTD.Schema.Name
				}
				if storage.IsMemoryOnlyDurability(chTD.Schema.Durability) {
					continue
				}
				if storage.IsSyncAlwaysDurability(chTD.Schema.Durability) {
					forceSync = true
				}
			}
			var opType WALOpType
			switch ch.kind {
			case changeInsert:
				opType = OpInsert
			case changeUpdate:
				opType = OpUpdate
			case changeDelete:
				opType = OpDelete
			}
			rawData := ch.walData
			if rawData == nil && ch.kind != changeDelete {
				if chTD != nil {
					var err error
					rawData, err = storage.EncodeRow(&chTD.Schema, ch.row)
					if err != nil {
						return fmt.Errorf("memengine: failed to serialize row for WAL table %s: %w", walTableName, err)
					}
				}
			}
			if rawData == nil && ch.kind != changeDelete {
				return fmt.Errorf("memengine: missing serialized row data for WAL table %s", walTableName)
			}
			ops = append(ops, WALOp{
				Type:    opType,
				Table:   walTableName,
				Key:     ch.key,
				Data:    rawData,
				BaseVer: ch.baseVer,
			})
		}
		if len(ops) > 0 {
			var err error
			walRec, walSeq, err = tx.engine.appendWALFrameLocked(ops)
			if err != nil {
				tx.engine.skipWALHookLSN(walRec.LSN)
				return err
			}
		} else {
			tx.commitLSN = tx.engine.nextLSN.Add(1)
			tx.commitTimestamp = time.Now().UnixNano()
		}
	} else {
		if len(tx.changes) > 0 {
			tx.engine.changesSinceSave.Add(int64(len(tx.changes)))
			tx.commitLSN = tx.engine.nextLSN.Add(1)
		} else {
			tx.commitLSN = tx.snapshotLSN
		}
		tx.commitTimestamp = time.Now().UnixNano()
	}

	// 7. Perform group commit fsync before in-memory mutations
	if needWAL && walSeq > 0 {
		if err := tx.engine.finishWALCommitLocked(walSeq, forceSync); err != nil {
			tx.engine.skipWALHookLSN(walRec.LSN)
			return err
		}
		tx.commitLSN = walRec.LSN
		tx.commitTimestamp = walRec.Timestamp
	}

	// 8. Apply in-memory shard changes and update secondary indexes
	type undoKind uint8
	const (
		undoRestoreShardEntry undoKind = iota
		undoDeleteShardEntry
		undoAddPartitionKey
		undoRemovePartitionKey
		undoInsertIndexEntry
		undoDeleteIndexEntry
	)

	type commitUndoOp struct {
		kind     undoKind
		sh       *tableShard
		td       *TableData
		key      string
		partID   string
		idxData  *IndexData
		idxKey   storage.Value
		incVals  []storage.Value
		oldEntry shardEntry
	}

	undos := make([]commitUndoOp, 0, len(items)*4)

	rollbackApplied := func() error {
		var rbErrs []error
		for i := len(undos) - 1; i >= 0; i-- {
			u := undos[i]
			switch u.kind {
			case undoRestoreShardEntry:
				u.sh.entries[u.key] = u.oldEntry
			case undoDeleteShardEntry:
				delete(u.sh.entries, u.key)
			case undoAddPartitionKey:
				u.td.addPartitionKey(u.partID, u.key)
			case undoRemovePartitionKey:
				u.td.removePartitionKey(u.partID, u.key)
			case undoInsertIndexEntry:
				if err := u.idxData.Insert(u.idxKey, u.key, u.incVals); err != nil {
					rbErrs = append(rbErrs, fmt.Errorf("memengine: failed to restore index %s for key %s: %w", u.idxData.Schema.Name, u.key, err))
				}
			case undoDeleteIndexEntry:
				u.idxData.Delete(u.idxKey, u.key)
			}
		}
		if len(rbErrs) > 0 {
			return errors.Join(rbErrs...)
		}
		return nil
	}

	wrapCommitErr := func(cause error) error {
		if rbErr := rollbackApplied(); rbErr != nil {
			return fmt.Errorf("%w (critical rollback failure: %v)", cause, rbErr)
		}
		return cause
	}

	// Phase A: Remove old index entries for all updates and deletes first,
	// so that reused unique keys within the same transaction do not collide.
	for _, item := range items {
		if (item.ch.kind == changeUpdate || item.ch.kind == changeDelete) && item.hadOld {
			for _, idxData := range item.td.Indexes {
				if idxData.Schema.Disabled || !storage.MatchPartialIndexRow(&item.td.Schema, &idxData.Schema, item.oldRow) {
					continue
				}
				oldKey := extractIndexKeyFromRowWithSchema(&item.td.Schema, item.oldRow, &idxData.Schema)
				incVals := extractIncludeValuesFromRow(&item.td.Schema, item.oldRow, idxData.Schema.IncludeCols)
				idxData.Delete(oldKey, item.ch.key)
				undos = append(undos, commitUndoOp{
					kind:    undoInsertIndexEntry,
					idxData: idxData,
					idxKey:  oldKey,
					key:     item.ch.key,
					incVals: incVals,
				})
			}
		}
	}

	// Phase B: Apply table row updates and insert new index entries
	for _, item := range items {
		ch := item.ch
		td := item.td
		sh := item.sh
		oldEntry := item.oldEntry
		hadOld := item.hadOld

		switch ch.kind {
		case changeInsert:
			sh.entries[ch.key] = shardEntry{ver: 1, flatBuf: item.flatBuf}
			undos = append(undos, commitUndoOp{
				kind: undoDeleteShardEntry,
				sh:   sh,
				key:  ch.key,
			})

			if td.Schema.IsPartitioned() && item.newPartID != "" {
				td.addPartitionKey(item.newPartID, ch.key)
				undos = append(undos, commitUndoOp{
					kind:   undoRemovePartitionKey,
					td:     td,
					partID: item.newPartID,
					key:    ch.key,
				})
			}

			for _, idxData := range td.Indexes {
				if idxData.Schema.Disabled || !storage.MatchPartialIndexRow(&td.Schema, &idxData.Schema, ch.row) {
					continue
				}
				newKey := extractIndexKeyFromRowWithSchema(&td.Schema, ch.row, &idxData.Schema)
				incVals := extractIncludeValuesFromRow(&td.Schema, ch.row, idxData.Schema.IncludeCols)
				if err := idxData.Insert(newKey, ch.key, incVals); err != nil {
					return wrapCommitErr(err)
				}
				undos = append(undos, commitUndoOp{
					kind:    undoDeleteIndexEntry,
					idxData: idxData,
					idxKey:  newKey,
					key:     ch.key,
				})
			}

		case changeUpdate:
			sh.entries[ch.key] = shardEntry{ver: ch.baseVer + 1, flatBuf: item.flatBuf}
			undos = append(undos, commitUndoOp{
				kind:     undoRestoreShardEntry,
				sh:       sh,
				key:      ch.key,
				oldEntry: oldEntry,
			})

			if td.Schema.IsPartitioned() && item.oldPartID != item.newPartID {
				if item.oldPartID != "" {
					td.removePartitionKey(item.oldPartID, ch.key)
					undos = append(undos, commitUndoOp{
						kind:   undoAddPartitionKey,
						td:     td,
						partID: item.oldPartID,
						key:    ch.key,
					})
				}
				if item.newPartID != "" {
					td.addPartitionKey(item.newPartID, ch.key)
					undos = append(undos, commitUndoOp{
						kind:   undoRemovePartitionKey,
						td:     td,
						partID: item.newPartID,
						key:    ch.key,
					})
				}
			}

			for _, idxData := range td.Indexes {
				if idxData.Schema.Disabled || !storage.MatchPartialIndexRow(&td.Schema, &idxData.Schema, ch.row) {
					continue
				}
				newKey := extractIndexKeyFromRowWithSchema(&td.Schema, ch.row, &idxData.Schema)
				incVals := extractIncludeValuesFromRow(&td.Schema, ch.row, idxData.Schema.IncludeCols)
				if err := idxData.Insert(newKey, ch.key, incVals); err != nil {
					return wrapCommitErr(err)
				}
				undos = append(undos, commitUndoOp{
					kind:    undoDeleteIndexEntry,
					idxData: idxData,
					idxKey:  newKey,
					key:     ch.key,
				})
			}

		case changeDelete:
			delete(sh.entries, ch.key)
			undos = append(undos, commitUndoOp{
				kind:     undoRestoreShardEntry,
				sh:       sh,
				key:      ch.key,
				oldEntry: oldEntry,
			})

			if td.Schema.IsPartitioned() && hadOld && item.oldPartID != "" {
				td.removePartitionKey(item.oldPartID, ch.key)
				undos = append(undos, commitUndoOp{
					kind:   undoAddPartitionKey,
					td:     td,
					partID: item.oldPartID,
					key:    ch.key,
				})
			}
		}
	}

	// Release shard and table locks after all mutations are applied
	unlockAll()

	tx.committed = true
	if tx.changes != nil {
		clear(tx.changes)
	}

	if walRec.LSN > 0 {
		tx.engine.notifyWALHook(walRec)
	}

	return nil
}

func (tx *Transaction) Rollback() error {
	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.inPool {
		return storage.ErrTxClosed
	}

	// Commit any changes to table variables (@table_var / __tv_*) only if not already committed.
	// Per MS SQL Server T-SQL standard, table variables are exempt from transaction rollback.
	var tvErr error
	if !tx.committed {
		if err := tx.commitTableVariablesLocked(); err != nil {
			tvErr = fmt.Errorf("memengine: failed to commit table variable changes during rollback: %w", err)
		}
	}

	tx.closed = true
	tx.releaseToPoolLocked()
	return tvErr
}

// IsClosed reports whether the transaction has been committed, rolled back, or closed.
func (tx *Transaction) IsClosed() bool {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	return tx.closed
}

func (tx *Transaction) commitTableVariablesLocked() error {
	if len(tx.changes) == 0 {
		return nil
	}
	var tvChanges []rowChange
	for _, ch := range tx.changes {
		if storage.IsTableVariable(ch.table) {
			tvChanges = append(tvChanges, ch)
		}
	}
	if len(tvChanges) == 0 {
		return nil
	}

	var errs []error
	for _, ch := range tvChanges {
		td := ch.td
		if td == nil {
			var err error
			td, err = tx.getTableLocked(ch.table)
			if err != nil {
				errs = append(errs, fmt.Errorf("table %q not found for table variable change: %w", ch.table, err))
				continue
			}
		}
		sIdx := ch.shardIdx
		if sIdx < 0 || sIdx >= numTableShards {
			sIdx = hashShard(ch.key)
		}
		sh := &td.shards[sIdx]
		td.mu.RLock()
		sh.mu.Lock()
		oldEntry, hadOld := sh.entries[ch.key]
		var oldRow storage.Row
		if hadOld {
			oldRow, _ = oldEntry.materialize(td)
		}

		switch ch.kind {
		case changeInsert:
			remapped, rErr := remapRowToSchema(ch.row, ch.schema, &td.Schema)
			if rErr != nil {
				errs = append(errs, rErr)
				break
			}
			ch.row = remapped
			if flatBuf, err := td.layout.EncodeRowToFlat(&td.Schema, ch.row); err == nil {
				sh.entries[ch.key] = shardEntry{ver: 1, flatBuf: flatBuf}
			} else {
				errs = append(errs, fmt.Errorf("table variable %q encode flat row failed: %w", td.Schema.Name, err))
			}
			for _, idxData := range td.Indexes {
				if idxData.Schema.Disabled || !storage.MatchPartialIndexRow(&td.Schema, &idxData.Schema, ch.row) {
					continue
				}
				newKey := extractIndexKeyFromRowWithSchema(&td.Schema, ch.row, &idxData.Schema)
				incVals := extractIncludeValuesFromRow(&td.Schema, ch.row, idxData.Schema.IncludeCols)
				if err := idxData.Insert(newKey, ch.key, incVals); err != nil {
					errs = append(errs, fmt.Errorf("table variable %q index %q insert failed: %w", td.Schema.Name, idxData.Schema.Name, err))
				}
			}
		case changeUpdate:
			remapped, rErr := remapRowToSchema(ch.row, ch.schema, &td.Schema)
			if rErr != nil {
				errs = append(errs, rErr)
				break
			}
			ch.row = remapped
			if flatBuf, err := td.layout.EncodeRowToFlat(&td.Schema, ch.row); err == nil {
				sh.entries[ch.key] = shardEntry{ver: ch.baseVer + 1, flatBuf: flatBuf}
			} else {
				errs = append(errs, fmt.Errorf("table variable %q encode flat row failed: %w", td.Schema.Name, err))
			}
			for _, idxData := range td.Indexes {
				if idxData.Schema.Disabled {
					continue
				}
				if hadOld && storage.MatchPartialIndexRow(&td.Schema, &idxData.Schema, oldRow) {
					oldKey := extractIndexKeyFromRowWithSchema(&td.Schema, oldRow, &idxData.Schema)
					idxData.Delete(oldKey, ch.key)
				}
				if storage.MatchPartialIndexRow(&td.Schema, &idxData.Schema, ch.row) {
					newKey := extractIndexKeyFromRowWithSchema(&td.Schema, ch.row, &idxData.Schema)
					incVals := extractIncludeValuesFromRow(&td.Schema, ch.row, idxData.Schema.IncludeCols)
					if err := idxData.Insert(newKey, ch.key, incVals); err != nil {
						errs = append(errs, fmt.Errorf("table variable %q index %q update insert failed: %w", td.Schema.Name, idxData.Schema.Name, err))
					}
				}
			}
		case changeDelete:
			delete(sh.entries, ch.key)
			if hadOld {
				for _, idxData := range td.Indexes {
					if idxData.Schema.Disabled || !storage.MatchPartialIndexRow(&td.Schema, &idxData.Schema, oldRow) {
						continue
					}
					oldKey := extractIndexKeyFromRowWithSchema(&td.Schema, oldRow, &idxData.Schema)
					idxData.Delete(oldKey, ch.key)
				}
			}
		}
		sh.mu.Unlock()
		td.mu.RUnlock()
	}

	// Purge processed table variable changes from tx.changes so that
	// subsequent commit/rollback operations are completely idempotent.
	for _, ch := range tvChanges {
		changeKey := ch.table + ":" + ch.key
		delete(tx.changes, changeKey)
	}

	return errors.Join(errs...)
}

func (tx *Transaction) Savepoint(name string) error {
	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.closed {
		return storage.ErrTxClosed
	}

	normName := strings.ToLower(strings.TrimSpace(name))
	if normName == "" {
		return fmt.Errorf("savepoint name cannot be empty")
	}

	if tx.savepoints == nil {
		tx.savepoints = make(map[string]savepointState)
	}

	// [RULE:BoundedBuffers] Enforce explicit savepoint count limit per transaction (MaxSavepointsPerTx = 128)
	if len(tx.savepoints) >= storage.MaxSavepointsPerTx {
		if _, exists := tx.savepoints[normName]; !exists {
			return storage.ErrTooManySavepoints
		}
	}

	state := savepointState{
		local:       cloneLocalMap(tx.local),
		baseVers:    cloneBaseVersMap(tx.baseVers),
		deleted:     cloneDeletedMap(tx.deleted),
		localUnique: cloneLocalUniqueMap(tx.localUnique),
		changes:     cloneChangesMap(tx.changes),
		numLocks:    len(tx.acquiredLocks),
		numRefLocks: len(tx.acquiredRefLocks),
	}

	for i, n := range tx.spNames {
		if n == normName {
			tx.spNames = append(tx.spNames[:i], tx.spNames[i+1:]...)
			break
		}
	}
	tx.spNames = append(tx.spNames, normName)
	tx.savepoints[normName] = state
	return nil
}

func (tx *Transaction) RollbackTo(name string) error {
	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.closed {
		return storage.ErrTxClosed
	}

	normName := strings.ToLower(strings.TrimSpace(name))
	state, exists := tx.savepoints[normName]
	if !exists {
		return fmt.Errorf("%w: %s", storage.ErrSavepointNotFound, name)
	}

	// Preserve changes to table variables across savepoint rollback per T-SQL standard
	tvChanges := make(map[string]rowChange)
	for k, ch := range tx.changes {
		if storage.IsTableVariable(ch.table) {
			tvChanges[k] = ch
		}
	}
	tvLocal := cloneTableVarMap(tx.local)
	tvBaseVers := cloneTableVarMap(tx.baseVers)
	tvDeleted := cloneTableVarMap(tx.deleted)
	tvLocalUnique := cloneTableVarMap(tx.localUnique)

	// Restore snapshot state and invalidate readCache so rolled-back mutations are never served
	tx.local = cloneLocalMap(state.local)
	tx.baseVers = cloneBaseVersMap(state.baseVers)
	tx.deleted = cloneDeletedMap(state.deleted)
	tx.localUnique = cloneLocalUniqueMap(state.localUnique)
	tx.changes = cloneChangesMap(state.changes)
	if tx.readCache != nil {
		tx.readCache.Clear()
	}

	// Release row locks and reference locks acquired after this savepoint
	tx.releaseLocksSinceLocked(state.numLocks, state.numRefLocks)

	for k, ch := range tvChanges {
		tx.changes[k] = ch
	}
	replaceTableVarEntries(tx.local, tvLocal)
	replaceTableVarEntries(tx.baseVers, tvBaseVers)
	replaceTableVarEntries(tx.deleted, tvDeleted)
	replaceTableVarEntries(tx.localUnique, tvLocalUnique)

	// Invalidate subsequent savepoints defined after this savepoint
	idx := -1
	for i, n := range tx.spNames {
		if n == normName {
			idx = i
			break
		}
	}
	if idx >= 0 {
		for i := idx + 1; i < len(tx.spNames); i++ {
			delete(tx.savepoints, tx.spNames[i])
		}
		tx.spNames = tx.spNames[:idx+1]
	}

	return nil
}

func (tx *Transaction) ReleaseSavepoint(name string) error {
	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.closed {
		return storage.ErrTxClosed
	}

	normName := strings.ToLower(strings.TrimSpace(name))
	if _, exists := tx.savepoints[normName]; !exists {
		return fmt.Errorf("%w: %s", storage.ErrSavepointNotFound, name)
	}

	idx := -1
	for i, n := range tx.spNames {
		if n == normName {
			idx = i
			break
		}
	}
	if idx >= 0 {
		for i := idx; i < len(tx.spNames); i++ {
			delete(tx.savepoints, tx.spNames[i])
		}
		tx.spNames = tx.spNames[:idx]
	}

	return nil
}

func cloneLocalMap(m map[string]map[string]storage.Row) map[string]map[string]storage.Row {
	res := make(map[string]map[string]storage.Row, len(m))
	for tbl, rows := range m {
		tblMap := make(map[string]storage.Row, len(rows))
		for k, row := range rows {
			tblMap[k] = cloneRow(row)
		}
		res[tbl] = tblMap
	}
	return res
}

func cloneBaseVersMap(m map[string]map[string]int64) map[string]map[string]int64 {
	res := make(map[string]map[string]int64, len(m))
	for tbl, rows := range m {
		tblMap := make(map[string]int64, len(rows))
		for k, v := range rows {
			tblMap[k] = v
		}
		res[tbl] = tblMap
	}
	return res
}

func cloneDeletedMap(m map[string]map[string]bool) map[string]map[string]bool {
	res := make(map[string]map[string]bool, len(m))
	for tbl, rows := range m {
		tblMap := make(map[string]bool, len(rows))
		for k, v := range rows {
			tblMap[k] = v
		}
		res[tbl] = tblMap
	}
	return res
}

func cloneChangesMap(m map[string]rowChange) map[string]rowChange {
	res := make(map[string]rowChange, len(m))
	for k, ch := range m {
		chCopy := ch
		chCopy.row = cloneRow(ch.row)
		if ch.rec != nil {
			chCopy.rec = cloneRecord(ch.rec)
		}
		res[k] = chCopy
	}
	return res
}

func (tx *Transaction) getLocal(table, key string) (storage.Row, bool) {
	if tx.opts.ReadOnly || tx.local == nil {
		return storage.Row{}, false
	}
	if t, ok := tx.local[table]; ok {
		r, exists := t[key]
		return r, exists
	}
	return storage.Row{}, false
}

func (tx *Transaction) getBaseVer(table, key string) int64 {
	if tx.opts.ReadOnly || tx.baseVers == nil {
		return 0
	}
	if t, ok := tx.baseVers[table]; ok {
		return t[key]
	}
	return 0
}

func (tx *Transaction) setBaseVer(table, key string, ver int64) {
	if tx.opts.ReadOnly {
		return
	}
	if tx.baseVers == nil {
		tx.baseVers = make(map[string]map[string]int64, 4)
	}
	v, ok := tx.baseVers[table]
	if !ok {
		v = make(map[string]int64)
		tx.baseVers[table] = v
	}
	if _, has := v[key]; !has {
		v[key] = ver
	}
}

func (tx *Transaction) putLocal(table, key string, row storage.Row, baseVer int64) {
	t, ok := tx.local[table]
	if !ok {
		t = make(map[string]storage.Row)
		tx.local[table] = t
	}
	t[key] = row
	tx.setBaseVer(table, key, baseVer)
	if tx.readCache != nil {
		tx.readCache.PutRow(table, key, row, baseVer)
	}
}

func (tx *Transaction) removeLocal(table, key string) {
	if t, ok := tx.local[table]; ok {
		delete(t, key)
	}
	if tx.readCache != nil {
		tx.readCache.Invalidate(table, key)
	}
}

func (tx *Transaction) markDeleted(table, key string) {
	d, ok := tx.deleted[table]
	if !ok {
		d = make(map[string]bool)
		tx.deleted[table] = d
	}
	d[key] = true
}

func (tx *Transaction) unmarkDeleted(table, key string) {
	if d, ok := tx.deleted[table]; ok {
		delete(d, key)
	}
}

func (tx *Transaction) isLocallyDeleted(table, key string) bool {
	if tx.opts.ReadOnly || tx.deleted == nil {
		return false
	}
	if d, ok := tx.deleted[table]; ok {
		return d[key]
	}
	return false
}

func (tx *Transaction) isIndexKeyLocallyReleased(tableName string, epk string, td *TableData, idx *storage.IndexSchema, targetKey storage.Value) bool {
	if td != nil {
		tableName = td.Schema.Name
	}
	if tx.isLocallyDeleted(tableName, epk) {
		return true
	}
	if locRow, hasLoc := tx.getLocal(tableName, epk); hasLoc {
		locVal := extractIndexKeyFromRowWithSchema(&td.Schema, locRow, idx)
		if !locVal.Equal(targetKey) {
			return true
		}
	}
	return false
}

func cloneRecord(r storage.Record) storage.Record {
	cp := make(storage.Record, len(r))
	for k, v := range r {
		cp[k] = v
	}
	return cp
}

type memCursor struct {
	tx          *Transaction
	tableName   string
	td          *TableData
	snapSchema  *storage.TableSchema
	snapLayout  *FlatRecordLayout
	keys        []string
	entries     []shardEntry
	idx         int
	curEntry    shardEntry
	hasCurEntry bool
	curRow      storage.Row
	curRec      storage.Record
	closed      bool
	resolver    func(pk string) (storage.Record, bool)
}

func (c *memCursor) Next() bool {
	if c.closed {
		return false
	}
	for {
		c.idx++
		if c.idx >= len(c.keys) {
			c.curRec = nil
			c.curRow = storage.Row{}
			c.curEntry = shardEntry{}
			c.hasCurEntry = false
			return false
		}
		if len(c.entries) > c.idx {
			c.curEntry = c.entries[c.idx]
			c.hasCurEntry = true
			c.curRow = storage.Row{}
			c.curRec = nil
			return true
		}
		pk := c.keys[c.idx]
		if c.tx != nil {
			c.tx.mu.Lock()
			isDel := c.tx.isLocallyDeleted(c.tableName, pk)
			locRow, inLocal := c.tx.getLocal(c.tableName, pk)
			c.tx.mu.Unlock()
			if isDel {
				continue
			}
			if inLocal {
				c.curRow = locRow
				c.curEntry = shardEntry{}
				c.hasCurEntry = false
				c.curRec = nil
				return true
			}
		}
		if c.resolver != nil {
			if rec, ok := c.resolver(pk); ok {
				c.curRec = rec
				c.curRow = storage.Row{}
				c.curEntry = shardEntry{}
				c.hasCurEntry = false
				return true
			}
			continue
		}
		if c.td != nil {
			entry, schemaSnap, layoutSnap, exists := c.td.getEntryWithLayout(pk)
			if exists {
				c.curEntry = entry
				c.snapSchema = schemaSnap
				c.snapLayout = layoutSnap
				c.hasCurEntry = true
				c.curRow = storage.Row{}
				c.curRec = nil
				return true
			}
		}
	}
}

func (c *memCursor) isValidPosition() bool {
	return !c.closed && (c.hasCurEntry || c.curRec != nil || len(c.curRow.Values) > 0)
}

func (c *memCursor) Record() (storage.Record, error) {
	if !c.isValidPosition() {
		return nil, fmt.Errorf("cursor out of range or closed")
	}
	if c.tx != nil && !c.tx.opts.ReadOnly && c.hasCurEntry && c.idx >= 0 && c.idx < len(c.keys) {
		c.tx.mu.Lock()
		pkKey := c.keys[c.idx]
		if c.tx.getBaseVer(c.tableName, pkKey) == 0 {
			c.tx.setBaseVer(c.tableName, pkKey, c.curEntry.ver)
		}
		c.tx.mu.Unlock()
	}
	if c.curRec == nil && c.td != nil {
		row, err := c.Row()
		if err != nil {
			return nil, err
		}
		schema := c.snapSchema
		if schema == nil {
			schema, _ = c.td.snapshotSchemaAndLayout()
		}
		c.curRec = schema.RowToRecord(row)
	}
	return c.curRec, nil
}

func (c *memCursor) Row() (storage.Row, error) {
	if !c.isValidPosition() {
		return storage.Row{}, fmt.Errorf("cursor out of range or closed")
	}
	if c.tx != nil && !c.tx.opts.ReadOnly && c.hasCurEntry && c.idx >= 0 && c.idx < len(c.keys) {
		c.tx.mu.Lock()
		pkKey := c.keys[c.idx]
		if c.tx.getBaseVer(c.tableName, pkKey) == 0 {
			c.tx.setBaseVer(c.tableName, pkKey, c.curEntry.ver)
		}
		c.tx.mu.Unlock()
	}
	if len(c.curRow.Values) > 0 {
		return c.curRow, nil
	}
	schema := c.snapSchema
	layout := c.snapLayout
	if schema == nil && c.td != nil {
		schema, layout = c.td.snapshotSchemaAndLayout()
	}
	if c.hasCurEntry && c.td != nil {
		row, err := c.curEntry.materializeWithLayout(c.td.mode, schema, layout, nil)
		if err != nil {
			return storage.Row{}, err
		}
		c.curRow = row
		return row, nil
	}
	if c.curRec != nil && schema != nil {
		c.curRow = schema.RecordToRow(c.curRec)
	}
	return c.curRow, nil
}

// RowWithArena implements storage.ArenaRowCursor to decode rows directly into
// caller-managed Arena slabs while preserving Cursor.Row() ownership invariants.
func (c *memCursor) RowWithArena(arena *storage.Arena) (storage.Row, error) {
	if arena == nil {
		return c.Row()
	}
	if !c.isValidPosition() {
		return storage.Row{}, fmt.Errorf("cursor out of range or closed")
	}
	if len(c.curRow.Values) > 0 {
		return c.curRow, nil
	}
	schema := c.snapSchema
	layout := c.snapLayout
	if schema == nil && c.td != nil {
		schema, layout = c.td.snapshotSchemaAndLayout()
	}
	if c.hasCurEntry && c.td != nil {
		return c.curEntry.materializeWithLayout(c.td.mode, schema, layout, arena)
	}
	if c.curRec != nil && schema != nil {
		return schema.RecordToRowWithArena(c.curRec, arena), nil
	}
	return c.curRow, nil
}

func (c *memCursor) Close() error {
	c.closed = true
	c.keys = nil
	c.entries = nil
	c.curEntry = shardEntry{}
	c.hasCurEntry = false
	c.curRec = nil
	c.curRow = storage.Row{}
	c.snapSchema = nil
	c.snapLayout = nil
	c.resolver = nil
	c.tx = nil
	c.td = nil
	return nil
}

func (c *memCursor) Err() error {
	return nil
}

// remapRowToSchema aligns a buffered row's values from srcSchema to dstSchema by column name
// when an in-transaction DDL (ADD/DROP COLUMN) altered the table after the write was buffered.
func remapRowToSchema(row storage.Row, srcSchema, dstSchema *storage.TableSchema) (storage.Row, error) {
	if srcSchema == nil || dstSchema == nil || srcSchema == dstSchema {
		return row, nil
	}
	if len(srcSchema.Columns) == len(dstSchema.Columns) {
		same := true
		for i := range dstSchema.Columns {
			if !strings.EqualFold(srcSchema.Columns[i].Name, dstSchema.Columns[i].Name) ||
				srcSchema.Columns[i].Type != dstSchema.Columns[i].Type {
				same = false
				break
			}
		}
		if same {
			return row, nil
		}
	}
	remapped := make([]storage.Value, len(dstSchema.Columns))
	for j, dstCol := range dstSchema.Columns {
		if _, srcIdx, found := srcSchema.FindColumn(dstCol.Name); found && srcIdx < len(row.Values) {
			val := row.Values[srcIdx]
			conv, err := storage.ConvertValueToColumn(val, dstCol)
			if err != nil {
				return storage.Row{}, fmt.Errorf("memengine: remap column %q to %s failed: %w", dstCol.Name, dstCol.Type, err)
			}
			remapped[j] = conv
		} else if strings.TrimSpace(dstCol.Default) != "" {
			remapped[j] = storage.ParseLiteralDefault(dstCol.Default, dstCol.Type)
		} else {
			remapped[j] = storage.NullValue(dstCol.Type)
		}
	}
	return storage.Row{Values: remapped}, nil
}

func (tx *Transaction) remapLocalRowToSchema(tableName, pkKey string, row storage.Row, dstSchema *storage.TableSchema) (storage.Row, error) {
	if ch, ok := tx.changes[tableName+":"+pkKey]; ok && ch.schema != nil {
		return remapRowToSchema(row, ch.schema, dstSchema)
	}
	return padLocalRowToSchema(row, dstSchema), nil
}

func padLocalRowToSchema(row storage.Row, schema *storage.TableSchema) storage.Row {
	if schema == nil || len(row.Values) >= len(schema.Columns) {
		return row
	}
	padded := make([]storage.Value, len(schema.Columns))
	copy(padded, row.Values)
	for i := len(row.Values); i < len(schema.Columns); i++ {
		col := schema.Columns[i]
		if strings.TrimSpace(col.Default) != "" {
			padded[i] = storage.ParseLiteralDefault(col.Default, col.Type)
		} else {
			padded[i] = storage.NullValue(col.Type)
		}
	}
	return storage.Row{Values: padded}
}

func normalizeUniqueKeyValue(keyVal storage.Value) string {
	switch keyVal.Type {
	case storage.TypeVarChar:
		return strings.TrimRight(strings.ToLower(keyVal.SVal), " ")
	case storage.TypeUUID:
		return strings.ToLower(keyVal.String())
	default:
		return keyVal.String()
	}
}

func localUniqueKey(idxName string, keyVal storage.Value) string {
	return strings.ToLower(idxName) + "\x00" + normalizeUniqueKeyValue(keyVal)
}

func cloneTableVarMap[V any](src map[string]map[string]V) map[string]map[string]V {
	out := make(map[string]map[string]V)
	for tbl, inner := range src {
		if !storage.IsTableVariable(tbl) {
			continue
		}
		cp := make(map[string]V, len(inner))
		for k, v := range inner {
			cp[k] = v
		}
		out[tbl] = cp
	}
	return out
}

func replaceTableVarEntries[V any](dst map[string]map[string]V, saved map[string]map[string]V) {
	for tbl := range dst {
		if storage.IsTableVariable(tbl) {
			delete(dst, tbl)
		}
	}
	for tbl, inner := range saved {
		dst[tbl] = inner
	}
}

