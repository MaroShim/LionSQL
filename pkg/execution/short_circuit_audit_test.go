package execution_test

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
)

// TestVolcano_ShortCircuit_CaseWhen_DivideByZero verifies that unselected branches in CASE WHEN
// expressions are not eagerly evaluated, preventing divide-by-zero errors ([AUDIT-VOLCANO-EXPR-SHORT-CIRCUIT-FAILSAFE-1]).
func TestVolcano_ShortCircuit_CaseWhen_DivideByZero(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())

	_, err := coord.ExecuteSQL("CREATE TABLE t_sc_div (id INT PRIMARY KEY, val INT);")
	if err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	_, err = coord.ExecuteSQL("INSERT INTO t_sc_div VALUES (1, 0), (2, 5);")
	if err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	// 1. CASE WHEN val = 0 THEN 0 ELSE 100 / val END
	res, err := coord.ExecuteSQL("SELECT id, CASE WHEN val = 0 THEN 0 ELSE 100 / val END AS res FROM t_sc_div ORDER BY id;")
	if err != nil {
		t.Fatalf("CASE WHEN query failed with error: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(res.Rows))
	}

	// 2. Filter: WHERE val <> 0 AND 100 / val > 10
	res2, err := coord.ExecuteSQL("SELECT id FROM t_sc_div WHERE val <> 0 AND 100 / val > 10;")
	if err != nil {
		t.Fatalf("WHERE AND query failed: %v", err)
	}
	if len(res2.Rows) != 1 {
		t.Fatalf("expected 1 row matching filter, got %d", len(res2.Rows))
	}

	// 3. Filter: WHERE val = 0 OR 100 / val > 10
	res3, err := coord.ExecuteSQL("SELECT id FROM t_sc_div WHERE val = 0 OR 100 / val > 10 ORDER BY id;")
	if err != nil {
		t.Fatalf("WHERE OR query failed: %v", err)
	}
	if len(res3.Rows) != 2 {
		t.Fatalf("expected 2 rows matching OR filter, got %d", len(res3.Rows))
	}

	// 4. COALESCE short-circuit: When first arg is not null, second arg (100 / 0) must not evaluate!
	res4, err := coord.ExecuteSQL("SELECT id, COALESCE(val, 100 / 0) AS safe_val FROM t_sc_div WHERE id = 2;")
	if err != nil {
		t.Fatalf("COALESCE short-circuit query failed: %v", err)
	}
	if len(res4.Rows) != 1 {
		t.Fatalf("expected 1 row for COALESCE, got %d", len(res4.Rows))
	}

	// 5. IIF short-circuit
	res5, err := coord.ExecuteSQL("SELECT id, IIF(val = 0, 0, 100 / val) AS safe_iif FROM t_sc_div WHERE id = 1;")
	if err != nil {
		t.Fatalf("IIF short-circuit query failed: %v", err)
	}
	if len(res5.Rows) != 1 {
		t.Fatalf("expected 1 row for IIF, got %d", len(res5.Rows))
	}
}

// TestVDBE_ShortCircuit_Coalesce_DivideByZero verifies that VDBE VM bytecode execution short-circuits
// COALESCE arguments and avoids evaluating divide-by-zero unselected expressions.
func TestVDBE_ShortCircuit_Coalesce_DivideByZero(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())

	sql := `
DECLARE @x INT = 42;
DECLARE @res INT = COALESCE(@x, 100 / 0);
SELECT @res AS res;
`
	res, err := coord.ExecuteSQL(sql)
	if err != nil {
		t.Fatalf("VDBE COALESCE short-circuit failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row from VDBE COALESCE, got %d", len(res.Rows))
	}
}
