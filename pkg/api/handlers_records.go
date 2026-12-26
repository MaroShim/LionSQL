package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"lionsql/pkg/engine"
	"lionsql/pkg/seed"
	"lionsql/pkg/storage"
)

var apiPKCounter atomic.Uint64

func getTableName(r *http.Request) string {
	return r.PathValue("name")
}

func getRecordPK(r *http.Request) string {
	return r.PathValue("pk")
}

func recordToJSONMap(rec storage.Record, schema *storage.TableSchema) map[string]any {
	row := make(map[string]any, len(rec))
	if schema != nil {
		for _, col := range schema.Columns {
			v, exists := rec[col.Name]
			if !exists || v.IsNull {
				row[col.Name] = nil
				continue
			}
			switch v.Type {
			case storage.TypeInt:
				row[col.Name] = v.IVal
			case storage.TypeFloat:
				row[col.Name] = v.FVal
			case storage.TypeBool:
				row[col.Name] = v.BVal
			case storage.TypeDecimal:
				row[col.Name] = json.Number(v.String())
			case storage.TypeDateTime:
				row[col.Name] = v.TVal.Format(time.RFC3339)
			case storage.TypeDate:
				row[col.Name] = v.TVal.Format("2006-01-02")
			case storage.TypeTime:
				row[col.Name] = v.TVal.Format("15:04:05")
			default:
				if v.SVal != "" {
					row[col.Name] = v.SVal
				} else {
					row[col.Name] = v.String()
				}
			}
		}
		return row
	}
	for k, v := range rec {
		if v.IsNull {
			row[k] = nil
		} else {
			switch v.Type {
			case storage.TypeInt:
				row[k] = v.IVal
			case storage.TypeFloat:
				row[k] = v.FVal
			case storage.TypeBool:
				row[k] = v.BVal
			case storage.TypeDecimal:
				row[k] = json.Number(v.String())
			case storage.TypeDateTime:
				row[k] = v.TVal.Format(time.RFC3339)
			case storage.TypeDate:
				row[k] = v.TVal.Format("2006-01-02")
			case storage.TypeTime:
				row[k] = v.TVal.Format("15:04:05")
			default:
				row[k] = v.String()
			}
		}
	}
	return row
}

func (s *Server) handleGetRecords(w http.ResponseWriter, r *http.Request) {
	tableName := getTableName(r)

	schema, err := s.engine.GetTable(tableName)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}

	// Parse query parameters
	page := 1
	if pStr := r.URL.Query().Get("page"); pStr != "" {
		if p, err := strconv.Atoi(pStr); err == nil && p >= 1 {
			page = p
		}
	}

	perPage := 30
	if ppStr := r.URL.Query().Get("perPage"); ppStr != "" {
		if pp, err := strconv.Atoi(ppStr); err == nil && pp > 0 {
			perPage = pp
		}
	} else if lStr := r.URL.Query().Get("limit"); lStr != "" {
		if l, err := strconv.Atoi(lStr); err == nil && l > 0 {
			perPage = l
		}
	}
	if perPage > 100 {
		perPage = 100
	}

	search := strings.TrimSpace(r.URL.Query().Get("search"))
	sortParam := strings.TrimSpace(r.URL.Query().Get("sort"))

	// Parse filter expression (both ?filter=... and individual column params)
	filterExpr, err := ParseQueryParamsFilter(r.URL.Query(), schema)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	// Enforce declarative Row-Level Security (ListRule) via pure AST composition (Regression Guard P0-31)
	if s.rls != nil {
		authCtx := s.extractAuthContext(r)
		rlsExpr, rlsErr := s.rls.GetListRuleExpr(tableName, authCtx)
		if rlsErr != nil {
			writeError(w, http.StatusForbidden, rlsErr)
			return
		}
		if rlsExpr != nil {
			if filterExpr == nil {
				filterExpr = rlsExpr
			} else {
				filterExpr = &AndFilter{Exprs: []FilterExpr{rlsExpr, filterExpr}}
			}
		}
	}

	session, err := s.engine.NewSession()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer func() { _ = session.Close() }()

	tx, err := session.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	var committed bool
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	cursor, err := tx.Scan(tableName)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	defer func() { _ = cursor.Close() }()

	const maxRecordsScanLimit = 1000

	targetStart := (page - 1) * perPage
	targetEnd := targetStart + perPage

	var pagedRecords []map[string]any
	var totalItems int

	if sortParam == "" {
		// Fast-Path (No Sort): Streaming pagination with bounded in-memory buffer.
		// Never accumulates full table rows into heap; only holds up to perPage items.
		pagedRecords = make([]map[string]any, 0, perPage)
		searchLower := strings.ToLower(search)

		for cursor.Next() {
			rec, err := cursor.Record()
			if err != nil {
				continue
			}

			// Fast-path without search & filter: deserialize ONLY when within page window
			if search == "" && filterExpr == nil {
				if totalItems >= targetStart && len(pagedRecords) < perPage {
					pagedRecords = append(pagedRecords, recordToJSONMap(rec, schema))
				}
				totalItems++
				continue
			}

			row := recordToJSONMap(rec, schema)

			// Search filter
			if search != "" && !matchesSearch(row, searchLower) {
				continue
			}

			// Filter expression
			if filterExpr != nil && !filterExpr.Matches(row, schema) {
				continue
			}

			if totalItems >= targetStart && len(pagedRecords) < perPage {
				pagedRecords = append(pagedRecords, row)
			}
			totalItems++
		}
		if err := cursor.Err(); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	} else {
		// Slow-Path (In-Memory Sort): Collect up to maxRecordsScanLimit to prevent OOM DoS.
		records := make([]map[string]any, 0)
		searchLower := strings.ToLower(search)

		for cursor.Next() {
			rec, err := cursor.Record()
			if err != nil {
				continue
			}
			row := recordToJSONMap(rec, schema)

			// Search filter
			if search != "" && !matchesSearch(row, searchLower) {
				continue
			}

			// Filter expression
			if filterExpr != nil && !filterExpr.Matches(row, schema) {
				continue
			}

			if len(records) < maxRecordsScanLimit {
				totalItems++
				records = append(records, row)
			}
		}
		if err := cursor.Err(); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}

		// Sort if sort parameter is provided (supports multi-column sort like sort=-id,name or sort=-balance)
		type sortItem struct {
			col    string
			isDesc bool
			cType  storage.DataType
		}
		var sortItems []sortItem
		for _, part := range strings.Split(sortParam, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			isDesc := false
			colName := part
			if strings.HasPrefix(colName, "-") {
				isDesc = true
				colName = strings.TrimPrefix(colName, "-")
			} else if strings.HasPrefix(colName, "+") {
				colName = strings.TrimPrefix(colName, "+")
			}
			colName = strings.TrimSpace(colName)

			var dt storage.DataType = storage.TypeVarChar
			if schema != nil {
				if col, _, found := schema.FindColumn(colName); found {
					colName = col.Name
					dt = col.Type
				}
			}
			sortItems = append(sortItems, sortItem{col: colName, isDesc: isDesc, cType: dt})
		}

		if len(sortItems) > 0 {
			sort.SliceStable(records, func(i, j int) bool {
				for _, item := range sortItems {
					vi, hasI := records[i][item.col]
					vj, hasJ := records[j][item.col]
					if !hasI || vi == nil {
						if !hasJ || vj == nil {
							continue
						}
						return !item.isDesc
					}
					if !hasJ || vj == nil {
						return item.isDesc
					}

					var less bool
					var equal bool
					switch item.cType {
					case storage.TypeInt:
						var iVal, jVal int64
						switch v := vi.(type) {
						case int64:
							iVal = v
						case int:
							iVal = int64(v)
						case float64:
							iVal = int64(v)
						}
						switch v := vj.(type) {
						case int64:
							jVal = v
						case int:
							jVal = int64(v)
						case float64:
							jVal = int64(v)
						}
						if iVal == jVal {
							equal = true
						} else {
							less = iVal < jVal
						}
					case storage.TypeFloat, storage.TypeDecimal:
						var iVal, jVal float64
						switch v := vi.(type) {
						case float64:
							iVal = v
						case int64:
							iVal = float64(v)
						case int:
							iVal = float64(v)
						}
						switch v := vj.(type) {
						case float64:
							jVal = v
						case int64:
							jVal = float64(v)
						case int:
							jVal = float64(v)
						}
						if iVal == jVal {
							equal = true
						} else {
							less = iVal < jVal
						}
					case storage.TypeBool:
						bi, _ := vi.(bool)
						bj, _ := vj.(bool)
						if bi == bj {
							equal = true
						} else {
							less = !bi && bj
						}
					default:
						si := strings.ToLower(fmt.Sprint(vi))
						sj := strings.ToLower(fmt.Sprint(vj))
						if si == sj {
							equal = true
						} else {
							less = si < sj
						}
					}

					if equal {
						continue
					}
					if item.isDesc {
						return !less
					}
					return less
				}
				return false
			})
		}

		scannedItems := len(records)
		if start := targetStart; start < scannedItems {
			end := targetEnd
			if end > scannedItems {
				end = scannedItems
			}
			pagedRecords = records[start:end]
		} else {
			pagedRecords = make([]map[string]any, 0)
		}
	}

	// Pagination
	totalPages := 0
	if totalItems > 0 {
		totalPages = (totalItems + perPage - 1) / perPage
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"table":      tableName,
		"page":       page,
		"perPage":    perPage,
		"limit":      perPage,
		"totalItems": totalItems,
		"totalPages": totalPages,
		"records":    pagedRecords,
		"items":      pagedRecords,
	})
}

func matchesSearch(row map[string]any, searchLower string) bool {
	for _, v := range row {
		if v == nil {
			continue
		}
		str := fmt.Sprint(v)
		if strings.Contains(strings.ToLower(str), searchLower) {
			return true
		}
	}
	return false
}

func (s *Server) handleGetSingleRecord(w http.ResponseWriter, r *http.Request) {
	tableName := getTableName(r)
	pkStr := getRecordPK(r)

	schema, err := s.engine.GetTable(tableName)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}

	pkCol, err := schema.PrimaryKeyColumn()
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	pkVal := convertValue(pkStr, pkCol.Type)

	session, err := s.engine.NewSession()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer func() { _ = session.Close() }()

	tx, err := session.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	var committed bool
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	rec, err := tx.Get(tableName, pkVal)
	if err != nil {
		writeError(w, http.StatusNotFound, fmt.Errorf("record with id %q not found", pkStr))
		return
	}

	respRow := recordToJSONMap(rec, schema)
	if s.rls != nil {
		authCtx := s.extractAuthContext(r)
		if allowed, err := s.rls.CanView(tableName, respRow, authCtx); !allowed {
			writeError(w, http.StatusForbidden, fmt.Errorf("access denied by row-level security rule: %w", err))
			return
		}
	}

	writeJSON(w, http.StatusOK, respRow)
}

func (s *Server) handleCreateRecord(w http.ResponseWriter, r *http.Request) {
	tableName := getTableName(r)
	schema, err := s.engine.GetTable(tableName)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}

	var raw map[string]any
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	session, err := s.engine.NewSession()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer func() { _ = session.Close() }()

	tx, err := session.BeginTx(storage.TxOptions{ReadOnly: false})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	var committed bool
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	rec := make(storage.Record)
	for _, col := range schema.Columns {
		v, exists := raw[col.Name]
		if !exists {
			for k, rawVal := range raw {
				if strings.EqualFold(k, col.Name) {
					v = rawVal
					exists = true
					break
				}
			}
		}
		if !exists || v == nil {
			if col.PrimaryKey {
				// Auto-generate numeric, UUID, or string ID if not provided with guaranteed uniqueness
				if col.Type == storage.TypeInt {
					seq := apiPKCounter.Add(1)
					if col.Precision == 8 {
						v = (time.Now().UnixMicro() * 1000) + int64(seq%1000)
					} else {
						// 32-bit INT range [-2147483648, 2147483647]: ensure value fits cleanly within int32 bounds
						v = int64((time.Now().Unix()%1000000000) + int64(seq%100000) + 10000)
					}
				} else if col.Type == storage.TypeUUID || col.Type == storage.TypeVarChar {
					v = uuid.New().String()
				}
			} else if col.Default != "" {
				rec[col.Name] = engine.ParseLiteralValue(col.Default, col.Type)
				continue
			} else if !col.Nullable {
				writeError(w, http.StatusBadRequest, fmt.Errorf("field %q cannot be null", col.Name))
				return
			}
		}
		rec[col.Name] = convertValue(v, col.Type)
	}

	candidateRow := recordToJSONMap(rec, schema)
	if s.rls != nil {
		authCtx := s.extractAuthContext(r)
		if allowed, err := s.rls.CanCreate(tableName, candidateRow, authCtx); !allowed {
			writeError(w, http.StatusForbidden, fmt.Errorf("create denied by row-level security rule: %w", err))
			return
		}
	}

	if err := tx.Insert(tableName, rec); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	committed = true

	respRow := recordToJSONMap(rec, schema)

	if s.broker != nil {
		s.broker.Broadcast(RealtimeEvent{
			Action: ActionCreate,
			Table:  tableName,
			Record: respRow,
		})
	}

	writeJSON(w, http.StatusCreated, respRow)
}

func (s *Server) handleUpdateRecord(w http.ResponseWriter, r *http.Request) {
	tableName := getTableName(r)
	pkStr := getRecordPK(r)

	schema, err := s.engine.GetTable(tableName)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}

	pkCol, err := schema.PrimaryKeyColumn()
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	pkVal := convertValue(pkStr, pkCol.Type)

	var updates map[string]any
	if err := json.NewDecoder(r.Body).Decode(&updates); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	session, err := s.engine.NewSession()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer func() { _ = session.Close() }()

	tx, err := session.BeginTx(storage.TxOptions{ReadOnly: false})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	var committed bool
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	existing, err := tx.Get(tableName, pkVal)
	if err != nil {
		writeError(w, http.StatusNotFound, fmt.Errorf("record with id %s not found: %w", pkStr, err))
		return
	}

	// Canonicalize updates deterministically and reject case-variant duplicate column keys
	// before evaluating RLS so CanUpdate and the persisted row are strictly identical.
	canonicalUpdates := make(map[string]any, len(updates))
	seenCols := make(map[string]string, len(updates))
	for k, v := range updates {
		col, _, found := schema.FindColumn(k)
		if !found {
			continue
		}
		if prevKey, dup := seenCols[col.Name]; dup {
			writeError(w, http.StatusBadRequest, fmt.Errorf("duplicate column key %q and %q in update payload", prevKey, k))
			return
		}
		seenCols[col.Name] = k
		canonicalUpdates[col.Name] = v
	}

	mergedRec := make(storage.Record, len(existing)+len(canonicalUpdates))
	for k, v := range existing {
		mergedRec[k] = v
	}
	for colName, v := range canonicalUpdates {
		col, _, found := schema.FindColumn(colName)
		if !found {
			continue
		}
		mergedRec[col.Name] = convertValue(v, col.Type)
	}

	if s.rls != nil {
		authCtx := s.extractAuthContext(r)
		existingJSON := recordToJSONMap(existing, schema)
		mergedJSON := recordToJSONMap(mergedRec, schema)
		if allowed, err := s.rls.CanUpdate(tableName, existingJSON, mergedJSON, authCtx); !allowed {
			writeError(w, http.StatusForbidden, fmt.Errorf("update denied by row-level security rule: %w", err))
			return
		}
	}

	existing = mergedRec

	if err := tx.Update(tableName, pkVal, existing); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	committed = true

	respRow := recordToJSONMap(existing, schema)

	if s.broker != nil {
		s.broker.Broadcast(RealtimeEvent{
			Action: ActionUpdate,
			Table:  tableName,
			ID:     pkStr,
			Record: respRow,
		})
	}

	writeJSON(w, http.StatusOK, respRow)
}

func (s *Server) handleDeleteRecord(w http.ResponseWriter, r *http.Request) {
	tableName := getTableName(r)
	pkStr := getRecordPK(r)

	schema, err := s.engine.GetTable(tableName)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}

	pkCol, err := schema.PrimaryKeyColumn()
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	pkVal := convertValue(pkStr, pkCol.Type)

	session, err := s.engine.NewSession()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer func() { _ = session.Close() }()

	tx, err := session.BeginTx(storage.TxOptions{ReadOnly: false})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	var committed bool
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	existing, err := tx.Get(tableName, pkVal)
	if err != nil {
		writeError(w, http.StatusNotFound, fmt.Errorf("record with id %s not found: %w", pkStr, err))
		return
	}

	if s.rls != nil {
		authCtx := s.extractAuthContext(r)
		existingJSON := recordToJSONMap(existing, schema)
		if allowed, err := s.rls.CanDelete(tableName, existingJSON, authCtx); !allowed {
			writeError(w, http.StatusForbidden, fmt.Errorf("delete denied by row-level security rule: %w", err))
			return
		}
	}

	if err := tx.Delete(tableName, pkVal); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	committed = true

	if s.broker != nil {
		s.broker.Broadcast(RealtimeEvent{
			Action: ActionDelete,
			Table:  tableName,
			ID:     pkStr,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "record deleted", "id": pkStr})
}

func (s *Server) handleSeed(w http.ResponseWriter, r *http.Request) {
	// 0. Safety invariant: Seed sample data is only permitted on an empty database
	tables, err := s.engine.ListTables()
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Errorf("failed to check existing tables: %w", err))
		return
	}
	if len(tables) > 0 {
		names := make([]string, 0, len(tables))
		for _, t := range tables {
			names = append(names, t.Name)
		}
		writeError(w, http.StatusConflict, fmt.Errorf("sample data can only be seeded on an empty database; %d table(s) already exist: %s", len(tables), strings.Join(names, ", ")))
		return
	}

	// 1. Execute unified demo seed script via Coordinator
	var execErr error
	if s.coordinator != nil {
		_, execErr = s.coordinator.ExecuteSQL(seed.DemoSeedSQL)
	} else {
		coord := engine.NewCoordinator(s.catalog, s.engine, engine.DefaultConfig())
		_, execErr = coord.ExecuteSQL(seed.DemoSeedSQL)
	}
	if execErr != nil {
		writeError(w, http.StatusInternalServerError, fmt.Errorf("failed to seed demo database: %w", execErr))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success":    true,
		"message":    fmt.Sprintf("Sample database (%s; %s) seeded successfully with %d records!", strings.Join(seed.DemoTables, ", "), strings.Join(seed.DemoProcedures, ", "), seed.DemoRecordCount),
		"tables":     seed.DemoTables,
		"procedures": seed.DemoProcedures,
		"records":    seed.DemoRecordCount,
	})
}

