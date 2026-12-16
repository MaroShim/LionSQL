package planner

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestBounds_LiteralAndBracketedIdent(t *testing.T) {
	t.Run("ExtractIndexLeadingColumn_BracketedWithSpace", func(t *testing.T) {
		got := ExtractIndexLeadingColumn("[my col] = 42")
		if got != "my col" {
			t.Fatalf("expected %q, got %q", "my col", got)
		}
	})

	t.Run("ParseIndexCond_EqualsInsideLikeLiteral", func(t *testing.T) {
		schema := &storage.TableSchema{
			Name:    "t",
			Columns: []storage.Column{{Name: "code", Type: storage.TypeVarChar}},
			Indexes: []storage.IndexSchema{{Name: "idx_code", Columns: []string{"code"}}},
		}
		low, high := ParseIndexCond("code LIKE 'a=b'", schema, "idx_code")
		if low != nil || high != nil {
			t.Fatalf("expected nil bounds for LIKE with '=' in literal, got low=%v high=%v", low, high)
		}
	})
}
