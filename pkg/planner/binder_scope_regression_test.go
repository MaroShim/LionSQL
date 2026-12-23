package planner_test

import (
	"testing"

	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func setupScopeRegressionCatalog() map[string]*storage.TableSchema {
	return map[string]*storage.TableSchema{
		"a": {
			Name: "a",
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
				{Name: "a_val", Type: storage.TypeVarChar},
			},
		},
		"b": {
			Name: "b",
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
				{Name: "b_val", Type: storage.TypeVarChar},
			},
		},
		"c": {
			Name: "c",
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
				{Name: "c_val", Type: storage.TypeVarChar},
			},
		},
		"t": {
			Name: "t",
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
				{Name: "v", Type: storage.TypeInt},
			},
		},
		"u": {
			Name: "u",
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
				{Name: "uid", Type: storage.TypeInt},
			},
		},
	}
}

func parseSelectASTForTest(t *testing.T, sql string) *proc.GeneralSelectStmt {
	t.Helper()
	stmt, err := proc.ParseSQL(sql)
	if err != nil {
		t.Fatalf("ParseSQL(%q) failed: %v", sql, err)
	}
	sel, ok := stmt.(*proc.GeneralSelectStmt)
	if !ok {
		t.Fatalf("ParseSQL(%q) returned %T, want *proc.GeneralSelectStmt", sql, stmt)
	}
	return sel
}

// TestBinder_NestedJoin_IndexAndSlotContract verifies that flattenASTJoins registration order,
// BoundJoin.Table.TableID, TupleSlot offsets, and JOIN ON bindings stay aligned for parenthesized Nested JOINs,
// and that FromAST preserves Nested JoinInfo structure.
func TestBinder_NestedJoin_IndexAndSlotContract(t *testing.T) {
	schemas := setupScopeRegressionCatalog()
	sql := `SELECT a.id, b.id, c.id FROM a JOIN (b JOIN c ON b.id = c.id) ON a.id = b.id;`
	sel := parseSelectASTForTest(t, sql)

	b := planner.NewBinder(schemas)
	bound, err := b.BindSelect(sel)
	if err != nil {
		t.Fatalf("BindSelect failed: %v", err)
	}

	if len(bound.Tables) != 3 {
		t.Fatalf("expected 3 bound tables, got %d", len(bound.Tables))
	}
	if bound.Tables[0].TableID != 0 || bound.Tables[0].SlotOffset != 0 {
		t.Fatalf("table[0] = %+v, want TableID=0 SlotOffset=0", bound.Tables[0])
	}
	if bound.Tables[1].TableID != 1 || bound.Tables[1].SlotOffset != 2 {
		t.Fatalf("table[1] = %+v, want TableID=1 SlotOffset=2", bound.Tables[1])
	}
	if bound.Tables[2].TableID != 2 || bound.Tables[2].SlotOffset != 4 {
		t.Fatalf("table[2] = %+v, want TableID=2 SlotOffset=4", bound.Tables[2])
	}

	if len(bound.Joins) != 2 {
		t.Fatalf("expected 2 flattened BoundJoins, got %d", len(bound.Joins))
	}
	if bound.Joins[0].Table.TableID != 1 || bound.Joins[1].Table.TableID != 2 {
		t.Fatalf("flattened join TableIDs = [%d, %d], want [1, 2]",
			bound.Joins[0].Table.TableID, bound.Joins[1].Table.TableID)
	}

	// Verify projections resolve to physical TupleSlots: a.id->0, b.id->2, c.id->4
	wantProjSlots := []int{0, 2, 4}
	if len(bound.Projections) != len(wantProjSlots) {
		t.Fatalf("expected %d projections, got %d", len(wantProjSlots), len(bound.Projections))
	}
	for i, wantSlot := range wantProjSlots {
		colRef, ok := bound.Projections[i].Expr.(*planner.BoundColumnRef)
		if !ok {
			t.Fatalf("projection[%d] = %T, want *planner.BoundColumnRef", i, bound.Projections[i].Expr)
		}
		if colRef.TupleSlot != wantSlot {
			t.Fatalf("projection[%d].TupleSlot = %d, want %d", i, colRef.TupleSlot, wantSlot)
		}
	}

	// Verify JOIN ON bindings: joins[0] (b) has a.id=b.id (slots 0,2); joins[1] (c) has b.id=c.id (slots 2,4)
	checkJoinEq := func(idx int, wantLeftSlot, wantRightSlot int) {
		t.Helper()
		bin, ok := bound.Joins[idx].On.(*planner.BoundBinaryExpr)
		if !ok {
			t.Fatalf("joins[%d].On = %T, want *planner.BoundBinaryExpr", idx, bound.Joins[idx].On)
		}
		lCol, lOk := bin.Left.(*planner.BoundColumnRef)
		rCol, rOk := bin.Right.(*planner.BoundColumnRef)
		if !lOk || !rOk {
			t.Fatalf("joins[%d].On operands = (%T, %T), want (*BoundColumnRef, *BoundColumnRef)", idx, bin.Left, bin.Right)
		}
		if lCol.TupleSlot != wantLeftSlot || rCol.TupleSlot != wantRightSlot {
			t.Fatalf("joins[%d].On slots = (%d, %d), want (%d, %d)",
				idx, lCol.TupleSlot, rCol.TupleSlot, wantLeftSlot, wantRightSlot)
		}
	}
	checkJoinEq(0, 0, 2)
	checkJoinEq(1, 2, 4)

	// Verify FromAST preserves Nested JoinInfo structure (Review Section 4)
	qInfo := planner.FromAST(sel)
	if qInfo == nil || qInfo.Err != nil {
		t.Fatalf("FromAST failed: %+v", qInfo)
	}
	if len(qInfo.Joins) != 1 || len(qInfo.Joins[0].Nested) != 1 {
		t.Fatalf("FromAST Joins/Nested mismatch: len(Joins)=%d", len(qInfo.Joins))
	}
}

// TestBinderAndValidator_DerivedTableVsApplyScope enforces ScopeLocalOnly on standard FROM/JOIN derived tables
// while allowing outer FROM references in CROSS APPLY / OUTER APPLY and correlated expression subqueries.
func TestBinderAndValidator_DerivedTableVsApplyScope(t *testing.T) {
	schemas := setupScopeRegressionCatalog()

	cases := []struct {
		name      string
		sql       string
		wantValid bool
	}{
		{
			name:      "CROSS_JOIN_derived_table_outer_ref_rejected",
			sql:       `SELECT d.id FROM t CROSS JOIN (SELECT t.id AS id) AS d;`,
			wantValid: false,
		},
		{
			name:      "INNER_JOIN_derived_table_outer_ref_rejected",
			sql:       `SELECT d.id FROM t INNER JOIN (SELECT t.id AS id) AS d ON d.id = t.id;`,
			wantValid: false,
		},
		{
			name:      "comma_join_derived_table_outer_ref_rejected",
			sql:       `SELECT d.id FROM t, (SELECT t.id AS id) AS d;`,
			wantValid: false,
		},
		{
			name:      "FROM_derived_table_inside_EXISTS_outer_ref_rejected",
			sql:       `SELECT t.id FROM t WHERE EXISTS (SELECT 1 FROM (SELECT t.id AS id) AS d);`,
			wantValid: false,
		},
		{
			name:      "CROSS_APPLY_outer_ref_allowed",
			sql:       `SELECT d.id FROM t CROSS APPLY (SELECT t.id AS id) AS d;`,
			wantValid: true,
		},
		{
			name:      "OUTER_APPLY_outer_ref_allowed",
			sql:       `SELECT d.id FROM t OUTER APPLY (SELECT t.id AS id) AS d;`,
			wantValid: true,
		},
		{
			name:      "WHERE_EXISTS_correlated_subquery_allowed",
			sql:       `SELECT t.id FROM t WHERE EXISTS (SELECT 1 FROM u WHERE u.id = t.id);`,
			wantValid: true,
		},
		{
			name:      "JOIN_derived_table_self_contained_allowed",
			sql:       `SELECT d.id FROM t INNER JOIN (SELECT u.id AS id FROM u) AS d ON d.id = t.id;`,
			wantValid: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sel := parseSelectASTForTest(t, tc.sql)

			valErr := planner.ValidateQueryAST(sel, schemas)
			if tc.wantValid && valErr != nil {
				t.Fatalf("ValidateQueryAST unexpected error: %v", valErr)
			}
			if !tc.wantValid && valErr == nil {
				t.Fatalf("ValidateQueryAST succeeded, want error for %q", tc.sql)
			}

			b := planner.NewBinder(schemas)
			_, bindErr := b.BindSelect(sel)
			if tc.wantValid && bindErr != nil {
				t.Fatalf("Binder.BindSelect unexpected error: %v", bindErr)
			}
			if !tc.wantValid && bindErr == nil {
				t.Fatalf("Binder.BindSelect succeeded, want error for %q", tc.sql)
			}
		})
	}
}
