package catalog

import (
	"os"
	"path/filepath"
	"testing"

	"lionsql/pkg/storage/memengine"
)

func TestBatch4_Catalog_RegisterRollbackOnPersistError(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := New(eng)

	// Point persistenceDir to a regular file so persistObjectsLocked() fails
	badDir := filepath.Join(t.TempDir(), "not_a_dir")
	if err := os.WriteFile(badDir, []byte("x"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	cat.persistenceDir = badDir

	if err := cat.RegisterProcedure(&Procedure{Name: "p_fail"}); err == nil {
		t.Fatalf("expected persist error on RegisterProcedure")
	}
	if _, err := cat.GetProcedure("p_fail"); err == nil {
		t.Fatalf("expected p_fail NOT to remain in catalog after persist error")
	}

	if err := cat.RegisterFunction(&Function{Name: "f_fail"}); err == nil {
		t.Fatalf("expected persist error on RegisterFunction")
	}
	if _, err := cat.GetFunction("f_fail"); err == nil {
		t.Fatalf("expected f_fail NOT to remain in catalog after persist error")
	}

	if err := cat.RegisterTrigger(&Trigger{Name: "tr_fail", Table: "t1"}); err == nil {
		t.Fatalf("expected persist error on RegisterTrigger")
	}
	if _, err := cat.GetTrigger("tr_fail"); err == nil {
		t.Fatalf("expected tr_fail NOT to remain in catalog after persist error")
	}
}
