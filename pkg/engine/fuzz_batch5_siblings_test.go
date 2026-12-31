package engine

import (
	"bytes"
	"errors"
	"testing"

	"lionsql/pkg/backup"
	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/storage/wiredtiger"
)

// 1. After BACKUP -> RESTORE, persisted PROCEDURE must execute and persisted TRIGGER must fire on new INSERTs.
func TestFuzzBatch5_1_Restore_TriggerFiresAndProcExecutes(t *testing.T) {
	srcEng := memengine.New()
	srcCat := catalog.New(srcEng)
	srcCoord := NewCoordinator(srcCat, srcEng, Config{})
	defer srcCoord.Close()

	sess := "b5_rest"
	for _, q := range []string{
		"CREATE TABLE b5_t (id INT PRIMARY KEY, v INT);",
		"CREATE TABLE b5_log (lid INT PRIMARY KEY, val INT);",
		"CREATE PROCEDURE b5_add @x INT AS BEGIN SET NOCOUNT ON; SELECT @x + 100 AS res; END;",
		"CREATE OR REPLACE FUNCTION b5_tf() RETURNS TRIGGER AS $$ BEGIN INSERT INTO b5_log VALUES (NEW.id, NEW.v); RETURN NEW; END; $$ LANGUAGE plpgsql;",
		"CREATE TRIGGER b5_tr AFTER INSERT ON b5_t FOR EACH ROW EXECUTE FUNCTION b5_tf();",
		"INSERT INTO b5_t VALUES (1, 10);",
	} {
		execFuzzMust(t, srcCoord, sess, q)
	}

	var buf bytes.Buffer
	if _, err := backup.CreateBackup(&buf, srcEng, srcCat); err != nil {
		t.Fatalf("CreateBackup: %v", err)
	}

	dstEng := memengine.New()
	dstCat := catalog.New(dstEng)
	if _, err := backup.RestoreBackup(&buf, dstEng, dstCat, backup.RestoreOptions{}); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	dstCoord := NewCoordinator(dstCat, dstEng, Config{})
	defer dstCoord.Close()

	// Stored procedure must still be callable after restore.
	rp := execFuzzMust(t, dstCoord, sess, "EXEC b5_add @x = 7;")
	if len(rp.Rows) != 1 || rp.Rows[0]["res"] != int64(107) {
		t.Fatalf("restored procedure EXEC b5_add mismatch: %+v", rp.Rows)
	}

	// Trigger must still fire on new INSERT after restore.
	execFuzzMust(t, dstCoord, sess, "INSERT INTO b5_t VALUES (2, 20);")
	rLog := execFuzzMust(t, dstCoord, sess, "SELECT lid, val FROM b5_log ORDER BY lid ASC;")
	if len(rLog.Rows) != 2 || rLog.Rows[1]["lid"] != int64(2) || rLog.Rows[1]["val"] != int64(20) {
		t.Fatalf("restored trigger did not fire on new INSERT: %+v", rLog.Rows)
	}
}

// 2. PREPARE statement followed by ALTER TABLE (RENAME / DROP COLUMN) and EXECUTE.
func TestFuzzBatch5_2_PrepareThenAlterThenExecute(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b5_prep"
		for _, q := range []string{
			"CREATE TABLE b5_p (id INT PRIMARY KEY, v INT, extra INT);",
			"INSERT INTO b5_p VALUES (1, 10, 99), (2, 20, 88);",
			"PREPARE q_sel AS SELECT id, v FROM b5_p WHERE id = $1;",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		r1 := execFuzzMust(t, coord, sess, "EXECUTE q_sel(1);")
		if len(r1.Rows) != 1 || r1.Rows[0]["v"] != int64(10) {
			t.Fatalf("%s: initial EXECUTE mismatch: %+v", name, r1.Rows)
		}

		// Drop unrelated column: prepared query must still succeed and return v=20.
		execFuzzMust(t, coord, sess, "ALTER TABLE b5_p DROP COLUMN extra;")
		r2 := execFuzzMust(t, coord, sess, "EXECUTE q_sel(2);")
		if len(r2.Rows) != 1 || r2.Rows[0]["v"] != int64(20) {
			t.Fatalf("%s: EXECUTE after DROP unrelated column mismatch: %+v", name, r2.Rows)
		}

		// Rename referenced column: EXECUTE must fail cleanly (not panic or return stale data).
		execFuzzMust(t, coord, sess, "ALTER TABLE b5_p RENAME COLUMN v TO v_renamed;")
		if r3, err := coord.ExecuteSessionSQL(sess, "EXECUTE q_sel(1);"); err == nil {
			t.Fatalf("%s: expected error after renaming column referenced by prepared query, got rows=%+v", name, r3.Rows)
		}
	})
}

// 3. WiredTiger >= 10,000 rows DROP COLUMN fail-closed guard preserving row count.
func TestFuzzBatch5_3_WiredTiger_DropColumnRowThresholdGuard(t *testing.T) {
	dir := t.TempDir()
	wt := wiredtiger.New()
	if err := wt.Open(dir); err != nil {
		t.Fatalf("open WT: %v", err)
	}
	defer wt.Close()
	coord := NewCoordinator(catalog.New(wt), wt, Config{})
	defer coord.Close()

	sess := "b5_wt_drop"
	execFuzzMust(t, coord, sess, "CREATE TABLE wt_big (id INT PRIMARY KEY, v INT, extra INT);")

	engSess, err := wt.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer engSess.Close()
	tx, err := engSess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	recs := make([]storage.Record, 0, storage.MaxDropColumnReencodeRows)
	for i := 1; i <= storage.MaxDropColumnReencodeRows; i++ {
		recs = append(recs, storage.Record{
			"id":    storage.IntValue(int64(i)),
			"v":     storage.IntValue(int64(i)),
			"extra": storage.IntValue(1),
		})
	}
	if err := tx.BatchInsert("wt_big", recs); err != nil {
		_ = tx.Rollback()
		t.Fatalf("BatchInsert: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL(sess, "ALTER TABLE wt_big DROP COLUMN extra;"); err == nil || !errors.Is(err, storage.ErrDropColumnTooManyRows) {
		t.Fatalf("expected ErrDropColumnTooManyRows on %d-row WT table, got: %v", storage.MaxDropColumnReencodeRows, err)
	}
	rCnt := execFuzzMust(t, coord, sess, "SELECT COUNT(*) AS cnt FROM wt_big;")
	if len(rCnt.Rows) != 1 || rCnt.Rows[0]["cnt"] != int64(storage.MaxDropColumnReencodeRows) {
		t.Fatalf("WT row count changed after rejected DROP COLUMN: %+v", rCnt.Rows)
	}
}
