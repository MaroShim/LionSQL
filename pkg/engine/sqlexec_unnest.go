package engine

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"lionsql/pkg/execution"
	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

func isUnnestSelect(query string) bool {
	trimmed := strings.TrimSpace(query)
	if !sqlutil.HasPrefixKeyword(trimmed, "SELECT") {
		return false
	}
	fromIdx := sqlutil.FindTopLevelKeyword(trimmed, "FROM")
	if fromIdx == -1 {
		return false
	}
	afterFrom := strings.TrimSpace(trimmed[fromIdx+4:])
	rem, ok := sqlutil.TrimPrefixKeyword(afterFrom, "UNNEST")
	if !ok {
		return false
	}
	rem = strings.TrimSpace(rem)
	return strings.HasPrefix(rem, "(")
}

func (s *Coordinator) execUnnestSelect(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")

	fromIdx := sqlutil.FindTopLevelKeyword(cleaned, "FROM")
	if fromIdx == -1 {
		return nil, fmt.Errorf("invalid UNNEST query: missing FROM")
	}
	projStr := strings.TrimSpace(cleaned[6:fromIdx])

	fnIdx := sqlutil.FindTopLevelKeyword(cleaned[fromIdx+4:], "UNNEST")
	if fnIdx == -1 {
		return nil, fmt.Errorf("invalid UNNEST query: missing UNNEST")
	}

	openParen := fromIdx + 4 + fnIdx + len("UNNEST")
	for openParen < len(cleaned) && cleaned[openParen] != '(' {
		openParen++
	}
	if openParen >= len(cleaned) {
		return nil, fmt.Errorf("invalid UNNEST query: missing opening parenthesis")
	}

	closeParen := sqlutil.FindMatchingParen(cleaned, openParen)
	if closeParen == -1 {
		return nil, fmt.Errorf("invalid UNNEST query: unclosed parenthesis")
	}

	argsRaw := strings.TrimSpace(cleaned[openParen+1 : closeParen])
	if argsRaw == "" {
		return nil, fmt.Errorf("UNNEST requires at least one array argument")
	}
	argParts := splitUnnestArgs(argsRaw)
	if len(argParts) == 0 {
		return nil, fmt.Errorf("UNNEST requires at least one array argument")
	}

	rest := strings.TrimSpace(cleaned[closeParen+1:])

	// Parse optional WITH ORDINALITY
	withOrdinality := false
	if rem, ok := sqlutil.TrimPrefixKeyword(rest, "WITH"); ok {
		remTrim := strings.TrimSpace(rem)
		if remOrd, okOrd := sqlutil.TrimPrefixKeyword(remTrim, "ORDINALITY"); okOrd {
			withOrdinality = true
			rest = strings.TrimSpace(remOrd)
		}
	}

	// Split trailing WHERE / ORDER BY / LIMIT / OFFSET clauses from alias part
	whereClause := ""
	var limitCount int64 = -1
	var offsetCount int64 = 0

	tailStart := len(rest)
	for _, kw := range []string{"WHERE", "ORDER", "LIMIT", "OFFSET"} {
		if idx := sqlutil.FindTopLevelKeyword(rest, kw); idx != -1 && idx < tailStart {
			tailStart = idx
		}
	}
	aliasPart := strings.TrimSpace(rest[:tailStart])
	tailPart := strings.TrimSpace(rest[tailStart:])

	if tailPart != "" {
		if whereIdx := sqlutil.FindTopLevelKeyword(tailPart, "WHERE"); whereIdx != -1 {
			afterWhere := strings.TrimSpace(tailPart[whereIdx+5:])
			wEnd := len(afterWhere)
			for _, kw := range []string{"ORDER", "LIMIT", "OFFSET"} {
				if idx := sqlutil.FindTopLevelKeyword(afterWhere, kw); idx != -1 && idx < wEnd {
					wEnd = idx
				}
			}
			whereClause = strings.TrimSpace(afterWhere[:wEnd])
			if whereClause == "" {
				return nil, fmt.Errorf("syntax error: empty WHERE clause in UNNEST query")
			}
		}
		if limIdx := sqlutil.FindTopLevelKeyword(tailPart, "LIMIT"); limIdx != -1 {
			afterLim := strings.TrimSpace(tailPart[limIdx+5:])
			lEnd := len(afterLim)
			for _, kw := range []string{"OFFSET"} {
				if idx := sqlutil.FindTopLevelKeyword(afterLim, kw); idx != -1 && idx < lEnd {
					lEnd = idx
				}
			}
			limStr := strings.TrimSpace(afterLim[:lEnd])
			n, err := strconv.ParseInt(limStr, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid LIMIT value %q in UNNEST query", limStr)
			}
			if n < 0 {
				return nil, fmt.Errorf("LIMIT must not be negative")
			}
			limitCount = n
		}
		if offIdx := sqlutil.FindTopLevelKeyword(tailPart, "OFFSET"); offIdx != -1 {
			afterOff := strings.TrimSpace(tailPart[offIdx+6:])
			oEnd := len(afterOff)
			for _, kw := range []string{"LIMIT"} {
				if idx := sqlutil.FindTopLevelKeyword(afterOff, kw); idx != -1 && idx < oEnd {
					oEnd = idx
				}
			}
			offStr := strings.TrimSpace(afterOff[:oEnd])
			n, err := strconv.ParseInt(offStr, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid OFFSET value %q in UNNEST query", offStr)
			}
			if n < 0 {
				return nil, fmt.Errorf("OFFSET must not be negative")
			}
			offsetCount = n
		}
	}

	// Parse [AS] table_alias [(col1, col2, ...)]
	alias := "unnest"
	var colAliases []string
	if aliasPart != "" {
		if rem, ok := sqlutil.TrimPrefixKeyword(aliasPart, "AS"); ok {
			aliasPart = strings.TrimSpace(rem)
		}
		if lp := sqlutil.FindTopLevelChar(aliasPart, '('); lp != -1 {
			rp := sqlutil.FindMatchingParen(aliasPart, lp)
			if rp == -1 {
				return nil, fmt.Errorf("invalid UNNEST column alias list: unclosed parenthesis")
			}
			if trailing := strings.TrimSpace(aliasPart[rp+1:]); trailing != "" {
				return nil, fmt.Errorf("syntax error near %q in UNNEST alias", trailing)
			}
			if tName := strings.TrimSpace(aliasPart[:lp]); tName != "" {
				alias = cleanIdentifier(tName)
			}
			colsStr := aliasPart[lp+1 : rp]
			for _, c := range sqlutil.SplitTopLevel(colsStr, ',') {
				if col := cleanIdentifier(c); col != "" {
					colAliases = append(colAliases, col)
				}
			}
			if len(colAliases) == 0 {
				return nil, fmt.Errorf("invalid UNNEST column alias list: empty column list")
			}
		} else if aliasPart != "" {
			if len(sqlutil.SplitTopLevel(aliasPart, ' ')) > 1 {
				return nil, fmt.Errorf("syntax error near %q in UNNEST alias", aliasPart)
			}
			alias = cleanIdentifier(aliasPart)
		}
	}

	// Decode each array argument
	arrays := make([][]any, len(argParts))
	maxLen := 0
	for i, rawArg := range argParts {
		elems, err := parseUnnestArrayArg(rawArg, cs)
		if err != nil {
			return nil, fmt.Errorf("UNNEST argument %d: %w", i+1, err)
		}
		arrays[i] = elems
		if len(elems) > maxLen {
			maxLen = len(elems)
		}
	}
	if maxLen > 1000000 {
		return nil, fmt.Errorf("UNNEST exceeded maximum row limit of 1,000,000 (requested %d)", maxLen)
	}

	// Build default column names for UNNEST output
	numSrcCols := len(arrays)
	if withOrdinality {
		numSrcCols++
	}
	if len(colAliases) > numSrcCols {
		return nil, fmt.Errorf("table %q has %d columns available but %d columns specified", alias, numSrcCols, len(colAliases))
	}
	srcColNames := make([]string, numSrcCols)
	for i := 0; i < len(arrays); i++ {
		if i < len(colAliases) {
			srcColNames[i] = colAliases[i]
		} else if len(arrays) == 1 && !withOrdinality {
			if alias != "" && alias != "unnest" {
				srcColNames[i] = alias
			} else {
				srcColNames[i] = "unnest"
			}
		} else if i == 0 {
			srcColNames[i] = "unnest"
		} else {
			srcColNames[i] = fmt.Sprintf("unnest_%d", i+1)
		}
	}
	if withOrdinality {
		if len(arrays) < len(colAliases) {
			srcColNames[len(arrays)] = colAliases[len(arrays)]
		} else {
			srcColNames[len(arrays)] = "ordinality"
		}
	}

	validCols := make(map[string]struct{}, len(srcColNames))
	for _, cn := range srcColNames {
		validCols[strings.ToLower(cn)] = struct{}{}
	}

	var sessionVars map[string]any
	if cs != nil {
		sessionVars = cs.EvalContextMap()
	}

	// Parse & validate WHERE expression if present
	var whereExpr proc.Expr
	if whereClause != "" {
		wp := proc.NewParser(proc.NewLexer(whereClause))
		whereExpr = wp.ParseExpr()
		if len(wp.Errors()) > 0 || whereExpr == nil {
			return nil, fmt.Errorf("invalid WHERE expression in UNNEST query: %s", whereClause)
		}
		if err := validateUnnestExprCols(whereClause, alias, validCols, sessionVars); err != nil {
			return nil, err
		}
	}

	// Parse & validate projection list
	projParts := sqlutil.SplitTopLevel(projStr, ',')
	isWildcard := len(projParts) == 0 || (len(projParts) == 1 && (strings.TrimSpace(projParts[0]) == "*" || strings.EqualFold(strings.TrimSpace(projParts[0]), alias+".*")))

	type unnestProj struct {
		colName string
		expr    proc.Expr
		raw     string
	}
	var projs []unnestProj
	var outCols []string
	if isWildcard {
		outCols = append(outCols, srcColNames...)
	} else {
		for _, p := range projParts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			exprPart := p
			colOut := p
			if lhs, rhs, ok := sqlutil.SplitAsAlias(p); ok {
				exprPart = strings.TrimSpace(lhs)
				colOut = cleanIdentifier(rhs)
			} else if dot := strings.LastIndex(p, "."); dot != -1 && !strings.ContainsAny(p, "()+-*/ ") {
				colOut = cleanIdentifier(p[dot+1:])
			} else {
				colOut = cleanIdentifier(p)
			}
			ep := proc.NewParser(proc.NewLexer(exprPart))
			parsed := ep.ParseExpr()
			if len(ep.Errors()) > 0 || parsed == nil {
				return nil, fmt.Errorf("invalid projection expression %q in UNNEST query", exprPart)
			}
			if err := validateUnnestExprCols(exprPart, alias, validCols, sessionVars); err != nil {
				return nil, err
			}
			projs = append(projs, unnestProj{
				colName: colOut,
				expr:    parsed,
				raw:     exprPart,
			})
			outCols = append(outCols, colOut)
		}
	}

	rows := make([]map[string]any, 0, maxLen)
	values := make([][]any, 0, maxLen)

	var matchedCount int64
	for r := 0; r < maxLen; r++ {
		rowMap := make(map[string]any, numSrcCols*2+len(sessionVars))
		for k, v := range sessionVars {
			rowMap[k] = v
		}
		srcVals := make([]any, numSrcCols)
		for c := 0; c < len(arrays); c++ {
			var v any
			if r < len(arrays[c]) {
				v = arrays[c][r]
			}
			srcVals[c] = v
			cn := srcColNames[c]
			rowMap[cn] = v
			rowMap[strings.ToLower(cn)] = v
			if alias != "" {
				rowMap[alias+"."+cn] = v
				rowMap[strings.ToLower(alias)+"."+strings.ToLower(cn)] = v
			}
		}
		if withOrdinality {
			ordVal := int64(r + 1)
			srcVals[len(arrays)] = ordVal
			cn := srcColNames[len(arrays)]
			rowMap[cn] = ordVal
			rowMap[strings.ToLower(cn)] = ordVal
			if alias != "" {
				rowMap[alias+"."+cn] = ordVal
				rowMap[strings.ToLower(alias)+"."+strings.ToLower(cn)] = ordVal
			}
		}

		if whereExpr != nil {
			matched, err := execution.EvalTupleBoolExprWithContextErr(execution.Tuple{}, whereExpr, nil, rowMap)
			if err != nil {
				return nil, err
			}
			if !matched {
				continue
			}
		}

		matchedCount++
		if matchedCount <= offsetCount {
			continue
		}
		if limitCount >= 0 && int64(len(values)) >= limitCount {
			break
		}

		if isWildcard {
			outRow := make(map[string]any, numSrcCols)
			for i, cn := range srcColNames {
				outRow[cn] = srcVals[i]
			}
			rows = append(rows, outRow)
			values = append(values, srcVals)
		} else {
			outRow := make(map[string]any, len(projs))
			outVals := make([]any, len(projs))
			for i, pr := range projs {
				var v any
				if pr.expr != nil {
					evalVal, evalErr := proc.EvalRowExpr(pr.expr, rowMap, nil)
					if evalErr != nil {
						return nil, evalErr
					}
					v = normalizeUnnestEvalValue(evalVal)
				} else if mv, ok := rowMap[pr.raw]; ok {
					v = mv
				}
				outRow[pr.colName] = v
				outVals[i] = v
			}
			rows = append(rows, outRow)
			values = append(values, outVals)
		}
	}

	return &QueryResult{
		Success:    true,
		Command:    "SELECT",
		Columns:    outCols,
		Rows:       rows,
		Values:     values,
		DurationUS: time.Since(start).Microseconds(),
	}, nil
}

func validateUnnestExprCols(exprStr, alias string, validCols map[string]struct{}, sessionVars map[string]any) error {
	refs := planner.ExtractColumnRefs(exprStr)
	for _, ref := range refs {
		if ref.Column == "*" {
			if ref.TableOrAlias != "" && !strings.EqualFold(ref.TableOrAlias, alias) {
				return fmt.Errorf("missing FROM-clause entry for table %q", ref.TableOrAlias)
			}
			continue
		}
		if ref.TableOrAlias != "" && !strings.EqualFold(ref.TableOrAlias, alias) {
			return fmt.Errorf("missing FROM-clause entry for table %q", ref.TableOrAlias)
		}
		lowerCol := strings.ToLower(ref.Column)
		if _, ok := validCols[lowerCol]; ok {
			continue
		}
		if sessionVars != nil {
			if _, ok := sessionVars[ref.Column]; ok {
				continue
			}
			if _, ok := sessionVars[lowerCol]; ok {
				continue
			}
		}
		return fmt.Errorf("column %q does not exist", ref.Column)
	}
	return nil
}

func splitUnnestArgs(s string) []string {
	var parts []string
	parenDepth := 0
	bracketDepth := 0
	inSingle := false
	inDouble := false
	start := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inSingle {
			if ch == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
				} else {
					inSingle = false
				}
			}
			continue
		}
		if inDouble {
			if ch == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if ch == '"' {
				inDouble = false
			}
			continue
		}
		switch ch {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '(':
			parenDepth++
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
		case '[':
			bracketDepth++
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
		case ',':
			if parenDepth == 0 && bracketDepth == 0 {
				parts = append(parts, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	if tail := strings.TrimSpace(s[start:]); tail != "" {
		parts = append(parts, tail)
	}
	return parts
}

func normalizeUnnestEvalValue(v any) any {
	if sv, ok := v.(storage.Value); ok {
		return formatStorageValue(sv)
	}
	return v
}

func parseUnnestArrayArg(raw string, cs *ClientSession) ([]any, error) {
	expr := strings.TrimSpace(raw)
	castType := ""

	// Strip trailing PostgreSQL type cast(s), e.g. ::text[], ::varchar(64)[], ::int4[]
	for {
		castIdx := sqlutil.FindTopLevelChar(expr, ':')
		if castIdx == -1 || castIdx+1 >= len(expr) || expr[castIdx+1] != ':' {
			break
		}
		castSpec := strings.TrimSpace(expr[castIdx+2:])
		if castType == "" {
			castType = strings.ToLower(castSpec)
		}
		expr = strings.TrimSpace(expr[:castIdx])
	}

	if strings.EqualFold(expr, "NULL") || expr == "" {
		return nil, nil
	}

	// Resolve session variable if @var
	if strings.HasPrefix(expr, "@") && cs != nil {
		cs.Mu.Lock()
		if v, ok := cs.Vars[expr]; ok && v != nil {
			expr = fmt.Sprintf("%v", v)
		}
		cs.Mu.Unlock()
	}

	// Handle SQL ARRAY[...] literal
	if rem, ok := sqlutil.TrimPrefixKeyword(expr, "ARRAY"); ok {
		remTrim := strings.TrimSpace(rem)
		if strings.HasPrefix(remTrim, "[") && strings.HasSuffix(remTrim, "]") {
			inner := strings.TrimSpace(remTrim[1 : len(remTrim)-1])
			if inner == "" {
				return nil, nil
			}
			parts := sqlutil.SplitTopLevel(inner, ',')
			out := make([]any, 0, len(parts))
			for _, p := range parts {
				pTrim := strings.TrimSpace(p)
				if strings.EqualFold(pTrim, "NULL") {
					out = append(out, nil)
					continue
				}
				ep := proc.NewParser(proc.NewLexer(pTrim))
				if parsed := ep.ParseExpr(); parsed != nil && len(ep.Errors()) == 0 {
					if val, err := proc.EvalRowExpr(parsed, nil, nil); err == nil {
						out = append(out, castUnnestElement(normalizeUnnestEvalValue(val), false, castType))
						continue
					}
				}
				out = append(out, castUnnestElement(strings.Trim(pTrim, "'"), false, castType))
			}
			return out, nil
		}
	}

	// Handle single-quoted PG array literal '{...}'
	if len(expr) >= 2 && expr[0] == '\'' && expr[len(expr)-1] == '\'' {
		expr = strings.ReplaceAll(expr[1:len(expr)-1], "''", "'")
	}

	expr = strings.TrimSpace(expr)
	if !strings.HasPrefix(expr, "{") || !strings.HasSuffix(expr, "}") {
		return nil, fmt.Errorf("expected array literal, got %q", raw)
	}
	inner := strings.TrimSpace(expr[1 : len(expr)-1])
	if inner == "" {
		return nil, nil
	}

	// Parse PostgreSQL {elem1, "elem,2", NULL} array syntax
	var out []any
	i := 0
	for i < len(inner) {
		for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t') {
			i++
		}
		if i >= len(inner) {
			break
		}
		if inner[i] == '"' {
			i++
			var sb strings.Builder
			for i < len(inner) {
				if inner[i] == '\\' && i+1 < len(inner) {
					sb.WriteByte(inner[i+1])
					i += 2
					continue
				}
				if inner[i] == '"' {
					i++
					break
				}
				sb.WriteByte(inner[i])
				i++
			}
			out = append(out, castUnnestElement(sb.String(), false, castType))
			for i < len(inner) && inner[i] != ',' {
				i++
			}
			if i < len(inner) && inner[i] == ',' {
				i++
			}
			continue
		}

		start := i
		for i < len(inner) && inner[i] != ',' {
			i++
		}
		tok := strings.TrimSpace(inner[start:i])
		if i < len(inner) && inner[i] == ',' {
			i++
		}
		if strings.EqualFold(tok, "NULL") {
			out = append(out, nil)
		} else {
			out = append(out, castUnnestElement(tok, false, castType))
		}
	}
	return out, nil
}

func castUnnestElement(val any, isNull bool, castType string) any {
	if isNull || val == nil {
		return nil
	}
	base := strings.TrimSuffix(strings.TrimSpace(castType), "[]")
	if lp := strings.IndexByte(base, '('); lp != -1 {
		base = strings.TrimSpace(base[:lp])
	}
	s := fmt.Sprintf("%v", val)
	switch base {
	case "int", "int2", "int4", "int8", "integer", "smallint", "bigint", "serial", "bigserial":
		if iv, err := strconv.ParseInt(s, 10, 64); err == nil {
			return iv
		}
	case "float", "float4", "float8", "real", "double", "double precision", "numeric", "decimal":
		if fv, err := strconv.ParseFloat(s, 64); err == nil {
			return fv
		}
	case "bool", "boolean":
		if strings.EqualFold(s, "true") || s == "t" || s == "1" {
			return true
		}
		if strings.EqualFold(s, "false") || s == "f" || s == "0" {
			return false
		}
	}
	return val
}
