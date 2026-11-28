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
