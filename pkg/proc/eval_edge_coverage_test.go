package proc

import (
	"errors"
	"math"
	"testing"
	"time"

	"lionsql/pkg/storage"
)

func TestIsInt32Val_Variants(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want bool
	}{
		{"nil", nil, false},
		{"int8", int8(1), true},
		{"int16", int16(1), true},
		{"int32", int32(math.MaxInt32), true},
		{"uint8", uint8(255), true},
		{"uint16", uint16(1000), true},
		{"int_fits", 42, true},
		{"int64_fits", int64(math.MinInt32), true},
		{"int64_overflow", int64(math.MaxInt32) + 1, false},
		{"storage_int32", storage.Value{Type: storage.TypeInt, IVal: 5, Precision: 4}, true},
		{"storage_bigint_prec8", storage.Value{Type: storage.TypeInt, IVal: 5, Precision: 8}, false},
		{"storage_int_default_fits", storage.IntValue(10), true},
		{"storage_int_default_over", storage.IntValue(int64(math.MaxInt32) + 1), false},
		{"string", "123", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsInt32Val(tc.in); got != tc.want {
				t.Fatalf("IsInt32Val(%T(%v)) = %v, want %v", tc.in, tc.in, got, tc.want)
			}
		})
	}
}

func TestCheckDivByZero(t *testing.T) {
	divZero := &BinaryExpr{
		Op:    TokenSlash,
		Left:  &LiteralExpr{Val: storage.IntValue(10)},
		Right: &LiteralExpr{Val: storage.IntValue(0)},
	}
	if err := checkDivByZero(divZero, nil, nil); !errors.Is(err, ErrDivisionByZero) {
		t.Fatalf("expected ErrDivisionByZero for 10/0, got %v", err)
	}

	modZero := &BinaryExpr{
		Op:    TokenPercent,
		Left:  &LiteralExpr{Val: storage.IntValue(10)},
		Right: &LiteralExpr{Val: storage.IntValue(0)},
	}
	if err := checkDivByZero(modZero, nil, nil); !errors.Is(err, ErrDivisionByZero) {
		t.Fatalf("expected ErrDivisionByZero for 10%%0, got %v", err)
	}

	divOk := &BinaryExpr{
		Op:    TokenSlash,
		Left:  &LiteralExpr{Val: storage.IntValue(10)},
		Right: &LiteralExpr{Val: storage.IntValue(2)},
	}
	if err := checkDivByZero(divOk, nil, nil); err != nil {
		t.Fatalf("expected nil for 10/2, got %v", err)
	}

	unaryWrap := &UnaryExpr{Op: TokenMinus, Expr: divZero}
	if err := checkDivByZero(unaryWrap, nil, nil); !errors.Is(err, ErrDivisionByZero) {
		t.Fatalf("expected ErrDivisionByZero inside UnaryExpr, got %v", err)
	}
	if err := checkDivByZero(nil, nil, nil); err != nil {
		t.Fatalf("expected nil for nil expr, got %v", err)
	}
}

func TestEvalDatePartAndDateName_Variants(t *testing.T) {
	ts := time.Date(2026, time.December, 27, 15, 4, 5, 123000000, time.UTC)

	partCases := []struct {
		part string
		want int64
	}{
		{"year", 2026},
		{"quarter", 4},
		{"month", 12},
		{"day", 27},
		{"hour", 15},
		{"minute", 4},
		{"second", 5},
		{"millisecond", 123},
		{"dayofyear", 361},
		{"weekday", 1}, // Sunday in SQL Server (1=Sun)
	}
	for _, tc := range partCases {
		got := evalDatePart(tc.part, ts)
		if got.IsNull || got.IVal != tc.want {
			t.Fatalf("evalDatePart(%q) = %+v, want %d", tc.part, got, tc.want)
		}
	}

	if got := evalDateName("month", ts); got.IsNull || got.SVal != "December" {
		t.Fatalf("evalDateName(month) = %+v, want December", got)
	}
	if got := evalDateName("weekday", ts); got.IsNull || got.SVal != "Sunday" {
		t.Fatalf("evalDateName(weekday) = %+v, want Sunday", got)
	}
	if got := evalDateName("year", ts); got.IsNull || got.SVal != "2026" {
		t.Fatalf("evalDateName(year) = %+v, want 2026", got)
	}
}

func TestReadEscapeString_Lexer(t *testing.T) {
	lex := NewLexer(`E'hello\nworld\t\''`)
	tok := lex.NextToken()
	if tok.Type != TokenString {
		t.Fatalf("expected TokenString, got %v (%q)", tok.Type, tok.Literal)
	}
	if tok.Literal != "hello\nworld\t'" {
		t.Fatalf("unexpected decoded escape string: %q", tok.Literal)
	}
}
