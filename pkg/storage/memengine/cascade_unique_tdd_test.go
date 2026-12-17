package memengine

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestP1_MemEngine_CascadeFailure_RestoresLocalUnique(t *testing.T) {
	eng := New()
	defer eng.Close()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "p_casc",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	}); err != nil {
		t.Fatalf("CreateTable parent: %v", err)
	}
	if err := eng.CreateTable(&storage.TableSchema{
		Name: "c_casc",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "pid", Type: storage.TypeInt},
			{Name: "code", Type: storage.TypeVarChar},
		},
		Indexes: []storage.IndexSchema{
			{Name: "uq_c_code", Columns: []string{"code"}, Unique: true},
		},
		ForeignKeys: []storage.ForeignKeySchema{
			{Name: "fk_c_p", ChildTable: "c_casc", ChildColumns: []string{"pid"}, ParentTable: "p_casc", ParentColumns: []string{"id"}, OnDelete: storage.ActionCascade},
		},
	}); err != nil {
		t.Fatalf("CreateTable child: %v", err)
	}
	if err := eng.CreateTable(&storage.TableSchema{
		Name: "g_casc",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "cid", Type: storage.TypeInt},
		},
		ForeignKeys: []storage.ForeignKeySchema{
			{Name: "fk_g_c", ChildTable: "g_casc", ChildColumns: []string{"cid"}, ParentTable: "c_casc", ParentColumns: []string{"id"}, OnDelete: storage.ActionRestrict},
		},
	}); err != nil {
		t.Fatalf("CreateTable grandchild: %v", err)
	}

	sess0, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess0.Close()
	tx0, err := sess0.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	_ = tx0.Insert("p_casc", storage.Record{"id": storage.IntValue(1)})
	_ = tx0.Insert("c_casc", storage.Record{"id": storage.IntValue(10), "pid": storage.IntValue(1), "code": storage.StringValue("U1")})
	_ = tx0.Insert("g_casc", storage.Record{"id": storage.IntValue(100), "cid": storage.IntValue(10)})
	if err := tx0.Commit(); err != nil {
		t.Fatalf("Commit seed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer tx.Rollback()

	// Deleting parent cascades to child(10) and then hits RESTRICT on grandchild(100), rolling back child(10) deletion.
	if err := tx.Delete("p_casc", storage.IntValue(1)); err == nil {
		t.Fatalf("expected RESTRICT failure on cascading delete")
	}

	// Inserting another child with code="U1" in the same tx MUST still fail with ErrDuplicateKey!
	if err := tx.Insert("c_casc", storage.Record{"id": storage.IntValue(11), "pid": storage.IntValue(1), "code": storage.StringValue("U1")}); err == nil {
		t.Fatalf("expected ErrDuplicateKey for code='U1' after rolled-back cascade, but insert succeeded")
	}
}
