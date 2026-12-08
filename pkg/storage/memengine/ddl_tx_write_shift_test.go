package memengine

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestMemEngine_TxUpdateThenDropMiddleColumnCommit(t *testing.T) {
	eng := New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "users",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "mail_notification", Type: storage.TypeBool, Nullable: false},
			{Name: "status", Type: storage.TypeInt, Nullable: false},
			{Name: "last_login_on", Type: storage.TypeDateTime, Nullable: true},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	// Insert initial row (admin) before the migration tx
	sessInit, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	txInit, err := sessInit.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx init failed: %v", err)
	}
	if err := txInit.InsertRow("users", storage.Row{
		Values: []storage.Value{
			storage.IntValue(1),
			storage.BoolValue(true),
			storage.IntValue(1),
			storage.NullValue(storage.TypeDateTime),
		},
	}); err != nil {
		t.Fatalf("InsertRow failed: %v", err)
	}
	if err := txInit.Commit(); err != nil {
		t.Fatalf("Commit init failed: %v", err)
	}

	// Begin migration transaction: RENAME -> ADD -> UPDATE -> DROP -> COMMIT
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}

	if err := eng.AlterTable("users", func(s *storage.TableSchema) error {
		s.Columns[1].Name = "mail_notification_bool"
		return nil
	}); err != nil {
		t.Fatalf("RENAME COLUMN failed: %v", err)
	}

	if err := eng.AddColumn("users", &storage.Column{
		Name:     "mail_notification_str",
		Type:     storage.TypeVarChar,
		Nullable: false,
		Default:  "''",
	}); err != nil {
		t.Fatalf("ADD COLUMN failed: %v", err)
	}

	// Update buffered in tx under pre-DROP schema (5 columns)
	if err := tx.UpdateRow("users", storage.IntValue(1), storage.Row{
		Values: []storage.Value{
			storage.IntValue(1),
			storage.BoolValue(true),
			storage.IntValue(1),
			storage.NullValue(storage.TypeDateTime),
			storage.StringValue("only_my_events"),
		},
	}); err != nil {
		t.Fatalf("UpdateRow failed: %v", err)
	}

	// Drop middle column while tx still holds buffered row
	if err := eng.AlterTable("users", func(s *storage.TableSchema) error {
		s.Columns = append(s.Columns[:1], s.Columns[2:]...)
		return nil
	}); err != nil {
		t.Fatalf("DROP COLUMN failed: %v", err)
	}

	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit after middle DROP COLUMN failed: %v", err)
	}
}
