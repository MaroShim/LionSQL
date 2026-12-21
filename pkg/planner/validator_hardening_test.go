package planner

import (
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestValidatorHardening_CyclicAliasNoStackOverflow(t *testing.T) {
	schemas := map[string]*storage.TableSchema{
		"t": {
			Name: "t",
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt},
			},
		},
	}

	for _, sql := range []string{
		"SELECT x + 1 AS x FROM t HAVING x > 0",
		"SELECT b + 1 AS a, a + 1 AS b FROM t GROUP BY id HAVING a > 0",
	} {
		stmt, err := proc.ParseSQL(sql)
		if err != nil {
			t.Fatalf("ParseSQL(%q) failed: %v", sql, err)
		}
		sel := stmt.(*proc.GeneralSelectStmt)
		if err := ValidateQueryAST(sel, schemas); err == nil {
			t.Fatalf("expected cyclic alias query %q to fail validation", sql)
		}
	}
}

func TestValidatorHardening_MergeSchemaQualifiedTarget(t *testing.T) {
	schemas := map[string]*storage.TableSchema{
		"dbo.target": {
			Name: "dbo.target",
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt},
			},
		},
	}
	stmt := &proc.MergeStmt{SQL: "MERGE INTO dbo.target AS t USING src AS s ON t.id = s.id WHEN MATCHED THEN DELETE"}
	if err := validateMergeStmt(stmt, schemas); err != nil {
		t.Fatalf("expected schema-qualified MERGE target to pass, got: %v", err)
	}
}

func TestValidatorHardening_ConstantBoundsNestedExprs(t *testing.T) {
	for _, sql := range []string{
		"SELECT 1 WHERE (1/0) LIKE 'a'",
		"SELECT 1 WHERE (1, 1/0) = (1, 2)",
		"SELECT 1 WHERE (1/0) IS DISTINCT FROM 1",
	} {
		stmt, err := proc.ParseSQL(sql)
		if err != nil {
			t.Fatalf("ParseSQL(%q) failed: %v", sql, err)
		}
		sel := stmt.(*proc.GeneralSelectStmt)
		if err := ValidateQueryAST(sel, nil); err == nil {
			t.Fatalf("expected %q to fail constant domain bounds", sql)
		}
	}
}

func TestValidatorHardening_BatchC(t *testing.T) {
	schemas := map[string]*storage.TableSchema{
		"t1": {
			Name: "t1",
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt},
				{Name: "v", Type: storage.TypeInt},
			},
		},
		"t2": {
			Name: "t2",
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt},
				{Name: "v", Type: storage.TypeVarChar},
			},
		},
	}

	// 1. GROUP BY ordinal referencing a window function must be rejected
	stmt, err := proc.ParseSQL("SELECT ROW_NUMBER() OVER (ORDER BY id) AS rn FROM t1 GROUP BY 1")
	if err != nil {
		t.Fatalf("ParseSQL failed: %v", err)
	}
	if err := ValidateQueryAST(stmt.(*proc.GeneralSelectStmt), schemas); err == nil {
		t.Fatalf("expected GROUP BY 1 referencing window function to fail")
	}

	// 2. Qualified column in isNumericExpr must respect table qualifier
	scope := NewTableScope()
	_ = scope.Register("t1", "t1", schemas["t1"])
	_ = scope.Register("t2", "t2", schemas["t2"])
	if !scope.isNumericExpr(&proc.ColumnRefExpr{Name: "t1.v"}) {
		t.Errorf("expected t1.v to be numeric")
	}
	if scope.isNumericExpr(&proc.ColumnRefExpr{Name: "t2.v"}) {
		t.Errorf("expected t2.v (varchar) not to be misclassified as numeric")
	}

	// 3. Tuple IN with SELECT * wildcard must expand arity accurately
	stmtTuple, err := proc.ParseSQL("SELECT id FROM t1 WHERE (id, v) IN (SELECT * FROM t1)")
	if err != nil {
		t.Fatalf("ParseSQL tuple IN failed: %v", err)
	}
	if err := ValidateQueryAST(stmtTuple.(*proc.GeneralSelectStmt), schemas); err != nil {
		t.Fatalf("expected (id, v) IN (SELECT * FROM t1) to pass arity check, got: %v", err)
	}
}
