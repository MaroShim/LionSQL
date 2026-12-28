package engine

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"lionsql/pkg/auth"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// PointLookupCandidate contains pre-parsed components of a single-table PK point lookup.
type PointLookupCandidate struct {
	TableName    string
	PKColumn     string
	ParamMarker  string // e.g. "$1", "?", "@p1", or empty if literal
	LiteralValue string // string or numeric literal if not parameterized
	Projections  []string
}

var starProjection = []string{"*"}

// ParsePointLookupCandidate inspects an SQL query to determine if it is a pure single-table
// point lookup on an equality predicate (e.g. SELECT * FROM tbl WHERE pk = $1 or WHERE pk = 123).
//
// Uses a single-pass, context-aware linear scanner with zero temporary string/slice allocations
// on fast-reject and wildcard paths. Conforms strictly to [Invariant 7], [Invariant 12], and [RULE:ZeroAllocation].
func ParsePointLookupCandidate(query string) *PointLookupCandidate {
	s := trimSQLQuery(query)
	if len(s) < 7 || !hasPrefixKeywordASCII(s, "SELECT") {
		return nil
	}

	parenDepth := 0
	fromIdx := -1
	whereIdx := -1
	eqIdx := -1

	for i := 6; i < len(s); {
		b := s[i]
		switch b {
		case '\'':
			i = skipQuotedLiteral(s, i, '\'')
			continue
		case '"':
			i = skipQuotedLiteral(s, i, '"')
			continue
		case '`':
			i = skipQuotedLiteral(s, i, '`')
			continue
		case '[':
			i = skipBracketIdent(s, i)
			continue
		case '-':
			if i+1 < len(s) && s[i+1] == '-' {
				i += 2
				for i < len(s) && s[i] != '\n' {
					i++
				}
				continue
			}
		case '/':
			if i+1 < len(s) && s[i+1] == '*' {
				i += 2
				for i+1 < len(s) && !(s[i] == '*' && s[i+1] == '/') {
					i++
				}
				if i+1 < len(s) {
					i += 2
				} else {
					i = len(s)
				}
				continue
			}
		case '(':
			parenDepth++
			i++
			continue
		case ')':
			if parenDepth == 0 {
				return nil
			}
			parenDepth--
			i++
			continue
		}

		if parenDepth == 0 {
			switch b {
			case ',':
				if fromIdx != -1 && whereIdx == -1 {
					return nil
				}
			case '<', '>', '!':
				if whereIdx != -1 {
					return nil
				}
			case '=':
				if whereIdx != -1 {
					if eqIdx != -1 {
						return nil
					}
					eqIdx = i
				}
			default:
				if isSQLWordStart(b) && (i == 0 || !isSQLWordChar(s[i-1])) {
					j := i + 1
					for j < len(s) && isSQLWordChar(s[j]) {
						j++
					}
					word := s[i:j]
					switch classifyPointLookupKeyword(word, s, j, whereIdx != -1) {
					case kwDisallowed:
						return nil
					case kwFrom:
						if fromIdx != -1 {
							return nil
						}
						fromIdx = i
					case kwWhere:
						if fromIdx == -1 || whereIdx != -1 {
							return nil
						}
						whereIdx = i
					}
					i = j
					continue
				}
			}
		}
		i++
	}

	if parenDepth != 0 || fromIdx == -1 || whereIdx == -1 || eqIdx == -1 {
		return nil
	}

	projStr := trimASCIISpace(s[6:fromIdx])
	if projStr == "" {
		return nil
	}

	tablePart := trimASCIISpace(s[fromIdx+4 : whereIdx])
	if tablePart == "" || tablePart[0] == '(' {
		return nil
	}

	leftPart := trimASCIISpace(s[whereIdx+5 : eqIdx])
	rightPart := trimASCIISpace(s[eqIdx+1:])
	if leftPart == "" || rightPart == "" {
		return nil
	}

	tblName, tblAlias, ok := parseTableAndAlias(tablePart)
	if !ok {
		return nil
	}

	// Identify which side is column identifier and which side is parameter / value
	var colPart, valPart string
	if isParameterOrLiteral(rightPart) && !isParameterOrLiteral(leftPart) {
		colPart = leftPart
		valPart = rightPart
	} else if isParameterOrLiteral(leftPart) && !isParameterOrLiteral(rightPart) {
		colPart = rightPart
		valPart = leftPart
	} else {
		colPart = leftPart
		valPart = rightPart
	}

	cleanTbl := cleanSimpleIdent(tblName)
	cleanCol := cleanSimpleIdent(colPart)
	// Strip optional table/alias qualifier: e.g. u.id -> id, preserving quoted identifiers containing dots.
	if qual, leaf, ok := proc.ParseQualifiedIdent(colPart); ok && leaf != "" {
		if qual != "" {
			cleanQual := cleanSimpleIdent(qual)
			if !strings.EqualFold(cleanQual, cleanTbl) && (tblAlias == "" || !strings.EqualFold(cleanQual, cleanIdentifier(tblAlias))) {
				return nil
			}
		}
		cleanCol = cleanSimpleIdent(leaf)
	}

	projections, ok := parsePointLookupProjections(projStr)
	if !ok {
		return nil
	}
	cleanAlias := ""
	if tblAlias != "" {
		cleanAlias = cleanIdentifier(tblAlias)
	}
	for _, proj := range projections {
		if proj == "*" {
			continue
		}
		expr, _, hasAs := sqlutil.SplitAsAlias(proj)
		if !hasAs {
			expr = proj
		}
		if qual, leaf, qok := proc.ParseQualifiedIdent(expr); qok && leaf != "" && qual != "" {
			cleanQual := cleanSimpleIdent(qual)
			if !strings.EqualFold(cleanQual, cleanTbl) && (cleanAlias == "" || !strings.EqualFold(cleanQual, cleanAlias)) {
				return nil
			}
		}
	}

	cand := &PointLookupCandidate{
		TableName:   cleanTbl,
		PKColumn:    cleanCol,
		Projections: projections,
	}

	if isParamMarker(valPart) {
		cand.ParamMarker = toUpperASCIIIfNeeded(valPart)
	} else {
		cand.LiteralValue = valPart
	}

	return cand
}

type pointLookupKW uint8

const (
	kwNone pointLookupKW = iota
	kwFrom
	kwWhere
	kwDisallowed
)

func classifyPointLookupKeyword(word, full string, endIdx int, inWhere bool) pointLookupKW {
	if len(word) < 2 {
		return kwNone
	}
	first := word[0] | 0x20
	switch len(word) {
	case 2:
		if inWhere {
			if (first == 'o' && eqFoldASCII(word, "OR")) ||
				(first == 'i' && (eqFoldASCII(word, "IN") || eqFoldASCII(word, "IS"))) {
				return kwDisallowed
			}
		}
	case 3:
		if first == 't' && eqFoldASCII(word, "TOP") {
			return kwDisallowed
		}
		if inWhere && ((first == 'a' && eqFoldASCII(word, "AND")) || (first == 'n' && eqFoldASCII(word, "NOT"))) {
			return kwDisallowed
		}
	case 4:
		switch first {
		case 'f':
			if eqFoldASCII(word, "FROM") {
				return kwFrom
			}
		case 'j':
			if eqFoldASCII(word, "JOIN") {
				return kwDisallowed
			}
		case 'w':
			if eqFoldASCII(word, "WITH") {
				return kwDisallowed
			}
		case 'l':
			if inWhere && eqFoldASCII(word, "LIKE") {
				return kwDisallowed
			}
		}
	case 5:
		switch first {
		case 'w':
			if eqFoldASCII(word, "WHERE") {
				return kwWhere
			}
		case 'l':
			if eqFoldASCII(word, "LIMIT") {
				return kwDisallowed
			}
		case 'u':
			if eqFoldASCII(word, "UNION") {
				return kwDisallowed
			}
		case 'g':
			if eqFoldASCII(word, "GROUP") && followedByKeywordASCII(full, endIdx, "BY") {
				return kwDisallowed
			}
		case 'o':
			if eqFoldASCII(word, "ORDER") && followedByKeywordASCII(full, endIdx, "BY") {
				return kwDisallowed
			}
		}
	case 6:
		if (first == 'h' && eqFoldASCII(word, "HAVING")) ||
			(first == 'e' && eqFoldASCII(word, "EXCEPT")) {
			return kwDisallowed
		}
	case 7:
		if inWhere && first == 'b' && eqFoldASCII(word, "BETWEEN") {
			return kwDisallowed
		}
	case 8:
		if first == 'd' && eqFoldASCII(word, "DISTINCT") {
			return kwDisallowed
		}
	case 9:
		if first == 'i' && eqFoldASCII(word, "INTERSECT") {
			return kwDisallowed
		}
	}
	return kwNone
}

func trimASCIISpace(s string) string {
	start := 0
	for start < len(s) && isASCIISpace(s[start]) {
		start++
	}
	end := len(s)
	for end > start && isASCIISpace(s[end-1]) {
		end--
	}
	return s[start:end]
}

func trimSQLQuery(s string) string {
	s = trimASCIISpace(s)
	for len(s) > 0 && s[len(s)-1] == ';' {
		s = s[:len(s)-1]
	}
	return s
}

func isASCIISpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

func isSQLWordStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isSQLWordChar(b byte) bool {
	return isSQLWordStart(b) || (b >= '0' && b <= '9')
}

func eqFoldASCII(a, upperLit string) bool {
	if len(a) != len(upperLit) {
		return false
	}
	for i := 0; i < len(a); i++ {
		c := a[i]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		if c != upperLit[i] {
			return false
		}
	}
	return true
}

func hasPrefixKeywordASCII(s, upperKW string) bool {
	if len(s) < len(upperKW) || !eqFoldASCII(s[:len(upperKW)], upperKW) {
		return false
	}
	return len(s) == len(upperKW) || !isSQLWordChar(s[len(upperKW)])
}

func followedByKeywordASCII(s string, idx int, upperKW string) bool {
	if idx >= len(s) || !isASCIISpace(s[idx]) {
		return false
	}
	for idx < len(s) && isASCIISpace(s[idx]) {
		idx++
	}
	if idx+len(upperKW) > len(s) || !eqFoldASCII(s[idx:idx+len(upperKW)], upperKW) {
		return false
	}
	end := idx + len(upperKW)
	return end == len(s) || !isSQLWordChar(s[end])
}

func skipQuotedLiteral(s string, i int, quote byte) int {
	i++
	for i < len(s) {
		if s[i] == quote {
			if i+1 < len(s) && s[i+1] == quote {
				i += 2
				continue
			}
			return i + 1
		}
		i++
	}
	return len(s)
}

func skipBracketIdent(s string, i int) int {
	i++
	for i < len(s) {
		if s[i] == ']' {
			if i+1 < len(s) && s[i+1] == ']' {
				i += 2
				continue
			}
			return i + 1
		}
		i++
	}
	return len(s)
}

func parseTableAndAlias(tablePart string) (tblName, tblAlias string, ok bool) {
	var tokens [3]string
	count := 0
	i := 0
	for i < len(tablePart) {
		for i < len(tablePart) && isASCIISpace(tablePart[i]) {
			i++
		}
		if i >= len(tablePart) {
			break
		}
		start := i
		for i < len(tablePart) && !isASCIISpace(tablePart[i]) {
			i++
		}
		if count >= 3 {
			return "", "", false
		}
		tokens[count] = tablePart[start:i]
		count++
	}
	switch count {
	case 1:
		return tokens[0], "", true
	case 2:
		return tokens[0], tokens[1], true
	case 3:
		if !eqFoldASCII(tokens[1], "AS") {
			return "", "", false
		}
		return tokens[0], tokens[2], true
	default:
		return "", "", false
	}
}

func parsePointLookupProjections(projStr string) ([]string, bool) {
	if projStr == "*" {
		return starProjection, true
	}

	commas := 0
	parenDepth := 0
	for i := 0; i < len(projStr); {
		switch projStr[i] {
		case '\'':
			i = skipQuotedLiteral(projStr, i, '\'')
			continue
		case '"':
			i = skipQuotedLiteral(projStr, i, '"')
			continue
		case '`':
			i = skipQuotedLiteral(projStr, i, '`')
			continue
		case '[':
			i = skipBracketIdent(projStr, i)
			continue
		case '(':
			return nil, false
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
		case ',':
			if parenDepth == 0 {
				commas++
			}
		}
		i++
	}

	projections := make([]string, 0, commas+1)
	parenDepth = 0
	segStart := 0
	for i := 0; i <= len(projStr); {
		atEnd := i == len(projStr)
		if !atEnd {
			switch projStr[i] {
			case '\'':
				i = skipQuotedLiteral(projStr, i, '\'')
				continue
			case '"':
				i = skipQuotedLiteral(projStr, i, '"')
				continue
			case '`':
				i = skipQuotedLiteral(projStr, i, '`')
				continue
			case '[':
				i = skipBracketIdent(projStr, i)
				continue
			case '(':
				parenDepth++
				i++
				continue
			case ')':
				if parenDepth > 0 {
					parenDepth--
				}
				i++
				continue
			}
		}
		if atEnd || (projStr[i] == ',' && parenDepth == 0) {
			pt := trimASCIISpace(projStr[segStart:i])
			if pt != "" {
				if (pt[0] >= '0' && pt[0] <= '9') || pt[0] == '\'' || pt[0] == '-' || pt[0] == '+' ||
					strings.EqualFold(pt, "TRUE") || strings.EqualFold(pt, "FALSE") || strings.EqualFold(pt, "NULL") {
					return nil, false
				}
				if openParen := strings.IndexByte(pt, '('); openParen != -1 {
					fnName := trimASCIISpace(pt[:openParen])
					if proc.IsAggregateFunctionName(fnName) {
						return nil, false
					}
				}
				projections = append(projections, pt)
			}
			segStart = i + 1
		}
		i++
	}
	return projections, true
}

func toUpperASCIIIfNeeded(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'a' && s[i] <= 'z' {
			return strings.ToUpper(s)
		}
	}
	return s
}

func cleanSimpleIdent(s string) string {
	if len(s) == 0 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		if !isSQLWordChar(s[i]) {
			return cleanIdentifier(s)
		}
	}
	return s
}

func isASCIIUint(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isASCIIInt(s string) bool {
	if len(s) == 0 {
		return false
	}
	if s[0] == '-' || s[0] == '+' {
		s = s[1:]
	}
	return isASCIIUint(s)
}

func isParameterOrLiteral(s string) bool {
	if isParamMarker(s) {
		return true
	}
	if len(s) >= 2 && ((s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '"' && s[len(s)-1] == '"')) {
		return true
	}
	return isASCIIInt(s)
}

func isParamMarker(s string) bool {
	if s == "?" {
		return true
	}
	if len(s) > 1 && s[0] == '$' && isASCIIUint(s[1:]) {
		return true
	}
	if len(s) > 1 && s[0] == '@' {
		for i := 1; i < len(s); i++ {
			if !isSQLWordChar(s[i]) {
				return false
			}
		}
		return true
	}
	return false
}

// ExecutePointLookup executes a direct primary key point lookup bypassing Volcano CBO,
// planner AST allocation, and iterator state machines.
//
// Conforms to [RULE:ZeroAllocation], [RULE:RadicalKISS], and [Invariant 18: ZeroParameterSniffing].
func (s *Coordinator) ExecutePointLookup(
	sessID string,
	tableName string,
	pkVal storage.Value,
	projections []string,
) (*QueryResult, error) {
	return s.ExecutePointLookupWithSchema(sessID, tableName, nil, pkVal, projections)
}

// ExecutePointLookupWithSchema executes a direct primary key point lookup reusing an already
// resolved table schema when provided, avoiding a redundant TableSchema.Clone().
func (s *Coordinator) ExecutePointLookupWithSchema(
	sessID string,
	tableName string,
	schema *storage.TableSchema,
	pkVal storage.Value,
	projections []string,
) (*QueryResult, error) {
	start := time.Now()

	cs, err := s.GetOrCreateSession(sessID)
	if err != nil {
		return nil, err
	}

	if schema == nil {
		cleanTable := cleanIdentifier(tableName)
		schema, err = s.getTable(cs, cleanTable)
		if err != nil {
			return nil, fmt.Errorf("table %q not found: %w", tableName, err)
		}
	}

	return s.executePointLookupResolved(cs, tableName, schema, pkVal, projections, start)
}

func (s *Coordinator) executePointLookupResolved(
	cs *ClientSession,
	tableName string,
	schema *storage.TableSchema,
	pkVal storage.Value,
	projections []string,
	start time.Time,
) (*QueryResult, error) {
	if !schema.HasPrimaryKey() {
		return nil, fmt.Errorf("table %q has no primary key defined for point lookup", tableName)
	}

	if schema.IsCompositePK() {
		return nil, fmt.Errorf("composite primary key point lookup is not supported on direct fast-path")
	}

	if err := s.checkTableAccess(cs, schema.Name, auth.PrivSelect); err != nil {
		return nil, err
	}

	if pkCol, _ := schema.PrimaryKeyColumn(); pkCol != nil && pkCol.Type == storage.TypeUUID {
		if pkVal.Type == storage.TypeVarChar || pkVal.Type == storage.TypeUUID {
			pkVal = storage.UUIDValue(pkVal.SVal)
		}
	}

	// Determine transaction context:
	// If session has an active transaction (explicit BEGIN), reuse it.
	// Otherwise, run within an ephemeral autocommit read-only transaction on the client session's storage session.
	if cs != nil {
		cs.Mu.Lock()
		if err := cs.beginActiveQueryLocked(); err != nil {
			cs.Mu.Unlock()
			return nil, err
		}
		tx := cs.Tx()
		cs.Mu.Unlock()
		defer cs.endActiveQuery()
		return s.executePointLookupWithTx(cs, tx, tableName, schema, pkVal, projections, start)
	}
	return s.executePointLookupWithTx(nil, nil, tableName, schema, pkVal, projections, start)
}

func (s *Coordinator) executePointLookupWithTx(
	cs *ClientSession,
	tx storage.Transaction,
	tableName string,
	schema *storage.TableSchema,
	pkVal storage.Value,
	projections []string,
	start time.Time,
) (*QueryResult, error) {

	if tx == nil {
		var leasedSess storage.Session
		var releasePool bool
		if s.pool != nil {
			var sessErr error
			leasedSess, sessErr = s.pool.AcquireSession()
			if sessErr != nil {
				return nil, fmt.Errorf("failed to acquire storage session: %w", sessErr)
			}
			releasePool = true
		} else {
			if s.engine == nil {
				return nil, fmt.Errorf("no storage engine configured")
			}
			var sessErr error
			leasedSess, sessErr = s.engine.NewSession()
			if sessErr != nil {
				return nil, fmt.Errorf("failed to create storage session: %w", sessErr)
			}
		}

		var beginErr error
		tx, beginErr = leasedSess.BeginTx(storage.TxOptions{ReadOnly: true})
		if beginErr != nil {
			if releasePool {
				s.pool.ReleaseSession(leasedSess)
			} else {
				_ = leasedSess.Close()
			}
			return nil, fmt.Errorf("failed to begin autocommit transaction: %w", beginErr)
		}
		defer func() {
			rbErr := tx.Rollback()
			if releasePool {
				if rbErr != nil {
					s.pool.ReleaseSession(leasedSess)
				} else {
					s.pool.ReleaseCleanSession(leasedSess)
				}
			} else {
				_ = leasedSess.Close()
			}
		}()
	}

	// Physical table point lookup
	row, getErr := tx.GetRow(schema.Name, pkVal)
	if getErr == nil && schema != nil && schema.TTLColumn != "" {
		if _, ttlIdx, ok := schema.FindColumn(schema.TTLColumn); ok {
			if isRowExpiredByIdx(row, ttlIdx, time.Now().UTC()) {
				getErr = storage.ErrKeyNotFound
				row = storage.Row{}
			}
		}
	}
	if getErr != nil && !errors.Is(getErr, storage.ErrKeyNotFound) {
		return nil, fmt.Errorf("point lookup error: %w", getErr)
	}

	// Prepare column metadata
	var cols []string
	var colTypes []storage.DataType
	var colIndices []int

	isWildcardProj := func(p string) bool {
		pt := strings.TrimSpace(p)
		return pt == "*" || strings.HasSuffix(pt, ".*")
	}
	isWildcard := len(projections) == 0 || (len(projections) == 1 && isWildcardProj(projections[0]))
	if isWildcard {
		cols = make([]string, len(schema.Columns))
		colTypes = make([]storage.DataType, len(schema.Columns))
		colIndices = make([]int, len(schema.Columns))
		for idx, col := range schema.Columns {
			cols[idx] = col.Name
			colTypes[idx] = col.Type
			colIndices[idx] = idx
		}
	} else {
		cols = make([]string, 0, len(projections))
		colTypes = make([]storage.DataType, 0, len(projections))
		colIndices = make([]int, 0, len(projections))
		for _, proj := range projections {
			projTrim := strings.TrimSpace(proj)
			if isWildcardProj(projTrim) {
				for idx, col := range schema.Columns {
					cols = append(cols, col.Name)
					colTypes = append(colTypes, col.Type)
					colIndices = append(colIndices, idx)
				}
				continue
			}
			expr, alias, hasAs := sqlutil.SplitAsAlias(projTrim)
			rawExpr := projTrim
			if hasAs {
				rawExpr = expr
			}
			colTarget := cleanIdentifier(rawExpr)
			if _, leaf, ok := proc.ParseQualifiedIdent(rawExpr); ok && leaf != "" {
				colTarget = leaf
			}
			var aliasTarget string
			if hasAs {
				aliasTarget = cleanIdentifier(alias)
			} else {
				aliasTarget = colTarget
			}
			colDef, idx, ok := schema.FindColumn(colTarget)
			if !ok {
				return nil, storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist in table %q", colTarget, tableName)
			}
			cols = append(cols, aliasTarget)
			colTypes = append(colTypes, colDef.Type)
			colIndices = append(colIndices, idx)
		}
	}

	// If key not found or row empty, return 0 rows
	if errors.Is(getErr, storage.ErrKeyNotFound) || len(row.Values) == 0 {
		if s.metrics != nil {
			s.metrics.RecordPKBypassHit()
		}
		return &QueryResult{
			Success:      true,
			Command:      "SELECT",
			Columns:      cols,
			ColumnTypes:  colTypes,
			Rows:         nil,
			Values:       nil,
			RowsAffected: 0,
			DurationUS:   time.Since(start).Microseconds(),
		}, nil
	}

	// Materialize row (skip map[string]any allocation for Wire sessions when Values suffices)
	skipRowMap := cs != nil && cs.SkipRowMaps
	var rowMap map[string]any
	if !skipRowMap {
		rowMap = make(map[string]any, len(cols))
	}
	vals := make([]any, len(cols))
	for i, colIdx := range colIndices {
		var anyVal any
		if colIdx >= 0 && colIdx < len(row.Values) {
			anyVal = formatStorageValue(row.Values[colIdx])
		}
		vals[i] = anyVal
		if rowMap != nil {
			rowMap[cols[i]] = anyVal
		}
	}

	if s.metrics != nil {
		s.metrics.RecordPKBypassHit()
	}

	var outRows []map[string]any
	if rowMap != nil {
		outRows = []map[string]any{rowMap}
	}

	return &QueryResult{
		Success:      true,
		Command:      "SELECT",
		Columns:      cols,
		ColumnTypes:  colTypes,
		Rows:         outRows,
		Values:       [][]any{vals},
		RowsAffected: 1,
		DurationUS:   time.Since(start).Microseconds(),
	}, nil
}
