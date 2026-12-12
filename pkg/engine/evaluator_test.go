package engine

import (
	"fmt"
	"strings"
	"testing"

	"lionsql/pkg/storage"
)

func TestEvaluator_EvalBinaryOp_Integer(t *testing.T) {
	v1 := storage.IntValue(10)
	v2 := storage.IntValue(3)

	// Add
	res, err := EvalBinaryOp('+', v1, v2, storage.TypeInt)
	if err != nil || res.IVal != 13 {
		t.Fatalf("expected 10 + 3 = 13, got %v (err: %v)", res, err)
	}

	// Sub
	res, err = EvalBinaryOp('-', v1, v2, storage.TypeInt)
	if err != nil || res.IVal != 7 {
		t.Fatalf("expected 10 - 3 = 7, got %v (err: %v)", res, err)
	}

	// Mul
	res, err = EvalBinaryOp('*', v1, v2, storage.TypeInt)
	if err != nil || res.IVal != 30 {
		t.Fatalf("expected 10 * 3 = 30, got %v (err: %v)", res, err)
	}

	// Div
	res, err = EvalBinaryOp('/', v1, v2, storage.TypeInt)
	if err != nil || res.IVal != 3 {
		t.Fatalf("expected 10 / 3 = 3, got %v (err: %v)", res, err)
	}

	// Mod
	res, err = EvalBinaryOp('%', v1, v2, storage.TypeInt)
	if err != nil || res.IVal != 1 {
		t.Fatalf("expected 10 %% 3 = 1, got %v (err: %v)", res, err)
	}
}

func TestEvaluator_EvalBinaryOp_FloatAndDecimal(t *testing.T) {
	v1 := storage.FloatValue(10.5)
	v2 := storage.FloatValue(2.5)

	res, err := EvalBinaryOp('+', v1, v2, storage.TypeFloat)
	if err != nil || res.FVal != 13.0 {
		t.Fatalf("expected 10.5 + 2.5 = 13.0, got %v (err: %v)", res, err)
	}

	res, err = EvalBinaryOp('/', v1, v2, storage.TypeFloat)
	if err != nil || res.FVal != 4.2 {
		t.Fatalf("expected 10.5 / 2.5 = 4.2, got %v (err: %v)", res, err)
	}

	// Decimal
	d1 := storage.DecimalValue("100.50")
	d2 := storage.DecimalValue("0.50")
	dRes, err := EvalBinaryOp('+', d1, d2, storage.TypeDecimal)
	if err != nil || dRes.Decimal().String() != "101.00" {
		t.Fatalf("expected 100.50 + 0.50 = 101.00, got %v (err: %v)", dRes, err)
	}
}

func TestEvaluator_DivideByZeroGuards(t *testing.T) {
	// 1. Integer divide by 0
	_, err := EvalBinaryOp('/', storage.IntValue(10), storage.IntValue(0), storage.TypeInt)
	if err == nil || !strings.Contains(err.Error(), "divide by zero") {
		t.Fatalf("expected divide by zero error for 10 / 0, got %v", err)
	}

	// 2. Float divide by 0.0
	_, err = EvalBinaryOp('/', storage.FloatValue(10.0), storage.FloatValue(0.0), storage.TypeFloat)
	if err == nil || !strings.Contains(err.Error(), "divide by zero") {
		t.Fatalf("expected divide by zero error for 10.0 / 0.0, got %v", err)
	}

	// 3. Fractional divisor < 1 casting to 0 on TypeInt
	_, err = EvalBinaryOp('/', storage.IntValue(100), storage.FloatValue(0.4), storage.TypeInt)
	if err == nil || !strings.Contains(err.Error(), "divide by zero") {
		t.Fatalf("expected divide by zero error for 100 / 0.4 on TypeInt, got %v", err)
	}
}

func TestEvaluator_CoerceAndCalculate(t *testing.T) {
	// Int + Float -> Float
	res, err := CoerceAndCalculate('+', storage.IntValue(10), storage.FloatValue(2.5))
	if err != nil || res.Type != storage.TypeFloat || res.FVal != 12.5 {
		t.Fatalf("expected Int(10) + Float(2.5) = Float(12.5), got %v (err: %v)", res, err)
	}

	// Float * Int -> Float
	res, err = CoerceAndCalculate('*', storage.FloatValue(3.5), storage.IntValue(2))
	if err != nil || res.Type != storage.TypeFloat || res.FVal != 7.0 {
		t.Fatalf("expected Float(3.5) * Int(2) = Float(7.0), got %v (err: %v)", res, err)
	}
}

func TestEvaluator_EvalUpdateExpr_Integration(t *testing.T) {
	rec := storage.Record{
		"Price": storage.IntValue(100),
		"Rate":  storage.FloatValue(1.5),
	}

	v1, err := EvalUpdateExpr("[Price] + 20", rec, storage.TypeInt)
	if err != nil || v1.IVal != 120 {
		t.Fatalf("expected [Price] + 20 = 120, got %v (err: %v)", v1, err)
	}

	v2, err := EvalUpdateExpr("rate * 2", rec, storage.TypeFloat)
	if err != nil || v2.FVal != 3.0 {
		t.Fatalf("expected rate * 2 = 3.0, got %v (err: %v)", v2, err)
	}
}

func TestEvaluator_EvalUpdateExpr_CaseNullResult(t *testing.T) {
	rec := storage.Record{
		"engine": storage.StringValue("mysql"),
	}
	expr := "CASE WHEN engine IN ('postgres', 'oracle') THEN 'public' ELSE NULL END"
	v, err := EvalUpdateExprWithSubquery(expr, rec, storage.TypeVarChar, nil)
	if err != nil {
		t.Fatalf("EvalUpdateExprWithSubquery failed: %v", err)
	}
	if !v.IsNull {
		t.Fatalf("expected SQL NULL for ELSE NULL branch, got %+v", v)
	}
}

func TestEngine_IndexSelectQualifiedProjection(t *testing.T) {
	coord, sessID := setupTestCoordinatorWithSession(t)
	defer coord.Close()

	if _, err := coord.ExecuteSessionSQL(sessID, `CREATE TABLE report_card (id INT PRIMARY KEY, database_id INT, name VARCHAR(50));`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, `CREATE INDEX idx_rc_db ON report_card (database_id);`); err != nil {
		t.Fatalf("CREATE INDEX failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, `INSERT INTO report_card (id, database_id, name) VALUES (9, 1, 'Revenue');`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}
	res, err := coord.ExecuteSessionSQL(sessID, `SELECT "report_card"."id", "report_card"."name" FROM "report_card" WHERE "database_id" = 1;`)
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["id"] != int64(9) || res.Rows[0]["name"] != "Revenue" {
		t.Fatalf("unexpected rows: %+v (cols: %+v)", res.Rows, res.Columns)
	}
}

func TestEngine_LargeTableGlobalAgg_ParallelGather(t *testing.T) {
	coord, sessID := setupTestCoordinatorWithSession(t)
	defer coord.Close()

	if _, err := coord.ExecuteSessionSQL(sessID, `CREATE TABLE t_big_agg (id INT PRIMARY KEY, val INT);`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	// Insert 1200 rows (>= 1000 threshold for parallel Gather + PartialAgg routing)
	for batch := 0; batch < 12; batch++ {
		var sb strings.Builder
		sb.WriteString("INSERT INTO t_big_agg (id, val) VALUES ")
		for j := 1; j <= 100; j++ {
			id := batch*100 + j
			if j > 1 {
				sb.WriteByte(',')
			}
			if id%10 == 0 {
				sb.WriteString(fmt.Sprintf("(%d, NULL)", id))
			} else {
				sb.WriteString(fmt.Sprintf("(%d, %d)", id, id))
			}
		}
		if _, err := coord.ExecuteSessionSQL(sessID, sb.String()); err != nil {
			t.Fatalf("INSERT batch %d failed: %v", batch, err)
		}
	}
	if _, err := coord.ExecuteSessionSQL(sessID, `ANALYZE t_big_agg;`); err != nil {
		t.Fatalf("ANALYZE failed: %v", err)
	}

	res, err := coord.ExecuteSessionSQL(sessID, `SELECT COUNT(*) AS c_all, COUNT(val) AS c_val, SUM(val) AS s_val, MIN(val) AS min_val, MAX(val) AS max_val FROM t_big_agg WHERE id > 100;`)
	if err != nil {
		t.Fatalf("SELECT agg failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(res.Rows))
	}
	r := res.Rows[0]
	// id 101..1200 => 1100 rows; id%10==0 has 110 NULLs => 990 non-nulls
	// sum(101..1200) - sum(110, 120..1200) = 715550 - 72050 = 643500
	if r["c_all"] != int64(1100) || r["c_val"] != int64(990) || r["s_val"] != int64(643500) || r["min_val"] != int64(101) || r["max_val"] != int64(1199) {
		t.Fatalf("unexpected agg result: %+v", r)
	}
}
