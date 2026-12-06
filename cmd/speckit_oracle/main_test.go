package main

import (
	"strings"
	"testing"

	"lionsql/pkg/speckit/grammar"
)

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

func TestGeneratePGCreateTableDDLCollateC(t *testing.T) {
	tbl := grammar.TableSchema{
		Name: "sp_pg_0_p",
		Columns: []grammar.ColumnDef{
			{Name: "id", Type: grammar.TypeInt, IsPK: true},
			{Name: "c1", Type: grammar.TypeVarChar, Nullable: true},
			{Name: "c2", Type: grammar.TypeInt, Nullable: false},
		},
	}
	plain := generatePGCreateTableDDL(tbl, false)
	if strings.Contains(plain, `COLLATE "C"`) {
		t.Fatalf("did not expect COLLATE \"C\" when collateC=false, got: %s", plain)
	}
	withCollate := generatePGCreateTableDDL(tbl, true)
	if !strings.Contains(withCollate, `c1 VARCHAR(50) COLLATE "C"`) {
		t.Fatalf("expected VARCHAR(50) COLLATE \"C\" when collateC=true, got: %s", withCollate)
	}
	if strings.Contains(withCollate, `INT COLLATE "C"`) {
		t.Fatalf("did not expect COLLATE \"C\" on INT column, got: %s", withCollate)
	}
}

func TestRowsMatchCIGroupByKey(t *testing.T) {
	if rowsMatch("a|2|255", "A|2|255", false) {
		t.Fatalf("expected strict mismatch when ciFirstCol=false")
	}
	if !rowsMatch("a|2|255", "A|2|255", true) {
		t.Fatalf("expected CI match on group key when ciFirstCol=true")
	}
	if rowsMatch("a|2|255", "A|3|255", true) {
		t.Fatalf("expected mismatch when aggregate count column differs")
	}
	if rowsMatch("NULL|2|255", "null|2|255", true) {
		t.Fatalf("expected mismatch between SQL NULL and string 'null'")
	}
}
