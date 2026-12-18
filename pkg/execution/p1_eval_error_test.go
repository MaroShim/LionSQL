package execution

import (
	"testing"

	"lionsql/pkg/ast"
	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestEvalTupleExpr_PropagatesError(t *testing.T) {
	// Division by zero inside a binary expression must propagate error (val is error, ok == true)
	expr := &proc.BinaryExpr{
		Left:  &proc.LiteralExpr{Val: storage.IntValue(10)},
		Op:    ast.TokenSlash,
		Right: &proc.LiteralExpr{Val: storage.IntValue(0)},
	}
	tuple := Tuple{
		Schema: &storage.TableSchema{
			Columns: []storage.Column{{Name: "x", Type: storage.TypeInt}},
		},
		Values: []any{int64(1)},
	}

	val, ok := EvalTupleExprWithContext(tuple, expr, nil, nil)
	if !ok {
		t.Fatalf("expected ok=true with error value on division by zero, got ok=false, val=%v", val)
	}
	if _, isErr := val.(error); !isErr {
		t.Fatalf("expected error value on division by zero, got %T (%v)", val, val)
	}
}
