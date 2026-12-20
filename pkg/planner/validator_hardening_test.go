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
