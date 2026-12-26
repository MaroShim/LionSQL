package storage

import (
	"errors"
	"math"
	"testing"
)

func TestSecurity_SchemaRowAndIndexSizeOverflow(t *testing.T) {
	overflowPrec := math.MaxInt/2 + 10

	t.Run("FixedRowSize_NCHAR_Overflow", func(t *testing.T) {
		schema := &TableSchema{
			Name: "t_overflow",
			Columns: []Column{
				{Name: "c1", Type: TypeVarChar, RawType: "NCHAR", Precision: overflowPrec, IsFixed: true},
			},
		}
		if err := schema.ValidateRowSize(); !errors.Is(err, ErrInlineRowTooLarge) {
			t.Fatalf("expected ErrInlineRowTooLarge on NCHAR overflow, got %v (FixedRowSize=%d)", err, schema.FixedRowSize())
		}
	})

	t.Run("FixedRowSize_MultiColumn_Overflow", func(t *testing.T) {
		schema := &TableSchema{
			Name: "t_overflow_sum",
			Columns: []Column{
				{Name: "c1", Type: TypeBinary, RawType: "BINARY", Precision: math.MaxInt - 10, IsFixed: true},
				{Name: "c2", Type: TypeBinary, RawType: "BINARY", Precision: 100, IsFixed: true},
			},
		}
		if err := schema.ValidateRowSize(); !errors.Is(err, ErrInlineRowTooLarge) {
			t.Fatalf("expected ErrInlineRowTooLarge on sum overflow, got %v (FixedRowSize=%d)", err, schema.FixedRowSize())
		}
	})

	t.Run("ValidateRowSize_TooManyColumns", func(t *testing.T) {
		cols := make([]Column, MaxColumnsPerTable+1)
		for i := range cols {
			cols[i] = Column{Name: "c" + string(rune('a'+(i%26))) + "_" + intToStr(i), Type: TypeInt}
		}
		schema := &TableSchema{Name: "t_many_cols", Columns: cols}
		if err := schema.ValidateRowSize(); !errors.Is(err, ErrTooManyColumns) {
			t.Fatalf("expected ErrTooManyColumns, got %v", err)
		}
	})

	t.Run("IndexSchema_Validate_NVARCHAR_Overflow", func(t *testing.T) {
		schema := &TableSchema{
			Name: "t_idx_overflow",
			Columns: []Column{
				{Name: "k", Type: TypeVarChar, RawType: "NVARCHAR", Precision: overflowPrec},
			},
		}
		idx := IndexSchema{Name: "idx_k", Columns: []string{"k"}}
		if err := idx.Validate(schema); !errors.Is(err, ErrIndexKeyTooLarge) {
			t.Fatalf("expected ErrIndexKeyTooLarge on NVARCHAR overflow, got %v", err)
		}
	})
}

func TestSecurity_EncodeRowToBuffer_IncrementalMaxRowSize(t *testing.T) {
	schema := &TableSchema{
		Name: "t_big",
		Columns: []Column{
			{Name: "a", Type: TypeVarChar},
		},
	}
	row := Row{Values: []Value{StringValue(string(make([]byte, MaxRowSize+1)))}}
	buf := make([]byte, 0, 64)
	if _, err := EncodeRowToBuffer(schema, row, buf); !errors.Is(err, ErrRowTooLarge) {
		t.Fatalf("expected ErrRowTooLarge, got %v", err)
	}
}

func intToStr(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
