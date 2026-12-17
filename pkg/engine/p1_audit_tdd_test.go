package engine

import (
	"testing"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestP1_RollbackToSavepoint_TempTable_NoDeadlock(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	done := make(chan error, 1)
	go func() {
		if _, err := coord.ExecuteSessionSQL("s_sp_tmp", "BEGIN"); err != nil {
			done <- err
			return
		}
		if _, err := coord.ExecuteSessionSQL("s_sp_tmp", "SAVEPOINT sp1"); err != nil {
			done <- err
			return
		}
		if _, err := coord.ExecuteSessionSQL("s_sp_tmp", "CREATE TABLE #tmp_sp (id INT PRIMARY KEY, v INT)"); err != nil {
			done <- err
			return
		}
		if _, err := coord.ExecuteSessionSQL("s_sp_tmp", "ROLLBACK TO SAVEPOINT sp1"); err != nil {
			done <- err
			return
		}
		_, err := coord.ExecuteSessionSQL("s_sp_tmp", "COMMIT")
		done <- err
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("DEADLOCK: ROLLBACK TO SAVEPOINT with #temp DDL hung for >2s")
	}
}

func TestP1_ShadowCatalog_SavepointRestore(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	sessID := "s_shadow_sp"
	if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN"); err != nil {
		t.Fatalf("BEGIN failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE t_sc (id INT PRIMARY KEY)"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "SAVEPOINT sp_alter"); err != nil {
		t.Fatalf("SAVEPOINT sp_alter failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "ALTER TABLE t_sc ADD COLUMN extra INT"); err != nil {
		t.Fatalf("ALTER TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "ROLLBACK TO SAVEPOINT sp_alter"); err != nil {
		t.Fatalf("ROLLBACK TO sp_alter failed: %v", err)
	}

	cs, _ := coord.GetOrCreateSession(sessID)
	sch, err := coord.getTable(cs, "t_sc")
	if err != nil || sch == nil {
		t.Fatalf("expected t_sc to exist after ROLLBACK TO sp_alter: %v", err)
	}
	for _, c := range sch.Columns {
		if c.Name == "extra" {
			t.Fatalf("expected t_sc NOT to contain rolled-back column 'extra'")
		}
	}

	if _, err := coord.ExecuteSessionSQL(sessID, "SAVEPOINT sp_drop"); err != nil {
		t.Fatalf("SAVEPOINT sp_drop failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "DROP TABLE t_sc"); err != nil {
		t.Fatalf("DROP TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "ROLLBACK TO SAVEPOINT sp_drop"); err != nil {
		t.Fatalf("ROLLBACK TO sp_drop failed: %v", err)
	}

	if sch2, err2 := coord.getTable(cs, "t_sc"); err2 != nil || sch2 == nil {
		t.Fatalf("expected t_sc to be restored after ROLLBACK TO sp_drop: %v", err2)
	}
	_, _ = coord.ExecuteSessionSQL(sessID, "ROLLBACK")
}

func TestP1_Merge_EnforcesCheckConstraints(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	if _, err := coord.ExecuteSessionSQL("s_merge_chk", "CREATE TABLE inv_chk (id INT PRIMARY KEY, qty INT CHECK (qty > 0))"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("s_merge_chk", "CREATE TABLE inv_src (id INT PRIMARY KEY, qty INT)"); err != nil {
		t.Fatalf("CREATE TABLE src failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("s_merge_chk", "INSERT INTO inv_src VALUES (1, -5)"); err != nil {
		t.Fatalf("INSERT src failed: %v", err)
	}

	_, err := coord.ExecuteSessionSQL("s_merge_chk", `
		MERGE INTO inv_chk AS tgt
		USING inv_src AS src ON tgt.id = src.id
		WHEN MATCHED THEN UPDATE SET qty = src.qty
		WHEN NOT MATCHED THEN INSERT (id, qty) VALUES (src.id, src.qty)
	`)
	if err == nil {
		t.Fatalf("expected CHECK constraint violation on MERGE INSERT with qty=-5, got nil")
	}
}

func TestP1_ExecDelete_BeforeDeleteTriggerFires(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	if _, err := coord.ExecuteSessionSQL("s_del_trig", "CREATE TABLE del_trig_t (id INT PRIMARY KEY, v INT)"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("s_del_trig", "CREATE TABLE del_audit (deleted_id INT PRIMARY KEY)"); err != nil {
		t.Fatalf("CREATE TABLE audit failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("s_del_trig", "INSERT INTO del_trig_t VALUES (1, 10)"); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("s_del_trig", `
		CREATE FUNCTION fn_del_audit() RETURNS TRIGGER AS $$
		BEGIN
			INSERT INTO del_audit VALUES (1);
			RETURN OLD;
		END;
		$$ LANGUAGE plpgsql;
	`); err != nil {
		t.Fatalf("CREATE FUNCTION failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("s_del_trig", `
		CREATE TRIGGER tr_before_del BEFORE DELETE ON del_trig_t
		FOR EACH ROW EXECUTE FUNCTION fn_del_audit();
	`); err != nil {
		t.Fatalf("CREATE TRIGGER failed: %v", err)
	}
	if !coord.HasBeforePGTrigger("del_trig_t", "DELETE") {
		t.Fatalf("expected HasBeforePGTrigger(del_trig_t, DELETE) to be true")
	}
	if coord.HasBeforePGTrigger("del_trig_t", "UPDATE") {
		t.Fatalf("expected HasBeforePGTrigger(del_trig_t, UPDATE) to be false")
	}
	if _, err := coord.ExecuteSessionSQL("s_del_trig", "DELETE FROM del_trig_t WHERE id = 1"); err != nil {
		t.Fatalf("DELETE failed: %v", err)
	}
}
