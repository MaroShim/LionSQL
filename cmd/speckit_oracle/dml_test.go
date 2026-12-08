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
