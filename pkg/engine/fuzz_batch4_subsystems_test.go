package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"lionsql/pkg/backup"
	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

// 1. BACKUP -> RESTORE round-trip preserving PK, UNIQUE, composite/partial index, FK, function, trigger, logical DBs
func TestFuzzBatch4_1_BackupRestore_FullObjectsRoundTrip(t *testing.T) {
	srcEng := memengine.New()
	srcCat := catalog.New(srcEng)
	srcCoord := NewCoordinator(srcCat, srcEng, Config{})
	defer srcCoord.Close()

	sess := "b4_bk"
	for _, q := range []string{
		"CREATE TABLE bk_p (id INT PRIMARY KEY, code VARCHAR(20) NOT NULL);",
		"CREATE UNIQUE INDEX idx_bk_p_code ON bk_p (code);",
		"CREATE TABLE bk_c (cid INT PRIMARY KEY, pid INT NOT NULL, active INT NOT NULL, score INT NOT NULL, CONSTRAINT fk_bk FOREIGN KEY (pid) REFERENCES bk_p(id) ON UPDATE CASCADE);",
		"CREATE INDEX idx_bk_c_part ON bk_c (score) WHERE active = 1;",
		"CREATE TABLE bk_log (lid INT PRIMARY KEY, v INT);",
		"CREATE OR REPLACE FUNCTION bk_fn(x INT) RETURNS INT AS $$ BEGIN RETURN x + 5; END; $$ LANGUAGE plpgsql;",
		"CREATE OR REPLACE FUNCTION bk_tf() RETURNS TRIGGER AS $$ BEGIN INSERT INTO bk_log VALUES (NEW.id, 1); RETURN NEW; END; $$ LANGUAGE plpgsql;",
		"CREATE TRIGGER bk_tr AFTER INSERT ON bk_p FOR EACH ROW EXECUTE FUNCTION bk_tf();",
		"INSERT INTO bk_p VALUES (1, 'a'), (2, 'b');",
		"INSERT INTO bk_c VALUES (10, 1, 1, 50), (11, 2, 0, 20);",
		"CREATE DATABASE salesdb;",
		"CREATE TABLE salesdb.dbo.orders (id INT PRIMARY KEY, amt INT);",
		"INSERT INTO salesdb.dbo.orders VALUES (1, 999);",
	} {
		execFuzzMust(t, srcCoord, sess, q)
	}

	var buf bytes.Buffer
	if _, err := backup.CreateBackup(&buf, srcEng, srcCat); err != nil {
		t.Fatalf("CreateBackup failed: %v", err)
	}

	dstEng := memengine.New()
	dstCat := catalog.New(dstEng)
	if _, err := backup.RestoreBackup(&buf, dstEng, dstCat, backup.RestoreOptions{}); err != nil {
		t.Fatalf("RestoreBackup failed: %v", err)
	}
	dstCoord := NewCoordinator(dstCat, dstEng, Config{})
	defer dstCoord.Close()

	rp := execFuzzMust(t, dstCoord, sess, "SELECT id, code FROM bk_p ORDER BY id ASC;")
	if len(rp.Rows) != 2 || rp.Rows[0]["code"] != "a" || rp.Rows[1]["code"] != "b" {
		t.Fatalf("restored bk_p mismatch: %+v", rp.Rows)
	}
	rc := execFuzzMust(t, dstCoord, sess, "SELECT cid, pid FROM bk_c WHERE active = 1;")
	if len(rc.Rows) != 1 || rc.Rows[0]["cid"] != int64(10) {
		t.Fatalf("restored partial index query on bk_c mismatch: %+v", rc.Rows)
	}
	rfn := execFuzzMust(t, dstCoord, sess, "SELECT bk_fn(7) AS r;")
	if len(rfn.Rows) != 1 || rfn.Rows[0]["r"] != int64(12) {
		t.Fatalf("restored function bk_fn(7) mismatch: %+v", rfn.Rows)
	}
	rLog := execFuzzMust(t, dstCoord, sess, "SELECT lid, v FROM bk_log ORDER BY lid ASC;")
	if len(rLog.Rows) != 2 {
		t.Fatalf("restored bk_log mismatch: %+v", rLog.Rows)
	}
	rOrd := execFuzzMust(t, dstCoord, sess, "SELECT id, amt FROM salesdb.dbo.orders ORDER BY id ASC;")
	if len(rOrd.Rows) != 1 || rOrd.Rows[0]["amt"] != int64(999) {
		t.Fatalf("restored logical DB table salesdb.dbo.orders mismatch: %+v", rOrd.Rows)
	}
}

// 2. 4-session cross-table reverse-order transfers (A->B vs B->A): zero deadlock, invariant sum preserved
func TestFuzzBatch4_2_MultiTableCrossOrderConcurrency_BothEngines(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		execFuzzMust(t, coord, "c_init", "CREATE TABLE xfer_a (id INT PRIMARY KEY, bal INT NOT NULL);")
		execFuzzMust(t, coord, "c_init", "CREATE TABLE xfer_b (id INT PRIMARY KEY, bal INT NOT NULL);")
		execFuzzMust(t, coord, "c_init", "INSERT INTO xfer_a VALUES (1, 1000);")
		execFuzzMust(t, coord, "c_init", "INSERT INTO xfer_b VALUES (1, 1000);")

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		var wg sync.WaitGroup
		for w := 0; w < 4; w++ {
			wg.Add(1)
			go func(wid int) {
				defer wg.Done()
				sess := fmt.Sprintf("xfer_w_%d", wid)
				for i := 0; i < 20 && ctx.Err() == nil; i++ {
					first := "UPDATE xfer_a SET bal = bal - 1 WHERE id = 1;"
					second := "UPDATE xfer_b SET bal = bal + 1 WHERE id = 1;"
					if wid%2 == 1 {
						first, second = second, first
					}
					if _, err := coord.ExecuteSessionSQL(sess, "BEGIN;"); err != nil {
						continue
					}
					if _, err := coord.ExecuteSessionSQL(sess, first); err != nil {
						_, _ = coord.ExecuteSessionSQL(sess, "ROLLBACK;")
						continue
					}
					if _, err := coord.ExecuteSessionSQL(sess, second); err != nil {
						_, _ = coord.ExecuteSessionSQL(sess, "ROLLBACK;")
						continue
					}
					if _, err := coord.ExecuteSessionSQL(sess, "COMMIT;"); err != nil {
						_, _ = coord.ExecuteSessionSQL(sess, "ROLLBACK;")
					}
				}
			}(w)
		}
		wg.Wait()
		if ctx.Err() != nil {
			t.Fatalf("%s: cross-table concurrency timed out (possible deadlock)", name)
		}
		ra := execFuzzMust(t, coord, "c_chk", "SELECT bal FROM xfer_a WHERE id = 1;")
		rb := execFuzzMust(t, coord, "c_chk", "SELECT bal FROM xfer_b WHERE id = 1;")
		sum := ra.Rows[0]["bal"].(int64) + rb.Rows[0]["bal"].(int64)
		if sum != 2000 {
			t.Fatalf("%s: balance conservation violated! a=%v b=%v sum=%d (want 2000)", name, ra.Rows[0]["bal"], rb.Rows[0]["bal"], sum)
		}
		t.Logf("%s: a=%v b=%v sum=%d (zero deadlock, conservation preserved)", name, ra.Rows[0]["bal"], rb.Rows[0]["bal"], sum)
	})
}

// 3. Large table (>=10,000 rows) DROP COLUMN fail-closed guard preserving data
func TestFuzzBatch4_3_DropColumnRowThresholdGuard(t *testing.T) {
	coord := newCompactTestCoord(t)
	sess := "b4_drop"
	execFuzzMust(t, coord, sess, "CREATE TABLE big_t (id INT PRIMARY KEY, v INT, extra INT);")

	engSess, err := coord.engine.NewSession()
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
			"v":     storage.IntValue(int64(i * 2)),
			"extra": storage.IntValue(7),
		})
	}
	if err := tx.BatchInsert("big_t", recs); err != nil {
		_ = tx.Rollback()
		t.Fatalf("BatchInsert: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL(sess, "ALTER TABLE big_t DROP COLUMN extra;"); err == nil || !errors.Is(err, storage.ErrDropColumnTooManyRows) {
		t.Fatalf("expected ErrDropColumnTooManyRows on %d-row table, got: %v", storage.MaxDropColumnReencodeRows, err)
	}
	rCnt := execFuzzMust(t, coord, sess, "SELECT COUNT(*) AS cnt FROM big_t;")
	if len(rCnt.Rows) != 1 || rCnt.Rows[0]["cnt"] != int64(storage.MaxDropColumnReencodeRows) {
		t.Fatalf("row count changed after rejected DROP COLUMN: %+v", rCnt.Rows)
	}
}

// 4. ANALYZE after PK mutations + index lookup accuracy
func TestFuzzBatch4_4_AnalyzeAfterPKMutations(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b4_anl"
		for _, q := range []string{
			"CREATE TABLE anl_t (id INT PRIMARY KEY, k INT NOT NULL);",
			"CREATE INDEX idx_anl_k ON anl_t (k);",
			"INSERT INTO anl_t VALUES (1, 10), (2, 20), (3, 30), (4, 40);",
			"UPDATE anl_t SET id = 101 WHERE id = 1;",
			"UPDATE anl_t SET id = 102, k = 25 WHERE id = 2;",
			"ANALYZE anl_t;",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		r := execFuzzMust(t, coord, sess, "SELECT id FROM anl_t WHERE k = 25;")
		if len(r.Rows) != 1 || r.Rows[0]["id"] != int64(102) {
			t.Fatalf("%s: index lookup after ANALYZE+PK move mismatch: %+v", name, r.Rows)
		}
	})
}
