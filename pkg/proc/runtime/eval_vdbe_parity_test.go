package runtime_test

import (
	"fmt"
	"strings"
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/proc/runtime"
	"lionsql/pkg/storage"
)

func normalizeParityVal(v any) string {
	if v == nil {
		return "<nil>"
	}
	if sv, ok := v.(storage.Value); ok {
		if sv.IsNull {
			return "<nil>"
		}
		switch sv.Type {
		case storage.TypeInt:
			return fmt.Sprintf("int:%d", sv.IVal)
		case storage.TypeFloat, storage.TypeReal:
			return fmt.Sprintf("float:%g", sv.FVal)
		case storage.TypeBool:
			return fmt.Sprintf("bool:%t", sv.BVal)
		case storage.TypeDecimal:
			return fmt.Sprintf("dec:%s", sv.Decimal().String())
		default:
			return fmt.Sprintf("str:%s", sv.SVal)
		}
	}
	switch x := v.(type) {
	case int64:
		return fmt.Sprintf("int:%d", x)
	case int:
		return fmt.Sprintf("int:%d", x)
	case float64:
		return fmt.Sprintf("float:%g", x)
	case bool:
		return fmt.Sprintf("bool:%t", x)
	case string:
		return fmt.Sprintf("str:%s", x)
	default:
		return fmt.Sprintf("%T:%v", v, v)
	}
}

// TestEvalVDBEParity_ExpressionsAndCasts guarantees that Row-Eval (proc.EvalRowExpr)
// and the VDBE bytecode VM (runtime.Executor) produce identical results for casts,
// arithmetic, NULL propagation, CASE/COALESCE/NULLIF, and scalar builtins.
func TestEvalVDBEParity_ExpressionsAndCasts(t *testing.T) {
	eng := setupTestDB(t)
	defer eng.Close()
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()
	exec := runtime.NewExecutor(runtime.NewPlanCache())

	cases := []struct {
		name      string
		expr      string
		expectErr bool
	}{
		// Basic casts & NULL preservation
		{name: "cast_str_to_int", expr: `CAST('42' AS INT)`},
		{name: "cast_int_to_varchar", expr: `CAST(123 AS VARCHAR(20))`},
		{name: "cast_int_to_bool", expr: `CAST(1 AS BOOLEAN)`},
		{name: "cast_null_to_int", expr: `CAST(NULL AS INT)`},
		{name: "try_cast_invalid_int", expr: `TRY_CAST('not_a_num' AS INT)`},
		{name: "cast_invalid_int_err", expr: `CAST('not_a_num' AS INT)`, expectErr: true},

		// PostgreSQL ::regnamespace & ::regtype bidirectional casts
		{name: "regnamespace_public_to_oid", expr: `'public'::regnamespace`},
		{name: "regnamespace_dbo_to_oid", expr: `'dbo'::regnamespace`},
		{name: "regnamespace_pg_catalog_to_oid", expr: `'pg_catalog'::regnamespace`},
		{name: "regnamespace_info_schema_to_oid", expr: `'information_schema'::regnamespace`},
		{name: "regnamespace_oid_2200_to_text", expr: `2200::regnamespace::text`},
		{name: "regnamespace_oid_2201_to_text", expr: `2201::regnamespace::text`},
		{name: "regnamespace_null", expr: `NULL::regnamespace`},
		{name: "regtype_bool", expr: `16::regtype::text`},
		{name: "regtype_int", expr: `23::regtype::text`},
		{name: "regtype_text", expr: `25::regtype::text`},
		{name: "regtype_varchar", expr: `1043::regtype::text`},
		{name: "regtype_numeric", expr: `1700::regtype::text`},
		{name: "regtype_uuid", expr: `2950::regtype::text`},
		{name: "regtype_jsonb", expr: `3802::regtype::text`},
		{name: "regtype_unknown_oid", expr: `99999::regtype::text`},
		{name: "regtype_null", expr: `NULL::regtype`},

		// Arithmetic & NULL propagation
		{name: "arith_add", expr: `10 + 5`},
		{name: "arith_sub", expr: `10 - 3`},
		{name: "arith_mul", expr: `6 * 7`},
		{name: "arith_div", expr: `10 / 4`},
		{name: "arith_mod", expr: `10 % 3`},
		{name: "null_prop_add", expr: `NULL + 1`},

		// Conditional & NULL handling
		{name: "case_when", expr: `CASE WHEN 2 > 1 THEN 'yes' ELSE 'no' END`},
		{name: "coalesce", expr: `COALESCE(NULL, NULL, 'fallback')`},
		{name: "nullif_equal", expr: `NULLIF(5, 5)`},
		{name: "nullif_diff", expr: `NULLIF(5, 6)`},

		// Scalar builtins
		{name: "upper", expr: `UPPER('lionsql')`},
		{name: "lower", expr: `LOWER('LIONSQL')`},
		{name: "substring", expr: `SUBSTRING('lionsql', 1, 4)`},
		{name: "abs", expr: `ABS(-42)`},
		{name: "pg_get_expr_val", expr: `PG_GET_EXPR('true', 1)`},
		{name: "pg_get_expr_null", expr: `PG_GET_EXPR(NULL, 1)`},
		{name: "pg_database_size", expr: `PG_DATABASE_SIZE('master')`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// 1. Row-Eval path (proc.EvalRowExpr)
			astExpr := proc.ParseExprLowest(tc.expr)
			if astExpr == nil {
				t.Fatalf("ParseExprLowest(%s) returned nil", tc.expr)
			}
			rowVal, rowErr := proc.EvalRowExpr(astExpr, nil, nil)

			// 2. VDBE VM path (runtime.Executor)
			procSQL := fmt.Sprintf("CREATE PROCEDURE Parity_%s AS BEGIN SELECT %s AS v; END", tc.name, tc.expr)
			prog, err := proc.Compile(procSQL)
			if err != nil {
				t.Fatalf("Compile(%s) failed: %v", tc.expr, err)
			}
			vdbeRes, vdbeErr := exec.Run(prog, prog.Name, nil, sess)

			if tc.expectErr {
				if rowErr == nil || vdbeErr == nil {
					t.Fatalf("expected both evaluators to error for %s, got rowErr=%v vdbeErr=%v", tc.expr, rowErr, vdbeErr)
				}
				return
			}
			if rowErr != nil {
				t.Fatalf("EvalRowExpr(%s) failed: %v", tc.expr, rowErr)
			}
			if vdbeErr != nil {
				t.Fatalf("VDBE(%s) failed: %v", tc.expr, vdbeErr)
			}
			if len(vdbeRes.ResultSets) != 1 || len(vdbeRes.ResultSets[0].Rows) != 1 {
				t.Fatalf("expected 1x1 VDBE result for %s, got %+v", tc.expr, vdbeRes.ResultSets)
			}
			vdbeVal := vdbeRes.ResultSets[0].Rows[0]["v"]
			gotRow := normalizeParityVal(rowVal)
			gotVDBE := normalizeParityVal(vdbeVal)
			if gotRow != gotVDBE {
				t.Fatalf("parity mismatch for %s: EvalRowExpr=%s (%#v) vs VDBE=%s (%#v)",
					tc.expr, gotRow, rowVal, gotVDBE, vdbeVal)
			}
		})
	}
}

// TestVDBE_MigratedProcScenarios preserves the 3 legacy evaluator.go proc_test.go
// scenarios on the production VDBE runtime before removing pkg/proc/evaluator.go.
func TestVDBE_MigratedProcScenarios(t *testing.T) {
	t.Run("banking_transfer_success_and_print", func(t *testing.T) {
		eng := setupTestDB(t)
		defer eng.Close()
		sess, _ := eng.NewSession()
		defer sess.Close()

		script := `
CREATE PROCEDURE TransferFundsParity
    @from INT,
    @to INT,
    @amount INT
AS
BEGIN
    DECLARE @sender_bal INT;
    SELECT balance INTO @sender_bal FROM accounts WHERE id = @from;
    IF @sender_bal < @amount
    BEGIN
        RAISERROR('Insufficient funds', 16, 1);
        RETURN -1;
    END
    UPDATE accounts SET balance = balance - @amount WHERE id = @from;
    UPDATE accounts SET balance = balance + @amount WHERE id = @to;
    PRINT 'Transfer successful';
    RETURN 0;
END`
		prog, err := proc.Compile(script)
		if err != nil {
			t.Fatalf("Compile failed: %v", err)
		}
		res, err := runtime.NewExecutor(runtime.NewPlanCache()).Run(prog, prog.Name, map[string]any{"from": 1, "to": 2, "amount": 300}, sess)
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if res.ReturnValue != int64(0) {
			t.Fatalf("expected return 0, got %v", res.ReturnValue)
		}
		if len(res.Logs) == 0 || res.Logs[0] != "Transfer successful" {
			t.Fatalf("expected print 'Transfer successful', got %v", res.Logs)
		}
		tx, _ := sess.BeginTx(storage.TxOptions{})
		defer tx.Rollback()
		alice, _ := tx.Get("accounts", storage.IntValue(1))
		bob, _ := tx.Get("accounts", storage.IntValue(2))
		if alice["balance"].IVal != 700 || bob["balance"].IVal != 800 {
			t.Fatalf("unexpected balances: alice=%+v bob=%+v", alice, bob)
		}
	})

	t.Run("banking_transfer_rollback_on_raiserror", func(t *testing.T) {
		eng := setupTestDB(t)
		defer eng.Close()
		sess, _ := eng.NewSession()
		defer sess.Close()

		script := `
CREATE PROCEDURE TransferFundsRollbackParity
    @from INT,
    @to INT,
    @amount INT
AS
BEGIN
    DECLARE @sender_bal INT;
    SELECT balance INTO @sender_bal FROM accounts WHERE id = @from;
    IF @sender_bal < @amount
    BEGIN
        RAISERROR('Insufficient funds in sender account', 16, 1);
        RETURN -1;
    END
    UPDATE accounts SET balance = balance - @amount WHERE id = @from;
    UPDATE accounts SET balance = balance + @amount WHERE id = @to;
    RETURN 0;
END`
		prog, err := proc.Compile(script)
		if err != nil {
			t.Fatalf("Compile failed: %v", err)
		}
		_, err = runtime.NewExecutor(runtime.NewPlanCache()).Run(prog, prog.Name, map[string]any{"from": 1, "to": 2, "amount": 2000}, sess)
		if err == nil || !strings.Contains(err.Error(), "Insufficient funds") {
			t.Fatalf("expected Insufficient funds error, got %v", err)
		}
		tx, _ := sess.BeginTx(storage.TxOptions{})
		defer tx.Rollback()
		alice, _ := tx.Get("accounts", storage.IntValue(1))
		bob, _ := tx.Get("accounts", storage.IntValue(2))
		if alice["balance"].IVal != 1000 || bob["balance"].IVal != 500 {
			t.Fatalf("balances mutated on rollback: alice=%+v bob=%+v", alice, bob)
		}
	})

	t.Run("while_loop_factorial_with_plancache", func(t *testing.T) {
		eng := setupTestDB(t)
		defer eng.Close()
		sess, _ := eng.NewSession()
		defer sess.Close()

		script := `
CREATE PROCEDURE ComputeFactorialParity
    @n INT
AS
BEGIN
    DECLARE @res INT;
    DECLARE @i INT;
    SET @res = 1;
    SET @i = 1;
    WHILE @i <= @n
    BEGIN
        SET @res = @res * @i;
        SET @i = @i + 1;
    END
    RETURN @res;
END`
		cache := proc.NewPlanCache()
		if _, err := cache.GetOrCompile(script); err != nil {
			t.Fatalf("GetOrCompile failed: %v", err)
		}
		prog, err := proc.Compile(script)
		if err != nil {
			t.Fatalf("Compile failed: %v", err)
		}
		res, err := runtime.NewExecutor(runtime.NewPlanCache()).Run(prog, prog.Name, map[string]any{"n": 5}, sess)
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if res.ReturnValue != int64(120) {
			t.Fatalf("expected 5! = 120, got %v", res.ReturnValue)
		}
	})
}
