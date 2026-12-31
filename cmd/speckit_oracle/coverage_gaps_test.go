package main

import (
	"math/big"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"lionsql/pkg/speckit/grammar"
)

func TestBuildDQLIndexDDLs(t *testing.T) {
	tbl := grammar.TableSchema{
		Name: "sp_pg_0_p",
		Columns: []grammar.ColumnDef{
			{Name: "id", Type: grammar.TypeInt, IsPK: true},
			{Name: "c1", Type: grammar.TypeInt, Nullable: true},
			{Name: "c2", Type: grammar.TypeVarChar, Nullable: true},
		},
	}
	rng := rand.New(rand.NewSource(11))
	ddls := buildDQLIndexDDLs(rng, tbl)
	if len(ddls) < 1 || len(ddls) > 2 {
		t.Fatalf("expected 1..2 index DDLs, got %d: %v", len(ddls), ddls)
	}
	for _, ddl := range ddls {
		if !strings.HasPrefix(ddl, "CREATE INDEX idx_sp_pg_0_p_") {
			t.Fatalf("unexpected index DDL: %s", ddl)
		}
	}
}

func TestGenRandomizedDDLScenario_CoversAllKinds(t *testing.T) {
	for _, isPG := range []bool{true, false} {
		rng := rand.New(rand.NewSource(99))
		seen := map[string]bool{}
		for i := 0; i < 60; i++ {
			s := genRandomizedDDLScenario(rng, 1, isPG)
			seen[s.Kind] = true
			if len(s.Stmts) == 0 || s.SnapSQL == "" {
				t.Fatalf("empty scenario (isPG=%v): %+v", isPG, s)
			}
		}
		for _, want := range []string{
			"DDL_RenameTable",
			"DDL_AlterColumn",
			"DDL_DropCreateIndex",
			"DDL_AddDropConstraint",
			"DDL_TruncateIdentity",
		} {
			if !seen[want] {
				t.Fatalf("missing randomized DDL kind %q (isPG=%v)", want, isPG)
			}
		}
	}
}

func TestGenDMLScenario_CoversNewVariants(t *testing.T) {
	tbl := grammar.TableSchema{
		Name: "t_mut2",
		Columns: []grammar.ColumnDef{
			{Name: "id", Type: grammar.TypeInt, IsPK: true},
			{Name: "c1", Type: grammar.TypeInt, Nullable: true},
			{Name: "c2", Type: grammar.TypeVarChar, Nullable: true},
		},
	}
	rng := rand.New(rand.NewSource(123))
	seen := map[string]bool{}
	var nextID int64 = 200
	for i := 0; i < 200; i++ {
		s := genDMLScenario(rng, tbl, &nextID, true, samplePGVal)
		seen[s.Kind] = true
	}
	for _, want := range []string{
		"DML_MultiRow_Update",
		"Tx_NestedSavepoint",
		"Tx_Savepoint_DDL",
		"DML_Insert_Select",
		"DML_Update_PK",
		"DML_Update_From",
		"DML_Delete_Using",
	} {
		if !seen[want] {
			t.Fatalf("missing new DML/Tx scenario %q", want)
		}
	}
}

func TestGenConcurrencyAndProgrammabilityAndNamespace(t *testing.T) {
	for _, isPG := range []bool{true, false} {
		c := genConcurrencyScenario(3, isPG)
		if c.Kind != "Conc_WriteConflict" || len(c.SessAStmts) == 0 || len(c.SessBStmts) == 0 || c.SnapSQL == "" {
			t.Fatalf("invalid concurrency scenario (isPG=%v): %+v", isPG, c)
		}
		ns := genNamespaceScenario(3, isPG)
		if len(ns.Stmts) == 0 || ns.SnapSQL == "" {
			t.Fatalf("invalid namespace scenario (isPG=%v): %+v", isPG, ns)
		}
		rng := rand.New(rand.NewSource(5))
		seen := map[string]bool{}
		for i := 0; i < 30; i++ {
			p := genProgrammabilityScenario(rng, 3, isPG)
			seen[p.Kind] = true
			if len(p.Stmts) == 0 || p.SnapSQL == "" {
				t.Fatalf("invalid programmability scenario (isPG=%v): %+v", isPG, p)
			}
		}
		if isPG && (!seen["Prog_Function"] || !seen["Prog_Trigger"]) {
			t.Fatalf("expected PG Prog_Function and Prog_Trigger, got %v", seen)
		}
		if !isPG && (!seen["Prog_Procedure"] || !seen["Prog_Trigger"] || !seen["Prog_Cursor"]) {
			t.Fatalf("expected MSSQL Prog_Procedure/Trigger/Cursor, got %v", seen)
		}
	}
}

func TestStrictComparatorsPreserveWidthNumericAndMicros(t *testing.T) {
	if normPGValStrict(int32(42)) == normPGValStrict(int64(42)) {
		t.Fatalf("strict PG comparator must distinguish int32 and int64")
	}
	if normMSValStrict(int32(42)) == normMSValStrict(int64(42)) {
		t.Fatalf("strict MSSQL comparator must distinguish int32 and int64")
	}
	n := pgtype.Numeric{Int: big.NewInt(123456789012345678), Exp: -4, Valid: true}
	if got := formatPGNumericExact(n); got != "12345678901234.5678" {
		t.Fatalf("expected exact numeric 12345678901234.5678, got %q", got)
	}
	ts := time.Date(2026, 12, 31, 16, 30, 1, 123456000, time.UTC)
	if !strings.Contains(normPGValStrict(ts), ".123456Z") {
		t.Fatalf("expected microsecond precision in strict PG timestamp, got %q", normPGValStrict(ts))
	}
	if !strings.Contains(normMSValStrict(ts), ".123456Z") {
		t.Fatalf("expected microsecond precision in strict MSSQL timestamp, got %q", normMSValStrict(ts))
	}
}

func TestBuildReopenSnapshotSQLs(t *testing.T) {
	pgChecks := buildReopenSnapshotSQLs(4, true)
	msChecks := buildReopenSnapshotSQLs(4, false)
	if len(pgChecks) != 4 || len(msChecks) != 4 {
		t.Fatalf("expected 4 checks each, got pg=%d ms=%d", len(pgChecks), len(msChecks))
	}
	if !strings.Contains(pgChecks[0].SQL, "sp_pg_0_mut") || !strings.Contains(msChecks[3].SQL, "sp_ms_3_mut") {
		t.Fatalf("unexpected reopen snapshot SQLs: pg=%+v ms=%+v", pgChecks[0], msChecks[3])
	}
}
