package backup

import (
	"bytes"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestBatch4_Restore_DropExistingClearsStaleCatalogObjects(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)

	if err := eng.CreateTable(&storage.TableSchema{
		Name:    "t1",
		Columns: []storage.Column{{Name: "id", Type: storage.TypeInt, PrimaryKey: true}},
	}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	var buf bytes.Buffer
	if _, err := CreateBackup(&buf, eng, cat); err != nil {
		t.Fatalf("CreateBackup: %v", err)
	}

	// Add a stale procedure after backup was taken
	if err := cat.CreateProcedure(&catalog.Procedure{Name: "p_stale", Body: "SELECT 1"}); err != nil {
		t.Fatalf("CreateProcedure: %v", err)
	}

	if _, err := RestoreBackup(bytes.NewReader(buf.Bytes()), eng, cat, RestoreOptions{DropExisting: true}); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}

	if _, err := cat.GetProcedure("p_stale"); err == nil {
		t.Fatalf("expected stale procedure p_stale to be cleared on DropExisting restore")
	}
}
