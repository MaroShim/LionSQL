package proc

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestBuiltin_MSSQLParity_StringEdgeCases(t *testing.T) {
	t.Run("CHARINDEX_EmptyNeedle_ReturnsZero", func(t *testing.T) {
		got, err := evalStringBuiltinWithErr("CHARINDEX", []storage.Value{
			storage.StringValue(""),
			storage.StringValue("abcdef"),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.IsNull || got.IVal != 0 {
			t.Fatalf("CHARINDEX('', 'abcdef') = %+v, want 0", got)
		}
	})

	t.Run("STUFF_NullReplacement_DeletesSlice", func(t *testing.T) {
		got, err := evalStringBuiltinWithErr("STUFF", []storage.Value{
			storage.StringValue("abcdef"),
			storage.IntValue(2),
			storage.IntValue(2),
			storage.NullValue(storage.TypeVarChar),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.IsNull || got.SVal != "adef" {
			t.Fatalf("STUFF('abcdef', 2, 2, NULL) = %+v, want 'adef'", got)
		}
	})

	t.Run("SPACE_Negative_ReturnsNull", func(t *testing.T) {
		got, err := evalStringBuiltinWithErr("SPACE", []storage.Value{storage.IntValue(-1)})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !got.IsNull {
			t.Fatalf("SPACE(-1) = %+v, want NULL", got)
		}
		zero, err := evalStringBuiltinWithErr("SPACE", []storage.Value{storage.IntValue(0)})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if zero.IsNull || zero.SVal != "" {
			t.Fatalf("SPACE(0) = %+v, want ''", zero)
		}
	})

	t.Run("TRANSLATE_LengthMismatch_ReturnsError9828", func(t *testing.T) {
		_, err := evalStringBuiltinWithErr("TRANSLATE", []storage.Value{
			storage.StringValue("abc"),
			storage.StringValue("ab"),
			storage.StringValue("x"),
		})
		if err == nil {
			t.Fatal("TRANSLATE('abc', 'ab', 'x') expected error 9828, got nil")
		}
	})
}
