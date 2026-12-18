package engine

import (
	"testing"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/wiredtiger"
)

func TestP2_ConvertValue_InvalidNumericStringNotZero(t *testing.T) {
	v := ConvertValue("abc", storage.TypeInt)
	if !v.IsNull && v.Type == storage.TypeInt && v.IVal == 0 {
		t.Fatalf("ConvertValue('abc', TypeInt) silently returned IntValue(0)")
	}
	vf := ConvertValue("abc", storage.TypeReal)
	if !vf.IsNull && vf.Type == storage.TypeReal && vf.FVal == 0 {
		t.Fatalf("ConvertValue('abc', TypeReal) silently returned RealValue(0)")
	}
}

func TestP2_WT_AlterTable_SameCountSchemaDiffReencodes(t *testing.T) {
	dir := t.TempDir()
	eng := wiredtiger.New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("WT Open failed: %v", err)
	}
	defer eng.Close()

	orig := &storage.TableSchema{
		Name: "t_wt_alter",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "a", Type: storage.TypeInt},
		},
	}
	if err := eng.CreateTable(orig); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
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
	if err := tx.Insert("t_wt_alter", storage.Record{"id": storage.IntValue(1), "a": storage.IntValue(42)}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	// Same column count (2 == 2), but column 1 type changed from TypeInt -> TypeVarChar
	if err := eng.AlterTable("t_wt_alter", func(s *storage.TableSchema) error {
		s.Columns[1].Type = storage.TypeVarChar
		return nil
	}); err != nil {
		t.Fatalf("AlterTable failed: %v", err)
	}

	tx2, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx RO: %v", err)
	}
	defer tx2.Rollback()
	rec, err := tx2.Get("t_wt_alter", storage.IntValue(1))
	if err != nil {
		t.Fatalf("Get after AlterTable failed: %v", err)
	}
	if rec["a"].Type != storage.TypeVarChar || rec["a"].SVal != "42" {
		t.Fatalf("expected re-encoded TypeVarChar '42', got %+v", rec["a"])
	}
}
