package main

import (
	"math"
	"math/rand"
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
	if rowsMatch(sqlNullSentinel+"|2|255", "NULL|2|255", true) {
		t.Fatalf("expected mismatch between SQL NULL and literal string 'NULL'")
	}
	if rowsMatch(sqlNullSentinel+"|2|255", "null|2|255", true) {
		t.Fatalf("expected mismatch between SQL NULL and string 'null'")
	}
}

func TestPhase2Generators(t *testing.T) {
	// Verify prepared param scenarios cover PG and MSSQL
	for _, isPG := range []bool{true, false} {
		for i := 0; i < 10; i++ {
			rng := rand.New(rand.NewSource(int64(i)))
			ps := genParamScenario(rng, isPG)
			if ps.SQL == "" || len(ps.Args) == 0 {
				t.Fatalf("empty param scenario (isPG=%v, i=%d): %+v", isPG, i, ps)
			}
		}
		ddl := genDDLSchemaEvolutionScenario(1, isPG)
		if len(ddl.Stmts) < 8 || !strings.Contains(ddl.SnapSQL, "ORDER BY id ASC") {
			t.Fatalf("unexpected DDL evolution scenario (isPG=%v): %+v", isPG, ddl)
		}
	}

	tbl := grammar.TableSchema{
		Name: "t_phase2",
		Columns: []grammar.ColumnDef{
			{Name: "id", Type: grammar.TypeInt, IsPK: true},
			{Name: "c1", Type: grammar.TypeVarChar},
		},
	}
	multi := grammar.MultiTableSchema{Primary: tbl}
	for i := 0; i < 12; i++ {
		rng := rand.New(rand.NewSource(int64(i)))
		kPG, qPG, _ := genPGDialectBucket(rng, multi)
		if !strings.HasPrefix(kPG, "PG_") || qPG == "" {
			t.Fatalf("unexpected PG dialect bucket: %s %s", kPG, qPG)
		}
		kMS, qMS, _ := genMSSQLDialectBucket(rng, multi)
		if !strings.HasPrefix(kMS, "MS_") || qMS == "" {
			t.Fatalf("unexpected MSSQL dialect bucket: %s %s", kMS, qMS)
		}
	}
}

func TestRowsMatch_MSSQLPadSpace(t *testing.T) {
	// SQL Server CI + PAD SPACE GROUP BY may return any representative from the equivalence class
	// (e.g., " " vs "", or "ABC  " vs "abc").
	if !rowsMatch(" |5|1235.57", "|5|1235.57", true) {
		t.Fatalf("expected PAD SPACE match when ciFirstCol=true")
	}
	if !rowsMatch("ABC  |2|10", "abc|2|10", true) {
		t.Fatalf("expected CI + PAD SPACE match when ciFirstCol=true")
	}
	// PostgreSQL NO PAD (ciFirstCol=false) must keep trailing spaces distinct.
	if rowsMatch(" |5|1235.57", "|5|1235.57", false) {
		t.Fatalf("expected NO PAD mismatch when ciFirstCol=false")
	}
	// NULL must never match empty/space string even under PAD SPACE.
	if rowsMatch(sqlNullSentinel+"|5|1235.57", " |5|1235.57", true) {
		t.Fatalf("NULL must not match whitespace string")
	}
	// Trailing aggregate columns must still match verbatim.
	if rowsMatch(" |5|1235.57", "|6|1235.57", true) {
		t.Fatalf("different aggregate values must not match")
	}
}

func TestNormFloatPrecision(t *testing.T) {
	a := normFloat(1.23456789)
	b := normFloat(1.23451234)
	if a == b {
		t.Fatalf("normFloat lost precision beyond 4 decimals: %q == %q", a, b)
	}
	if got := normFloat(0.0000123); got == "0" {
		t.Fatalf("normFloat truncated 0.0000123 to 0")
	}
	if got := normFloat(math.Copysign(0, -1)); got != "0" {
		t.Fatalf("expected -0.0 to normalize to 0, got %q", got)
	}
}

func TestNullSentinelDistinction(t *testing.T) {
	if normPGVal(nil) != sqlNullSentinel || normMSVal(nil) != sqlNullSentinel {
		t.Fatalf("expected nil to normalize to sqlNullSentinel")
	}
	if normPGVal("NULL") == sqlNullSentinel || normMSVal("NULL") == sqlNullSentinel {
		t.Fatalf("literal string 'NULL' must not collide with SQL NULL sentinel")
	}
	if rowsMatch(normPGVal(nil), normPGVal("NULL"), false) {
		t.Fatalf("SQL NULL must not match literal string 'NULL'")
	}
}

func TestErrorClassParity(t *testing.T) {
	stats := newDiffStats()
	// Same error class -> bothErr
	stats.record("arith", "SELECT 1/0", queryRes{err: "ERROR: division by zero"}, queryRes{err: "divide by zero error"})
	if stats.bothErr.Load() != 1 || stats.errMismatch.Load() != 0 {
		t.Fatalf("expected same error class to count as bothErr, got bothErr=%d errMismatch=%d",
			stats.bothErr.Load(), stats.errMismatch.Load())
	}
	// Different error classes (div_zero vs syntax) -> errMismatch
	stats.record("arith", "SELECT 1/0", queryRes{err: "ERROR: division by zero"}, queryRes{err: "syntax error near '/'"})
	if stats.errMismatch.Load() != 1 {
		t.Fatalf("expected different error classes to count as errMismatch, got errMismatch=%d",
			stats.errMismatch.Load())
	}
}

func TestRecordDDLStepResult(t *testing.T) {
	stats := newDiffStats()
	if !recordDDLStepResult(stats, "DDL_SchemaEvo", "CREATE TABLE t (id INT)", "", "") {
		t.Fatalf("expected true when both sides succeed")
	}
	if stats.totalOps.Load() != 0 {
		t.Fatalf("expected 0 recorded ops on successful intermediate DDL step")
	}
	if recordDDLStepResult(stats, "DDL_SchemaEvo", "ALTER TABLE t ADD c INT", "", "syntax error") {
		t.Fatalf("expected false when one side fails intermediate DDL")
	}
	if stats.totalOps.Load() != 1 || stats.errMismatch.Load() != 1 {
		t.Fatalf("expected asymmetric intermediate DDL failure to record errMismatch, got total=%d errMismatch=%d",
			stats.totalOps.Load(), stats.errMismatch.Load())
	}
}
