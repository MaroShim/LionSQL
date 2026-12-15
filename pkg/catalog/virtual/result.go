package virtual

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
)

var (
	// No package-level regexes
)

func isWhitespaceOrPunctByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == ',' || b == ';' || b == '(' || b == ')'
}

func parseImplicitAlias(s string) (alias, colExpr string, ok bool) {
	s = strings.TrimSpace(s)
	if strings.HasSuffix(s, ")") || strings.HasSuffix(s, "]") {
		return "", s, false
	}
	depth := 0
	inQuote := false
	var quoteChar byte
	lastSpaceIdx := -1

	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inQuote {
			if ch == quoteChar {
				inQuote = false
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			inQuote = true
			quoteChar = ch
			continue
		}
		if ch == '(' || ch == '[' {
			depth++
			continue
		}
		if ch == ')' || ch == ']' {
			if depth > 0 {
				depth--
			}
			continue
		}
		if depth == 0 && (ch == ' ' || ch == '\t') {
			lastSpaceIdx = i
		}
	}

	if lastSpaceIdx > 0 {
		expr := strings.TrimSpace(s[:lastSpaceIdx])
		potentialAlias := strings.TrimSpace(s[lastSpaceIdx+1:])
		if potentialAlias != "" {
			if strings.HasPrefix(potentialAlias, "[") && strings.HasSuffix(potentialAlias, "]") && len(potentialAlias) > 2 {
				return cleanIdentifier(potentialAlias), expr, true
			}
			if strings.HasPrefix(potentialAlias, "`") && strings.HasSuffix(potentialAlias, "`") && len(potentialAlias) > 2 {
				return cleanIdentifier(potentialAlias), expr, true
			}
			if strings.HasPrefix(potentialAlias, "\"") && strings.HasSuffix(potentialAlias, "\"") && len(potentialAlias) > 2 {
				return cleanIdentifier(potentialAlias), expr, true
			}
			if !strings.ContainsAny(potentialAlias, " ()[],.") {
				return cleanIdentifier(potentialAlias), expr, true
			}
		}
	}
	return "", s, false
}

// ExtractSQLParts extracts projStr, whereClause, and orderByClause from a SELECT query
// using sqlutil.SplitSelectClauses in a single linear pass (O(N) One-Pass).
func ExtractSQLParts(sql string) (projStr, whereClause, orderByClause string) {
	c := sqlutil.SplitSelectClauses(sql)
	return c.Projection, c.Where, c.OrderBy
}

// FormatResultWithSQL parses projection, WHERE, and ORDER BY clauses from sql and applies them to allRows.
func FormatResultWithSQL(columns []string, allRows []map[string]any, sql string) (*Result, error) {
	projStr, whereClause, orderByClause := ExtractSQLParts(sql)
	return FormatResult(columns, allRows, projStr, whereClause, orderByClause, -1)
}

// FormatResult filters, sorts, limits, and projects virtual catalog rows according to the SQL query parts.
func FormatResult(columns []string, allRows []map[string]any, projStr, whereClause, orderByClause string, limitCount int) (*Result, error) {
	// 1. Filter rows by whereClause
	var filteredRows []map[string]any
	for _, r := range allRows {
		if whereClause == "" || evaluateWhereConditionMap(r, whereClause) {
			filteredRows = append(filteredRows, r)
		}
	}

	// 2. Order by
	if orderByClause != "" && len(filteredRows) > 0 {
		orderItems := sqlutil.ParseOrderBy(orderByClause)
		if len(orderItems) > 0 {
			sort.Slice(filteredRows, func(i, j int) bool {
				for _, item := range orderItems {
					orderCol := cleanIdentifier(item.Column)
					v1Val := getMapValueCaseInsensitive(filteredRows[i], orderCol)
					v2Val := getMapValueCaseInsensitive(filteredRows[j], orderCol)
					cmp := sqlutil.CompareAny(v1Val, v2Val)
					if cmp == 0 {
						continue
					}
					if item.Desc {
						return cmp > 0
					}
					return cmp < 0
				}
				return false
			})
		}
	}

	// 3. Limit
	if limitCount >= 0 && len(filteredRows) > limitCount {
		filteredRows = filteredRows[:limitCount]
	}

	// 3.5. Aggregate Functions (e.g. string_agg, count)
	if aggRes, ok, err := handleVirtualAggregate(filteredRows, projStr); ok {
		return aggRes, err
	}

	// 4. Projection
	var selectedCols []string
	colSourceMap := make(map[string]string)
	trimmedProj := strings.TrimSpace(projStr)
	if trimmedProj == "*" || trimmedProj == "" || strings.HasSuffix(trimmedProj, ".*") {
		selectedCols = columns
		for _, col := range columns {
			colSourceMap[col] = col
		}
	} else {
		for _, c := range splitScalarProjections(projStr) {
			cTrimmed := strings.TrimSpace(c)
			if cTrimmed == "" {
				continue
			}
			if cTrimmed == "*" || strings.HasSuffix(cTrimmed, ".*") {
				for _, col := range columns {
					selectedCols = append(selectedCols, col)
					colSourceMap[col] = col
				}
				continue
			}
			alias := ""
			colExpr := cTrimmed
			if a, expr, ok := parseTopLevelAssignment(cTrimmed); ok {
				alias = a
				colExpr = expr
			} else if asIdx := sqlutil.FindTopLevelKeyword(cTrimmed, "AS"); asIdx != -1 {
				colExpr = strings.TrimSpace(cTrimmed[:asIdx])
				alias = cleanIdentifier(strings.TrimSpace(cTrimmed[asIdx+2:]))
			} else if a, expr, ok := parseImplicitAlias(cTrimmed); ok {
				alias = a
				colExpr = expr
			}
			rawCol := cleanIdentifier(colExpr)
			if !strings.Contains(colExpr, " ") && !strings.Contains(colExpr, "(") {
				if _, leaf, ok := proc.ParseQualifiedIdent(colExpr); ok && leaf != "" {
					rawCol = cleanIdentifier(leaf)
				}
			}
			outName := alias
			if outName == "" {
				outName = rawCol
			}
			selectedCols = append(selectedCols, outName)
			colSourceMap[outName] = colExpr
		}
	}

	parsedExprs := make(map[string]proc.Expr)
	for _, col := range selectedCols {
		src := colSourceMap[col]
		if src == "" {
			src = col
		}
		if strings.ContainsAny(src, "( +-*/=<>!~:") {
			if pe := proc.ParseExprLowest(src); pe != nil {
				parsedExprs[col] = pe
			}
		}
	}

	finalRows := make([]map[string]any, 0, len(filteredRows))
	for _, fr := range filteredRows {
		row := make(map[string]any, len(selectedCols))
		for _, col := range selectedCols {
			src := colSourceMap[col]
			if src == "" {
				src = col
			}
			var val any
			var found bool
			upperTrimSrc := strings.ToUpper(strings.TrimSpace(src))
			preferParsedExpr := parsedExprs[col] != nil && (strings.Contains(src, "::") || strings.HasPrefix(upperTrimSrc, "NOT ") || strings.HasPrefix(upperTrimSrc, "CASE "))
			if !preferParsedExpr {
				if v, ok := fr[col]; ok {
				val = v
				found = true
			} else if v, ok := fr[strings.ToLower(col)]; ok {
				val = v
				found = true
			} else if v, ok := fr[strings.ReplaceAll(strings.ToLower(col), "-", "_")]; ok {
				val = v
				found = true
			} else if src != "" {
				cleanedSrc := cleanIdentifier(src)
				if v, ok := fr[src]; ok {
					val = v
					found = true
				} else if v, ok := fr[strings.ToLower(src)]; ok {
					val = v
					found = true
				}
				if !found {
					if qual, leaf, ok := proc.ParseQualifiedIdent(src); ok && qual != "" && leaf != "" {
						qualKey := strings.ToLower(cleanIdentifier(qual)) + "." + strings.ToLower(cleanIdentifier(leaf))
						if v, ok := fr[qualKey]; ok {
							val = v
							found = true
						}
					}
				}
				if !found {
					if v, ok := fr[cleanedSrc]; ok {
						val = v
						found = true
					} else if v, ok := fr[strings.ToLower(cleanedSrc)]; ok {
						val = v
						found = true
					} else if _, leaf, ok := proc.ParseQualifiedIdent(src); ok && leaf != "" {
						colOnly := strings.ToLower(cleanIdentifier(leaf))
						if v, ok := fr[colOnly]; ok {
							val = v
							found = true
						}
					}
				}
			}
			}

			if !found {
				upperSrc := strings.ToUpper(src)
				upperCol := strings.ToUpper(col)
				if upperCol == "DATABASE-TYPE" || strings.Contains(upperSrc, "UDT_NAME") || strings.Contains(upperSrc, "TYPNAME") {
					if dt, ok := fr["data_type"]; ok && dt != nil {
						val = dt
						found = true
					} else if udt, ok := fr["udt_name"]; ok && udt != nil {
						val = udt
						found = true
					}
				} else if upperCol == "DATABASE-POSITION" || strings.Contains(upperSrc, "ORDINAL_POSITION - 1") || strings.Contains(upperSrc, "ATTNUM - 1") {
					if ord, ok := fr["ordinal_position"]; ok && ord != nil {
						switch n := ord.(type) {
						case int:
							val = n - 1
						case int64:
							val = n - 1
						case int32:
							val = n - 1
						}
						found = true
					} else if att, ok := fr["attnum"]; ok && att != nil {
						switch n := att.(type) {
						case int:
							val = n - 1
						case int64:
							val = n - 1
						case int32:
							val = n - 1
						}
						found = true
					}
				} else if upperCol == "PK?" {
					isPK := false
					if pk, ok := fr["is_primary_key"].(bool); ok && pk {
						isPK = true
					} else if pk, ok := fr["pk?"].(bool); ok && pk {
						isPK = true
					}
					val = isPK
					found = true
				} else if (strings.Contains(upperSrc, "CASE WHEN") && (strings.Contains(upperSrc, "IC.COLUMN_ID") || (strings.Contains(upperSrc, "PRIMARY") && !strings.Contains(upperSrc, "'PRIMARY'")))) ||
					strings.Contains(upperSrc, "ISNULL(P.IS_PRIMARY_KEY") ||
					strings.Contains(upperCol, "PRIMARY_KEY") || strings.Contains(upperCol, "IS_PK") {
					isPK := false
					if pk, ok := fr["is_primary_key"].(bool); ok && pk {
						isPK = true
					}
					if isPK {
						val = int64(1)
					} else {
						val = int64(0)
					}
					found = true
				} else if upperCol == "DATABASE-REQUIRED" {
					if isNull, ok := fr["is_nullable"].(string); ok {
						val = (strings.ToUpper(isNull) == "NO")
						found = true
					}
				} else if upperCol == "DATABASE-IS-NULLABLE" {
					if isNull, ok := fr["is_nullable"].(string); ok {
						val = (strings.ToUpper(isNull) == "YES")
						found = true
					}
				} else if upperCol == "DATABASE-IS-AUTO-INCREMENT" {
					val = false
					if isIdent, ok := fr["is_identity"].(string); ok {
						val = (strings.ToUpper(isIdent) == "YES")
					}
					found = true
				} else if upperCol == "DATABASE-IS-GENERATED" {
					val = false
					found = true
				} else if upperCol == "DATABASE-DEFAULT" {
					val = fr["column_default"]
					found = true
				} else if upperCol == "FIELD-COMMENT" {
					val = fr["comment"]
					found = true
				} else if (strings.Contains(upperSrc, "CASE WHEN") && strings.Contains(upperSrc, "TEXT IS NULL")) ||
					upperCol == "DEFAULT_IS_NULL" {
					val = true
					found = true
				} else if upperCol == "STATUS" || strings.Contains(upperSrc, "AS [STATUS]") || strings.Contains(upperSrc, "AS STATUS") || strings.Contains(upperSrc, "CASE DTB.STATE") {
					val = int32(1) // Normal / Online
					found = true
				} else if upperCol == "URN" || strings.Contains(upperSrc, "AS [URN]") || strings.Contains(upperSrc, "AS URN") {
					dbName := "master"
					if n, ok := fr["name"].(string); ok && n != "" {
						dbName = n
					}
					val = fmt.Sprintf("Server[@Name='MSSQLSERVER']/Database[@Name='%s']", dbName)
					found = true
				} else if strings.Contains(upperSrc, "REPLACE") && strings.Contains(upperSrc, "ISNULL") {
					val = ""
					found = true
				} else if strings.Contains(upperSrc, "HAS_PERMS_BY_NAME") {
					val = 1
					found = true
				} else if upperSrc == "NULL" {
					val = nil
					found = true
				} else if upperSrc == "1" || upperSrc == "0" {
					if strings.EqualFold(col, "Number") {
						val = int16(1)
					} else if upperSrc == "1" {
						val = int64(1)
					} else {
						val = int64(0)
					}
					found = true
				} else if strings.Contains(upperSrc, "COUNT(") {
					val = int64(0)
					found = true
				} else if pe := parsedExprs[col]; pe != nil {
					if ev, err := proc.EvalRowExpr(pe, fr, nil); err == nil {
						val = ev
						found = true
					}
				}
			}

			if found {
				row[col] = val
			} else {
				row[col] = nil
			}
		}
		finalRows = append(finalRows, row)
	}

	return &Result{
		Columns: selectedCols,
		Rows:    finalRows,
	}, nil
}

func evaluateWhereConditionMap(rec map[string]any, whereStr string) bool {
	whereStr = strings.TrimSpace(whereStr)
	if whereStr == "" || whereStr == "1=1" || whereStr == "1 = 1" || strings.EqualFold(whereStr, "NOT 1=0") || strings.EqualFold(whereStr, "NOT 1 = 0") {
		return true
	}
	if whereStr == "1=0" || whereStr == "1 = 0" || strings.EqualFold(whereStr, "NOT 1=1") || strings.EqualFold(whereStr, "NOT 1 = 1") {
		return false
	}

	if targetName, ok := sqlutil.ExtractObjectIdCall(whereStr); ok {
		targetName = cleanTargetTableName(targetName)
		tbl := getMapValueCaseInsensitive(rec, "tableName")
		if tbl == nil {
			tbl = getMapValueCaseInsensitive(rec, "table_name")
		}
		if tbl != nil {
			return strings.EqualFold(fmt.Sprintf("%v", tbl), targetName)
		}
		return true
	}

	if targetTbl, ok := extractOidTargetTable(whereStr); ok {
		if relname := getMapValueCaseInsensitive(rec, "relname"); relname != nil {
			return strings.EqualFold(fmt.Sprintf("%v", relname), targetTbl)
		}
	}

	orParts := splitLogicalConditions(whereStr, " OR ")
	if len(orParts) > 1 {
		for _, part := range orParts {
			if evaluateWhereConditionMap(rec, part) {
				return true
			}
		}
		return false
	}

	andParts := splitLogicalConditions(whereStr, " AND ")
	if len(andParts) > 1 {
		for _, part := range andParts {
			if !evaluateWhereConditionMap(rec, part) {
				return false
			}
		}
		return true
	}

	if targetName, ok := sqlutil.ExtractRegclassCall(whereStr); ok {
		targetName = cleanTargetTableName(targetName)
		if relname := getMapValueCaseInsensitive(rec, "relname"); relname != nil {
			return strings.EqualFold(fmt.Sprintf("%v", relname), targetName)
		}
		tbl := getMapValueCaseInsensitive(rec, "tableName")
		if tbl == nil {
			tbl = getMapValueCaseInsensitive(rec, "table_name")
		}
		if tbl != nil {
			return strings.EqualFold(fmt.Sprintf("%v", tbl), targetName)
		}
		return true
	}

	p := proc.NewParser(proc.NewLexer(whereStr))
	expr := p.ParseExpr()
	if expr != nil && len(p.Errors()) == 0 {
		return proc.EvalBoolExpr(expr, rec, nil)
	}

	return evaluateSingleConditionMap(rec, whereStr)
}

func extractOidTargetTable(whereStr string) (string, bool) {
	if !sqlutil.ContainsIdentifier(whereStr, "OID") {
		return "", false
	}
	eqIdx := strings.Index(whereStr, "=")
	if eqIdx == -1 {
		return "", false
	}
	left := strings.TrimSpace(whereStr[:eqIdx])
	right := strings.TrimSpace(whereStr[eqIdx+1:])
	trimmedLeft := strings.Trim(left, "() \t\r\n")
	cleanLeft := strings.ToLower(trimmedLeft)
	if _, leaf, ok := proc.ParseQualifiedIdent(trimmedLeft); ok && leaf != "" {
		cleanLeft = strings.ToLower(cleanIdentifier(leaf))
	}
	if cleanLeft != "oid" {
		return "", false
	}

	valPart := right
	if castIdx := strings.Index(strings.ToUpper(valPart), "CAST("); castIdx != -1 {
		valPart = valPart[castIdx+5:]
		if asIdx := strings.Index(strings.ToUpper(valPart), " AS "); asIdx != -1 {
			valPart = valPart[:asIdx]
		}
	} else if colonIdx := strings.Index(valPart, "::"); colonIdx != -1 {
		valPart = valPart[:colonIdx]
	}
	var cleaned string
	if _, leaf, ok := proc.ParseQualifiedIdent(strings.Trim(valPart, "'() \t\r\n")); ok && leaf != "" {
		cleaned = strings.Trim(leaf, "'\"()[] \t\r\n")
	} else {
		cleaned = strings.Trim(valPart, "'\"()[] \t\r\n")
	}
	if _, err := strconv.ParseInt(cleaned, 10, 64); err == nil {
		return "", false
	}
	if len(cleaned) > 0 {
		return cleaned, true
	}
	return "", false
}

func resolveVirtualLiteralCast(raw string) string {
	s := strings.TrimSpace(raw)
	lower := strings.ToLower(s)
	for _, suffix := range []string{"::pg_catalog.regnamespace", "::regnamespace"} {
		if strings.HasSuffix(lower, suffix) {
			inner := strings.TrimSpace(s[:len(s)-len(suffix)])
			inner = strings.Trim(inner, "'\"")
			switch strings.ToLower(inner) {
			case "public":
				return "2200"
			case "dbo":
				return "2201"
			case "pg_catalog":
				return "11"
			case "information_schema":
				return "13000"
			}
			return inner
		}
	}
	return strings.TrimSpace(strings.Trim(s, "'\""))
}

func evaluateSingleConditionMap(rec map[string]any, whereStr string) bool {
	whereStr = strings.TrimRight(strings.TrimSpace(whereStr), ";")
	for {
		if inner, ok := sqlutil.StripParentheses(whereStr); ok {
			whereStr = inner
		} else {
			break
		}
	}

	lookupRec := func(col string) (any, bool) {
		val, ok := rec[col]
		if !ok {
			if idx := strings.Index(col, "."); idx != -1 {
				val, ok = rec[col[idx+1:]]
			}
		}
		if !ok {
			for k, v := range rec {
				if strings.EqualFold(k, col) {
					return v, true
				}
				if idx := strings.Index(k, "."); idx != -1 && strings.EqualFold(k[idx+1:], col) {
					return v, true
				}
				if idx := strings.Index(col, "."); idx != -1 && strings.EqualFold(k, col[idx+1:]) {
					return v, true
				}
			}
		}
		if !ok {
			upperCol := strings.ToUpper(col)
			if strings.Contains(upperCol, "IS_MS_SHIPPED") {
				if v, ok2 := rec["is_ms_shipped"]; ok2 {
					return v, true
				}
			}
			if strings.Contains(upperCol, "USES_NATIVE_COMPILATION") {
				if v, ok2 := rec["is_natively_compiled"]; ok2 {
					return v, true
				}
				return int32(0), true
			}
			if strings.Contains(upperCol, "IS_EXECUTION_REPLICATED") {
				if v, ok2 := rec["is_execution_replicated"]; ok2 {
					return v, true
				}
				return int32(0), true
			}
			if strings.Contains(upperCol, "MICROSOFT_DATABASE_TOOLS_SUPPORT") {
				return int32(0), true
			}
		}
		return val, ok
	}

	// 1. IS NULL / IS NOT NULL
	if pred, ok := sqlutil.ParseIsNullPredicate(whereStr); ok {
		val, ok := lookupRec(pred.Column)
		if pred.IsNot {
			return ok && val != nil
		}
		return !ok || val == nil
	}

	// 2. IN / NOT IN
	if pred, ok := sqlutil.ParseInPredicate(whereStr); ok {
		val, ok := lookupRec(pred.Column)
		if !ok || val == nil {
			return pred.IsNot
		}
		strVal := fmt.Sprintf("%v", val)
		found := false
		for _, item := range pred.Items {
			item = resolveVirtualLiteralCast(item)
			if strings.EqualFold(strVal, item) || strings.EqualFold(strings.TrimRight(strVal, " "), strings.TrimRight(item, " ")) {
				found = true
				break
			}
		}
		if pred.IsNot {
			return !found
		}
		return found
	}

	// 3. ANY clause: e.g. col = ANY(...) or col != ANY(...)
	if pred, ok := sqlutil.ParseAnyPredicate(whereStr); ok {
		val, ok := lookupRec(pred.Column)
		if !ok || val == nil {
			return pred.Op == "!=" || pred.Op == "<>"
		}
		strVal := fmt.Sprintf("%v", val)
		found := false
		for _, item := range pred.Items {
			item = resolveVirtualLiteralCast(item)
			if strings.EqualFold(strVal, item) || strings.EqualFold(strings.TrimRight(strVal, " "), strings.TrimRight(item, " ")) {
				found = true
				break
			}
		}
		if pred.Op == "=" {
			return found
		}
		return !found
	}

	if comp, ok := sqlutil.ParseBinaryComparison(whereStr); ok {
		colName := comp.Column
		op := comp.Op
		rawTarget := comp.RightRaw
		target := resolveVirtualLiteralCast(rawTarget)
		if target == "" {
			target = comp.RightClean
		}

		// Handle Join conditions (e.g. "c"."relnamespace" = "n"."oid" or "n"."oid" = "c"."relnamespace")
		targetCol := cleanIdentifier(rawTarget)
		if op == "=" {
			if (colName == "relnamespace" || strings.HasSuffix(colName, "relnamespace")) &&
				(targetCol == "oid" || strings.HasSuffix(targetCol, "oid") || targetCol == "relnamespace") {
				return true
			}
			if (targetCol == "relnamespace" || strings.HasSuffix(targetCol, "relnamespace")) &&
				(colName == "oid" || strings.HasSuffix(colName, "oid") || colName == "relnamespace") {
				return true
			}
		}

		val, ok := lookupRec(colName)
		if !ok || val == nil {
			return op == "!=" || op == "<>" || op == "!~" || op == "!~*"
		}

		strVal := fmt.Sprintf("%v", val)
		switch op {
		case "=":
			if b, ok := val.(bool); ok {
				if b {
					return target == "1" || strings.EqualFold(target, "true")
				}
				return target == "0" || strings.EqualFold(target, "false")
			}
			return strings.EqualFold(strVal, target) || strings.EqualFold(strings.TrimRight(strVal, " "), strings.TrimRight(target, " "))
		case "!=", "<>":
			if b, ok := val.(bool); ok {
				if b {
					return !(target == "1" || strings.EqualFold(target, "true"))
				}
				return !(target == "0" || strings.EqualFold(target, "false"))
			}
			return !strings.EqualFold(strVal, target) && !strings.EqualFold(strings.TrimRight(strVal, " "), strings.TrimRight(target, " "))
		case "~", "~*":
			rePat := target
			if op == "~*" {
				rePat = "(?i)" + rePat
			}
			re, err := sqlutil.CompileCachedRegex(rePat)
			if err != nil {
				return false
			}
			return re.MatchString(strVal)
		case "!~", "!~*":
			rePat := target
			if op == "!~*" {
				rePat = "(?i)" + rePat
			}
			re, err := sqlutil.CompileCachedRegex(rePat)
			if err != nil {
				return false
			}
			return !re.MatchString(strVal)
		case ">", ">=", "<", "<=":
			if n1, err1 := strconv.ParseFloat(strVal, 64); err1 == nil {
				if n2, err2 := strconv.ParseFloat(target, 64); err2 == nil {
					switch op {
					case ">":
						return n1 > n2
					case ">=":
						return n1 >= n2
					case "<":
						return n1 < n2
					case "<=":
						return n1 <= n2
					}
				}
			}
			return false
		case "LIKE", "ILIKE":
			return sqlutil.MatchLike(target, strVal, true)
		case "NOT LIKE", "NOT ILIKE":
			return !sqlutil.MatchLike(target, strVal, true)
		}
	}

	return true
}

func splitLogicalConditions(whereStr, op string) []string {
	cleanOp := strings.TrimSpace(op)
	opLen := len(cleanOp)
	if opLen == 0 {
		return []string{whereStr}
	}
	var parts []string
	parenDepth := 0
	inQuote := false
	quoteChar := byte(0)
	lastIdx := 0

	for i := 0; i < len(whereStr); i++ {
		ch := whereStr[i]
		if inQuote {
			if ch == quoteChar {
				inQuote = false
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			inQuote = true
			quoteChar = ch
			continue
		}
		if ch == '(' || ch == '[' {
			parenDepth++
			continue
		}
		if ch == ')' || ch == ']' {
			if parenDepth > 0 {
				parenDepth--
			}
			continue
		}
		if parenDepth == 0 && i+opLen <= len(whereStr) {
			beforeOk := (i == 0) || isWhitespaceOrPunctByte(whereStr[i-1])
			afterOk := (i+opLen == len(whereStr)) || isWhitespaceOrPunctByte(whereStr[i+opLen])
			if beforeOk && afterOk && strings.EqualFold(whereStr[i:i+opLen], cleanOp) {
				part := strings.TrimSpace(whereStr[lastIdx:i])
				if part != "" {
					parts = append(parts, part)
				}
				lastIdx = i + opLen
				i += opLen - 1
			}
		}
	}
	if lastIdx < len(whereStr) {
		part := strings.TrimSpace(whereStr[lastIdx:])
		if part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

func splitScalarProjections(s string) []string {
	var res []string
	var cur strings.Builder
	inSingleQuote := false
	inDoubleQuote := false
	parenDepth := 0

	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '\'' && !inDoubleQuote {
			inSingleQuote = !inSingleQuote
			cur.WriteByte(ch)
			continue
		}
		if ch == '"' && !inSingleQuote {
			inDoubleQuote = !inDoubleQuote
			cur.WriteByte(ch)
			continue
		}
		if inSingleQuote || inDoubleQuote {
			cur.WriteByte(ch)
			continue
		}
		if ch == '(' {
			parenDepth++
			cur.WriteByte(ch)
			continue
		}
		if ch == ')' {
			if parenDepth > 0 {
				parenDepth--
			}
			cur.WriteByte(ch)
			continue
		}
		if ch == ',' && parenDepth == 0 {
			res = append(res, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(ch)
	}
	if cur.Len() > 0 {
		res = append(res, strings.TrimSpace(cur.String()))
	}
	return res
}

func parseTopLevelAssignment(s string) (alias string, colExpr string, ok bool) {
	if sqlutil.FindTopLevelKeyword(s, "AS") != -1 {
		return "", s, false
	}
	eqIdx := sqlutil.FindTopLevelChar(s, '=')
	if eqIdx == -1 {
		return "", s, false
	}
	left := strings.TrimSpace(s[:eqIdx])
	right := strings.TrimSpace(s[eqIdx+1:])
	if left == "" || right == "" || strings.Contains(left, ".") {
		return "", s, false
	}
	upperLeft := strings.ToUpper(left)
	if strings.HasPrefix(upperLeft, "CASE") || strings.HasPrefix(upperLeft, "WHEN") {
		return "", s, false
	}
	cleaned := sqlutil.CleanIdentifier(left)
	if strings.Contains(cleaned, " ") && !strings.HasPrefix(left, "[") && !strings.HasPrefix(left, "\"") && !strings.HasPrefix(left, "'") {
		return "", s, false
	}
	return cleaned, right, true
}

func cleanIdentifier(s string) string {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "(") || strings.Contains(s, " ") {
		return sqlutil.CleanIdentifier(s)
	}
	parts := strings.Split(s, ".")
	last := parts[len(parts)-1]
	return sqlutil.CleanIdentifier(last)
}

func getMapValueCaseInsensitive(rec map[string]any, col string) any {
	if val, ok := rec[col]; ok {
		return val
	}
	_, leaf, hasLeaf := proc.ParseQualifiedIdent(col)
	if hasLeaf && leaf != "" && leaf != col {
		if val, ok := rec[leaf]; ok {
			return val
		}
	}
	for k, v := range rec {
		if strings.EqualFold(k, col) {
			return v
		}
		if hasLeaf && leaf != "" && strings.EqualFold(k, leaf) {
			return v
		}
	}
	return nil
}

func handleVirtualAggregate(filteredRows []map[string]any, projStr string) (*Result, bool, error) {
	trimmed := strings.TrimSpace(projStr)
	upper := strings.ToUpper(trimmed)
	if !strings.HasPrefix(upper, "STRING_AGG(") && !strings.HasPrefix(upper, "COUNT(") {
		return nil, false, nil
	}

	alias := ""
	colExpr := trimmed
	if asIdx := sqlutil.FindTopLevelKeyword(trimmed, "AS"); asIdx != -1 {
		alias = cleanIdentifier(strings.TrimSpace(trimmed[asIdx+2:]))
		colExpr = strings.TrimSpace(trimmed[:asIdx])
	} else if a, expr, ok := parseImplicitAlias(trimmed); ok {
		alias = a
		colExpr = expr
	}

	upperExpr := strings.ToUpper(colExpr)
	if strings.HasPrefix(upperExpr, "COUNT(") && strings.HasSuffix(upperExpr, ")") {
		inner := strings.TrimSpace(colExpr[len("COUNT(") : len(colExpr)-1])
		var cnt int64
		if inner == "*" || inner == "1" {
			cnt = int64(len(filteredRows))
		} else {
			argCol := cleanIdentifier(inner)
			for _, fr := range filteredRows {
				if v := getMapValueCaseInsensitive(fr, argCol); v != nil {
					cnt++
				}
			}
		}
		outCol := alias
		if outCol == "" {
			outCol = "count"
		}
		return &Result{
			Columns: []string{outCol},
			Rows: []map[string]any{
				{outCol: cnt},
			},
		}, true, nil
	}

	if strings.HasPrefix(upperExpr, "STRING_AGG(") && strings.HasSuffix(upperExpr, ")") {
		inner := colExpr[len("STRING_AGG(") : len(colExpr)-1]
		parts := sqlutil.SplitTopLevel(inner, ',')
		if len(parts) >= 1 {
			argCol := cleanIdentifier(strings.TrimSpace(parts[0]))
			delim := ""
			if len(parts) >= 2 {
				delim = strings.Trim(strings.TrimSpace(parts[1]), "'\"")
			}
			var vals []string
			for _, fr := range filteredRows {
				v := getMapValueCaseInsensitive(fr, argCol)
				if v != nil {
					s := fmt.Sprintf("%v", v)
					if s != "" {
						vals = append(vals, s)
					}
				}
			}
			resStr := strings.Join(vals, delim)
			outCol := alias
			if outCol == "" {
				outCol = "string_agg"
			}
			return &Result{
				Columns: []string{outCol},
				Rows: []map[string]any{
					{outCol: resStr},
				},
			}, true, nil
		}
	}

	return nil, false, nil
}

