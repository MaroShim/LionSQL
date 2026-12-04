package proc

import (
	"testing"
)

func TestRegression_BUG_SUBQ_1_ScalarSubqueryCaseInsensitiveCols(t *testing.T) {
	// Subquery returning rows where column name in firstRow has different case from cols[0]
	// and multiple columns exist in firstRow to catch random map iteration.
	mockExec := func(query string) ([]map[string]any, []string, error) {
		return []map[string]any{
			{
				"OTHER_COL": 99999,
				"PRICE":     150,
				"EXTRA_COL": "garbage",
			},
		}, []string{"price", "other_col", "extra_col"}, nil
	}

	subq := &ScalarSubqueryExpr{
		Query: &GeneralSelectStmt{
			RawSQL: "SELECT price, other_col, extra_col FROM items WHERE id = 1",
		},
	}

	for i := 0; i < 20; i++ {
		val, err := EvalRowExpr(subq, nil, mockExec)
		if err != nil {
			t.Fatalf("run %d failed: %v", i, err)
		}
		if val != 150 {
			t.Fatalf("run %d: expected 150 (from price column), got %v", i, val)
		}
	}
}

func TestRegression_ScalarSubquery_NestedTrailingParens(t *testing.T) {
	stmt, err := ParseSQL("SELECT (SELECT MAX(y.b) FROM t_diff_b y WHERE y.grp = x.grp AND NOT ((y.a > 2 OR y.a IS NULL))) FROM t_diff_a x")
	if err != nil {
		t.Fatalf("ParseSQL failed: %v", err)
	}
	sel := stmt.(*GeneralSelectStmt)
	var capturedSQL string
	mockExec := func(query string) ([]map[string]any, []string, error) {
		capturedSQL = query
		return []map[string]any{{"m": 42}}, []string{"m"}, nil
	}
	val, err := EvalRowExpr(sel.Projections[0].Expr, map[string]any{"x.grp": 1}, mockExec)
	if err != nil {
		t.Fatalf("EvalRowExpr failed: %v", err)
	}
	if val != 42 {
		t.Fatalf("expected 42, got %v", val)
	}
	if _, parseErr := ParseSQL(capturedSQL); parseErr != nil {
		t.Fatalf("captured scalar subquery SQL is malformed (%q): %v", capturedSQL, parseErr)
	}
}

func TestRegression_NullNotInEmptySubquery(t *testing.T) {
	emptySet := NewSubqueryHashSet(4)
	if !emptySet.Evaluate(nil, true, true) {
		t.Fatalf("expected NULL NOT IN <empty SubqueryHashSet> to be true")
	}
	if emptySet.Evaluate(nil, true, false) {
		t.Fatalf("expected NULL IN <empty SubqueryHashSet> to be false")
	}

	emptyExec := func(query string) ([]map[string]any, []string, error) {
		return nil, []string{"a"}, nil
	}
	notInExpr := &InExpr{
		Expr:  &ColumnRefExpr{Name: "a"},
		Not:   true,
		Query: &GeneralSelectStmt{RawSQL: "SELECT a FROM t WHERE 1=0"},
	}
	got, err := EvalRowExpr(notInExpr, map[string]any{"a": nil}, emptyExec)
	if err != nil {
		t.Fatalf("EvalRowExpr NOT IN failed: %v", err)
	}
	if got != true {
		t.Fatalf("expected NULL NOT IN (<empty>) to evaluate to true, got %v", got)
	}

	inExpr := &InExpr{
		Expr:  &ColumnRefExpr{Name: "a"},
		Not:   false,
		Query: &GeneralSelectStmt{RawSQL: "SELECT a FROM t WHERE 1=0"},
	}
	gotIn, err := EvalRowExpr(inExpr, map[string]any{"a": nil}, emptyExec)
	if err != nil {
		t.Fatalf("EvalRowExpr IN failed: %v", err)
	}
	if gotIn != false {
		t.Fatalf("expected NULL IN (<empty>) to evaluate to false, got %v", gotIn)
	}
}
