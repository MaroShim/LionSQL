package execution

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestEvalSinglePredicate_OperatorInsideLiteral(t *testing.T) {
	schema := &storage.TableSchema{
		Name:    "t",
		Columns: []storage.Column{{Name: "code", Type: storage.TypeVarChar}},
	}
	idx := NewColumnIndexMap(schema, "")
	tup := Tuple{Index: idx, Values: []any{"a!=b"}}

	if !evalSinglePredicate(tup, "code = 'a!=b'", nil) {
		t.Fatalf("expected code = 'a!=b' to evaluate true")
	}

	tup2 := Tuple{Index: idx, Values: []any{"a=b"}}
	if !evalSinglePredicate(tup2, "code LIKE 'a=b'", nil) {
		t.Fatalf("expected code LIKE 'a=b' to evaluate true")
	}
}
