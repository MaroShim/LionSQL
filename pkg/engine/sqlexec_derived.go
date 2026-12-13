package engine

import (
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

var (
	derivedTableCounter int64
)

func hasDerivedTables(sql string) bool {
	if sqlutil.FindTopLevelKeyword(sql, "FROM") == -1 && sqlutil.FindTopLevelKeyword(sql, "JOIN") == -1 {
		return false
	}
	openParen, _ := findNextDerivedTable(sql)
	return openParen != -1
}

func findNextDerivedTable(sql string) (openParenIdx int, closeParenIdx int) {
	upper := strings.ToUpper(sql)
	i := 0
	n := len(upper)
	sqlLen := len(sql)
	inFrom := false
	parenDepth := 0

	for i < n {
		ch := upper[i]

		// Skip single-quoted string literals safely
		if ch == '\'' {
			i++
			for i < n && upper[i] != '\'' {
				if upper[i] == '\\' && i+1 < n {
					i++
				}
				i++
			}
			if i < n {
				i++
			}
			continue
		}

		// Skip double-quoted and backtick identifiers safely
		if ch == '"' || ch == '`' {
			quote := ch
			i++
			for i < n && upper[i] != quote {
				if upper[i] == '\\' && i+1 < n {
					i++
				}
				i++
			}
			if i < n {
				i++
			}
			continue
		}

		// Skip bracketed identifiers safely
		if ch == '[' {
			i++
			for i < n && upper[i] != ']' {
				i++
			}
			if i < n {
				i++
			}
			continue
		}

		// Skip line comments
		if ch == '-' && i+1 < n && upper[i+1] == '-' {
			i += 2
			for i < n && upper[i] != '\n' && upper[i] != '\r' {
				i++
			}
			continue
		}

		// Skip block comments
		if ch == '/' && i+1 < n && upper[i+1] == '*' {
			i += 2
			for i+1 < n && !(upper[i] == '*' && upper[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i += 2
			}
			continue
		}

		if ch == '(' {
			parenDepth++
			i++
			continue
		}
		if ch == ')' {
			if parenDepth > 0 {
				parenDepth--
			}
			i++
			continue
		}

		if parenDepth == 0 && (ch == 'F' || ch == 'J') {
			isFrom := strings.HasPrefix(upper[i:], "FROM") && (i == 0 || isSep(upper[i-1])) && (i+4 == n || (i+4 < n && isSep(upper[i+4])))
			isJoin := strings.HasPrefix(upper[i:], "JOIN") && (i == 0 || isSep(upper[i-1])) && (i+4 == n || (i+4 < n && isSep(upper[i+4])))
			if isFrom || isJoin {
				inFrom = true
				kwLen := 4
				pos := i + kwLen
				for pos < n && (upper[pos] == ' ' || upper[pos] == '\t' || upper[pos] == '\r' || upper[pos] == '\n') {
					pos++
				}
				if pos < n && upper[pos] == '(' && pos < sqlLen {
					innerPos := pos + 1
					for innerPos < n && (upper[innerPos] == ' ' || upper[innerPos] == '\t' || innerPos < n && (upper[innerPos] == '\r' || upper[innerPos] == '\n')) {
						innerPos++
					}
					isSelect := strings.HasPrefix(upper[innerPos:], "SELECT") && (innerPos+6 == n || (innerPos+6 < n && isSep(upper[innerPos+6])))
					isValues := strings.HasPrefix(upper[innerPos:], "VALUES") && (innerPos+6 == n || (innerPos+6 < n && isSep(upper[innerPos+6])))
					isWith := strings.HasPrefix(upper[innerPos:], "WITH") && (innerPos+4 == n || (innerPos+4 < n && isSep(upper[innerPos+4])))
					if isSelect || isValues || isWith {
						cIdx := sqlutil.FindMatchingParen(sql, pos)
						if cIdx != -1 {
							return pos, cIdx
						}
					}
				}
				i += kwLen
				continue
			}
		}

		// Check for comma in FROM clause: e.g. FROM target, (SELECT ...) a
		if parenDepth == 0 && ch == ',' && inFrom {
			pos := i + 1
			for pos < n && (upper[pos] == ' ' || upper[pos] == '\t' || upper[pos] == '\r' || upper[pos] == '\n') {
				pos++
			}
			if pos < n && upper[pos] == '(' && pos < sqlLen {
				innerPos := pos + 1
				for innerPos < n && (upper[innerPos] == ' ' || upper[innerPos] == '\t' || innerPos < n && (upper[innerPos] == '\r' || upper[innerPos] == '\n')) {
					innerPos++
				}
				isSelect := strings.HasPrefix(upper[innerPos:], "SELECT") && (innerPos+6 == n || (innerPos+6 < n && isSep(upper[innerPos+6])))
				isValues := strings.HasPrefix(upper[innerPos:], "VALUES") && (innerPos+6 == n || (innerPos+6 < n && isSep(upper[innerPos+6])))
				isWith := strings.HasPrefix(upper[innerPos:], "WITH") && (innerPos+4 == n || (innerPos+4 < n && isSep(upper[innerPos+4])))
				if isSelect || isValues || isWith {
					cIdx := sqlutil.FindMatchingParen(sql, pos)
					if cIdx != -1 {
						return pos, cIdx
					}
				}
			}
			i++
			continue
		}

		// Check for clause keywords that terminate the FROM/JOIN table list
		if parenDepth == 0 && inFrom && (i == 0 || isSep(upper[i-1])) {
			switch {
			case strings.HasPrefix(upper[i:], "WHERE") && (i+5 == n || isSep(upper[i+5])):
				inFrom = false
			case strings.HasPrefix(upper[i:], "GROUP") && (i+5 == n || isSep(upper[i+5])):
				inFrom = false
			case strings.HasPrefix(upper[i:], "HAVING") && (i+6 == n || isSep(upper[i+6])):
				inFrom = false
			case strings.HasPrefix(upper[i:], "ORDER") && (i+5 == n || isSep(upper[i+5])):
				inFrom = false
			case strings.HasPrefix(upper[i:], "LIMIT") && (i+5 == n || isSep(upper[i+5])):
				inFrom = false
			case strings.HasPrefix(upper[i:], "OFFSET") && (i+6 == n || isSep(upper[i+6])):
				inFrom = false
			case strings.HasPrefix(upper[i:], "UNION") && (i+5 == n || isSep(upper[i+5])):
				inFrom = false
			case strings.HasPrefix(upper[i:], "WINDOW") && (i+6 == n || isSep(upper[i+6])):
				inFrom = false
			}
		}

		i++
	}
	return -1, -1
}

func isSep(ch byte) bool {
	return ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == '(' || ch == ')' || ch == ',' || ch == ';'
}

func parseDerivedTableAlias(afterClose string) (string, []string, int) {
	trimmed := strings.TrimLeft(afterClose, " \t\r\n")
	leadingWs := len(afterClose) - len(trimmed)
	if trimmed == "" {
		return "", nil, 0
	}
	var ident string
	var idLen int
	var asOffset int
	// Check optional "AS "
	if len(trimmed) >= 3 && strings.EqualFold(trimmed[:2], "AS") && (trimmed[2] == ' ' || trimmed[2] == '\t' || trimmed[2] == '\r' || trimmed[2] == '\n') {
		afterAs := strings.TrimLeft(trimmed[2:], " \t\r\n")
		asWs := len(trimmed) - 2 - len(afterAs)
		ident, idLen = parseIdentifierToken(afterAs)
		asOffset = 2 + asWs
	} else {
		ident, idLen = parseIdentifierToken(trimmed)
	}

	if ident == "" {
		return "", nil, 0
	}

	upperIdent := strings.ToUpper(ident)
	switch upperIdent {
	case "WHERE", "GROUP", "ORDER", "LIMIT", "OFFSET", "JOIN", "INNER", "LEFT", "RIGHT", "FULL", "CROSS", "ON", "UNION", "HAVING":
		return "", nil, 0
	}

	consumed := leadingWs + asOffset + idLen

	// Check optional derived column list: (col1, col2, ...)
	var colNames []string
	rest := afterClose[consumed:]
	trimmedRest := strings.TrimLeft(rest, " \t\r\n")
	wsLen := len(rest) - len(trimmedRest)
	if len(trimmedRest) > 0 && trimmedRest[0] == '(' {
		cParen := sqlutil.FindMatchingParen(trimmedRest, 0)
		if cParen != -1 {
			colsContent := trimmedRest[1:cParen]
			rawCols := sqlutil.SplitTopLevel(colsContent, ',')
			for _, rc := range rawCols {
				c := cleanIdentifier(strings.TrimSpace(rc))
				if c != "" {
					colNames = append(colNames, c)
				}
			}
			consumed += wsLen + cParen + 1
		}
	}

	return ident, colNames, consumed
}

func parseIdentifierToken(s string) (string, int) {
	if s == "" {
		return "", 0
	}
	first := s[0]
	if first == '"' || first == '`' {
		end := strings.IndexByte(s[1:], first)
		if end != -1 {
			return cleanIdentifier(s[:end+2]), end + 2
		}
		return "", 0
	}
	if first == '[' {
		end := strings.IndexByte(s[1:], ']')
		if end != -1 {
			return cleanIdentifier(s[:end+2]), end + 2
		}
		return "", 0
	}
	i := 0
	for i < len(s) {
		ch := s[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '#' || ch == '$' {
			i++
		} else {
			break
		}
	}
	if i > 0 {
		return s[:i], i
	}
	return "", 0
}

func parseValueExpression(exprStr string) any {
	trimmed := strings.TrimSpace(exprStr)
	if strings.EqualFold(trimmed, "NULL") {
		return nil
	}
	if strings.EqualFold(trimmed, "TRUE") {
		return true
	}
	if strings.EqualFold(trimmed, "FALSE") {
		return false
	}
	// String literal '...' or T-SQL Unicode N'...'
	if len(trimmed) >= 2 && trimmed[0] == '\'' && trimmed[len(trimmed)-1] == '\'' {
		return strings.ReplaceAll(trimmed[1:len(trimmed)-1], "''", "'")
	}
	if len(trimmed) >= 3 && (trimmed[0] == 'N' || trimmed[0] == 'n') && trimmed[1] == '\'' && trimmed[len(trimmed)-1] == '\'' {
		return strings.ReplaceAll(trimmed[2:len(trimmed)-1], "''", "'")
	}
	// Integer
	if i, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		return i
	}
	// Float
	if f, err := strconv.ParseFloat(trimmed, 64); err == nil && strings.ContainsAny(trimmed, ".eE") {
		return f
	}
	// Arbitrary AST expression (e.g. CAST, arithmetic, function calls)
	p := proc.NewParser(proc.NewLexer(trimmed))
	astExpr := p.ParseExpr()
	if astExpr != nil && len(p.Errors()) == 0 {
		if val, err := proc.EvalRowExpr(astExpr, nil, nil); err == nil {
			if sv, ok := val.(storage.Value); ok {
				return formatStorageValue(sv)
			}
			if i, ok := val.(int); ok {
				return int64(i)
			}
			return val
		}
	}
	return trimmed
}

// evaluateValuesToQueryResult parses and evaluates a VALUES clause:
// e.g. "VALUES (1, 'Alice'), (2, 'Bob')"
// explicitCols: optional column names, e.g. ["id", "name"]
func evaluateValuesToQueryResult(valuesClause string, explicitCols []string, start time.Time) (*QueryResult, error) {
	trimmed := strings.TrimSpace(valuesClause)
	if !sqlutil.HasPrefixKeyword(trimmed, "VALUES") {
		return nil, fmt.Errorf("expected VALUES keyword, got: %s", trimmed)
	}
	afterValues := strings.TrimSpace(trimmed[6:])
	tuples := sqlutil.ExtractTopLevelTuples(afterValues)
	if len(tuples) == 0 {
		return nil, fmt.Errorf("no tuples found in VALUES clause")
	}

	var firstVals []string
	var numCols int
	for _, tuple := range tuples {
		vals := splitValues(tuple)
		if len(firstVals) == 0 {
			firstVals = vals
			numCols = len(vals)
		}
	}

	cols := make([]string, numCols)
	for i := 0; i < numCols; i++ {
		if i < len(explicitCols) {
			cols[i] = explicitCols[i]
		} else {
			cols[i] = fmt.Sprintf("column%d", i+1)
		}
	}

	rows := make([]map[string]any, 0, len(tuples))
	for _, tuple := range tuples {
		vals := splitValues(tuple)
		r := make(map[string]any, numCols)
		for i := 0; i < numCols; i++ {
			var valStr string
			if i < len(vals) {
				valStr = vals[i]
			}
			r[cols[i]] = parseValueExpression(valStr)
		}
		rows = append(rows, r)
	}

	return &QueryResult{
		Success:      true,
		Command:      "SELECT",
		Columns:      cols,
		Rows:         rows,
		RowsAffected: int64(len(rows)),
		DurationUS:   time.Since(start).Microseconds(),
	}, nil
}

func (s *Coordinator) resolveDerivedTables(query string, start time.Time, cs *ClientSession) (string, []string, error) {
	defer cs.withoutSkipRowMaps()()
	currentSQL := query
	var createdTables []string

	for {
		openParenIdx, closeParenIdx := findNextDerivedTable(currentSQL)
		if openParenIdx == -1 || closeParenIdx == -1 {
			break
		}

		innerSQL := strings.TrimSpace(currentSQL[openParenIdx+1 : closeParenIdx])
		afterClose := currentSQL[closeParenIdx+1:]
		alias, colNames, consumed := parseDerivedTableAlias(afterClose)
		if alias == "" {
			return "", nil, storage.ClassErrorf(storage.ErrSemanticError, "subquery in FROM must have an alias")
		}
		matchEnd := closeParenIdx + 1 + consumed

		counterVal := atomic.AddInt64(&derivedTableCounter, 1)
		tempName := fmt.Sprintf("#__dt_%d_%s", counterVal, alias)

		var innerRes *QueryResult
		var err error
		trimmedInner := strings.TrimSpace(innerSQL)
		if strings.HasPrefix(strings.ToUpper(trimmedInner), "VALUES") && (len(trimmedInner) == 6 || isSep(trimmedInner[6])) {
			innerRes, err = evaluateValuesToQueryResult(trimmedInner, colNames, start)
		} else {
			// If the enclosing query defines CTEs (WITH ...), pass the CTE definitions to the inner query
			// so inner subqueries can reference CTE tables (e.g. Vikunja permission queries).
			queryToExec := innerSQL
			trimmedCurrent := strings.TrimSpace(currentSQL)
			if strings.HasPrefix(strings.ToUpper(trimmedCurrent), "WITH") && len(trimmedCurrent) > 4 && (trimmedCurrent[4] == ' ' || trimmedCurrent[4] == '\t' || trimmedCurrent[4] == '\n' || trimmedCurrent[4] == '\r') {
				if ctes, mainQ := planner.ParseCTEs(trimmedCurrent); len(ctes) > 0 {
					ctePrefix := strings.TrimSpace(trimmedCurrent[:len(trimmedCurrent)-len(mainQ)])
					if ctePrefix != "" && openParenIdx >= len(ctePrefix) {
						queryToExec = ctePrefix + " " + innerSQL
					}
				}
			}

			// Execute inner SELECT query
			innerRes, err = s.execSelect(queryToExec, start, cs)
			if err == nil && len(colNames) > 0 && len(innerRes.Columns) == len(colNames) {
				oldCols := innerRes.Columns
				innerRes.Columns = colNames
				for _, row := range innerRes.Rows {
					for idx, oldCol := range oldCols {
						if val, exists := row[oldCol]; exists {
							delete(row, oldCol)
							row[colNames[idx]] = val
						}
					}
				}
			}
		}
		if err != nil {
			return "", createdTables, fmt.Errorf("derived table subquery error: %w", err)
		}
		if !innerRes.Success {
			return "", createdTables, fmt.Errorf("derived table subquery failed: %s", innerRes.Error)
		}

		// Materialized derived tables always use synthetic _dt_row_id as PK to support duplicates and 0 rows safely
		needSyntheticPK := true
		schema := &storage.TableSchema{
			Name:    tempName,
			Columns: make([]storage.Column, 0, len(innerRes.Columns)+1),
		}

		schema.Columns = append(schema.Columns, storage.NewSyntheticPKColumn(storage.SyntheticPKDerivedTable))

		rawColMap := make(map[string]string, len(innerRes.Columns))
		usedNames := make(map[string]bool, len(innerRes.Columns))
		for _, rawCol := range innerRes.Columns {
			leafName := rawCol
			if _, ident, ok := proc.ParseQualifiedIdent(rawCol); ok {
				leafName = ident
			}
			leafName = sqlutil.CleanIdentifier(leafName)
			if leafName == "" || usedNames[strings.ToLower(leafName)] {
				leafName = rawCol
			}
			usedNames[strings.ToLower(leafName)] = true
			rawColMap[leafName] = rawCol

			hasFloat := false
			hasDec := false
			hasInt := false
			hasBool := false
			hasStr := false

			for _, row := range innerRes.Rows {
				v, ok := row[rawCol]
				if !ok {
					v, ok = row[leafName]
				}
				if ok && v != nil {
					switch val := v.(type) {
					case float32, float64:
						hasFloat = true
					case storage.Decimal:
						hasDec = true
					case int, int64, int32, int16, int8, uint, uint64, uint32, uint16, uint8:
						hasInt = true
					case bool:
						hasBool = true
					case string:
						if _, err := storage.ParseDecimal(val); err == nil && strings.Contains(val, ".") {
							hasDec = true
						} else {
							hasStr = true
						}
					default:
						hasStr = true
					}
				}
			}

			colType := storage.TypeVarChar
			if hasStr {
				colType = storage.TypeVarChar
			} else if hasFloat {
				colType = storage.TypeFloat
			} else if hasDec {
				colType = storage.TypeDecimal
			} else if hasInt {
				colType = storage.TypeInt
			} else if hasBool {
				colType = storage.TypeBool
			}
			schema.Columns = append(schema.Columns, storage.Column{
				Name:       leafName,
				Type:       colType,
				PrimaryKey: false,
				Nullable:   true,
			})
		}

		if err := s.engine.CreateTable(schema); err != nil {
			return "", createdTables, fmt.Errorf("failed to materialize derived table %q: %w", tempName, err)
		}
		createdTables = append(createdTables, tempName)

		if len(innerRes.Rows) > 0 {
			var tx storage.Transaction
			var session storage.Session
			var shouldCommit bool
			if cs != nil && cs.Tx() != nil {
				tx = cs.Tx()
			} else {
				var err error
				session, err = s.engine.NewSession()
				if err != nil {
					return "", createdTables, err
				}
				tx, err = session.BeginTx(storage.TxOptions{})
				if err != nil {
					session.Close()
					return "", createdTables, err
				}
				shouldCommit = true
			}
			for rowIdx, row := range innerRes.Rows {
				rec := make(storage.Record, len(schema.Columns))
				if needSyntheticPK {
					rec["_dt_row_id"] = storage.IntValue(int64(rowIdx + 1))
				}
				for _, colSchema := range schema.Columns {
					if colSchema.Name == "_dt_row_id" {
						continue
					}
					var v any
					rawName := rawColMap[colSchema.Name]
					if val, ok := row[colSchema.Name]; ok {
						v = val
					} else if val, ok := row[strings.ToLower(colSchema.Name)]; ok {
						v = val
					} else if rawName != "" {
						if val, ok := row[rawName]; ok {
							v = val
						} else if val, ok := row[strings.ToLower(rawName)]; ok {
							v = val
						}
					}
					rec[colSchema.Name] = ConvertValue(v, colSchema.Type)
				}
				if err := tx.Insert(tempName, rec); err != nil {
					if shouldCommit {
						_ = tx.Rollback()
						session.Close()
					}
					return "", createdTables, fmt.Errorf("failed to populate derived table %q: %w", tempName, err)
				}
			}
			if shouldCommit {
				if err := tx.Commit(); err != nil {
					session.Close()
					return "", createdTables, fmt.Errorf("failed to commit derived table %q: %w", tempName, err)
				}
				session.Close()
			}
		}

		prefixPart := currentSQL[:openParenIdx]
		suffixPart := currentSQL[matchEnd:]
		if needSyntheticPK && len(innerRes.Columns) > 0 {
			fromIdx := sqlutil.FindTopLevelKeyword(prefixPart, "FROM")
			if fromIdx != -1 {
				afterFrom := strings.TrimSpace(prefixPart[fromIdx+4:])
				hasJoinOrComma := sqlutil.ContainsKeyword(prefixPart, "JOIN", false) ||
					sqlutil.ContainsKeyword(suffixPart, "JOIN", false) ||
					sqlutil.FindTopLevelChar(prefixPart[fromIdx+4:], ',') != -1
				if afterFrom == "" && !hasJoinOrComma {
					trimmedPrefix := strings.TrimSpace(prefixPart[:fromIdx])
					upperPrefix := strings.ToUpper(trimmedPrefix)
					if strings.HasPrefix(upperPrefix, "SELECT") && strings.TrimSpace(trimmedPrefix[6:]) == "*" {
						var qualifiedCols []string
						for _, col := range innerRes.Columns {
							qualifiedCols = append(qualifiedCols, fmt.Sprintf("%s.%s", alias, col))
						}
						prefixPart = "SELECT " + strings.Join(qualifiedCols, ", ") + " FROM "
					}
				}
			}
		}

		currentSQL = prefixPart + tempName + " AS " + alias + suffixPart
	}

	return currentSQL, createdTables, nil
}
