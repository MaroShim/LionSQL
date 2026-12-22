package runtime

import (
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestBatch3A_VMArithmeticPrecisionAndOverflow(t *testing.T) {
	// 1. 1e20 + 1.0 must stay float64, not wrap to math.MinInt64
	sum := storageAdd(storage.FloatValue(1e20), storage.FloatValue(1.0))
	if sum.Type == storage.TypeInt {
		t.Fatalf("expected 1e20 + 1.0 to remain FloatValue, got IntValue(%d)", sum.IVal)
	}

	// 2. End-to-end VM execution: unary minus on 9007199254740993 (> 2^53) must preserve exact precision
	eng := memengine.New()
	defer eng.Close()
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()
	exec := NewExecutor(NewPlanCache())

	parsedPrec, err := proc.Parse("CREATE PROCEDURE p_neg_prec AS BEGIN DECLARE @x BIGINT = 9007199254740993; SELECT -@x AS neg; END")
	if err != nil {
		t.Fatalf("Parse neg prec: %v", err)
	}
	progPrec, err := proc.CompileProcedure(parsedPrec)
	if err != nil {
		t.Fatalf("CompileProcedure neg prec: %v", err)
	}
	resPrec, err := exec.Run(progPrec, "test_neg_prec", nil, sess)
	if err != nil {
		t.Fatalf("Run neg prec: %v", err)
	}
	if got := resPrec.ResultSets[0].Rows[0]["neg"]; got != int64(-9007199254740993) {
		t.Fatalf("expected -9007199254740993, got %T(%v)", got, got)
	}

	// 3. End-to-end VM execution: unary minus on math.MinInt64 must return overflow error
	parsedMin, err := proc.Parse("CREATE PROCEDURE p_neg_min AS BEGIN DECLARE @m BIGINT = -9223372036854775808; SELECT -@m AS neg; END")
	if err != nil {
		t.Fatalf("Parse neg min: %v", err)
	}
	progMin, err := proc.CompileProcedure(parsedMin)
	if err != nil {
		t.Fatalf("CompileProcedure neg min: %v", err)
	}
	if _, err := exec.Run(progMin, "test_neg_min", nil, sess); err == nil {
		t.Fatal("expected unary minus on math.MinInt64 in VM to return arithmetic overflow error")
	}

	// 4. End-to-end VM execution of DECLARE @x BIGINT = 2147483647; SELECT @x + 1 AS res;
	parsed, err := proc.Parse("CREATE PROCEDURE p_bigint AS BEGIN DECLARE @x BIGINT = 2147483647; SELECT @x + 1 AS res; END")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	prog, err := proc.CompileProcedure(parsed)
	if err != nil {
		t.Fatalf("CompileProcedure: %v", err)
	}
	res, err := exec.Run(prog, "test_bigint", nil, sess)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.ResultSets) == 0 || len(res.ResultSets[0].Rows) == 0 {
		t.Fatalf("expected 1 result row, got %+v", res)
	}
	got := res.ResultSets[0].Rows[0]["res"]
	if got != int64(2147483648) {
		t.Fatalf("expected int64(2147483648), got %T(%v)", got, got)
	}
}
