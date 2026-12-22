package planner

import (
	"fmt"
	"strings"

	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
)

// DecorrelateSubqueries inspects the query's WHERE clause and transforms correlated or equijoin
// subqueries (such as EXISTS and IN) into SEMI or ANTI joins.
func (p *Planner) DecorrelateSubqueries(q *QueryInfo, tableExists func(string) bool) error {
	if q == nil || q.WhereClause == "" {
		return nil
	}

	// 1. Decorrelate [NOT] EXISTS (SELECT ... FROM ... WHERE ...)
	p.decorrelateExists(q, tableExists)

	// 2. Decorrelate [col] [NOT] IN (SELECT ... FROM ... [WHERE ...])
	if err := p.decorrelateIn(q, tableExists); err != nil {
		return err
	}

	if len(q.Joins) > 0 && q.Join == nil {
		q.Join = q.Joins[0]
	}
	return nil
}

func (p *Planner) decorrelateExists(q *QueryInfo, tableExists func(string) bool) {
	for {
		mStart, mEnd, prefix, innerSQL, found := findExistsSubqueryParen(q.WhereClause)
		if !found {
			break
		}
		if isInsideOrBranch(q.WhereClause, mStart, mEnd) || isInsideCaseExpr(q.WhereClause, mStart) {
			break
		}

		isNot := sqlutil.ContainsKeyword(prefix, "NOT", false)
		_, subTbl, subAlias, subWhere, ok := parseInnerSelectWithProj(innerSQL)
		if !ok || subTbl == "" {
			break
		}
		if subAlias == "" {
			subAlias = subTbl
		}
		if tableExists != nil && !tableExists(subTbl) {
			break
		}

		// Look for correlation conditions in subWhere (e.g. o.user_id = u.id)
		for strings.HasPrefix(subWhere, "(") && strings.HasSuffix(subWhere, ")") && sqlutil.FindMatchingParen(subWhere, 0) == len(subWhere)-1 {
			subWhere = strings.TrimSpace(subWhere[1 : len(subWhere)-1])
		}
		conds := splitAndConditions(subWhere)
		var leftKey, rightKey string
		var remainingConds []string

		outerNames := []string{strings.ToLower(cleanIdent(q.TableName)), strings.ToLower(cleanIdent(q.TableAlias)), strings.ToLower(q.TableName), strings.ToLower(q.TableAlias)}
		innerNames := []string{strings.ToLower(cleanIdent(subTbl)), strings.ToLower(cleanIdent(subAlias)), strings.ToLower(subTbl), strings.ToLower(subAlias)}

		for _, c := range conds {
			cOrig := strings.TrimSpace(c)
			if cOrig == "" {
				continue
			}
			cTrim := cOrig
			for strings.HasPrefix(cTrim, "(") && strings.HasSuffix(cTrim, ")") && sqlutil.FindMatchingParen(cTrim, 0) == len(cTrim)-1 {
				cTrim = strings.TrimSpace(cTrim[1 : len(cTrim)-1])
			}
			if cTrim == "" {
				continue
			}
			if eqIdx := sqlutil.FindTopLevelChar(cTrim, '='); eqIdx > 0 && eqIdx < len(cTrim)-1 && leftKey == "" {
				prev, next := cTrim[eqIdx-1], cTrim[eqIdx+1]
				if prev != '!' && prev != '<' && prev != '>' && prev != '=' && next != '=' {
					p1 := strings.TrimSpace(cTrim[:eqIdx])
					p2 := strings.TrimSpace(cTrim[eqIdx+1:])
					for strings.HasPrefix(p1, "(") && strings.HasSuffix(p1, ")") && sqlutil.FindMatchingParen(p1, 0) == len(p1)-1 {
						p1 = strings.TrimSpace(p1[1 : len(p1)-1])
					}
					for strings.HasPrefix(p2, "(") && strings.HasSuffix(p2, ")") && sqlutil.FindMatchingParen(p2, 0) == len(p2)-1 {
						p2 = strings.TrimSpace(p2[1 : len(p2)-1])
					}

					if isIdent(p1) && isIdent(p2) {
						p1Outer := hasPrefixTable(p1, outerNames)
						p2Outer := hasPrefixTable(p2, outerNames)
						p1Inner := hasPrefixTable(p1, innerNames)
						p2Inner := hasPrefixTable(p2, innerNames)

						if p1Outer && (p2Inner || !strings.Contains(p2, ".")) {
							leftKey = p1
							rightKey = p2
							continue
						} else if p2Outer && (p1Inner || !strings.Contains(p1, ".")) {
							leftKey = p2
							rightKey = p1
							continue
						} else if p1Inner && !strings.Contains(p2, ".") && !p2Inner {
							leftKey = p2
							rightKey = p1
							continue
						} else if p2Inner && !strings.Contains(p1, ".") && !p1Inner {
							leftKey = p1
							rightKey = p2
							continue
						}
					}
				}
			}
			remainingConds = append(remainingConds, cOrig)
		}

		if leftKey == "" {
			// Uncorrelated EXISTS, leave for existing boolean resolution
			break
		}
		if hasOuterCorrelatedResidual(remainingConds, innerNames) {
			// Residual predicates that still reference outer tables cannot be evaluated as a
			// SEMI/ANTI join filter; keep the correlated subquery for row-by-row evaluation.
			break
		}

		jType := "SEMI"
		if isNot {
			jType = "ANTI"
		}

		var qualifiedConds []string
		for _, c := range remainingConds {
			qc := qualifyUnqualifiedCols(c, subAlias)
			if len(remainingConds) > 1 {
				qc = "(" + qc + ")"
			}
			qualifiedConds = append(qualifiedConds, qc)
		}

		join := &JoinInfo{
			Type:     jType,
			Table:    subTbl,
			Alias:    subAlias,
			LeftKey:  leftKey,
			RightKey: rightKey,
			Filter:   strings.Join(qualifiedConds, " AND "),
		}
		q.Joins = append(q.Joins, join)
		q.WhereClause = removeClause(q.WhereClause, mStart, mEnd)
	}
}

func (p *Planner) decorrelateIn(q *QueryInfo, tableExists func(string) bool) error {
	for {
		mStart, mEnd, prefix, innerSQL, found := findInSubqueryParen(q.WhereClause)
		if !found {
			break
		}
		if isInsideOrBranch(q.WhereClause, mStart, mEnd) || isInsideCaseExpr(q.WhereClause, mStart) {
			break
		}

		isNot := sqlutil.ContainsKeyword(prefix, "NOT", false)
		fields := strings.Fields(prefix)
		if len(fields) == 0 {
			break
		}
		var outerCol string
		for _, f := range fields {
			if !strings.EqualFold(f, "NOT") {
				outerCol = f
				break
			}
		}
		if outerCol == "" || strings.HasPrefix(strings.TrimSpace(outerCol), "(") {
			break
		}

		subProj, subTbl, subAlias, subWhere, ok := parseInnerSelectWithProj(innerSQL)
		if !ok || subTbl == "" || subProj == "" {
			break
		}

		// A subquery inside [col] IN (SELECT ...) must return only one column
		projCols := sqlutil.SplitTopLevel(subProj, ',')
		if len(projCols) > 1 {
			return fmt.Errorf("subquery must return only one column, returned %d", len(projCols))
		}

		if subAlias == "" {
			subAlias = subTbl
		}
		if tableExists != nil && !tableExists(subTbl) {
			break
		}

		jType := "SEMI"
		if isNot {
			jType = "ANTI_NULL_AWARE"
		}

		leftKey := outerCol
		outerPrefix := q.TableAlias
		if outerPrefix == "" {
			outerPrefix = q.TableName
		}
		if !strings.Contains(leftKey, ".") && outerPrefix != "" {
			leftKey = outerPrefix + "." + leftKey
		}

		rightKey := subProj
		if !strings.Contains(rightKey, ".") && subAlias != "" {
			rightKey = subAlias + "." + rightKey
		}

		subFilter := qualifyUnqualifiedCols(subWhere, subAlias)

		join := &JoinInfo{
			Type:     jType,
			Table:    subTbl,
			Alias:    subAlias,
			LeftKey:  leftKey,
			RightKey: rightKey,
			Filter:   subFilter,
		}
		q.Joins = append(q.Joins, join)
		q.WhereClause = removeClause(q.WhereClause, mStart, mEnd)
	}
	return nil
}

type subqueryScannerToken struct {
	text  string
	start int
	end   int
}

func tokenizeForSubqueryScan(s string) []subqueryScannerToken {
	var tokens []subqueryScannerToken
	i := 0
	n := len(s)
	for i < n {
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
			i++
		}
		if i >= n {
			break
		}
		if s[i] == '\'' {
			start := i
			i++
			for i < n {
				if s[i] == '\'' {
					if i+1 < n && s[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			tokens = append(tokens, subqueryScannerToken{text: s[start:i], start: start, end: i})
			continue
		}
		if s[i] == '(' || s[i] == ')' || s[i] == ',' || s[i] == '=' || s[i] == '<' || s[i] == '>' || s[i] == '!' {
			tokens = append(tokens, subqueryScannerToken{text: s[i : i+1], start: i, end: i + 1})
			i++
			continue
		}
		start := i
		for i < n && s[i] != ' ' && s[i] != '\t' && s[i] != '\n' && s[i] != '\r' &&
			s[i] != '(' && s[i] != ')' && s[i] != ',' && s[i] != '=' && s[i] != '<' && s[i] != '>' && s[i] != '!' && s[i] != '\'' {
			i++
		}
		if i > start {
			tokens = append(tokens, subqueryScannerToken{text: s[start:i], start: start, end: i})
		}
	}
	return tokens
}

func extractBalancedParen(s string, matchStart int, openParenIdx int) (int, int, string, string, bool) {
	depth := 0
	closeParenIdx := -1
	inQuote := false
	for i := openParenIdx; i < len(s); i++ {
		if s[i] == '\'' {
			if inQuote && i+1 < len(s) && s[i+1] == '\'' {
				i++
				continue
			}
			inQuote = !inQuote
			continue
		}
		if inQuote {
			continue
		}
		if s[i] == '(' {
			depth++
		} else if s[i] == ')' {
			depth--
			if depth == 0 {
				closeParenIdx = i
				break
			}
		}
	}
	if closeParenIdx == -1 {
		return 0, 0, "", "", false
	}
	inner := strings.TrimSpace(s[openParenIdx+1 : closeParenIdx])
	return matchStart, closeParenIdx + 1, s[matchStart:openParenIdx], inner, true
}

func findExistsSubqueryParen(s string) (matchStart int, matchEnd int, prefixStr string, innerSQL string, found bool) {
	tokens := tokenizeForSubqueryScan(s)
	subqueryDepth := 0
	var isSubParen []bool
	for i := 0; i < len(tokens); i++ {
		if tokens[i].text == "(" {
			isSub := i+1 < len(tokens) && (strings.EqualFold(tokens[i+1].text, "SELECT") || strings.EqualFold(tokens[i+1].text, "WITH"))
			isSubParen = append(isSubParen, isSub)
			if isSub {
				subqueryDepth++
			}
			continue
		}
		if tokens[i].text == ")" {
			if len(isSubParen) > 0 {
				if isSubParen[len(isSubParen)-1] && subqueryDepth > 0 {
					subqueryDepth--
				}
				isSubParen = isSubParen[:len(isSubParen)-1]
			}
			continue
		}
		if subqueryDepth == 0 && strings.EqualFold(tokens[i].text, "EXISTS") && i+1 < len(tokens) && tokens[i+1].text == "(" {
			startIdx := tokens[i].start
			if i > 0 && strings.EqualFold(tokens[i-1].text, "NOT") {
				startIdx = tokens[i-1].start
			}
			return extractBalancedParen(s, startIdx, tokens[i+1].start)
		}
	}
	return 0, 0, "", "", false
}

func findInSubqueryParen(s string) (matchStart int, matchEnd int, prefixStr string, innerSQL string, found bool) {
	tokens := tokenizeForSubqueryScan(s)
	subqueryDepth := 0
	var isSubParen []bool
	for i := 0; i < len(tokens); i++ {
		if tokens[i].text == "(" {
			isSub := i+1 < len(tokens) && (strings.EqualFold(tokens[i+1].text, "SELECT") || strings.EqualFold(tokens[i+1].text, "WITH"))
			isSubParen = append(isSubParen, isSub)
			if isSub {
				subqueryDepth++
			}
			continue
		}
		if tokens[i].text == ")" {
			if len(isSubParen) > 0 {
				if isSubParen[len(isSubParen)-1] && subqueryDepth > 0 {
					subqueryDepth--
				}
				isSubParen = isSubParen[:len(isSubParen)-1]
			}
			continue
		}
		if subqueryDepth == 0 && strings.EqualFold(tokens[i].text, "IN") && i+1 < len(tokens) && tokens[i+1].text == "(" {
			colTokIdx := i - 1
			hasPostNot := false
			if colTokIdx >= 0 && strings.EqualFold(tokens[colTokIdx].text, "NOT") {
				hasPostNot = true
				colTokIdx--
			}
			if colTokIdx >= 0 && isIdent(tokens[colTokIdx].text) {
				startIdx := tokens[colTokIdx].start
				if !hasPostNot && colTokIdx > 0 && strings.EqualFold(tokens[colTokIdx-1].text, "NOT") {
					startIdx = tokens[colTokIdx-1].start
				}
				return extractBalancedParen(s, startIdx, tokens[i+1].start)
			}
		}
	}
	return 0, 0, "", "", false
}

func qualifyUnqualifiedCols(whereStr string, alias string) string {
	whereStr = strings.TrimSpace(whereStr)
	if whereStr == "" || alias == "" {
		return whereStr
	}
	expr, ok := proc.ParseExpr(whereStr)
	if !ok {
		return whereStr
	}
	_ = WalkAST(expr, func(node proc.Expr) error {
		if colRef, ok := node.(*proc.ColumnRefExpr); ok {
			clean := strings.TrimSpace(colRef.Name)
			if !strings.Contains(clean, ".") && !strings.HasPrefix(clean, "@") && !proc.IsBuiltinFunction(clean) {
				colRef.Name = alias + "." + clean
			}
		}
		return nil
	})
	return expr.String()
}

func parseInnerSelectWithProj(sql string) (projections, table, alias, whereClause string, ok bool) {
	sql = strings.TrimSpace(sql)
	upper := strings.ToUpper(sql)
	if !sqlutil.HasPrefixKeyword(upper, "SELECT") {
		return "", "", "", "", false
	}
	for _, kw := range []string{"UNION", "INTERSECT", "EXCEPT", "MINUS", "GROUP BY", "HAVING", "ORDER BY", "LIMIT", "TOP", "OFFSET", "FETCH"} {
		if findKeywordIndex(sql, kw) != -1 {
			return "", "", "", "", false
		}
	}
	fromIdx := findKeywordIndex(sql, "FROM")
	if fromIdx == -1 {
		return "", "", "", "", false
	}
	projections = strings.TrimSpace(sql[6:fromIdx])
	if sqlutil.HasPrefixKeyword(projections, "DISTINCT") {
		projections = strings.TrimSpace(projections[len("DISTINCT"):])
		if sqlutil.HasPrefixKeyword(projections, "ON") {
			return "", "", "", "", false
		}
	} else if sqlutil.HasPrefixKeyword(projections, "ALL") {
		projections = strings.TrimSpace(projections[len("ALL"):])
	}

	rest := strings.TrimSpace(sql[fromIdx+4:])
	whereIdx := findKeywordIndex(rest, "WHERE")
	var fromClause string
	if whereIdx != -1 {
		fromClause = strings.TrimSpace(rest[:whereIdx])
		whereClause = strings.TrimSpace(rest[whereIdx+5:])
	} else {
		fromClause = rest
		whereClause = ""
	}
	if sqlutil.FindTopLevelChar(fromClause, ',') != -1 || findKeywordIndex(fromClause, "JOIN") != -1 {
		return "", "", "", "", false
	}

	table, alias = parseTableAndAlias(fromClause)
	return projections, table, alias, whereClause, true
}

func splitAndConditions(where string) []string {
	return sqlutil.SplitAndConditions(where)
}

func findKeywordIndex(s string, kw string) int {
	depth := 0
	inQuote := false
	kwUpper := strings.ToUpper(kw)
	n := len(kw)
	for i := 0; i <= len(s)-n; i++ {
		c := s[i]
		if c == '\'' {
			if inQuote && i+1 < len(s) && s[i+1] == '\'' {
				i++
				continue
			}
			inQuote = !inQuote
			continue
		}
		if inQuote {
			continue
		}
		if c == '(' {
			depth++
			continue
		} else if c == ')' {
			if depth > 0 {
				depth--
			}
			continue
		}
		if depth == 0 && (i == 0 || isSpaceOrParen(s[i-1])) {
			if strings.EqualFold(s[i:i+n], kwUpper) {
				if i+n == len(s) || isSpaceOrParen(s[i+n]) {
					return i
				}
			}
		}
	}
	return -1
}

func trimKeywordSuffix(s, kw string) string {
	s = strings.TrimSpace(s)
	n := len(kw)
	if len(s) < n {
		return s
	}
	if strings.EqualFold(s[len(s)-n:], kw) {
		if len(s) == n {
			return ""
		}
		prev := s[len(s)-n-1]
		if isSpaceOrParen(prev) {
			return strings.TrimSpace(s[:len(s)-n])
		}
	}
	return s
}

func trimKeywordPrefix(s, kw string) string {
	s = strings.TrimSpace(s)
	n := len(kw)
	if len(s) < n {
		return s
	}
	if strings.EqualFold(s[:n], kw) {
		if len(s) == n {
			return ""
		}
		next := s[n]
		if isSpaceOrParen(next) {
			return strings.TrimSpace(s[n:])
		}
	}
	return s
}

func removeClause(where string, start, end int) string {
	before := strings.TrimSpace(where[:start])
	after := strings.TrimSpace(where[end:])

	before = trimKeywordSuffix(before, "AND")
	before = trimKeywordSuffix(before, "OR")
	before = strings.TrimSpace(before)

	after = trimKeywordPrefix(after, "AND")
	after = trimKeywordPrefix(after, "OR")
	after = strings.TrimSpace(after)

	if before != "" && after != "" {
		if strings.HasSuffix(before, "(") || strings.HasPrefix(after, ")") {
			res := strings.TrimSpace(before + " " + after)
			for {
				next := removeEmptyParensOutsideQuotes(res)
				if next == res {
					break
				}
				res = trimKeywordSuffix(strings.TrimSpace(next), "AND")
				res = trimKeywordPrefix(strings.TrimSpace(res), "AND")
				res = trimKeywordSuffix(strings.TrimSpace(res), "OR")
				res = trimKeywordPrefix(strings.TrimSpace(res), "OR")
			}
			return strings.TrimSpace(res)
		}
		return before + " AND " + after
	}
	if before != "" {
		return before
	}
	return after
}

func isInsideOrBranch(where string, start, end int) bool {
	if start < 0 || end > len(where) || start > end {
		return true
	}

	// 1. Direct adjacent connectors
	before := strings.TrimSpace(where[:start])
	if trimKeywordSuffix(before, "OR") != before {
		return true
	}
	after := strings.TrimSpace(where[end:])
	if trimKeywordPrefix(after, "OR") != after {
		return true
	}

	// 2. Find enclosing parenthesis boundaries, nesting depth, and negation scopes of [start, end]
	depthAtStart := 0
	scopeStart := 0
	inQuote := false
	var parenNegated []bool

	for i := 0; i < start; i++ {
		c := where[i]
		if c == '\'' {
			if inQuote && i+1 < len(where) && where[i+1] == '\'' {
				i++
				continue
			}
			inQuote = !inQuote
			continue
		}
		if inQuote {
			continue
		}
		if c == '(' {
			depthAtStart++
			scopeStart = i + 1
			isNeg := false
			if len(parenNegated) > 0 && parenNegated[len(parenNegated)-1] {
				isNeg = true
			} else {
				beforeParen := strings.TrimRight(where[:i], " \t\r\n")
				if strings.HasSuffix(strings.ToUpper(beforeParen), "NOT") {
					notIdx := len(beforeParen) - 3
					if notIdx == 0 || !sqlutil.IsIdentChar(beforeParen[notIdx-1]) {
						isNeg = true
					}
				}
			}
			parenNegated = append(parenNegated, isNeg)
		} else if c == ')' {
			if depthAtStart > 0 {
				depthAtStart--
				if len(parenNegated) > 0 {
					parenNegated = parenNegated[:len(parenNegated)-1]
				}
				if depthAtStart == 0 {
					scopeStart = 0
				}
			}
		}
	}

	if len(parenNegated) > 0 && parenNegated[len(parenNegated)-1] {
		return true // Subquery is enclosed inside a negated NOT (...) context; cannot decorrelate to SEMI/ANTI join
	}

	scopeEnd := len(where)
	d := depthAtStart
	inQuote = false
	for i := end; i < len(where); i++ {
		c := where[i]
		if c == '\'' {
			if inQuote && i+1 < len(where) && where[i+1] == '\'' {
				i++
				continue
			}
			inQuote = !inQuote
			continue
		}
		if inQuote {
			continue
		}
		if c == '(' {
			d++
		} else if c == ')' {
			if d == depthAtStart {
				scopeEnd = i
				break
			}
			if d > 0 {
				d--
			}
		}
	}

	// 3. In where[scopeStart:scopeEnd], check if 'OR' exists at the same scope depth
	scopeStr := where[scopeStart:scopeEnd]
	return findKeywordIndex(scopeStr, "OR") != -1
}

// hasOuterCorrelatedResidual reports whether any residual subquery predicate references a
// table or alias qualifier that does not belong to the subquery itself (an outer correlation).
func hasOuterCorrelatedResidual(conds []string, innerNames []string) bool {
	inner := make(map[string]bool, len(innerNames))
	for _, n := range innerNames {
		if n != "" {
			inner[strings.ToLower(cleanIdent(n))] = true
		}
	}
	for _, c := range conds {
		for _, ref := range ExtractColumnRefs(c) {
			q := strings.ToLower(cleanIdent(ref.TableOrAlias))
			if q != "" && !inner[q] {
				return true
			}
		}
	}
	return false
}

// isInsideCaseExpr reports whether the byte offset start of where lies inside an unclosed
// CASE ... END expression. A subquery used as a CASE branch condition or result is a value
// expression, not a top-level conjunct, so it cannot be rewritten into a SEMI/ANTI join.
func isInsideCaseExpr(where string, start int) bool {
	if start > len(where) {
		start = len(where)
	}
	depth := 0
	inQuote := false
	for i := 0; i < start; i++ {
		c := where[i]
		if c == '\'' {
			if inQuote && i+1 < len(where) && where[i+1] == '\'' {
				i++
				continue
			}
			inQuote = !inQuote
			continue
		}
		if inQuote || !sqlutil.IsIdentChar(c) || (i > 0 && sqlutil.IsIdentChar(where[i-1])) {
			continue
		}
		j := i
		for j < len(where) && sqlutil.IsIdentChar(where[j]) {
			j++
		}
		switch strings.ToUpper(where[i:j]) {
		case "CASE":
			depth++
		case "END":
			if depth > 0 {
				depth--
			}
		}
		i = j - 1
	}
	return depth > 0
}

func isIdent(s string) bool {
	if _, ident, ok := proc.ParseQualifiedIdent(s); ok && ident != "*" {
		return true
	}
	lex := proc.NewLexer(strings.TrimSpace(s))
	t1 := lex.NextToken()
	t2 := lex.NextToken()
	return t1.Type == proc.TokenVariable && t2.Type == proc.TokenEOF
}

func hasPrefixTable(col string, names []string) bool {
	parts := sqlutil.SplitTopLevel(col, '.')
	if len(parts) < 2 {
		return false
	}
	var cleanParts []string
	for _, p := range parts {
		c := strings.ToLower(sqlutil.CleanIdentifier(p))
		if c != "" {
			cleanParts = append(cleanParts, c)
		}
	}
	if len(cleanParts) < 2 {
		return false
	}
	// Immediate table/alias qualifier: e.g. "team" in public.team.team_id or "t0" in t0.team_id
	tblPart := cleanParts[len(cleanParts)-2]
	// Full schema qualifier: e.g. "public.team"
	fullTblPart := strings.Join(cleanParts[:len(cleanParts)-1], ".")

	for _, n := range names {
		nClean := strings.ToLower(cleanIdent(n))
		nRaw := strings.ToLower(sqlutil.CleanIdentifier(n))
		if nClean != "" && (tblPart == nClean || fullTblPart == nClean) {
			return true
		}
		if nRaw != "" && (tblPart == nRaw || fullTblPart == nRaw) {
			return true
		}
	}
	return false
}

func isSpaceOrParen(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '(' || b == ')'
}

func isSpaceOrParenRune(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '(' || r == ')'
}

func removeEmptyParensOutsideQuotes(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inSingle := false
	inDouble := false
	inBracket := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inSingle {
			b.WriteByte(ch)
			if ch == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					b.WriteByte(s[i+1])
					i++
				} else {
					inSingle = false
				}
			}
			continue
		}
		if inDouble {
			b.WriteByte(ch)
			if ch == '"' {
				if i+1 < len(s) && s[i+1] == '"' {
					b.WriteByte(s[i+1])
					i++
				} else {
					inDouble = false
				}
			}
			continue
		}
		if inBracket {
			b.WriteByte(ch)
			if ch == ']' {
				inBracket = false
			}
			continue
		}
		switch ch {
		case '\'':
			inSingle = true
			b.WriteByte(ch)
		case '"':
			inDouble = true
			b.WriteByte(ch)
		case '[':
			inBracket = true
			b.WriteByte(ch)
		case '(':
			if i+1 < len(s) && s[i+1] == ')' {
				i++ // skip empty ()
				continue
			}
			b.WriteByte(ch)
		default:
			b.WriteByte(ch)
		}
	}
	return b.String()
}
