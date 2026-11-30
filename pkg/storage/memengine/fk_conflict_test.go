package memengine_test

import (
	"errors"
	"testing"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

// TestFault_FK_Parent_PK_Update_vs_Child_Insert verifies T4 from Core DBMS Technical Audit:
// When Tx1 inserts a child row referencing parent PK and holds a shared refLock,
// concurrent Tx2 mutating the parent PK must conflict with ErrSerializationFailure ([RULE:ConflictPrevention]).
func TestFault_FK_Parent_PK_Update_vs_Child_Insert(t *testing.T) {
	tempDir := t.TempDir()
	eng := memengine.New()
	if err := eng.Open(tempDir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	// 1. Create parent table
	parentSchema := &storage.TableSchema{
		Name: "parent_t",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "name", Type: storage.TypeVarChar},
		},
	}
	if err := eng.CreateTable(parentSchema); err != nil {
		t.Fatalf("CreateTable parent failed: %v", err)
	}

	// 2. Create child table with foreign key referencing parent_t(id)
	childSchema := &storage.TableSchema{
		Name: "child_t",
		Columns: []storage.Column{
			{Name: "cid", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "parent_id", Type: storage.TypeInt},
		},
		ForeignKeys: []storage.ForeignKeySchema{
			{
				Name:          "fk_child_parent",
				ChildTable:    "child_t",
				ChildColumns:  []string{"parent_id"},
				ParentTable:   "parent_t",
				ParentColumns: []string{"id"},
				OnDelete:      storage.ActionRestrict,
				OnUpdate:      storage.ActionRestrict,
			},
		},
	}
	if err := eng.CreateTable(childSchema); err != nil {
		t.Fatalf("CreateTable child failed: %v", err)
	}

	sess1, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession 1 failed: %v", err)
	}
	defer sess1.Close()

	// 3. Seed parent row: id=1, name="alice"
	seedTx, err := sess1.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	parentRec := storage.Record{
		"id":   storage.IntValue(1),
		"name": storage.StringValue("alice"),
	}
	if err := seedTx.Insert("parent_t", parentRec); err != nil {
		t.Fatalf("seed insert failed: %v", err)
	}
	if err := seedTx.Commit(); err != nil {
		t.Fatalf("seed commit failed: %v", err)
	}

	// 4. Tx1 (Child Insert): insert child referencing parent_id = 1, but do NOT commit yet
	txChild, err := sess1.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx child failed: %v", err)
	}
	defer txChild.Rollback()

	childRec := storage.Record{
		"cid":       storage.IntValue(100),
		"parent_id": storage.IntValue(1),
	}
	if err := txChild.Insert("child_t", childRec); err != nil {
		t.Fatalf("txChild.Insert failed: %v", err)
	}

	// 5. Tx2 (Parent PK Update): try to mutate parent id=1 to id=999
	sess2, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession 2 failed: %v", err)
	}
	defer sess2.Close()

	txParent, err := sess2.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx parent failed: %v", err)
	}
	defer txParent.Rollback()

	parentUpdated := storage.Record{
		"id":   storage.IntValue(999), // Mutating PK!
		"name": storage.StringValue("alice_renamed"),
	}
	err = txParent.Update("parent_t", storage.IntValue(1), parentUpdated)
	if err == nil {
		t.Fatalf("[T4 DEFECT] Parent PK UPDATE succeeded while child holds shared refLock! Expected ErrSerializationFailure.")
	}

	if !errors.Is(err, storage.ErrSerializationFailure) {
		t.Fatalf("[T4 DEFECT] Unexpected error: got %v, expected ErrSerializationFailure", err)
	}

	t.Logf("[T4 PASS] Parent PK UPDATE was correctly rejected with ErrSerializationFailure: %v", err)
}
