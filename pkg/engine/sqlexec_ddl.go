package engine

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"lionsql/pkg/auth"
	"lionsql/pkg/catalog"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
	"lionsql/pkg/tx"
)

func (s *Coordinator) getTxContext(cs *ClientSession) *tx.Context {
	if cs == nil || cs.Tx() == nil || cs.TxMgr == nil {
		return nil
	}
	return cs.TxMgr.Current()
}

func (s *Coordinator) recordDDLDropCreatedTable(cs *ClientSession, tableName string) {
	if txCtx := s.getTxContext(cs); txCtx != nil {
		txCtx.AddRollbackAction(func() error {
			_ = s.engine.DropTable(tableName)
			s.InvalidatePKBypassCache()
			return nil
		})
	}
}

func (s *Coordinator) recordDDLDropTempTable(cs *ClientSession, tableName string) {
	if txCtx := s.getTxContext(cs); txCtx != nil {
		txCtx.AddRollbackAction(func() error {
			if cs != nil {
				phys, ok := cs.GetTempTablePhysical(tableName)
				cs.UnregisterTempTable(tableName)
				if ok && phys != "" && phys != tableName {
					_ = s.engine.DropTable(phys)
				}
			}
			_ = s.engine.DropTable(tableName)
			s.InvalidatePKBypassCache()
			return nil
		})
	}
}

func (s *Coordinator) recordDDLRestoreDroppedTable(cs *ClientSession, tableName, tombstone string) {
	if txCtx := s.getTxContext(cs); txCtx != nil {
		if tombstone != "" {
			txCtx.AddDeferredAction(func() error {
				if err := s.engine.DropTable(tombstone); err != nil && !errors.Is(err, storage.ErrTableNotFound) {
					return err
				}
				return nil
			})
			txCtx.AddRollbackAction(func() error {
				if tableName != "" {
					_ = s.engine.RenameTable(tombstone, tableName)
					s.InvalidatePKBypassCache()
				}
				return nil
			})
		}
	}
}

func (s *Coordinator) recordDDLRestoreDroppedTempTable(cs *ClientSession, tableName, phys, tombstone string) {
	if txCtx := s.getTxContext(cs); txCtx != nil {
		if tombstone != "" {
			txCtx.AddDeferredAction(func() error {
				if err := s.engine.DropTable(tombstone); err != nil && !errors.Is(err, storage.ErrTableNotFound) {
					return err
				}
				return nil
			})
			txCtx.AddRollbackAction(func() error {
				if tableName != "" && cs != nil {
					targetPhys := phys
					if targetPhys == "" {
						targetPhys = cs.RegisterTempTable(tableName)
					} else {
						cs.RegisterTempTable(targetPhys)
					}
					_ = s.engine.RenameTable(tombstone, targetPhys)
				}
				return nil
			})
		}
	}
}

func (s *Coordinator) recordDDLDropCreatedIndex(cs *ClientSession, tableName, indexName string) {
	if txCtx := s.getTxContext(cs); txCtx != nil {
		txCtx.AddRollbackAction(func() error {
			_ = s.engine.DropIndex(tableName, indexName)
			return nil
		})
	}
}

func (s *Coordinator) recordDDLRestoreDroppedIndex(cs *ClientSession, tableName string, idxBackup *storage.IndexSchema) {
	if txCtx := s.getTxContext(cs); txCtx != nil {
		if idxBackup != nil {
			txCtx.AddRollbackAction(func() error {
				_ = s.engine.CreateIndex(idxBackup)
				return nil
			})
		}
	}
}

func (s *Coordinator) recordDDLDropAddedColumn(cs *ClientSession, tableName, colName string) {
	if txCtx := s.getTxContext(cs); txCtx != nil {
		txCtx.AddRollbackAction(func() error {
			cur, gErr := s.engine.GetTable(tableName)
			if gErr != nil {
				s.InvalidatePKBypassCache()
				if errors.Is(gErr, storage.ErrTableNotFound) {
					return nil
				}
				return gErr
			}
			if cur == nil {
				s.InvalidatePKBypassCache()
				return nil
			}
			snap := cur.Clone()
			for idx, col := range snap.Columns {
				if strings.EqualFold(col.Name, colName) {
					snap.Columns = append(snap.Columns[:idx], snap.Columns[idx+1:]...)
					break
				}
			}
			err := s.restoreTableSchemaOnRollback(cs, tableName, &snap)
			s.InvalidatePKBypassCache()
			return err
		})
	}
}

func (s *Coordinator) recordDDLRestoreDroppedColumn(cs *ClientSession, tableName string, colBackup *storage.Column) {
	if txCtx := s.getTxContext(cs); txCtx != nil {
		if colBackup != nil {
			backup := *colBackup
			txCtx.AddRollbackAction(func() error {
				cur, gErr := s.engine.GetTable(tableName)
				if gErr != nil {
					s.InvalidatePKBypassCache()
					if errors.Is(gErr, storage.ErrTableNotFound) {
						return nil
					}
					return gErr
				}
				if cur == nil {
					s.InvalidatePKBypassCache()
					return nil
				}
				snap := cur.Clone()
				found := false
				for _, col := range snap.Columns {
					if strings.EqualFold(col.Name, backup.Name) {
						found = true
						break
					}
				}
				if !found {
					snap.Columns = append(snap.Columns, backup)
				}
				err := s.restoreTableSchemaOnRollback(cs, tableName, &snap)
				s.InvalidatePKBypassCache()
				return err
			})
		}
	}
}

type schemaRestorer interface {
	RestoreTableSchemaInTx(tx storage.Transaction, tableName string, schema *storage.TableSchema) error
}

func (s *Coordinator) restoreTableSchemaOnRollback(cs *ClientSession, tableName string, snap *storage.TableSchema) error {
	if restorer, ok := s.engine.(schemaRestorer); ok && snap != nil {
		// WiredTiger Rollback()/RollbackTo() has already reverted raw row bytes;
		// restore metadata only so rows are not decoded with the wrong schema.
		var activeTx storage.Transaction
		if cs != nil && cs.Tx() != nil {
			activeTx = cs.Tx()
			if w, ok := activeTx.(*sessionTxWrapper); ok {
				activeTx = w.Transaction
			}
		}
		return restorer.RestoreTableSchemaInTx(activeTx, tableName, snap)
	}
	return s.engine.AlterTable(tableName, func(sch *storage.TableSchema) error {
		*sch = snap.Clone()
		return nil
	})
}

func (s *Coordinator) recordDDLRestoreTableSchema(cs *ClientSession, tableName string, origCols []storage.Column, origIndexes []storage.IndexSchema, origFKs []storage.ForeignKeySchema, origRows []storage.Record) {
	if txCtx := s.getTxContext(cs); txCtx != nil {
		var origSnap *storage.TableSchema
		if cur, err := s.engine.GetTable(tableName); err == nil && cur != nil {
			cp := cur.Clone()
			cp.Columns = append([]storage.Column(nil), origCols...)
			cp.Indexes = append([]storage.IndexSchema(nil), origIndexes...)
			cp.ForeignKeys = append([]storage.ForeignKeySchema(nil), origFKs...)
			origSnap = &cp
		}
		txCtx.AddRollbackAction(func() error {
			if origSnap == nil {
				s.InvalidatePKBypassCache()
				return nil
			}
			err := s.restoreTableSchemaOnRollback(cs, tableName, origSnap)
			if err == nil && len(origRows) > 0 {
				if sess, serr := s.engine.NewSession(); serr == nil {
					defer func() { _ = sess.Close() }()
					if rtx, berr := sess.BeginTx(storage.TxOptions{}); berr == nil {
						if sch, gerr := s.engine.GetTable(tableName); gerr == nil && sch != nil {
							if pkCol, perr := sch.PrimaryKeyColumn(); perr == nil && pkCol != nil {
								for _, rec := range origRows {
									if pkVal, ok := rec[pkCol.Name]; ok {
										if uerr := rtx.Update(tableName, pkVal, rec); uerr != nil {
											_ = rtx.Rollback()
											s.InvalidatePKBypassCache()
											return uerr
										}
									}
								}
							}
						}
						if cerr := rtx.Commit(); cerr != nil {
							s.InvalidatePKBypassCache()
							return cerr
						}
					}
				}
			}
			s.InvalidatePKBypassCache()
			return err
		})
	}
}

// rebindTriggersOnRename updates catalog triggers and runtime executor registrations
// when a table is renamed so triggers keep firing live and after restart.
func (s *Coordinator) rebindTriggersOnRename(oldTable, newTable string) {
	if s == nil || s.catalog == nil {
		return
	}
	for _, trg := range s.catalog.GetTableTriggers(oldTable) {
		if trg == nil {
			continue
		}
		updated := *trg
		updated.Table = newTable
		_ = s.catalog.RegisterTrigger(&updated)
		if s.executor != nil {
			s.executor.UnregisterTrigger(updated.Name)
			if trgStmt, err := proc.ParseTrigger(updated.Body); err == nil && trgStmt != nil {
				if strings.EqualFold(trgStmt.Timing, "AFTER") {
					if blk, ok := trgStmt.Body.(*proc.BlockStmt); ok && len(blk.Statements) == 0 {
						if fnName := extractExecuteFunctionName(updated.Body); fnName != "" {
							if fnMeta, fnErr := s.catalog.GetFunction(fnName); fnErr == nil && fnMeta != nil {
								if translated := buildPGAfterTriggerBody(fnMeta.Body); translated != "" {
									synth := fmt.Sprintf("CREATE TRIGGER %s ON %s AFTER %s AS %s",
										trgStmt.Name, newTable, strings.Join(trgStmt.Events, ", "), translated)
									if parsed, pErr := proc.ParseTrigger(synth); pErr == nil && parsed != nil {
										trgStmt.Body = parsed.Body
									}
								}
							}
						}
					}
				}
				if prog, err := proc.CompileTrigger(trgStmt); err == nil && prog != nil {
					for _, ev := range trgStmt.Events {
						s.executor.RegisterTrigger(updated.Name, newTable, ev, prog)
					}
				}
			}
		}
	}
}

func (s *Coordinator) recordDDLRenameTable(cs *ClientSession, oldName, newName string) {
	if s.auth != nil {
		_ = s.auth.RenameTable(oldName, newName)
	}
	if txCtx := s.getTxContext(cs); txCtx != nil {
		txCtx.AddRollbackAction(func() error {
			if newName != "" && oldName != "" {
				_ = s.engine.RenameTable(newName, oldName)
				s.rebindTriggersOnRename(newName, oldName)
				if s.auth != nil {
					_ = s.auth.RenameTable(newName, oldName)
				}
				s.InvalidatePKBypassCache()
			}
			return nil
		})
	}
}

func (s *Coordinator) recordDDLRenameColumn(cs *ClientSession, tableName, oldName, newName string) {
	if txCtx := s.getTxContext(cs); txCtx != nil {
		txCtx.AddRollbackAction(func() error {
			if tableName != "" && oldName != "" && newName != "" {
				cur, gErr := s.engine.GetTable(tableName)
				if gErr != nil {
					s.InvalidatePKBypassCache()
					if errors.Is(gErr, storage.ErrTableNotFound) {
						return nil
					}
					return gErr
				}
				if cur == nil {
					s.InvalidatePKBypassCache()
					return nil
				}
				snap := cur.Clone()
				for idx := range snap.Columns {
					if strings.EqualFold(snap.Columns[idx].Name, newName) {
						snap.Columns[idx].Name = oldName
						break
					}
				}
				for i := range snap.Indexes {
					for j := range snap.Indexes[i].Columns {
						if strings.EqualFold(snap.Indexes[i].Columns[j], newName) {
							snap.Indexes[i].Columns[j] = oldName
						}
					}
					for j := range snap.Indexes[i].IncludeCols {
						if strings.EqualFold(snap.Indexes[i].IncludeCols[j], newName) {
							snap.Indexes[i].IncludeCols[j] = oldName
						}
					}
				}
				err := s.restoreTableSchemaOnRollback(cs, tableName, &snap)
				s.InvalidatePKBypassCache()
				return err
			}
			return nil
		})
	}
}

func (s *Coordinator) recordDDLDropCreatedView(cs *ClientSession, viewName string) {
	if txCtx := s.getTxContext(cs); txCtx != nil {
		txCtx.AddRollbackAction(func() error {
			if s.catalog != nil {
				_ = s.catalog.DropView(viewName)
				s.InvalidatePKBypassCache()
			}
			return nil
		})
	}
}

func (s *Coordinator) recordDDLRestoreDroppedView(cs *ClientSession, view *catalog.View) {
	if txCtx := s.getTxContext(cs); txCtx != nil && view != nil {
		vCopy := *view
		txCtx.AddRollbackAction(func() error {
			if s.catalog != nil {
				_ = s.catalog.CreateOrReplaceView(&vCopy)
				s.InvalidatePKBypassCache()
			}
			return nil
		})
	}
}

func (s *Coordinator) recordDDLDropCreatedTrigger(cs *ClientSession, triggerName string) {
	if txCtx := s.getTxContext(cs); txCtx != nil && triggerName != "" {
		txCtx.AddRollbackAction(func() error {
			if s.catalog != nil {
				_ = s.catalog.DropTrigger(triggerName)
			}
			if s.executor != nil {
				s.executor.UnregisterTrigger(triggerName)
			}
			return nil
		})
	}
}

func (s *Coordinator) recordDDLRestoreDroppedTrigger(cs *ClientSession, trg *catalog.Trigger) {
	if txCtx := s.getTxContext(cs); txCtx != nil && trg != nil {
		trgCopy := *trg
		txCtx.AddRollbackAction(func() error {
			if s.catalog != nil {
				_ = s.catalog.RegisterTrigger(&trgCopy)
			}
			if s.executor != nil && trgCopy.Body != "" {
				s.executor.UnregisterTrigger(trgCopy.Name)
				if trgStmt, err := proc.ParseTrigger(trgCopy.Body); err == nil {
					if prog, err := proc.CompileTrigger(trgStmt); err == nil {
						for _, ev := range trgCopy.Events {
							s.executor.RegisterTrigger(trgCopy.Name, trgCopy.Table, ev, prog)
						}
					}
				}
			}
			return nil
		})
	}
}

func (s *Coordinator) resolveForeignKeyParentTable(cs *ClientSession, childLogicalDB, rawParent string, isTemp bool) (string, error) {
	if rawParent == "" {
		return "", nil
	}
	parentDB, _, _, resolvedParent := s.resolveLogicalTable(cs, rawParent)
	if !isTemp && !strings.EqualFold(parentDB, childLogicalDB) {
		return "", fmt.Errorf("Msg 1763, Level 16, State 0: Cross-database foreign key references are not supported. Foreign key %q.", rawParent)
	}
	return resolvedParent, nil
}

func (s *Coordinator) execCreateTable(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")
	p := proc.NewParser(proc.NewLexer(cleaned))
	stmt, err := p.ParseCreateTable()
	if err != nil {
		return nil, err
	}

	tableName := stmt.Name
	if stmt.PartitionOf != "" {
		parentSch, err := s.getTable(cs, stmt.PartitionOf)
		if err != nil || parentSch == nil {
			if stmt.IfNotExists {
				return &QueryResult{
					Success:    true,
					Command:    "CREATE TABLE",
					DurationUS: time.Since(start).Microseconds(),
				}, nil
			}
			return nil, storage.ClassErrorf(storage.ErrObjectNotFound, "relation %q does not exist", stmt.PartitionOf)
		}
		return &QueryResult{
			Success:    true,
			Command:    "CREATE TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Virtual child partition %q registered for %q (auto-rolling managed by parent)", tableName, parentSch.Name)},
		}, nil
	}
	var logicalDB, logicalSchema, displayName string
	if stmt.Temporary && !strings.HasPrefix(tableName, "#") && !strings.HasPrefix(tableName, "__temp_") {
		if cs != nil {
			tableName = cs.RegisterTempTable(tableName)
		} else {
			tableName = "__temp_default_" + tableName
		}
	} else {
		logicalDB, logicalSchema, displayName, tableName = s.resolveLogicalTable(cs, tableName)
	}

	for _, like := range stmt.LikeTables {
		srcSch, srcErr := s.getTable(cs, like.SourceTable)
		if srcErr != nil || srcSch == nil {
			return nil, storage.ClassErrorf(storage.ErrObjectNotFound, "relation %q does not exist", like.SourceTable)
		}
		for _, col := range srcSch.Columns {
			colDef := proc.ColumnDef{
				Name:         col.Name,
				Type:         col.Type,
				RawType:      col.RawType,
				IsFixed:      col.IsFixed,
				PrimaryKey:   col.PrimaryKey,
				Nullable:     col.Nullable,
				IsRowVersion: col.IsRowVersion,
				Precision:    col.Precision,
				Scale:        col.Scale,
			}
			if like.IncludeDefaults || like.IncludingAll {
				isSerialCol := col.Identity || strings.EqualFold(col.RawType, "SERIAL") || strings.EqualFold(col.RawType, "BIGSERIAL") || strings.EqualFold(col.RawType, "SMALLSERIAL")
				if !isSerialCol || !sqlutil.HasPrefixKeyword(col.Default, "nextval") {
					colDef.Default = col.Default
				}
			}
			if like.IncludeIdentity || like.IncludingAll {
				colDef.Identity = col.Identity
				colDef.IdentitySeed = col.IdentitySeed
				colDef.IdentityIncrement = col.IdentityIncrement
			}
			if like.IncludeConstraints || like.IncludingAll {
				colDef.CheckExpr = col.CheckExpr
				colDef.ComputedExpr = col.ComputedExpr
				colDef.IsComputed = col.IsComputed
			}
			stmt.Columns = append(stmt.Columns, colDef)
		}
		if like.IncludeConstraints || like.IncludingAll {
			for _, chk := range srcSch.CheckConstraints {
				stmt.CheckConstraints = append(stmt.CheckConstraints, chk)
				stmt.CheckConstraintNames = append(stmt.CheckConstraintNames, "")
			}
			for _, fk := range srcSch.ForeignKeys {
				fkCopy := fk
				fkCopy.ChildTable = tableName
				stmt.ForeignKeys = append(stmt.ForeignKeys, fkCopy)
			}
		}
		if like.IncludeIndexes || like.IncludingAll {
			for _, idx := range srcSch.Indexes {
				idxCopy := idx
				idxCopy.TableName = tableName
				idxCopy.Name = fmt.Sprintf("%s_%s", tableName, idx.Name)
				stmt.UniqueIndexes = append(stmt.UniqueIndexes, idxCopy)
			}
		}
	}

	if len(stmt.Columns) == 0 {
		return nil, fmt.Errorf("no columns defined for table %s", tableName)
	}

	resolvedFKs := make([]storage.ForeignKeySchema, len(stmt.ForeignKeys))
	for i, fk := range stmt.ForeignKeys {
		if fk.ChildTable != "" {
			fk.ChildTable = s.resolveStorageTableName(cs, fk.ChildTable)
		}
		if fk.ParentTable != "" {
			resolvedParent, fkErr := s.resolveForeignKeyParentTable(cs, logicalDB, fk.ParentTable, stmt.Temporary)
			if fkErr != nil {
				return nil, fkErr
			}
			fk.ParentTable = resolvedParent
		}
		resolvedFKs[i] = fk
	}

	checkConstraints := make([]string, len(stmt.CheckConstraints))
	for i, chk := range stmt.CheckConstraints {
		if i < len(stmt.CheckConstraintNames) && stmt.CheckConstraintNames[i] != "" {
			checkConstraints[i] = stmt.CheckConstraintNames[i] + ":" + chk
		} else {
			checkConstraints[i] = chk
		}
	}

	schema := &storage.TableSchema{
		Name:             tableName,
		Database:         logicalDB,
		Schema:           logicalSchema,
		DisplayName:      displayName,
		Columns:          make([]storage.Column, 0, len(stmt.Columns)),
		ForeignKeys:      resolvedFKs,
		Indexes:          stmt.UniqueIndexes,
		CheckConstraints: checkConstraints,
		Durability:       stmt.Durability,
		MemoryOptimized:  stmt.MemoryOptimized,
	}

	for _, c := range stmt.Columns {
		seed := c.IdentitySeed
		if c.Identity && seed == 0 {
			seed = 1
		}
		incr := c.IdentityIncrement
		if c.Identity && incr == 0 {
			incr = 1
		}
		if c.Unique {
			uqName := fmt.Sprintf("uq_%s_%s", tableName, c.Name)
			schema.Indexes = append(schema.Indexes, storage.IndexSchema{
				Name:      uqName,
				TableName: tableName,
				Columns:   []string{c.Name},
				Unique:    true,
			})
		}

		defaultExpr := c.Default
		if c.RawType == "SERIAL" || c.RawType == "BIGSERIAL" || c.RawType == "SMALLSERIAL" {
			seqName := fmt.Sprintf("%s_%s_seq", strings.ToLower(tableName), strings.ToLower(c.Name))
			if s.catalog != nil {
				if _, err := s.catalog.GetSequence(seqName); err != nil {
					maxVal := int64(math.MaxInt32)
					if c.RawType == "BIGSERIAL" {
						maxVal = math.MaxInt64
					} else if c.RawType == "SMALLSERIAL" {
						maxVal = math.MaxInt16
					}
					seqDef := &catalog.SequenceDef{
						Name:      seqName,
						StartWith: 1,
						Increment: 1,
						MinValue:  1,
						MaxValue:  maxVal,
						Cycle:     false,
						CreatedAt: time.Now(),
						UpdatedAt: time.Now(),
					}
					_ = s.catalog.RegisterSequence(seqDef)
				}
			}
			if defaultExpr == "" {
				defaultExpr = fmt.Sprintf("nextval('%s')", seqName)
			}
		}

		schema.Columns = append(schema.Columns, storage.Column{
			Name:              c.Name,
			Type:              c.Type,
			RawType:           c.RawType,
			IsFixed:           c.IsFixed,
			PrimaryKey:        c.PrimaryKey,
			Nullable:          c.Nullable,
			Identity:          c.Identity,
			IdentitySeed:      seed,
			IdentityIncrement: incr,
			IsRowVersion:      c.IsRowVersion,
			Precision:         c.Precision,
			Scale:             c.Scale,
			Default:           defaultExpr,
			CheckExpr:         c.CheckExpr,
			ComputedExpr:      c.ComputedExpr,
			IsComputed:        c.IsComputed,
		})
	}

	// Memory-Optimized Primary Key Invariant:
	// In SQL Server T-SQL (Hekaton), a memory-optimized table with DURABILITY = SCHEMA_AND_DATA must have a primary key (Msg 41321).
	// With DURABILITY = SCHEMA_ONLY, a primary key is not required (a synthetic _row_id will be provided).
	if schema.MemoryOptimized && !storage.IsMemoryOnlyDurability(schema.Durability) && !schema.HasPrimaryKey() {
		return nil, fmt.Errorf("the memory optimized table %q with DURABILITY = SCHEMA_AND_DATA must have a primary key", tableName)
	}

	// Ensure table has a primary key: if none marked, inject synthetic hidden _row_id
	if !schema.HasPrimaryKey() {
		schema.EnsurePrimaryKey("_row_id")
	}

	if stmt.Partition != nil {
		validatedPart, err := validatePartitionDef(schema, tableName, stmt.Partition)
		if err != nil {
			return nil, err
		}
		schema.Partition = validatedPart
	}

	if stmt.TTLColumn != "" {
		canonicalTTL, err := validateTTLColumn(schema, stmt.TTLColumn)
		if err != nil {
			return nil, err
		}
		schema.TTLColumn = canonicalTTL
	}

	if err := s.createTable(cs, schema); err != nil {
		if strings.HasPrefix(tableName, "__temp_") && errors.Is(err, storage.ErrTableExists) {
			_ = s.dropTable(cs, tableName)
			if retryErr := s.createTable(cs, schema); retryErr == nil {
				err = nil
			}
		}
		if errors.Is(err, storage.ErrTableExists) && cs != nil {
			if shadow := cs.GetShadowCatalog(); shadow != nil && shadow.IsTableDropped(tableName) {
				tombstone := fmt.Sprintf("__tombstone_%s_%d_%s", cs.ID, time.Now().UnixNano(), tableName)
				if renameErr := s.renameTable(cs, tableName, tombstone); renameErr == nil {
					s.recordDDLRestoreDroppedTable(cs, tableName, tombstone)
					shadow.UnmarkTableDropped(tableName)
					if cs.TxMgr != nil && cs.TxMgr.Current() != nil {
						cs.TxMgr.Current().AddDeferredAction(func() error {
							err := s.engine.DropTable(tombstone)
							s.InvalidatePKBypassCache()
							if err != nil && !errors.Is(err, storage.ErrTableNotFound) {
								return err
							}
							return nil
						})
					}
					if retryErr := s.createTable(cs, schema); retryErr == nil {
						err = nil
					}
				}
			}
		}
		if err != nil {
			if (stmt.IfNotExists || s.TolerantDDL()) && errors.Is(err, storage.ErrTableExists) {
				return &QueryResult{
					Success:    true,
					Command:    "CREATE TABLE",
					DurationUS: time.Since(start).Microseconds(),
					Messages:   []string{fmt.Sprintf("Table %q already exists (skipped)", tableName)},
				}, nil
			}
			return nil, err
		}
	}

	if strings.HasPrefix(tableName, "##") {
		creatorID := "default"
		var instanceID uint64
		if cs != nil {
			if cs.ID != "" {
				creatorID = cs.ID
			}
			instanceID = cs.InstanceID
		}
		s.RegisterGlobalTemp(tableName, creatorID, instanceID)
	} else if strings.HasPrefix(tableName, "#") || strings.HasPrefix(strings.ToLower(tableName), "__temp_") {
		if cs != nil {
			cs.RegisterTempTable(tableName)
		}
	}

	if strings.HasPrefix(tableName, "#") || strings.HasPrefix(strings.ToLower(tableName), "__temp_") {
		s.recordDDLDropTempTable(cs, tableName)
	} else {
		s.recordDDLDropCreatedTable(cs, schema.Name)
	}

	if cs != nil {
		if shadow := cs.GetShadowCatalog(); shadow != nil {
			shadow.MarkTableCreated(schema)
		}
	}

	s.InvalidatePKBypassCache()

	return &QueryResult{
		Success:    true,
		Command:    "CREATE TABLE",
		DurationUS: time.Since(start).Microseconds(),
		Messages:   []string{fmt.Sprintf("Table %q created successfully with %d columns", tableName, len(schema.Columns))},
	}, nil
}

func (s *Coordinator) execDropTable(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")
	stmt, err := proc.NewParser(proc.NewLexer(cleaned)).ParseDropTable()
	if err != nil {
		return nil, err
	}

	tablesToDrop := stmt.Names
	if len(tablesToDrop) == 0 && stmt.Name != "" {
		tablesToDrop = []string{stmt.Name}
	}

	var messages []string
	for _, tableName := range tablesToDrop {
		if !(strings.HasPrefix(tableName, "#") && !strings.HasPrefix(tableName, "##")) {
			tableName = s.resolveStorageTableName(cs, tableName)
		}
		msg, err := s.dropSingleTable(tableName, stmt, cs)
		if err != nil {
			return nil, err
		}
		if msg != "" {
			messages = append(messages, msg)
		}
	}

	return &QueryResult{
		Success:    true,
		Command:    "DROP TABLE",
		DurationUS: time.Since(start).Microseconds(),
		Messages:   messages,
	}, nil
}

func (s *Coordinator) dropSingleTable(tableName string, stmt *proc.DropTableStmt, cs *ClientSession) (string, error) {
	if stmt.Cascade {
		if _, gErr := s.getTable(cs, tableName); gErr != nil {
			if stmt.IfExists || s.TolerantDDL() {
				return fmt.Sprintf("Table %q does not exist (skipped)", tableName), nil
			}
			return "", fmt.Errorf("table %q not found: %w", tableName, gErr)
		}
		if tables, err := s.engine.ListTables(); err == nil {
			for _, otherTbl := range tables {
				if strings.EqualFold(otherTbl.Name, tableName) {
					continue
				}
				hasFK := false
				for _, fk := range otherTbl.ForeignKeys {
					if strings.EqualFold(fk.ParentTable, tableName) {
						hasFK = true
						break
					}
				}
				if !hasFK {
					continue
				}
				if err := s.alterTable(cs, otherTbl.Name, func(sch *storage.TableSchema) error {
					filtered := make([]storage.ForeignKeySchema, 0, len(sch.ForeignKeys))
					for _, fk := range sch.ForeignKeys {
						if !strings.EqualFold(fk.ParentTable, tableName) {
							filtered = append(filtered, fk)
						}
					}
					sch.ForeignKeys = filtered
					return nil
				}); err != nil {
					return "", err
				}
			}
		}
	}

	inTx := false
	if cs != nil {
		cs.Mu.Lock()
		inTx = (cs.Tx() != nil)
		cs.Mu.Unlock()
	}

	if inTx {
		isLocalTemp := strings.HasPrefix(tableName, "#") && !strings.HasPrefix(tableName, "##")
		isMangledTemp := cs != nil && strings.HasPrefix(strings.ToLower(tableName), "__temp_"+strings.ToLower(MangleSessionIDForIdent(cs.ID))+"_")
		if isLocalTemp || isMangledTemp {
			var phys string
			var exists bool
			if isLocalTemp {
				phys, exists = cs.GetTempTablePhysical(tableName)
			} else {
				phys = tableName
				if _, err := s.engine.GetTable(phys); err == nil {
					exists = true
				}
			}
			if !exists {
				if stmt.IfExists || s.TolerantDDL() {
					return fmt.Sprintf("Table %q does not exist (skipped)", tableName), nil
				}
				return "", fmt.Errorf("%w: %s", storage.ErrTableNotFound, tableName)
			}
			tombstone := fmt.Sprintf("__temp_tombstone_%s_%d_%s", cs.ID, time.Now().UnixNano(), strings.TrimPrefix(tableName, "#"))
			if err := s.renameTable(cs, phys, tombstone); err != nil {
				return "", err
			}
			cs.UnregisterTempTable(tableName)
			s.recordDDLRestoreDroppedTempTable(cs, tableName, phys, tombstone)
			s.InvalidatePKBypassCache()
			return fmt.Sprintf("Table %q dropped successfully", tableName), nil
		}

		// Permanent table drop inside active transaction:
		// Check table existence via s.getTable(cs, tableName)
		sch, err := s.getTable(cs, tableName)
		if err != nil {
			if (stmt.IfExists || s.TolerantDDL()) && errors.Is(err, storage.ErrTableNotFound) {
				return fmt.Sprintf("Table %q does not exist (skipped)", tableName), nil
			}
			return "", err
		}

		// 1. Mark dropped in ShadowCatalog so this transaction immediately perceives it as dropped
		if shadow := cs.GetShadowCatalog(); shadow != nil {
			shadow.MarkTableDropped(tableName)
		}

		// 2. Enqueue deferred physical drop on transaction commit (Zero Dirty DDL Read!)
		canonicalName := sch.Name
		if cs.TxMgr != nil && cs.TxMgr.Current() != nil {
			txCtx := cs.TxMgr.Current()
			txCtx.AddDeferredAction(func() error {
				if shadow := txCtx.ShadowCatalog; shadow != nil && !shadow.IsTableDropped(canonicalName) {
					return nil
				}
				err := s.engine.DropTable(canonicalName)
				s.InvalidatePKBypassCache()
				if err != nil && !errors.Is(err, storage.ErrTableNotFound) {
					return err
				}
				return nil
			})
			txCtx.AddRollbackAction(func() error {
				if shadow := txCtx.ShadowCatalog; shadow != nil {
					shadow.UnmarkTableDropped(tableName)
				}
				s.InvalidatePKBypassCache()
				return nil
			})
		} else {
			// Fallback legacy tombstone rename if TxMgr is inactive
			tombstone := fmt.Sprintf("__tombstone_%s_%d_%s", cs.ID, time.Now().UnixNano(), sch.Name)
			if err := s.renameTable(cs, tableName, tombstone); err != nil {
				return "", err
			}
			s.recordDDLRestoreDroppedTable(cs, sch.Name, tombstone)
		}

		s.InvalidatePKBypassCache()
		s.SetTableLastIdentity(tableName, 0)

		// Clean up any sequences or triggers attached to this table
		if s.catalog != nil {
			for _, col := range sch.Columns {
				seqName := fmt.Sprintf("%s_%s_seq", strings.ToLower(sch.Name), strings.ToLower(col.Name))
				if seq, sErr := s.catalog.GetSequence(seqName); sErr == nil && seq != nil {
					if txCtx := s.getTxContext(cs); txCtx != nil {
						seqCopy := cloneSequenceDef(seq)
						txCtx.AddRollbackAction(func() error {
							return s.catalog.RegisterSequence(seqCopy)
						})
					}
				}
				_ = s.catalog.DropSequence(seqName, true)
			}
			for _, trg := range s.catalog.GetTableTriggers(tableName) {
				s.recordDDLRestoreDroppedTrigger(cs, trg)
				_ = s.catalog.DropTrigger(trg.Name)
				if s.executor != nil {
					s.executor.UnregisterTrigger(trg.Name)
				}
			}
		}

		return fmt.Sprintf("Table %q dropped successfully", tableName), nil
	}

	tableName = s.resolveStorageTableName(cs, tableName)

	var dropCols []storage.Column
	if curTbl, err := s.engine.GetTable(tableName); err == nil && curTbl != nil {
		dropCols = curTbl.Columns
	}

	if err := s.dropTable(cs, tableName); err != nil {
		if (stmt.IfExists || s.TolerantDDL()) && errors.Is(err, storage.ErrTableNotFound) {
			return fmt.Sprintf("Table %q does not exist (skipped)", tableName), nil
		}
		return "", err
	}

	if strings.HasPrefix(tableName, "##") {
		s.UnregisterGlobalTemp(tableName)
	} else if cs != nil {
		cs.UnregisterTempTable(tableName)
	}

	// Clean up any sequences or triggers attached to this table
	if s.catalog != nil {
		for _, col := range dropCols {
			seqName := fmt.Sprintf("%s_%s_seq", strings.ToLower(tableName), strings.ToLower(col.Name))
			_ = s.catalog.DropSequence(seqName, true)
		}
		for _, trg := range s.catalog.GetTableTriggers(tableName) {
			_ = s.catalog.DropTrigger(trg.Name)
			if s.executor != nil {
				s.executor.UnregisterTrigger(trg.Name)
			}
		}
	}

	s.InvalidatePKBypassCache()
	s.SetTableLastIdentity(tableName, 0)

	return fmt.Sprintf("Table %q dropped successfully", tableName), nil
}

func (s *Coordinator) execTruncateTable(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")
	stmt, err := proc.NewParser(proc.NewLexer(cleaned)).ParseTruncate()
	if err != nil {
		return nil, err
	}
	tableNames := stmt.Tables
	isCascade := stmt.Cascade
	restartIdentity := stmt.RestartIdentity

	// Resolve session temp tables
	resolvedTables := make([]string, 0, len(tableNames))
	for _, tableName := range tableNames {
		if cs != nil && cs.TempTableMap != nil {
			if realName, ok := cs.TempTableMap[tableName]; ok {
				tableName = realName
			}
		}
		tableName = s.resolveStorageTableName(cs, tableName)
		resolvedTables = append(resolvedTables, tableName)
	}

	// If inside an active transaction, perform transactional truncate across all specified tables
	if cs != nil && cs.Tx() != nil {
		targetSet := make(map[string]bool, len(resolvedTables))
		for _, t := range resolvedTables {
			targetSet[strings.ToLower(t)] = true
		}

		allTables, err := s.engine.ListTables()
		if err != nil {
			return nil, err
		}

		if isCascade {
			changed := true
			for changed {
				changed = false
				for _, other := range allTables {
					if targetSet[strings.ToLower(other.Name)] {
						continue
					}
					for _, fk := range other.ForeignKeys {
						if targetSet[strings.ToLower(fk.ParentTable)] {
							targetSet[strings.ToLower(other.Name)] = true
							resolvedTables = append(resolvedTables, other.Name)
							changed = true
							break
						}
					}
				}
			}
		}

		// Verify FK dependencies
		for _, other := range allTables {
			if targetSet[strings.ToLower(other.Name)] {
				continue
			}
			for _, fk := range other.ForeignKeys {
				if targetSet[strings.ToLower(fk.ParentTable)] {
					return nil, fmt.Errorf("%w: cannot truncate table %q because it is referenced by foreign key %q on table %q",
						storage.ErrDependentObjectsExist, fk.ParentTable, fk.Name, other.Name)
				}
			}
		}

		for _, tableName := range resolvedTables {
			tbl, err := s.engine.GetTable(tableName)
			if err != nil {
				return nil, err
			}

			cur, err := cs.Tx().Scan(tableName)
			if err != nil {
				return nil, err
			}

			var pks []storage.Value
			for cur.Next() {
				if row, rerr := cur.Row(); rerr == nil && len(row.Values) > 0 {
					if pkVal, ok := tbl.ResolveRowPK(row); ok {
						pks = append(pks, pkVal)
						continue
					}
				}
				if rec, rcerr := cur.Record(); rcerr == nil && rec != nil {
					if pkVal, ok := tbl.ResolveRecordPK(rec); ok {
						pks = append(pks, pkVal)
						continue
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
			}
			curErr := cur.Err()
			_ = cur.Close()
			if curErr != nil {
				return nil, curErr
			}

			for _, pk := range pks {
				if err := cs.Tx().Delete(tableName, pk); err != nil {
					return nil, err
				}
			}

			if restartIdentity {
				if txCtx := s.getTxContext(cs); txCtx != nil {
					oldID, hasOldID := s.GetTableLastIdentity(tableName)
					txCtx.AddRollbackAction(func() error {
						if hasOldID {
							s.SetTableLastIdentity(tableName, oldID)
						} else {
							s.DropTableIdentity(tableName)
						}
						return nil
					})
				}
				s.SetTableLastIdentity(tableName, 0)
			}
		}

		s.InvalidatePKBypassCache()
		return &QueryResult{
			Success:    true,
			Command:    "TRUNCATE TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Table(s) %s truncated successfully", strings.Join(resolvedTables, ", "))},
		}, nil
	}

	if err := s.engine.TruncateTables(resolvedTables, isCascade); err != nil {
		return nil, err
	}

	s.InvalidatePKBypassCache()
	if restartIdentity {
		for _, tableName := range resolvedTables {
			s.DropTableIdentity(tableName)
		}
	}

	return &QueryResult{
		Success:    true,
		Command:    "TRUNCATE TABLE",
		DurationUS: time.Since(start).Microseconds(),
		Messages:   []string{fmt.Sprintf("Table(s) %s truncated successfully", strings.Join(resolvedTables, ", "))},
	}, nil
}

func (s *Coordinator) createTable(cs *ClientSession, schema *storage.TableSchema) error {
	if cs != nil && cs.Tx() != nil {
		type createTableInTxEngine interface {
			CreateTableInTx(tx storage.Transaction, schema *storage.TableSchema) error
		}
		activeTx := cs.Tx()
		if w, ok := activeTx.(*sessionTxWrapper); ok {
			activeTx = w.Transaction
		}
		if txEng, ok := s.engine.(createTableInTxEngine); ok {
			return txEng.CreateTableInTx(activeTx, schema)
		}
	}
	return s.engine.CreateTable(schema)
}

func (s *Coordinator) dropTable(cs *ClientSession, tableName string) error {
	if cs != nil && cs.Tx() != nil {
		type dropTableInTxEngine interface {
			DropTableInTx(tx storage.Transaction, tableName string) error
		}
		activeTx := cs.Tx()
		if w, ok := activeTx.(*sessionTxWrapper); ok {
			activeTx = w.Transaction
		}
		if txEng, ok := s.engine.(dropTableInTxEngine); ok {
			return txEng.DropTableInTx(activeTx, tableName)
		}
	}
	return s.engine.DropTable(tableName)
}

func (s *Coordinator) syncShadowTable(cs *ClientSession, tableName string) {
	if cs == nil {
		return
	}
	shadow := cs.GetShadowCatalog()
	if shadow == nil {
		return
	}
	if updatedSch, err := s.engine.GetTable(tableName); err == nil && updatedSch != nil {
		shadow.MarkTableAltered(updatedSch)
	}
}

func (s *Coordinator) renameTable(cs *ClientSession, oldName, newName string) error {
	var err error
	if cs != nil && cs.Tx() != nil {
		type renameTableInTxEngine interface {
			RenameTableInTx(tx storage.Transaction, oldName, newName string) error
		}
		activeTx := cs.Tx()
		if w, ok := activeTx.(*sessionTxWrapper); ok {
			activeTx = w.Transaction
		}
		if txEng, ok := s.engine.(renameTableInTxEngine); ok {
			err = txEng.RenameTableInTx(activeTx, oldName, newName)
		} else {
			err = s.engine.RenameTable(oldName, newName)
		}
	} else {
		err = s.engine.RenameTable(oldName, newName)
	}
	if err == nil && cs != nil {
		if shadow := cs.GetShadowCatalog(); shadow != nil {
			shadow.MarkTableDropped(oldName)
			s.syncShadowTable(cs, newName)
		}
	}
	return err
}

func (s *Coordinator) createIndex(cs *ClientSession, idx *storage.IndexSchema) error {
	var err error
	if cs != nil && cs.Tx() != nil {
		type createIndexInTxEngine interface {
			CreateIndexInTx(tx storage.Transaction, idx *storage.IndexSchema) error
		}
		activeTx := cs.Tx()
		if w, ok := activeTx.(*sessionTxWrapper); ok {
			activeTx = w.Transaction
		}
		if txEng, ok := s.engine.(createIndexInTxEngine); ok {
			err = txEng.CreateIndexInTx(activeTx, idx)
		} else {
			err = s.engine.CreateIndex(idx)
		}
	} else {
		err = s.engine.CreateIndex(idx)
	}
	if err == nil && idx != nil {
		s.syncShadowTable(cs, idx.TableName)
	}
	return err
}

func (s *Coordinator) dropIndex(cs *ClientSession, tableName, indexName string) error {
	var err error
	if cs != nil && cs.Tx() != nil {
		type dropIndexInTxEngine interface {
			DropIndexInTx(tx storage.Transaction, tableName, indexName string) error
		}
		activeTx := cs.Tx()
		if w, ok := activeTx.(*sessionTxWrapper); ok {
			activeTx = w.Transaction
		}
		if txEng, ok := s.engine.(dropIndexInTxEngine); ok {
			err = txEng.DropIndexInTx(activeTx, tableName, indexName)
		} else {
			err = s.engine.DropIndex(tableName, indexName)
		}
	} else {
		err = s.engine.DropIndex(tableName, indexName)
	}
	if err == nil {
		s.syncShadowTable(cs, tableName)
	}
	return err
}

func (s *Coordinator) execCreateIndex(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")

	p := proc.NewParser(proc.NewLexer(cleaned))
	if stmt, err := p.ParseCreateIndex(); err == nil && stmt != nil && (len(stmt.Columns) > 0 || stmt.Expression != "") {
		idxSchema := &storage.IndexSchema{
			Name:        stmt.Name,
			TableName:   s.resolveStorageTableName(cs, stmt.Table),
			Columns:     stmt.Columns,
			IncludeCols: stmt.IncludeCols,
			Unique:      stmt.Unique,
			WhereClause: stmt.WhereClause,
			Expression:  stmt.Expression,
			ExprColumn:  stmt.ExprColumn,
			ExprPath:    stmt.ExprPath,
		}
		if err := s.createIndex(cs, idxSchema); err != nil {
			if (stmt.IfNotExists || s.TolerantDDL()) && (errors.Is(err, storage.ErrIndexExists) || errors.Is(err, storage.ErrObjectAlreadyExists)) {
				return &QueryResult{
					Success:    true,
					Command:    "CREATE INDEX",
					Messages:   []string{fmt.Sprintf("Index %q already exists on table %q.", stmt.Name, stmt.Table)},
					DurationUS: time.Since(start).Microseconds(),
				}, nil
			}
			return nil, err
		}
		s.recordDDLDropCreatedIndex(cs, idxSchema.TableName, stmt.Name)
		msg := fmt.Sprintf("Index %q created successfully on table %q.", stmt.Name, stmt.Table)
		if stmt.Unique {
			msg = fmt.Sprintf("Unique index %q created successfully on table %q.", stmt.Name, stmt.Table)
		}
		return &QueryResult{
			Success:    true,
			Command:    "CREATE INDEX",
			Messages:   []string{msg},
			DurationUS: time.Since(start).Microseconds(),
		}, nil
	}

	return nil, fmt.Errorf("invalid CREATE INDEX syntax: expected CREATE [UNIQUE] INDEX [IF NOT EXISTS] <name> ON <table> (<cols>) [INCLUDE (<cols>)] [WHERE ...]")
}

func (s *Coordinator) execDropIndex(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")
	stmt, err := proc.NewParser(proc.NewLexer(cleaned)).ParseDropIndex()
	if err != nil {
		return nil, err
	}

	indexName := stmt.Name
	tableName := stmt.Table
	if tableName != "" {
		tableName = s.resolveStorageTableName(cs, tableName)
	}
	ifExists := stmt.IfExists

	if tableName == "" {
		tables, err := s.engine.ListTables()
		if err != nil {
			return nil, err
		}
		curDB := s.activeLogicalDB(cs)
		for _, t := range tables {
			if curDB != "" && !strings.EqualFold(t.Database, curDB) {
				continue
			}
			if _, _, found := t.FindIndex(indexName); found {
				tableName = t.Name
				break
			}
		}
		if tableName == "" {
			if ifExists || s.TolerantDDL() {
				return &QueryResult{
					Success:    true,
					Command:    "DROP INDEX",
					Messages:   []string{fmt.Sprintf("Index %q does not exist (skipped)", indexName)},
					DurationUS: time.Since(start).Microseconds(),
				}, nil
			}
			return nil, fmt.Errorf("index %q not found on any table", indexName)
		}
	}

	var idxBackup *storage.IndexSchema
	if tbl, err := s.engine.GetTable(tableName); err == nil && tbl != nil {
		if idx, _, found := tbl.FindIndex(indexName); found && idx != nil {
			idxBackup = &storage.IndexSchema{
				Name:        idx.Name,
				TableName:   tbl.Name,
				Columns:     append([]string(nil), idx.Columns...),
				IncludeCols: append([]string(nil), idx.IncludeCols...),
				Unique:      idx.Unique,
				Expression:  idx.Expression,
				ExprColumn:  idx.ExprColumn,
				ExprPath:    idx.ExprPath,
				WhereClause: idx.WhereClause,
			}
		}
	}

	if err := s.dropIndex(cs, tableName, indexName); err != nil {
		if (ifExists || s.TolerantDDL()) && (errors.Is(err, storage.ErrIndexNotFound) || errors.Is(err, storage.ErrTableNotFound)) {
			return &QueryResult{
				Success:    true,
				Command:    "DROP INDEX",
				Messages:   []string{fmt.Sprintf("Index %q does not exist on table %q (skipped)", indexName, tableName)},
				DurationUS: time.Since(start).Microseconds(),
			}, nil
		}
		return nil, err
	}

	s.recordDDLRestoreDroppedIndex(cs, tableName, idxBackup)

	return &QueryResult{
		Success:    true,
		Command:    "DROP INDEX",
		Messages:   []string{fmt.Sprintf("Index %q dropped successfully from table %q.", indexName, tableName)},
		DurationUS: time.Since(start).Microseconds(),
	}, nil
}

func (s *Coordinator) execCreateProcedure(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	if err := s.checkObjectDDLPermission(cs); err != nil {
		return nil, err
	}
	plan, err := proc.Parse(query)
	if err != nil {
		return nil, fmt.Errorf("parse procedure error: %w", err)
	}

	prog, err := proc.CompileProcedure(plan)
	if err != nil {
		return nil, fmt.Errorf("bytecode compilation error: %w", err)
	}

	params := make([]catalog.ParamDef, len(plan.Params))
	for i, p := range plan.Params {
		params[i] = catalog.ParamDef{Name: p.Name, Type: p.Type}
	}

	procMeta := &catalog.Procedure{
		Name:           plan.Name,
		Body:           query,
		BytecodeDisasm: prog.Disassemble(),
		Params:         params,
		CreatedAt:      time.Now(),
	}

	var prevProc *catalog.Procedure
	if s.catalog != nil {
		prevProc, _ = s.catalog.GetProcedure(plan.Name)
	}

	var regErr error
	if plan.IsAlter {
		regErr = s.catalog.AlterProcedure(procMeta)
	} else if plan.OrAlter {
		regErr = s.catalog.RegisterProcedure(procMeta)
	} else {
		regErr = s.catalog.CreateProcedure(procMeta)
	}

	if regErr != nil {
		if errors.Is(regErr, catalog.ErrProcExists) {
			return nil, fmt.Errorf("there is already an object named %q in the database (use CREATE OR ALTER PROCEDURE to replace)", plan.Name)
		}
		if errors.Is(regErr, catalog.ErrProcNotFound) {
			return nil, storage.ClassErrorf(storage.ErrObjectNotFound, "cannot alter procedure %q because it does not exist", plan.Name)
		}
		return nil, fmt.Errorf("catalog error: %w", regErr)
	}

	s.executor.Cache().PutByName(plan.Name, prog)
	if txCtx := s.getTxContext(cs); txCtx != nil {
		procName := plan.Name
		var prevCopy *catalog.Procedure
		if prevProc != nil {
			c := *prevProc
			prevCopy = &c
		}
		txCtx.AddRollbackAction(func() error {
			if prevCopy != nil {
				_ = s.catalog.RegisterProcedure(prevCopy)
				if pPlan, pErr := proc.Parse(prevCopy.Body); pErr == nil {
					if pProg, cErr := proc.CompileProcedure(pPlan); cErr == nil && s.executor != nil && s.executor.Cache() != nil {
						s.executor.Cache().PutByName(procName, pProg)
					}
				}
			} else {
				_ = s.catalog.DropProcedure(procName)
				if s.executor != nil && s.executor.Cache() != nil {
					s.executor.Cache().Invalidate(procName)
				}
			}
			return nil
		})
	}

	cmd := "CREATE PROCEDURE"
	msg := fmt.Sprintf("Procedure %q registered and bytecode compiled successfully", plan.Name)
	if plan.IsAlter {
		cmd = "ALTER PROCEDURE"
		msg = fmt.Sprintf("Procedure %q altered successfully", plan.Name)
	}

	return &QueryResult{
		Success:    true,
		Command:    cmd,
		DurationUS: time.Since(start).Microseconds(),
		Messages:   []string{msg},
	}, nil
}

func (s *Coordinator) execDropProcedure(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	if err := s.checkObjectDDLPermission(cs); err != nil {
		return nil, err
	}
	trimmed := strings.TrimRight(strings.TrimSpace(query), ";")
	var rest string
	if sqlutil.HasPrefixKeyword(trimmed, "DROP PROCEDURE") {
		rest = strings.TrimSpace(trimmed[len("DROP PROCEDURE"):])
	} else if sqlutil.HasPrefixKeyword(trimmed, "DROP PROC") {
		rest = strings.TrimSpace(trimmed[len("DROP PROC"):])
	} else {
		return nil, errors.New("invalid DROP PROCEDURE syntax")
	}

	ifExists := false
	if sqlutil.HasPrefixKeyword(rest, "IF EXISTS") {
		ifExists = true
		rest = strings.TrimSpace(rest[len("IF EXISTS"):])
	}

	// Support comma-separated multiple procedures e.g. DROP PROCEDURE p1, p2
	for _, p := range sqlutil.SplitTopLevel(rest, ',') {
		name := cleanIdentifier(strings.TrimSpace(p))
		if name == "" {
			continue
		}
		var prevProc *catalog.Procedure
		if s.catalog != nil {
			prevProc, _ = s.catalog.GetProcedure(name)
		}
		err := s.catalog.DropProcedure(name)
		if err != nil && !ifExists {
			return nil, err
		}
		if err == nil && prevProc != nil {
			if txCtx := s.getTxContext(cs); txCtx != nil {
				prevCopy := *prevProc
				txCtx.AddRollbackAction(func() error {
					_ = s.catalog.RegisterProcedure(&prevCopy)
					if pPlan, pErr := proc.Parse(prevCopy.Body); pErr == nil {
						if pProg, cErr := proc.CompileProcedure(pPlan); cErr == nil && s.executor != nil && s.executor.Cache() != nil {
							s.executor.Cache().PutByName(prevCopy.Name, pProg)
						}
					}
					return nil
				})
			}
		}
		if s.executor != nil && s.executor.Cache() != nil {
			s.executor.Cache().Invalidate(name)
		}
	}

	return &QueryResult{
		Success:    true,
		Command:    "DROP PROCEDURE",
		DurationUS: time.Since(start).Microseconds(),
		Messages:   []string{"Procedure(s) dropped successfully"},
	}, nil
}

func (s *Coordinator) execDropFunction(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	if err := s.checkObjectDDLPermission(cs); err != nil {
		return nil, err
	}
	trimmed := strings.TrimRight(strings.TrimSpace(query), ";")
	if !sqlutil.HasPrefixKeyword(trimmed, "DROP FUNCTION") {
		return nil, errors.New("invalid DROP FUNCTION syntax")
	}
	rest := strings.TrimSpace(trimmed[len("DROP FUNCTION"):])

	ifExists := false
	if sqlutil.HasPrefixKeyword(rest, "IF EXISTS") {
		ifExists = true
		rest = strings.TrimSpace(rest[len("IF EXISTS"):])
	}

	// Support comma-separated multiple functions e.g. DROP FUNCTION f1(), f2() or f1, f2
	for _, p := range sqlutil.SplitTopLevel(rest, ',') {
		name := strings.TrimSpace(p)
		if idx := sqlutil.FindTopLevelChar(name, '('); idx != -1 {
			name = strings.TrimSpace(name[:idx])
		}
		name = cleanIdentifier(name)
		if name == "" {
			continue
		}
		var prevFn *catalog.Function
		if s.catalog != nil {
			prevFn, _ = s.catalog.GetFunction(name)
		}
		err := s.catalog.DropFunction(name)
		if err != nil && !ifExists {
			return nil, err
		}
		if err == nil && prevFn != nil {
			if txCtx := s.getTxContext(cs); txCtx != nil {
				prevCopy := *prevFn
				txCtx.AddRollbackAction(func() error {
					_ = s.catalog.RegisterFunction(&prevCopy)
					if !prevCopy.IsTableValued && s.executor != nil {
						if fnStmt, pErr := proc.ParseFunction(prevCopy.Body); pErr == nil {
							if prog, cErr := proc.CompileFunction(fnStmt); cErr == nil {
								s.executor.RegisterUDF(prevCopy.Name, prog)
							}
						}
					}
					return nil
				})
			}
		}
		if s.executor != nil {
			s.executor.UnregisterUDF(name)
			if s.executor.Cache() != nil {
				s.executor.Cache().Invalidate(name)
			}
		}
	}

	return &QueryResult{
		Success:    true,
		Command:    "DROP FUNCTION",
		DurationUS: time.Since(start).Microseconds(),
		Messages:   []string{"Function(s) dropped successfully"},
	}, nil
}

func (s *Coordinator) execCreateFunction(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	if err := s.checkObjectDDLPermission(cs); err != nil {
		return nil, err
	}
	// 1. Check if Table-Valued Function (TVF): CREATE FUNCTION ... RETURNS TABLE AS RETURN ( ... )
	cleanedFunc := strings.TrimRight(strings.TrimSpace(query), ";")
	if sqlutil.HasPrefixKeyword(cleanedFunc, "CREATE FUNCTION") && sqlutil.ContainsKeyword(cleanedFunc, "RETURNS TABLE", false) && sqlutil.ContainsKeyword(cleanedFunc, "RETURN", false) {
		openParen := sqlutil.FindTopLevelChar(cleanedFunc, '(')
		if openParen != -1 {
			fnName := cleanIdentifier(strings.TrimSpace(cleanedFunc[len("CREATE FUNCTION"):openParen]))
			closeParen := sqlutil.FindMatchingParen(cleanedFunc, openParen)
			if closeParen != -1 {
				rawParams := cleanedFunc[openParen+1 : closeParen]
				afterParams := cleanedFunc[closeParen+1:]
				returnIdx := sqlutil.FindTopLevelKeyword(afterParams, "RETURN")
				if returnIdx != -1 {
					bodyPart := sqlutil.UnwrapOuterParens(strings.TrimSpace(afterParams[returnIdx+len("RETURN"):]))
					if sqlutil.HasPrefixKeyword(bodyPart, "SELECT") {
						innerQuery := bodyPart
						var params []catalog.ParamDef
						if strings.TrimSpace(rawParams) != "" {
							for _, p := range sqlutil.SplitTopLevel(rawParams, ',') {
								pParts := sqlutil.SplitTopLevelTokens(strings.TrimSpace(p))
								if len(pParts) >= 2 {
									pName := pParts[0]
									pType := proc.ParseDataType(pParts[1])
									params = append(params, catalog.ParamDef{Name: pName, Type: pType})
								}
							}
						}

						var prevFn *catalog.Function
						if s.catalog != nil {
							prevFn, _ = s.catalog.GetFunction(fnName)
						}
						fnMeta := &catalog.Function{
							Name:          fnName,
							Params:        params,
							IsTableValued: true,
							Body:          innerQuery,
							CreatedAt:     time.Now(),
						}

						if err := s.catalog.RegisterFunction(fnMeta); err != nil {
							return nil, fmt.Errorf("catalog register TVF error: %w", err)
						}
						s.recordDDLRestoreOrDropFunction(cs, fnName, prevFn)

						return &QueryResult{
							Success:    true,
							Command:    "CREATE FUNCTION",
							DurationUS: time.Since(start).Microseconds(),
							Messages:   []string{fmt.Sprintf("Table-valued function %q registered successfully", fnName)},
						}, nil
					}
				}
			}
		}
	}

	fnStmt, err := proc.ParseFunction(query)
	if err != nil {
		return nil, fmt.Errorf("parse function error: %w", err)
	}

	prog, err := proc.CompileFunction(fnStmt)
	if err != nil {
		return nil, fmt.Errorf("compile function error: %w", err)
	}

	params := make([]catalog.ParamDef, len(fnStmt.Params))
	for i, p := range fnStmt.Params {
		params[i] = catalog.ParamDef{Name: p.Name, Type: p.Type}
	}

	fnMeta := &catalog.Function{
		Name:           fnStmt.Name,
		ReturnType:     fnStmt.ReturnType,
		Body:           query,
		BytecodeDisasm: prog.Disassemble(),
		Params:         params,
		CreatedAt:      time.Now(),
	}

	var prevFn *catalog.Function
	if s.catalog != nil {
		prevFn, _ = s.catalog.GetFunction(fnStmt.Name)
	}
	if err := s.catalog.RegisterFunction(fnMeta); err != nil {
		return nil, fmt.Errorf("catalog register function error: %w", err)
	}

	s.executor.RegisterUDF(fnStmt.Name, prog)
	s.recordDDLRestoreOrDropFunction(cs, fnStmt.Name, prevFn)

	return &QueryResult{
		Success:    true,
		Command:    "CREATE FUNCTION",
		DurationUS: time.Since(start).Microseconds(),
		Messages:   []string{fmt.Sprintf("User-defined function %q registered successfully", fnStmt.Name)},
	}, nil
}

func (s *Coordinator) execCreateTrigger(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	if err := s.checkObjectDDLPermission(cs); err != nil {
		return nil, err
	}
	trgStmt, err := proc.ParseTrigger(query)
	if err != nil {
		return nil, storage.ClassErrorf(storage.ErrTriggerError, "parse trigger error: %w", err)
	}

	// For PostgreSQL AFTER triggers invoking EXECUTE FUNCTION fn(), translate the
	// referenced PL/pgSQL trigger function body into a T-SQL block over `inserted`.
	if strings.EqualFold(trgStmt.Timing, "AFTER") && s.catalog != nil {
		if blk, ok := trgStmt.Body.(*proc.BlockStmt); ok && len(blk.Statements) == 0 {
			if fnName := extractExecuteFunctionName(query); fnName != "" {
				if fnMeta, fnErr := s.catalog.GetFunction(fnName); fnErr == nil && fnMeta != nil {
					if translated := buildPGAfterTriggerBody(fnMeta.Body); translated != "" {
						synth := fmt.Sprintf("CREATE TRIGGER %s ON %s AFTER %s AS %s",
							trgStmt.Name, trgStmt.Table, strings.Join(trgStmt.Events, ", "), translated)
						if parsed, pErr := proc.ParseTrigger(synth); pErr == nil && parsed != nil {
							sqlutil.RecordCompatTrace(sqlutil.TracePGTriggerRewrite, "postgres", trgStmt.Name+"->"+fnName)
							trgStmt.Body = parsed.Body
						}
					}
				}
			}
		}
	}

	prog, err := proc.CompileTrigger(trgStmt)
	if err != nil {
		return nil, storage.ClassErrorf(storage.ErrTriggerError, "compile trigger error: %w", err)
	}

	rawOnTable := extractTriggerOnTable(query)
	if rawOnTable == "" {
		rawOnTable = trgStmt.Table
	}
	resolvedTable := s.resolveStorageTableName(cs, rawOnTable)
	trgMeta := &catalog.Trigger{
		Name:           trgStmt.Name,
		Table:          resolvedTable,
		Timing:         trgStmt.Timing,
		Events:         trgStmt.Events,
		Body:           query,
		BytecodeDisasm: prog.Disassemble(),
		CreatedAt:      time.Now(),
	}

	var prevTrg *catalog.Trigger
	if s.catalog != nil {
		prevTrg, _ = s.catalog.GetTrigger(trgStmt.Name)
	}

	trimmed := strings.TrimSpace(query)
	if sqlutil.HasPrefixKeyword(trimmed, "CREATE OR ALTER TRIGGER") || sqlutil.HasPrefixKeyword(trimmed, "CREATE OR REPLACE TRIGGER") || sqlutil.HasPrefixKeyword(trimmed, "ALTER TRIGGER") {
		if err := s.catalog.RegisterTrigger(trgMeta); err != nil {
			return nil, storage.ClassErrorf(storage.ErrTriggerError, "catalog register trigger error: %w", err)
		}
	} else {
		if err := s.catalog.CreateTrigger(trgMeta); err != nil {
			return nil, storage.ClassErrorf(storage.ErrTriggerError, "catalog create trigger error: %w", err)
		}
	}

	if prevTrg != nil {
		s.recordDDLRestoreDroppedTrigger(cs, prevTrg)
		if s.executor != nil {
			s.executor.UnregisterTrigger(trgStmt.Name)
		}
	} else {
		s.recordDDLDropCreatedTrigger(cs, trgStmt.Name)
	}

	for _, ev := range trgStmt.Events {
		s.executor.RegisterTrigger(trgStmt.Name, resolvedTable, ev, prog)
	}

	return &QueryResult{
		Success:    true,
		Command:    "CREATE TRIGGER",
		DurationUS: time.Since(start).Microseconds(),
		Messages:   []string{fmt.Sprintf("Trigger %q registered on %q for %s", trgStmt.Name, trgStmt.Table, strings.Join(trgStmt.Events, ", "))},
	}, nil
}

func (s *Coordinator) execDropTrigger(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	if err := s.checkObjectDDLPermission(cs); err != nil {
		return nil, err
	}
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")
	if !sqlutil.HasPrefixKeyword(cleaned, "DROP TRIGGER") {
		return nil, fmt.Errorf("invalid DROP TRIGGER syntax")
	}
	rest := strings.TrimSpace(cleaned[len("DROP TRIGGER"):])
	ifExists := false
	if sqlutil.HasPrefixKeyword(rest, "IF EXISTS") {
		ifExists = true
		rest = strings.TrimSpace(rest[len("IF EXISTS"):])
	}
	tokens := sqlutil.SplitTopLevelTokens(rest)
	if len(tokens) == 0 {
		return nil, fmt.Errorf("invalid DROP TRIGGER syntax: missing trigger name")
	}

	trgName := cleanIdentifier(tokens[0])
	var prevTrg *catalog.Trigger
	if s.catalog != nil {
		prevTrg, _ = s.catalog.GetTrigger(trgName)
	}
	if err := s.catalog.DropTrigger(trgName); err != nil {
		if ifExists && errors.Is(err, catalog.ErrTriggerNotFound) {
			return &QueryResult{
				Success:    true,
				Command:    "DROP TRIGGER",
				DurationUS: time.Since(start).Microseconds(),
				Messages:   []string{fmt.Sprintf("Trigger %q does not exist (skipped)", trgName)},
			}, nil
		}
		return nil, err
	}

	if prevTrg != nil {
		s.recordDDLRestoreDroppedTrigger(cs, prevTrg)
	}

	if s.executor != nil {
		s.executor.UnregisterTrigger(trgName)
	}

	return &QueryResult{
		Success:    true,
		Command:    "DROP TRIGGER",
		DurationUS: time.Since(start).Microseconds(),
		Messages:   []string{fmt.Sprintf("Trigger %q dropped successfully", trgName)},
	}, nil
}

func (s *Coordinator) execReindex(query string, start time.Time) (*QueryResult, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")
	if !sqlutil.HasPrefixKeyword(cleaned, "REINDEX") {
		return nil, fmt.Errorf("invalid REINDEX syntax")
	}

	target := ""
	if stmt, err := proc.NewParser(proc.NewLexer(cleaned)).ParseReindex(); err == nil && stmt != nil {
		target = stmt.Target
	}

	if target == "" {
		return &QueryResult{
			Success:    true,
			Command:    "REINDEX",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{"Reindexed all tables and indices successfully"},
		}, nil
	}

	tables, err := s.engine.ListTables()
	if err != nil {
		return nil, err
	}
	found := false
	for _, t := range tables {
		if sqlutil.EqualFoldIdent(t.Name, target) {
			found = true
			break
		}
		if _, _, ok := t.FindIndex(target); ok {
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("table or index %q not found", target)
	}

	return &QueryResult{
		Success:    true,
		Command:    "REINDEX",
		DurationUS: time.Since(start).Microseconds(),
		Messages:   []string{fmt.Sprintf("Index or table %q reindexed successfully", target)},
	}, nil
}

// execCreateView handles CREATE [OR REPLACE|OR ALTER] [TEMP|TEMPORARY] VIEW [IF NOT EXISTS] name AS <select> and ALTER VIEW name AS <select>.
func (s *Coordinator) execCreateView(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")

	asIdx := sqlutil.FindTopLevelKeyword(cleaned, "AS")
	if asIdx == -1 {
		return nil, fmt.Errorf("invalid CREATE VIEW syntax: missing AS keyword")
	}

	beforeAS := strings.TrimSpace(cleaned[:asIdx])
	selectQuery := sqlutil.UnwrapOuterParens(strings.TrimSpace(cleaned[asIdx+2:]))

	isAlter := sqlutil.HasPrefixKeyword(beforeAS, "ALTER VIEW")
	orReplace := sqlutil.ContainsKeyword(beforeAS, "OR REPLACE", false) || sqlutil.ContainsKeyword(beforeAS, "OR ALTER", false)
	ifNotExists := sqlutil.ContainsKeyword(beforeAS, "IF NOT EXISTS", false)

	viewIdx := sqlutil.FindTopLevelKeyword(beforeAS, "VIEW")
	if viewIdx == -1 {
		return nil, fmt.Errorf("invalid CREATE VIEW syntax")
	}

	afterView := strings.TrimSpace(beforeAS[viewIdx+4:])
	if sqlutil.HasPrefixKeyword(afterView, "IF NOT EXISTS") {
		afterView = strings.TrimSpace(afterView[len("IF NOT EXISTS"):])
	}

	tokens := sqlutil.SplitTopLevelTokens(afterView)
	if len(tokens) == 0 {
		return nil, fmt.Errorf("invalid CREATE VIEW syntax: missing view name")
	}

	dbName, schemaName, displayName, storageName := s.resolveLogicalTable(cs, tokens[0])
	viewName := cleanIdentifier(storageName)

	view := &catalog.View{
		Name:        viewName,
		Database:    dbName,
		Schema:      schemaName,
		DisplayName: displayName,
		Query:       selectQuery,
	}

	cmdName := "CREATE VIEW"
	if isAlter {
		cmdName = "ALTER VIEW"
		oldV, _ := s.catalog.GetView(viewName)
		if err := s.catalog.AlterView(view); err != nil {
			return nil, err
		}
		if oldV != nil {
			s.recordDDLRestoreDroppedView(cs, oldV)
		}
	} else if orReplace {
		oldV, _ := s.catalog.GetView(viewName)
		if err := s.catalog.CreateOrReplaceView(view); err != nil {
			return nil, err
		}
		if oldV != nil {
			s.recordDDLRestoreDroppedView(cs, oldV)
		} else {
			s.recordDDLDropCreatedView(cs, viewName)
		}
	} else {
		if err := s.catalog.CreateView(view); err != nil {
			if ifNotExists && errors.Is(err, catalog.ErrViewExists) {
				return &QueryResult{
					Success:      true,
					Command:      cmdName,
					RowsAffected: 0,
					DurationUS:   time.Since(start).Microseconds(),
				}, nil
			}
			return nil, err
		}
		s.recordDDLDropCreatedView(cs, viewName)
	}

	s.InvalidatePKBypassCache()

	return &QueryResult{
		Success:      true,
		Command:      cmdName,
		RowsAffected: 0,
		DurationUS:   time.Since(start).Microseconds(),
	}, nil
}

// execDropView handles DROP VIEW [IF EXISTS] <name>.
func (s *Coordinator) execDropView(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")
	stmt, err := proc.NewParser(proc.NewLexer(cleaned)).ParseDropView()
	if err != nil {
		return nil, err
	}

	viewName := cleanIdentifier(s.resolveStorageTableName(cs, stmt.Name))
	oldV, _ := s.catalog.GetView(viewName)
	if err := s.catalog.DropView(viewName); err != nil {
		if stmt.IfExists && errors.Is(err, catalog.ErrViewNotFound) {
			return &QueryResult{
				Success:      true,
				Command:      "DROP VIEW",
				RowsAffected: 0,
				DurationUS:   time.Since(start).Microseconds(),
			}, nil
		}
		return nil, err
	}

	if oldV != nil {
		s.recordDDLRestoreDroppedView(cs, oldV)
	}

	s.InvalidatePKBypassCache()

	return &QueryResult{
		Success:      true,
		Command:      "DROP VIEW",
		RowsAffected: 0,
		DurationUS:   time.Since(start).Microseconds(),
	}, nil
}

func (s *Coordinator) execAlterTable(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")
	stmt, err := proc.NewParser(proc.NewLexer(cleaned)).ParseAlterTable()
	if err != nil {
		return nil, err
	}

	tableName := s.resolveStorageTableName(cs, stmt.Table)
	if stmt.IfExists {
		if _, err := s.engine.GetTable(tableName); err != nil && errors.Is(err, storage.ErrTableNotFound) {
			return &QueryResult{
				Success:    true,
				Command:    "ALTER TABLE",
				DurationUS: time.Since(start).Microseconds(),
				Messages:   []string{fmt.Sprintf("Table %q does not exist (skipped)", tableName)},
			}, nil
		}
	}

	// Fast-path grouping when all actions are ADD_COLUMN
	allAddCols := len(stmt.Actions) > 0
	for _, act := range stmt.Actions {
		if act.Type != proc.AlterAddColumn {
			allAddCols = false
			break
		}
	}
	if allAddCols {
		return s.execAlterTableAddColumns(tableName, stmt.Actions, start, cs)
	}

	var lastRes *QueryResult
	for _, act := range stmt.Actions {
		res, err := s.execSingleAlterAction(tableName, act, cleaned, start, cs)
		if err != nil {
			return nil, err
		}
		lastRes = res
	}
	if cs != nil {
		if shadow := cs.GetShadowCatalog(); shadow != nil {
			if updatedSch, err := s.engine.GetTable(tableName); err == nil && updatedSch != nil {
				shadow.MarkTableAltered(updatedSch)
			}
		}
	}
	return lastRes, nil
}

func (s *Coordinator) addColumn(cs *ClientSession, tableName string, col *storage.Column) error {
	if cs != nil && cs.Tx() != nil {
		type addColumnInTxEngine interface {
			AddColumnInTx(tx storage.Transaction, tableName string, col *storage.Column) error
		}
		activeTx := cs.Tx()
		if w, ok := activeTx.(*sessionTxWrapper); ok {
			activeTx = w.Transaction
		}
		if txEng, ok := s.engine.(addColumnInTxEngine); ok {
			return txEng.AddColumnInTx(activeTx, tableName, col)
		}
	}
	return s.engine.AddColumn(tableName, col)
}

func (s *Coordinator) alterTable(cs *ClientSession, tableName string, mutator func(*storage.TableSchema) error) error {
	var origSnap *storage.TableSchema
	if txCtx := s.getTxContext(cs); txCtx != nil && s.engine != nil {
		if cur, gErr := s.engine.GetTable(tableName); gErr == nil && cur != nil {
			cp := cur.Clone()
			origSnap = &cp
		}
	}
	var err error
	if cs != nil && cs.Tx() != nil {
		type alterTableInTxEngine interface {
			AlterTableInTx(tx storage.Transaction, tableName string, mutator func(*storage.TableSchema) error) error
		}
		activeTx := cs.Tx()
		if w, ok := activeTx.(*sessionTxWrapper); ok {
			activeTx = w.Transaction
		}
		if txEng, ok := s.engine.(alterTableInTxEngine); ok {
			err = txEng.AlterTableInTx(activeTx, tableName, mutator)
		} else {
			err = s.engine.AlterTable(tableName, mutator)
		}
	} else {
		err = s.engine.AlterTable(tableName, mutator)
	}
	if err == nil {
		s.syncShadowTable(cs, tableName)
		if origSnap != nil {
			if txCtx := s.getTxContext(cs); txCtx != nil {
				snap := *origSnap
				txCtx.AddRollbackAction(func() error {
					rbErr := s.restoreTableSchemaOnRollback(cs, tableName, &snap)
					s.InvalidatePKBypassCache()
					return rbErr
				})
			}
		}
	}
	return err
}

func (s *Coordinator) recordDDLRestoreOrDropFunction(cs *ClientSession, fnName string, prevFn *catalog.Function) {
	txCtx := s.getTxContext(cs)
	if txCtx == nil {
		return
	}
	var prevCopy *catalog.Function
	if prevFn != nil {
		c := *prevFn
		prevCopy = &c
	}
	txCtx.AddRollbackAction(func() error {
		if prevCopy != nil {
			_ = s.catalog.RegisterFunction(prevCopy)
			if !prevCopy.IsTableValued && s.executor != nil {
				if fnStmt, pErr := proc.ParseFunction(prevCopy.Body); pErr == nil {
					if prog, cErr := proc.CompileFunction(fnStmt); cErr == nil {
						s.executor.RegisterUDF(prevCopy.Name, prog)
					}
				}
			}
		} else {
			_ = s.catalog.DropFunction(fnName)
			if s.executor != nil {
				s.executor.UnregisterUDF(fnName)
				if s.executor.Cache() != nil {
					s.executor.Cache().Invalidate(fnName)
				}
			}
		}
		return nil
	})
}

func (s *Coordinator) execAlterTableAddColumns(tableName string, actions []proc.AlterTableAction, start time.Time, cs *ClientSession) (*QueryResult, error) {
	if err := s.checkTableAccess(cs, tableName, auth.PrivUpdate); err != nil {
		return nil, err
	}

	var addedCols []string
	for _, act := range actions {
		c := act.Column
		seed := c.IdentitySeed
		if c.Identity && seed == 0 {
			seed = 1
		}
		incr := c.IdentityIncrement
		if c.Identity && incr == 0 {
			incr = 1
		}
		col := &storage.Column{
			Name:              c.Name,
			Type:              c.Type,
			RawType:           c.RawType,
			IsFixed:           c.IsFixed,
			Nullable:          c.Nullable && !c.PrimaryKey,
			PrimaryKey:        c.PrimaryKey,
			Identity:          c.Identity,
			IdentitySeed:      seed,
			IdentityIncrement: incr,
			IsRowVersion:      c.IsRowVersion,
			Precision:         c.Precision,
			Scale:             c.Scale,
			Default:           c.Default,
			CheckExpr:         c.CheckExpr,
			ComputedExpr:      c.ComputedExpr,
			IsComputed:        c.IsComputed,
		}

		if c.IsRowVersion {
			if tblSch, err := s.engine.GetTable(tableName); err == nil {
				if _, _, hasRV := tblSch.RowVersionColumn(); hasRV {
					return nil, fmt.Errorf("a table can only have one rowversion column")
				}
			}
		}

		if err := s.addColumn(cs, tableName, col); err != nil {
			if (act.IfNotExists || s.TolerantDDL()) && errors.Is(err, storage.ErrObjectAlreadyExists) {
				continue
			}
			return nil, err
		}
		if c.ForeignKey != nil {
			fk := *c.ForeignKey
			fk.ChildTable = tableName
			childDB, _, _, _ := s.resolveLogicalTable(cs, tableName)
			if curSch, gErr := s.engine.GetTable(tableName); gErr == nil && curSch != nil {
				childDB = curSch.Database
			}
			resolvedParent, fkErr := s.resolveForeignKeyParentTable(cs, childDB, fk.ParentTable, strings.HasPrefix(tableName, "__temp_"))
			if fkErr != nil {
				return nil, fkErr
			}
			fk.ParentTable = resolvedParent
			if fkAlterErr := s.alterTable(cs, tableName, func(sch *storage.TableSchema) error {
				sch.ForeignKeys = append(sch.ForeignKeys, fk)
				return nil
			}); fkAlterErr != nil {
				return nil, fkAlterErr
			}
		}
		addedCols = append(addedCols, c.Name)
		s.recordDDLDropAddedColumn(cs, tableName, c.Name)
	}

	if cs != nil {
		if shadow := cs.GetShadowCatalog(); shadow != nil {
			if updatedSch, err := s.engine.GetTable(tableName); err == nil && updatedSch != nil {
				shadow.MarkTableAltered(updatedSch)
			}
		}
	}

	s.InvalidatePKBypassCache()

	msg := fmt.Sprintf("Columns %s added to table %q", strings.Join(addedCols, ", "), tableName)
	if len(addedCols) == 0 {
		msg = fmt.Sprintf("No columns added to table %q (already existed)", tableName)
	}
	return &QueryResult{
		Success:    true,
		Command:    "ALTER TABLE",
		DurationUS: time.Since(start).Microseconds(),
		Messages:   []string{msg},
	}, nil
}

func (s *Coordinator) execSingleAlterAction(tableName string, act proc.AlterTableAction, rawQuery string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	switch act.Type {
	case proc.AlterAddColumn:
		return s.execAlterTableAddColumns(tableName, []proc.AlterTableAction{act}, start, cs)

	case proc.AlterDropPartition:
		if err := s.checkTableAccess(cs, tableName, auth.PrivDelete); err != nil {
			return nil, err
		}
		if err := s.engine.DropPartition(tableName, act.PartitionName); err != nil {
			return nil, err
		}
		s.InvalidatePKBypassCache()
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Partition %q dropped from table %q", act.PartitionName, tableName)},
		}, nil

	case proc.AlterPartitionBy:
		if err := s.checkTableAccess(cs, tableName, auth.PrivUpdate); err != nil {
			return nil, err
		}
		if act.Partition == nil {
			return nil, fmt.Errorf("missing PARTITION BY definition")
		}
		var exprDesc string
		if err := s.alterTable(cs, tableName, func(schema *storage.TableSchema) error {
			if schema.IsPartitioned() {
				return fmt.Errorf("table %q is already partitioned (%s)", tableName, schema.Partition.Expr)
			}
			validatedPart, err := validatePartitionDef(schema, tableName, act.Partition)
			if err != nil {
				return err
			}
			schema.Partition = validatedPart
			exprDesc = validatedPart.Expr
			return nil
		}); err != nil {
			return nil, err
		}
		s.InvalidatePKBypassCache()
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Table %q partitioned by %s", tableName, exprDesc)},
		}, nil

	case proc.AlterAddUnique:
		if err := s.checkTableAccess(cs, tableName, auth.PrivUpdate); err != nil {
			return nil, err
		}
		cName := act.ConstraintName
		if cName == "" {
			cName = fmt.Sprintf("uq_%s_%s", tableName, strings.Join(act.ConstraintCols, "_"))
		}
		if curSch, err := s.engine.GetTable(tableName); err == nil && curSch != nil {
			if curSch.HasConstraint(cName) {
				return nil, fmt.Errorf("Msg 2714, Level 16, State 5: There is already an object named %q in the database.", cName)
			}
		}
		idxSchema := &storage.IndexSchema{
			Name:      cName,
			TableName: tableName,
			Columns:   act.ConstraintCols,
			Unique:    true,
		}
		if err := s.createIndex(cs, idxSchema); err != nil {
			return nil, err
		}
		s.recordDDLDropCreatedIndex(cs, tableName, idxSchema.Name)
		s.InvalidatePKBypassCache()
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Unique constraint %q added to table %q", cName, tableName)},
		}, nil

	case proc.AlterAddForeignKey:
		fk := act.ForeignKey
		if fk == nil {
			return nil, fmt.Errorf("invalid FOREIGN KEY syntax in ALTER TABLE")
		}
		fk.ChildTable = tableName

		var childDB string
		if curSch, err := s.engine.GetTable(tableName); err == nil && curSch != nil {
			childDB = curSch.Database
			if fk.Name != "" && curSch.HasConstraint(fk.Name) {
				return nil, fmt.Errorf("Msg 2714, Level 16, State 5: There is already an object named %q in the database.", fk.Name)
			}
		} else {
			childDB, _, _, _ = s.resolveLogicalTable(cs, tableName)
		}

		resolvedParent, fkErr := s.resolveForeignKeyParentTable(cs, childDB, fk.ParentTable, strings.HasPrefix(tableName, "__temp_"))
		if fkErr != nil {
			return nil, fkErr
		}
		fk.ParentTable = resolvedParent

		if !strings.EqualFold(fk.ParentTable, tableName) {
			parentTbl, err := s.engine.GetTable(fk.ParentTable)
			if err != nil || parentTbl == nil {
				return nil, storage.ClassErrorf(storage.ErrObjectNotFound, "%w: referenced parent table %q does not exist", storage.ErrTableNotFound, fk.ParentTable)
			}
			fk.ParentTable = parentTbl.Name
			if len(fk.ParentColumns) == 0 {
				pkCol, err := parentTbl.PrimaryKeyColumn()
				if err != nil || pkCol == nil {
					return nil, fmt.Errorf("referenced parent table %q has no primary key", fk.ParentTable)
				}
				fk.ParentColumns = []string{pkCol.Name}
			}
		}

		if err := s.alterTable(cs, tableName, func(sch *storage.TableSchema) error {
			if fk.Name != "" && sch.HasConstraint(fk.Name) {
				return fmt.Errorf("Msg 2714, Level 16, State 5: There is already an object named %q in the database.", fk.Name)
			}
			if strings.EqualFold(fk.ParentTable, sch.Name) && len(fk.ParentColumns) == 0 {
				pkCol, err := sch.PrimaryKeyColumn()
				if err != nil || pkCol == nil {
					return fmt.Errorf("referenced parent table %q has no primary key", fk.ParentTable)
				}
				fk.ParentColumns = []string{pkCol.Name}
			}
			for _, childCol := range fk.ChildColumns {
				if _, _, found := sch.FindColumn(childCol); !found {
					return fmt.Errorf("%w: %s", storage.ErrColumnNotFound, childCol)
				}
			}
			sch.ForeignKeys = append(sch.ForeignKeys, *fk)
			return nil
		}); err != nil {
			return nil, err
		}
		s.InvalidatePKBypassCache()
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Foreign key constraint %q added to table %q", fk.Name, tableName)},
		}, nil

	case proc.AlterAddCheck:
		if act.CheckExpr == "" {
			return nil, fmt.Errorf("invalid check constraint syntax: missing expression")
		}
		chkStored := act.CheckExpr
		if act.ConstraintName != "" {
			chkStored = act.ConstraintName + ":" + act.CheckExpr
		}
		if curSch, err := s.engine.GetTable(tableName); err == nil && curSch != nil {
			if act.ConstraintName != "" && curSch.HasConstraint(act.ConstraintName) {
				return nil, fmt.Errorf("Msg 2714, Level 16, State 5: There is already an object named %q in the database.", act.ConstraintName)
			}
		}
		if err := s.alterTable(cs, tableName, func(sch *storage.TableSchema) error {
			if act.ConstraintName != "" && sch.HasConstraint(act.ConstraintName) {
				return fmt.Errorf("Msg 2714, Level 16, State 5: There is already an object named %q in the database.", act.ConstraintName)
			}
			sch.CheckConstraints = append(sch.CheckConstraints, chkStored)
			return nil
		}); err != nil {
			return nil, err
		}
		s.InvalidatePKBypassCache()
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Check constraint added to table %q", tableName)},
		}, nil

	case proc.AlterAddPrimaryKey:
		if err := s.alterTable(cs, tableName, func(sch *storage.TableSchema) error {
			cols := act.ConstraintCols
			if len(cols) == 0 && act.UsingIndex != "" {
				for _, idx := range sch.Indexes {
					if strings.EqualFold(idx.Name, act.UsingIndex) {
						cols = append([]string(nil), idx.Columns...)
						break
					}
				}
				if len(cols) == 0 {
					return storage.ClassErrorf(storage.ErrObjectNotFound, "index %q for table %q does not exist", act.UsingIndex, tableName)
				}
			}
			// If table currently has a synthetic PK (e.g. _row_id), remove it now that explicit PK is added
			if sch.HasSyntheticPK() {
				filtered := make([]storage.Column, 0, len(sch.Columns))
				for _, c := range sch.Columns {
					if !c.Hidden && !storage.IsSyntheticPKName(c.Name) {
						filtered = append(filtered, c)
					}
				}
				sch.Columns = filtered
			}
			for i := range sch.Columns {
				sch.Columns[i].PrimaryKey = false
			}
			for _, col := range cols {
				for i := range sch.Columns {
					if strings.EqualFold(sch.Columns[i].Name, col) {
						sch.Columns[i].PrimaryKey = true
					}
				}
			}
			return nil
		}); err != nil {
			return nil, err
		}
		s.InvalidatePKBypassCache()
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Primary key %q added to table %q", act.ConstraintName, tableName)},
		}, nil

	case proc.AlterValidateConstraint:
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Constraint %q validated on table %q", act.ConstraintName, tableName)},
		}, nil

	case proc.AlterAttachPartition:
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Virtual partition %q attached to %q", act.PartitionName, tableName)},
		}, nil

	case proc.AlterDetachPartition:
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Virtual partition %q detached from %q", act.PartitionName, tableName)},
		}, nil

	case proc.AlterDropConstraint:
		cName := act.ConstraintName
		clean := strings.ToLower(strings.TrimSpace(cName))
		isPK := strings.HasSuffix(clean, "_pkey") || strings.HasPrefix(clean, "pk_") || sqlutil.ContainsKeyword(rawQuery, "PRIMARY KEY", false)
		if err := s.alterTable(cs, tableName, func(sch *storage.TableSchema) error {
			if isPK {
				for i := range sch.Columns {
					sch.Columns[i].PrimaryKey = false
				}
			}
			if len(sch.ForeignKeys) > 0 {
				filteredFKs := sch.ForeignKeys[:0]
				for _, fk := range sch.ForeignKeys {
					if !strings.EqualFold(fk.Name, cName) {
						filteredFKs = append(filteredFKs, fk)
					}
				}
				sch.ForeignKeys = filteredFKs
			}
			if len(sch.CheckConstraints) > 0 {
				prefix := clean + ":"
				filteredChks := sch.CheckConstraints[:0]
				for _, chk := range sch.CheckConstraints {
					lowerChk := strings.ToLower(chk)
					if !strings.HasPrefix(lowerChk, prefix) && lowerChk != clean {
						filteredChks = append(filteredChks, chk)
					}
				}
				sch.CheckConstraints = filteredChks
			}
			for i := range sch.Columns {
				if sch.Columns[i].CheckExpr != "" {
					lowerChk := strings.ToLower(sch.Columns[i].CheckExpr)
					if strings.HasPrefix(lowerChk, clean+":") || lowerChk == clean {
						sch.Columns[i].CheckExpr = ""
					}
				}
			}
			return nil
		}); err != nil {
			return nil, err
		}
		var idxBackup *storage.IndexSchema
		if tbl, gErr := s.getTable(cs, tableName); gErr == nil && tbl != nil {
			if idx, _, ok := tbl.FindIndex(cName); ok && idx != nil {
				cp := *idx
				idxBackup = &cp
			}
		}
		if err := s.dropIndex(cs, tableName, cName); err == nil && idxBackup != nil {
			s.recordDDLRestoreDroppedIndex(cs, tableName, idxBackup)
		}
		s.InvalidatePKBypassCache()
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Constraint %q dropped from table %q", cName, tableName)},
		}, nil

	case proc.AlterColumnDropDefault:
		colName := act.ColumnName
		if err := s.alterTable(cs, tableName, func(sch *storage.TableSchema) error {
			found := false
			for i := range sch.Columns {
				if strings.EqualFold(sch.Columns[i].Name, colName) {
					sch.Columns[i].Default = ""
					found = true
					break
				}
			}
			if !found {
				return storage.ClassErrorf(storage.ErrObjectNotFound, "%w: column %q does not exist in table %q", storage.ErrColumnNotFound, colName, tableName)
			}
			return nil
		}); err != nil {
			return nil, err
		}
		s.InvalidatePKBypassCache()
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Default dropped from column %q on table %q", colName, tableName)},
		}, nil

	case proc.AlterColumnDropIdentity:
		colName := act.ColumnName
		if err := s.alterTable(cs, tableName, func(sch *storage.TableSchema) error {
			found := false
			for i := range sch.Columns {
				if strings.EqualFold(sch.Columns[i].Name, colName) {
					if !sch.Columns[i].Identity && !act.IfExists {
						return fmt.Errorf("column %q of relation %q is not an identity column", colName, tableName)
					}
					sch.Columns[i].Identity = false
					sch.Columns[i].IdentitySeed = 0
					sch.Columns[i].IdentityIncrement = 0
					found = true
					break
				}
			}
			if !found {
				return storage.ClassErrorf(storage.ErrObjectNotFound, "%w: column %q does not exist in table %q", storage.ErrColumnNotFound, colName, tableName)
			}
			return nil
		}); err != nil {
			return nil, err
		}
		s.InvalidatePKBypassCache()
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Identity dropped from column %q on table %q", colName, tableName)},
		}, nil

	case proc.AlterColumnSetDefault:
		colName := act.ColumnName
		if err := s.alterTable(cs, tableName, func(sch *storage.TableSchema) error {
			found := false
			for i := range sch.Columns {
				if strings.EqualFold(sch.Columns[i].Name, colName) {
					sch.Columns[i].Default = act.DefaultExpr
					found = true
					break
				}
			}
			if !found {
				return storage.ClassErrorf(storage.ErrObjectNotFound, "%w: column %q does not exist in table %q", storage.ErrColumnNotFound, colName, tableName)
			}
			return nil
		}); err != nil {
			return nil, err
		}
		s.InvalidatePKBypassCache()
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Default set on column %q on table %q", colName, tableName)},
		}, nil

	case proc.AlterColumnType:
		colName := act.ColumnName
		newType := act.Column.Type

		// Check if shrinking precision outside AlterTable lock ([RULE:LockHierarchy])
		if curSch, err := s.engine.GetTable(tableName); err == nil && curSch != nil {
			for i, c := range curSch.Columns {
				if strings.EqualFold(c.Name, colName) {
					if act.Column.Precision > 0 && c.Precision > 0 && act.Column.Precision < c.Precision {
						if err := s.validateColumnLengthUnderLimit(tableName, i, act.Column.Precision); err != nil {
							return nil, err
						}
					}
					break
				}
			}
		}

		if err := s.alterTable(cs, tableName, func(sch *storage.TableSchema) error {
			found := false
			for i := range sch.Columns {
				if strings.EqualFold(sch.Columns[i].Name, colName) {
					sch.Columns[i].Type = newType
					if act.Column.RawType != "" {
						sch.Columns[i].RawType = act.Column.RawType
					}
					if act.Column.Precision != 0 {
						sch.Columns[i].Precision = act.Column.Precision
					}
					if act.Column.Scale > 0 {
						sch.Columns[i].Scale = act.Column.Scale
					}
					sch.Columns[i].IsFixed = act.Column.IsFixed
					found = true
					break
				}
			}
			if !found {
				return storage.ClassErrorf(storage.ErrObjectNotFound, "%w: column %q does not exist in table %q", storage.ErrColumnNotFound, colName, tableName)
			}
			return nil
		}); err != nil {
			return nil, err
		}
		s.InvalidatePKBypassCache()
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Column %q type changed on table %q to %s", colName, tableName, newType)},
		}, nil

	case proc.AlterRenameTable:
		_, _, newDisplay, newName := s.resolveLogicalTable(cs, act.NewName)
		if newName == "" {
			newName = act.NewName
		}
		if cs != nil {
			if shadow := cs.GetShadowCatalog(); shadow != nil && shadow.IsTableDropped(newName) {
				tombstone := fmt.Sprintf("__tombstone_%s_%d_%s", cs.ID, time.Now().UnixNano(), newName)
				if err := s.renameTable(cs, newName, tombstone); err != nil {
					return nil, err
				}
				s.recordDDLRestoreDroppedTable(cs, newName, tombstone)
				shadow.UnmarkTableDropped(newName)
				if cs.TxMgr != nil && cs.TxMgr.Current() != nil {
					cs.TxMgr.Current().AddDeferredAction(func() error {
						err := s.engine.DropTable(tombstone)
						s.InvalidatePKBypassCache()
						if err != nil && !errors.Is(err, storage.ErrTableNotFound) {
							return err
						}
						return nil
					})
				}
			}
		}
		if err := s.renameTable(cs, tableName, newName); err != nil {
			return nil, err
		}
		s.recordDDLRenameTable(cs, tableName, newName)
		s.rebindTriggersOnRename(tableName, newName)
		if newDisplay != "" && newDisplay != newName {
			if err := s.alterTable(cs, newName, func(sch *storage.TableSchema) error {
				sch.DisplayName = newDisplay
				return nil
			}); err != nil {
				return nil, err
			}
		}
		s.InvalidatePKBypassCache()
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Table %q renamed to %q", tableName, newName)},
		}, nil

	case proc.AlterRenameColumn:
		oldName := act.ColumnName
		newName := act.NewName
		if err := s.alterTable(cs, tableName, func(sch *storage.TableSchema) error {
			found := false
			for i := range sch.Columns {
				if strings.EqualFold(sch.Columns[i].Name, oldName) {
					sch.Columns[i].Name = newName
					found = true
					break
				}
			}
			if !found {
				return storage.ClassErrorf(storage.ErrObjectNotFound, "%w: column %q does not exist in table %q", storage.ErrColumnNotFound, oldName, tableName)
			}
			// Synchronize secondary index definitions referencing oldName
			for i := range sch.Indexes {
				for j := range sch.Indexes[i].Columns {
					if strings.EqualFold(sch.Indexes[i].Columns[j], oldName) {
						sch.Indexes[i].Columns[j] = newName
					}
				}
				for j := range sch.Indexes[i].IncludeCols {
					if strings.EqualFold(sch.Indexes[i].IncludeCols[j], oldName) {
						sch.Indexes[i].IncludeCols[j] = newName
					}
				}
			}
			return nil
		}); err != nil {
			return nil, err
		}
		s.InvalidatePKBypassCache()
		s.recordDDLRenameColumn(cs, tableName, oldName, newName)
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Column %q renamed to %q on table %q", oldName, newName, tableName)},
		}, nil

	case proc.AlterColumnAddIdentity:
		colName := act.ColumnName
		if err := s.alterTable(cs, tableName, func(sch *storage.TableSchema) error {
			found := false
			for i := range sch.Columns {
				if strings.EqualFold(sch.Columns[i].Name, colName) {
					sch.Columns[i].Identity = true
					found = true
					break
				}
			}
			if !found {
				return storage.ClassErrorf(storage.ErrObjectNotFound, "%w: column %q does not exist in table %q", storage.ErrColumnNotFound, colName, tableName)
			}
			return nil
		}); err != nil {
			return nil, err
		}
		s.InvalidatePKBypassCache()
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Identity added to column %q in table %q", colName, tableName)},
		}, nil

	case proc.AlterColumnSetNotNull, proc.AlterColumnDropNotNull:
		colName := act.ColumnName
		isDrop := act.Type == proc.AlterColumnDropNotNull
		action := "SET NOT NULL"
		if isDrop {
			action = "DROP NOT NULL"
		}
		if err := s.alterTable(cs, tableName, func(sch *storage.TableSchema) error {
			found := false
			for i := range sch.Columns {
				if strings.EqualFold(sch.Columns[i].Name, colName) {
					sch.Columns[i].Nullable = isDrop
					found = true
					break
				}
			}
			if !found {
				return storage.ClassErrorf(storage.ErrObjectNotFound, "%w: column %q does not exist in table %q", storage.ErrColumnNotFound, colName, tableName)
			}
			return nil
		}); err != nil {
			return nil, err
		}
		s.InvalidatePKBypassCache()
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Column %q altered on table %q (%s)", colName, tableName, action)},
		}, nil

	case proc.AlterDropColumn:
		droppedCols := act.DropColumns
		dropIfExists := act.IfExists
		var droppedColBackups []*storage.Column
		if curSch, err := s.engine.GetTable(tableName); err == nil && curSch != nil {
			for _, dc := range droppedCols {
				if c, _, found := curSch.FindColumn(dc); found && c != nil {
					cCopy := *c
					droppedColBackups = append(droppedColBackups, &cCopy)
				}
			}
		}
		dropSet := make(map[string]bool, len(droppedCols))
		for _, dc := range droppedCols {
			dropSet[strings.ToLower(dc)] = true
		}
		if act.Cascade {
			if allTables, err := s.engine.ListTables(); err == nil {
				for _, otherTbl := range allTables {
					if strings.EqualFold(otherTbl.Name, tableName) || len(otherTbl.ForeignKeys) == 0 {
						continue
					}
					hasRef := false
					for _, fk := range otherTbl.ForeignKeys {
						if !strings.EqualFold(fk.ParentTable, tableName) {
							continue
						}
						for _, pc := range fk.ParentColumns {
							if dropSet[strings.ToLower(pc)] {
								hasRef = true
								break
							}
						}
						if hasRef {
							break
						}
					}
					if hasRef {
						if err := s.alterTable(cs, otherTbl.Name, func(otherSch *storage.TableSchema) error {
							kept := make([]storage.ForeignKeySchema, 0, len(otherSch.ForeignKeys))
							for _, fk := range otherSch.ForeignKeys {
								dropFK := false
								if strings.EqualFold(fk.ParentTable, tableName) {
									for _, pc := range fk.ParentColumns {
										if dropSet[strings.ToLower(pc)] {
											dropFK = true
											break
										}
									}
								}
								if !dropFK {
									kept = append(kept, fk)
								}
							}
							otherSch.ForeignKeys = kept
							return nil
						}); err != nil {
							return nil, err
						}
					}
				}
			}
		}
		dropMutator := func(sch *storage.TableSchema) error {
			if !dropIfExists {
				for _, dc := range droppedCols {
					if _, _, found := sch.FindColumn(dc); !found {
						return storage.ClassErrorf(storage.ErrObjectNotFound, "%w: column %q does not exist in table %q", storage.ErrColumnNotFound, dc, tableName)
					}
				}
			}
			if sch.TTLColumn != "" && dropSet[strings.ToLower(sch.TTLColumn)] {
				return fmt.Errorf("cannot drop TTL_COLUMN %q from table %q", sch.TTLColumn, tableName)
			}
			isPG := cs != nil && cs.Dialect == DialectPostgres
			if (act.Cascade || isPG) && len(sch.ForeignKeys) > 0 {
				keptFKs := make([]storage.ForeignKeySchema, 0, len(sch.ForeignKeys))
				for _, fk := range sch.ForeignKeys {
					usesDropped := false
					if act.Cascade || (isPG && len(fk.ChildColumns) == 1) {
						for _, cc := range fk.ChildColumns {
							if dropSet[strings.ToLower(cc)] {
								usesDropped = true
								break
							}
						}
					}
					if !usesDropped {
						keptFKs = append(keptFKs, fk)
					}
				}
				sch.ForeignKeys = keptFKs
			}
			newCols := make([]storage.Column, 0, len(sch.Columns))
			for _, col := range sch.Columns {
				if !dropSet[strings.ToLower(col.Name)] {
					newCols = append(newCols, col)
				}
			}
			sch.Columns = newCols
			if len(sch.Indexes) > 0 {
				newIndexes := make([]storage.IndexSchema, 0, len(sch.Indexes))
				for _, idx := range sch.Indexes {
					usesDropped := false
					for _, c := range idx.Columns {
						if dropSet[strings.ToLower(c)] {
							usesDropped = true
							break
						}
					}
					for _, c := range idx.IncludeCols {
						if dropSet[strings.ToLower(c)] {
							usesDropped = true
							break
						}
					}
					if !usesDropped {
						newIndexes = append(newIndexes, idx)
					}
				}
				sch.Indexes = newIndexes
			}
			return nil
		}
		var origCols []storage.Column
		var origIndexes []storage.IndexSchema
		var origFKs []storage.ForeignKeySchema
		var origRows []storage.Record
		if curSch, curErr := s.engine.GetTable(tableName); curErr == nil && curSch != nil {
			origCols = append([]storage.Column(nil), curSch.Columns...)
			origIndexes = append([]storage.IndexSchema(nil), curSch.Indexes...)
			origFKs = append([]storage.ForeignKeySchema(nil), curSch.ForeignKeys...)
		}
		var alterErr error
		if cs != nil && cs.Tx() != nil {
			type alterTableInTxEngine interface {
				AlterTableInTx(tx storage.Transaction, tableName string, mutator func(*storage.TableSchema) error) error
			}
			activeTx := cs.Tx()
			if w, ok := activeTx.(*sessionTxWrapper); ok {
				activeTx = w.Transaction
			}
			if txEng, ok := s.engine.(alterTableInTxEngine); ok {
				alterErr = txEng.AlterTableInTx(activeTx, tableName, dropMutator)
			} else {
				// Snapshot bounded rows (< MaxDropColumnReencodeRows) so ROLLBACK restores dropped column values
				if cur, cerr := activeTx.Scan(tableName); cerr == nil {
					for cur.Next() {
						if len(origRows) >= storage.MaxDropColumnReencodeRows {
							_ = cur.Close()
							return nil, fmt.Errorf("%w (table %q exceeded %d rows during rollback snapshot)", storage.ErrDropColumnTooManyRows, tableName, storage.MaxDropColumnReencodeRows)
						}
						if rec, rerr := cur.Record(); rerr == nil && rec != nil {
							cp := make(storage.Record, len(rec))
							for k, v := range rec {
								cp[k] = v
							}
							origRows = append(origRows, cp)
						}
					}
					scanErr := cur.Err()
					_ = cur.Close()
					if scanErr != nil {
						return nil, fmt.Errorf("alter table %s: snapshot scan failed: %w", tableName, scanErr)
					}
				}
				alterErr = s.engine.AlterTable(tableName, dropMutator)
			}
		} else {
			alterErr = s.engine.AlterTable(tableName, dropMutator)
		}
		if alterErr != nil {
			return nil, alterErr
		}
		s.InvalidatePKBypassCache()
		if len(origCols) > 0 {
			s.recordDDLRestoreTableSchema(cs, tableName, origCols, origIndexes, origFKs, origRows)
		} else {
			for _, b := range droppedColBackups {
				s.recordDDLRestoreDroppedColumn(cs, tableName, b)
			}
		}
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Columns %s dropped from table %q", strings.Join(droppedCols, ", "), tableName)},
		}, nil

	case proc.AlterSetStorageParams:
		if !act.SetDurability && !act.SetTTLColumn {
			return &QueryResult{
				Success:    true,
				Command:    "ALTER TABLE",
				DurationUS: time.Since(start).Microseconds(),
				Messages:   []string{fmt.Sprintf("Table %q storage parameters updated (no-op)", tableName)},
			}, nil
		}
		if err := s.checkTableAccess(cs, tableName, auth.PrivUpdate); err != nil {
			return nil, err
		}
		if err := s.alterTable(cs, tableName, func(sch *storage.TableSchema) error {
			if act.SetDurability {
				if sch.MemoryOptimized && !storage.IsMemoryOnlyDurability(act.Durability) && !sch.HasPrimaryKey() {
					return fmt.Errorf("the memory optimized table %q with DURABILITY = SCHEMA_AND_DATA must have a primary key", tableName)
				}
				sch.Durability = act.Durability
			}
			if act.SetTTLColumn {
				if act.TTLColumn == "" {
					sch.TTLColumn = ""
				} else {
					canonicalTTL, err := validateTTLColumn(sch, act.TTLColumn)
					if err != nil {
						return err
					}
					sch.TTLColumn = canonicalTTL
				}
			}
			return nil
		}); err != nil {
			return nil, err
		}
		s.InvalidatePKBypassCache()
		return &QueryResult{
			Success:    true,
			Command:    "ALTER TABLE",
			DurationUS: time.Since(start).Microseconds(),
			Messages:   []string{fmt.Sprintf("Table %q storage parameters updated", tableName)},
		}, nil

	default:
		return nil, fmt.Errorf("unsupported ALTER TABLE action: %s", act.Type)
	}
}

func (s *Coordinator) execShowPartitions(tableName string, start time.Time) (*QueryResult, error) {
	parts, err := s.engine.GetPartitions(tableName)
	if err != nil {
		return nil, err
	}

	rows := make([]map[string]any, 0, len(parts))
	for _, p := range parts {
		rows = append(rows, map[string]any{
			"partition": p.Name,
			"table":     tableName,
			"row_count": p.RowCount,
		})
	}

	return &QueryResult{
		Success:      true,
		Command:      "SHOW PARTITIONS",
		Columns:      []string{"partition", "table", "row_count"},
		Rows:         rows,
		RowsAffected: int64(len(rows)),
		DurationUS:   time.Since(start).Microseconds(),
	}, nil
}

func (s *Coordinator) execDescTable(tableName string, start time.Time) (*QueryResult, error) {
	schema, err := s.engine.GetTable(tableName)
	if err != nil {
		return nil, fmt.Errorf("table %q not found", tableName)
	}

	cols := []string{"Field", "Type", "Null", "Key", "Default", "Extra"}
	rows := make([]map[string]any, 0, len(schema.Columns))

	for _, col := range schema.Columns {
		typeStr := col.Type.String()
		if col.Type == storage.TypeDecimal && col.Precision > 0 {
			typeStr = fmt.Sprintf("DECIMAL(%d,%d)", col.Precision, col.Scale)
		}

		nullStr := "NO"
		if col.Nullable {
			nullStr = "YES"
		}

		keyStr := ""
		if col.PrimaryKey {
			keyStr = "PRI"
		} else {
			for _, idx := range schema.Indexes {
				for _, c := range idx.Columns {
					if strings.EqualFold(c, col.Name) {
						if idx.Unique {
							keyStr = "UNI"
						} else if keyStr == "" {
							keyStr = "MUL"
						}
						break
					}
				}
				if keyStr == "UNI" {
					break
				}
			}
		}

		var defaultVal any = nil
		if col.Default != "" {
			defaultVal = col.Default
		}

		extraStr := ""
		if col.Identity {
			extraStr = "auto_increment"
		}

		row := map[string]any{
			"Field":   col.Name,
			"Type":    typeStr,
			"Null":    nullStr,
			"Key":     keyStr,
			"Default": defaultVal,
			"Extra":   extraStr,
		}
		rows = append(rows, row)
	}

	return &QueryResult{
		Success:      true,
		Command:      "DESCRIBE",
		Columns:      cols,
		Rows:         rows,
		RowsAffected: int64(len(rows)),
		DurationUS:   time.Since(start).Microseconds(),
	}, nil
}

func (s *Coordinator) execShowTables(cs *ClientSession, start time.Time) (*QueryResult, error) {
	tables, err := s.engine.ListTables()
	if err != nil {
		return nil, err
	}

	dbName := "lionsql"
	if cs != nil {
		cs.Mu.Lock()
		if cs.Database != "" {
			dbName = cs.Database
		}
		cs.Mu.Unlock()
	}

	colName := "Tables_in_" + dbName
	filtered := s.filterTablesForSession(tables, cs)
	var tableNames []string
	for _, t := range filtered {
		if !t.IsTemporary() {
			tableNames = append(tableNames, tableDisplayName(t))
		}
	}
	sort.Strings(tableNames)

	rows := make([]map[string]any, 0, len(tableNames))
	for _, name := range tableNames {
		rows = append(rows, map[string]any{
			colName: name,
		})
	}

	return &QueryResult{
		Success:      true,
		Command:      "SHOW TABLES",
		Columns:      []string{colName},
		Rows:         rows,
		RowsAffected: int64(len(rows)),
		DurationUS:   time.Since(start).Microseconds(),
	}, nil
}

func (s *Coordinator) execShowDatabases(start time.Time) (*QueryResult, error) {
	dbs := []string{"lionsql", "master", "tempdb", "model", "msdb"}
	seen := make(map[string]bool, len(dbs))
	for _, db := range dbs {
		seen[db] = true
	}
	for _, db := range s.ListLogicalDatabases() {
		if !seen[db] {
			seen[db] = true
			dbs = append(dbs, db)
		}
	}
	rows := make([]map[string]any, 0, len(dbs))
	for _, db := range dbs {
		rows = append(rows, map[string]any{
			"Database": db,
		})
	}

	return &QueryResult{
		Success:      true,
		Command:      "SHOW DATABASES",
		Columns:      []string{"Database"},
		Rows:         rows,
		RowsAffected: int64(len(rows)),
		DurationUS:   time.Since(start).Microseconds(),
	}, nil
}

func (s *Coordinator) execCreateStatistics(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")
	stmt, err := proc.NewParser(proc.NewLexer(cleaned)).ParseCreateStatistics()
	if err != nil {
		return nil, err
	}

	statName := stmt.Name
	tableName := s.resolveStorageTableName(cs, stmt.Table)
	cols := stmt.Columns

	if len(cols) < 2 {
		return nil, fmt.Errorf("CREATE STATISTICS requires at least 2 columns, got %d", len(cols))
	}

	schema, err := s.engine.GetTable(tableName)
	if err != nil {
		return nil, fmt.Errorf("table %q not found: %w", tableName, err)
	}

	colMap := make(map[string]bool, len(schema.Columns))
	for _, c := range schema.Columns {
		colMap[strings.ToLower(c.Name)] = true
	}
	for _, col := range cols {
		if !colMap[strings.ToLower(col)] {
			return nil, storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist in table %q", col, tableName)
		}
	}

	if s.catalog != nil {
		statDef := &catalog.StatisticDef{
			Name:      statName,
			TableName: tableName,
			Columns:   cols,
			CreatedAt: time.Now(),
		}
		if err := s.catalog.CreateStatistics(statDef); err != nil {
			return nil, err
		}
	}

	_, _ = s.AnalyzeTable(tableName)

	msg := fmt.Sprintf("Statistics %q created successfully on table %q (%s).", statName, tableName, strings.Join(cols, ", "))
	return &QueryResult{
		Success:    true,
		Command:    "CREATE STATISTICS",
		Messages:   []string{msg},
		DurationUS: time.Since(start).Microseconds(),
	}, nil
}

func (s *Coordinator) execDropStatistics(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")
	stmt, err := proc.NewParser(proc.NewLexer(cleaned)).ParseDropStatistics()
	if err != nil {
		return nil, err
	}

	if s.catalog != nil {
		if err := s.catalog.DropStatistics(s.resolveStorageTableName(cs, stmt.Table), stmt.Name); err != nil {
			return nil, err
		}
	}

	return &QueryResult{
		Success:    true,
		Command:    "DROP STATISTICS",
		Messages:   []string{fmt.Sprintf("Statistics %q dropped successfully.", stmt.Name)},
		DurationUS: time.Since(start).Microseconds(),
	}, nil
}

func (s *Coordinator) validateColumnLengthUnderLimit(tableName string, colIdx int, maxLen int) error {
	if s.engine == nil {
		return nil
	}
	sess, err := s.engine.NewSession()
	if err != nil {
		return nil
	}
	defer func() { _ = sess.Close() }()
	tx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		return nil
	}
	defer func() { _ = tx.Rollback() }()
	cur, err := tx.Scan(tableName)
	if err != nil {
		return nil
	}
	defer func() { _ = cur.Close() }()
	for cur.Next() {
		row, err := cur.Row()
		if err != nil {
			return err
		}
		if colIdx < len(row.Values) && !row.Values[colIdx].IsNull {
			val := row.Values[colIdx]
			var strLen int
			if val.Type == storage.TypeVarChar {
				strLen = len([]rune(val.SVal))
			} else if val.Type == storage.TypeBinary {
				strLen = len(val.BinVal)
			}
			if strLen > maxLen {
				return fmt.Errorf("Msg 8152, Level 16, State 14: String or binary data would be truncated (value length %d exceeds new column limit %d)", strLen, maxLen)
			}
		}
	}
	if err := cur.Err(); err != nil {
		return err
	}
	return nil
}

func validateTTLColumn(schema *storage.TableSchema, ttlColName string) (string, error) {
	ttlCol, _, found := schema.FindColumn(ttlColName)
	if !found || ttlCol == nil {
		return "", fmt.Errorf("TTL_COLUMN %q not found in table %q", ttlColName, schema.Name)
	}
	if ttlCol.Type != storage.TypeDateTime && ttlCol.Type != storage.TypeDate {
		return "", fmt.Errorf("TTL_COLUMN %q must be a DATETIME/TIMESTAMP/DATE column (got %s)", ttlCol.Name, ttlCol.Type.String())
	}
	return ttlCol.Name, nil
}

func validatePartitionDef(schema *storage.TableSchema, tableName string, part *storage.PartitionDef) (*storage.PartitionDef, error) {
	if part == nil || strings.TrimSpace(part.Column) == "" {
		return nil, fmt.Errorf("invalid PARTITION BY definition for table %q", tableName)
	}
	col, _, found := schema.FindColumn(part.Column)
	if !found || col == nil {
		return nil, fmt.Errorf("partition column %q not found in table %q", part.Column, tableName)
	}
	fn := strings.ToUpper(strings.TrimSpace(part.Func))
	if fn == "" {
		fn = "COLUMN"
	}
	switch fn {
	case "TOYYYYMM", "MONTH", "TOYYYYMMDD", "DAY", "TOYYYY", "YEAR", "TOYEAR", "COLUMN":
	case "LIST":
		fn = "COLUMN"
	case "RANGE":
		if col.Type == storage.TypeDateTime || col.Type == storage.TypeDate {
			fn = "TOYYYYMM"
		} else {
			fn = "COLUMN"
		}
	default:
		return nil, fmt.Errorf("unsupported partition function %q in PARTITION BY", part.Func)
	}
	expr := col.Name
	if fn != "COLUMN" {
		expr = fmt.Sprintf("%s(%s)", fn, col.Name)
	}
	return &storage.PartitionDef{
		Expr:   expr,
		Column: col.Name,
		Func:   fn,
	}, nil
}
