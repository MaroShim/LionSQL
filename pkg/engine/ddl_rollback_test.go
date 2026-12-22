package engine

import (
	"context"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func execMust(t *testing.T, coord *Coordinator, sessID, sql string) {
	t.Helper()
	if _, err := coord.ExecuteSessionSQLContext(context.Background(), sessID, sql); err != nil {
		t.Fatalf("SQL %q failed: %v", sql, err)
	}
}

func TestTransactionalAlterTableSubActions_Rollback(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	const sess = "ddl_alter_rb"
	execMust(t, coord, sess, "CREATE TABLE p_alter (id INT PRIMARY KEY, code INT UNIQUE);")
	execMust(t, coord, sess, "CREATE TABLE c_alter (id INT PRIMARY KEY, pid INT REFERENCES p_alter(code), val INT DEFAULT 1, note VARCHAR(50));")

	execMust(t, coord, sess, "BEGIN;")
	execMust(t, coord, sess, "ALTER TABLE c_alter ADD CONSTRAINT uq_val UNIQUE (val);")
	execMust(t, coord, sess, "ALTER TABLE c_alter ADD CONSTRAINT chk_val CHECK (val >= 0);")
	execMust(t, coord, sess, "ALTER TABLE c_alter ALTER COLUMN val DROP DEFAULT;")
	execMust(t, coord, sess, "ALTER TABLE c_alter ALTER COLUMN note SET NOT NULL;")
	execMust(t, coord, sess, "ALTER TABLE p_alter DROP COLUMN code CASCADE;")
	execMust(t, coord, sess, "ROLLBACK;")

	cSch, err := eng.GetTable("c_alter")
	if err != nil {
		t.Fatalf("GetTable(c_alter): %v", err)
	}
	if len(cSch.ForeignKeys) != 1 {
		t.Fatalf("expected child FK to be restored after ROLLBACK of DROP COLUMN CASCADE, got %d FKs", len(cSch.ForeignKeys))
	}
	for _, idx := range cSch.Indexes {
		if idx.Name == "uq_val" {
			t.Fatalf("expected uq_val unique index to be rolled back")
		}
	}
	if len(cSch.CheckConstraints) != 0 {
		t.Fatalf("expected chk_val check constraint to be rolled back, got %d", len(cSch.CheckConstraints))
	}
	if col, _, ok := cSch.FindColumn("val"); !ok || col.Default != "1" {
		t.Fatalf("expected val DEFAULT '1' to be restored, got %+v", col)
	}
	if col, _, ok := cSch.FindColumn("note"); !ok || !col.Nullable {
		t.Fatalf("expected note Nullable=true to be restored, got %+v", col)
	}
}

func TestTransactionalDropCascade_Rollback(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	const sess = "ddl_drop_rb"
	execMust(t, coord, sess, "CREATE TABLE parent_rb (id SERIAL PRIMARY KEY, name VARCHAR(50));")
	execMust(t, coord, sess, "CREATE TABLE child_rb (id INT PRIMARY KEY, pid INT REFERENCES parent_rb(id));")

	execMust(t, coord, sess, "BEGIN;")
	execMust(t, coord, sess, "DROP TABLE parent_rb CASCADE;")
	execMust(t, coord, sess, "ROLLBACK;")

	if _, err := eng.GetTable("parent_rb"); err != nil {
		t.Fatalf("expected parent_rb to be restored after ROLLBACK: %v", err)
	}
	cSch, err := eng.GetTable("child_rb")
	if err != nil {
		t.Fatalf("GetTable(child_rb): %v", err)
	}
	if len(cSch.ForeignKeys) != 1 {
		t.Fatalf("expected child_rb FK to parent_rb to be restored after ROLLBACK, got %d FKs", len(cSch.ForeignKeys))
	}
	if _, err := cat.GetSequence("parent_rb_id_seq"); err != nil {
		t.Fatalf("expected SERIAL sequence parent_rb_id_seq to be restored after ROLLBACK: %v", err)
	}
}

func TestTransactionalCatalogObjects_Rollback(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	const sess = "ddl_cat_rb"
	execMust(t, coord, sess, "CREATE TABLE trg_tbl (id INT PRIMARY KEY, v INT);")
	execMust(t, coord, sess, "CREATE TABLE trg_log (msg VARCHAR(50));")
	execMust(t, coord, sess, "CREATE PROCEDURE p_keep AS BEGIN SELECT 1; END;")
	execMust(t, coord, sess, "CREATE FUNCTION f_keep(@x INT) RETURNS INT AS BEGIN RETURN @x + 1; END;")
	execMust(t, coord, sess, "CREATE SEQUENCE seq_keep START WITH 10 INCREMENT BY 5;")
	execMust(t, coord, sess, "CREATE SYNONYM syn_keep FOR trg_tbl;")
	execMust(t, coord, sess, "CREATE TRIGGER tr_test ON trg_tbl AFTER INSERT AS BEGIN INSERT INTO trg_log VALUES ('ins'); END;")

	execMust(t, coord, sess, "BEGIN;")
	execMust(t, coord, sess, "CREATE PROCEDURE p_tmp AS BEGIN SELECT 2; END;")
	execMust(t, coord, sess, "DROP PROCEDURE p_keep;")
	execMust(t, coord, sess, "CREATE FUNCTION f_tmp(@x INT) RETURNS INT AS BEGIN RETURN @x; END;")
	execMust(t, coord, sess, "DROP FUNCTION f_keep;")
	execMust(t, coord, sess, "CREATE SEQUENCE seq_tmp START WITH 1;")
	execMust(t, coord, sess, "ALTER SEQUENCE seq_keep RESTART WITH 999;")
	execMust(t, coord, sess, "DROP SEQUENCE seq_keep;")
	execMust(t, coord, sess, "CREATE SYNONYM syn_tmp FOR trg_tbl;")
	execMust(t, coord, sess, "DROP SYNONYM syn_keep;")
	execMust(t, coord, sess, "CREATE OR REPLACE TRIGGER tr_test ON trg_tbl AFTER UPDATE AS BEGIN INSERT INTO trg_log VALUES ('upd'); END;")
	execMust(t, coord, sess, "ROLLBACK;")

	if _, err := cat.GetProcedure("p_tmp"); err == nil {
		t.Fatal("expected p_tmp procedure to be rolled back")
	}
	if _, err := cat.GetProcedure("p_keep"); err != nil {
		t.Fatalf("expected p_keep procedure to be restored: %v", err)
	}
	if _, err := cat.GetFunction("f_tmp"); err == nil {
		t.Fatal("expected f_tmp function to be rolled back")
	}
	if _, err := cat.GetFunction("f_keep"); err != nil {
		t.Fatalf("expected f_keep function to be restored: %v", err)
	}
	if _, err := cat.GetSequence("seq_tmp"); err == nil {
		t.Fatal("expected seq_tmp sequence to be rolled back")
	}
	seq, err := cat.GetSequence("seq_keep")
	if err != nil {
		t.Fatalf("expected seq_keep sequence to be restored: %v", err)
	}
	if seq.StartWith != 10 {
		t.Fatalf("expected seq_keep StartWith=10 after rollback, got %d", seq.StartWith)
	}
	if _, err := cat.GetSynonym("syn_tmp"); err == nil {
		t.Fatal("expected syn_tmp synonym to be rolled back")
	}
	if _, err := cat.GetSynonym("syn_keep"); err != nil {
		t.Fatalf("expected syn_keep synonym to be restored: %v", err)
	}
	trg, err := cat.GetTrigger("tr_test")
	if err != nil {
		t.Fatalf("expected tr_test trigger to be restored: %v", err)
	}
	if len(trg.Events) != 1 || trg.Events[0] != "INSERT" {
		t.Fatalf("expected tr_test Events=[INSERT] after rollback, got %v", trg.Events)
	}
}
