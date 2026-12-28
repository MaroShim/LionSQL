package execution

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestEvalSinglePredicate_NotInWithNullAndEvictedHashSet(t *testing.T) {
	schema := &storage.TableSchema{
		Name: "t",
		Columns: []storage.Column{
			{Name: "x", Type: storage.TypeInt},
			{Name: "s", Type: storage.TypeVarChar},
		},
	}
	idx := NewColumnIndexMap(schema, "")
	tup := Tuple{Index: idx, Values: []any{int64(5), "NULL"}}

	// SQL 3VL: 5 NOT IN (1, NULL) is UNKNOWN (false in WHERE)
	if evalSinglePredicate(tup, "x NOT IN (1, NULL)", nil) {
		t.Fatalf("expected 5 NOT IN (1, NULL) to be false under SQL 3VL")
	}

	// Quoted 'NULL' must not match unquoted NULL
	if evalSinglePredicate(tup, "s IN (NULL)", nil) {
		t.Fatalf("expected 'NULL' IN (NULL) to be false")
	}

	// Evicted / missing __subq_hashset_ token must return an explicit error instead of literal compare
	_, err := EvalConditionTupleWithContextErr(tup, "x NOT IN (__subq_hashset_999999999__)", nil, nil)
	if err == nil {
		t.Fatalf("expected error for missing/evicted subquery hashset token, got nil")
	}
}
