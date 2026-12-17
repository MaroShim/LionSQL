package proc

import (
	"testing"
)

func evalTestSQLExpr(t *testing.T, sqlExpr string, row map[string]any) any {
	t.Helper()
	lex := NewLexer(sqlExpr)
	defer ReleaseLexer(lex)
	p := NewParser(lex)
	defer ReleaseParser(p)
	expr := p.ParseExpr()
	if expr == nil || len(p.Errors()) > 0 {
		t.Fatalf("parse %q failed: %v", sqlExpr, p.Errors())
	}
	val, err := EvalRowExpr(expr, row, nil)
	if err != nil {
		t.Fatalf("eval %q failed: %v", sqlExpr, err)
	}
	return val
}

func TestPGArrayOverlapAndQuantified_TDD(t *testing.T) {
	t.Run("ArrayOverlap_True", func(t *testing.T) {
		got := evalTestSQLExpr(t, "ARRAY[1, 2] && ARRAY[2, 3]", nil)
		if got != true {
			t.Fatalf("expected true, got %#v", got)
		}
	})

	t.Run("ArrayOverlap_False", func(t *testing.T) {
		got := evalTestSQLExpr(t, "ARRAY[1, 2] && ARRAY[3, 4]", nil)
		if got != false {
			t.Fatalf("expected false, got %#v", got)
		}
	})

	t.Run("ArrayOverlap_ColumnAndPGText", func(t *testing.T) {
		got := evalTestSQLExpr(t, "tags && ARRAY['go', 'rust']", map[string]any{"tags": "{sql,go}"})
		if got != true {
			t.Fatalf("expected true, got %#v", got)
		}
	})

	t.Run("Any_ArrayLiteral_True", func(t *testing.T) {
		got := evalTestSQLExpr(t, "2 = ANY(ARRAY[1, 2, 3])", nil)
		if got != true {
			t.Fatalf("expected true, got %#v", got)
		}
	})

	t.Run("Any_ArrayLiteral_False", func(t *testing.T) {
		got := evalTestSQLExpr(t, "4 = ANY(ARRAY[1, 2, 3])", nil)
		if got != false {
			t.Fatalf("expected false, got %#v", got)
		}
	})

	t.Run("All_ArrayLiteral_NumericComparison", func(t *testing.T) {
		got := evalTestSQLExpr(t, "5 > ALL(ARRAY[1, 2, 10])", nil)
		if got != false {
			t.Fatalf("expected false for 5 > ALL(ARRAY[1, 2, 10]), got %#v", got)
		}
		got2 := evalTestSQLExpr(t, "20 > ALL(ARRAY[1, 2, 10])", nil)
		if got2 != true {
			t.Fatalf("expected true for 20 > ALL(ARRAY[1, 2, 10]), got %#v", got2)
		}
	})

	t.Run("Any_ArrayLiteral_3VLNull", func(t *testing.T) {
		got := evalTestSQLExpr(t, "2 = ANY(ARRAY[1, NULL])", nil)
		if got != nil {
			t.Fatalf("expected nil (UNKNOWN) for 2 = ANY(ARRAY[1, NULL]), got %#v", got)
		}
	})
}
