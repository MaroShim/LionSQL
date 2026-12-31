package ast

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestCastExpr_String_PreservesMAX(t *testing.T) {
	e := &CastExpr{
		Expr:       &ColumnRefExpr{Name: "x"},
		TargetType: storage.TypeVarChar,
		Precision:  -1,
	}
	want := "CAST(x AS VARCHAR(MAX))"
	if got := e.String(); got != want {
		t.Fatalf("CastExpr.String() = %q, want %q", got, want)
	}
}
