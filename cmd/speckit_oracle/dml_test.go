package main

import (
	"math/rand"
	"strings"
	"testing"

	"lionsql/pkg/speckit/grammar"
)

func TestGenDMLScenario_CoversReturningOutputAndMerge(t *testing.T) {
	tbl := grammar.TableSchema{
		Name: "t_mut",
		Columns: []grammar.ColumnDef{
			{Name: "id", Type: grammar.TypeInt, IsPK: true},
			{Name: "c1", Type: grammar.TypeInt, Nullable: true},
			{Name: "c2", Type: grammar.TypeVarChar, Nullable: true},
		},
	}

	seenPG := map[string]bool{}
	seenMS := map[string]bool{}
	rngPG := rand.New(rand.NewSource(42))
	rngMS := rand.New(rand.NewSource(42))
	var idPG, idMS int64 = 100, 100

	for i := 0; i < 100; i++ {
		sp := genDMLScenario(rngPG, tbl, &idPG, true, samplePGVal)
		seenPG[sp.Kind] = true
		sm := genDMLScenario(rngMS, tbl, &idMS, false, sampleMSVal)
		seenMS[sm.Kind] = true
	}

	for _, k := range []string{"DML_Insert_Returning", "DML_Upsert_OnConflict", "DML_Update_Returning", "DML_Delete_Returning"} {
		if !seenPG[k] {
			t.Fatalf("expected PG DML scenario %q to be generated", k)
		}
	}
	for _, k := range []string{"DML_Insert_Output", "DML_Merge_Upsert", "DML_Update_Output", "DML_Delete_Output"} {
		if !seenMS[k] {
			t.Fatalf("expected MSSQL DML scenario %q to be generated", k)
		}
	}
}

func TestGenParamQueryScenario_Placeholders(t *testing.T) {
	tbl := grammar.TableSchema{
		Name: "t_param",
		Columns: []grammar.ColumnDef{
			{Name: "id", Type: grammar.TypeInt, IsPK: true},
			{Name: "c1", Type: grammar.TypeInt, Nullable: true},
		},
	}
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < 20; i++ {
		_, qPG, argsPG, _ := genParamQueryScenario(rng, tbl, true)
		if !strings.Contains(qPG, "$1") || len(argsPG) == 0 {
			t.Fatalf("expected PG parameterized query with $1 and args, got q=%q args=%v", qPG, argsPG)
		}
		_, qMS, argsMS, _ := genParamQueryScenario(rng, tbl, false)
		if !strings.Contains(qMS, "@p1") || len(argsMS) == 0 {
			t.Fatalf("expected MSSQL parameterized query with @p1 and args, got q=%q args=%v", qMS, argsMS)
		}
	}
}

func TestGenDDLSchemaEvolutionScenario_IncludesRenameColumn(t *testing.T) {
	pg := genDDLSchemaEvolutionScenario(1, true)
	pgJoined := strings.Join(pg.Stmts, "\n")
	for _, want := range []string{"RENAME COLUMN tag TO label", "RENAME COLUMN qty TO amount", "RENAME COLUMN req_note TO req_label", "DROP COLUMN tmp_drop", "CREATE VIEW sp_ddl_vcast_1"} {
		if !strings.Contains(pgJoined, want) {
			t.Fatalf("expected PG DDL_SchemaEvo to include %q, got:\n%s", want, pgJoined)
		}
	}
	if len(pg.ExtraChecks) < 5 {
		t.Fatalf("expected at least 5 PG ExtraChecks, got %d", len(pg.ExtraChecks))
	}
	if !strings.Contains(pg.ReturnSQL, "pid IS NOT NULL AND amount = 8") {
		t.Fatalf("expected PG non-leading composite index query, got %q", pg.ReturnSQL)
	}
	if !strings.Contains(pg.SnapSQL, "label") || !strings.Contains(pg.SnapSQL, "amount") {
		t.Fatalf("expected PG DDL_SchemaEvo snapshot to query 'label' and 'amount', got %q", pg.SnapSQL)
	}

	ms := genDDLSchemaEvolutionScenario(2, false)
	msJoined := strings.Join(ms.Stmts, "\n")
	for _, want := range []string{
		"EXEC sp_rename 'sp_ms_ddl_c_2.tag', 'label', 'COLUMN'",
		"EXEC sp_rename 'sp_ms_ddl_c_2.qty', 'amount', 'COLUMN'",
		"DROP COLUMN tmp_drop",
	} {
		if !strings.Contains(msJoined, want) {
			t.Fatalf("expected MSSQL DDL_SchemaEvo to include %q, got:\n%s", want, msJoined)
		}
	}
	if !strings.Contains(ms.ReturnSQL, "pid IS NOT NULL AND amount = 8") {
		t.Fatalf("expected MSSQL non-leading composite index query, got %q", ms.ReturnSQL)
	}
	if !strings.Contains(ms.SnapSQL, "label") || !strings.Contains(ms.SnapSQL, "amount") {
		t.Fatalf("expected MSSQL DDL_SchemaEvo snapshot to query 'label' and 'amount', got %q", ms.SnapSQL)
	}
}

func TestGenDDLTransactionalRollbackAndGrafanaPatterns(t *testing.T) {
	pgTx := genDDLTransactionalRollbackScenario(1, true)
	pgTxJoined := strings.Join(pgTx.Stmts, "\n")
	for _, want := range []string{"BEGIN;", "ADD COLUMN tx_col", "RENAME COLUMN label TO label_tmp", "ROLLBACK;"} {
		if !strings.Contains(pgTxJoined, want) {
			t.Fatalf("expected PG DDL_TxRollback to include %q, got:\n%s", want, pgTxJoined)
		}
	}
	msTx := genDDLTransactionalRollbackScenario(1, false)
	msTxJoined := strings.Join(msTx.Stmts, "\n")
	for _, want := range []string{"BEGIN TRANSACTION;", "ADD tx_col", "sp_rename 'sp_ms_ddl_c_1.label', 'label_tmp', 'COLUMN'", "ROLLBACK TRANSACTION;"} {
		if !strings.Contains(msTxJoined, want) {
			t.Fatalf("expected MSSQL DDL_TxRollback to include %q, got:\n%s", want, msTxJoined)
		}
	}

	multi := grammar.MultiTableSchema{
		Primary: grammar.TableSchema{
			Name: "t_main",
			Columns: []grammar.ColumnDef{
				{Name: "id", Type: grammar.TypeInt, IsPK: true},
				{Name: "s", Type: grammar.TypeVarChar, Nullable: true},
			},
		},
	}
	rngPG := rand.New(rand.NewSource(42))
	rngMS := rand.New(rand.NewSource(42))
	seenPG := map[string]bool{}
	seenMS := map[string]bool{}
	for i := 0; i < 80; i++ {
		kPG, _, _ := genPGDialectBucket(rngPG, multi)
		seenPG[kPG] = true
		kMS, _, _ := genMSSQLDialectBucket(rngMS, multi)
		seenMS[kMS] = true
	}
	for _, k := range []string{"PG_BigIntCast", "PG_ReservedAlias"} {
		if !seenPG[k] {
			t.Fatalf("expected PG dialect bucket %q to be generated", k)
		}
	}
	for _, k := range []string{"MS_BigIntCast", "MS_ReservedAlias"} {
		if !seenMS[k] {
			t.Fatalf("expected MSSQL dialect bucket %q to be generated", k)
		}
	}
}
