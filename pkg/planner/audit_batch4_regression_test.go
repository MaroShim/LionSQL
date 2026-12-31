package planner

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestAuditBatch4_ParseWhereConditions_SkipsColToCol(t *testing.T) {
	eqs, ranges := ParseWhereConditions("id = other_col AND status = 'open'")
	if _, bad := eqs["id"]; bad {
		t.Fatalf("expected column-to-column predicate 'id = other_col' to be skipped, got eqs=%v", eqs)
	}
	if eqs["status"] != "open" {
		t.Fatalf("expected status='open', got eqs=%v ranges=%v", eqs, ranges)
	}
}

func TestAuditBatch4_ComputeIndexBounds_CompositeSkipsUnresolvedPlaceholder(t *testing.T) {
	schema := &storage.TableSchema{
		Name: "t_comp",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "a", Type: storage.TypeInt},
			{Name: "b", Type: storage.TypeInt},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_ab", Columns: []string{"a", "b"}},
		},
	}
	low, high := ParseIndexCond("a = $1 AND b = 5", schema, "idx_ab")
	if low != nil || high != nil {
		t.Fatalf("expected nil bounds for unresolved placeholder '$1' on leading index col, got low=%v high=%v", low, high)
	}
}

func TestAuditBatch4_ComputeIndexBounds_NoBlindEqFallbackForFunctionCall(t *testing.T) {
	schema := &storage.TableSchema{
		Name: "t_fn",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "name", Type: storage.TypeVarChar},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_name", Columns: []string{"name"}},
		},
	}
	low, high := ParseIndexCond("UPPER(name) = 'ALICE'", schema, "idx_name")
	if low != nil || high != nil {
		t.Fatalf("expected nil bounds for non-sargable UPPER(name) = 'ALICE', got low=%v high=%v", low, high)
	}
}
