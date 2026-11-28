package spec_defects

import (
	"fmt"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
)

// TestSpecDefect_Session13_Dimension1_AntiJoinDuality verifies that standard relational ANTI JOIN
// (NOT EXISTS) correctly returns rows where the left table row has no matching right table row,
// even when the right table contains NULL values in the join key column.
func TestSpecDefect_Session13_Dimension1_AntiJoinDuality(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})

	sessID := "TestSpecDefect_Session13_Dim1_sess"
	_, _ = coord.GetOrCreateSession(sessID)
	defer coord.CloseSession(sessID)

	_, err := coord.ExecuteSessionSQL(sessID, `
CREATE TABLE t_dim1_p (id INT PRIMARY KEY, c1 INT);
CREATE TABLE t_dim1_s (id INT PRIMARY KEY, t1_id INT, val VARCHAR(50));
INSERT INTO t_dim1_p VALUES (1, 10), (2, 20), (3, 30), (4, 40), (5, 50);
INSERT INTO t_dim1_s VALUES (1, NULL, 'null_key'), (2, 2, 'two'), (3, 4, 'four'), (4, NULL, 'null_key2');
`)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// QueryA: Left Outer Join with IS NULL
	resA, errA := coord.ExecuteSessionSQL(sessID, "SELECT t1.id, t1.c1 FROM t_dim1_p t1 LEFT JOIN t_dim1_s t2 ON t1.id = t2.t1_id WHERE t2.id IS NULL ORDER BY t1.id ASC;")
	if errA != nil {
		t.Fatalf("QueryA failed: %v", errA)
	}

	// QueryB: Correlated NOT EXISTS
	resB, errB := coord.ExecuteSessionSQL(sessID, "SELECT t1.id, t1.c1 FROM t_dim1_p t1 WHERE NOT EXISTS (SELECT 1 FROM t_dim1_s t2 WHERE t2.t1_id = t1.id) ORDER BY t1.id ASC;")
	if errB != nil {
		t.Fatalf("QueryB failed: %v", errB)
	}

	if fmt.Sprintf("%v", resA.Rows) != fmt.Sprintf("%v", resB.Rows) {
		t.Fatalf("Dimension 1 Anti-Join Duality Discrepancy:\nQueryA=%v\nQueryB=%v", resA.Rows, resB.Rows)
	}
	if len(resA.Rows) != 3 { // IDs 1, 3, 5 should be returned
		t.Fatalf("Expected 3 rows, got %d", len(resA.Rows))
	}
}

// TestSpecDefect_Session13_Dimension2_CoalesceNullifDuality verifies 3VL equivalence between
// COALESCE/NULLIF and explicit CASE WHEN branching.
func TestSpecDefect_Session13_Dimension2_CoalesceNullifDuality(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})

	sessID := "TestSpecDefect_Session13_Dim2_sess"
	_, _ = coord.GetOrCreateSession(sessID)
	defer coord.CloseSession(sessID)

	_, err := coord.ExecuteSessionSQL(sessID, `
CREATE TABLE t_dim2 (id INT PRIMARY KEY, c1 INT, c2 INT);
INSERT INTO t_dim2 VALUES (1, NULL, 0), (2, 100, 50), (3, NULL, 99), (4, -5, 0);
`)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	resA, errA := coord.ExecuteSessionSQL(sessID, "SELECT id, COALESCE(c1, -999) AS c1_val, NULLIF(c2, 0) AS c2_val FROM t_dim2 ORDER BY id ASC;")
	if errA != nil {
		t.Fatalf("QueryA failed: %v", errA)
	}

	resB, errB := coord.ExecuteSessionSQL(sessID, "SELECT id, CASE WHEN c1 IS NOT NULL THEN c1 ELSE -999 END AS c1_val, CASE WHEN c2 = 0 THEN NULL ELSE c2 END AS c2_val FROM t_dim2 ORDER BY id ASC;")
	if errB != nil {
		t.Fatalf("QueryB failed: %v", errB)
	}

	if fmt.Sprintf("%v", resA.Rows) != fmt.Sprintf("%v", resB.Rows) {
		t.Fatalf("Dimension 2 COALESCE/NULLIF Duality Discrepancy:\nQueryA=%v\nQueryB=%v", resA.Rows, resB.Rows)
	}
}

// TestSpecDefect_Session13_Dimension3_WindowOffsetDuality verifies that window LAG/LEAD
// matches correlated scalar TOP 1 subqueries under out-of-bounds and NULL value conditions.
func TestSpecDefect_Session13_Dimension3_WindowOffsetDuality(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})

	sessID := "TestSpecDefect_Session13_Dim3_sess"
	_, _ = coord.GetOrCreateSession(sessID)
	defer coord.CloseSession(sessID)

	_, err := coord.ExecuteSessionSQL(sessID, `
CREATE TABLE t_dim3 (id INT PRIMARY KEY, val INT);
INSERT INTO t_dim3 VALUES (1, 10), (2, NULL), (3, 30), (4, 40);
`)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	resA, errA := coord.ExecuteSessionSQL(sessID, "SELECT id, val, LAG(val) OVER (ORDER BY id ASC) AS prev_val FROM t_dim3 ORDER BY id ASC;")
	if errA != nil {
		t.Fatalf("QueryA failed: %v", errA)
	}

	resB, errB := coord.ExecuteSessionSQL(sessID, "SELECT t1.id, t1.val, (SELECT TOP 1 t2.val FROM t_dim3 t2 WHERE t2.id < t1.id ORDER BY t2.id DESC) AS prev_val FROM t_dim3 t1 ORDER BY t1.id ASC;")
	if errB != nil {
		t.Fatalf("QueryB failed: %v", errB)
	}

	if fmt.Sprintf("%v", resA.Rows) != fmt.Sprintf("%v", resB.Rows) {
		t.Fatalf("Dimension 3 Window LAG Duality Discrepancy:\nQueryA=%v\nQueryB=%v", resA.Rows, resB.Rows)
	}
}

// TestSpecDefect_Session13_Dimension4_FullOuterJoinDuality verifies that FULL OUTER JOIN
// produces rows identical to the UNION of LEFT and RIGHT OUTER JOINs.
func TestSpecDefect_Session13_Dimension4_FullOuterJoinDuality(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})

	sessID := "TestSpecDefect_Session13_Dim4_sess"
	_, _ = coord.GetOrCreateSession(sessID)
	defer coord.CloseSession(sessID)

	_, err := coord.ExecuteSessionSQL(sessID, `
CREATE TABLE t_dim4_a (id INT PRIMARY KEY, name VARCHAR(20));
CREATE TABLE t_dim4_b (id INT PRIMARY KEY, title VARCHAR(20));
INSERT INTO t_dim4_a VALUES (1, 'Alice'), (2, 'Bob'), (3, 'Charlie');
INSERT INTO t_dim4_b VALUES (2, 'Dev'), (3, 'Manager'), (4, 'Architect');
`)
	if err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	resA, errA := coord.ExecuteSessionSQL(sessID, "SELECT a.id AS id1, b.id AS id2 FROM t_dim4_a a FULL OUTER JOIN t_dim4_b b ON a.id = b.id ORDER BY id1 ASC, id2 ASC;")
	if errA != nil {
		t.Fatalf("QueryA failed: %v", errA)
	}

	resB, errB := coord.ExecuteSessionSQL(sessID, `
SELECT * FROM (
	SELECT a.id AS id1, b.id AS id2 FROM t_dim4_a a LEFT JOIN t_dim4_b b ON a.id = b.id
	UNION
	SELECT a.id AS id1, b.id AS id2 FROM t_dim4_a a RIGHT JOIN t_dim4_b b ON a.id = b.id
) u ORDER BY id1 ASC, id2 ASC;
`)
	if errB != nil {
		t.Fatalf("QueryB failed: %v", errB)
	}

	if fmt.Sprintf("%v", resA.Rows) != fmt.Sprintf("%v", resB.Rows) {
		t.Fatalf("Dimension 4 Full Outer Join Duality Discrepancy:\nQueryA=%v\nQueryB=%v", resA.Rows, resB.Rows)
	}
}

// TestSpecDefect_Session13_Dimension5_CascadingSavepoints verifies multi-level cascading savepoint
// rollbacks and commits across transactions.
func TestSpecDefect_Session13_Dimension5_CascadingSavepoints(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})

	sessID := "TestSpecDefect_Session13_Dim5_sess"
	_, _ = coord.GetOrCreateSession(sessID)
	defer coord.CloseSession(sessID)

	_, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE t_dim5 (id INT PRIMARY KEY, val INT);")
	if err != nil {
		t.Fatalf("create failed: %v", err)
	}

	chaosSQL := `
BEGIN TRANSACTION;
INSERT INTO t_dim5 VALUES (1, 100);
SAVE TRANSACTION sp_lvl1;
INSERT INTO t_dim5 VALUES (2, 200);
SAVE TRANSACTION sp_lvl2;
INSERT INTO t_dim5 VALUES (3, 300);
ROLLBACK TRANSACTION sp_lvl2;
INSERT INTO t_dim5 VALUES (4, 400);
ROLLBACK TRANSACTION sp_lvl1;
INSERT INTO t_dim5 VALUES (5, 500);
COMMIT;
`
	if _, err := coord.ExecuteSessionSQL(sessID, chaosSQL); err != nil {
		t.Fatalf("chaos script failed: %v", err)
	}

	res, err := coord.ExecuteSessionSQL(sessID, "SELECT id, val FROM t_dim5 ORDER BY id ASC;")
	if err != nil {
		t.Fatalf("select failed: %v", err)
	}

	// Expected: row 1 (committed before sp_lvl1), row 5 (committed after sp_lvl1 rollback).
	// Rows 2, 3, 4 must be completely rolled back!
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 rows, got %d: %v", len(res.Rows), res.Rows)
	}
	if fmt.Sprintf("%v", res.Rows[0]["id"]) != "1" || fmt.Sprintf("%v", res.Rows[1]["id"]) != "5" {
		t.Fatalf("unexpected row contents: %v", res.Rows)
	}
}
