package grammar

import (
	"fmt"
	"math/rand"
	"strings"
)

// NoRECPair contains two mathematically equivalent queries:
// 1. Optimized query: uses regular WHERE predicate which CBO optimizer optimizes.
// 2. Unoptimized reference query: evaluates predicate inside projection CASE expression on unoptimized table scan.
type NoRECPair struct {
	Table            TableSchema
	OptimizedSQL     string
	UnoptimizedSQL   string
	Predicate        string
}

// GenerateNoRECPair generates a NoREC query pair for differential testing.
func GenerateNoRECPair(rng *rand.Rand, table TableSchema, maxDepth int) NoRECPair {
	predicate := GeneratePredicate(rng, table, 0, maxDepth)

	// Optimized query: COUNT(*) with WHERE predicate
	optSQL := fmt.Sprintf("SELECT COUNT(*) AS total FROM %s WHERE %s;", table.Name, predicate)

	// Unoptimized reference query: SUM(CASE WHEN predicate THEN 1 ELSE 0 END) without WHERE
	unoptSQL := fmt.Sprintf("SELECT COALESCE(SUM(CASE WHEN %s THEN 1 ELSE 0 END), 0) AS total FROM %s;", predicate, table.Name)

	return NoRECPair{
		Table:          table,
		OptimizedSQL:   optSQL,
		UnoptimizedSQL: unoptSQL,
		Predicate:      predicate,
	}
}

// TLPPair contains queries partitioned under SQL-92 Ternary Logic (3VL):
// Invariant: COUNT(Total) = COUNT(WHERE phi) + COUNT(WHERE NOT (phi)) + COUNT(WHERE (phi) IS NULL)
type TLPPair struct {
	Table        TableSchema
	OriginalSQL  string
	TrueSQL      string
	FalseSQL     string
	NullSQL      string
	Predicate    string
}

// GenerateTLPPair generates a TLP query set according to Ternary Logic Partitioning.
func GenerateTLPPair(rng *rand.Rand, table TableSchema, maxDepth int) TLPPair {
	predicate := GeneratePredicate(rng, table, 0, maxDepth)

	origSQL := fmt.Sprintf("SELECT COUNT(*) AS total FROM %s;", table.Name)
	trueSQL := fmt.Sprintf("SELECT COUNT(*) AS total FROM %s WHERE (%s);", table.Name, predicate)
	falseSQL := fmt.Sprintf("SELECT COUNT(*) AS total FROM %s WHERE NOT (%s);", table.Name, predicate)
	nullSQL := fmt.Sprintf("SELECT COUNT(*) AS total FROM %s WHERE (%s) IS NULL;", table.Name, predicate)

	return TLPPair{
		Table:       table,
		OriginalSQL: origSQL,
		TrueSQL:     trueSQL,
		FalseSQL:    falseSQL,
		NullSQL:     nullSQL,
		Predicate:   predicate,
	}
}

// PQSPair contains a synthesized query guaranteed to match a known pivot row ID.
// Invariant: SELECT * FROM T WHERE phi MUST return at least the pivot row.
type PQSPair struct {
	Table        TableSchema
	PivotID      int64
	Predicate    string
	QuerySQL     string
}

// GeneratePQSPair generates a Pivoted Query Synthesis pair where the predicate is guaranteed
// to evaluate to TRUE for pivotID.
func GeneratePQSPair(rng *rand.Rand, table TableSchema, pivotID int64) PQSPair {
	// Synthesize a conjunction: (id = pivotID OR (id = pivotID AND (true_expr)))
	pk := table.PKColumn()
	cols := table.NonPKColumns()

	var pred string
	if len(cols) > 0 && rng.Float64() < 0.7 {
		col := cols[rng.Intn(len(cols))]
		// Construct an equality or NULL check that guarantees inclusion of pivotID:
		// (pk = pivotID AND (col IS NULL OR col IS NOT NULL))
		pred = fmt.Sprintf("(%s = %d AND (%s IS NULL OR %s IS NOT NULL))", pk.Name, pivotID, col.Name, col.Name)
	} else {
		pred = fmt.Sprintf("(%s = %d)", pk.Name, pivotID)
	}

	querySQL := fmt.Sprintf("SELECT %s FROM %s WHERE %s;", pk.Name, table.Name, pred)

	return PQSPair{
		Table:     table,
		PivotID:   pivotID,
		Predicate: pred,
		QuerySQL:  querySQL,
	}
}

// SelectQuery contains a generated SELECT query with projected columns and optional ORDER BY.
type SelectQuery struct {
	Table       TableSchema
	SQL         string
	Projections []string
	Predicate   string
}

// GenerateSelectQuery generates a SELECT query for cross-engine differential testing.
func GenerateSelectQuery(rng *rand.Rand, table TableSchema, maxDepth int) SelectQuery {
	numProj := rng.Intn(len(table.Columns)) + 1
	var projs []string
	for i := 0; i < numProj; i++ {
		projs = append(projs, GenerateScalarExpr(rng, table, 0, 1))
	}

	predicate := GeneratePredicate(rng, table, 0, maxDepth)
	pk := table.PKColumn()

	sql := fmt.Sprintf("SELECT %s FROM %s WHERE %s ORDER BY %s;",
		strings.Join(projs, ", "), table.Name, predicate, pk.Name)

	return SelectQuery{
		Table:       table,
		SQL:         sql,
		Projections: projs,
		Predicate:   predicate,
	}
}

// GenerateJoinQuery generates a multi-table JOIN query (INNER, LEFT, RIGHT).
func GenerateJoinQuery(rng *rand.Rand, multi MultiTableSchema, maxDepth int) SelectQuery {
	joinTypes := []string{"INNER JOIN", "LEFT JOIN", "RIGHT JOIN"}
	jt := joinTypes[rng.Intn(len(joinTypes))]

	p := multi.Primary
	s := multi.Secondary

	pCol := p.Columns[rng.Intn(len(p.Columns))].Name
	sCol := s.Columns[rng.Intn(len(s.Columns))].Name

	projs := []string{
		fmt.Sprintf("p.id AS p_id"),
		fmt.Sprintf("p.%s AS p_%s", pCol, pCol),
		fmt.Sprintf("s.id AS s_id"),
		fmt.Sprintf("s.%s AS s_%s", sCol, sCol),
	}

	joinCond := fmt.Sprintf("p.id = s.%s", multi.JoinColSecondary)

	var whereClause string
	if rng.Float64() < 0.6 {
		whereClause = fmt.Sprintf(" WHERE p.id >= %d", rng.Intn(5)+1)
	}

	sql := fmt.Sprintf("SELECT %s FROM %s p %s %s s ON %s%s ORDER BY p.id, s.id;",
		strings.Join(projs, ", "), p.Name, jt, s.Name, joinCond, whereClause)

	return SelectQuery{
		Table:       p,
		SQL:         sql,
		Projections: []string{"p_id", fmt.Sprintf("p_%s", pCol), "s_id", fmt.Sprintf("s_%s", sCol)},
		Predicate:   whereClause,
	}
}

// GenerateAggregateQuery generates a GROUP BY ... HAVING aggregation query.
func GenerateAggregateQuery(rng *rand.Rand, table TableSchema) SelectQuery {
	grpCol := table.Columns[1].Name
	numCol := table.PKColumn().Name

	for _, c := range table.Columns {
		if isNumericType(c.Type) && !c.IsPK {
			numCol = c.Name
			break
		}
	}

	projs := []string{grpCol, "total_cnt", "sum_val"}
	sql := fmt.Sprintf("SELECT %s, COUNT(*) AS total_cnt, COALESCE(SUM(%s), 0) AS sum_val FROM %s GROUP BY %s HAVING COUNT(*) >= 1 ORDER BY %s, total_cnt, sum_val;",
		grpCol, numCol, table.Name, grpCol, grpCol)

	return SelectQuery{
		Table:       table,
		SQL:         sql,
		Projections: projs,
		Predicate:   "HAVING COUNT(*) >= 1",
	}
}

// GenerateSubquery generates an IN or EXISTS subquery across a multi-table topology.
func GenerateSubquery(rng *rand.Rand, multi MultiTableSchema) SelectQuery {
	p := multi.Primary
	s := multi.Secondary

	choice := rng.Intn(3)
	var sql string
	var projs []string

	pCol := p.Columns[rng.Intn(len(p.Columns))].Name
	projs = []string{"id", pCol}

	switch choice {
	case 0: // IN subquery
		sql = fmt.Sprintf("SELECT id, %s FROM %s WHERE id IN (SELECT %s FROM %s WHERE %s IS NOT NULL) ORDER BY id;",
			pCol, p.Name, multi.JoinColSecondary, s.Name, multi.JoinColSecondary)
	case 1: // EXISTS subquery
		sql = fmt.Sprintf("SELECT id, %s FROM %s WHERE EXISTS (SELECT 1 FROM %s WHERE %s.%s = %s.id) ORDER BY id;",
			pCol, p.Name, s.Name, s.Name, multi.JoinColSecondary, p.Name)
	default: // NOT EXISTS subquery
		sql = fmt.Sprintf("SELECT id, %s FROM %s WHERE NOT EXISTS (SELECT 1 FROM %s WHERE %s.%s = %s.id) ORDER BY id;",
			pCol, p.Name, s.Name, s.Name, multi.JoinColSecondary, p.Name)
	}

	return SelectQuery{
		Table:       p,
		SQL:         sql,
		Projections: projs,
	}
}

// AlgebraicDualityPair contains two algebraically equivalent queries across a multi-table topology (e.g. IN vs EXISTS).
type AlgebraicDualityPair struct {
	Table       TableSchema
	QueryA      string // IN subquery
	QueryB      string // EXISTS subquery
	Projections []string
}

// GenerateAlgebraicDualityPair generates a pair of queries that are mathematically guaranteed to be equivalent.
func GenerateAlgebraicDualityPair(rng *rand.Rand, multi MultiTableSchema) AlgebraicDualityPair {
	p := multi.Primary
	s := multi.Secondary

	pCol := p.Columns[rng.Intn(len(p.Columns))].Name
	projs := []string{"id", pCol}

	queryA := fmt.Sprintf("SELECT id, %s FROM %s WHERE id IN (SELECT %s FROM %s WHERE %s IS NOT NULL) ORDER BY id;",
		pCol, p.Name, multi.JoinColSecondary, s.Name, multi.JoinColSecondary)

	queryB := fmt.Sprintf("SELECT id, %s FROM %s WHERE EXISTS (SELECT 1 FROM %s WHERE %s.%s = %s.id) ORDER BY id;",
		pCol, p.Name, s.Name, s.Name, multi.JoinColSecondary, p.Name)

	return AlgebraicDualityPair{
		Table:       p,
		QueryA:      queryA,
		QueryB:      queryB,
		Projections: projs,
	}
}

// GenerateMutationDML generates a mutating DML statement, optionally enclosed in a transaction with ROLLBACK.
func GenerateMutationDML(rng *rand.Rand, table TableSchema) (dml string, isTx bool, isRollback bool) {
	pk := table.PKColumn()
	targetID := rng.Intn(10) + 1

	choice := rng.Intn(5)
	switch choice {
	case 0: // Direct UPDATE
		col := randomColumn(rng, table)
		if col.IsPK {
			col = table.Columns[1]
		}
		val := SampleValues(col.Type, rng, col.Nullable)
		dml = fmt.Sprintf("UPDATE %s SET %s = %s WHERE %s = %d;", table.Name, col.Name, val, pk.Name, targetID)
		return dml, false, false

	case 1: // Direct DELETE
		dml = fmt.Sprintf("DELETE FROM %s WHERE %s = %d;", table.Name, pk.Name, targetID)
		return dml, false, false

	case 2: // Direct INSERT
		newID := rng.Intn(1000) + 100
		var vals []string
		for _, col := range table.Columns {
			if col.IsPK {
				vals = append(vals, fmt.Sprintf("%d", newID))
			} else {
				vals = append(vals, SampleValues(col.Type, rng, col.Nullable))
			}
		}
		dml = fmt.Sprintf("INSERT INTO %s VALUES (%s);", table.Name, strings.Join(vals, ", "))
		return dml, false, false

	case 3: // Transaction with ROLLBACK (Verifies Zero-Phantom Invariant)
		col := table.Columns[1]
		val := SampleValues(col.Type, rng, col.Nullable)
		dml = fmt.Sprintf("BEGIN TRANSACTION; UPDATE %s SET %s = %s WHERE %s = %d; ROLLBACK;",
			table.Name, col.Name, val, pk.Name, targetID)
		return dml, true, true

	default: // Transaction with COMMIT
		col := table.Columns[1]
		val := SampleValues(col.Type, rng, col.Nullable)
		dml = fmt.Sprintf("BEGIN TRANSACTION; UPDATE %s SET %s = %s WHERE %s = %d; COMMIT;",
			table.Name, col.Name, val, pk.Name, targetID)
		return dml, true, false
	}
}

// GenerateSchemaEvolutionDDL generates an online ALTER TABLE statement (ADD COLUMN or DROP tail COLUMN).
func GenerateSchemaEvolutionDDL(rng *rand.Rand, table TableSchema) (ddl string, updated TableSchema, ok bool) {
	if len(table.Columns) < 6 && (len(table.Columns) <= 2 || rng.Float64() < 0.65) {
		// ADD COLUMN
		newColIdx := len(table.Columns)
		newColName := fmt.Sprintf("c_evo_%d", newColIdx)
		t := AllSQLTypes[rng.Intn(len(AllSQLTypes))]
		defVal := SampleValues(t, rng, false)
		ddl = fmt.Sprintf("ALTER TABLE %s ADD %s %s DEFAULT %s;", table.Name, newColName, t, defVal)
		updated = table
		updated.Columns = append(append([]ColumnDef{}, table.Columns...), ColumnDef{
			Name:     newColName,
			Type:     t,
			IsPK:     false,
			Nullable: true,
		})
		return ddl, updated, true
	} else if len(table.Columns) > 2 {
		// DROP tail COLUMN (Instant tail DDL per Invariant 13)
		tailCol := table.Columns[len(table.Columns)-1]
		ddl = fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s;", table.Name, tailCol.Name)
		updated = table
		updated.Columns = append([]ColumnDef{}, table.Columns[:len(table.Columns)-1]...)
		return ddl, updated, true
	}
	return "", table, false
}

// GenerateSavepointDMLSequence generates a transaction with a SAVEPOINT and partial ROLLBACK.
// Invariant: DML 1 + DML 4 committed, DML 2 & DML 3 undone.
func GenerateSavepointDMLSequence(rng *rand.Rand, table TableSchema) (txSQL string) {
	pk := table.PKColumn()
	targetID1 := rng.Intn(10) + 1
	targetID2 := rng.Intn(10) + 1
	targetID3 := rng.Intn(10) + 1
	newID := rng.Intn(1000) + 500

	col1 := table.Columns[1]
	val1 := SampleValues(col1.Type, rng, col1.Nullable)
	val2 := SampleValues(col1.Type, rng, col1.Nullable)

	var insertVals []string
	for _, col := range table.Columns {
		if col.IsPK {
			insertVals = append(insertVals, fmt.Sprintf("%d", newID))
		} else {
			insertVals = append(insertVals, SampleValues(col.Type, rng, col.Nullable))
		}
	}
	insSQL := fmt.Sprintf("INSERT INTO %s VALUES (%s);", table.Name, strings.Join(insertVals, ", "))

	txSQL = fmt.Sprintf("BEGIN TRANSACTION; UPDATE %s SET %s = %s WHERE %s = %d; SAVE TRANSACTION sp_fuzz; UPDATE %s SET %s = %s WHERE %s = %d; DELETE FROM %s WHERE %s = %d; ROLLBACK TRANSACTION sp_fuzz; %s COMMIT;",
		table.Name, col1.Name, val1, pk.Name, targetID1,
		table.Name, col1.Name, val2, pk.Name, targetID2,
		table.Name, pk.Name, targetID3,
		insSQL,
	)
	return txSQL
}

// GenerateAggregationDualityPair generates a pair of algebraically equivalent aggregation queries.
func GenerateAggregationDualityPair(rng *rand.Rand, table TableSchema) AlgebraicDualityPair {
	cols := table.NonPKColumns()
	var col ColumnDef
	if len(cols) > 0 {
		col = cols[rng.Intn(len(cols))]
	} else {
		col = table.Columns[0]
	}

	choice := rng.Intn(4)
	switch choice {
	case 0:
		// COUNT(DISTINCT col) vs Subquery COUNT(*)
		qA := fmt.Sprintf("SELECT COUNT(DISTINCT %s) AS cnt FROM %s;", col.Name, table.Name)
		qB := fmt.Sprintf("SELECT COUNT(*) AS cnt FROM (SELECT DISTINCT %s FROM %s WHERE %s IS NOT NULL) AS sub;", col.Name, table.Name, col.Name)
		return AlgebraicDualityPair{
			Table:       table,
			QueryA:      qA,
			QueryB:      qB,
			Projections: []string{"cnt"},
		}
	case 1:
		// COUNT(*) vs SUM(1)
		qA := fmt.Sprintf("SELECT COUNT(*) AS cnt FROM %s;", table.Name)
		qB := fmt.Sprintf("SELECT COALESCE(SUM(1), 0) AS cnt FROM %s;", table.Name)
		return AlgebraicDualityPair{
			Table:       table,
			QueryA:      qA,
			QueryB:      qB,
			Projections: []string{"cnt"},
		}
	case 2:
		// MIN(col) vs (SELECT TOP 1 col ORDER BY col ASC)
		var ordCol ColumnDef
		foundOrd := false
		for _, c := range table.Columns {
			if c.Type != TypeBit {
				ordCol = c
				foundOrd = true
				break
			}
		}
		if !foundOrd {
			ordCol = table.Columns[0] // fallback to id (TypeInt)
		}
		qA := fmt.Sprintf("SELECT COALESCE(MIN(%s), 0) AS val FROM %s WHERE %s IS NOT NULL;", ordCol.Name, table.Name, ordCol.Name)
		qB := fmt.Sprintf("SELECT COALESCE((SELECT TOP 1 %s FROM %s WHERE %s IS NOT NULL ORDER BY %s ASC), 0) AS val;", ordCol.Name, table.Name, ordCol.Name, ordCol.Name)
		return AlgebraicDualityPair{
			Table:       table,
			QueryA:      qA,
			QueryB:      qB,
			Projections: []string{"val"},
		}
	default:
		// Group By Count vs Correlated Subquery Count
		// Use non-string, non-bit column to avoid SQL trailing-space padding divergence between '=' and GROUP BY
		var grpCol ColumnDef
		foundGrp := false
		for _, c := range table.Columns {
			if c.Type != TypeVarChar && c.Type != TypeBit {
				grpCol = c
				foundGrp = true
				break
			}
		}
		if !foundGrp {
			grpCol = table.Columns[0] // fallback to id (TypeInt)
		}
		qA := fmt.Sprintf("SELECT %s, COUNT(*) AS cnt FROM %s WHERE %s IS NOT NULL GROUP BY %s ORDER BY %s;",
			grpCol.Name, table.Name, grpCol.Name, grpCol.Name, grpCol.Name)
		qB := fmt.Sprintf("SELECT %s, (SELECT COUNT(*) FROM %s t2 WHERE t2.%s = t1.%s) AS cnt FROM (SELECT DISTINCT %s FROM %s WHERE %s IS NOT NULL) t1 ORDER BY %s;",
			grpCol.Name, table.Name, grpCol.Name, grpCol.Name, grpCol.Name, table.Name, grpCol.Name, grpCol.Name)
		return AlgebraicDualityPair{
			Table:       table,
			QueryA:      qA,
			QueryB:      qB,
			Projections: []string{grpCol.Name, "cnt"},
		}
	}
}

// GenerateWindowFunctionDualityPair generates a pair of algebraically equivalent queries
// comparing window function aggregations with correlated subquery aggregations (Frontier Dimension 2).
func GenerateWindowFunctionDualityPair(rng *rand.Rand, table TableSchema) AlgebraicDualityPair {
	// Pick a partition column (preferably non-PK, non-bit, non-varchar, non-varchar-max)
	var grpCol ColumnDef
	foundGrp := false
	for _, c := range table.Columns {
		if c.Type != TypeBit && c.Type != TypeVarChar && c.Type != TypeVarCharMax && !c.IsPK {
			grpCol = c
			foundGrp = true
			break
		}
	}
	if !foundGrp {
		grpCol = table.Columns[0] // fallback to id
	}

	pk := table.PKColumn()

	choice := rng.Intn(2)
	switch choice {
	case 0:
		// COUNT(*) OVER (PARTITION BY grp) vs Relational Join Group-By Duality: R ⋈ (γ_{grp, COUNT(*)}(R))
		qA := fmt.Sprintf("SELECT t1.%s, t1.%s, COUNT(*) OVER (PARTITION BY t1.%s) AS win_cnt FROM %s t1 WHERE t1.%s IS NOT NULL ORDER BY t1.%s ASC;",
			pk.Name, grpCol.Name, grpCol.Name, table.Name, grpCol.Name, pk.Name)
		qB := fmt.Sprintf("SELECT t1.%s, t1.%s, agg.win_cnt FROM %s t1 JOIN (SELECT %s, COUNT(*) AS win_cnt FROM %s WHERE %s IS NOT NULL GROUP BY %s) agg ON agg.%s = t1.%s WHERE t1.%s IS NOT NULL ORDER BY t1.%s ASC;",
			pk.Name, grpCol.Name, table.Name, grpCol.Name, table.Name, grpCol.Name, grpCol.Name, grpCol.Name, grpCol.Name, grpCol.Name, pk.Name)
		return AlgebraicDualityPair{
			Table:       table,
			QueryA:      qA,
			QueryB:      qB,
			Projections: []string{pk.Name, grpCol.Name, "win_cnt"},
		}
	default:
		// SUM(col) OVER (PARTITION BY grp) vs Relational Join Group-By Duality: R ⋈ (γ_{grp, SUM(col)}(R))
		var numCol ColumnDef
		foundNum := false
		for _, c := range table.Columns {
			if (c.Type == TypeInt || c.Type == TypeSmallInt || c.Type == TypeTinyInt || c.Type == TypeBigInt || c.Type == TypeDecimal) && !c.IsPK {
				numCol = c
				foundNum = true
				break
			}
		}
		if !foundNum {
			numCol = pk // use pk as numeric sum target
		}

		qA := fmt.Sprintf("SELECT %s, %s, SUM(%s) OVER (PARTITION BY %s) AS win_sum FROM %s WHERE %s IS NOT NULL AND %s IS NOT NULL ORDER BY %s.%s ASC;",
			pk.Name, grpCol.Name, numCol.Name, grpCol.Name, table.Name, grpCol.Name, numCol.Name, table.Name, pk.Name)
		qB := fmt.Sprintf("SELECT t1.%s, t1.%s, agg.win_sum FROM %s t1 JOIN (SELECT %s, SUM(%s) AS win_sum FROM %s WHERE %s IS NOT NULL AND %s IS NOT NULL GROUP BY %s) agg ON agg.%s = t1.%s WHERE t1.%s IS NOT NULL AND t1.%s IS NOT NULL ORDER BY t1.%s ASC;",
			pk.Name, grpCol.Name, table.Name, grpCol.Name, numCol.Name, table.Name, grpCol.Name, numCol.Name, grpCol.Name, grpCol.Name, grpCol.Name, grpCol.Name, numCol.Name, pk.Name)
		return AlgebraicDualityPair{
			Table:       table,
			QueryA:      qA,
			QueryB:      qB,
			Projections: []string{pk.Name, grpCol.Name, "win_sum"},
		}
	}
}

// GenerateRecursiveCTEDualityPair generates an algebraic duality pair comparing
// a recursive CTE generator with closed-form arithmetic calculation (Frontier Dimension 3).
func GenerateRecursiveCTEDualityPair(rng *rand.Rand, table TableSchema) AlgebraicDualityPair {
	k := 3 + rng.Intn(13)
	if rng.Intn(2) == 0 {
		expectedSum := (k * (k + 1)) / 2
		qA := fmt.Sprintf("WITH cte AS (SELECT 1 AS n UNION ALL SELECT n + 1 FROM cte WHERE n < %d) SELECT COALESCE(SUM(n), 0) AS total FROM cte OPTION (MAXRECURSION 100);", k)
		qB := fmt.Sprintf("SELECT %d AS total;", expectedSum)
		return AlgebraicDualityPair{
			Table:       table,
			QueryA:      qA,
			QueryB:      qB,
			Projections: []string{"total"},
		}
	}
	qA := fmt.Sprintf("WITH cte AS (SELECT 1 AS n UNION ALL SELECT n + 1 FROM cte WHERE n < %d) SELECT COUNT(*) AS total FROM cte OPTION (MAXRECURSION 100);", k)
	qB := fmt.Sprintf("SELECT %d AS total;", k)
	return AlgebraicDualityPair{
		Table:       table,
		QueryA:      qA,
		QueryB:      qB,
		Projections: []string{"total"},
	}
}

// GenerateSlidingWindowDualityPair compares a running-total sliding window frame
// with an algebraically equivalent correlated subquery (Session 10 Dimension 4).
func GenerateSlidingWindowDualityPair(rng *rand.Rand, table TableSchema) AlgebraicDualityPair {
	pk := table.PKColumn()
	var numCol ColumnDef
	foundNum := false
	for _, c := range table.Columns {
		if (c.Type == TypeInt || c.Type == TypeSmallInt || c.Type == TypeTinyInt || c.Type == TypeBigInt) && !c.IsPK {
			numCol = c
			foundNum = true
			break
		}
	}
	if !foundNum {
		numCol = pk
	}

	qA := fmt.Sprintf("SELECT t1.%s, t1.%s, SUM(t1.%s) OVER (ORDER BY t1.%s ASC ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS running_total FROM %s t1 WHERE t1.%s IS NOT NULL ORDER BY t1.%s ASC;",
		pk.Name, numCol.Name, numCol.Name, pk.Name, table.Name, numCol.Name, pk.Name)
	qB := fmt.Sprintf("SELECT t1.%s, t1.%s, (SELECT COALESCE(SUM(t2.%s), 0) FROM %s t2 WHERE t2.%s <= t1.%s AND t2.%s IS NOT NULL) AS running_total FROM %s t1 WHERE t1.%s IS NOT NULL ORDER BY t1.%s ASC;",
		pk.Name, numCol.Name, numCol.Name, table.Name, pk.Name, pk.Name, numCol.Name, table.Name, numCol.Name, pk.Name)

	return AlgebraicDualityPair{
		Table:       table,
		QueryA:      qA,
		QueryB:      qB,
		Projections: []string{pk.Name, numCol.Name, "running_total"},
	}
}

// GenerateFibonacciCTEDualityPair compares a multi-column recursive CTE tracking
// Fibonacci state with a pre-calculated mathematical constant (Session 10 Dimension 2).
func GenerateFibonacciCTEDualityPair(rng *rand.Rand, table TableSchema) AlgebraicDualityPair {
	fibs := []int{1, 1, 2, 3, 5, 8, 13, 21, 34, 55, 89, 144}
	idx := rng.Intn(len(fibs)) // 0..11
	n := idx + 1               // 1..12
	expectedFib := fibs[idx]

	qA := fmt.Sprintf("WITH Fib AS (SELECT 1 AS n, 0 AS a, 1 AS b UNION ALL SELECT n + 1, b, a + b FROM Fib WHERE n < %d) SELECT b AS fib FROM Fib WHERE n = %d OPTION (MAXRECURSION 100);", n, n)
	qB := fmt.Sprintf("SELECT %d AS fib;", expectedFib)

	return AlgebraicDualityPair{
		Table:       table,
		QueryA:      qA,
		QueryB:      qB,
		Projections: []string{"fib"},
	}
}

// GenerateDeMorganDualityPair compares De Morgan's laws under 3VL logic (Session 11 Dimension 2).
func GenerateDeMorganDualityPair(rng *rand.Rand, table TableSchema) AlgebraicDualityPair {
	pk := table.PKColumn()
	pred1 := GeneratePredicate(rng, table, 0, 2)
	pred2 := GeneratePredicate(rng, table, 0, 2)

	var qA, qB string
	if rng.Intn(2) == 0 {
		// NOT (p1 AND p2) == (NOT p1) OR (NOT p2)
		qA = fmt.Sprintf("SELECT %s FROM %s WHERE NOT ((%s) AND (%s)) ORDER BY %s ASC;",
			pk.Name, table.Name, pred1, pred2, pk.Name)
		qB = fmt.Sprintf("SELECT %s FROM %s WHERE ((NOT (%s)) OR (NOT (%s))) ORDER BY %s ASC;",
			pk.Name, table.Name, pred1, pred2, pk.Name)
	} else {
		// NOT (p1 OR p2) == (NOT p1) AND (NOT p2)
		qA = fmt.Sprintf("SELECT %s FROM %s WHERE NOT ((%s) OR (%s)) ORDER BY %s ASC;",
			pk.Name, table.Name, pred1, pred2, pk.Name)
		qB = fmt.Sprintf("SELECT %s FROM %s WHERE ((NOT (%s)) AND (NOT (%s))) ORDER BY %s ASC;",
			pk.Name, table.Name, pred1, pred2, pk.Name)
	}

	return AlgebraicDualityPair{
		Table:       table,
		QueryA:      qA,
		QueryB:      qB,
		Projections: []string{pk.Name},
	}
}

// GenerateSetOpDualityPair compares Set Operations (UNION, EXCEPT, INTERSECT)
// with relational subquery formulations (Session 11 Dimension 1).
func GenerateSetOpDualityPair(rng *rand.Rand, multi MultiTableSchema) AlgebraicDualityPair {
	t1 := multi.Primary.Name
	t2 := multi.Secondary.Name

	choice := rng.Intn(3)
	switch choice {
	case 0:
		// EXCEPT vs NOT IN:
		qA := fmt.Sprintf("(SELECT id FROM %s WHERE id IS NOT NULL) EXCEPT (SELECT t1_id AS id FROM %s WHERE t1_id IS NOT NULL) ORDER BY id ASC;", t1, t2)
		qB := fmt.Sprintf("SELECT DISTINCT id FROM %s WHERE id IS NOT NULL AND id NOT IN (SELECT t1_id FROM %s WHERE t1_id IS NOT NULL) ORDER BY id ASC;", t1, t2)
		return AlgebraicDualityPair{
			Table:       multi.Primary,
			QueryA:      qA,
			QueryB:      qB,
			Projections: []string{"id"},
		}
	case 1:
		// INTERSECT vs IN:
		qA := fmt.Sprintf("(SELECT id FROM %s WHERE id IS NOT NULL) INTERSECT (SELECT t1_id AS id FROM %s WHERE t1_id IS NOT NULL) ORDER BY id ASC;", t1, t2)
		qB := fmt.Sprintf("SELECT DISTINCT id FROM %s WHERE id IS NOT NULL AND id IN (SELECT t1_id FROM %s WHERE t1_id IS NOT NULL) ORDER BY id ASC;", t1, t2)
		return AlgebraicDualityPair{
			Table:       multi.Primary,
			QueryA:      qA,
			QueryB:      qB,
			Projections: []string{"id"},
		}
	default:
		// UNION vs UNION ALL + DISTINCT:
		qA := fmt.Sprintf("(SELECT id FROM %s) UNION (SELECT id FROM %s) ORDER BY id ASC;", t1, t2)
		qB := fmt.Sprintf("SELECT DISTINCT id FROM (SELECT id FROM %s UNION ALL SELECT id FROM %s) AS u ORDER BY id ASC;", t1, t2)
		return AlgebraicDualityPair{
			Table:       multi.Primary,
			QueryA:      qA,
			QueryB:      qB,
			Projections: []string{"id"},
		}
	}
}

// GenerateNestedDerivedTopDualityPair compares 3-level nested bidirectional TOP with direct TOP (Session 11 Dimension 3).
func GenerateNestedDerivedTopDualityPair(rng *rand.Rand, table TableSchema) AlgebraicDualityPair {
	pk := table.PKColumn()
	limit := 3 + rng.Intn(4) // 3 to 6
	qA := fmt.Sprintf("SELECT %s FROM (SELECT TOP %d %s FROM (SELECT TOP %d %s FROM %s ORDER BY %s ASC) AS s1 ORDER BY %s DESC) AS s2 ORDER BY %s ASC;",
		pk.Name, limit, pk.Name, limit, pk.Name, table.Name, pk.Name, pk.Name, pk.Name)
	qB := fmt.Sprintf("SELECT TOP %d %s FROM %s ORDER BY %s ASC;",
		limit, pk.Name, table.Name, pk.Name)
	return AlgebraicDualityPair{
		Table:       table,
		QueryA:      qA,
		QueryB:      qB,
		Projections: []string{pk.Name},
	}
}

// GenerateSemiJoinDualityPair compares correlated semi-join (EXISTS) with equi-join DISTINCT (Session 11 Dimension 5).
func GenerateSemiJoinDualityPair(rng *rand.Rand, multi MultiTableSchema) AlgebraicDualityPair {
	t1 := multi.Primary.Name
	t2 := multi.Secondary.Name
	qA := fmt.Sprintf("SELECT t1.id FROM %s t1 WHERE EXISTS (SELECT 1 FROM %s t2 WHERE t2.t1_id = t1.id) ORDER BY t1.id ASC;", t1, t2)
	qB := fmt.Sprintf("SELECT DISTINCT t1.id FROM %s t1 INNER JOIN %s t2 ON t1.id = t2.t1_id ORDER BY t1.id ASC;", t1, t2)
	return AlgebraicDualityPair{
		Table:       multi.Primary,
		QueryA:      qA,
		QueryB:      qB,
		Projections: []string{"id"},
	}
}

// GenerateWindowRankDualityPair compares window ranking (RANK & DENSE_RANK) with correlated count subqueries (Session 12 Dimension 1).
func GenerateWindowRankDualityPair(rng *rand.Rand, table TableSchema) AlgebraicDualityPair {
	pk := table.PKColumn()
	colName := pk.Name
	if len(table.Columns) > 1 {
		colName = table.Columns[1].Name
	}

	var qA, qB string
	if rng.Intn(2) == 0 {
		// DENSE_RANK vs COUNT(DISTINCT ...)
		qA = fmt.Sprintf("SELECT %s, DENSE_RANK() OVER (ORDER BY %s ASC) AS rk FROM %s WHERE %s IS NOT NULL ORDER BY %s ASC;",
			pk.Name, colName, table.Name, colName, pk.Name)
		qB = fmt.Sprintf("SELECT t1.%s, (SELECT COUNT(DISTINCT t2.%s) FROM %s t2 WHERE t2.%s <= t1.%s AND t2.%s IS NOT NULL) AS rk FROM %s t1 WHERE t1.%s IS NOT NULL ORDER BY t1.%s ASC;",
			pk.Name, colName, table.Name, colName, colName, colName, table.Name, colName, pk.Name)
	} else {
		// RANK vs 1 + COUNT(*)
		qA = fmt.Sprintf("SELECT %s, RANK() OVER (ORDER BY %s ASC) AS rk FROM %s WHERE %s IS NOT NULL ORDER BY %s ASC;",
			pk.Name, colName, table.Name, colName, pk.Name)
		qB = fmt.Sprintf("SELECT t1.%s, 1 + (SELECT COUNT(*) FROM %s t2 WHERE t2.%s < t1.%s AND t2.%s IS NOT NULL) AS rk FROM %s t1 WHERE t1.%s IS NOT NULL ORDER BY t1.%s ASC;",
			pk.Name, table.Name, colName, colName, colName, table.Name, colName, pk.Name)
	}

	return AlgebraicDualityPair{
		Table:       table,
		QueryA:      qA,
		QueryB:      qB,
		Projections: []string{pk.Name, "rk"},
	}
}

// GenerateConditionalAggDualityPair compares conditional aggregation matrix transposition with correlated subqueries (Session 12 Dimension 3).
func GenerateConditionalAggDualityPair(rng *rand.Rand, table TableSchema) AlgebraicDualityPair {
	pk := table.PKColumn()
	valCol := pk.Name
	for _, c := range table.Columns[1:] {
		if c.Type == "INT" || c.Type == "BIGINT" || c.Type == "SMALLINT" || c.Type == "FLOAT" || c.Type == "DECIMAL" {
			valCol = c.Name
			break
		}
	}

	qA := fmt.Sprintf("SELECT %s, MAX(CASE WHEN %s %% 2 = 0 THEN %s ELSE NULL END) AS even_val, MAX(CASE WHEN %s %% 2 != 0 THEN %s ELSE NULL END) AS odd_val FROM %s GROUP BY %s ORDER BY %s ASC;",
		pk.Name, pk.Name, valCol, pk.Name, valCol, table.Name, pk.Name, pk.Name)
	qB := fmt.Sprintf("SELECT t1.%s, (SELECT MAX(t2.%s) FROM %s t2 WHERE t2.%s = t1.%s AND t2.%s %% 2 = 0) AS even_val, (SELECT MAX(t3.%s) FROM %s t3 WHERE t3.%s = t1.%s AND t3.%s %% 2 != 0) AS odd_val FROM (SELECT DISTINCT %s FROM %s) AS t1 ORDER BY t1.%s ASC;",
		pk.Name, valCol, table.Name, pk.Name, pk.Name, pk.Name, valCol, table.Name, pk.Name, pk.Name, pk.Name, pk.Name, table.Name, pk.Name)

	return AlgebraicDualityPair{
		Table:       table,
		QueryA:      qA,
		QueryB:      qB,
		Projections: []string{pk.Name, "even_val", "odd_val"},
	}
}

// GenerateCompositeSortDualityPair compares composite multi-column sorting with nested derived ordering (Session 12 Dimension 5).
func GenerateCompositeSortDualityPair(rng *rand.Rand, table TableSchema) AlgebraicDualityPair {
	pk := table.PKColumn()
	if len(table.Columns) >= 3 {
		c1 := table.Columns[1].Name
		c2 := table.Columns[2].Name
		qA := fmt.Sprintf("SELECT sub.%s, sub.%s, sub.%s FROM (SELECT %s, %s, %s FROM %s) AS sub ORDER BY sub.%s ASC, sub.%s DESC, sub.%s ASC;",
			pk.Name, c1, c2, pk.Name, c1, c2, table.Name, c1, c2, pk.Name)
		qB := fmt.Sprintf("SELECT %s, %s, %s FROM %s ORDER BY %s ASC, %s DESC, %s ASC;",
			pk.Name, c1, c2, table.Name, c1, c2, pk.Name)
		return AlgebraicDualityPair{
			Table:       table,
			QueryA:      qA,
			QueryB:      qB,
			Projections: []string{pk.Name, c1, c2},
		}
	} else if len(table.Columns) == 2 {
		c1 := table.Columns[1].Name
		qA := fmt.Sprintf("SELECT sub.%s, sub.%s FROM (SELECT %s, %s FROM %s) AS sub ORDER BY sub.%s ASC, sub.%s DESC;",
			pk.Name, c1, pk.Name, c1, table.Name, c1, pk.Name)
		qB := fmt.Sprintf("SELECT %s, %s FROM %s ORDER BY %s ASC, %s DESC;",
			pk.Name, c1, table.Name, c1, pk.Name)
		return AlgebraicDualityPair{
			Table:       table,
			QueryA:      qA,
			QueryB:      qB,
			Projections: []string{pk.Name, c1},
		}
	}

	qA := fmt.Sprintf("SELECT sub.%s FROM (SELECT %s FROM %s) AS sub ORDER BY sub.%s ASC;",
		pk.Name, pk.Name, table.Name, pk.Name)
	qB := fmt.Sprintf("SELECT %s FROM %s ORDER BY %s ASC;",
		pk.Name, table.Name, pk.Name)
	return AlgebraicDualityPair{
		Table:       table,
		QueryA:      qA,
		QueryB:      qB,
		Projections: []string{pk.Name},
	}
}

// GenerateAntiJoinDualityPair compares Left Outer Join with IS NULL against NOT EXISTS (Session 13 Dimension 1).
func GenerateAntiJoinDualityPair(rng *rand.Rand, multi MultiTableSchema) AlgebraicDualityPair {
	p := multi.Primary
	s := multi.Secondary
	pk := p.PKColumn()
	c1 := pk.Name
	if len(p.Columns) > 1 {
		c1 = p.Columns[1].Name
	}

	qA := fmt.Sprintf("SELECT t1.%s, t1.%s FROM %s t1 LEFT JOIN %s t2 ON t1.%s = t2.t1_id WHERE t2.id IS NULL ORDER BY t1.%s ASC;",
		pk.Name, c1, p.Name, s.Name, pk.Name, pk.Name)
	qB := fmt.Sprintf("SELECT t1.%s, t1.%s FROM %s t1 WHERE NOT EXISTS (SELECT 1 FROM %s t2 WHERE t2.t1_id = t1.%s) ORDER BY t1.%s ASC;",
		pk.Name, c1, p.Name, s.Name, pk.Name, pk.Name)

	return AlgebraicDualityPair{
		Table:       p,
		QueryA:      qA,
		QueryB:      qB,
		Projections: []string{pk.Name, c1},
	}
}

// GenerateCoalesceNullifDualityPair compares COALESCE and NULLIF against CASE WHEN expressions (Session 13 Dimension 2).
func GenerateCoalesceNullifDualityPair(rng *rand.Rand, table TableSchema) AlgebraicDualityPair {
	pk := table.PKColumn()
	c1 := pk.Name
	c2 := pk.Name
	if len(table.Columns) > 1 {
		c1 = table.Columns[1].Name
	}
	if len(table.Columns) > 2 {
		c2 = table.Columns[2].Name
	}

	qA := fmt.Sprintf("SELECT %s, COALESCE(%s, -999) AS c1_val, NULLIF(%s, 0) AS c2_val FROM %s ORDER BY %s ASC;",
		pk.Name, c1, c2, table.Name, pk.Name)
	qB := fmt.Sprintf("SELECT %s, CASE WHEN %s IS NOT NULL THEN %s ELSE -999 END AS c1_val, CASE WHEN %s = 0 THEN NULL ELSE %s END AS c2_val FROM %s ORDER BY %s ASC;",
		pk.Name, c1, c1, c2, c2, table.Name, pk.Name)

	return AlgebraicDualityPair{
		Table:       table,
		QueryA:      qA,
		QueryB:      qB,
		Projections: []string{pk.Name, "c1_val", "c2_val"},
	}
}

// GenerateWindowOffsetDualityPair compares window LAG / LEAD against correlated TOP 1 subqueries (Session 13 Dimension 3).
func GenerateWindowOffsetDualityPair(rng *rand.Rand, table TableSchema) AlgebraicDualityPair {
	pk := table.PKColumn()
	c1 := pk.Name
	if len(table.Columns) > 1 {
		c1 = table.Columns[1].Name
	}

	var qA, qB string
	if rng.Intn(2) == 0 {
		// LAG lookback
		qA = fmt.Sprintf("SELECT %s, %s, LAG(%s) OVER (ORDER BY %s ASC) AS offset_val FROM %s ORDER BY %s ASC;",
			pk.Name, c1, c1, pk.Name, table.Name, pk.Name)
		qB = fmt.Sprintf("SELECT t1.%s, t1.%s, (SELECT TOP 1 t2.%s FROM %s t2 WHERE t2.%s < t1.%s ORDER BY t2.%s DESC) AS offset_val FROM %s t1 ORDER BY t1.%s ASC;",
			pk.Name, c1, c1, table.Name, pk.Name, pk.Name, pk.Name, table.Name, pk.Name)
	} else {
		// LEAD lookahead
		qA = fmt.Sprintf("SELECT %s, %s, LEAD(%s) OVER (ORDER BY %s ASC) AS offset_val FROM %s ORDER BY %s ASC;",
			pk.Name, c1, c1, pk.Name, table.Name, pk.Name)
		qB = fmt.Sprintf("SELECT t1.%s, t1.%s, (SELECT TOP 1 t2.%s FROM %s t2 WHERE t2.%s > t1.%s ORDER BY t2.%s ASC) AS offset_val FROM %s t1 ORDER BY t1.%s ASC;",
			pk.Name, c1, c1, table.Name, pk.Name, pk.Name, pk.Name, table.Name, pk.Name)
	}

	return AlgebraicDualityPair{
		Table:       table,
		QueryA:      qA,
		QueryB:      qB,
		Projections: []string{pk.Name, c1, "offset_val"},
	}
}

// GenerateFullOuterJoinDualityPair compares FULL OUTER JOIN against Set UNION of LEFT and RIGHT OUTER JOIN (Session 13 Dimension 4).
func GenerateFullOuterJoinDualityPair(rng *rand.Rand, multi MultiTableSchema) AlgebraicDualityPair {
	p := multi.Primary
	s := multi.Secondary

	qA := fmt.Sprintf("SELECT t1.id AS id1, t2.id AS id2 FROM %s t1 FULL OUTER JOIN %s t2 ON t1.id = t2.t1_id ORDER BY id1 ASC, id2 ASC;",
		p.Name, s.Name)
	qB := fmt.Sprintf("SELECT * FROM (SELECT t1.id AS id1, t2.id AS id2 FROM %s t1 LEFT JOIN %s t2 ON t1.id = t2.t1_id UNION SELECT t1.id AS id1, t2.id AS id2 FROM %s t1 RIGHT JOIN %s t2 ON t1.id = t2.t1_id) u ORDER BY id1 ASC, id2 ASC;",
		p.Name, s.Name, p.Name, s.Name)

	return AlgebraicDualityPair{
		Table:       p,
		QueryA:      qA,
		QueryB:      qB,
		Projections: []string{"id1", "id2"},
	}
}

// GenerateCascadingSavepointSequence generates a 2-level cascading savepoint sequence with partial rollbacks (Session 13 Dimension 5).
func GenerateCascadingSavepointSequence(rng *rand.Rand, table TableSchema) (txSQL string) {
	pk := table.PKColumn()
	targetID1 := rng.Intn(10) + 1
	targetID2 := rng.Intn(10) + 1
	targetID3 := rng.Intn(10) + 1
	targetID4 := rng.Intn(10) + 1
	targetID5 := rng.Intn(10) + 1

	col1 := table.Columns[1]
	val1 := SampleValues(col1.Type, rng, col1.Nullable)
	val2 := SampleValues(col1.Type, rng, col1.Nullable)
	val3 := SampleValues(col1.Type, rng, col1.Nullable)
	val4 := SampleValues(col1.Type, rng, col1.Nullable)
	val5 := SampleValues(col1.Type, rng, col1.Nullable)

	txSQL = fmt.Sprintf("BEGIN TRANSACTION; UPDATE %s SET %s = %s WHERE %s = %d; SAVE TRANSACTION sp_lvl1; UPDATE %s SET %s = %s WHERE %s = %d; SAVE TRANSACTION sp_lvl2; UPDATE %s SET %s = %s WHERE %s = %d; ROLLBACK TRANSACTION sp_lvl2; UPDATE %s SET %s = %s WHERE %s = %d; ROLLBACK TRANSACTION sp_lvl1; UPDATE %s SET %s = %s WHERE %s = %d; COMMIT;",
		table.Name, col1.Name, val1, pk.Name, targetID1,
		table.Name, col1.Name, val2, pk.Name, targetID2,
		table.Name, col1.Name, val3, pk.Name, targetID3,
		table.Name, col1.Name, val4, pk.Name, targetID4,
		table.Name, col1.Name, val5, pk.Name, targetID5,
	)
	return txSQL
}

// GenerateQuantifiedComparisonDualityPair compares ALL/ANY quantified comparisons against MIN/MAX scalar aggregations (Session 14 Dimension 1).
func GenerateQuantifiedComparisonDualityPair(rng *rand.Rand, multi MultiTableSchema) AlgebraicDualityPair {
	p := multi.Primary
	s := multi.Secondary
	pk := p.PKColumn()
	c1 := pk.Name
	if len(p.Columns) > 1 {
		c1 = p.Columns[1].Name
	}

	var qA, qB string
	if rng.Intn(2) == 0 {
		// ALL lookahead: x > ALL (subquery) vs empty-set or x > MAX(subquery)
		qA = fmt.Sprintf("SELECT t1.%s, t1.%s FROM %s t1 WHERE t1.%s > ALL (SELECT t2.t1_id FROM %s t2 WHERE t2.t1_id IS NOT NULL) ORDER BY t1.%s ASC;",
			pk.Name, c1, p.Name, pk.Name, s.Name, pk.Name)
		qB = fmt.Sprintf("SELECT t1.%s, t1.%s FROM %s t1 WHERE (NOT EXISTS (SELECT 1 FROM %s t2 WHERE t2.t1_id IS NOT NULL) OR t1.%s > (SELECT MAX(t2.t1_id) FROM %s t2 WHERE t2.t1_id IS NOT NULL)) ORDER BY t1.%s ASC;",
			pk.Name, c1, p.Name, s.Name, pk.Name, s.Name, pk.Name)
	} else {
		// ANY lookahead: x < ANY (subquery) vs non-empty-set and x < MAX(subquery)
		qA = fmt.Sprintf("SELECT t1.%s, t1.%s FROM %s t1 WHERE t1.%s < ANY (SELECT t2.t1_id FROM %s t2 WHERE t2.t1_id IS NOT NULL) ORDER BY t1.%s ASC;",
			pk.Name, c1, p.Name, pk.Name, s.Name, pk.Name)
		qB = fmt.Sprintf("SELECT t1.%s, t1.%s FROM %s t1 WHERE (EXISTS (SELECT 1 FROM %s t2 WHERE t2.t1_id IS NOT NULL) AND t1.%s < (SELECT MAX(t2.t1_id) FROM %s t2 WHERE t2.t1_id IS NOT NULL)) ORDER BY t1.%s ASC;",
			pk.Name, c1, p.Name, s.Name, pk.Name, s.Name, pk.Name)
	}

	return AlgebraicDualityPair{
		Table:       p,
		QueryA:      qA,
		QueryB:      qB,
		Projections: []string{pk.Name, c1},
	}
}

// GenerateWindowFirstLastDualityPair compares FIRST_VALUE over ROWS frames against correlated TOP 1 subqueries (Session 14 Dimension 2).
func GenerateWindowFirstLastDualityPair(rng *rand.Rand, table TableSchema) AlgebraicDualityPair {
	pk := table.PKColumn()
	c1 := pk.Name
	if len(table.Columns) > 1 {
		c1 = table.Columns[1].Name
	}

	qA := fmt.Sprintf("SELECT %s, %s, FIRST_VALUE(%s) OVER (ORDER BY %s ASC ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS f_val FROM %s ORDER BY %s ASC;",
		pk.Name, c1, c1, pk.Name, table.Name, pk.Name)
	qB := fmt.Sprintf("SELECT t1.%s, t1.%s, (SELECT TOP 1 t2.%s FROM %s t2 WHERE t2.%s <= t1.%s ORDER BY t2.%s ASC) AS f_val FROM %s t1 ORDER BY t1.%s ASC;",
		pk.Name, c1, c1, table.Name, pk.Name, pk.Name, pk.Name, table.Name, pk.Name)

	return AlgebraicDualityPair{
		Table:       table,
		QueryA:      qA,
		QueryB:      qB,
		Projections: []string{pk.Name, c1, "f_val"},
	}
}

// GenerateMultiCTEDualityPair compares multi-CTE dependent chains against nested derived tables (Session 14 Dimension 3).
func GenerateMultiCTEDualityPair(rng *rand.Rand, table TableSchema) AlgebraicDualityPair {
	pk := table.PKColumn()
	c1 := pk.Name
	if len(table.Columns) > 1 {
		c1 = table.Columns[1].Name
	}

	qA := fmt.Sprintf("WITH cte1 AS (SELECT %s, %s FROM %s WHERE %s > 0), cte2 AS (SELECT %s, %s FROM cte1 WHERE %s <= 50) SELECT %s, %s FROM cte2 ORDER BY %s ASC;",
		pk.Name, c1, table.Name, pk.Name, pk.Name, c1, pk.Name, pk.Name, c1, pk.Name)
	qB := fmt.Sprintf("SELECT %s, %s FROM (SELECT %s, %s FROM (SELECT %s, %s FROM %s WHERE %s > 0) cte1 WHERE %s <= 50) cte2 ORDER BY %s ASC;",
		pk.Name, c1, pk.Name, c1, pk.Name, c1, table.Name, pk.Name, pk.Name, pk.Name)

	return AlgebraicDualityPair{
		Table:       table,
		QueryA:      qA,
		QueryB:      qB,
		Projections: []string{pk.Name, c1},
	}
}

// GenerateLogical3TierDualityPair compares Model B logical 3-tier composite table identifiers against bare table queries (Session 14 Dimension 5).
func GenerateLogical3TierDualityPair(rng *rand.Rand, table TableSchema) AlgebraicDualityPair {
	pk := table.PKColumn()
	c1 := pk.Name
	if len(table.Columns) > 1 {
		c1 = table.Columns[1].Name
	}

	qA := fmt.Sprintf("SELECT [SalesDB].[dbo].[%s].%s, [SalesDB].[dbo].[%s].%s FROM [SalesDB].[dbo].[%s] ORDER BY %s ASC;",
		table.Name, pk.Name, table.Name, c1, table.Name, pk.Name)
	qB := fmt.Sprintf("SELECT %s.%s, %s.%s FROM %s ORDER BY %s ASC;",
		table.Name, pk.Name, table.Name, c1, table.Name, pk.Name)

	return AlgebraicDualityPair{
		Table:       table,
		QueryA:      qA,
		QueryB:      qB,
		Projections: []string{pk.Name, c1},
	}
}





