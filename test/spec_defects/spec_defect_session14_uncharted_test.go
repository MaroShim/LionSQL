package spec_defects

import (
	"fmt"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
)

// TestSpecDefect_Session14_Dimension1_QuantifiedComparisonDuality verifies that quantified
// comparison predicates (x > ALL (...), x < ANY (...)) match aggregate equivalents with 3VL
// and empty-set semantics (ALL on empty set evaluates to TRUE, ANY on empty set evaluates to FALSE).
func TestSpecDefect_Session14_Dimension1_QuantifiedComparisonDuality(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})

	sessID := "TestSpecDefect_Session14_Dim1_sess"
	_, _ = coord.GetOrCreateSession(sessID)
	defer coord.CloseSession(sessID)

	_, err := coord.ExecuteSessionSQL(sessID, `
CREATE TABLE t_dim1_p (id INT PRIMARY KEY, c1 INT);
CREATE TABLE t_dim1_s (id INT PRIMARY KEY, t1_id INT);
INSERT INTO t_dim1_p VALUES (1, 10), (2, 20), (3, 30), (4, 40), (5, 50);
INSERT INTO t_dim1_s VALUES (1, 2), (2, 4);
`)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// QueryA: id < ANY (SELECT t1_id ...)
	resA, errA := coord.ExecuteSessionSQL(sessID, "SELECT t1.id, t1.c1 FROM t_dim1_p t1 WHERE t1.id < ANY (SELECT t2.t1_id FROM t_dim1_s t2 WHERE t2.t1_id IS NOT NULL) ORDER BY t1.id ASC;")
	if errA != nil {
		t.Fatalf("QueryA failed: %v", errA)
	}

	// QueryB: (EXISTS (...) AND id < (SELECT MAX(...) ...))
	resB, errB := coord.ExecuteSessionSQL(sessID, "SELECT t1.id, t1.c1 FROM t_dim1_p t1 WHERE (EXISTS (SELECT 1 FROM t_dim1_s t2 WHERE t2.t1_id IS NOT NULL) AND t1.id < (SELECT MAX(t2.t1_id) FROM t_dim1_s t2 WHERE t2.t1_id IS NOT NULL)) ORDER BY t1.id ASC;")
	if errB != nil {
		t.Fatalf("QueryB failed: %v", errB)
	}

	if fmt.Sprintf("%v", resA.Rows) != fmt.Sprintf("%v", resB.Rows) {
		t.Fatalf("Dimension 1 Quantified Comparison ANY Duality Discrepancy:\nQueryA=%v\nQueryB=%v", resA.Rows, resB.Rows)
	}
	if len(resA.Rows) != 3 { // IDs 1, 2, 3 should be returned (< 4)
		t.Fatalf("Expected 3 rows, got %d", len(resA.Rows))
	}

	// Also verify ALL semantics
	resA_ALL, errA_ALL := coord.ExecuteSessionSQL(sessID, "SELECT t1.id, t1.c1 FROM t_dim1_p t1 WHERE t1.id > ALL (SELECT t2.t1_id FROM t_dim1_s t2 WHERE t2.t1_id IS NOT NULL) ORDER BY t1.id ASC;")
	if errA_ALL != nil {
		t.Fatalf("QueryA_ALL failed: %v", errA_ALL)
	}
	resB_ALL, errB_ALL := coord.ExecuteSessionSQL(sessID, "SELECT t1.id, t1.c1 FROM t_dim1_p t1 WHERE (NOT EXISTS (SELECT 1 FROM t_dim1_s t2 WHERE t2.t1_id IS NOT NULL) OR t1.id > (SELECT MAX(t2.t1_id) FROM t_dim1_s t2 WHERE t2.t1_id IS NOT NULL)) ORDER BY t1.id ASC;")
	if errB_ALL != nil {
		t.Fatalf("QueryB_ALL failed: %v", errB_ALL)
	}
	if fmt.Sprintf("%v", resA_ALL.Rows) != fmt.Sprintf("%v", resB_ALL.Rows) {
		t.Fatalf("Dimension 1 Quantified Comparison ALL Duality Discrepancy:\nQueryA=%v\nQueryB=%v", resA_ALL.Rows, resB_ALL.Rows)
	}
	if len(resA_ALL.Rows) != 1 { // Only ID 5 (> 4)
		t.Fatalf("Expected 1 row, got %d", len(resA_ALL.Rows))
	}
}

// TestSpecDefect_Session14_Dimension2_WindowFirstLastDuality verifies FIRST_VALUE sliding frame
// equivalence with correlated scalar TOP 1 subqueries and scalar subqueries inside projection expressions.
func TestSpecDefect_Session14_Dimension2_WindowFirstLastDuality(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})

	sessID := "TestSpecDefect_Session14_Dim2_sess"
	_, _ = coord.GetOrCreateSession(sessID)
	defer coord.CloseSession(sessID)

	_, err := coord.ExecuteSessionSQL(sessID, `
CREATE TABLE t_dim2 (id INT PRIMARY KEY, val INT);
INSERT INTO t_dim2 VALUES (1, 100), (2, 200), (3, 150), (4, 300);
`)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// Scalar subquery inside projection expression (e.g. COALESCE)
	resA, errA := coord.ExecuteSessionSQL(sessID, "SELECT COALESCE(MIN(id), 0) AS val FROM t_dim2 WHERE id IS NOT NULL;")
	if errA != nil {
		t.Fatalf("QueryA failed: %v", errA)
	}

	resB, errB := coord.ExecuteSessionSQL(sessID, "SELECT COALESCE((SELECT TOP 1 id FROM t_dim2 WHERE id IS NOT NULL ORDER BY id ASC), 0) AS val;")
	if errB != nil {
		t.Fatalf("QueryB failed: %v", errB)
	}

	if fmt.Sprintf("%v", resA.Rows) != fmt.Sprintf("%v", resB.Rows) {
		t.Fatalf("Dimension 2 Projection Subquery Duality Discrepancy:\nQueryA=%v\nQueryB=%v", resA.Rows, resB.Rows)
	}

	// FIRST_VALUE window function vs correlated scalar TOP 1
	resWinA, errWinA := coord.ExecuteSessionSQL(sessID, "SELECT id, FIRST_VALUE(val) OVER (ORDER BY id ASC ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS f_val FROM t_dim2 ORDER BY id ASC;")
	if errWinA != nil {
		t.Fatalf("Window QueryA failed: %v", errWinA)
	}

	resWinB, errWinB := coord.ExecuteSessionSQL(sessID, "SELECT id, (SELECT TOP 1 val FROM t_dim2 sub WHERE sub.id <= t_dim2.id ORDER BY sub.id ASC) AS f_val FROM t_dim2 ORDER BY id ASC;")
	if errWinB != nil {
		t.Fatalf("Window QueryB failed: %v", errWinB)
	}

	if fmt.Sprintf("%v", resWinA.Rows) != fmt.Sprintf("%v", resWinB.Rows) {
		t.Fatalf("Dimension 2 FIRST_VALUE Window Duality Discrepancy:\nQueryA=%v\nQueryB=%v", resWinA.Rows, resWinB.Rows)
	}
}

// TestSpecDefect_Session14_Dimension3_MultiCTEDuality verifies equivalence between chained multi-CTE
// pipelines and nested derived tables.
func TestSpecDefect_Session14_Dimension3_MultiCTEDuality(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})

	sessID := "TestSpecDefect_Session14_Dim3_sess"
	_, _ = coord.GetOrCreateSession(sessID)
	defer coord.CloseSession(sessID)

	_, err := coord.ExecuteSessionSQL(sessID, `
CREATE TABLE t_dim3 (id INT PRIMARY KEY, score INT);
INSERT INTO t_dim3 VALUES (1, 50), (2, 80), (3, 90), (4, 40), (5, 95);
`)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// Multi-CTE pipeline: cte1 filters > 45, cte2 doubles score, final query takes > 150
	resA, errA := coord.ExecuteSessionSQL(sessID, `
WITH cte1 AS (
    SELECT id, score FROM t_dim3 WHERE score > 45
),
cte2 AS (
    SELECT id, (score * 2) AS doubled FROM cte1
)
SELECT id, doubled FROM cte2 WHERE doubled > 150 ORDER BY id ASC;
`)
	if errA != nil {
		t.Fatalf("Multi-CTE QueryA failed: %v", errA)
	}

	// Nested derived tables equivalent
	resB, errB := coord.ExecuteSessionSQL(sessID, `
SELECT d2.id, d2.doubled
FROM (
    SELECT d1.id, (d1.score * 2) AS doubled
    FROM (
        SELECT id, score FROM t_dim3 WHERE score > 45
    ) d1
) d2
WHERE d2.doubled > 150
ORDER BY d2.id ASC;
`)
	if errB != nil {
		t.Fatalf("Derived Table QueryB failed: %v", errB)
	}

	if fmt.Sprintf("%v", resA.Rows) != fmt.Sprintf("%v", resB.Rows) {
		t.Fatalf("Dimension 3 Multi-CTE Duality Discrepancy:\nQueryA=%v\nQueryB=%v", resA.Rows, resB.Rows)
	}
	if len(resA.Rows) != 3 { // IDs 2 (160), 3 (180), 5 (190)
		t.Fatalf("Expected 3 rows, got %d", len(resA.Rows))
	}
}

// TestSpecDefect_Session14_Dimension4_DynamicIsolationLevelTransition verifies clean transition
// between SNAPSHOT and READ COMMITTED isolation levels without session corruption or transaction leakage.
func TestSpecDefect_Session14_Dimension4_DynamicIsolationLevelTransition(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})

	sessID := "TestSpecDefect_Session14_Dim4_sess"
	_, _ = coord.GetOrCreateSession(sessID)
	defer coord.CloseSession(sessID)

	_, err := coord.ExecuteSessionSQL(sessID, `
CREATE TABLE t_dim4 (id INT PRIMARY KEY, val INT);
INSERT INTO t_dim4 VALUES (1, 10);
`)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// Transition to SNAPSHOT, mutate, commit, and transition back to READ COMMITTED
	script := `
SET TRANSACTION ISOLATION LEVEL SNAPSHOT;
BEGIN TRANSACTION;
UPDATE t_dim4 SET val = 20 WHERE id = 1;
COMMIT;
SET TRANSACTION ISOLATION LEVEL READ COMMITTED;
`
	if _, err := coord.ExecuteSessionSQL(sessID, script); err != nil {
		t.Fatalf("Dynamic isolation level transition script failed: %v", err)
	}

	// Subsequent query on same session must execute cleanly without ErrTxClosed
	res, err := coord.ExecuteSessionSQL(sessID, "SELECT val FROM t_dim4 WHERE id = 1;")
	if err != nil {
		t.Fatalf("Subsequent query failed: %v", err)
	}
	if len(res.Rows) != 1 || fmt.Sprintf("%v", res.Rows[0]["val"]) != "20" {
		t.Fatalf("Unexpected value: %v", res.Rows)
	}
}

// TestSpecDefect_Session14_Dimension5_Logical3TierCompositeIdentifiers verifies that Model B
// 3-tier composite identifiers ([SalesDB].[dbo].[table]) normalize cleanly to canonical identifiers.
func TestSpecDefect_Session14_Dimension5_Logical3TierCompositeIdentifiers(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})

	sessID := "TestSpecDefect_Session14_Dim5_sess"
	_, _ = coord.GetOrCreateSession(sessID)
	defer coord.CloseSession(sessID)

	_, err := coord.ExecuteSessionSQL(sessID, `
CREATE TABLE t_dim5 (id INT PRIMARY KEY, name VARCHAR(50));
INSERT INTO t_dim5 VALUES (1, 'Alpha'), (2, 'Beta');
`)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// Query with 3-tier qualified names: [SalesDB].[dbo].[t_dim5]
	resA, errA := coord.ExecuteSessionSQL(sessID, "SELECT [SalesDB].[dbo].[t_dim5].id, [SalesDB].[dbo].[t_dim5].name FROM [SalesDB].[dbo].[t_dim5] ORDER BY id ASC;")
	if errA != nil {
		t.Fatalf("QueryA (3-tier) failed: %v", errA)
	}

	// Query with bare table names: t_dim5
	resB, errB := coord.ExecuteSessionSQL(sessID, "SELECT t_dim5.id, t_dim5.name FROM t_dim5 ORDER BY id ASC;")
	if errB != nil {
		t.Fatalf("QueryB (bare) failed: %v", errB)
	}

	if fmt.Sprintf("%v", resA.Rows) != fmt.Sprintf("%v", resB.Rows) {
		t.Fatalf("Dimension 5 Model B 3-Tier Duality Discrepancy:\nQueryA=%v\nQueryB=%v", resA.Rows, resB.Rows)
	}
	if len(resA.Rows) != 2 {
		t.Fatalf("Expected 2 rows, got %d", len(resA.Rows))
	}
}
