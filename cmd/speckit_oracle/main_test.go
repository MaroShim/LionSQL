package main

import "testing"

func TestCheckGateCriteria(t *testing.T) {
	if err := checkGateCriteria(1000, 980, 5, 2, 98.0, 0.5); err != nil {
		t.Fatalf("expected pass for 98.50%% pass and 0.20%% err_mismatch, got %v", err)
	}
	if err := checkGateCriteria(1000, 970, 5, 2, 98.0, 0.5); err == nil {
		t.Fatalf("expected failure when pass rate 97.50%% < 98.0%%")
	}
	if err := checkGateCriteria(1000, 985, 5, 10, 98.0, 0.5); err == nil {
		t.Fatalf("expected failure when err_mismatch 1.00%% > 0.50%%")
	}
	if err := checkGateCriteria(0, 0, 0, 0, 98.0, 0.5); err == nil {
		t.Fatalf("expected failure when zero operations executed")
	}
}

func TestPrefixMSSQLUnicodeLiterals(t *testing.T) {
	in := `SELECT * FROM t WHERE c1 = 'hello' AND c2 = 'LOB_테스트_🚀' AND c3 = N'한글' AND c4 = 'O''Reilly';`
	want := `SELECT * FROM t WHERE c1 = 'hello' AND c2 = N'LOB_테스트_🚀' AND c3 = N'한글' AND c4 = 'O''Reilly';`
	if got := prefixMSSQLUnicodeLiterals(in); got != want {
		t.Fatalf("prefixMSSQLUnicodeLiterals mismatch:\ngot:  %s\nwant: %s", got, want)
	}
}

func TestNormDecimalStrAndFirstDiff(t *testing.T) {
	if got, ok := normDecimalStr("12.3400"); !ok || got != "12.34" {
		t.Fatalf("expected 12.34, got %q (ok=%v)", got, ok)
	}
	if got, ok := normDecimalStr("-0.00"); !ok || got != "0" {
		t.Fatalf("expected 0, got %q (ok=%v)", got, ok)
	}
	if diff := firstDiff([]string{"a", "b"}, []string{"a", "c"}); diff == "" {
		t.Fatalf("expected non-empty firstDiff")
	}
}
