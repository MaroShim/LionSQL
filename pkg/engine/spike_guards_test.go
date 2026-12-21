package engine

import (
	"strings"
	"testing"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestGenerateSeriesInt64Overflow(t *testing.T) {
	coord := &Coordinator{}
	if _, err := coord.execGenerateSeries("-1, 9223372036854775807, 1", nil, time.Now(), nil); err == nil {
		t.Fatal("expected generate_series(-1, MaxInt64, 1) to fail row limit instead of overflowing")
	}
	if _, err := coord.execGenerateSeries("9223372036854775807, -1, -1", nil, time.Now(), nil); err == nil {
		t.Fatal("expected descending generate_series(MaxInt64, -1, -1) to fail row limit instead of overflowing")
	}
	res, err := coord.execGenerateSeries("1, 3, 1", nil, time.Now(), nil)
	if err != nil || len(res.Rows) != 3 {
		t.Fatalf("unexpected normal generate_series(1, 3, 1): res=%v, err=%v", res, err)
	}
}

func TestResolveSessionWorkMemLocalPrecedence(t *testing.T) {
	cs := &ClientSession{
		Vars:      map[string]any{"work_mem": "64MB"},
		LocalVars: map[string]any{"work_mem": "16MB"},
	}
	if got := resolveSessionWorkMem(cs, 64*1024*1024); got != 16*1024*1024 {
		t.Fatalf("expected LocalVars work_mem 16MB to take precedence, got %d", got)
	}
}

func TestValidateInsertValueExpr_QuoteWrappedCompoundRejected(t *testing.T) {
	if err := ValidateInsertValueExpr("'abc'"); err != nil {
		t.Fatalf("expected valid string literal to pass, got: %v", err)
	}
	if err := ValidateInsertValueExpr("N'abc'"); err != nil {
		t.Fatalf("expected valid N-string literal to pass, got: %v", err)
	}
	if err := ValidateInsertValueExpr("'a' + ghost_col + 'b'"); err == nil {
		t.Fatal("expected quote-wrapped compound expression referencing ghost_col to fail")
	}
}

func TestRecursiveCTE_ErrorPropagationAndMemoryCap(t *testing.T) {
	eng := memengine.New()
	defer func() { _ = eng.Close() }()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer func() { _ = coord.Close() }()

	// Recursive CTE that doubles string length until MaxRowSize fails must propagate error (not silently stop)
	_, err := coord.ExecuteSQL(`
		WITH cte AS (
			SELECT CAST('aaaaaaaaaa' AS VARCHAR(MAX)) AS s
			UNION ALL
			SELECT s + s FROM cte
		)
		SELECT LEN(s) FROM cte OPTION (MAXRECURSION 0);
	`)
	if err == nil {
		t.Fatal("expected explosive recursive CTE with MAXRECURSION 0 to return an explicit error")
	}
}

func TestApplyInnerLoopMaxRowsGuard(t *testing.T) {
	origMax := maxApplyRows
	maxApplyRows = 5
	defer func() { maxApplyRows = origMax }()

	eng := memengine.New()
	defer func() { _ = eng.Close() }()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer func() { _ = coord.Close() }()

	if _, err := coord.ExecuteSQL("CREATE TABLE t_apply_guard (id INT PRIMARY KEY);"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	for i := 1; i <= 10; i++ {
		if _, err := coord.ExecuteSQL("INSERT INTO t_apply_guard VALUES (" + string(rune('0'+i/10)) + string(rune('0'+i%10)) + ");"); err != nil {
			t.Fatalf("INSERT failed: %v", err)
		}
	}

	_, err := coord.ExecuteSQL("SELECT a.id FROM t_apply_guard t CROSS APPLY (SELECT id FROM t_apply_guard) a;")
	if err == nil || !strings.Contains(err.Error(), "exceeds the row limit") {
		t.Fatalf("expected APPLY inner loop to abort at maxApplyRows=5, got err=%v", err)
	}
}

func TestSpikeGuards_SetOpAndGroupingSetsE2E(t *testing.T) {
	eng := memengine.New()
	defer func() { _ = eng.Close() }()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer func() { _ = coord.Close() }()

	if _, err := coord.ExecuteSQL("CREATE TABLE t_cov_a (id INT PRIMARY KEY, dept VARCHAR(10), v INT);"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSQL("INSERT INTO t_cov_a VALUES (1, 'eng', 10), (2, 'eng', 20), (3, 'ops', 5);"); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}
	if _, err := coord.ExecuteSQL("SELECT dept, SUM(v) FROM t_cov_a GROUP BY GROUPING SETS ((dept), ());"); err != nil {
		t.Fatalf("GROUPING SETS failed: %v", err)
	}
	res, err := coord.ExecuteSQL("SELECT id FROM t_cov_a WHERE id <= 2 UNION SELECT id FROM t_cov_a WHERE id >= 2;")
	if err != nil || len(res.Rows) != 3 {
		t.Fatalf("expected UNION to return 3 rows, got %v (err=%v)", res, err)
	}
}
