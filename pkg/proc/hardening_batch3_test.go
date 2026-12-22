package proc

import (
	"math"
	"testing"
	"time"

	"lionsql/pkg/storage"
)

func TestBatch3A_BigintPrecisionAndOverflow(t *testing.T) {
	// 1. parseDeclare must preserve Precision=8 for BIGINT/INT8
	procStmt, err := Parse("CREATE PROCEDURE p_3a_decl AS BEGIN DECLARE @x BIGINT = 2147483647; SELECT @x + 1; END")
	if err != nil {
		t.Fatalf("Parse DECLARE BIGINT: %v", err)
	}
	blk, ok := procStmt.Body.(*BlockStmt)
	if !ok || len(blk.Statements) == 0 {
		t.Fatalf("expected *BlockStmt with statements, got %T", procStmt.Body)
	}
	decl, ok := blk.Statements[0].(*DeclareStmt)
	if !ok {
		t.Fatalf("expected *DeclareStmt, got %T", blk.Statements[0])
	}
	if decl.Precision != 8 {
		t.Fatalf("expected DECLARE @x BIGINT Precision=8, got %d", decl.Precision)
	}

	// 2. Row evaluator unary '-' on MinInt64 must error, and >2^53 must preserve precision
	minExpr, ok := ParseExpr("-m")
	if !ok {
		t.Fatal("ParseExpr failed")
	}
	if _, err := EvalRowExpr(minExpr, map[string]any{"m": int64(math.MinInt64)}, nil); err == nil {
		t.Fatal("expected unary minus on math.MinInt64 to return overflow error")
	}

	precExpr, ok := ParseExpr("-9007199254740993")
	if !ok {
		t.Fatal("ParseExpr failed")
	}
	v, err := EvalRowExpr(precExpr, nil, nil)
	if err != nil {
		t.Fatalf("unary minus on 9007199254740993 failed: %v", err)
	}
	if iv, ok := v.(int64); !ok || iv != -9007199254740993 {
		t.Fatalf("expected -9007199254740993 int64, got %T(%v)", v, v)
	}

	// 3. SQUARE(3037000500) must not wrap around 64-bit int
	sq := evalMathBuiltin("SQUARE", []storage.Value{storage.IntValue(3037000500)})
	if sq.Type == storage.TypeInt && sq.IVal < 0 {
		t.Fatalf("SQUARE(3037000500) wrapped around to negative int64: %d", sq.IVal)
	}

	// 4. CEILING(1e20) must not wrap to math.MinInt64
	ceilVal := evalMathBuiltin("CEILING", []storage.Value{storage.FloatValue(1e20)})
	if ceilVal.Type == storage.TypeInt && ceilVal.IVal == math.MinInt64 {
		t.Fatalf("CEILING(1e20) wrapped around to math.MinInt64")
	}

	// 5. DATEADD(hour, 10000000, ...) must fail instead of wrapping time.Duration
	if _, ok := evalDateAdd("hour", 10000000, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)); ok {
		t.Fatal("expected evalDateAdd(hour, 10000000) to fail on time.Duration overflow")
	}
}

func TestBatch3B_ParserPrecedenceAndConstructs(t *testing.T) {
	// 1. Bitwise operators must bind tighter than = and <>
	e1, ok := ParseExpr("a & 4 = 4")
	if !ok {
		t.Fatal("ParseExpr(a & 4 = 4) failed")
	}
	b1, ok := e1.(*BinaryExpr)
	if !ok || b1.Op != TokenEq {
		t.Fatalf("expected top-level '=' for 'a & 4 = 4', got %+v", e1)
	}
	e2, ok := ParseExpr("a | 1 <> 0")
	if !ok {
		t.Fatal("ParseExpr(a | 1 <> 0) failed")
	}
	b2, ok := e2.(*BinaryExpr)
	if !ok || b2.Op != TokenNeq {
		t.Fatalf("expected top-level '<>' for 'a | 1 <> 0', got %+v", e2)
	}

	// 2. SELECT x INTO @v WHERE 1 = 0 (no FROM) and compound WHERE
	p1, err := Parse("CREATE PROCEDURE p_si1 AS BEGIN DECLARE @v INT; SELECT 42 INTO @v WHERE 1 = 0; END")
	if err != nil {
		t.Fatalf("Parse SELECT INTO without FROM failed: %v", err)
	}
	blk1 := p1.Body.(*BlockStmt)
	si1, ok := blk1.Statements[1].(*SelectIntoStmt)
	if !ok || si1.Table != "" || si1.WhereVal == nil {
		t.Fatalf("expected SelectIntoStmt with empty Table and non-nil WhereVal, got %+v", blk1.Statements[1])
	}

	p2, err := Parse("CREATE PROCEDURE p_si2 AS BEGIN DECLARE @b INT; SELECT bal INTO @b FROM acc WHERE id = 1 AND active = 1; END")
	if err != nil {
		t.Fatalf("Parse SELECT INTO compound WHERE failed: %v", err)
	}
	blk2 := p2.Body.(*BlockStmt)
	si2 := blk2.Statements[1].(*SelectIntoStmt)
	if si2.WhereCol != "" {
		if bin, isBin := si2.WhereVal.(*BinaryExpr); !isBin || bin.Op != TokenAnd {
			t.Fatalf("expected compound AND preserved in WhereVal, got WhereCol=%q WhereVal=%v", si2.WhereCol, si2.WhereVal)
		}
	}

	// 3. TRIM('a' || 'b' FROM col) multi-token cutset
	trimExpr, ok := ParseExpr("TRIM('a' || 'b' FROM col)")
	if !ok {
		t.Fatal("ParseExpr(TRIM multi-token cutset) failed")
	}
	fn, ok := trimExpr.(*FunctionCallExpr)
	if !ok || fn.Name != "TRIM" || len(fn.Args) != 2 {
		t.Fatalf("expected TRIM(cutset, source) with 2 args, got %+v", trimExpr)
	}

	// 4. CREATE INDEX idx ON t (LOWER(name), id) multi-expression
	idxAny, err := NewParser(NewLexer("CREATE INDEX idx_multi ON t (LOWER(name), id)")).ParseSQLStatement()
	if err != nil {
		t.Fatalf("ParseCreateIndex multi-expr failed: %v", err)
	}
	idxStmt := idxAny.(*CreateIndexStmt)
	if len(idxStmt.Columns) != 2 {
		t.Fatalf("expected 2 index columns for (LOWER(name), id), got %v", idxStmt.Columns)
	}

	// 5. Unclosed E'...' must emit TokenIllegal
	lx := NewLexer("SELECT E'unclosed")
	foundIllegal := false
	for {
		tok := lx.NextToken()
		if tok.Type == TokenIllegal {
			foundIllegal = true
			break
		}
		if tok.Type == TokenEOF {
			break
		}
	}
	if !foundIllegal {
		t.Fatal("expected TokenIllegal for unclosed E'unclosed escape string")
	}
}
