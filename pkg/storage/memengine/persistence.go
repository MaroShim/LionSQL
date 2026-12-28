package memengine

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

func (e *Engine) bgSaveLoop(stopCh <-chan struct{}, interval time.Duration, minChanges int64) {
	defer e.bgWg.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			e.mu.Lock()
			if e.closed {
				e.mu.Unlock()
				return
			}
			changes := e.changesSinceSave.Load()
			if changes >= minChanges {
				e.changesSinceSave.Store(0)
				e.mu.Unlock()
				var saveErr error
				if e.opts.EnableAOF && e.wal != nil {
					saveErr = e.RewriteAOF()
				} else if e.opts.EnableRDB {
					saveErr = e.SaveSnapshot()
				}
				if saveErr != nil {
					log.Printf("[memengine] background persistence failed (will retry): %v", saveErr)
					e.changesSinceSave.Add(changes)
				}
			} else {
				e.mu.Unlock()
			}
		}
	}
}

// ApplyWALRecord applies a single committed WAL record directly to the in-memory engine.
func (e *Engine) ApplyWALRecord(rec WALRecord) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.applyWALRecordLocked(rec)
}

func (e *Engine) applyWALRecordLocked(rec WALRecord) error {
	hasDDL := false
	var undos []func()
	rollback := func(err error) error {
		for i := len(undos) - 1; i >= 0; i-- {
			undos[i]()
		}
		if hasDDL {
			e.syncTablesAtomicLocked()
		}
		return err
	}

	for _, op := range rec.Ops {
		if storage.IsTemporaryTable(op.Table) ||
			(op.Schema != nil && storage.IsTemporaryTable(op.Schema.Name)) ||
			(op.IndexSchema != nil && storage.IsTemporaryTable(op.IndexSchema.TableName)) {
			continue
		}
		switch op.Type {
		case OpCreateTable:
			if op.Schema == nil {
				continue
			}
			hasDDL = true
			td := &TableData{
				Schema:     *op.Schema,
				Rows:       make(map[string]storage.Row),
				Versions:   make(map[string]int64),
				Keys:       make([]string, 0),
				Indexes:    make(map[string]*IndexData),
				Partitions: make(map[string]map[string]struct{}),
				mode:       e.opts.Mode,
			}
			td.layout = BuildFlatRecordLayout(op.Schema)
			td.refreshSnapSchemaLocked()
			td.initShards()
			for _, idx := range op.Schema.Indexes {
				td.Indexes[idx.Name] = &IndexData{
					Schema:  idx,
					Entries: make([]IndexEntry, 0),
				}
			}
			oldTd, hadOld := e.tables[op.Schema.Name]
			tblName := op.Schema.Name
			e.tables[tblName] = td
			undos = append(undos, func() {
				if hadOld {
					e.tables[tblName] = oldTd
				} else {
					delete(e.tables, tblName)
				}
			})
		case OpDropTable:
			hasDDL = true
			if oldTd, exists := sqlutil.MapGetFold(e.tables, op.Table); exists {
				sqlutil.MapDeleteFold(e.tables, op.Table)
				undos = append(undos, func() {
					e.tables[oldTd.Schema.Name] = oldTd
				})
			}
		case OpRenameTable:
			hasDDL = true
			oldName := op.Key
			newName := op.Table
			if td, exists := sqlutil.MapGetFold(e.tables, oldName); exists {
				sqlutil.MapDeleteFold(e.tables, oldName)
				td.Schema.Name = newName
				td.refreshSnapSchemaLocked()
				e.tables[newName] = td
				for _, otherTd := range e.tables {
					changed := false
					for i := range otherTd.Schema.ForeignKeys {
						if strings.EqualFold(otherTd.Schema.ForeignKeys[i].ParentTable, oldName) {
							otherTd.Schema.ForeignKeys[i].ParentTable = newName
							changed = true
						}
					}
					if changed {
						otherTd.refreshSnapSchemaLocked()
					}
				}
				e.rebuildFKCacheLocked()
				savedOld := oldName
				savedNew := newName
				savedTd := td
				undos = append(undos, func() {
					sqlutil.MapDeleteFold(e.tables, savedNew)
					savedTd.Schema.Name = savedOld
					savedTd.refreshSnapSchemaLocked()
					e.tables[savedOld] = savedTd
					e.rebuildFKCacheLocked()
				})
			}
		case OpAlterTable:
			if td, exists := sqlutil.MapGetFold(e.tables, op.Table); exists {
				prevSchema := td.Schema.Clone()
				if op.Schema != nil {
					if err := e.applySchemaMigrationLocked(td, op.Schema, false); err != nil {
						return rollback(err)
					}
				} else if op.Column != nil {
					trialSchema := td.Schema.Clone()
					trialSchema.Columns = append(trialSchema.Columns, *op.Column)
					if err := e.applySchemaMigrationLocked(td, &trialSchema, false); err != nil {
						return rollback(err)
					}
				}
				savedPrev := prevSchema
				targetTd := td
				undos = append(undos, func() {
					_ = e.applySchemaMigrationLocked(targetTd, &savedPrev, false)
				})
			}
		case OpTruncateTable:
			if td, exists := sqlutil.MapGetFold(e.tables, op.Table); exists {
				savedKeys, savedEntries := td.snapshotEntriesAndKeys(nil)
				td.mu.Lock()
				td.truncateShardsLocked()
				for _, idx := range td.Indexes {
					idx.sl = NewSkipList(idx.Schema.Unique)
					idx.Entries = nil
				}
				td.mu.Unlock()
				td.partMu.Lock()
				td.Partitions = make(map[string]map[string]struct{})
				td.partMu.Unlock()
				targetTd := td
				undos = append(undos, func() {
					for i, k := range savedKeys {
						if r, err := savedEntries[i].materialize(targetTd); err == nil {
							if pErr := targetTd.putRowAndVer(k, r, 1); pErr != nil {
								log.Printf("[memengine] WARN: truncate rollback putRowAndVer failed for table %q pk %q: %v", targetTd.Schema.Name, k, pErr)
							}
						}
					}
					targetTd.mu.Lock()
					targetTd.Keys = savedKeys
					for _, idx := range targetTd.Indexes {
						if rErr := targetTd.rebuildIndexLocked(idx); rErr != nil {
							log.Printf("[memengine] WARN: truncate rollback rebuildIndexLocked failed for table %q index %q: %v", targetTd.Schema.Name, idx.Schema.Name, rErr)
							idx.Schema.Disabled = true
							targetTd.updateSchemaIndexDisabled(idx.Schema.Name, true)
						} else {
							idx.Schema.Disabled = false
							targetTd.updateSchemaIndexDisabled(idx.Schema.Name, false)
						}
					}
					targetTd.mu.Unlock()
				})
			}
		case OpDropPartition:
			if td, exists := sqlutil.MapGetFold(e.tables, op.Table); exists {
				td.partMu.Lock()
				pksSet, ok := td.Partitions[op.Key]
				var pks []string
				if ok {
					pks = make([]string, 0, len(pksSet))
					for pk := range pksSet {
						pks = append(pks, pk)
					}
					delete(td.Partitions, op.Key)
				}
				td.partMu.Unlock()
				if ok {
					td.mu.Lock()
					for _, pk := range pks {
						oldRow, hadOld := td.deleteRowAndVerLocked(pk)
						if hadOld {
							for _, idxData := range td.Indexes {
								oldKey := extractIndexKeyFromRowWithSchema(&td.Schema, oldRow, &idxData.Schema)
								idxData.Delete(oldKey, pk)
							}
						}
					}
					td.Keys = td.collectKeys(nil)
					td.mu.Unlock()
				}
			}
		case OpCreateIndex:
			if op.IndexSchema == nil {
				continue
			}
			td, exists := sqlutil.MapGetFold(e.tables, op.IndexSchema.TableName)
			if !exists {
				continue
			}
			hasDDL = true
			idxData := &IndexData{
				Schema:  *op.IndexSchema,
				Entries: make([]IndexEntry, 0),
			}
			var insertErr error
			td.mu.Lock()
			scanErr := td.forEachRowLocked(func(pk string, row storage.Row) bool {
				if !storage.MatchPartialIndexRow(&td.Schema, op.IndexSchema, row) {
					return true
				}
				keyVal := extractIndexKeyFromRowWithSchema(&td.Schema, row, op.IndexSchema)
				incVals := extractIncludeValuesFromRow(&td.Schema, row, op.IndexSchema.IncludeCols)
				if err := idxData.Insert(keyVal, pk, incVals); err != nil {
					insertErr = err
					return false
				}
				return true
			})
			if scanErr != nil {
				td.mu.Unlock()
				return rollback(fmt.Errorf("memengine: replay OpCreateIndex failed on table %q index %q: %w", td.Schema.Name, op.IndexSchema.Name, scanErr))
			}
			if insertErr != nil {
				td.mu.Unlock()
				return rollback(fmt.Errorf("memengine: replay OpCreateIndex failed on table %q index %q: %w", td.Schema.Name, op.IndexSchema.Name, insertErr))
			}
			if td.Indexes == nil {
				td.Indexes = make(map[string]*IndexData)
			}
			td.Indexes[op.IndexSchema.Name] = idxData
			_, _, idxFound := td.Schema.FindIndex(op.IndexSchema.Name)
			if !idxFound {
				td.Schema.Indexes = append(td.Schema.Indexes, *op.IndexSchema)
			}
			td.refreshSnapSchemaLocked()
			td.mu.Unlock()
			idxName := op.IndexSchema.Name
			targetTd := td
			undos = append(undos, func() {
				targetTd.mu.Lock()
				delete(targetTd.Indexes, idxName)
				for i := range targetTd.Schema.Indexes {
					if targetTd.Schema.Indexes[i].Name == idxName {
						targetTd.Schema.Indexes = append(targetTd.Schema.Indexes[:i], targetTd.Schema.Indexes[i+1:]...)
						break
					}
				}
				targetTd.refreshSnapSchemaLocked()
				targetTd.mu.Unlock()
			})
		case OpDropIndex:
			td, exists := sqlutil.MapGetFold(e.tables, op.Table)
			if !exists {
				continue
			}
			hasDDL = true
			td.mu.Lock()
			oldIdx, hadIdx := td.Indexes[op.IndexName]
			sqlutil.MapDeleteFold(td.Indexes, op.IndexName)
			_, idxPos, idxFound := td.Schema.FindIndex(op.IndexName)
			var oldIndexSchema storage.IndexSchema
			if idxFound {
				oldIndexSchema = td.Schema.Indexes[idxPos]
				td.Schema.Indexes = append(td.Schema.Indexes[:idxPos], td.Schema.Indexes[idxPos+1:]...)
			}
			td.refreshSnapSchemaLocked()
			td.mu.Unlock()
			if hadIdx {
				targetTd := td
				idxN := op.IndexName
				undos = append(undos, func() {
					targetTd.mu.Lock()
					targetTd.Indexes[idxN] = oldIdx
					if idxFound {
						targetTd.Schema.Indexes = append(targetTd.Schema.Indexes, oldIndexSchema)
					}
					targetTd.refreshSnapSchemaLocked()
					targetTd.mu.Unlock()
				})
			}
		case OpInsert:
			td, exists := sqlutil.MapGetFold(e.tables, op.Table)
			if !exists {
				return rollback(fmt.Errorf("memengine: wal replay OpInsert table %q not found", op.Table))
			}
			var row storage.Row
			if len(op.Data) > 0 {
				var err error
				row, err = storage.DecodeTupleToRow(&td.Schema, op.Data)
				if err != nil {
					return rollback(fmt.Errorf("memengine: wal replay OpInsert tuple decode failed on table %q (pk=%s): %w", td.Schema.Name, op.Key, err))
				}
			} else if op.Record != nil {
				row = td.Schema.RecordToRow(op.Record)
			} else {
				return rollback(fmt.Errorf("memengine: wal replay OpInsert missing record and data on table %q (pk=%s)", td.Schema.Name, op.Key))
			}
			oldRow, oldVer, err := td.getRowAndVer(op.Key)
			hadOld := (err == nil)
			if err := td.putRowAndVer(op.Key, row, 1); err != nil {
				return rollback(fmt.Errorf("memengine: wal replay OpInsert on table %q failed (pk=%s): %w", td.Schema.Name, op.Key, err))
			}
			td.mu.Lock()
			hadKey := td.hasKey(op.Key)
			if !hadKey {
				td.Keys = append(td.Keys, op.Key)
			}
			td.mu.Unlock()
			if td.Schema.IsPartitioned() {
				if pKey, err := td.Schema.ComputePartitionKeyFromRow(row); err == nil {
					td.addPartitionKey(pKey, op.Key)
				}
			}
			targetTd := td
			pkVal := op.Key
			insertedRow := row
			undos = append(undos, func() {
				if hadOld {
					if pErr := targetTd.putRowAndVer(pkVal, oldRow, oldVer); pErr != nil {
						log.Printf("[memengine] WARN: OpInsert rollback putRowAndVer failed for table %q pk %q: %v", targetTd.Schema.Name, pkVal, pErr)
					}
				} else {
					targetTd.mu.Lock()
					targetTd.deleteRowAndVerLocked(pkVal)
					if !hadKey {
						targetTd.removeKey(pkVal)
					}
					targetTd.mu.Unlock()
				}
				if targetTd.Schema.IsPartitioned() {
					if pKey, err := targetTd.Schema.ComputePartitionKeyFromRow(insertedRow); err == nil {
						targetTd.removePartitionKey(pKey, pkVal)
					}
					if hadOld {
						if oldPKey, err := targetTd.Schema.ComputePartitionKeyFromRow(oldRow); err == nil {
							targetTd.addPartitionKey(oldPKey, pkVal)
						}
					}
				}
			})
			for _, idxData := range td.Indexes {
				if idxData.Schema.Disabled || !storage.MatchPartialIndexRow(&td.Schema, &idxData.Schema, row) {
					continue
				}
				newKey := extractIndexKeyFromRowWithSchema(&td.Schema, row, &idxData.Schema)
				incVals := extractIncludeValuesFromRow(&td.Schema, row, idxData.Schema.IncludeCols)
				if err := idxData.Insert(newKey, op.Key, incVals); err != nil {
					return rollback(fmt.Errorf("memengine: wal replay insert index %q on table %q failed (pk=%s): %w", idxData.Schema.Name, td.Schema.Name, op.Key, err))
				}
				curIdx := idxData
				curK := newKey
				undos = append(undos, func() {
					curIdx.Delete(curK, pkVal)
				})
			}
		case OpUpdate:
			td, exists := sqlutil.MapGetFold(e.tables, op.Table)
			if !exists {
				return rollback(fmt.Errorf("memengine: wal replay OpUpdate table %q not found", op.Table))
			}
			oldRow, oldVer, err := td.getRowAndVer(op.Key)
			hadOld := (err == nil)
			var row storage.Row
			if len(op.Data) > 0 {
				var err error
				row, err = storage.DecodeTupleToRow(&td.Schema, op.Data)
				if err != nil {
					return rollback(fmt.Errorf("memengine: wal replay OpUpdate tuple decode failed on table %q (pk=%s): %w", td.Schema.Name, op.Key, err))
				}
			} else if op.Record != nil {
				row = td.Schema.RecordToRow(op.Record)
			} else {
				return rollback(fmt.Errorf("memengine: wal replay OpUpdate missing record and data on table %q (pk=%s)", td.Schema.Name, op.Key))
			}
			if err := td.putRowAndVer(op.Key, row, op.BaseVer+1); err != nil {
				return rollback(fmt.Errorf("memengine: wal replay OpUpdate on table %q failed (pk=%s): %w", td.Schema.Name, op.Key, err))
			}
			td.mu.Lock()
			hadKey := td.hasKey(op.Key)
			if !hadKey {
				td.Keys = append(td.Keys, op.Key)
			}
			td.mu.Unlock()
			var oldPKey, newPKey string
			if td.Schema.IsPartitioned() {
				if hadOld {
					oldPKey, _ = td.Schema.ComputePartitionKeyFromRow(oldRow)
				}
				newPKey, _ = td.Schema.ComputePartitionKeyFromRow(row)
				if oldPKey != newPKey {
					if oldPKey != "" {
						td.removePartitionKey(oldPKey, op.Key)
					}
					if newPKey != "" {
						td.addPartitionKey(newPKey, op.Key)
					}
				}
			}
			targetTd := td
			pkVal := op.Key
			savedOldRow := oldRow
			savedOldVer := oldVer
			savedOldPKey := oldPKey
			savedNewPKey := newPKey
			undos = append(undos, func() {
				if hadOld {
					if pErr := targetTd.putRowAndVer(pkVal, savedOldRow, savedOldVer); pErr != nil {
						log.Printf("[memengine] WARN: OpUpdate rollback putRowAndVer failed for table %q pk %q: %v", targetTd.Schema.Name, pkVal, pErr)
					}
					if targetTd.Schema.IsPartitioned() {
						if savedNewPKey != "" {
							targetTd.removePartitionKey(savedNewPKey, pkVal)
						}
						if savedOldPKey != "" {
							targetTd.addPartitionKey(savedOldPKey, pkVal)
						}
					}
				} else {
					targetTd.mu.Lock()
					targetTd.deleteRowAndVerLocked(pkVal)
					if !hadKey {
						targetTd.removeKey(pkVal)
					}
					targetTd.mu.Unlock()
				}
			})
			for _, idxData := range td.Indexes {
				if idxData.Schema.Disabled {
					continue
				}
				if hadOld && storage.MatchPartialIndexRow(&td.Schema, &idxData.Schema, oldRow) {
					oldKey := extractIndexKeyFromRowWithSchema(&td.Schema, oldRow, &idxData.Schema)
					incVals := extractIncludeValuesFromRow(&td.Schema, oldRow, idxData.Schema.IncludeCols)
					idxData.Delete(oldKey, op.Key)
					curIdx := idxData
					curOldK := oldKey
					curInc := incVals
					undos = append(undos, func() {
						_ = curIdx.Insert(curOldK, pkVal, curInc)
					})
				}
				if storage.MatchPartialIndexRow(&td.Schema, &idxData.Schema, row) {
					newKey := extractIndexKeyFromRowWithSchema(&td.Schema, row, &idxData.Schema)
					incVals := extractIncludeValuesFromRow(&td.Schema, row, idxData.Schema.IncludeCols)
					if err := idxData.Insert(newKey, op.Key, incVals); err != nil {
						return rollback(fmt.Errorf("memengine: wal replay update index %q on table %q failed (pk=%s): %w", idxData.Schema.Name, td.Schema.Name, op.Key, err))
					}
					curIdx := idxData
					curNewK := newKey
					undos = append(undos, func() {
						curIdx.Delete(curNewK, pkVal)
					})
				}
			}
		case OpDelete:
			td, exists := sqlutil.MapGetFold(e.tables, op.Table)
			if !exists {
				return rollback(fmt.Errorf("memengine: wal replay OpDelete table %q not found", op.Table))
			}
			oldRow, oldVer, err := td.getRowAndVer(op.Key)
			hadOld := (err == nil)
			td.mu.Lock()
			td.deleteRowAndVerLocked(op.Key)
			hadKey := td.hasKey(op.Key)
			td.removeKey(op.Key)
			td.mu.Unlock()
			if td.Schema.IsPartitioned() && hadOld {
				if pKey, err := td.Schema.ComputePartitionKeyFromRow(oldRow); err == nil {
					td.removePartitionKey(pKey, op.Key)
				}
			}
			if hadOld {
				targetTd := td
				pkVal := op.Key
				savedRow := oldRow
				savedVer := oldVer
				undos = append(undos, func() {
					if pErr := targetTd.putRowAndVer(pkVal, savedRow, savedVer); pErr != nil {
						log.Printf("[memengine] WARN: OpDelete rollback putRowAndVer failed for table %q pk %q: %v", targetTd.Schema.Name, pkVal, pErr)
					}
					targetTd.mu.Lock()
					if hadKey && !targetTd.hasKey(pkVal) {
						targetTd.Keys = append(targetTd.Keys, pkVal)
					}
					targetTd.mu.Unlock()
					if targetTd.Schema.IsPartitioned() {
						if pKey, err := targetTd.Schema.ComputePartitionKeyFromRow(savedRow); err == nil {
							targetTd.addPartitionKey(pKey, pkVal)
						}
					}
				})
				for _, idxData := range td.Indexes {
					if idxData.Schema.Disabled || !storage.MatchPartialIndexRow(&td.Schema, &idxData.Schema, oldRow) {
						continue
					}
					oldKey := extractIndexKeyFromRowWithSchema(&td.Schema, oldRow, &idxData.Schema)
					incVals := extractIncludeValuesFromRow(&td.Schema, oldRow, idxData.Schema.IncludeCols)
					idxData.Delete(oldKey, op.Key)
					curIdx := idxData
					curOldK := oldKey
					curInc := incVals
					undos = append(undos, func() {
						_ = curIdx.Insert(curOldK, pkVal, curInc)
					})
				}
			}
		}
	}
	if hasDDL {
		e.rebuildFKCacheLocked()
		e.syncTablesAtomicLocked()
	}
	if rec.LSN > e.nextLSN.Load() {
		e.nextLSN.Store(rec.LSN)
	}
	return nil
}

// SnapshotContainer encapsulates in-memory tables and the snapshot LSN boundary.
type SnapshotContainer struct {
	SnapshotLSN int64                 `msgpack:"snapshot_lsn"`
	Tables      map[string]*TableData `msgpack:"tables"`
}

// RewriteAOF generates a fresh snapshot (tables.mpk) using SQLite WAL2-style Dual-WAL rotation
// under an atomic Commit Barrier to guarantee that SnapshotLSN matches the in-memory tables exactly.
func (e *Engine) RewriteAOF() error {
	if e.dataDir == "" || e.wal == nil {
		return nil
	}
	compactingWAL := filepath.Join(e.dataDir, "wal.aof.compacting")
	return e.saveDiskSnapshot(compactingWAL, true)
}

func (e *Engine) rewriteAOFLocked() error {
	if e.dataDir == "" || e.wal == nil {
		return nil
	}
	compactingWAL := filepath.Join(e.dataDir, "wal.aof.compacting")
	return e.saveDiskSnapshot(compactingWAL, false)
}

// SaveSnapshot forces an immediate durable disk snapshot dump of all tables and returns any error.
func (e *Engine) SaveSnapshot() error {
	return e.saveDiskSnapshot("", true)
}

func (e *Engine) saveDiskLocked() error {
	return e.saveDiskSnapshot("", false)
}

func (e *Engine) saveDiskSnapshotLocked(rotateWALTo string) error {
	return e.saveDiskSnapshot(rotateWALTo, false)
}

func (e *Engine) saveDiskSnapshot(rotateWALTo string, acquireEngineRLock bool) error {
	if e.dataDir == "" {
		return nil
	}
	if acquireEngineRLock {
		// Enforce canonical lock order: diskMu -> e.mu
		e.diskMu.Lock()
		defer e.diskMu.Unlock()
		e.mu.RLock()
	}
	engineRLocked := acquireEngineRLock
	defer func() {
		if engineRLocked {
			e.mu.RUnlock()
		}
	}()

	// Load tables map while holding e.mu.RLock (or caller's e.mu.Lock) so concurrent DDL
	// cannot create/drop/rename tables between snapshotting e.tables and rotating WAL.
	sourceTables := e.tables
	persistTables := make(map[string]*TableData, len(sourceTables))
	for name, td := range sourceTables {
		if storage.IsTemporaryTable(name) || td == nil || td.dropped {
			continue
		}
		persistTables[name] = td
	}

	tNames := make([]string, 0, len(persistTables))
	for name := range persistTables {
		tNames = append(tNames, name)
	}
	sort.Strings(tNames)

	// Acquire table locks in canonical sorted order ([RULE:LockHierarchy])
	for _, name := range tNames {
		td := persistTables[name]
		td.mu.Lock()
		td.partMu.RLock()
	}
	unlockTables := func() {
		for i := len(tNames) - 1; i >= 0; i-- {
			td := persistTables[tNames[i]]
			td.partMu.RUnlock()
			td.clearShardsSyncMapsAlreadyLocked()
			td.mu.Unlock()
		}
	}
	defer func() {
		if tNames != nil {
			unlockTables()
		}
	}()

	// [C.1 / T2: Commit Barrier] Atomically capture snapLSN and rotate active WAL while all tables and e.mu.RLock are held
	e.walOrderMu.Lock()
	snapLSN := e.nextLSN.Load()
	if rotateWALTo != "" && e.wal != nil {
		if err := e.wal.Rotate(rotateWALTo); err != nil {
			e.walOrderMu.Unlock()
			return fmt.Errorf("AOF rewrite rotate error: %w", err)
		}
	}
	e.walOrderMu.Unlock()

	if engineRLocked {
		e.mu.RUnlock()
		engineRLocked = false
	}

	for _, name := range tNames {
		td := persistTables[name]
		if storage.IsMemoryOnlyDurability(td.Schema.Durability) {
			// SCHEMA_ONLY tables persist schema and index definitions on disk, but keep row data ephemeral (zero rows dumped).
			td.Rows = nil
			td.Versions = nil
			td.Keys = nil
			continue
		}
		if err := td.syncShardsToMapsAlreadyLocked(); err != nil {
			return err
		}
		for _, idx := range td.Indexes {
			idx.SyncEntries()
		}
	}

	container := SnapshotContainer{
		SnapshotLSN: snapLSN,
		Tables:      persistTables,
	}
	data, err := MarshalMsgPack(container)
	// Explicitly release table locks before disk write syscalls ([RULE:LatencyBudget], [RULE:LockHierarchy])
	unlockTables()
	tNames = nil // prevent double-unlock in defer

	if err != nil {
		return fmt.Errorf("failed to encode tables to MessagePack: %w", err)
	}

	tmpFile := filepath.Join(e.dataDir, "tables.mpk.tmp")
	targetFile := filepath.Join(e.dataDir, "tables.mpk")

	if err := writeFileAtomicDurable(tmpFile, targetFile, data); err != nil {
		return err
	}

	// If rotating WAL, remove compacting WAL only after tables.mpk is durable on physical disk
	if rotateWALTo != "" {
		if err := os.Remove(rotateWALTo); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to remove compacting WAL after snapshot: %w", err)
		}
		if err := syncDir(e.dataDir); err != nil {
			return fmt.Errorf("failed to sync data directory after removing compacting WAL: %w", err)
		}
	}

	return nil
}

// writeFileAtomicDurable writes data to tmpPath, fsyncs the temporary file so all blocks
// reach physical storage before the directory rename, atomically renames tmpPath to targetPath,
// and fsyncs the parent directory so the directory entry update is durable ([RULE:AtomicSaves]).
func writeFileAtomicDurable(tmpPath, targetPath string, data []byte) error {
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return fmt.Errorf("failed to open temporary snapshot file %q: %w", tmpPath, err)
	}

	n, writeErr := f.Write(data)
	if writeErr == nil && n < len(data) {
		writeErr = fmt.Errorf("short write on temporary snapshot file %q (%d/%d bytes)", tmpPath, n, len(data))
	}
	if writeErr != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to write temporary snapshot file %q: %w", tmpPath, writeErr)
	}

	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to fsync temporary snapshot file %q: %w", tmpPath, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to close temporary snapshot file %q: %w", tmpPath, err)
	}

	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to rename snapshot file %q -> %q: %w", tmpPath, targetPath, err)
	}

	if err := syncDir(filepath.Dir(targetPath)); err != nil {
		return fmt.Errorf("failed to fsync parent directory of %q: %w", targetPath, err)
	}
	return nil
}

// syncDir opens a directory and calls Sync() to flush directory entry metadata (rename/remove/create) to disk.
func syncDir(dirPath string) error {
	if dirPath == "" || runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(filepath.Clean(dirPath))
	if err != nil {
		return err
	}
	syncErr := d.Sync()
	closeErr := d.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

func (e *Engine) loadDiskLocked() (int64, error) {
	if e.dataDir == "" {
		return 0, nil
	}

	mpkFile := filepath.Join(e.dataDir, "tables.mpk")
	data, err := os.ReadFile(mpkFile)
	if err != nil {
		if os.IsNotExist(err) || errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, fmt.Errorf("failed to read RDB snapshot file %q: %w", mpkFile, err)
	}
	if len(data) == 0 {
		return 0, fmt.Errorf("RDB snapshot file %q is empty or truncated", mpkFile)
	}

	var snapLSN int64
	var loaded map[string]*TableData

	var container SnapshotContainer
	if err := UnmarshalMsgPack(data, &container); err == nil && container.Tables != nil {
		snapLSN = container.SnapshotLSN
		loaded = container.Tables
	} else {
		if err := UnmarshalMsgPack(data, &loaded); err != nil || loaded == nil {
			if err != nil {
				return 0, fmt.Errorf("failed to unmarshal RDB snapshot file %q: %w", mpkFile, err)
			}
			return 0, fmt.Errorf("RDB snapshot file %q contains nil table map", mpkFile)
		}
	}

	e.tables = make(map[string]*TableData)
	seenFold := make(map[string]string, len(loaded))
	for name, td := range loaded {
		if storage.IsTemporaryTable(name) {
			continue
		}
		if td == nil {
			return 0, fmt.Errorf("RDB snapshot file %q contains nil table entry for %q", mpkFile, name)
		}
		if td.Schema.Name == "" {
			return 0, fmt.Errorf("RDB snapshot file %q contains table entry %q with empty schema name", mpkFile, name)
		}
		lower := strings.ToLower(name)
		if existing, collided := seenFold[lower]; collided {
			return 0, fmt.Errorf("RDB snapshot file %q contains case-colliding table entries: %q and %q", mpkFile, existing, name)
		}
		seenFold[lower] = name
		e.tables[name] = td
	}
	for _, td := range e.tables {
		// Unexported runtime layout metadata is not serialized by MsgPack; restore it before initShards()
		// so RDB rows re-enter shards in the engine's configured MemoryMode without stale heap duplicates.
		td.mode = e.opts.Mode
		td.layout = BuildFlatRecordLayout(&td.Schema)
		td.refreshSnapSchemaLocked()
		if td.Versions == nil {
			td.Versions = make(map[string]int64)
			for k := range td.Rows {
				td.Versions[k] = 1
			}
		}
		td.initShards()
		if td.Indexes == nil {
			td.Indexes = make(map[string]*IndexData)
		}
		if err := td.restoreIndexesLocked(); err != nil {
			return 0, fmt.Errorf("failed to restore secondary indexes for table %q from RDB snapshot: %w", td.Schema.Name, err)
		}
		if td.Schema.IsPartitioned() {
			if td.Partitions == nil {
				td.Partitions = make(map[string]map[string]struct{})
			}
			for k, row := range td.Rows {
				if pKey, err := td.Schema.ComputePartitionKeyFromRow(row); err == nil {
					td.addPartitionKey(pKey, k)
				}
			}
		}
		td.Rows = nil
		td.Versions = nil
	}
	e.rebuildFKCacheLocked()
	return snapLSN, nil
}

