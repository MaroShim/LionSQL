package catalog

import (
	"testing"

	"lionsql/pkg/storage/memengine"
)

func TestBatchFinal_Catalog_GetProcedureDeepCopiesSlices(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := New(eng)

	if err := cat.CreateProcedure(&Procedure{
		Name:   "p_deep",
		Params: []ParamDef{{Name: "@x"}},
	}); err != nil {
		t.Fatalf("CreateProcedure: %v", err)
	}

	got1, err := cat.GetProcedure("p_deep")
	if err != nil {
		t.Fatalf("GetProcedure: %v", err)
	}
	got1.Params[0].Name = "@MUTATED"

	got2, err := cat.GetProcedure("p_deep")
	if err != nil {
		t.Fatalf("GetProcedure 2: %v", err)
	}
	if got2.Params[0].Name != "@x" {
		t.Fatalf("expected catalog Params slice to be isolated, got %q", got2.Params[0].Name)
	}
}
