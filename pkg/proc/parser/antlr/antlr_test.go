package parser_test

import (
	"testing"

	"lionsql/pkg/proc"
	parser "lionsql/pkg/proc/parser/antlr"
)

func TestParseTSql_ValidQueries(t *testing.T) {
	tests := []struct {
		name string
		sql  string
	}{
		{
			name: "Simple SELECT",
			sql:  "SELECT id, name, balance FROM users WHERE balance > 1000 ORDER BY id DESC;",
		},
		{
			name: "CTE with Window Function",
			sql: `
WITH RankedSalaries AS (
    SELECT emp_id, department_id, salary,
           ROW_NUMBER() OVER(PARTITION BY department_id ORDER BY salary DESC) as rank_num
    FROM employees
)
SELECT emp_id, department_id, salary
FROM RankedSalaries
WHERE rank_num <= 3;
`,
		},
		{
			name: "Complex Joins and Aggregations",
			sql: `
SELECT 
    c.customer_name,
    COUNT(o.order_id) AS total_orders,
    SUM(oi.quantity * oi.unit_price) AS total_spent,
    AVG(oi.unit_price) AS avg_item_price
FROM customers c
INNER JOIN orders o ON c.customer_id = o.customer_id
LEFT JOIN order_items oi ON o.order_id = oi.order_id
WHERE o.order_date >= '2026-01-01'
GROUP BY c.customer_name
HAVING COUNT(o.order_id) > 5
ORDER BY total_spent DESC;
`,
		},
		{
			name: "Stored Procedure with TRY CATCH and Transactions",
			sql: `
CREATE PROCEDURE TransferFunds
    @from_acc INT,
    @to_acc INT,
    @amount DECIMAL(18,2)
AS
BEGIN
    SET NOCOUNT ON;
    BEGIN TRY
        BEGIN TRANSACTION;

        IF (SELECT balance FROM accounts WHERE id = @from_acc) < @amount
        BEGIN
            THROW 50001, 'Insufficient funds', 1;
        END

        UPDATE accounts SET balance = balance - @amount WHERE id = @from_acc;
        UPDATE accounts SET balance = balance + @amount WHERE id = @to_acc;

        COMMIT TRANSACTION;
    END TRY
    BEGIN CATCH
        IF @@TRANCOUNT > 0
            ROLLBACK TRANSACTION;
        THROW;
    END CATCH
END;
`,
		},
		{
			name: "CASE WHEN and Control Flow",
			sql: `
SELECT 
    id, 
    score,
    CASE 
        WHEN score >= 90 THEN 'A'
        WHEN score >= 80 THEN 'B'
        WHEN score >= 70 THEN 'C'
        ELSE 'F'
    END AS grade
FROM student_scores;
`,
		},
		{
			name: "DDL and Constraints",
			sql: `
CREATE TABLE orders (
    order_id INT IDENTITY(1,1) PRIMARY KEY,
    customer_id INT NOT NULL,
    order_date DATETIME DEFAULT GETDATE(),
    status VARCHAR(20) CHECK (status IN ('PENDING', 'COMPLETED', 'CANCELLED')),
    FOREIGN KEY (customer_id) REFERENCES customers(customer_id)
);
`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := parser.ParseTSql(tt.sql)
			if err != nil {
				t.Fatalf("unexpected error parsing %s: %v", tt.name, err)
			}
			if result == nil || result.Tree == nil {
				t.Fatalf("expected non-nil tree for %s", tt.name)
			}
		})
	}
}

func TestParseTSql_SyntaxError(t *testing.T) {
	invalidSql := "SELECT FROM WHERE;"
	result, err := parser.ParseTSql(invalidSql)
	if err == nil {
		t.Fatalf("expected syntax error for invalid SQL, but got nil")
	}
	if len(result.Errors) == 0 {
		t.Fatalf("expected error listener to record syntax errors")
	}
}

func TestBuildProcedure_ANTLRAndCompile(t *testing.T) {
	script := `
CREATE PROCEDURE CalculateBonus
    @emp_id INT,
    @rating INT
AS
BEGIN
    DECLARE @bonus INT;
    SET @bonus = CASE 
        WHEN @rating >= 5 THEN 1000
        WHEN @rating >= 3 THEN 500
        ELSE 100
    END;
    UPDATE accounts SET balance = balance + @bonus WHERE id = @emp_id;
    RETURN @bonus;
END;
`
	plan, err := parser.BuildProcedure(script)
	if err != nil {
		t.Fatalf("BuildProcedure failed: %v", err)
	}

	if plan.Name != "CalculateBonus" {
		t.Errorf("expected procedure name CalculateBonus, got %s", plan.Name)
	}

	prog, err := proc.CompileProcedure(plan)
	if err != nil {
		t.Fatalf("CompileProcedure failed: %v", err)
	}

	if len(prog.Instructions) == 0 {
		t.Fatalf("expected non-empty bytecode instructions")
	}
}

func TestRegression_AUDIT_093_018_AntlrCreateProcedureNeverDropsUnparsedStatements(t *testing.T) {
	// 1. Include vendor clause (WITH RECOMPILE), OUTPUT param, DEFAULT param, and multiple statements
	script := `
CREATE OR ALTER PROCEDURE Audit018Proc
    @id INT,
    @out INT OUTPUT,
    @opt INT = 42
WITH RECOMPILE
AS
BEGIN
    DECLARE @x INT = 10;
    SET @x = @x + @id;
    RETURN @x;
END;
`
	plan, err := parser.BuildProcedure(script)
	if err != nil {
		t.Fatalf("BuildProcedure failed: %v", err)
	}

	// Verify params: OUTPUT flag and DEFAULT expression preservation
	if len(plan.Params) != 3 {
		t.Fatalf("expected 3 params, got %d", len(plan.Params))
	}
	if !plan.Params[1].Output {
		t.Errorf("expected param @out to have Output=true, got false")
	}
	if plan.Params[2].Default == nil {
		t.Errorf("expected param @opt to have non-nil Default expression, got nil")
	}

	blk, ok := plan.Body.(*proc.BlockStmt)
	if !ok || blk == nil || len(blk.Statements) != 3 {
		t.Fatalf("expected all 3 statements in procedure body BlockStmt to be preserved, got %+v", plan.Body)
	}

	// 2. Reject unparsed trailing garbage tokens in statement
	badScript := `
CREATE OR ALTER PROCEDURE Audit018Garbage
    @id INT
WITH RECOMPILE
AS
BEGIN
    SELECT 1 INVALID_GARBAGE_1 INVALID_GARBAGE_2;
END;
`
	if badPlan, err := parser.BuildProcedure(badScript); err == nil {
		t.Fatalf("expected procedure with trailing garbage tokens to fail build, got %+v", badPlan)
	}
}

func TestAlterProcedure_FallbackAutomaticIntegration(t *testing.T) {
	// 1. ALTER PROCEDURE with vendor-specific clause (WITH RECOMPILE)
	alterScript := `
ALTER PROCEDURE UpdateRates
    @rate DECIMAL(18,4)
WITH RECOMPILE
AS
BEGIN
    RETURN 0;
END;
`
	plan, err := proc.Parse(alterScript)
	if err != nil {
		t.Fatalf("proc.Parse(ALTER PROCEDURE) failed: %v", err)
	}
	if !plan.IsAlter {
		t.Errorf("expected plan.IsAlter=true, got false")
	}
	if plan.Name != "UpdateRates" {
		t.Errorf("expected plan.Name='UpdateRates', got %q", plan.Name)
	}

	prog, err := proc.Compile(alterScript)
	if err != nil {
		t.Fatalf("proc.Compile(ALTER PROCEDURE) failed: %v", err)
	}
	if prog == nil || len(prog.Instructions) == 0 {
		t.Fatalf("expected non-empty compiled bytecode for ALTER PROCEDURE")
	}

	// 2. CREATE OR ALTER PROC with vendor-specific clause
	orAlterScript := `
CREATE OR ALTER PROC CalculateBonus
    @emp_id INT
WITH RECOMPILE
AS
BEGIN
    RETURN 100;
END;
`
	planOrAlter, err := proc.Parse(orAlterScript)
	if err != nil {
		t.Fatalf("proc.Parse(CREATE OR ALTER PROC) failed: %v", err)
	}
	if !planOrAlter.OrAlter {
		t.Errorf("expected planOrAlter.OrAlter=true, got false")
	}
	if planOrAlter.Name != "CalculateBonus" {
		t.Errorf("expected planOrAlter.Name='CalculateBonus', got %q", planOrAlter.Name)
	}

	progOrAlter, err := proc.Compile(orAlterScript)
	if err != nil {
		t.Fatalf("proc.Compile(CREATE OR ALTER PROC) failed: %v", err)
	}
	if progOrAlter == nil || len(progOrAlter.Instructions) == 0 {
		t.Fatalf("expected non-empty compiled bytecode for CREATE OR ALTER PROC")
	}
}

func TestBatch3B_ANTLR_UTF8CommentOffset(t *testing.T) {
	script := `-- 한글 주석: 멀티바이트 UTF-8 오프셋 검증용
CREATE PROCEDURE dbo.Utf8ProcTest
    @x INT
WITH RECOMPILE
AS
BEGIN
    DECLARE @y INT = @x + 10;
    SELECT @y AS result;
END;
`
	plan, err := proc.Parse(script)
	if err != nil {
		t.Fatalf("proc.Parse with Korean UTF-8 comment failed: %v", err)
	}
	if plan == nil || plan.Name == "" {
		t.Fatalf("expected valid parsed procedure, got %+v", plan)
	}
}


