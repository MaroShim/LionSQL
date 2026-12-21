package planner

import (
	"math"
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

	// 4. INSERT VALUES and UPDATE SET constant domain bounds (1/0) must be rejected
	for _, dmlSQL := range []string{
		"INSERT INTO t1 VALUES (1, 1/0)",
		"UPDATE t1 SET v = 1/0 WHERE id = 1",
	} {
		dmlStmt, err := proc.ParseSQL(dmlSQL)
		if err != nil {
			t.Fatalf("ParseSQL(%q) failed: %v", dmlSQL, err)
		}
		if err := ValidateDMLStmt(dmlStmt, schemas); err == nil {
			t.Fatalf("expected %q to fail constant domain bounds in ValidateDMLStmt", dmlSQL)
		}
	}

	// 5. RegisterWithOpen must not overwrite bare table entry on dbo.users JOIN public.users
	s1 := &storage.TableSchema{Name: "dbo.users", Columns: []storage.Column{{Name: "a", Type: storage.TypeInt}}}
	s2 := &storage.TableSchema{Name: "public.users", Columns: []storage.Column{{Name: "b", Type: storage.TypeInt}}}
	multiScope := NewTableScope()
	if err := multiScope.Register("dbo.users", "", s1); err != nil {
		t.Fatalf("Register dbo.users failed: %v", err)
	}
	if err := multiScope.Register("public.users", "", s2); err != nil {
		t.Fatalf("Register public.users failed: %v", err)
	}
	if multiScope.schemas["users"] != s1 {
		t.Fatalf("expected bare 'users' schema to preserve first registered dbo.users, got %v", multiScope.schemas["users"])
	}
	if multiScope.schemas["dbo.users"] != s1 || multiScope.schemas["public.users"] != s2 {
		t.Fatalf("expected qualified dbo.users and public.users schemas to coexist")
	}

	// 6. CROSS join estimated rows must saturate at math.MaxInt64 on overflow
	leftNode := &PlanNode{EstimatedRows: 1 << 40}
	rightStats := map[string]*TableStats{"t2": {RowCount: 1 << 40}}
	_, estRows := buildSingleJoinNode(leftNode, 1<<40, &JoinInfo{Type: "CROSS", Table: "t2"}, schemas, rightStats, nil, &QueryInfo{})
	if estRows != math.MaxInt64 {
		t.Fatalf("expected CROSS join overflow to saturate at math.MaxInt64, got %d", estRows)
	}

	// 7. Additional planner validation coverage: ORDER BY out-of-range ordinal, GROUP BY aggregate, DELETE unknown col
	for _, badSQL := range []string{
		"SELECT id FROM t1 GROUP BY 99",
		"SELECT COUNT(*) FROM t1 GROUP BY COUNT(*)",
		"SELECT id FROM t1 HAVING missing_col > 0",
	} {
		s, err := proc.ParseSQL(badSQL)
		if err != nil {
			t.Fatalf("ParseSQL(%q) failed: %v", badSQL, err)
		}
		if err := ValidateQueryAST(s.(*proc.GeneralSelectStmt), schemas); err == nil {
			t.Fatalf("expected %q to fail ValidateQueryAST", badSQL)
		}
	}
	delStmt, err := proc.ParseSQL("DELETE FROM t1 WHERE missing_col = 1")
	if err != nil {
		t.Fatalf("ParseSQL DELETE failed: %v", err)
	}
	if err := ValidateDMLStmt(delStmt, schemas); err == nil {
		t.Fatalf("expected DELETE referencing missing_col to fail ValidateDMLStmt")
	}
}
