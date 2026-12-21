package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestRegression_ValidatorBatchA_E2E(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE tgt (id INT PRIMARY KEY, val VARCHAR(50));
		CREATE TABLE src (id INT PRIMARY KEY, val VARCHAR(50));
		INSERT INTO src VALUES (1, 'from_src'), (2, 'new_row');
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// 1. ValidateInsertValueExpr quote-wrapped compound expression must be rejected
	if _, err := coord.ExecuteSQL(`INSERT INTO tgt VALUES (1, 'a' + ghost_col + 'b');`); err == nil {
		t.Fatal("expected INSERT with quote-wrapped ghost_col expression to fail")
	}

	// Valid string literals must still pass
	if _, err := coord.ExecuteSQL(`INSERT INTO tgt VALUES (1, 'initial'), (3, N'n_literal');`); err != nil {
		t.Fatalf("valid INSERT literals failed: %v", err)
	}

	// 2. Cyclic alias in INSERT ... SELECT ... HAVING must fail cleanly without stack overflow
	if _, err := coord.ExecuteSQL(`INSERT INTO tgt SELECT 4, x + 1 AS x FROM src HAVING x > 0;`); err == nil {
		t.Fatal("expected cyclic alias in INSERT ... SELECT ... HAVING to fail")
	}

	// 3. Schema-qualified MERGE INTO dbo.tgt must succeed
	if _, err := coord.ExecuteSQL(`
		MERGE INTO dbo.tgt AS t
		USING src AS s ON t.id = s.id
		WHEN MATCHED THEN UPDATE SET val = s.val
		WHEN NOT MATCHED THEN INSERT (id, val) VALUES (s.id, s.val);
	`); err != nil {
		t.Fatalf("schema-qualified MERGE INTO dbo.tgt failed: %v", err)
	}

	// 4. Constant domain bounds inside LikeExpr / TupleExpr / IsDistinctExpr in INSERT ... SELECT
	for _, q := range []string{
		`INSERT INTO tgt SELECT 5, 'x' FROM src WHERE (1/0) LIKE 'a';`,
		`INSERT INTO tgt SELECT 5, 'x' FROM src WHERE (1, 1/0) = (1, 2);`,
		`INSERT INTO tgt SELECT 5, 'x' FROM src WHERE (1/0) IS DISTINCT FROM 1;`,
	} {
		if _, err := coord.ExecuteSQL(q); err == nil {
			t.Fatalf("expected constant domain violation %q to fail", q)
		}
	}
}

func TestRegression_DMLValidator_NoSilentBypass_E2E(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE tgt (id INT PRIMARY KEY, val VARCHAR(50));
		CREATE TABLE src (id INT PRIMARY KEY, val VARCHAR(50));
		INSERT INTO tgt VALUES (1, 'a'), (2, 'b');
		INSERT INTO src VALUES (1, 'x'), (2, 'y');
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// 1. DELETE ... JOIN ... must not bypass ValidateDMLTableTarget, ValidateOutputClause, or ValidateQueryAST
	if _, err := coord.ExecuteSQL(`DELETE t FROM sys.tables t JOIN src s ON t.object_id = s.id;`); err == nil {
		t.Fatal("expected DELETE JOIN targeting sys.tables to fail")
	}
	if _, err := coord.ExecuteSQL(`DELETE t FROM tgt t JOIN src s ON t.id = s.id OUTPUT DELETED.ghost_col;`); err == nil {
		t.Fatal("expected DELETE JOIN with invalid OUTPUT column to fail")
	}
	if _, err := coord.ExecuteSQL(`DELETE t FROM tgt t JOIN src s ON t.id = s.id WHERE ghost_col = 1;`); err == nil {
		t.Fatal("expected DELETE JOIN with ghost_col in WHERE to fail")
	}
	if _, err := coord.ExecuteSQL(`DELETE t FROM tgt t JOIN src s ON t.id = s.id WHERE s.id = 2;`); err != nil {
		t.Fatalf("valid DELETE JOIN failed: %v", err)
	}

	// 2. ValidateDMLStatementAST must not silently return nil on malformed DML syntax
	for _, badDML := range []string{
		`INSERT INTO tgt VALUES (10, 'a' ???);`,
		`DELETE FROM tgt WHERE ((1 = 1;`,
	} {
		if err := coord.ValidateDMLStatementAST(badDML, nil); err == nil {
			t.Fatalf("expected malformed DML %q to fail ValidateDMLStatementAST", badDML)
		}
	}

	// Valid vendor dialect DML must still pass
	if _, err := coord.ExecuteSQL(`INSERT INTO tgt (id, val) VALUES (9, 'x') ON CONFLICT (id) DO NOTHING;`); err != nil {
		t.Fatalf("valid ON CONFLICT DO NOTHING failed: %v", err)
	}
}
