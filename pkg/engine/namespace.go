package engine

import (
	"fmt"
	"sort"
	"strings"

	"lionsql/pkg/catalog"
	"lionsql/pkg/planner"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// isDefaultLogicalDB reports whether db is a built-in default database whose tables
// remain unprefixed for 100% backward compatibility with existing catalogs and SLT suites.
func isDefaultLogicalDB(db string) bool {
	switch strings.ToLower(strings.TrimSpace(db)) {
	case "", "master", "lionsql", "postgres", "default":
		return true
	default:
		return false
	}
}

func isEphemeralOrInternalTable(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.HasPrefix(lower, "#") ||
		strings.HasPrefix(lower, "@") ||
		strings.HasPrefix(lower, "__temp_") ||
		strings.HasPrefix(lower, "__sys_") ||
		strings.HasPrefix(lower, "__var_") ||
		strings.HasPrefix(lower, "__dt_") ||
		strings.HasPrefix(lower, "__db_")
}

func (s *Coordinator) hydrateLogicalDatabases() {
	if s == nil || s.engine == nil {
		return
	}
	tables, err := s.engine.ListTables()
	if err != nil {
		return
	}
	s.logicalDBsMu.Lock()
	defer s.logicalDBsMu.Unlock()
	for _, t := range tables {
		if t.Database != "" && !isDefaultLogicalDB(t.Database) {
			s.logicalDBs[strings.ToLower(t.Database)] = true
		}
	}
}

// CreateLogicalDatabase registers a logical database namespace for CREATE DATABASE.
func (s *Coordinator) CreateLogicalDatabase(rawName string, ifNotExists bool) error {
	dbName := strings.ToLower(cleanIdentifier(rawName))
	if dbName == "" {
		return fmt.Errorf("invalid database name %q", rawName)
	}
	if isDefaultLogicalDB(dbName) {
		if ifNotExists {
			return nil
		}
		return storage.ClassErrorf(storage.ErrObjectAlreadyExists, "database %q already exists", dbName)
	}
	s.logicalDBsMu.Lock()
	defer s.logicalDBsMu.Unlock()
	if s.logicalDBs[dbName] {
		if ifNotExists {
			return nil
		}
		return storage.ClassErrorf(storage.ErrObjectAlreadyExists, "database %q already exists", dbName)
	}
	s.logicalDBs[dbName] = true
	return nil
}

// DropLogicalDatabase removes all tables belonging to dbName and unregisters the logical database.
func (s *Coordinator) DropLogicalDatabase(rawName string, ifExists bool) error {
	dbName := strings.ToLower(cleanIdentifier(rawName))
	if dbName == "" {
		return fmt.Errorf("invalid database name %q", rawName)
	}
	if isDefaultLogicalDB(dbName) {
		return fmt.Errorf("cannot drop system database %q", dbName)
	}
	s.logicalDBsMu.Lock()
	exists := s.logicalDBs[dbName]
	if !exists {
		s.logicalDBsMu.Unlock()
		if ifExists {
			return nil
		}
		return storage.ClassErrorf(storage.ErrObjectNotFound, "database %q does not exist", dbName)
	}
	delete(s.logicalDBs, dbName)
	s.logicalDBsMu.Unlock()

	if s.engine != nil {
		if tables, err := s.engine.ListTables(); err == nil {
			var remaining []*storage.TableSchema
			for _, t := range tables {
				if t == nil {
					continue
				}
				lowerName := strings.ToLower(t.Name)
				if strings.EqualFold(t.Database, dbName) {
					remaining = append(remaining, t)
					if s.catalog != nil {
						for _, trg := range s.catalog.GetTableTriggers(t.Name) {
							_ = s.catalog.DropTrigger(trg.Name)
							if s.executor != nil {
								s.executor.UnregisterTrigger(trg.Name)
							}
						}
						for _, col := range t.Columns {
							seqName := fmt.Sprintf("%s_%s_seq", lowerName, strings.ToLower(col.Name))
							_ = s.catalog.DropSequence(seqName, true)
						}
					}
				}
			}

			// Drop child tables before parent tables across passes to respect FK dependencies.
			for len(remaining) > 0 {
				var next []*storage.TableSchema
				progress := false
				for _, t := range remaining {
					if err := s.engine.DropTable(t.Name); err == nil {
						progress = true
					} else {
						next = append(next, t)
					}
				}
				if !progress {
					break
				}
				remaining = next
			}
			// Break any cyclic or cross-referenced FKs within the dropped database and drop remaining tables.
			for _, t := range remaining {
				_ = s.engine.AlterTable(t.Name, func(sch *storage.TableSchema) error {
					sch.ForeignKeys = nil
					return nil
				})
			}
			for _, t := range remaining {
				s.DropTableIdentity(t.Name)
				_ = s.engine.DropTable(t.Name)
			}
			for _, v := range s.catalog.ListViews() {
				if strings.EqualFold(v.Database, dbName) {
					_ = s.catalog.DropView(v.Name)
				}
			}
		}
	}
	s.InvalidatePKBypassCache()
	s.schemaVersion.Add(1)
	return nil
}

// IsLogicalDatabase reports whether dbName has been registered via CREATE DATABASE.
func (s *Coordinator) IsLogicalDatabase(dbName string) bool {
	if s == nil || dbName == "" {
		return false
	}
	s.logicalDBsMu.RLock()
	defer s.logicalDBsMu.RUnlock()
	return s.logicalDBs[strings.ToLower(strings.TrimSpace(dbName))]
}

func (s *Coordinator) activeLogicalDB(cs *ClientSession) string {
	if cs == nil {
		return ""
	}
	db := cs.GetDatabase()
	if db == "" || isDefaultLogicalDB(db) {
		return ""
	}
	if s.IsLogicalDatabase(db) {
		return strings.ToLower(db)
	}
	return ""
}

// resolveLogicalTable resolves a SQL table identifier against the active logical database context
// (or explicit 3-tier db.schema.table prefix) into (db, schema, displayName, storageName).
// Default databases and unregistered virtual databases pass through unchanged for 100% backward compatibility.
func (s *Coordinator) resolveLogicalTable(cs *ClientSession, rawIdent string) (db, schema, displayName, storageName string) {
	trimmed := strings.TrimSpace(rawIdent)
	if trimmed == "" || isEphemeralOrInternalTable(trimmed) {
		return "", "", trimmed, trimmed
	}

	parts := sqlutil.SplitTopLevel(trimmed, '.')
	var explicitDB, explicitSchema, tblPart string
	switch {
	case len(parts) >= 3:
		explicitDB = cleanIdentifier(parts[len(parts)-3])
		explicitSchema = cleanIdentifier(parts[len(parts)-2])
		tblPart = cleanIdentifier(parts[len(parts)-1])
	case len(parts) == 2:
		explicitSchema = cleanIdentifier(parts[0])
		tblPart = cleanIdentifier(parts[1])
	default:
		tblPart = cleanIdentifier(parts[0])
	}

	if tblPart == "" || isEphemeralOrInternalTable(tblPart) {
		return "", "", trimmed, trimmed
	}
	switch strings.ToLower(explicitSchema) {
	case "sys", "information_schema", "pg_catalog", "system":
		vName := strings.ToLower(explicitSchema) + "." + tblPart
		return "", strings.ToLower(explicitSchema), tblPart, vName
	}
	if s != nil && s.isVirtualCatalogTable(trimmed) {
		return "", "", trimmed, trimmed
	}

	targetDB := ""
	if explicitDB != "" {
		if !isDefaultLogicalDB(explicitDB) && s.IsLogicalDatabase(explicitDB) {
			targetDB = strings.ToLower(explicitDB)
		}
	} else {
		targetDB = s.activeLogicalDB(cs)
	}

	if targetDB == "" {
		if explicitDB != "" && isDefaultLogicalDB(explicitDB) {
			return "", "", tblPart, tblPart
		}
		return "", "", tblPart, rawIdent
	}

	normSchema := strings.ToLower(explicitSchema)
	if normSchema == "" || normSchema == "public" {
		normSchema = "dbo"
	}
	storageName = "__db_" + targetDB + "_" + normSchema + "_" + strings.ToLower(tblPart)
	return targetDB, normSchema, tblPart, storageName
}

// ResolveTableInActiveDB resolves rawIdent against an explicit active logical database name
// for contexts (such as the VDBE VM) that only hold the session's active database string.
func ResolveTableInActiveDB(activeDB, rawIdent string) string {
	trimmed := strings.TrimSpace(rawIdent)
	if trimmed == "" || isEphemeralOrInternalTable(trimmed) {
		return ""
	}
	parts := sqlutil.SplitTopLevel(trimmed, '.')
	if len(parts) < 3 && isDefaultLogicalDB(activeDB) {
		return ""
	}
	var explicitDB, explicitSchema, tblPart string
	switch {
	case len(parts) >= 3:
		explicitDB = cleanIdentifier(parts[len(parts)-3])
		explicitSchema = cleanIdentifier(parts[len(parts)-2])
		tblPart = cleanIdentifier(parts[len(parts)-1])
	case len(parts) == 2:
		explicitSchema = cleanIdentifier(parts[0])
		tblPart = cleanIdentifier(parts[1])
	default:
		tblPart = cleanIdentifier(parts[0])
	}
	if tblPart == "" || isEphemeralOrInternalTable(tblPart) {
		return ""
	}
	switch strings.ToLower(explicitSchema) {
	case "sys", "information_schema", "pg_catalog", "system":
		return ""
	}
	targetDB := strings.ToLower(strings.TrimSpace(activeDB))
	if explicitDB != "" {
		if isDefaultLogicalDB(explicitDB) {
			return ""
		}
		targetDB = strings.ToLower(explicitDB)
	}
	normSchema := strings.ToLower(explicitSchema)
	if normSchema == "" || normSchema == "public" {
		normSchema = "dbo"
	}
	return "__db_" + targetDB + "_" + normSchema + "_" + strings.ToLower(tblPart)
}

// resolveStorageTableName returns the physical storage table name for rawIdent in cs's database context.
func (s *Coordinator) resolveStorageTableName(cs *ClientSession, rawIdent string) string {
	_, _, _, storageName := s.resolveLogicalTable(cs, rawIdent)
	return storageName
}

// resolveSequence resolves a sequence name against cs's active logical database
// (e.g. "__db_<db>_dbo_<seq>"), falling back to the normalized name for default/global sequences.
func (s *Coordinator) resolveSequence(cs *ClientSession, rawSeq string) (string, *catalog.SequenceDef, error) {
	resolvedRaw, synErr := s.resolveSynonymTarget(cs, rawSeq)
	if synErr != nil {
		return rawSeq, nil, synErr
	}
	cleanName := sqlutil.NormalizeSequenceName(resolvedRaw)
	if s == nil || s.catalog == nil {
		return cleanName, nil, fmt.Errorf("catalog not initialized")
	}
	if cs != nil {
		if resolved := s.resolveStorageTableName(cs, cleanName); resolved != "" && resolved != cleanName {
			if seq, err := s.catalog.GetSequence(resolved); err == nil {
				return resolved, seq, nil
			}
		}
	}
	seq, err := s.catalog.GetSequence(cleanName)
	return cleanName, seq, err
}

func (s *Coordinator) resolveSynonymDefaultTable(resolvedTarget, target, displayName, storageName string) string {
	if resolvedTarget == target || storageName != resolvedTarget || displayName == "" || displayName == storageName {
		return storageName
	}
	lowerStorage := strings.ToLower(storageName)
	if (strings.HasPrefix(lowerStorage, "dbo.") || strings.HasPrefix(lowerStorage, "public.")) && s.engine != nil {
		if _, dErr := s.engine.GetTable(displayName); dErr == nil {
			return displayName
		}
	}
	return storageName
}

// rewriteQueryInfoTableNames maps table references in qInfo to their logical database storage names
// while preserving implicit table aliases so qualified column references (e.g. "users.id") remain valid.
func (s *Coordinator) rewriteQueryInfoTableNames(cs *ClientSession, qInfo *planner.QueryInfo) error {
	if s == nil || qInfo == nil {
		return nil
	}
	if (qInfo.TableName != "" || qInfo.RawTableName != "") && !strings.Contains(qInfo.TableName, "(") {
		target := qInfo.RawTableName
		if target == "" {
			target = qInfo.TableName
		}
		resolvedTarget, synErr := s.resolveSynonymTarget(cs, target)
		if synErr != nil {
			return synErr
		}
		_, _, origDisplay, _ := s.resolveLogicalTable(cs, target)
		_, _, displayName, storageName := s.resolveLogicalTable(cs, resolvedTarget)
		storageName = s.resolveSynonymDefaultTable(resolvedTarget, target, displayName, storageName)
		if storageName != qInfo.TableName {
			if qInfo.TableAlias == "" {
				if resolvedTarget != target && origDisplay != "" {
					qInfo.TableAlias = origDisplay
				} else if displayName != "" {
					qInfo.TableAlias = displayName
				}
			}
			qInfo.TableName = storageName
		}
	}
	rewriteJoin := func(j *planner.JoinInfo) error {
		if j == nil || (j.Table == "" && j.RawTable == "") {
			return nil
		}
		target := j.RawTable
		if target == "" {
			target = j.Table
		}
		resolvedTarget, synErr := s.resolveSynonymTarget(cs, target)
		if synErr != nil {
			return synErr
		}
		_, _, origDisplay, _ := s.resolveLogicalTable(cs, target)
		_, _, displayName, storageName := s.resolveLogicalTable(cs, resolvedTarget)
		storageName = s.resolveSynonymDefaultTable(resolvedTarget, target, displayName, storageName)
		if storageName != j.Table {
			if j.Alias == "" {
				if resolvedTarget != target && origDisplay != "" {
					j.Alias = origDisplay
				} else if displayName != "" {
					j.Alias = displayName
				}
			}
			j.Table = storageName
		}
		return nil
	}
	if err := rewriteJoin(qInfo.Join); err != nil {
		return err
	}
	for _, j := range qInfo.Joins {
		if err := rewriteJoin(j); err != nil {
			return err
		}
	}
	return nil
}

// ListLogicalDatabases returns a sorted list of user-created logical databases.
func (s *Coordinator) ListLogicalDatabases() []string {
	if s == nil {
		return nil
	}
	s.logicalDBsMu.RLock()
	defer s.logicalDBsMu.RUnlock()
	if len(s.logicalDBs) == 0 {
		return nil
	}
	dbs := make([]string, 0, len(s.logicalDBs))
	for db := range s.logicalDBs {
		dbs = append(dbs, db)
	}
	sort.Strings(dbs)
	return dbs
}

// tableDisplayName returns the user-facing logical table name for metadata views.
func tableDisplayName(t *storage.TableSchema) string {
	if t == nil {
		return ""
	}
	if (t.Database != "" || strings.HasPrefix(t.Name, "__db_")) && t.DisplayName != "" {
		return t.DisplayName
	}
	return t.Name
}

// filterTablesForSession filters storage tables to the session's active logical database
// and projects DisplayName onto Name (and FK/Index table references) for clean metadata presentation.
func (s *Coordinator) filterTablesForSession(tables []*storage.TableSchema, cs *ClientSession) []*storage.TableSchema {
	curDB := s.activeLogicalDB(cs)
	filtered := make([]*storage.TableSchema, 0, len(tables))
	physToDisp := make(map[string]string, len(tables))
	for _, t := range tables {
		if t == nil {
			continue
		}
		if strings.HasPrefix(t.Name, "__tombstone_") || strings.HasPrefix(t.Name, "__temp_tombstone_") {
			continue
		}
		if cs != nil {
			if shadow := cs.GetShadowCatalog(); shadow != nil && shadow.IsTableDropped(t.Name) {
				continue
			}
		}
		if !strings.EqualFold(t.Database, curDB) {
			continue
		}
		disp := tableDisplayName(t)
		if disp != "" {
			physToDisp[strings.ToLower(t.Name)] = disp
		}
		filtered = append(filtered, t)
	}
	for i, t := range filtered {
		disp := tableDisplayName(t)
		needsCopy := (disp != "" && disp != t.Name) || (curDB != "" && (len(t.ForeignKeys) > 0 || len(t.Indexes) > 0))
		if !needsCopy {
			continue
		}
		cp := *t
		if disp != "" {
			cp.Name = disp
		}
		if len(t.ForeignKeys) > 0 {
			fks := make([]storage.ForeignKeySchema, len(t.ForeignKeys))
			for j, fk := range t.ForeignKeys {
				if d, ok := physToDisp[strings.ToLower(fk.ParentTable)]; ok {
					fk.ParentTable = d
				}
				if d, ok := physToDisp[strings.ToLower(fk.ChildTable)]; ok {
					fk.ChildTable = d
				}
				fks[j] = fk
			}
			cp.ForeignKeys = fks
		}
		if len(t.Indexes) > 0 && disp != "" {
			idxs := make([]storage.IndexSchema, len(t.Indexes))
			for j, idx := range t.Indexes {
				idx.TableName = disp
				idxs[j] = idx
			}
			cp.Indexes = idxs
		}
		filtered[i] = &cp
	}
	return filtered
}
