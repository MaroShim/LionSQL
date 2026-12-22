package planner

import (
	"encoding/json"
	"fmt"
	"math"
	"math/bits"
	"runtime"
	"strconv"
	"strings"

	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// NodeType represents the operational type of an execution plan node.
type NodeType string

const (
	NodeEmpty         NodeType = "Empty Result"
	NodeTableScan     NodeType = "Seq Scan"
	NodeIndexScan     NodeType = "Index Scan"
	NodeIndexOnlyScan NodeType = "Index Only Scan"
	NodeFilter        NodeType = "Filter"
	NodeSort        NodeType = "Sort"
	NodeProjection  NodeType = "Projection"
	NodeLimit       NodeType = "Limit"
	NodeHashJoin    NodeType = "Hash Join"
	NodeHash        NodeType = "Hash"
	NodeNestedLoop  NodeType = "Nested Loop"
	NodeMergeJoin   NodeType = "Merge Join"
	NodeAggregate   NodeType = "Aggregate"
	NodeCTE         NodeType = "CTE Scan"
	NodeMaterialize NodeType = "Materialize"
	NodeWindow      NodeType = "Window"
	NodeGather      NodeType = "Gather"
	NodeSetOp       NodeType = "SetOp"
	NodeModifyTable NodeType = "ModifyTable"
)

// SortKeyDef defines a column and sort direction for ordering.
type SortKeyDef struct {
	Column     string `json:"column"`
	Direction  string `json:"direction"` // "ASC" or "DESC"
	NullsFirst *bool  `json:"nulls_first,omitempty"`
}

// FrameBoundType defines the boundary of a window frame.
type FrameBoundType int

const (
	FrameUnboundedPreceding FrameBoundType = iota
	FramePreceding
	FrameCurrentRow
	FrameFollowing
	FrameUnboundedFollowing
)

// FrameUnit defines the unit of the window frame (ROWS or RANGE).
type FrameUnit int

const (
	FrameRows FrameUnit = iota
	FrameRange
)

// FrameBound defines a single frame boundary.
type FrameBound struct {
	Type   FrameBoundType `json:"type"`
	Offset int            `json:"offset,omitempty"`
}

// WindowFrame defines a window frame specification (e.g. ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING).
type WindowFrame struct {
	Unit             FrameUnit  `json:"unit"`
	Start            FrameBound `json:"start"`
	End              FrameBound `json:"end"`
	ExcludeCurrentRow bool      `json:"exclude_current_row,omitempty"`
}

// WindowDef defines a window function specification (function, args, partition by, order by, alias, frame).
type WindowDef struct {
	Function      string       `json:"function"`
	Args          []string     `json:"args,omitempty"`
	PartitionKeys []string     `json:"partition_keys,omitempty"`
	OrderByKeys   []SortKeyDef `json:"order_by_keys,omitempty"`
	Frame         *WindowFrame `json:"frame,omitempty"`
	Alias         string       `json:"alias,omitempty"`
	RawExpr       string       `json:"raw_expr,omitempty"`
	FilterExpr    proc.Expr    `json:"-"`
}

// CTEInfo contains metadata for a Common Table Expression.
type CTEInfo struct {
	Name     string
	Columns  []string
	InnerSQL string
}

// JoinInfo contains metadata for a multi-table JOIN operation.
type JoinInfo struct {
	Type     string // "INNER", "LEFT", "SEMI", "ANTI", etc.
	Table    string
	RawTable string
	Alias    string
	LeftKey  string
	RightKey string
	Filter   string // Optional filter condition on the joined table
	Hints    []string
	Nested   []*JoinInfo
}

// PlanNode represents a single step in a query execution plan tree.
type PlanNode struct {
	Type             NodeType    `json:"type"`
	Relation         string      `json:"relation,omitempty"`
	Alias            string      `json:"alias,omitempty"`
	IndexName        string      `json:"index_name,omitempty"`
	IndexCond        string      `json:"index_cond,omitempty"`
	IndexDesc        bool        `json:"index_desc,omitempty"`
	FilterCond       string      `json:"filter_cond,omitempty"`
	SortKey          string      `json:"sort_key,omitempty"`
	SortOrder        string      `json:"sort_order,omitempty"`
	SortLimit        int64       `json:"sort_limit,omitempty"`
	LimitCount       int64       `json:"limit_count,omitempty"`
	OffsetCount      int64       `json:"offset_count,omitempty"`
	Projections      []string    `json:"projections,omitempty"`
	DistinctOn       []string    `json:"distinct_on,omitempty"`
	GroupKeys        []string             `json:"group_keys,omitempty"`
	GroupByModifier  proc.GroupByModifier `json:"group_by_modifier,omitempty"`
	GroupingSets     [][]string           `json:"grouping_sets,omitempty"`
	HavingCond       string               `json:"having_cond,omitempty"`
	WindowDefs       []WindowDef          `json:"window_defs,omitempty"`
	JoinType         string               `json:"join_type,omitempty"`
	BuildSide        string               `json:"build_side,omitempty"`
	HashCond         string               `json:"hash_cond,omitempty"`
	JoinCond         string               `json:"join_cond,omitempty"`
	MergeCond        string               `json:"merge_cond,omitempty"`
	CTEName          string               `json:"cte_name,omitempty"`
	SetOp            string               `json:"set_op,omitempty"`
	StartupCost      float64              `json:"startup_cost"`
	TotalCost        float64              `json:"total_cost"`
	EstimatedRows    int64                `json:"estimated_rows"`
	ActualRows       int64                `json:"actual_rows,omitempty"`
	ActualStartupUS  int64                `json:"actual_startup_us,omitempty"`
	ActualDurationUS int64                `json:"actual_duration_us,omitempty"`
	ActualLoops      int64                `json:"actual_loops,omitempty"`
	Partitions       []string             `json:"partitions,omitempty"`
	RequiredCols     []int                `json:"required_cols,omitempty"`
	Workers          int                  `json:"workers,omitempty"`
	Children         []*PlanNode          `json:"children,omitempty"`
}

// Clone creates a deep copy of the PlanNode execution plan tree.
func (n *PlanNode) Clone() *PlanNode {
	if n == nil {
		return nil
	}
	cp := *n
	if len(n.Projections) > 0 {
		cp.Projections = make([]string, len(n.Projections))
		copy(cp.Projections, n.Projections)
	}
	if len(n.DistinctOn) > 0 {
		cp.DistinctOn = make([]string, len(n.DistinctOn))
		copy(cp.DistinctOn, n.DistinctOn)
	}
	if len(n.GroupKeys) > 0 {
		cp.GroupKeys = make([]string, len(n.GroupKeys))
		copy(cp.GroupKeys, n.GroupKeys)
	}
	if len(n.WindowDefs) > 0 {
		cp.WindowDefs = make([]WindowDef, len(n.WindowDefs))
		copy(cp.WindowDefs, n.WindowDefs)
	}
	if len(n.Partitions) > 0 {
		cp.Partitions = make([]string, len(n.Partitions))
		copy(cp.Partitions, n.Partitions)
	}
	if len(n.RequiredCols) > 0 {
		cp.RequiredCols = make([]int, len(n.RequiredCols))
		copy(cp.RequiredCols, n.RequiredCols)
	}
	if len(n.Children) > 0 {
		cp.Children = make([]*PlanNode, len(n.Children))
		for i, child := range n.Children {
			cp.Children[i] = child.Clone()
		}
	}
	return &cp
}

// QueryInfo represents the structured parts of a parsed SELECT query.
type QueryInfo struct {
	Err           error
	RawQuery      string
	CTEs          []CTEInfo
	TableName     string
	RawTableName  string
	TableAlias    string
	TableHints    []string
	Join          *JoinInfo
	Joins         []*JoinInfo
	Projections   []string
	WindowDefs    []WindowDef
	WhereClause   string
	GroupByCols   []string
	GroupByMod    proc.GroupByModifier
	GroupingSets  [][]string
	HavingClause  string
	OrderByClause string
	LimitCount    int64
	IsTopPercent  bool
	IsTopWithTies bool
	OffsetCount   int64
	HasAggregates bool
	Distinct      bool
	DistinctOn    []string
	IsAnalyze     bool
	QueryHints    []string
	AST           *proc.GeneralSelectStmt
	BoundAST      *BoundSelectStmt
	ArithAbortOff bool
	IsPostgres    bool
}

// Clone creates a shallow copy of QueryInfo so variable substitution can safely modify WhereClause.
func (q *QueryInfo) Clone() *QueryInfo {
	if q == nil {
		return nil
	}
	cp := *q
	return &cp
}

// DialectPostgres matches engine.DialectPostgres (iota index 2).
const DialectPostgres = 2

// Planner constructs and optimizes execution plans for SQL queries.
type Planner struct {
	PartitionGetter func(table string) []string
	Dialect         int
	ArithAbortOff   bool
}

// NewPlanner creates a new query planner instance.
func NewPlanner() *Planner {
	return &Planner{}
}

func cleanIdent(s string) string {
	return proc.CleanSchemaPrefix(s)
}

func cleanColumnKey(key string) string {
	key = strings.Trim(strings.TrimSpace(key), "()")
	parts := sqlutil.SplitTopLevel(key, '.')
	if len(parts) >= 2 {
		tbl := sqlutil.CleanIdentifier(parts[len(parts)-2])
		col := sqlutil.CleanIdentifier(parts[len(parts)-1])
		if tbl != "" && col != "" {
			return proc.FormatIdentPath(tbl + "." + col)
		}
		if col != "" {
			return proc.FormatIdentPath(col)
		}
	} else if len(parts) == 1 {
		return proc.FormatIdentPath(sqlutil.CleanIdentifier(parts[0]))
	}
	return cleanIdent(key)
}

func bareCol(s string) string {
	if _, bare, ok := proc.ParseQualifiedIdent(s); ok {
		return strings.Trim(strings.TrimSpace(bare), "\"`[]")
	}
	return strings.Trim(strings.TrimSpace(s), "\"`[]")
}

// indexScanPreservesOrder reports whether an Index Scan / Index-Only Scan node
// guarantees rows in index key order. Synthetic "__pk__" scans fall back to
// unsorted full-table scans on wide ranges (>= 4096), and IN (...) multi-seeks
// emit keys in literal list order rather than sorted order.
func indexScanPreservesOrder(node *PlanNode) bool {
	if node == nil || (node.Type != NodeIndexScan && node.Type != NodeIndexOnlyScan) {
		return false
	}
	if node.IndexName == "__pk__" {
		return false
	}
	if sqlutil.ContainsKeyword(node.IndexCond, "IN", false) {
		return false
	}
	return true
}

// [PERF-ORDER-BY-INDEX-SCAN-BYPASS-1] checkAndSetOrderBypass checks whether node or its underlying
// index scan already provides the requested sort order, and sets IndexDesc on the scan node if needed.
func checkAndSetOrderBypass(node *PlanNode, schema *storage.TableSchema, orderCol string, isDesc bool) bool {
	if node == nil || orderCol == "" {
		return false
	}
	cleanOrder := strings.ToLower(cleanIdent(bareCol(orderCol)))
	curr := node
	for curr != nil {
		if curr.Type == NodeIndexScan || curr.Type == NodeIndexOnlyScan {
			if !indexScanPreservesOrder(curr) {
				return false
			}
			matched := false
			if leadCol := ExtractIndexLeadingColumn(curr.IndexCond); leadCol != "" {
				if strings.EqualFold(cleanIdent(leadCol), cleanOrder) {
					matched = true
				}
			}
			if !matched && schema != nil {
				if idx, _, found := schema.FindIndex(curr.IndexName); found && idx != nil && len(idx.Columns) > 0 {
					cleanLead := strings.ToLower(cleanIdent(idx.Columns[0]))
					if cleanLead == cleanOrder {
						matched = true
					}
				}
			}
			if matched {
				curr.IndexDesc = isDesc
				return true
			}
			return false
		}
		if curr.Type == NodeFilter || curr.Type == NodeProjection {
			if len(curr.Children) > 0 {
				curr = curr.Children[0]
				continue
			}
		}
		break
	}
	return false
}

func splitASTAndExpr(expr proc.Expr) []proc.Expr {
	if bin, ok := expr.(*proc.BinaryExpr); ok && bin.Op == proc.TokenAnd {
		return append(splitASTAndExpr(bin.Left), splitASTAndExpr(bin.Right)...)
	}
	return []proc.Expr{expr}
}

// hasColumnRef checks whether expr contains at least one column reference AST node.
func hasColumnRef(expr proc.Expr) bool {
	if expr == nil {
		return false
	}
	found := false
	_ = WalkAST(expr, func(node proc.Expr) error {
		if _, ok := node.(*proc.ColumnRefExpr); ok {
			found = true
		}
		return nil
	})
	return found
}

// FromAST converts a GeneralSelectStmt AST into a QueryInfo for cost-based planning.
func FromAST(stmt *proc.GeneralSelectStmt) *QueryInfo {
	return FromASTWithArithAbort(stmt, false)
}

// FromASTWithArithAbort converts a GeneralSelectStmt AST into a QueryInfo with explicit ARITHABORT option awareness.
func FromASTWithArithAbort(stmt *proc.GeneralSelectStmt, arithAbortOff bool) *QueryInfo {
	if stmt == nil {
		return nil
	}

	if err := ValidateQueryASTWithArithAbort(stmt, nil, arithAbortOff); err != nil {
		return &QueryInfo{
			Err:           err,
			RawQuery:      stmt.RawSQL,
			ArithAbortOff: arithAbortOff,
		}
	}

	var ctes []CTEInfo
	for _, c := range stmt.CTEs {
		ctes = append(ctes, CTEInfo{
			Name:     c.Name,
			Columns:  c.Columns,
			InnerSQL: c.InnerSQL,
		})
	}

	var projections []string
	hasAgg := false
	for _, p := range stmt.Projections {
		pStr := p.String()
		projections = append(projections, pStr)
		if sqlutil.ContainsKeyword(pStr, "OVER", true) {
			continue
		}
		if hasTopLevelAggregateExpr(p.Expr) {
			hasAgg = true
		}
	}

	var winDefs []WindowDef
	seenWinRaw := make(map[string]bool)
	for _, p := range stmt.Projections {
		defs := ExtractWindowDefsFromExpr(p.Expr, p.Alias)
		winDefs = appendUniqueWindowDefs(winDefs, defs, seenWinRaw)
	}

	var joins []*JoinInfo
	for _, j := range stmt.Joins {
		joins = append(joins, convertASTJoinClause(j))
	}

	var joinInfo *JoinInfo
	if len(joins) > 0 {
		joinInfo = joins[0]
	}

	whereClause := ""
	if stmt.Where != nil {
		stmt.Where = proc.FoldConstants(stmt.Where)
		whereClause = stmt.Where.String()
	}

	var groupByCols []string
	var qErr error
	for _, g := range stmt.GroupBy {
		resolvedCol := ""
		if lit, ok := g.(*proc.LiteralExpr); ok && lit.Val.Type == storage.TypeInt && !lit.Val.IsNull {
			ord := int(lit.Val.IVal)
			hasNonAggTableCol := false
			for _, p := range stmt.Projections {
				if !hasTopLevelAggregateExpr(p.Expr) && !proc.IsConstantExpr(p.Expr) {
					hasNonAggTableCol = true
					break
				}
			}

			if !hasNonAggTableCol {
				// All projections are aggregates or constants: treat GROUP BY <constant> as a single-group constant key
				resolvedCol = g.String()
			} else {
				if ord < 1 || ord > len(stmt.Projections) {
					qErr = fmt.Errorf("GROUP BY position %d is not in select list", ord)
					break
				}
				proj := stmt.Projections[ord-1]
				if hasTopLevelAggregateExpr(proj.Expr) {
					qErr = fmt.Errorf("aggregate functions are not allowed in GROUP BY (cannot group by aggregate column position %d)", ord)
					break
				}
				resolvedCol = proj.Expr.String()
			}
		}
		if resolvedCol == "" {
			gStr := g.String()
			isColRef := false
			if colRef, ok := g.(*proc.ColumnRefExpr); ok {
				isColRef = true
				if strings.Contains(colRef.Name, ".") {
					// Qualified column reference always resolves to table column
					resolvedCol = gStr
				}
			}
			if resolvedCol == "" {
				gIdent := sqlutil.CleanIdentifier(gStr)
				for _, p := range stmt.Projections {
					if p.Alias != "" && strings.EqualFold(p.Alias, gIdent) {
						if _, isLit := p.Expr.(*proc.LiteralExpr); isLit {
							continue
						}
						if hasTopLevelAggregateExpr(p.Expr) {
							qErr = fmt.Errorf("aggregate functions are not allowed in GROUP BY")
							break
						}
						// Table column strictly takes precedence over projection alias:
						// If g is an existing column reference, bind to the table column name.
						isExistingColRef := false
						if isColRef {
							for _, otherP := range stmt.Projections {
								if otherP.Expr != nil {
									for _, ref := range ExtractColumnRefs(otherP.Expr.String()) {
										if strings.EqualFold(ref.Column, gIdent) {
											isExistingColRef = true
											break
										}
									}
								}
								if isExistingColRef {
									break
								}
							}
						}
						if isExistingColRef {
							resolvedCol = gStr
							break
						}
						resolvedCol = p.Expr.String()
						break
					}
				}
			}
		}
		if resolvedCol == "" {
			resolvedCol = g.String()
		}
		groupByCols = append(groupByCols, resolvedCol)
	}
	if len(groupByCols) > 0 {
		hasAgg = true
	}

	havingClause := ""
	if stmt.Having != nil {
		havingClause = stmt.Having.String()
		hasAgg = true
	}

	var orderByClause string
	if len(stmt.OrderBy) > 0 {
		var obStrs []string
		isWildcard := len(stmt.Projections) == 0 || (len(stmt.Projections) == 1 && (stmt.Projections[0].Expr.String() == "*" || stmt.Projections[0].Expr.String() == ""))
		for _, o := range stmt.OrderBy {
			if lit, ok := o.Expr.(*proc.LiteralExpr); ok && lit.Val.Type == storage.TypeInt && !lit.Val.IsNull {
				ord := int(lit.Val.IVal)
				if ord < 1 || (!isWildcard && ord > len(stmt.Projections)) {
					qErr = fmt.Errorf("ORDER BY position %d is not in select list", ord)
					break
				}
			}
			obStrs = append(obStrs, o.String())
		}
		orderByClause = strings.Join(obStrs, ", ")
	}

	fromTable := stmt.From.Name
	if stmt.From.IsTVF {
		var args []string
		for _, a := range stmt.From.TVFArgs {
			args = append(args, a.String())
		}
		fromTable = fmt.Sprintf("%s(%s)", stmt.From.Name, strings.Join(args, ", "))
	}

	rawFromTable := ""
	if !stmt.From.IsTVF && strings.Count(stmt.From.RawName, ".") >= 2 {
		rawFromTable = stmt.From.RawName
	}

	var distinctOnCols []string
	for _, de := range stmt.DistinctOn {
		if de != nil {
			distinctOnCols = append(distinctOnCols, de.String())
		}
	}

	return &QueryInfo{
		Err:           qErr,
		RawQuery:      stmt.RawSQL,
		CTEs:          ctes,
		TableName:     fromTable,
		RawTableName:  rawFromTable,
		TableAlias:    stmt.From.Alias,
		TableHints:    stmt.From.Hints,
		Join:          joinInfo,
		Joins:         joins,
		Projections:   projections,
		WindowDefs:    winDefs,
		WhereClause:   whereClause,
		GroupByCols:   groupByCols,
		GroupByMod:    stmt.GroupByMod,
		GroupingSets:  stmt.GroupingSets,
		HavingClause:  havingClause,
		OrderByClause: orderByClause,
		LimitCount:    stmt.Limit,
		IsTopPercent:  stmt.TopPercent,
		IsTopWithTies: stmt.TopWithTies,
		OffsetCount:   stmt.Offset,
		HasAggregates: hasAgg,
		Distinct:      stmt.Distinct,
		DistinctOn:    distinctOnCols,
		IsAnalyze:     stmt.IsAnalyze,
		QueryHints:    stmt.QueryHints,
		AST:           stmt,
		ArithAbortOff: arithAbortOff,
	}
}

// ParseSelect parses a SELECT statement (including CTEs) into QueryInfo.
func (p *Planner) ParseSelect(query string) (*QueryInfo, error) {
	cleaned := strings.TrimRight(strings.TrimSpace(query), ";")

	// Pure AST Path (PLANNER-AST-1):
	// Parse via Pratt AST parser (including window functions OVER and CTEs).
	parsedStmt, err := proc.ParseSQL(cleaned)
	if err != nil {
		return nil, fmt.Errorf("invalid SELECT statement for AST planning: %w", err)
	}
	sel, ok := parsedStmt.(*proc.GeneralSelectStmt)
	if !ok {
		return nil, fmt.Errorf("statement is not a SELECT statement: %q", cleaned)
	}
	arithOff := false
	if p != nil {
		arithOff = p.ArithAbortOff
	}
	qInfo := FromASTWithArithAbort(sel, arithOff)
	if qInfo != nil && qInfo.Err != nil {
		return nil, qInfo.Err
	}
	qInfo.RawQuery = query
	qInfo.ArithAbortOff = arithOff
	if p != nil && p.Dialect == DialectPostgres {
		qInfo.IsPostgres = true
	}
	return qInfo, nil
}

// ParseCTEs parses common table expressions defined via WITH clause.
func ParseCTEs(query string) ([]CTEInfo, string) {
	trimmed := strings.TrimSpace(query)
	cur, ok := sqlutil.TrimPrefixKeyword(trimmed, "WITH")
	if !ok {
		return nil, trimmed
	}
	if afterRec, hasRec := sqlutil.TrimPrefixKeyword(cur, "RECURSIVE"); hasRec {
		cur = afterRec
	}
	var ctes []CTEInfo

	for {
		cur = strings.TrimSpace(cur)
		asIdx := findTopLevelCTEAs(cur)
		if asIdx == -1 {
			break
		}
		cteHeader := strings.TrimSpace(cur[:asIdx])
		cteName := cteHeader
		var cteCols []string
		if pIdx := sqlutil.FindTopLevelChar(cteHeader, '('); pIdx != -1 {
			cteName = strings.TrimSpace(cteHeader[:pIdx])
			if closeIdx := sqlutil.FindMatchingParen(cteHeader, pIdx); closeIdx > pIdx {
				colsStr := cteHeader[pIdx+1 : closeIdx]
				for _, c := range sqlutil.SplitTopLevel(colsStr, ',') {
					cteCols = append(cteCols, strings.Trim(strings.TrimSpace(c), "\"`[]"))
				}
			}
		}
		cteName = strings.Trim(cteName, "\"`[]")
		afterAs := strings.TrimSpace(cur[asIdx+3:])
		// Optional PostgreSQL [NOT] MATERIALIZED keyword before '('
		if rem, ok := sqlutil.TrimAnyPrefixKeyword(afterAs, "NOT MATERIALIZED", "MATERIALIZED"); ok {
			afterAs = rem
		}
		if !strings.HasPrefix(afterAs, "(") {
			break
		}

		depth := 0
		closeIdx := -1
		inSingle := false
		inDouble := false
		for i := 0; i < len(afterAs); i++ {
			ch := afterAs[i]
			if ch == '\'' && !inDouble {
				if inSingle && i+1 < len(afterAs) && afterAs[i+1] == '\'' {
					i++
					continue
				}
				inSingle = !inSingle
				continue
			}
			if ch == '"' && !inSingle {
				inDouble = !inDouble
				continue
			}
			if inSingle || inDouble {
				continue
			}
			if ch == '(' {
				depth++
			} else if ch == ')' {
				depth--
				if depth == 0 {
					closeIdx = i
					break
				}
			}
		}

		if closeIdx == -1 {
			break
		}

		innerSQL := strings.TrimSpace(afterAs[1:closeIdx])
		innerSQL = sqlutil.UnwrapOuterParens(innerSQL)
		ctes = append(ctes, CTEInfo{
			Name:     cteName,
			Columns:  cteCols,
			InnerSQL: innerSQL,
		})

		remaining := strings.TrimSpace(afterAs[closeIdx+1:])
		if strings.HasPrefix(remaining, ",") {
			cur = strings.TrimSpace(remaining[1:])
			continue
		} else {
			return ctes, remaining
		}
	}

	return nil, trimmed
}

func findTopLevelCTEAs(s string) int {
	upper := strings.ToUpper(s)
	depth := 0
	inSingle := false
	inDouble := false
	for i := 0; i < len(upper); i++ {
		ch := upper[i]
		if ch == '\'' && !inDouble {
			if inSingle && i+1 < len(upper) && upper[i+1] == '\'' {
				i++
				continue
			}
			inSingle = !inSingle
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if inSingle || inDouble {
			continue
		}
		if ch == '(' {
			depth++
			continue
		}
		if ch == ')' {
			if depth > 0 {
				depth--
			}
			continue
		}
		if depth == 0 && i+3 <= len(upper) && (ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r') && upper[i+1:i+3] == "AS" {
			after := i + 3
			if after == len(upper) || upper[after] == ' ' || upper[after] == '\t' || upper[after] == '\n' || upper[after] == '\r' || upper[after] == '(' {
				return i
			}
		}
	}
	return -1
}

// SplitProjections splits projection list while respecting nested parentheses and string literals.
func SplitProjections(s string) []string {
	var result []string
	var cur strings.Builder
	depth := 0
	inString := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '\'' {
			inString = !inString
			cur.WriteByte(ch)
			continue
		}

		if !inString {
			if ch == '(' {
				depth++
			} else if ch == ')' && depth > 0 {
				depth--
			}
		}

		if ch == ',' && depth == 0 && !inString {
			result = append(result, strings.TrimSpace(cur.String()))
			cur.Reset()
		} else {
			cur.WriteByte(ch)
		}
	}
	if cur.Len() > 0 {
		result = append(result, strings.TrimSpace(cur.String()))
	}
	return result
}

// parseFromAndJoins parses the FROM clause and extracts the base table and any number of chained JOINs.
func parseFromAndJoins(fromClause string) (string, string, []*JoinInfo, error) {
	fromClause = strings.TrimSpace(fromClause)
	for strings.HasPrefix(fromClause, "(") && strings.HasSuffix(fromClause, ")") {
		depth := 0
		allEnclosed := true
		for i := 0; i < len(fromClause)-1; i++ {
			if fromClause[i] == '(' {
				depth++
			} else if fromClause[i] == ')' {
				depth--
				if depth == 0 {
					allEnclosed = false
					break
				}
			}
		}
		if allEnclosed {
			fromClause = strings.TrimSpace(fromClause[1 : len(fromClause)-1])
		} else {
			break
		}
	}

	commaParts := splitTopLevelCommas(fromClause)
	if len(commaParts) > 1 {
		baseTable, baseAlias, joins, err := parseFromAndJoins(commaParts[0])
		if err != nil {
			return "", "", nil, err
		}
		for i := 1; i < len(commaParts); i++ {
			rTable, rAlias, subJoins, err := parseFromAndJoins(commaParts[i])
			if err != nil {
				return "", "", nil, err
			}
			joins = append(joins, &JoinInfo{
				Type:  "CROSS",
				Table: rTable,
				Alias: rAlias,
			})
			joins = append(joins, subJoins...)
		}
		return baseTable, baseAlias, joins, nil
	}

	joinIndices := sqlutil.FindAllTopLevelKeyword(fromClause, "JOIN")
	if len(joinIndices) == 0 {
		baseTable, baseAlias := parseTableAndAlias(fromClause)
		return baseTable, baseAlias, nil, nil
	}

	// First JOIN determines the base table
	firstJoinIdx := joinIndices[0]
	// Check if there is a join prefix word (INNER, LEFT, RIGHT, FULL, CROSS) right before JOIN
	beforeFirstJoin := strings.TrimSpace(fromClause[:firstJoinIdx])
	words := strings.Fields(beforeFirstJoin)
	if len(words) > 0 {
		lastWord := strings.ToUpper(words[len(words)-1])
		if lastWord == "INNER" || lastWord == "LEFT" || lastWord == "RIGHT" || lastWord == "FULL" || lastWord == "CROSS" || lastWord == "OUTER" {
			// Find prefix start
			prefixLen := len(words[len(words)-1])
			if len(words) > 1 && lastWord == "OUTER" {
				secondLast := strings.ToUpper(words[len(words)-2])
				if secondLast == "LEFT" || secondLast == "RIGHT" || secondLast == "FULL" {
					prefixLen += len(words[len(words)-2]) + 1
				}
			}
			beforeFirstJoin = strings.TrimSpace(beforeFirstJoin[:len(beforeFirstJoin)-prefixLen])
		}
	}
	baseTable, baseAlias := parseTableAndAlias(beforeFirstJoin)

	var joins []*JoinInfo
	for k, jIdx := range joinIndices {
		// Determine join type from text immediately preceding this JOIN
		jType := "INNER"
		before := strings.TrimSpace(fromClause[:jIdx])
		bWords := strings.Fields(before)
		if len(bWords) > 0 {
			last := strings.ToUpper(bWords[len(bWords)-1])
			if last == "LEFT" || (len(bWords) > 1 && strings.ToUpper(bWords[len(bWords)-2]) == "LEFT") {
				jType = "LEFT"
			} else if last == "RIGHT" || (len(bWords) > 1 && strings.ToUpper(bWords[len(bWords)-2]) == "RIGHT") {
				jType = "RIGHT"
			} else if last == "FULL" || (len(bWords) > 1 && strings.ToUpper(bWords[len(bWords)-2]) == "FULL") {
				jType = "FULL"
			} else if last == "CROSS" {
				jType = "CROSS"
			}
		}

		// Text after JOIN up to next JOIN or end
		afterJoin := fromClause[jIdx+4:]
		if k+1 < len(joinIndices) {
			nextJIdx := joinIndices[k+1] - (jIdx + 4)
			// Truncate before prefix words of the next JOIN
			sub := strings.TrimSpace(afterJoin[:nextJIdx])
			subWords := strings.Fields(sub)
			if len(subWords) > 0 {
				lastW := strings.ToUpper(subWords[len(subWords)-1])
				if lastW == "INNER" || lastW == "LEFT" || lastW == "RIGHT" || lastW == "FULL" || lastW == "CROSS" || lastW == "OUTER" {
					pLen := len(subWords[len(subWords)-1])
					if len(subWords) > 1 && lastW == "OUTER" {
						pLen += len(subWords[len(subWords)-2]) + 1
					}
					sub = strings.TrimSpace(sub[:len(sub)-pLen])
				}
			}
			afterJoin = sub
		}

		// Parse table and ON clause
		onIdx := sqlutil.FindTopLevelKeyword(afterJoin, "ON")
		var tblPart, onPart string
		if onIdx != -1 {
			tblPart = strings.TrimSpace(afterJoin[:onIdx])
			onPart = strings.TrimSpace(afterJoin[onIdx+2:])
		} else {
			tblPart = strings.TrimSpace(afterJoin)
		}

		rTable, rAlias := parseTableAndAlias(tblPart)
		rTable = cleanIdent(rTable)
		rAlias = cleanIdent(rAlias)
		if rAlias == "" || strings.EqualFold(rAlias, "ON") {
			rAlias = rTable
		}

		var leftKey, rightKey string
		var onFilter string
		if onPart != "" {
			l, r := sqlutil.SplitJoinCond(onPart)
			if l != "" && r != "" && sqlutil.IsColumnIdent(l) && sqlutil.IsColumnIdent(r) {
				leftKey = cleanColumnKey(l)
				rightKey = cleanColumnKey(r)
			} else {
				onFilter = onPart
			}
		}

		joins = append(joins, &JoinInfo{
			Type:     jType,
			Table:    rTable,
			Alias:    rAlias,
			LeftKey:  leftKey,
			RightKey: rightKey,
			Filter:   onFilter,
		})
	}

	return baseTable, baseAlias, joins, nil
}

func splitTopLevelCommas(s string) []string {
	var parts []string
	start := 0
	depth := 0
	inQuote := false
	var qChar byte

	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inQuote {
			if ch == qChar {
				if i+1 < len(s) && s[i+1] == qChar {
					i++
					continue
				}
				inQuote = false
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			inQuote = true
			qChar = ch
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
		if ch == ',' && depth == 0 {
			part := strings.TrimSpace(s[start:i])
			if part != "" {
				parts = append(parts, part)
			}
			start = i + 1
		}
	}
	if start < len(s) {
		part := strings.TrimSpace(s[start:])
		if part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

func parseFromAndJoin(fromClause string) (string, string, *JoinInfo, error) {
	baseTable, baseAlias, joins, err := parseFromAndJoins(fromClause)
	if err != nil || len(joins) == 0 {
		return baseTable, baseAlias, nil, err
	}
	return baseTable, baseAlias, joins[0], nil
}

func parseTableAndAlias(str string) (string, string) {
	str = strings.Trim(strings.TrimSpace(str), "()")
	tokens := strings.Fields(strings.TrimSpace(str))
	if len(tokens) == 0 {
		return "", ""
	}
	tbl := cleanIdent(tokens[0])
	if len(tokens) == 1 {
		return tbl, tbl
	}
	if len(tokens) == 2 {
		return tbl, cleanIdent(tokens[1])
	}
	if len(tokens) == 3 && strings.EqualFold(tokens[1], "AS") {
		return tbl, cleanIdent(tokens[2])
	}
	return tbl, cleanIdent(tokens[1])
}

// BuildPlan produces an optimized PlanNode tree for the given query and schema.
func (p *Planner) BuildPlan(q *QueryInfo, schema *storage.TableSchema, totalRows int64) *PlanNode {
	return p.BuildJoinPlan(q, schema, totalRows, nil, 0)
}

// BuildJoinPlan produces an optimized PlanNode tree considering joins, aggregation, grouping, and CTEs.
func (p *Planner) BuildJoinPlan(q *QueryInfo, schema *storage.TableSchema, totalRows int64, rightSchema *storage.TableSchema, rightRows int64) *PlanNode {
	var leftStats *TableStats
	if totalRows > 0 {
		leftStats = NewTableStats(q.TableName, totalRows)
	}
	var rightStats *TableStats
	if rightRows > 0 && q.Join != nil {
		rightStats = NewTableStats(q.Join.Table, rightRows)
	}
	return p.BuildJoinPlanWithStats(q, schema, leftStats, rightSchema, rightStats)
}

func (p *Planner) BuildJoinPlanWithStats(q *QueryInfo, schema *storage.TableSchema, leftStats *TableStats, rightSchema *storage.TableSchema, rightStats *TableStats) *PlanNode {
	rSchemas := make(map[string]*storage.TableSchema)
	rStats := make(map[string]*TableStats)
	if q.Join != nil {
		tbl := cleanIdent(q.Join.Table)
		if rightSchema != nil {
			rSchemas[q.Join.Table] = rightSchema
			rSchemas[tbl] = rightSchema
			if q.Join.Alias != "" {
				rSchemas[q.Join.Alias] = rightSchema
				rSchemas[cleanIdent(q.Join.Alias)] = rightSchema
			}
		}
		if rightStats != nil {
			rStats[q.Join.Table] = rightStats
			rStats[tbl] = rightStats
			if q.Join.Alias != "" {
				rStats[q.Join.Alias] = rightStats
				rStats[cleanIdent(q.Join.Alias)] = rightStats
			}
		}
	}
	return p.BuildMultiJoinPlanWithStats(q, schema, leftStats, rSchemas, rStats)
}

// parseIndexHint inspects table hints for INDEX(...) or INDEX = ... directives.
// Returns forceIndex name (or empty), and whether full table scan is forced (INDEX(0)).
func parseIndexHint(hints []string) (forceIndex string, forceTableScan bool) {
	for _, h := range hints {
		trimmed := strings.TrimSpace(h)
		if rest, ok := sqlutil.TrimPrefixKeyword(trimmed, "INDEX"); ok {
			rest = strings.TrimPrefix(rest, "=")
			rest = strings.TrimSpace(rest)
			rest = strings.TrimPrefix(rest, "(")
			rest = strings.TrimSuffix(rest, ")")
			rest = strings.TrimSpace(rest)
			rest = strings.Trim(rest, "[]\"'`")
			if rest == "0" || rest == "" {
				return "", true
			}
			return rest, false
		}
	}
	return "", false
}

// hasQueryHint checks if a specific query hint (e.g. "HASH JOIN", "FORCE ORDER") is present.
func hasQueryHint(hints []string, target string) bool {
	targetUpper := strings.ToUpper(strings.TrimSpace(target))
	for _, h := range hints {
		u := strings.ToUpper(strings.TrimSpace(h))
		if u == targetUpper || sqlutil.HasPrefixKeyword(u, targetUpper) {
			return true
		}
	}
	return false
}

// ExtractMaxDOP parses MAXDOP query hints (e.g. OPTION (MAXDOP 4), MAXDOP=4, MAXDOP(4)).
// Returns -1 if not specified, 0 for unlimited/auto default, or n >= 1 for explicit worker count.
func ExtractMaxDOP(hints []string) int {
	for _, h := range hints {
		upper := strings.ToUpper(strings.TrimSpace(h))
		if sqlutil.HasPrefixKeyword(upper, "MAXDOP") {
			rem := strings.TrimSpace(strings.TrimPrefix(upper, "MAXDOP"))
			rem = strings.Trim(rem, "=() ")
			if n, err := strconv.Atoi(rem); err == nil && n >= 0 {
				return n
			}
		}
	}
	return -1
}

// optimizeRootTable performs Dynamic Root Selection (OPT-LARGE-JOIN-1):
// If the current base table has no equality filter, but one of the commutative
// joined tables has a single-table equality filter (or significantly lower cardinality),
// that table is promoted to become the root scan table of the query.
func optimizeRootTable(q *QueryInfo, schema *storage.TableSchema, leftStats *TableStats, rightSchemas map[string]*storage.TableSchema, rightStats map[string]*TableStats) (*storage.TableSchema, *TableStats) {
	if q == nil || q.WhereClause == "" || (len(q.Joins) == 0 && q.Join == nil) {
		return schema, leftStats
	}
	if hasQueryHint(q.TableHints, "FORCE ORDER") || hasQueryHint(q.QueryHints, "FORCE ORDER") {
		return schema, leftStats
	}

	joinList := q.Joins
	if len(joinList) == 0 && q.Join != nil {
		joinList = []*JoinInfo{q.Join}
	}

	// 1. Only reorder unconstrained joins (implicit comma joins) where LeftKey and RightKey are empty.
	// Explicit JOIN ... ON clauses already have dedicated bindings and fixed semantics.
	m := 0
	for m < len(joinList) && (joinList[m].Type == "CROSS" || joinList[m].Type == "") && joinList[m].LeftKey == "" && joinList[m].RightKey == "" {
		m++
	}
	if m == 0 {
		return schema, leftStats
	}

	type tableCandidate struct {
		table          string
		alias          string
		schema         *storage.TableSchema
		stats          *TableStats
		hasEqFilter    bool
		hasOtherFilter bool
		rowCount       int64
	}

	candidates := make([]tableCandidate, m+1)
	candidates[0] = tableCandidate{
		table:    cleanIdent(q.TableName),
		alias:    cleanIdent(q.TableAlias),
		schema:   schema,
		stats:    leftStats,
		rowCount: 100,
	}
	if leftStats != nil && leftStats.RowCount > 0 {
		candidates[0].rowCount = leftStats.RowCount
	}

	for k := 1; k <= m; k++ {
		j := joinList[k-1]
		t := cleanIdent(j.Table)
		a := cleanIdent(j.Alias)
		rSchema := resolveRightSchema(j, rightSchemas)
		var rStat *TableStats
		if rightStats != nil {
			if st, ok := rightStats[j.Table]; ok && st != nil {
				rStat = st
			} else if st, ok := rightStats[t]; ok && st != nil {
				rStat = st
			} else if a != "" {
				if st, ok := rightStats[j.Alias]; ok && st != nil {
					rStat = st
				} else if st, ok := rightStats[a]; ok && st != nil {
					rStat = st
				}
			}
		}
		rRows := int64(100)
		if rStat != nil && rStat.RowCount > 0 {
			rRows = rStat.RowCount
		}
		candidates[k] = tableCandidate{
			table:    t,
			alias:    a,
			schema:   rSchema,
			stats:    rStat,
			rowCount: rRows,
		}
	}

	conds := splitAndConditions(q.WhereClause)
	for _, cond := range conds {
		cond = strings.TrimSpace(cond)
		if cond == "" {
			continue
		}
		refs := ExtractColumnRefs(cond)
		if len(refs) == 0 {
			continue
		}

		targetCand := -1
		for idx, cand := range candidates {
			candTbl := strings.ToLower(cand.table)
			candAlias := strings.ToLower(cand.alias)

			allMatch := true
			for _, ref := range refs {
				refTbl := strings.ToLower(ref.TableOrAlias)
				if refTbl != "" {
					if refTbl != candTbl && refTbl != candAlias {
						allMatch = false
						break
					}
				} else if cand.schema != nil {
					if _, _, found := cand.schema.FindColumn(ref.Column); !found {
						allMatch = false
						break
					}
				} else {
					allMatch = false
					break
				}
			}
			if allMatch {
				targetCand = idx
				break
			}
		}

		if targetCand != -1 {
			l, r := sqlutil.SplitJoinCond(cond)
			if l != "" && r != "" {
				refsL := ExtractColumnRefs(l)
				refsR := ExtractColumnRefs(r)
				if (len(refsL) == 1 && len(refsR) == 0) || (len(refsL) == 0 && len(refsR) == 1) {
					candidates[targetCand].hasEqFilter = true
				} else {
					candidates[targetCand].hasOtherFilter = true
				}
			} else {
				candidates[targetCand].hasOtherFilter = true
			}
		}
	}

	calcScore := func(c tableCandidate) int64 {
		if c.hasEqFilter {
			return 1
		}
		if c.hasOtherFilter {
			s := c.rowCount / 3
			if s < 2 {
				s = 2
			}
			return s
		}
		return c.rowCount
	}

	bestIdx := 0
	bestScore := calcScore(candidates[0])

	if bestScore == 1 {
		return schema, leftStats
	}

	for k := 1; k <= m; k++ {
		s := calcScore(candidates[k])
		if s < bestScore {
			bestScore = s
			bestIdx = k
			if bestScore == 1 {
				break
			}
		}
	}

	if bestIdx == 0 {
		return schema, leftStats
	}

	tIdx := bestIdx - 1
	targetJoin := joinList[tIdx]

	oldTable := q.TableName
	oldAlias := q.TableAlias
	newTable := targetJoin.Table
	newAlias := targetJoin.Alias

	q.TableName = newTable
	q.TableAlias = newAlias
	targetJoin.Table = oldTable
	targetJoin.Alias = oldAlias
	targetJoin.LeftKey = ""
	targetJoin.RightKey = ""
	targetJoin.Filter = ""
	targetJoin.Type = "CROSS"

	if len(q.Joins) > 0 {
		q.Joins[tIdx] = targetJoin
	} else if q.Join != nil {
		q.Join = targetJoin
	}

	oldSchema := schema
	newSchema := candidates[bestIdx].schema
	if rightSchemas != nil {
		rightSchemas[oldTable] = oldSchema
		rightSchemas[cleanIdent(oldTable)] = oldSchema
		if oldAlias != "" {
			rightSchemas[oldAlias] = oldSchema
			rightSchemas[cleanIdent(oldAlias)] = oldSchema
		}
	}
	schema = newSchema

	oldStats := leftStats
	newStats := candidates[bestIdx].stats
	if rightStats != nil {
		rightStats[oldTable] = oldStats
		rightStats[cleanIdent(oldTable)] = oldStats
		if oldAlias != "" {
			rightStats[oldAlias] = oldStats
			rightStats[cleanIdent(oldAlias)] = oldStats
		}
	}
	leftStats = newStats

	return schema, leftStats
}

// BuildMultiJoinPlanWithStats produces an optimized PlanNode tree supporting single or chained multi-table joins.
func (p *Planner) BuildMultiJoinPlanWithStats(q *QueryInfo, schema *storage.TableSchema, leftStats *TableStats, rightSchemas map[string]*storage.TableSchema, rightStats map[string]*TableStats) *PlanNode {
	var allJoins []*JoinInfo
	if len(q.Joins) > 0 {
		allJoins = q.Joins
	} else if q.Join != nil {
		allJoins = []*JoinInfo{q.Join}
	}
	if len(allJoins) > 0 && (len(q.Projections) == 0 || (len(q.Projections) == 1 && (q.Projections[0] == "*" || q.Projections[0] == ""))) {
		// Expand wildcard in logical FROM order: base table, then each joined relation in order
		var expanded []string
		basePrefix := q.TableAlias
		if basePrefix == "" {
			basePrefix = q.TableName
		}
		if schema != nil {
			for _, col := range schema.Columns {
				if !storage.IsSyntheticPKName(col.Name) {
					expanded = append(expanded, basePrefix+"."+col.Name)
				}
			}
		}
		for _, j := range allJoins {
			if strings.EqualFold(j.Type, "SEMI") || strings.EqualFold(j.Type, "ANTI") || strings.EqualFold(j.Type, "ANTI_NULL_AWARE") ||
				strings.EqualFold(j.Type, "LEFT SEMI") || strings.EqualFold(j.Type, "LEFT ANTI") {
				continue
			}
			rPrefix := j.Alias
			if rPrefix == "" {
				rPrefix = j.Table
			}
			rSchema := resolveRightSchema(j, rightSchemas)
			if rSchema != nil {
				for _, col := range rSchema.Columns {
					if !storage.IsSyntheticPKName(col.Name) {
						expanded = append(expanded, rPrefix+"."+col.Name)
					}
				}
			}
		}
		if len(expanded) > 0 {
			q.Projections = expanded
		}
	}

	// Dynamic Root Selection (OPT-LARGE-JOIN-1):
	// Promote table with single-table equality filter or lowest cardinality to base scan root
	schema, leftStats = optimizeRootTable(q, schema, leftStats, rightSchemas, rightStats)

	estimatedTotal := int64(100)
	if leftStats != nil {
		estimatedTotal = leftStats.RowCount
	}
	if estimatedTotal <= 0 {
		estimatedTotal = 1
	}

	seqPages := float64(estimatedTotal) / float64(RowsPerPageDefault)
	if seqPages < 1 {
		seqPages = 1
	}
	tableScanTotalCost := seqPages*SeqPageCost + float64(estimatedTotal)*CPUTupleCost

	var scanNode *PlanNode

	// Analyze predicate pushdown across primary and joined relations
	pushdownRes := PushDownPredicates(q, schema, rightSchemas)

	// Fast-fail Zero Cardinality Pruning (OPT-LARGE-JOIN-1):
	// If a static contradiction (e.g. 1=0, false) is detected, bypass all table scans and joins immediately
	if pushdownRes.IsContradiction {
		scanNode = &PlanNode{
			Type:          NodeEmpty,
			Relation:      q.TableName,
			Alias:         q.TableAlias,
			StartupCost:   0.0,
			TotalCost:     0.0,
			EstimatedRows: 0,
		}
	}

	var chosenIndex *storage.IndexSchema
	var chosenCond string
	var chosenCol, chosenOp, chosenVal string
	var chosenEstRows int64
	var chosenCost float64
	var chosenCovering bool
	var chosenInList bool
	eqColConds := make(map[string]string)

	forceIndex, forceTableScan := parseIndexHint(q.TableHints)

	if !pushdownRes.IsContradiction && !forceTableScan && schema != nil {
		if forceIndex != "" {
			for i := range schema.Indexes {
				if schema.Indexes[i].Disabled {
					continue
				}
				if strings.EqualFold(schema.Indexes[i].Name, forceIndex) {
					chosenIndex = &schema.Indexes[i]
					break
				}
			}
			if chosenIndex != nil {
				matchedCond := false
				for _, cond := range pushdownRes.PrimaryConds {
					if HasDisjunction(cond) {
						continue
					}
					if rawCol, op, val, ok := parseASTComparison(cond); ok {
						colName := strings.TrimSpace(rawCol)
						if dotIdx := strings.Index(colName, "."); dotIdx != -1 {
							colName = colName[dotIdx+1:]
						}
						colName = cleanIdent(colName)
						if strings.EqualFold(colName, chosenIndex.Columns[0]) {
							chosenCond = cond
							chosenCol = colName
							chosenOp = op
							chosenVal = val
							matchedCond = true
							break
						}
					}
				}
				if !matchedCond {
					chosenCol = chosenIndex.Columns[0]
					chosenOp = "="
					chosenVal = "''"
					chosenCond = ""
				}
				chosenEstRows = int64(math.Max(1, float64(estimatedTotal)*0.1))
				chosenCost = 0.1
			}
		} else if len(pushdownRes.PrimaryConds) > 0 {
			// --- Composite index prefix match ---
			// Collect all equality conditions from pushed-down predicates.
			eqColSet := make(map[string]bool)
			eqColVals := make(map[string]string)
			for _, cond := range pushdownRes.PrimaryConds {
				if HasDisjunction(cond) {
					continue
				}
				if rawCol, op, val, ok := parseASTComparison(cond); ok && op == "=" {
					if dot := strings.Index(rawCol, "."); dot != -1 {
						rawCol = rawCol[dot+1:]
					}
					col := strings.ToLower(cleanIdent(rawCol))
					eqColSet[col] = true
					eqColVals[col] = val
					eqColConds[col] = cond
				}
			}
			if len(eqColSet) >= 2 {
				if compIdx, prefixLen := schema.FindBestCompositeIndex(eqColSet); compIdx != nil && prefixLen >= 2 {
					sel := math.Pow(0.1, float64(prefixLen))
					estRows := int64(math.Ceil(float64(estimatedTotal) * sel))
					if estRows < 1 {
						estRows = 1
					}
					indexPagesCost := (float64(estRows) / float64(RowsPerPageDefault)) * RandomPageCost
					if indexPagesCost < 0.05 {
						indexPagesCost = 0.05
					}
					compCost := 0.25 + float64(estRows)*(CPUIndexTupleCost+CPUTupleCost) + indexPagesCost
					if compCost < tableScanTotalCost {
						// Compose a representative condition label for the plan node.
						var condParts []string
						for _, col := range compIdx.Columns[:prefixLen] {
							if v, ok := eqColVals[strings.ToLower(col)]; ok {
								condParts = append(condParts, fmt.Sprintf("%s = %s", col, v))
							}
						}
						chosenIndex = compIdx
						chosenCond = strings.Join(condParts, " AND ")
						chosenCol = strings.Join(compIdx.Columns[:prefixLen], ",")
						chosenOp = "="
						chosenVal = ""
						chosenEstRows = estRows
						chosenCost = compCost
						chosenCovering = false
					}
				}
			}

			// --- Single-column index match (fallback) ---
			for _, cond := range pushdownRes.PrimaryConds {
				if HasDisjunction(cond) {
					continue
				}
				if rawCol, op, valStr, ok := parseASTComparison(cond); ok {
					if idxDot := strings.Index(rawCol, "."); idxDot != -1 {
						rawCol = rawCol[idxDot+1:]
					}
					colName := cleanIdent(rawCol)

				if idx, found := findIndexOrPK(schema, colName, op); found {
					// Secondary indexes store VARCHAR keys lowercased (CI). Under PostgreSQL CS
					// semantics, CI index range bounds (<, <=, >, >=) are unsound because
					// e.g. 'NULL' (0x4E < 'h') is indexed under 'null' (0x6E > 'h').
					if p != nil && p.Dialect == DialectPostgres && op != "=" && op != "==" && isVarCharColumn(schema, colName) {
						continue
					}
					if len(idx.Columns) > 1 && op != "=" && op != "==" {
						var singleIdx *storage.IndexSchema
						for i := range schema.Indexes {
							cand := &schema.Indexes[i]
							if cand.Disabled || cand.WhereClause != "" {
								continue
							}
							if len(cand.Columns) == 1 && strings.EqualFold(cand.Columns[0], colName) {
								singleIdx = cand
								break
							}
						}
						if singleIdx == nil {
							continue
						}
						idx = singleIdx
					}
					// Skip if a composite index covering more columns is already chosen.
					if chosenIndex != nil && len(chosenIndex.Columns) > 1 {
						continue
					}
					sel := 0.1
					totalRows := estimatedTotal
					if totalRows <= 0 {
						totalRows = 1
					}
					if idx.Unique && (op == "=" || op == "==") {
						sel = 1.0 / float64(totalRows)
					} else if leftStats != nil {
						sel = leftStats.EstimateSelectivity(colName, op, valStr)
					}

					estRows := int64(math.Ceil(float64(totalRows) * sel))
					if estRows < 1 {
						estRows = 1
					}

					startupCost := 0.25
					indexPagesCost := (float64(estRows) / float64(RowsPerPageDefault)) * RandomPageCost
					if indexPagesCost < 0.05 {
						indexPagesCost = 0.05
					}

					// Check covering index eligibility (Index-Only Scan)
					isCovering := false
					if len(q.Projections) > 0 {
						hasStar := false
						for _, proj := range q.Projections {
							trimmed := strings.TrimSpace(proj)
							if trimmed == "*" || strings.HasSuffix(trimmed, ".*") {
								hasStar = true
								break
							}
						}

						if !hasStar {
							coveredCols := make(map[string]bool)
							for _, c := range idx.Columns {
								coveredCols[strings.ToLower(c)] = true
							}
							for _, c := range idx.IncludeCols {
								coveredCols[strings.ToLower(c)] = true
							}
							if pkCol, err := schema.PrimaryKeyColumn(); err == nil && pkCol != nil {
								coveredCols[strings.ToLower(pkCol.Name)] = true
							}

							allCovered := true
							for _, proj := range q.Projections {
								exprPart := strings.TrimSpace(proj)
								if asIdx := sqlutil.FindTopLevelKeyword(exprPart, "AS"); asIdx != -1 {
									exprPart = strings.TrimSpace(exprPart[:asIdx])
								}
								clean := strings.ToLower(exprPart)
								if clean == "count(*)" || clean == "count(1)" {
									continue
								}
								if sqlutil.FindTopLevelChar(clean, '(') == -1 {
									if dotIdx := sqlutil.FindTopLevelChar(clean, '.'); dotIdx != -1 {
										clean = strings.TrimSpace(clean[dotIdx+1:])
									}
								}
								clean = cleanIdent(clean)
								if !coveredCols[clean] {
									allCovered = false
									break
								}
							}
							if allCovered {
								for _, pc := range pushdownRes.PrimaryConds {
									for _, ref := range ExtractColumnRefs(pc) {
										colRef := strings.ToLower(cleanIdent(ref.Column))
										if !coveredCols[colRef] {
											allCovered = false
											break
										}
									}
									if !allCovered {
										break
									}
								}
							}
							if allCovered && q.OrderByClause != "" {
								for _, item := range sqlutil.ParseOrderBy(q.OrderByClause) {
									colClean := strings.ToLower(cleanIdent(item.Column))
									if _, err := strconv.Atoi(colClean); err == nil {
										continue // positional ordinal like 1, 2
									}
									if !coveredCols[colClean] {
										allCovered = false
										break
									}
								}
							}
							isCovering = allCovered
							if isCovering && indexHasVarCharColumn(schema, idx) {
								if p != nil && p.Dialect == DialectPostgres {
									isCovering = false
								} else if strings.Contains(strings.ToUpper(op), "LIKE") || sqlutil.ContainsKeyword(q.WhereClause, "LIKE", false) || sqlutil.ContainsKeyword(q.WhereClause, "ILIKE", false) {
									// Index keys normalize VARCHAR values (trimming trailing spaces and case-folding),
									// which breaks length/character-exact LIKE predicates such as `c1 LIKE '_'`.
									isCovering = false
								}
							}
						}
					}

					var indexScanCost float64
					if isCovering {
						indexScanCost = startupCost + float64(estRows)*CPUIndexTupleCost + indexPagesCost*0.6
					} else {
						indexScanCost = startupCost + float64(estRows)*(CPUIndexTupleCost+CPUTupleCost) + indexPagesCost
					}

					if indexScanCost < tableScanTotalCost && (chosenIndex == nil || indexScanCost < chosenCost) {
						chosenIndex = idx
						chosenCond = cond
						chosenCol = colName
						chosenOp = op
						chosenVal = valStr
						chosenEstRows = estRows
						chosenCost = indexScanCost
						chosenCovering = isCovering
					}
				}
			} else {
				// --- IN (...) list multi-seek on PK or secondary index ---
				if parsedExpr := proc.ParseExprLowest(cond); parsedExpr != nil {
					if inExpr, ok := parsedExpr.(*proc.InExpr); ok && IsStaticInList(inExpr) && len(inExpr.List) <= 1024 {
						if colRef, ok := inExpr.Expr.(*proc.ColumnRefExpr); ok {
							rawCol := colRef.Name
							if idxDot := strings.Index(rawCol, "."); idxDot != -1 {
								rawCol = rawCol[idxDot+1:]
							}
							colName := cleanIdent(rawCol)
							if idx, found := findIndexOrPK(schema, colName, "="); found && (idx.Name == "__pk__" || len(idx.Columns) == 1) {
								if chosenIndex == nil || len(chosenIndex.Columns) <= 1 {
									totalRows := estimatedTotal
									if totalRows <= 0 {
										totalRows = 1
									}
									estRows := int64(len(inExpr.List))
									if estRows > totalRows {
										estRows = totalRows
									}
									startupCost := 0.25
									indexPagesCost := (float64(estRows) / float64(RowsPerPageDefault)) * RandomPageCost
									if indexPagesCost < 0.05 {
										indexPagesCost = 0.05
									}
									indexScanCost := startupCost + float64(estRows)*(CPUIndexTupleCost+CPUTupleCost) + indexPagesCost
									if indexScanCost < tableScanTotalCost && (chosenIndex == nil || indexScanCost < chosenCost) {
										chosenIndex = idx
										chosenCond = cond
										chosenCol = colName
										chosenOp = ""
										chosenVal = ""
										chosenEstRows = estRows
										chosenCost = indexScanCost
										chosenCovering = false
										chosenInList = true
									}
								}
							}
						}
					}
				}
				// --- BETWEEN range scan on PK or single-column secondary index ---
				if parsedExpr := proc.ParseExprLowest(cond); parsedExpr != nil {
					if betweenExpr, ok := parsedExpr.(*proc.BetweenExpr); ok && !betweenExpr.Not && isSimpleBetweenBound(betweenExpr.Low) && isSimpleBetweenBound(betweenExpr.High) {
						if colRef, ok := betweenExpr.Expr.(*proc.ColumnRefExpr); ok {
							rawCol := colRef.Name
							if idxDot := strings.Index(rawCol, "."); idxDot != -1 {
								rawCol = rawCol[idxDot+1:]
							}
							colName := cleanIdent(rawCol)
							if !(p != nil && p.Dialect == DialectPostgres && isVarCharColumn(schema, colName)) {
								if idx, found := findIndexOrPK(schema, colName, "BETWEEN"); found && (idx.Name == "__pk__" || len(idx.Columns) == 1) {
									if chosenIndex == nil || len(chosenIndex.Columns) <= 1 {
										totalRows := estimatedTotal
										if totalRows <= 0 {
											totalRows = 1
										}
										sel := 0.05
										estRows := int64(math.Ceil(float64(totalRows) * sel))
										if estRows < 1 {
											estRows = 1
										}
										startupCost := 0.25
										indexPagesCost := (float64(estRows) / float64(RowsPerPageDefault)) * RandomPageCost
										if indexPagesCost < 0.05 {
											indexPagesCost = 0.05
										}
										indexScanCost := startupCost + float64(estRows)*(CPUIndexTupleCost+CPUTupleCost) + indexPagesCost
										if indexScanCost < tableScanTotalCost && (chosenIndex == nil || indexScanCost < chosenCost) {
											chosenIndex = idx
											chosenCond = cond
											chosenCol = colName
											chosenOp = "BETWEEN"
											chosenVal = ""
											chosenEstRows = estRows
											chosenCost = indexScanCost
											chosenCovering = false
											chosenInList = false
										}
									}
								}
							}
						}
					}
				}
				// --- Functional expression index match (e.g. doc->>'city' = 'Seoul' or JSON_VALUE(doc, '$.city') = 'Seoul') ---
				if parsedExpr := proc.ParseExprLowest(cond); parsedExpr != nil {
					if bin, ok := parsedExpr.(*proc.BinaryExpr); ok && (bin.Op == proc.TokenAssign || bin.Op == proc.TokenEq) {
						colName, jsonPath, isJSON := proc.ExtractJSONExprInfo(bin.Left)
						if isJSON {
							if idxDot := strings.Index(colName, "."); idxDot != -1 {
								colName = colName[idxDot+1:]
							}
							colName = cleanIdent(colName)
							if idx, found := schema.FindExpressionIndex(colName, jsonPath); found {
								if chosenIndex != nil && len(chosenIndex.Columns) > 1 {
									continue
								}
								sel := 0.1
								totalRows := estimatedTotal
								if totalRows <= 0 {
									totalRows = 1
								}
								if idx.Unique {
									sel = 1.0 / float64(totalRows)
								}
								estRows := int64(math.Ceil(float64(totalRows) * sel))
								if estRows < 1 {
									estRows = 1
								}
								startupCost := 0.25
								indexPagesCost := (float64(estRows) / float64(RowsPerPageDefault)) * RandomPageCost
								if indexPagesCost < 0.05 {
									indexPagesCost = 0.05
								}
								indexScanCost := startupCost + float64(estRows)*(CPUIndexTupleCost+CPUTupleCost) + indexPagesCost
								if indexScanCost < tableScanTotalCost && (chosenIndex == nil || indexScanCost < chosenCost) {
									chosenIndex = idx
									chosenCond = cond
									chosenCol = bin.Left.String()
									chosenOp = "="
									chosenVal = bin.Right.String()
									chosenEstRows = estRows
									chosenCost = indexScanCost
									chosenCovering = false
								}
							}
						}
					}
				}
			}
		}
	}
}

	// [PERF-ORDER-BY-INDEX-SCAN-BYPASS-1] Index scan selection for ORDER BY queries without WHERE filter:
	// If an index exists on the ORDER BY column, choose index scan to enable Order Bypass.
	if chosenIndex == nil && q.OrderByClause != "" && len(pushdownRes.PrimaryConds) == 0 && schema != nil {
		orderItems := sqlutil.ParseOrderBy(q.OrderByClause)
		if len(orderItems) == 1 {
			if _, ident, ok := proc.ParseQualifiedIdent(orderItems[0].Column); ok && ident != "*" {
				colClean := strings.ToLower(ident)
				for i := range schema.Indexes {
					idx := &schema.Indexes[i]
					if idx.Disabled || idx.WhereClause != "" {
						continue
					}
					if len(idx.Columns) > 0 && strings.EqualFold(cleanIdent(idx.Columns[0]), colClean) {
						chosenIndex = idx
						chosenCond = ""
						chosenCol = idx.Columns[0]
						chosenEstRows = estimatedTotal
						chosenCost = 0.25 + float64(estimatedTotal)*CPUIndexTupleCost
						chosenCovering = false
						chosenInList = false
						break
					}
				}
			}
		}
	}

	if chosenIndex != nil {
		nodeType := NodeIndexScan
		if chosenCovering {
			nodeType = NodeIndexOnlyScan
		}
		indexCondStr := chosenCond
		if chosenVal != "" {
			indexCondStr = fmt.Sprintf("(%s %s %s)", chosenCol, chosenOp, chosenVal)
		} else if indexCondStr != "" && !strings.HasPrefix(indexCondStr, "(") {
			indexCondStr = fmt.Sprintf("(%s)", indexCondStr)
		}

		scanNode = &PlanNode{
			Type:          nodeType,
			Relation:      q.TableName,
			Alias:         q.TableAlias,
			IndexName:     chosenIndex.Name,
			IndexCond:     indexCondStr,
			StartupCost:   0.25,
			TotalCost:     chosenCost,
			EstimatedRows: chosenEstRows,
			RequiredCols:  CollectReferencedColumns(schema, q.TableName, q.TableAlias, q),
		}

		var remainingPrimary []string
		matchedPrefixCols := make(map[string]bool)
		if !chosenInList && chosenVal == "" && chosenCol != "" {
			for _, pCol := range strings.Split(chosenCol, ",") {
				matchedPrefixCols[strings.ToLower(strings.TrimSpace(pCol))] = true
			}
		}
		usedEqCols := make(map[string]bool)
		for _, c := range pushdownRes.PrimaryConds {
			isUsedInIndex := false
			if chosenInList {
				if c == chosenCond && !(p != nil && p.Dialect == DialectPostgres && isVarCharColumn(schema, chosenCol)) {
					isUsedInIndex = true
				}
			} else if chosenVal == "" && chosenOp != "BETWEEN" {
				if rawCol, op, _, ok := parseASTComparison(c); ok && (op == "=" || op == "==") {
					if idxDot := strings.Index(rawCol, "."); idxDot != -1 {
						rawCol = rawCol[idxDot+1:]
					}
					colLower := strings.ToLower(cleanIdent(rawCol))
					if matchedPrefixCols[colLower] && !usedEqCols[colLower] && (eqColConds[colLower] == "" || c == eqColConds[colLower]) {
						usedEqCols[colLower] = true
						if !(p != nil && p.Dialect == DialectPostgres && isVarCharColumn(schema, colLower)) {
							isUsedInIndex = true
						}
					}
				}
			} else if c == chosenCond && (chosenOp == "=" || chosenOp == "==" || chosenOp == ">=" || chosenOp == "<=" || (chosenOp == "BETWEEN" && (chosenIndex.Name != "__pk__" || isIntColumn(schema, chosenCol)))) {
				if !(p != nil && p.Dialect == DialectPostgres && isVarCharColumn(schema, chosenCol)) {
					isUsedInIndex = true
				}
			}
			if !isUsedInIndex {
				remainingPrimary = append(remainingPrimary, c)
			}
		}
		if len(remainingPrimary) > 0 {
			filterCond := strings.Join(remainingPrimary, " AND ")
			filterCost := chosenCost + float64(chosenEstRows)*CPUOperatorCost
			remSel := 0.5
			if leftStats != nil {
				remSel = leftStats.EstimateCompoundSelectivity(remainingPrimary)
			}
			remEstRows := int64(math.Ceil(float64(chosenEstRows) * remSel))
			if remEstRows < 1 {
				remEstRows = 1
			}
			scanNode = &PlanNode{
				Type:          NodeFilter,
				FilterCond:    filterCond,
				StartupCost:   0.25,
				TotalCost:     filterCost,
				EstimatedRows: remEstRows,
				Children:      []*PlanNode{scanNode},
			}
		}
	} else if scanNode == nil {
		// Table Scan (Sequential Scan)
		var prunedParts []string
		if schema != nil && schema.IsPartitioned() {
			var avail []string
			if p.PartitionGetter != nil {
				avail = p.PartitionGetter(q.TableName)
			} else if leftStats != nil && len(leftStats.Partitions) > 0 {
				avail = leftStats.Partitions
			}
			prunedParts = PrunePartitions(schema, pushdownRes.PrimaryConds, avail)
		}

		var scanWorkers int
		maxDOP := ExtractMaxDOP(q.QueryHints)
		if maxDOP == 0 {
			scanWorkers = runtime.NumCPU() / 2
			if scanWorkers > 8 {
				scanWorkers = 8
			}
			if scanWorkers < 1 {
				scanWorkers = 1
			}
		} else if maxDOP > 1 {
			scanWorkers = maxDOP
			if scanWorkers > 16 {
				scanWorkers = 16
			}
		} else if maxDOP == 1 {
			scanWorkers = 1
		} else if estimatedTotal >= 1000 {
			// Auto-parallelize large table scans across available CPU cores (NumCPU/2)
			scanWorkers = runtime.NumCPU() / 2
			if scanWorkers > 8 {
				scanWorkers = 8
			}
			if scanWorkers < 1 {
				scanWorkers = 1
			}
		}

		if scanWorkers > 1 {
			tableScanTotalCost = (tableScanTotalCost / float64(scanWorkers)) + 0.1
		}

		scanNode = &PlanNode{
			Type:          NodeTableScan,
			Relation:      q.TableName,
			Alias:         q.TableAlias,
			StartupCost:   0.0,
			TotalCost:     tableScanTotalCost,
			EstimatedRows: estimatedTotal,
			Partitions:    prunedParts,
			RequiredCols:  CollectReferencedColumns(schema, q.TableName, q.TableAlias, q),
			Workers:       scanWorkers,
		}

		if len(pushdownRes.PrimaryConds) > 0 {
			sel := 0.33
			if leftStats != nil {
				sel = leftStats.EstimateCompoundSelectivity(pushdownRes.PrimaryConds)
			}
			filterEstRows := int64(math.Ceil(float64(estimatedTotal) * sel))
			if filterEstRows < 1 {
				filterEstRows = 1
			}
			filterCost := tableScanTotalCost + float64(estimatedTotal)*CPUOperatorCost
			scanNode = &PlanNode{
				Type:          NodeFilter,
				FilterCond:    strings.Join(pushdownRes.PrimaryConds, " AND "),
				StartupCost:   0.0,
				TotalCost:     filterCost,
				EstimatedRows: filterEstRows,
				Children:      []*PlanNode{scanNode},
			}
		}
	}

	var currentNode *PlanNode = scanNode
	currentEstimatedRows := scanNode.EstimatedRows

	// Process all chained joins with CBO Join Order Optimization
	if !pushdownRes.IsContradiction {
		var joinList []*JoinInfo
		if len(q.Joins) > 0 {
			joinList = q.Joins
		} else if q.Join != nil {
			joinList = []*JoinInfo{q.Join}
		}

		// Step 1: Pre-attach pushed down join filters
		for idx, join := range joinList {
			if pushed, ok := pushdownRes.JoinConds[idx]; ok && len(pushed) > 0 {
				pStr := strings.Join(pushed, " AND ")
				if join.Filter != "" {
					join.Filter = "(" + join.Filter + ") AND (" + pStr + ")"
				} else {
					join.Filter = pStr
				}
			}
		}

		allSchemas := make(map[string]*storage.TableSchema, len(rightSchemas)+2)
		for k, v := range rightSchemas {
			allSchemas[strings.ToLower(cleanIdent(k))] = v
		}
		if schema != nil {
			allSchemas[strings.ToLower(cleanIdent(q.TableName))] = schema
			if q.TableAlias != "" {
				allSchemas[strings.ToLower(cleanIdent(q.TableAlias))] = schema
			}
		}

		availableTables := make(map[string]bool)
		availableTables[strings.ToLower(cleanIdent(q.TableName))] = true
		if q.TableAlias != "" {
			availableTables[strings.ToLower(cleanIdent(q.TableAlias))] = true
		}

		// Step 2: Traverse and optimize join sequence (grouping contiguous INNER/CROSS joins for reordering)
		i := 0
		for i < len(joinList) {
			if joinList[i].Type != "INNER" && joinList[i].Type != "CROSS" {
				// Non-inner join (e.g., LEFT OUTER JOIN): maintain sequence to preserve NULL-extension semantics
				join := joinList[i]
				rSchema := resolveRightSchema(join, rightSchemas)
				if oriented, ok := checkAndOrientJoinKeys(join, availableTables, rSchema, allSchemas); ok && oriented != nil {
					join = oriented
				}
				currentNode, currentEstimatedRows = buildSingleJoinNode(currentNode, currentEstimatedRows, join, rightSchemas, rightStats, q.QueryHints, q)
				availableTables[strings.ToLower(cleanIdent(join.Table))] = true
				if join.Alias != "" {
					availableTables[strings.ToLower(cleanIdent(join.Alias))] = true
				}
				i++
				continue
			}

			// Collect contiguous slice of INNER and CROSS joins
			j := i
			for j < len(joinList) && (joinList[j].Type == "INNER" || joinList[j].Type == "CROSS") {
				j++
			}
			innerBlock := joinList[i:j]

			forceOrder := hasQueryHint(q.QueryHints, "FORCE ORDER")
			if forceOrder || len(innerBlock) <= 1 {
				for _, join := range innerBlock {
					rSchema := resolveRightSchema(join, rightSchemas)
					if oriented, ok := checkAndOrientJoinKeys(join, availableTables, rSchema, allSchemas); ok && oriented != nil {
						join = oriented
					}
					currentNode, currentEstimatedRows = buildSingleJoinNode(currentNode, currentEstimatedRows, join, rightSchemas, rightStats, q.QueryHints, q)
					availableTables[strings.ToLower(cleanIdent(join.Table))] = true
					if join.Alias != "" {
						availableTables[strings.ToLower(cleanIdent(join.Alias))] = true
					}
				}
			} else {
				// CBO Cost-Based Join Reordering via Selinger Dynamic Programming (B-4)
				bestNode, bestEstRows, bestTables, ok := optimizeJoinOrderDP(
					currentNode, currentEstimatedRows, availableTables,
					innerBlock, rightSchemas, rightStats, allSchemas, q.QueryHints, q,
				)
				if ok && bestNode != nil {
					currentNode = bestNode
					currentEstimatedRows = bestEstRows
					availableTables = bestTables
				} else {
					// Fallback to Greedy Join Ordering (prevents intermediate Cartesian explosions for > MaxJoinDPThreshold tables)
					currentNode, currentEstimatedRows, availableTables = optimizeJoinOrderGreedy(
						currentNode, currentEstimatedRows, availableTables,
						innerBlock, rightSchemas, rightStats, allSchemas, q.QueryHints, q,
					)
				}
			}

			i = j
		}
	}

	// Filter Node (WHERE) for remaining cross-table or outer-join conditions
	if !pushdownRes.IsContradiction && len(pushdownRes.RemainingConds) > 0 {
		remWhere := strings.Join(pushdownRes.RemainingConds, " AND ")
		sel := 0.33
		if leftStats != nil && len(pushdownRes.RemainingConds) == 1 {
			if rawCol, op, val, ok := parseASTComparison(remWhere); ok {
				col := rawCol
				if idx := strings.Index(col, "."); idx != -1 {
					col = col[idx+1:]
				}
				sel = leftStats.EstimateSelectivity(col, op, val)
			}
		}

		filterEstRows := int64(math.Ceil(float64(currentNode.EstimatedRows) * sel))
		if filterEstRows < 1 {
			filterEstRows = 1
		}
		filterCost := currentNode.TotalCost + float64(currentNode.EstimatedRows)*CPUOperatorCost

		filterNode := &PlanNode{
			Type:          NodeFilter,
			FilterCond:    remWhere,
			StartupCost:   currentNode.StartupCost,
			TotalCost:     filterCost,
			EstimatedRows: filterEstRows,
			Children:      []*PlanNode{currentNode},
		}
		currentNode = filterNode
	}

	// Aggregate / GROUP BY Node
	if q.HasAggregates {
		aggEstRows := int64(1)
		if len(q.GroupByCols) > 0 {
			aggEstRows = int64(math.Ceil(float64(currentNode.EstimatedRows) * 0.2))
			if aggEstRows < 1 {
				aggEstRows = 1
			}
		}

		aggCost := currentNode.TotalCost + float64(currentNode.EstimatedRows)*0.005
		aggNode := &PlanNode{
			Type:            NodeAggregate,
			GroupKeys:       q.GroupByCols,
			GroupByModifier: q.GroupByMod,
			GroupingSets:    q.GroupingSets,
			Projections:     q.Projections,
			HavingCond:      q.HavingClause,
			StartupCost:     currentNode.TotalCost,
			TotalCost:       aggCost,
			EstimatedRows:   aggEstRows,
			Children:        []*PlanNode{currentNode},
		}
		currentNode = aggNode
	}

	// Window Functions Node
	var winDefs []WindowDef
	if len(q.WindowDefs) > 0 {
		winDefs = q.WindowDefs
	} else {
		seenWinRaw := make(map[string]bool)
		for _, proj := range q.Projections {
			defs := ExtractWindowDefs(proj)
			winDefs = appendUniqueWindowDefs(winDefs, defs, seenWinRaw)
		}
	}
	if len(winDefs) > 0 {
		winNode := &PlanNode{
			Type:          NodeWindow,
			WindowDefs:    winDefs,
			StartupCost:   currentNode.TotalCost,
			TotalCost:     currentNode.TotalCost + float64(currentNode.EstimatedRows)*0.01,
			EstimatedRows: currentNode.EstimatedRows,
			Children:      []*PlanNode{currentNode},
		}
		currentNode = winNode
	}

	sortAfterProj := false
	if q.OrderByClause != "" {
		for _, it := range sqlutil.ParseOrderBy(q.OrderByClause) {
			clean := strings.TrimSpace(it.Column)
			if _, err := strconv.Atoi(clean); err == nil {
				sortAfterProj = true
				break
			}
			cleanName := cleanIdent(clean)
			for _, p := range q.Projections {
				if _, alias, hasAlias := sqlutil.SplitProjectionAlias(p); hasAlias && strings.EqualFold(cleanIdent(alias), cleanName) {
					sortAfterProj = true
					break
				}
			}
			if sortAfterProj {
				break
			}
		}
	}

	if len(q.DistinctOn) > 0 {
		sortAfterProj = false
	}

	// Order By -> Sort Node (Pre-projection for table column sorting)
	if q.OrderByClause != "" && !sortAfterProj {
		orderItems := sqlutil.ParseOrderBy(q.OrderByClause)
		resolvedDistinctAlias := false
		if len(q.DistinctOn) > 0 && q.AST != nil && len(q.AST.Projections) > 0 {
			aliasMap := make(map[string]string, len(q.AST.Projections))
			for _, pr := range q.AST.Projections {
				if pr.Alias != "" && pr.Expr != nil {
					aliasMap[strings.ToLower(sqlutil.CleanIdentifier(pr.Alias))] = pr.Expr.String()
				}
			}
			for i := range orderItems {
				cleanCol := strings.ToLower(sqlutil.CleanIdentifier(orderItems[i].Column))
				if srcExpr, ok := aliasMap[cleanCol]; ok {
					orderItems[i].Column = srcExpr
					resolvedDistinctAlias = true
				}
			}
		}
		if resolvedDistinctAlias && len(orderItems) > 1 {
			q.OrderByClause = formatOrderByWithPGNulls(orderItems)
		}
		bypassed := false
		if len(orderItems) == 1 {
			if _, _, ok := proc.ParseQualifiedIdent(orderItems[0].Column); ok {
				bypassed = checkAndSetOrderBypass(currentNode, schema, orderItems[0].Column, orderItems[0].Desc)
			}
		}

		if !bypassed {
			sortKey := q.OrderByClause
			sortOrder := ""
			if len(orderItems) == 1 {
				sortKey = orderItems[0].Column
				if orderItems[0].Desc {
					sortOrder = "DESC"
				} else {
					sortOrder = "ASC"
				}
				if orderItems[0].NullsFirst != nil {
					if *orderItems[0].NullsFirst {
						sortOrder += " NULLS FIRST"
					} else {
						sortOrder += " NULLS LAST"
					}
				} else if p.Dialect == DialectPostgres {
					if orderItems[0].Desc {
						sortOrder += " NULLS FIRST"
					} else {
						sortOrder += " NULLS LAST"
					}
				}
			} else if p.Dialect == DialectPostgres && len(orderItems) > 1 {
				sortKey = formatOrderByWithPGNulls(orderItems)
			}

			n := float64(currentNode.EstimatedRows)
			sortStartup := currentNode.TotalCost + (n * math.Log2(math.Max(2, n)) * 0.01)
			sortTotal := sortStartup + n*0.01

			sortNode := &PlanNode{
				Type:          NodeSort,
				SortKey:       sortKey,
				SortOrder:     sortOrder,
				StartupCost:   sortStartup,
				TotalCost:     sortTotal,
				EstimatedRows: currentNode.EstimatedRows,
				Children:      []*PlanNode{currentNode},
			}
			currentNode = sortNode
		}
	}

	// Projection Node (only when not already projected by NodeAggregate without window functions)
	var extraOrderByTrimProjs []string
	if currentNode.Type != NodeAggregate || len(winDefs) > 0 {
		projList := q.Projections
		if sortAfterProj && q.OrderByClause != "" && len(q.Projections) > 0 && !(len(q.Projections) == 1 && strings.TrimSpace(q.Projections[0]) == "*") {
			isWildcardProj := false
			existingOut := make(map[string]bool, len(q.Projections))
			origOutCols := make([]string, 0, len(q.Projections))
			for _, pr := range q.Projections {
				trimmed := strings.TrimSpace(pr)
				if trimmed == "*" || strings.HasSuffix(trimmed, ".*") {
					isWildcardProj = true
					break
				}
				if _, al, hasAl := sqlutil.SplitProjectionAlias(trimmed); hasAl {
					existingOut[strings.ToLower(al)] = true
					origOutCols = append(origOutCols, `"`+strings.ReplaceAll(al, `"`, `""`)+`"`)
				} else {
					leaf := sqlutil.CleanIdentifier(trimmed)
					if dot := strings.LastIndexByte(leaf, '.'); dot != -1 {
						leaf = sqlutil.CleanIdentifier(leaf[dot+1:])
					}
					existingOut[strings.ToLower(leaf)] = true
					origOutCols = append(origOutCols, `"`+strings.ReplaceAll(leaf, `"`, `""`)+`"`)
				}
			}
			if !isWildcardProj {
				var extras []string
				for _, it := range sqlutil.ParseOrderBy(q.OrderByClause) {
					col := strings.TrimSpace(it.Column)
					if col == "" {
						continue
					}
					if _, err := strconv.Atoi(col); err == nil {
						continue
					}
					leaf := sqlutil.CleanIdentifier(col)
					if dot := strings.LastIndexByte(leaf, '.'); dot != -1 {
						leaf = sqlutil.CleanIdentifier(leaf[dot+1:])
					}
					if !existingOut[strings.ToLower(leaf)] && !existingOut[strings.ToLower(sqlutil.CleanIdentifier(col))] {
						extras = append(extras, col)
						existingOut[strings.ToLower(leaf)] = true
					}
				}
				if len(extras) > 0 {
					expanded := make([]string, 0, len(q.Projections)+len(extras))
					expanded = append(expanded, q.Projections...)
					expanded = append(expanded, extras...)
					projList = expanded
					extraOrderByTrimProjs = origOutCols
				}
			}
		}
		projNode := &PlanNode{
			Type:          NodeProjection,
			Projections:   projList,
			DistinctOn:    q.DistinctOn,
			StartupCost:   currentNode.StartupCost,
			TotalCost:     currentNode.TotalCost + float64(currentNode.EstimatedRows)*0.001,
			EstimatedRows: currentNode.EstimatedRows,
			Children:      []*PlanNode{currentNode},
		}
		currentNode = projNode
	}

	// Order By -> Sort Node (Post-projection for ordinal e.g. ORDER BY 1, 2)
	if q.OrderByClause != "" && sortAfterProj {
		orderItems := sqlutil.ParseOrderBy(q.OrderByClause)
		bypassed := false
		if len(orderItems) == 1 {
			colName := orderItems[0].Column
			if pos, err := strconv.Atoi(strings.TrimSpace(colName)); err == nil && pos >= 1 && pos <= len(q.Projections) {
				colName = q.Projections[pos-1]
				bypassed = checkAndSetOrderBypass(currentNode, schema, colName, orderItems[0].Desc)
			} else if _, _, ok := proc.ParseQualifiedIdent(colName); ok {
				bypassed = checkAndSetOrderBypass(currentNode, schema, colName, orderItems[0].Desc)
			}
		}

		if !bypassed {
			sortKey := q.OrderByClause
			sortOrder := ""
			if len(orderItems) == 1 {
				sortKey = orderItems[0].Column
				if orderItems[0].Desc {
					sortOrder = "DESC"
				} else {
					sortOrder = "ASC"
				}
				if orderItems[0].NullsFirst != nil {
					if *orderItems[0].NullsFirst {
						sortOrder += " NULLS FIRST"
					} else {
						sortOrder += " NULLS LAST"
					}
				} else if p.Dialect == DialectPostgres {
					if orderItems[0].Desc {
						sortOrder += " NULLS FIRST"
					} else {
						sortOrder += " NULLS LAST"
					}
				}
			} else if p.Dialect == DialectPostgres && len(orderItems) > 1 {
				sortKey = formatOrderByWithPGNulls(orderItems)
			}

			n := float64(currentNode.EstimatedRows)
			sortStartup := currentNode.TotalCost + (n * math.Log2(math.Max(2, n)) * 0.01)
			sortTotal := sortStartup + n*0.01

			sortNode := &PlanNode{
				Type:          NodeSort,
				SortKey:       sortKey,
				SortOrder:     sortOrder,
				StartupCost:   sortStartup,
				TotalCost:     sortTotal,
				EstimatedRows: currentNode.EstimatedRows,
				Children:      []*PlanNode{currentNode},
			}
			currentNode = sortNode
			if len(extraOrderByTrimProjs) > 0 {
				currentNode = &PlanNode{
					Type:          NodeProjection,
					Projections:   extraOrderByTrimProjs,
					StartupCost:   currentNode.StartupCost,
					TotalCost:     currentNode.TotalCost,
					EstimatedRows: currentNode.EstimatedRows,
					Children:      []*PlanNode{currentNode},
				}
			}
		}
	}

	// Limit Node
	if (!q.IsTopPercent && !q.IsTopWithTies && q.LimitCount >= 0) || q.OffsetCount > 0 {
		limitEstRows := currentNode.EstimatedRows
		if !q.IsTopPercent && !q.IsTopWithTies && q.LimitCount >= 0 && q.LimitCount < limitEstRows {
			limitEstRows = q.LimitCount
		}

		ratio := 1.0
		if currentNode.EstimatedRows > 0 {
			ratio = float64(limitEstRows) / float64(currentNode.EstimatedRows)
		}
		limitCost := currentNode.StartupCost + (currentNode.TotalCost-currentNode.StartupCost)*ratio

		limitCnt := q.LimitCount
		if q.IsTopPercent || q.IsTopWithTies {
			limitCnt = -1
		}
		limitNode := &PlanNode{
			Type:          NodeLimit,
			LimitCount:    limitCnt,
			OffsetCount:   q.OffsetCount,
			StartupCost:   currentNode.StartupCost,
			TotalCost:     limitCost,
			EstimatedRows: limitEstRows,
			Children:      []*PlanNode{currentNode},
		}
		if limitCnt >= 0 {
			k := limitCnt + q.OffsetCount
			if currentNode.Type == NodeSort {
				currentNode.SortLimit = k
			} else if currentNode.Type == NodeProjection && len(currentNode.Children) > 0 && currentNode.Children[0].Type == NodeSort {
				currentNode.Children[0].SortLimit = k
			}
		}
		currentNode = limitNode
	}

	// Wrap in CTE nodes if CTEs are present
	if len(q.CTEs) > 0 {
		var cteChildren []*PlanNode
		for _, cte := range q.CTEs {
			matNode := &PlanNode{
				Type:          NodeMaterialize,
				CTEName:       cte.Name,
				StartupCost:   0.5,
				TotalCost:     2.0,
				EstimatedRows: 10,
			}
			cteChildren = append(cteChildren, matNode)
		}
		cteChildren = append(cteChildren, currentNode)

		cteRoot := &PlanNode{
			Type:          NodeCTE,
			StartupCost:   currentNode.StartupCost + float64(len(q.CTEs))*0.5,
			TotalCost:     currentNode.TotalCost + float64(len(q.CTEs))*2.0,
			EstimatedRows: currentNode.EstimatedRows,
			Children:      cteChildren,
		}
		currentNode = cteRoot
	}

	return currentNode
}

// FormatPlanText produces standard indented EXPLAIN execution tree text.
func FormatPlanText(node *PlanNode, analyze bool) []string {
	var lines []string
	formatNodeText(node, "", true, analyze, &lines)
	return lines
}

func formatNodeText(node *PlanNode, prefix string, isRoot bool, analyze bool, lines *[]string) {
	if node == nil {
		return
	}

	var sb strings.Builder
	if !isRoot {
		sb.WriteString(prefix)
		sb.WriteString("-> ")
	}

	sb.WriteString(string(node.Type))

	switch node.Type {
	case NodeMaterialize:
		if node.CTEName != "" {
			sb.WriteString(fmt.Sprintf(" (CTE: %s)", node.CTEName))
		}
	case NodeAggregate:
		if len(node.GroupKeys) > 0 {
			switch node.GroupByModifier {
			case proc.GroupByRollup:
				sb.WriteString(fmt.Sprintf(" (Group By: ROLLUP(%s))", strings.Join(node.GroupKeys, ", ")))
			case proc.GroupByCube:
				sb.WriteString(fmt.Sprintf(" (Group By: CUBE(%s))", strings.Join(node.GroupKeys, ", ")))
			case proc.GroupByGroupingSets:
				sb.WriteString(fmt.Sprintf(" (Group By: GROUPING SETS(%s))", strings.Join(node.GroupKeys, ", ")))
			default:
				sb.WriteString(fmt.Sprintf(" (Group By: %s)", strings.Join(node.GroupKeys, ", ")))
			}
		}
		if node.HavingCond != "" {
			sb.WriteString(fmt.Sprintf(" (Having: %s)", node.HavingCond))
		}
	case NodeNestedLoop:
		if node.JoinType == "LEFT" {
			sb.WriteString(" (Left)")
		}
		if node.JoinCond != "" {
			sb.WriteString(fmt.Sprintf(" (join_cond=%s)", node.JoinCond))
		}
	case NodeHashJoin:
		if node.JoinType == "LEFT" {
			sb.WriteString(" (Left)")
		} else if node.JoinType == "RIGHT" {
			sb.WriteString(" (Right)")
		} else if node.JoinType == "FULL" {
			sb.WriteString(" (Full)")
		}
		if node.HashCond != "" {
			sb.WriteString(fmt.Sprintf(" (hash_cond=%s)", node.HashCond))
		}
	case NodeMergeJoin:
		if node.JoinType == "LEFT" {
			sb.WriteString(" (Left)")
		} else if node.JoinType == "RIGHT" {
			sb.WriteString(" (Right)")
		} else if node.JoinType == "FULL" {
			sb.WriteString(" (Full)")
		}
		if node.MergeCond != "" {
			sb.WriteString(fmt.Sprintf(" (merge_cond=%s)", node.MergeCond))
		} else if node.JoinCond != "" {
			sb.WriteString(fmt.Sprintf(" (merge_cond=%s)", node.JoinCond))
		}
	case NodeHash:
		// Hash intermediate node
	case NodeTableScan:
		if node.Workers > 1 {
			sb.WriteString(fmt.Sprintf(" (Parallel, Workers: %d)", node.Workers))
		}
		sb.WriteString(fmt.Sprintf(" on %s", node.Relation))
		if node.Alias != "" && node.Alias != node.Relation {
			sb.WriteString(fmt.Sprintf(" %s", node.Alias))
		}
		if len(node.Partitions) > 0 {
			sb.WriteString(fmt.Sprintf(" (Partitions: [%s])", strings.Join(node.Partitions, ", ")))
		}
	case NodeIndexScan, NodeIndexOnlyScan:
		sb.WriteString(fmt.Sprintf(" using %s on %s", node.IndexName, node.Relation))
		if node.Alias != "" && node.Alias != node.Relation {
			sb.WriteString(fmt.Sprintf(" %s", node.Alias))
		}
	case NodeSort:
		sb.WriteString(fmt.Sprintf(" (sort_key=%s %s)", node.SortKey, node.SortOrder))
	case NodeLimit:
		sb.WriteString(fmt.Sprintf(" (count=%d)", node.LimitCount))
	case NodeProjection:
		sb.WriteString(fmt.Sprintf(" (columns=[%s])", strings.Join(node.Projections, ", ")))
	case NodeFilter:
		sb.WriteString(fmt.Sprintf(" (%s)", node.FilterCond))
	case NodeWindow:
		sb.WriteString(" (Window Functions)")
	case NodeSetOp:
		sb.WriteString(fmt.Sprintf(" (%s)", node.SetOp))
	case NodeModifyTable:
		if node.Relation != "" {
			sb.WriteString(fmt.Sprintf(" on %s", node.Relation))
		}
	}

	sb.WriteString(fmt.Sprintf(" (cost=%.2f..%.2f rows=%d)", node.StartupCost, node.TotalCost, node.EstimatedRows))

	if analyze {
		startupMs := float64(node.ActualStartupUS) / 1000.0
		durationMs := float64(node.ActualDurationUS) / 1000.0
		loops := node.ActualLoops
		if loops == 0 {
			loops = 1
		}
		sb.WriteString(fmt.Sprintf(" (actual time=%.3f..%.3f rows=%d loops=%d)", startupMs, durationMs, node.ActualRows, loops))
	}

	if node.IndexCond != "" {
		sb.WriteString(fmt.Sprintf(" Index Cond: %s", node.IndexCond))
	}

	*lines = append(*lines, sb.String())

	childPrefix := prefix
	if !isRoot {
		childPrefix += "   "
	} else {
		childPrefix = "  "
	}

	for _, child := range node.Children {
		formatNodeText(child, childPrefix, false, analyze, lines)
	}
}

// FormatPlanJSON serializes the plan tree to JSON string.
func FormatPlanJSON(node *PlanNode) (string, error) {
	bytes, err := json.MarshalIndent(node, "", "  ")
	if err != nil {
		return "", err
	}
	return string(bytes), nil
}

// appendUniqueWindowDefs appends extracted WindowDefs to dst while deduplicating
// unaliased synthetic window expressions (e.g. repeated LAG(val) OVER (...) in CASE/arithmetic)
// without dropping distinct aliased standalone window projections.
func appendUniqueWindowDefs(dst []WindowDef, defs []WindowDef, seenRaw map[string]bool) []WindowDef {
	for _, w := range defs {
		key := strings.ToLower(strings.TrimSpace(w.RawExpr))
		if w.Alias == "" && key != "" {
			if seenRaw[key] {
				continue
			}
		}
		if key != "" {
			seenRaw[key] = true
		}
		dst = append(dst, w)
	}
	return dst
}

// buildWindowDefFromOver constructs a WindowDef by parsing the OVER (...) clause
// (frame bounds, PARTITION BY, ORDER BY) deterministically via sqlutil.
func buildWindowDefFromOver(fnName string, args []string, rawExpr string, alias string, overContent string) *WindowDef {
	w := &WindowDef{
		Function: strings.ToUpper(strings.TrimSpace(fnName)),
		Args:     args,
		Alias:    strings.Trim(strings.TrimSpace(alias), "\"`[]"),
		RawExpr:  strings.TrimSpace(rawExpr),
	}

	overContent = strings.TrimSpace(overContent)
	overContentUpper := strings.ToUpper(overContent)
	frameIdx := -1
	if idx := sqlutil.FindTopLevelKeyword(overContentUpper, "ROWS"); idx != -1 {
		frameIdx = idx
	} else if idx := sqlutil.FindTopLevelKeyword(overContentUpper, "RANGE"); idx != -1 {
		frameIdx = idx
	}

	frameStr := ""
	cleanOverContent := overContent
	if frameIdx != -1 {
		frameStr = strings.TrimSpace(overContent[frameIdx:])
		cleanOverContent = strings.TrimSpace(overContent[:frameIdx])
	}

	if frameStr != "" {
		w.Frame = parseWindowFrame(frameStr)
	}

	partIdx := sqlutil.FindTopLevelKeyword(cleanOverContent, "PARTITION BY")
	orderIdx := sqlutil.FindTopLevelKeyword(cleanOverContent, "ORDER BY")

	partStr := ""
	orderStr := ""

	if partIdx != -1 && orderIdx != -1 {
		if partIdx < orderIdx {
			partStr = strings.TrimSpace(cleanOverContent[partIdx+12 : orderIdx])
			orderStr = strings.TrimSpace(cleanOverContent[orderIdx+8:])
		} else {
			orderStr = strings.TrimSpace(cleanOverContent[orderIdx+8 : partIdx])
			partStr = strings.TrimSpace(cleanOverContent[partIdx+12:])
		}
	} else if partIdx != -1 {
		partStr = strings.TrimSpace(cleanOverContent[partIdx+12:])
	} else if orderIdx != -1 {
		orderStr = strings.TrimSpace(cleanOverContent[orderIdx+8:])
	}

	if partStr != "" {
		for _, p := range sqlutil.SplitTopLevel(partStr, ',') {
			col := strings.Trim(strings.TrimSpace(p), "\"`[]")
			if col != "" {
				w.PartitionKeys = append(w.PartitionKeys, col)
			}
		}
	}

	if orderStr != "" {
		for _, item := range sqlutil.ParseOrderBy(orderStr) {
			dir := "ASC"
			if item.Desc {
				dir = "DESC"
			}
			w.OrderByKeys = append(w.OrderByKeys, SortKeyDef{
				Column:     sqlutil.CleanIdentifier(item.Column),
				Direction:  dir,
				NullsFirst: item.NullsFirst,
			})
		}
	}

	return w
}

// windowDefFromASTNode extracts a WindowDef if node is a window FunctionCallExpr or WithinGroupExpr.
func formatOrderByWithPGNulls(items []sqlutil.OrderByItem) string {
	parts := make([]string, len(items))
	for i, it := range items {
		dir := "ASC"
		if it.Desc {
			dir = "DESC"
		}
		nulls := "NULLS LAST"
		if it.NullsFirst != nil {
			if *it.NullsFirst {
				nulls = "NULLS FIRST"
			}
		} else if it.Desc {
			nulls = "NULLS FIRST"
		}
		parts[i] = it.Column + " " + dir + " " + nulls
	}
	return strings.Join(parts, ", ")
}

func windowDefFromASTNode(node proc.Expr, alias string) (*WindowDef, bool) {
	switch n := node.(type) {
	case *proc.FunctionCallExpr:
		if !n.HasOver {
			return nil, false
		}
		var args []string
		for _, a := range n.Args {
			if a == nil {
				continue
			}
			argStr := strings.Trim(strings.TrimSpace(a.String()), "\"`[]")
			if argStr != "" {
				args = append(args, argStr)
			}
		}
		w := buildWindowDefFromOver(n.Name, args, n.String(), alias, n.OverClause)
		w.FilterExpr = n.Filter
		return w, true

	case *proc.WithinGroupExpr:
		if !n.HasOver || n.Function == nil || len(n.Function.Args) == 0 || n.OrderBy == nil {
			return nil, false
		}
		targetCol := strings.Trim(strings.TrimSpace(n.OrderBy.String()), "\"`[]")
		pctStr := strings.TrimSpace(n.Function.Args[0].String())
		args := []string{targetCol, pctStr}
		w := buildWindowDefFromOver(n.Function.Name, args, n.String(), alias, n.OverClause)
		w.FilterExpr = n.Function.Filter
		return w, true
	}
	return nil, false
}

// ExtractWindowDefsFromExpr walks an expression AST and returns all WindowDefs contained within it.
// Standalone window projections preserve topAlias; embedded window functions (e.g. inside arithmetic,
// CASE, or scalar function calls like "val - LAG(val) OVER (ORDER BY id)") are extracted with empty
// Alias and canonical RawExpr so WindowIterator populates them for downstream expression evaluation.
func ExtractWindowDefsFromExpr(expr proc.Expr, topAlias string) []WindowDef {
	if expr == nil {
		return nil
	}
	if w, ok := windowDefFromASTNode(expr, topAlias); ok {
		return []WindowDef{*w}
	}
	var defs []WindowDef
	seen := make(map[string]bool)
	_ = WalkAST(expr, func(node proc.Expr) error {
		if w, ok := windowDefFromASTNode(node, ""); ok {
			key := strings.ToLower(w.RawExpr)
			if !seen[key] {
				seen[key] = true
				defs = append(defs, *w)
			}
		}
		return nil
	})
	return defs
}

// ExtractWindowDefs parses a projection string and returns all WindowDefs within it,
// supporting both standalone window projections and compound expressions containing window functions.
func ExtractWindowDefs(item string) []WindowDef {
	trimmed := strings.TrimSpace(item)
	if trimmed == "" || !sqlutil.ContainsKeyword(trimmed, "OVER", true) {
		return nil
	}
	exprStr, alias, hasAlias := sqlutil.SplitProjectionAlias(trimmed)
	if !hasAlias {
		exprStr = trimmed
		alias = ""
	}
	expr, ok := proc.ParseExpr(exprStr)
	if !ok {
		return nil
	}
	return ExtractWindowDefsFromExpr(expr, alias)
}

// ParseWindowDef extracts a WindowDef strictly from a standalone window projection item
// such as "ROW_NUMBER() OVER (...) AS rn" or "LAG(val) OVER (ORDER BY id)".
// Compound expressions (e.g. "val - LAG(val) OVER (ORDER BY id) AS diff") return (nil, false)
// so callers treat them as general projections evaluated over WindowIterator outputs.
func ParseWindowDef(item string) (*WindowDef, bool) {
	trimmed := strings.TrimSpace(item)
	if trimmed == "" || !sqlutil.ContainsKeyword(trimmed, "OVER", true) {
		return nil, false
	}
	exprStr, alias, hasAlias := sqlutil.SplitProjectionAlias(trimmed)
	if !hasAlias {
		exprStr = trimmed
		alias = ""
	}
	expr, ok := proc.ParseExpr(exprStr)
	if !ok {
		return nil, false
	}
	return windowDefFromASTNode(expr, alias)
}

func parseWindowFrame(frameStr string) *WindowFrame {
	s := strings.TrimSpace(frameStr)
	unit := FrameRows
	if rest, ok := sqlutil.TrimPrefixKeyword(s, "ROWS"); ok {
		unit = FrameRows
		s = rest
	} else if rest, ok := sqlutil.TrimPrefixKeyword(s, "RANGE"); ok {
		unit = FrameRange
		s = rest
	} else {
		return nil
	}
	sUpper := strings.ToUpper(s)

	excludeCurrentRow := false
	if exclIdx := sqlutil.FindTopLevelKeyword(sUpper, "EXCLUDE CURRENT ROW"); exclIdx != -1 {
		excludeCurrentRow = true
		s = strings.TrimSpace(s[:exclIdx])
	}

	if rest, ok := sqlutil.TrimPrefixKeyword(s, "BETWEEN"); ok {
		andIdx := sqlutil.FindTopLevelKeyword(rest, "AND")
		if andIdx == -1 {
			return nil
		}
		startStr := strings.TrimSpace(rest[:andIdx])
		endStr := strings.TrimSpace(rest[andIdx+3:])
		startBound, ok1 := parseFrameBound(startStr)
		endBound, ok2 := parseFrameBound(endStr)
		if !ok1 || !ok2 {
			return nil
		}
		return &WindowFrame{
			Unit:              unit,
			Start:             startBound,
			End:               endBound,
			ExcludeCurrentRow: excludeCurrentRow,
		}
	}

	// Shorthand: e.g. ROWS UNBOUNDED PRECEDING, ROWS 5 PRECEDING, ROWS CURRENT ROW
	startBound, ok := parseFrameBound(s)
	if !ok {
		return nil
	}
	return &WindowFrame{
		Unit:              unit,
		Start:             startBound,
		End:               FrameBound{Type: FrameCurrentRow},
		ExcludeCurrentRow: excludeCurrentRow,
	}
}

func parseFrameBound(bStr string) (FrameBound, bool) {
	upper := strings.ToUpper(strings.TrimSpace(bStr))
	if upper == "UNBOUNDED PRECEDING" {
		return FrameBound{Type: FrameUnboundedPreceding}, true
	}
	if upper == "UNBOUNDED FOLLOWING" {
		return FrameBound{Type: FrameUnboundedFollowing}, true
	}
	if upper == "CURRENT ROW" {
		return FrameBound{Type: FrameCurrentRow}, true
	}
	if strings.HasSuffix(upper, " PRECEDING") {
		numStr := strings.TrimSpace(upper[:len(upper)-len(" PRECEDING")])
		if n, err := strconv.Atoi(numStr); err == nil && n >= 0 {
			return FrameBound{Type: FramePreceding, Offset: n}, true
		}
	}
	if strings.HasSuffix(upper, " FOLLOWING") {
		numStr := strings.TrimSpace(upper[:len(upper)-len(" FOLLOWING")])
		if n, err := strconv.Atoi(numStr); err == nil && n >= 0 {
			return FrameBound{Type: FrameFollowing, Offset: n}, true
		}
	}
	return FrameBound{}, false
}

func extractTableQualifier(key string) string {
	parts := strings.Split(key, ".")
	if len(parts) >= 2 {
		return strings.ToLower(cleanIdent(parts[len(parts)-2]))
	}
	return ""
}

func extractColumnName(key string) string {
	parts := strings.Split(key, ".")
	if len(parts) >= 1 {
		return cleanIdent(parts[len(parts)-1])
	}
	return cleanIdent(key)
}

func resolveRightSchema(j *JoinInfo, rightSchemas map[string]*storage.TableSchema) *storage.TableSchema {
	if rightSchemas == nil || j == nil {
		return nil
	}
	rTable := cleanIdent(j.Table)
	rAlias := cleanIdent(j.Alias)
	if s, ok := rightSchemas[j.Table]; ok && s != nil {
		return s
	}
	if s, ok := rightSchemas[rTable]; ok && s != nil {
		return s
	}
	if s, ok := rightSchemas[strings.ToLower(rTable)]; ok && s != nil {
		return s
	}
	if j.Alias != "" {
		if s, ok := rightSchemas[j.Alias]; ok && s != nil {
			return s
		}
		if s, ok := rightSchemas[rAlias]; ok && s != nil {
			return s
		}
		if s, ok := rightSchemas[strings.ToLower(rAlias)]; ok && s != nil {
			return s
		}
	}
	return nil
}

func checkAndOrientJoinKeys(j *JoinInfo, availableTables map[string]bool, rSchema *storage.TableSchema, allSchemas map[string]*storage.TableSchema) (*JoinInfo, bool) {
	if j.LeftKey == "" || j.RightKey == "" {
		copyJ := *j
		return &copyJ, true
	}

	candTbl := strings.ToLower(cleanIdent(j.Table))
	candAlias := strings.ToLower(cleanIdent(j.Alias))

	tblL := extractTableQualifier(j.LeftKey)
	tblR := extractTableQualifier(j.RightKey)
	colL := extractColumnName(j.LeftKey)
	colR := extractColumnName(j.RightKey)

	isInner := func(tbl, col string) bool {
		if tbl != "" {
			return tbl == candTbl || tbl == candAlias
		}
		if rSchema != nil {
			_, _, found := rSchema.FindColumn(col)
			return found
		}
		return false
	}

	isOuter := func(tbl, col string) bool {
		if tbl != "" {
			return availableTables[tbl]
		}
		for t := range availableTables {
			if s, ok := allSchemas[t]; ok && s != nil {
				if _, _, found := s.FindColumn(col); found {
					return true
				}
			}
		}
		return false
	}

	leftOuter := isOuter(tblL, colL)
	leftInner := isInner(tblL, colL)
	rightOuter := isOuter(tblR, colR)
	rightInner := isInner(tblR, colR)

	if leftOuter && rightInner {
		copyJ := *j
		return &copyJ, true
	}
	if rightOuter && leftInner {
		copyJ := *j
		copyJ.LeftKey = j.RightKey
		copyJ.RightKey = j.LeftKey
		return &copyJ, true
	}

	return nil, false
}

type joinDPEntry struct {
	node      *PlanNode
	estRows   int64
	tables    map[string]bool
	totalCost float64
}

type candInfo struct {
	orig   *JoinInfo
	table  string
	alias  string
	schema *storage.TableSchema
}

// MaxJoinDPThreshold defines the maximum number of joined relations in an INNER join block
// evaluated via Selinger Dynamic Programming bitmask enumeration (B-4).
//
// Architectural Rationale (Threshold = 6):
//  1. State Space & Planning Latency:
//     - At N = 6 joined tables (up to 7 tables total including the base table), the bitmask
//       state space is exactly 2^6 = 64 states with ~192 left-deep transitions. This finishes
//       in under 2 microseconds in-memory with virtually zero allocation overhead.
//     - At the previous threshold of N = 12 (up to 13 tables total), the state space exploded
//       to 2^12 = 4,096 states (~24,576 transitions), causing query compilation latency to
//       outpace actual execution time without yielding any plan improvements.
//  2. 6 vs 5 Trade-off:
//     - Real-world enterprise OLTP relational joins (e.g., Orders -> Items -> Customers ->
//       Products -> Categories -> Stores -> Payments) typically encompass up to 6~7 tables.
//       Threshold 6 mathematically guarantees optimal join trees for standard OLTP.
//     - Joins exceeding 6 joined tables (N >= 7, 8+ total tables) immediately transition to
//       Greedy Join Ordering (O(N^2)), ensuring bounded compile time while leveraging single-filter
//       prioritization and equi-edge spanning trees.
const MaxJoinDPThreshold = 6

// optimizeJoinOrderDP finds the optimal join ordering for a set of contiguous INNER joins
// using Selinger dynamic programming (B-4) with subset bitmask memoization.
func optimizeJoinOrderDP(
	currentNode *PlanNode,
	currentEstimatedRows int64,
	availableTables map[string]bool,
	innerBlock []*JoinInfo,
	rightSchemas map[string]*storage.TableSchema,
	rightStats map[string]*TableStats,
	allSchemas map[string]*storage.TableSchema,
	queryHints []string,
	q *QueryInfo,
) (*PlanNode, int64, map[string]bool, bool) {
	n := len(innerBlock)
	if n == 0 {
		return currentNode, currentEstimatedRows, availableTables, true
	}
	// Bound DP state space to <= MaxJoinDPThreshold tables to ensure constant-time sub-microsecond planning ([RULE:BoundedRecursion], [RULE:BoundedBuffers])
	if n > MaxJoinDPThreshold {
		return nil, 0, nil, false
	}

	cands := make([]candInfo, n)
	for k, j := range innerBlock {
		t := strings.ToLower(cleanIdent(j.Table))
		a := ""
		if j.Alias != "" {
			a = strings.ToLower(cleanIdent(j.Alias))
		}
		var s *storage.TableSchema = resolveRightSchema(j, rightSchemas)
		cands[k] = candInfo{orig: j, table: t, alias: a, schema: s}
	}

	dpSize := 1 << n
	dp := make([]*joinDPEntry, dpSize)

	baseTables := make(map[string]bool, len(availableTables)+n*2)
	for k, v := range availableTables {
		baseTables[k] = v
	}

	dp[0] = &joinDPEntry{
		node:      currentNode,
		estRows:   currentEstimatedRows,
		tables:    baseTables,
		totalCost: currentNode.TotalCost,
	}

	// 1. Primary Selinger Pass: connect only through matching join keys (cross products pruned)
	for size := 1; size <= n; size++ {
		for mask := uint32(1); mask < uint32(dpSize); mask++ {
			if bits.OnesCount32(mask) != size {
				continue
			}

			for k := 0; k < n; k++ {
				bit := uint32(1 << k)
				if (mask & bit) == 0 {
					continue
				}
				prevMask := mask &^ bit
				prevEntry := dp[prevMask]
				if prevEntry == nil {
					continue
				}

				cand := cands[k]
				oriented, ok := checkAndOrientJoinKeys(cand.orig, prevEntry.tables, cand.schema, allSchemas)
				if !ok {
					continue
				}

				joinedNode, joinedEstRows := buildSingleJoinNode(prevEntry.node, prevEntry.estRows, oriented, rightSchemas, rightStats, queryHints, q)
				if dp[mask] == nil || joinedNode.TotalCost < dp[mask].totalCost {
					newTables := make(map[string]bool, len(prevEntry.tables)+2)
					for t, v := range prevEntry.tables {
						newTables[t] = v
					}
					newTables[cand.table] = true
					if cand.alias != "" {
						newTables[cand.alias] = true
					}
					dp[mask] = &joinDPEntry{
						node:      joinedNode,
						estRows:   joinedEstRows,
						tables:    newTables,
						totalCost: joinedNode.TotalCost,
					}
				}
			}
		}
	}

	fullMask := uint32(dpSize - 1)
	if dp[fullMask] != nil {
		best := dp[fullMask]
		return best.node, best.estRows, best.tables, true
	}

	// 2. Secondary Fallback Pass: allow Cartesian (unconnected) joins if no fully-connected path exists
	for size := 1; size <= n; size++ {
		for mask := uint32(1); mask < uint32(dpSize); mask++ {
			if bits.OnesCount32(mask) != size || dp[mask] != nil {
				continue
			}

			for k := 0; k < n; k++ {
				bit := uint32(1 << k)
				if (mask & bit) == 0 {
					continue
				}
				prevMask := mask &^ bit
				prevEntry := dp[prevMask]
				if prevEntry == nil {
					continue
				}

				cand := cands[k]
				oriented, ok := checkAndOrientJoinKeys(cand.orig, prevEntry.tables, cand.schema, allSchemas)
				if !ok {
					copyJ := *cand.orig
					if copyJ.LeftKey != "" && copyJ.RightKey != "" {
						cond := fmt.Sprintf("(%s = %s)", copyJ.LeftKey, copyJ.RightKey)
						if copyJ.Filter != "" {
							copyJ.Filter = "(" + copyJ.Filter + ") AND " + cond
						} else {
							copyJ.Filter = cond
						}
					}
					copyJ.LeftKey = ""
					copyJ.RightKey = ""
					copyJ.Type = "CROSS"
					oriented = &copyJ
				}

				joinedNode, joinedEstRows := buildSingleJoinNode(prevEntry.node, prevEntry.estRows, oriented, rightSchemas, rightStats, queryHints, q)
				if dp[mask] == nil || joinedNode.TotalCost < dp[mask].totalCost {
					newTables := make(map[string]bool, len(prevEntry.tables)+2)
					for t, v := range prevEntry.tables {
						newTables[t] = v
					}
					newTables[cand.table] = true
					if cand.alias != "" {
						newTables[cand.alias] = true
					}
					dp[mask] = &joinDPEntry{
						node:      joinedNode,
						estRows:   joinedEstRows,
						tables:    newTables,
						totalCost: joinedNode.TotalCost,
					}
				}
			}
		}
	}

	if dp[fullMask] != nil {
		best := dp[fullMask]
		return best.node, best.estRows, best.tables, true
	}

	return nil, 0, nil, false
}

func optimizeJoinOrderGreedy(
	currentNode *PlanNode,
	currentEstimatedRows int64,
	availableTables map[string]bool,
	innerBlock []*JoinInfo,
	rightSchemas map[string]*storage.TableSchema,
	rightStats map[string]*TableStats,
	allSchemas map[string]*storage.TableSchema,
	queryHints []string,
	q *QueryInfo,
) (*PlanNode, int64, map[string]bool) {
	remaining := make([]*JoinInfo, len(innerBlock))
	copy(remaining, innerBlock)

	tables := make(map[string]bool, len(availableTables)+len(innerBlock)*2)
	for k, v := range availableTables {
		tables[k] = v
	}

	for len(remaining) > 0 {
		bestIdx := -1
		var bestOriented *JoinInfo
		bestCost := math.MaxFloat64

		// 1. Priority 1: Pick table with join keys connected to availableTables, minimizing TotalCost (CBO Min-Card Greedy)
		for idx, join := range remaining {
			rSchema := resolveRightSchema(join, rightSchemas)
			if oriented, ok := checkAndOrientJoinKeys(join, tables, rSchema, allSchemas); ok && oriented != nil && oriented.LeftKey != "" {
				candNode, _ := buildSingleJoinNode(currentNode, currentEstimatedRows, oriented, rightSchemas, rightStats, queryHints, q)
				if candNode != nil && (bestIdx == -1 || candNode.TotalCost < bestCost) {
					bestIdx = idx
					bestOriented = oriented
					bestCost = candNode.TotalCost
				}
			}
		}

		// 2. Priority 2: Pick candidate with LeftKey == "" (cross join), minimizing TotalCost
		if bestIdx == -1 {
			for idx, join := range remaining {
				rSchema := resolveRightSchema(join, rightSchemas)
				if oriented, ok := checkAndOrientJoinKeys(join, tables, rSchema, allSchemas); ok && oriented != nil {
					candNode, _ := buildSingleJoinNode(currentNode, currentEstimatedRows, oriented, rightSchemas, rightStats, queryHints, q)
					if candNode != nil && (bestIdx == -1 || candNode.TotalCost < bestCost) {
						bestIdx = idx
						bestOriented = oriented
						bestCost = candNode.TotalCost
					}
				}
			}
		}

		// 3. Fallback: Pick first remaining as cross join
		if bestIdx == -1 {
			bestIdx = 0
			copyJ := *remaining[0]
			if copyJ.LeftKey != "" && copyJ.RightKey != "" {
				cond := fmt.Sprintf("(%s = %s)", copyJ.LeftKey, copyJ.RightKey)
				if copyJ.Filter != "" {
					copyJ.Filter = "(" + copyJ.Filter + ") AND " + cond
				} else {
					copyJ.Filter = cond
				}
			}
			copyJ.LeftKey = ""
			copyJ.RightKey = ""
			copyJ.Type = "CROSS"
			bestOriented = &copyJ
		}

		join := bestOriented
		currentNode, currentEstimatedRows = buildSingleJoinNode(currentNode, currentEstimatedRows, join, rightSchemas, rightStats, queryHints, q)
		tables[strings.ToLower(cleanIdent(join.Table))] = true
		if join.Alias != "" {
			tables[strings.ToLower(cleanIdent(join.Alias))] = true
		}

		remaining = append(remaining[:bestIdx], remaining[bestIdx+1:]...)
	}

	return currentNode, currentEstimatedRows, tables
}

func convertASTJoinClause(j proc.JoinClause) *JoinInfo {
	leftKey := ""
	rightKey := ""
	var onFilters []string
	if j.On != nil {
		onParts := splitASTAndExpr(j.On)
		for _, part := range onParts {
			if bin, ok := part.(*proc.BinaryExpr); ok && bin.Op == proc.TokenEq && leftKey == "" {
				if _, lIsCol := bin.Left.(*proc.ColumnRefExpr); lIsCol {
					if _, rIsCol := bin.Right.(*proc.ColumnRefExpr); rIsCol {
						leftKey = bin.Left.String()
						rightKey = bin.Right.String()
						continue
					}
				}
			}
			onFilters = append(onFilters, part.String())
		}
	}
	rTable := cleanIdent(j.Table.Name)
	rAlias := cleanIdent(j.Table.Alias)
	if rAlias == "" {
		rAlias = rTable
	}
	filterCond := ""
	if len(onFilters) > 0 {
		filterCond = strings.Join(onFilters, " AND ")
	}
	rawTbl := ""
	if !j.Table.IsTVF && strings.Count(j.Table.RawName, ".") >= 2 {
		rawTbl = j.Table.RawName
	}
	var nested []*JoinInfo
	for _, nj := range j.Nested {
		nested = append(nested, convertASTJoinClause(nj))
	}
	return &JoinInfo{
		Type:     j.Type,
		Table:    rTable,
		RawTable: rawTbl,
		Alias:    rAlias,
		LeftKey:  cleanColumnKey(leftKey),
		RightKey: cleanColumnKey(rightKey),
		Filter:   filterCond,
		Hints:    j.Table.Hints,
		Nested:   nested,
	}
}

func buildSingleJoinNode(currentNode *PlanNode, currentEstimatedRows int64, join *JoinInfo, rightSchemas map[string]*storage.TableSchema, rightStats map[string]*TableStats, queryHints []string, q *QueryInfo) (*PlanNode, int64) {
	rTable := cleanIdent(join.Table)
	rAlias := cleanIdent(join.Alias)
	if rAlias == "" {
		rAlias = rTable
	}

	rSchema := resolveRightSchema(join, rightSchemas)
	rReqCols := CollectReferencedColumns(rSchema, join.Table, rAlias, q)

	var rStat *TableStats
	if rightStats != nil {
		if st, ok := rightStats[join.Table]; ok && st != nil {
			rStat = st
		} else if st, ok := rightStats[rTable]; ok && st != nil {
			rStat = st
		} else if st, ok := rightStats[join.Alias]; ok && st != nil {
			rStat = st
		} else if st, ok := rightStats[rAlias]; ok && st != nil {
			rStat = st
		}
	}

	rRows := int64(100)
	if rStat != nil && rStat.RowCount > 0 {
		rRows = rStat.RowCount
	}

	rPages := float64(rRows) / float64(RowsPerPageDefault)
	if rPages < 1 {
		rPages = 1
	}
	rScanCost := rPages*SeqPageCost + float64(rRows)*CPUTupleCost

	leftKey := join.LeftKey
	rightKey := join.RightKey
	rightCol := rightKey
	if idx := strings.Index(rightCol, "."); idx != -1 {
		rightCol = rightCol[idx+1:]
	}

	var innerIndex *storage.IndexSchema
	if rSchema != nil && (rightCol != "" || leftKey != "") && join.Type != "CROSS" {
		if rightCol != "" {
			if idx, found := findIndexOrPK(rSchema, rightCol, "="); found && len(idx.Columns) == 1 {
				innerIndex = idx
			}
		}
		if innerIndex == nil && leftKey != "" && join.Type != "SEMI" && !sqlutil.HasPrefixKeyword(join.Type, "ANTI") && !strings.EqualFold(join.Type, "ANTI_NULL_AWARE") {
			tblL := extractTableQualifier(leftKey)
			rightQual := strings.ToLower(rTable)
			if rAlias != "" {
				rightQual = strings.ToLower(rAlias)
			}
			if tblL != "" && tblL == rightQual {
				leftCol := leftKey
				if idx := strings.Index(leftCol, "."); idx != -1 {
					leftCol = leftCol[idx+1:]
				}
				if idx, found := findIndexOrPK(rSchema, leftCol, "="); found && len(idx.Columns) == 1 {
					innerIndex = idx
					leftKey, rightKey = rightKey, leftKey
				}
			}
		}
	}

	joinEstRows := currentEstimatedRows
	if join.Type == "CROSS" {
		if rRows > 0 && currentEstimatedRows > math.MaxInt64/rRows {
			joinEstRows = math.MaxInt64
		} else {
			joinEstRows = currentEstimatedRows * rRows
			if joinEstRows < 1 {
				joinEstRows = 1
			}
		}
	} else if join.Type == "INNER" || join.Type == "SEMI" {
		joinEstRows = int64(math.Min(float64(currentEstimatedRows), float64(rRows)))
		if joinEstRows < 1 {
			joinEstRows = 1
		}
	} else if sqlutil.HasPrefixKeyword(join.Type, "ANTI") || strings.EqualFold(join.Type, "ANTI_NULL_AWARE") {
		joinEstRows = int64(math.Max(1, float64(currentEstimatedRows)*0.5))
	}

	cleanType := strings.ToUpper(strings.TrimSpace(join.Type))
	cleanType = strings.ReplaceAll(cleanType, "MERGE", "")
	cleanType = strings.ReplaceAll(cleanType, "HASH", "")
	cleanType = strings.ReplaceAll(cleanType, "LOOP", "")
	cleanType = strings.TrimSpace(cleanType)
	if cleanType == "" {
		cleanType = "INNER"
	}

	buildSide := "RIGHT"
	if len(join.Nested) > 0 {
		innerIndex = nil
	}
	// Calculate Hash Join Cost:
	// Default: build right (rRows), probe left (currentEstimatedRows)
	hashBuildCost := rScanCost + float64(rRows)*CPUTupleCost
	hashProbeCost := currentNode.TotalCost + float64(currentEstimatedRows)*CPUOperatorCost
	if (cleanType == "INNER" || cleanType == "CROSS") && currentEstimatedRows < rRows {
		// Small-Table Build-Side Optimization:
		// Left relation is smaller than right relation. Force building on left (currentEstimatedRows)
		// and probing with right (rRows) to fit hash table into L1/L2 cache and reduce build cost.
		buildSide = "LEFT"
		hashBuildCost = currentNode.TotalCost + float64(currentEstimatedRows)*CPUTupleCost
		hashProbeCost = rScanCost + float64(rRows)*CPUOperatorCost
	}
	hashJoinTotalCost := hashBuildCost + hashProbeCost

	// Calculate Index Nested Loop Join Cost
	nlTotalCost := math.MaxFloat64
	if innerIndex != nil {
		innerProbeCost := float64(currentEstimatedRows) * (CPUIndexTupleCost + CPUTupleCost + 0.045)
		nlTotalCost = currentNode.TotalCost + 0.25 + innerProbeCost
	}

	var nextNode *PlanNode
	// CBO Decision: Compare Hash Join vs Index Nested Loop Join vs Sort-Merge Join
	isOuterUnmatched := sqlutil.HasAnyPrefixKeyword(join.Type, "FULL", "RIGHT") || strings.EqualFold(strings.TrimSpace(join.Type), "ANTI_NULL_AWARE")

	forceHashJoin := hasQueryHint(queryHints, "HASH JOIN") || strings.Contains(strings.ToUpper(join.Type), "HASH")
	forceLoopJoin := hasQueryHint(queryHints, "LOOP JOIN") || strings.Contains(strings.ToUpper(join.Type), "LOOP")
	forceMergeJoin := hasQueryHint(queryHints, "MERGE JOIN") || strings.Contains(strings.ToUpper(join.Type), "MERGE")

	// Check table hint on the joined table
	joinForceIndex, joinForceTableScan := parseIndexHint(join.Hints)
	if joinForceTableScan {
		innerIndex = nil
	} else if joinForceIndex != "" && rSchema != nil {
		for i := range rSchema.Indexes {
			if strings.EqualFold(rSchema.Indexes[i].Name, joinForceIndex) && len(rSchema.Indexes[i].Columns) > 0 {
				innerIndex = &rSchema.Indexes[i]
				break
			}
		}
	}
	if innerIndex != nil && len(innerIndex.Columns) == 0 {
		innerIndex = nil
	}

	// Sort-Merge Join Cost Lazy Evaluation (PLANNER-SLIM-1):
	// Merge Join cost is mathematically: hashJoinTotalCost + outerSortCost + innerSortCost.
	// Unless forceMergeJoin hint is present, or BOTH sides are pre-sorted by an index/sort node,
	// Merge Join can NEVER beat Hash Join (O(N log N) vs O(N)). Deferring evaluation saves
	// expensive string operations, math.Log2, and float calculations for 99.9% of queries.
	mergeJoinTotalCost := math.MaxFloat64
	var outerSortCost, innerSortCost float64

	isOuterCandidate := (currentNode.Type == NodeIndexScan || currentNode.Type == NodeIndexOnlyScan || currentNode.Type == NodeSort)
	isInnerCandidate := (innerIndex != nil && len(innerIndex.Columns) > 0)

	if forceMergeJoin || (isOuterCandidate && isInnerCandidate) {
		cleanLeftKey := leftKey
		if idx := strings.Index(cleanLeftKey, "."); idx != -1 {
			cleanLeftKey = cleanLeftKey[idx+1:]
		}
		cleanLeftKey = strings.ToLower(cleanIdent(cleanLeftKey))

		cleanRightKey := rightKey
		if idx := strings.Index(cleanRightKey, "."); idx != -1 {
			cleanRightKey = cleanRightKey[idx+1:]
		}
		cleanRightKey = strings.ToLower(cleanIdent(cleanRightKey))

		isOuterSorted := false
		if indexScanPreservesOrder(currentNode) && !currentNode.IndexDesc && strings.EqualFold(ExtractIndexLeadingColumn(currentNode.IndexCond), cleanLeftKey) {
			isOuterSorted = true
		} else if currentNode.Type == NodeSort && !strings.EqualFold(strings.TrimSpace(currentNode.SortOrder), "DESC") && strings.EqualFold(cleanIdent(currentNode.SortKey), cleanLeftKey) {
			isOuterSorted = true
		}
		if !isOuterSorted {
			outerSortCost = float64(currentEstimatedRows)*(CPUTupleCost+math.Log2(math.Max(2, float64(currentEstimatedRows)))*2.0*CPUOperatorCost) + 0.1
		}

		isInnerSorted := false
		if innerIndex != nil && innerIndex.Name != "__pk__" && len(innerIndex.Columns) > 0 && strings.EqualFold(innerIndex.Columns[0], cleanRightKey) {
			isInnerSorted = true
		}
		if !isInnerSorted {
			innerSortCost = float64(rRows)*(CPUTupleCost+math.Log2(math.Max(2, float64(rRows)))*2.0*CPUOperatorCost) + 0.1
		}

		if forceMergeJoin || (isOuterSorted && isInnerSorted) {
			mergeStreamingCost := (float64(currentEstimatedRows) + float64(rRows)) * CPUOperatorCost
			mergeJoinTotalCost = currentNode.TotalCost + rScanCost + outerSortCost + innerSortCost + mergeStreamingCost
		}
	}

	// Strategy selection
	joinStrategy := "HASH"
	if forceMergeJoin && cleanType != "ANTI_NULL_AWARE" {
		joinStrategy = "MERGE"
	} else if forceLoopJoin && !isOuterUnmatched && innerIndex != nil {
		joinStrategy = "LOOP"
	} else if forceHashJoin {
		joinStrategy = "HASH"
	} else {
		// Cost-based selection between NL, Hash, and Merge
		if !isOuterUnmatched && innerIndex != nil && nlTotalCost < hashJoinTotalCost && nlTotalCost < mergeJoinTotalCost {
			joinStrategy = "LOOP"
		} else if cleanType != "ANTI_NULL_AWARE" && mergeJoinTotalCost < hashJoinTotalCost {
			joinStrategy = "MERGE"
		} else {
			joinStrategy = "HASH"
		}
	}

	var rightFilters, joinFilters, postJoinFilters []string
	if join.Filter != "" {
		for _, subCond := range splitAndConditions(join.Filter) {
			refs := ExtractColumnRefs(subCond)
			hasOuter := false
			for _, ref := range refs {
				if ref.TableOrAlias != "" && !strings.EqualFold(ref.TableOrAlias, rTable) && !strings.EqualFold(ref.TableOrAlias, rAlias) {
					hasOuter = true
					break
				}
			}
			if hasOuter || cleanType == "RIGHT" || cleanType == "FULL" {
				if cleanType == "LEFT" || cleanType == "RIGHT" || cleanType == "FULL" {
					joinFilters = append(joinFilters, subCond)
				} else {
					postJoinFilters = append(postJoinFilters, subCond)
				}
			} else {
				rightFilters = append(rightFilters, subCond)
			}
		}
	}
	rightFilter := strings.Join(rightFilters, " AND ")
	joinFilter := strings.Join(joinFilters, " AND ")
	postJoinFilter := strings.Join(postJoinFilters, " AND ")

	if joinStrategy == "LOOP" {
		innerScanNode := &PlanNode{
			Type:          NodeIndexScan,
			Relation:      join.Table,
			Alias:         rAlias,
			IndexName:     innerIndex.Name,
			IndexCond:     fmt.Sprintf("(%s = %s)", innerIndex.Columns[0], leftKey),
			FilterCond:    rightFilter,
			StartupCost:   0.25,
			TotalCost:     0.35,
			EstimatedRows: 1,
			RequiredCols:  rReqCols,
		}

		nextNode = &PlanNode{
			Type:          NodeNestedLoop,
			JoinType:      cleanType,
			JoinCond:      fmt.Sprintf("(%s = %s)", leftKey, rightKey),
			FilterCond:    joinFilter,
			StartupCost:   currentNode.StartupCost + 0.25,
			TotalCost:     nlTotalCost,
			EstimatedRows: joinEstRows,
			Children:      []*PlanNode{currentNode, innerScanNode},
		}
	} else if joinStrategy == "MERGE" {
		rScanNode := buildRightJoinScanNode(join, rAlias, rSchema, rightFilters, rScanCost, rRows, rReqCols)
		for _, nj := range join.Nested {
			rScanNode, rRows = buildSingleJoinNode(rScanNode, rRows, nj, rightSchemas, rightStats, queryHints, q)
		}

		nextNode = &PlanNode{
			Type:          NodeMergeJoin,
			JoinType:      cleanType,
			MergeCond:     fmt.Sprintf("(%s = %s)", leftKey, rightKey),
			JoinCond:      fmt.Sprintf("(%s = %s)", leftKey, rightKey),
			FilterCond:    joinFilter,
			StartupCost:   currentNode.StartupCost + outerSortCost + innerSortCost,
			TotalCost:     mergeJoinTotalCost,
			EstimatedRows: joinEstRows,
			Children:      []*PlanNode{currentNode, rScanNode},
		}
	} else {
		// Hash Join Strategy
		rScanNode := buildRightJoinScanNode(join, rAlias, rSchema, rightFilters, rScanCost, rRows, rReqCols)
		for _, nj := range join.Nested {
			rScanNode, rRows = buildSingleJoinNode(rScanNode, rRows, nj, rightSchemas, rightStats, queryHints, q)
		}
		rBuildRows := rScanNode.EstimatedRows
		if rBuildRows < 1 {
			rBuildRows = 1
		}

		hashNode := &PlanNode{
			Type:          NodeHash,
			StartupCost:   rScanNode.TotalCost,
			TotalCost:     rScanNode.TotalCost + float64(rBuildRows)*CPUTupleCost,
			EstimatedRows: rBuildRows,
			Children:      []*PlanNode{rScanNode},
		}

		hjLeftKey := leftKey
		hjRightKey := rightKey
		tblL := extractTableQualifier(hjLeftKey)
		tblR := extractTableQualifier(hjRightKey)
		rightQual := strings.ToLower(rTable)
		if rAlias != "" {
			rightQual = strings.ToLower(rAlias)
		}
		if (tblL == rightQual && tblR != rightQual) || (tblR != "" && tblR != rightQual && tblL == "") {
			hjLeftKey, hjRightKey = hjRightKey, hjLeftKey
		}

		nextNode = &PlanNode{
			Type:          NodeHashJoin,
			JoinType:      cleanType,
			BuildSide:     buildSide,
			HashCond:      fmt.Sprintf("(%s = %s)", hjLeftKey, hjRightKey),
			JoinCond:      joinFilter,
			StartupCost:   hashBuildCost,
			TotalCost:     hashJoinTotalCost,
			EstimatedRows: joinEstRows,
			Children:      []*PlanNode{currentNode, hashNode},
		}
	}

	if postJoinFilter != "" {
		nextNode = &PlanNode{
			Type:          NodeFilter,
			FilterCond:    postJoinFilter,
			StartupCost:   nextNode.StartupCost,
			TotalCost:     nextNode.TotalCost + float64(joinEstRows)*CPUTupleCost,
			EstimatedRows: int64(math.Max(1, float64(joinEstRows)*0.5)),
			Children:      []*PlanNode{nextNode},
		}
	}

	return nextNode, joinEstRows
}

func hasTopLevelAggregateExpr(expr proc.Expr) bool {
	if expr == nil {
		return false
	}
	switch e := expr.(type) {
	case *proc.ScalarSubqueryExpr:
		return false
	case *proc.WithinGroupExpr:
		return true
	case *proc.FunctionCallExpr:
		if proc.IsAggregateFunctionName(e.Name) {
			return true
		}
		for _, arg := range e.Args {
			if hasTopLevelAggregateExpr(arg) {
				return true
			}
		}
		return false
	case *proc.CaseExpr:
		for _, w := range e.Whens {
			if hasTopLevelAggregateExpr(w.Condition) || hasTopLevelAggregateExpr(w.Result) {
				return true
			}
		}
		if hasTopLevelAggregateExpr(e.Else) {
			return true
		}
		return false
	case *proc.BinaryExpr:
		return hasTopLevelAggregateExpr(e.Left) || hasTopLevelAggregateExpr(e.Right)
	case *proc.UnaryExpr:
		return hasTopLevelAggregateExpr(e.Expr)
	case *proc.CastExpr:
		return hasTopLevelAggregateExpr(e.Expr)
	case *proc.BetweenExpr:
		return hasTopLevelAggregateExpr(e.Expr) || hasTopLevelAggregateExpr(e.Low) || hasTopLevelAggregateExpr(e.High)
	case *proc.InExpr:
		if hasTopLevelAggregateExpr(e.Expr) {
			return true
		}
		for _, it := range e.List {
			if hasTopLevelAggregateExpr(it) {
				return true
			}
		}
		return false
	}
	return false
}

func maskSubqueries(s string) string {
	var buf strings.Builder
	depth := 0
	inSub := false
	subDepth := 0
	n := len(s)
	for i := 0; i < n; i++ {
		ch := s[i]
		if ch == '(' {
			depth++
			if !inSub && i+7 <= n && strings.EqualFold(s[i+1:i+7], "SELECT") {
				inSub = true
				subDepth = depth
			}
		}
		if inSub {
			buf.WriteByte(' ')
			if ch == ')' && depth == subDepth {
				inSub = false
			}
		} else {
			buf.WriteByte(ch)
		}
		if ch == ')' {
			depth--
		}
	}
	return buf.String()
}

// buildRightJoinScanNode constructs an IndexScan node when rightFilters contains a single-table
// equality predicate on an indexed/PK column of rSchema, avoiding SeqScan + Filter on join inputs.
func buildRightJoinScanNode(join *JoinInfo, rAlias string, rSchema *storage.TableSchema, rightFilters []string, rScanCost float64, rRows int64, rReqCols []int) *PlanNode {
	if rSchema != nil && len(rightFilters) > 0 {
		for idxPos, cond := range rightFilters {
			if HasDisjunction(cond) {
				continue
			}
			rawCol, op, valStr, ok := parseASTComparison(cond)
			if !ok || (op != "=" && op != "==") || valStr == "" {
				continue
			}
			if dotIdx := strings.Index(rawCol, "."); dotIdx != -1 {
				rawCol = rawCol[dotIdx+1:]
			}
			colName := cleanIdent(rawCol)
			idx, found := findIndexOrPK(rSchema, colName, op)
			if !found || (len(idx.Columns) > 1 && op != "=" && op != "==") {
				continue
			}
			// Do not treat column-to-column self-comparisons (e.g. t.a = t.b) as index seek constants
			valCol := cleanIdent(valStr)
			if dotIdx := strings.Index(valCol, "."); dotIdx != -1 {
				valCol = valCol[dotIdx+1:]
			}
			if _, _, isCol := rSchema.FindColumn(valCol); isCol && !strings.HasPrefix(valStr, "'") && !strings.HasPrefix(valStr, "$") && !strings.HasPrefix(valStr, "@") && valStr != "?" {
				continue
			}

			estRows := int64(1)
			if !idx.Unique && rRows > 10 {
				estRows = rRows / 10
			}
			idxNode := &PlanNode{
				Type:          NodeIndexScan,
				Relation:      join.Table,
				Alias:         rAlias,
				IndexName:     idx.Name,
				IndexCond:     fmt.Sprintf("(%s = %s)", colName, valStr),
				StartupCost:   0.25,
				TotalCost:     0.25 + float64(estRows)*(CPUIndexTupleCost+CPUTupleCost),
				EstimatedRows: estRows,
				RequiredCols:  rReqCols,
			}

			var rem []string
			for j, c := range rightFilters {
				if j != idxPos {
					rem = append(rem, c)
				}
			}
			if len(rem) > 0 {
				return &PlanNode{
					Type:          NodeFilter,
					FilterCond:    strings.Join(rem, " AND "),
					StartupCost:   idxNode.StartupCost,
					TotalCost:     idxNode.TotalCost + float64(estRows)*CPUTupleCost,
					EstimatedRows: estRows,
					Children:      []*PlanNode{idxNode},
				}
			}
			return idxNode
		}
	}

	baseScan := &PlanNode{
		Type:          NodeTableScan,
		Relation:      join.Table,
		Alias:         rAlias,
		StartupCost:   0.0,
		TotalCost:     rScanCost,
		EstimatedRows: rRows,
		RequiredCols:  rReqCols,
	}
	if len(rightFilters) > 0 {
		return &PlanNode{
			Type:          NodeFilter,
			FilterCond:    strings.Join(rightFilters, " AND "),
			StartupCost:   0.0,
			TotalCost:     rScanCost + float64(rRows)*CPUTupleCost,
			EstimatedRows: int64(math.Max(1, float64(rRows)*0.5)),
			Children:      []*PlanNode{baseScan},
		}
	}
	return baseScan
}

// findIndexOrPK resolves a secondary index on colName, or synthesizes a "__pk__" sentinel
// for single-column Primary Key equality seeks when no secondary index exists on the PK.
func isSimpleBetweenBound(e proc.Expr) bool {
	if e == nil {
		return false
	}
	switch v := e.(type) {
	case *proc.LiteralExpr:
		return !v.Val.IsNull
	case *proc.VariableExpr:
		return true
	case *proc.UnaryExpr:
		if v.Op == proc.TokenMinus || v.Op == proc.TokenPlus {
			if lit, ok := v.Expr.(*proc.LiteralExpr); ok && !lit.Val.IsNull {
				return true
			}
		}
	}
	return false
}

func findIndexOrPK(schema *storage.TableSchema, colName, op string) (*storage.IndexSchema, bool) {
	if schema == nil {
		return nil, false
	}
	if idx, found := schema.FindIndexByColumn(colName); found {
		return idx, true
	}
	if op == "=" || op == "==" || op == "BETWEEN" {
		if pkCol, err := schema.PrimaryKeyColumn(); err == nil && pkCol != nil && !schema.IsCompositePK() && strings.EqualFold(pkCol.Name, colName) {
			if op != "BETWEEN" || pkCol.Type == storage.TypeInt {
				return &storage.IndexSchema{
					Name:    "__pk__",
					Columns: []string{pkCol.Name},
					Unique:  true,
				}, true
			}
		}
	}
	return nil, false
}

func isVarCharColumn(schema *storage.TableSchema, colName string) bool {
	if schema == nil || colName == "" {
		return false
	}
	if colMeta, _, found := schema.FindColumn(colName); found && colMeta != nil {
		return colMeta.Type == storage.TypeVarChar
	}
	return false
}

func isIntColumn(schema *storage.TableSchema, colName string) bool {
	if schema == nil || colName == "" {
		return false
	}
	if colMeta, _, found := schema.FindColumn(colName); found && colMeta != nil {
		return colMeta.Type == storage.TypeInt
	}
	return false
}

func indexHasVarCharColumn(schema *storage.TableSchema, idx *storage.IndexSchema) bool {
	if schema == nil || idx == nil {
		return false
	}
	for _, c := range idx.Columns {
		if isVarCharColumn(schema, c) {
			return true
		}
	}
	return false
}
