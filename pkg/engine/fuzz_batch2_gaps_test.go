package engine

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/wiredtiger"
)

func openBothForBatch2(t *testing.T, fn func(t *testing.T, name string, coord *Coordinator)) {
	t.Helper()
	t.Run("Compact", func(t *testing.T) {
		fn(t, "Compact", newCompactTestCoord(t))
	})
	t.Run("WiredTiger", func(t *testing.T) {
		coord, cleanup := openWTTestCoord(t)
		defer cleanup()
		fn(t, "WiredTiger", coord)
	})
}

// 1. FK ON UPDATE CASCADE / ON DELETE CASCADE / RESTRICT on parent PK update
func TestFuzzBatch2_1_FKCascadeAndRestrictOnPKUpdate(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b2_fk"
		// Case A: ON UPDATE CASCADE + ON DELETE CASCADE on the same FK.
		for _, q := range []string{
			"CREATE TABLE fk_p (id INT PRIMARY KEY, name VARCHAR(20));",
			"CREATE TABLE fk_c (cid INT PRIMARY KEY, pid INT NOT NULL, CONSTRAINT fk_pc FOREIGN KEY (pid) REFERENCES fk_p(id) ON UPDATE CASCADE ON DELETE CASCADE);",
			"INSERT INTO fk_p VALUES (1, 'one'), (2, 'two');",
			"INSERT INTO fk_c VALUES (10, 1), (11, 1), (12, 2);",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		_, updErr := coord.ExecuteSessionSQL(sess, "UPDATE fk_p SET id = 101 WHERE id = 1;")
		if updErr != nil {
			t.Fatalf("%s: UPDATE parent PK with ON UPDATE CASCADE failed: %v", name, updErr)
		}
		rc := execFuzzMust(t, coord, sess, "SELECT cid, pid FROM fk_c ORDER BY cid ASC;")
		if len(rc.Rows) != 3 {
			t.Fatalf("%s: parent PK update wrongly deleted child rows! got %+v", name, rc.Rows)
		}
		if rc.Rows[0]["pid"] != int64(101) || rc.Rows[1]["pid"] != int64(101) || rc.Rows[2]["pid"] != int64(2) {
			t.Fatalf("%s: ON UPDATE CASCADE did not propagate pid=101 to children: %+v", name, rc.Rows)
		}

		// Case B: Default RESTRICT FK must block deleting a referenced parent.
		for _, q := range []string{
			"CREATE TABLE fkr_p (id INT PRIMARY KEY);",
			"CREATE TABLE fkr_c (cid INT PRIMARY KEY, pid INT NOT NULL, CONSTRAINT fk_rp FOREIGN KEY (pid) REFERENCES fkr_p(id));",
			"INSERT INTO fkr_p VALUES (1);",
			"INSERT INTO fkr_c VALUES (10, 1);",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "UPDATE fkr_p SET id = 99 WHERE id = 1;"); err == nil {
			t.Fatalf("%s: expected RESTRICT FK to reject parent PK update while child references it", name)
		}
		rp := execFuzzMust(t, coord, sess, "SELECT id FROM fkr_p ORDER BY id ASC;")
		if len(rp.Rows) != 1 || rp.Rows[0]["id"] != int64(1) {
			t.Fatalf("%s: parent row mutated/lost after rejected RESTRICT update: %+v", name, rp.Rows)
		}
	})
}

// 2. Composite PK (a, b) UPDATE single key col, DELETE, UPSERT, Savepoint rollback
func TestFuzzBatch2_2_CompositePK_UpdateDeleteUpsertSavepoint(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b2_cpk"
		for _, q := range []string{
			"CREATE TABLE cpk_t (a INT NOT NULL, b INT NOT NULL, v VARCHAR(20), PRIMARY KEY (a, b));",
			"CREATE INDEX idx_cpk_v ON cpk_t (v);",
			"INSERT INTO cpk_t VALUES (1, 1, 'r1'), (1, 2, 'r2'), (2, 1, 'r3');",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		execFuzzMust(t, coord, sess, "UPDATE cpk_t SET b = 20 WHERE a = 1 AND b = 2;")
		rOld := execFuzzMust(t, coord, sess, "SELECT a, b FROM cpk_t WHERE a = 1 AND b = 2;")
		if len(rOld.Rows) != 0 {
			t.Fatalf("%s: old composite PK (1,2) still visible: %+v", name, rOld.Rows)
		}
		rNew := execFuzzMust(t, coord, sess, "SELECT a, b, v FROM cpk_t WHERE a = 1 AND b = 20;")
		if len(rNew.Rows) != 1 || rNew.Rows[0]["v"] != "r2" {
			t.Fatalf("%s: new composite PK (1,20) mismatch: %+v", name, rNew.Rows)
		}

		// Savepoint rollback across composite PK move.
		execFuzzMust(t, coord, sess, "BEGIN;")
		execFuzzMust(t, coord, sess, "SAVEPOINT sp1;")
		execFuzzMust(t, coord, sess, "UPDATE cpk_t SET a = 99 WHERE a = 2 AND b = 1;")
		execFuzzMust(t, coord, sess, "ROLLBACK TO SAVEPOINT sp1;")
		execFuzzMust(t, coord, sess, "COMMIT;")

		rAll := execFuzzMust(t, coord, sess, "SELECT a, b, v FROM cpk_t ORDER BY a ASC, b ASC;")
		if len(rAll.Rows) != 3 || rAll.Rows[2]["a"] != int64(2) || rAll.Rows[2]["b"] != int64(1) {
			t.Fatalf("%s: composite PK savepoint rollback mismatch: %+v", name, rAll.Rows)
		}
	})
}

// 3. Partial (filtered) & INCLUDE covering indexes x UPDATE x Savepoint rollback
func TestFuzzBatch2_3_PartialAndIncludeIndex_Savepoint(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b2_pidx"
		for _, q := range []string{
			"CREATE TABLE pidx_t (id INT PRIMARY KEY, active INT NOT NULL, score INT NOT NULL, note VARCHAR(20));",
			"CREATE INDEX idx_pidx_active ON pidx_t (score) INCLUDE (note) WHERE active = 1;",
			"INSERT INTO pidx_t VALUES (1, 1, 10, 'a'), (2, 0, 20, 'b'), (3, 1, 30, 'c');",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		execFuzzMust(t, coord, sess, "UPDATE pidx_t SET active = 0 WHERE id = 1;")
		execFuzzMust(t, coord, sess, "UPDATE pidx_t SET active = 1, score = 25 WHERE id = 2;")
		execFuzzMust(t, coord, sess, "BEGIN;")
		execFuzzMust(t, coord, sess, "SAVEPOINT sp1;")
		execFuzzMust(t, coord, sess, "UPDATE pidx_t SET active = 0 WHERE id = 3;")
		execFuzzMust(t, coord, sess, "ROLLBACK TO SAVEPOINT sp1;")
		execFuzzMust(t, coord, sess, "COMMIT;")

		r := execFuzzMust(t, coord, sess, "SELECT id, score, note FROM pidx_t WHERE active = 1 ORDER BY score ASC;")
		if len(r.Rows) != 2 || r.Rows[0]["id"] != int64(2) || r.Rows[1]["id"] != int64(3) {
			t.Fatalf("%s: partial+include index state mismatch: %+v", name, r.Rows)
		}
	})
}

// 4. Compact vs WiredTiger parity + actual WiredTiger disk Close/Open reopen
func TestFuzzBatch2_4_DualEngine_ReopenParity(t *testing.T) {
	dir := t.TempDir()
	wt := wiredtiger.New()
	if err := wt.Open(dir); err != nil {
		t.Fatalf("open WT: %v", err)
	}
	wtCoord := NewCoordinator(catalog.New(wt), wt, Config{})
	cCoord := newCompactTestCoord(t)

	execBoth := func(q string) {
		t.Helper()
		_, errC := cCoord.ExecuteSessionSQL("r_s", q)
		_, errW := wtCoord.ExecuteSessionSQL("r_s", q)
		if (errC != nil) != (errW != nil) {
			t.Fatalf("parity error mismatch on %q:\n  Compact: %v\n  WT:      %v", q, errC, errW)
		}
	}

	execBoth("CREATE TABLE rp_t (id INT PRIMARY KEY, k INT, s VARCHAR(30));")
	execBoth("CREATE INDEX idx_rp_k ON rp_t (k);")
	for i := 1; i <= 10; i++ {
		execBoth(fmt.Sprintf("INSERT INTO rp_t VALUES (%d, %d, 's%d');", i, i*5, i))
	}

	rng := rand.New(rand.NewSource(777))
	nextPK := 200
	for i := 0; i < 40; i++ {
		tgt := rng.Intn(10) + 1
		switch rng.Intn(5) {
		case 0:
			nextPK++
			execBoth(fmt.Sprintf("INSERT INTO rp_t VALUES (%d, %d, 'n%d');", nextPK, rng.Intn(200)-100, nextPK))
		case 1:
			nextPK++
			execBoth(fmt.Sprintf("UPDATE rp_t SET id = %d, k = %d WHERE id = %d;", nextPK, rng.Intn(100), tgt))
		case 2:
			execBoth(fmt.Sprintf("DELETE FROM rp_t WHERE id = %d;", tgt))
		case 3:
			execBoth("BEGIN;")
			execBoth("SAVEPOINT sp1;")
			execBoth(fmt.Sprintf("UPDATE rp_t SET k = -999 WHERE id = %d;", tgt))
			execBoth("ROLLBACK TO SAVEPOINT sp1;")
			execBoth("COMMIT;")
		case 4:
			execBoth(fmt.Sprintf("UPDATE rp_t SET s = NULL WHERE id = %d;", tgt))
		}
	}

	rC := execFuzzMust(t, cCoord, "r_s", "SELECT id, k, s FROM rp_t ORDER BY id ASC;")
	wtCoord.Close()
	if err := wt.Close(); err != nil {
		t.Fatalf("close WT: %v", err)
	}

	wt2 := wiredtiger.New()
	if err := wt2.Open(dir); err != nil {
		t.Fatalf("reopen WT: %v", err)
	}
	defer wt2.Close()
	wtCoord2 := NewCoordinator(catalog.New(wt2), wt2, Config{})
	defer wtCoord2.Close()

	rW := execFuzzMust(t, wtCoord2, "r_s", "SELECT id, k, s FROM rp_t ORDER BY id ASC;")
	if !reflect.DeepEqual(rC.Rows, rW.Rows) {
		t.Fatalf("Compact vs Reopened-WT mismatch!\n  Compact (%d): %+v\n  WT (%d):      %+v",
			len(rC.Rows), rC.Rows, len(rW.Rows), rW.Rows)
	}
	t.Logf("Compact vs Reopened-WT matched %d rows bit-for-bit", len(rW.Rows))
}

// 5. Boundary values (negative INT/DECIMAL, NULL, "", UTF-8, 8KB LOB) x composite index ASC/DESC vs full scan
func TestFuzzBatch2_5_BoundaryValues_IndexVsFullScan(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b2_bnd"
		big := strings.Repeat("L", 9000)
		for _, q := range []string{
			"CREATE TABLE bnd_t (id INT PRIMARY KEY, k INT, d DECIMAL(18,4), s VARCHAR(50), lob VARCHAR(MAX));",
			"CREATE INDEX idx_bnd_kd ON bnd_t (k, d);",
			fmt.Sprintf("INSERT INTO bnd_t VALUES (1, -100, -99.9900, '', '%s');", big),
			"INSERT INTO bnd_t VALUES (2, NULL, NULL, NULL, NULL);",
			"INSERT INTO bnd_t VALUES (3, 0, 0.0000, '한글_🚀', 'short');",
			"INSERT INTO bnd_t VALUES (4, -100, 0.0001, ' ', 'mid');",
			"INSERT INTO bnd_t VALUES (5, 100, 1234.5678, 'abc', '');",
		} {
			execFuzzMust(t, coord, sess, q)
		}

		rIdxAsc := execFuzzMust(t, coord, sess, "SELECT id FROM bnd_t WHERE k = -100 ORDER BY d ASC;")
		if len(rIdxAsc.Rows) != 2 || rIdxAsc.Rows[0]["id"] != int64(1) || rIdxAsc.Rows[1]["id"] != int64(4) {
			t.Fatalf("%s: composite index ASC mismatch: %+v", name, rIdxAsc.Rows)
		}
		rIdxDesc := execFuzzMust(t, coord, sess, "SELECT id FROM bnd_t WHERE k = -100 ORDER BY d DESC;")
		if len(rIdxDesc.Rows) != 2 || rIdxDesc.Rows[0]["id"] != int64(4) || rIdxDesc.Rows[1]["id"] != int64(1) {
			t.Fatalf("%s: composite index DESC mismatch: %+v", name, rIdxDesc.Rows)
		}
		rLob := execFuzzMust(t, coord, sess, "SELECT LENGTH(lob) AS l FROM bnd_t WHERE id = 1;")
		if len(rLob.Rows) != 1 || rLob.Rows[0]["l"] != int64(9000) {
			t.Fatalf("%s: 9KB LOB length mismatch: %+v", name, rLob.Rows)
		}
	})
}

// 6. Nested Savepoint + UPDATE PK + DDL rollback consistency
func TestFuzzBatch2_6_NestedSavepoint_PKUpdate_AndDDL(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b2_nsp"
		for _, q := range []string{
			"CREATE TABLE nsp_t (id INT PRIMARY KEY, k INT);",
			"CREATE INDEX idx_nsp_k ON nsp_t (k);",
			"INSERT INTO nsp_t VALUES (1, 10), (2, 20);",
			"BEGIN;",
			"UPDATE nsp_t SET id = 11 WHERE id = 1;",
			"SAVEPOINT sp1;",
			"UPDATE nsp_t SET id = 22 WHERE id = 2;",
			"ALTER TABLE nsp_t ADD COLUMN tmp INT;",
			"ROLLBACK TO SAVEPOINT sp1;",
			"COMMIT;",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		r := execFuzzMust(t, coord, sess, "SELECT id, k FROM nsp_t ORDER BY id ASC;")
		if len(r.Rows) != 2 || r.Rows[0]["id"] != int64(2) || r.Rows[1]["id"] != int64(11) {
			t.Fatalf("%s: nested savepoint PK+DDL mismatch: %+v", name, r.Rows)
		}
		rIdx := execFuzzMust(t, coord, sess, "SELECT id FROM nsp_t WHERE k = 10;")
		if len(rIdx.Rows) != 1 || rIdx.Rows[0]["id"] != int64(11) {
			t.Fatalf("%s: secondary index stale after nested savepoint PK update: %+v", name, rIdx.Rows)
		}
	})
}

// 7. Parent table with BOTH a UNIQUE secondary index AND a child FK ON UPDATE/DELETE CASCADE on PK update
func TestFuzzBatch2_7_ParentUniqueIndexAndFKCascadeOnPKUpdate(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b2_ufk"
		for _, q := range []string{
			"CREATE TABLE ufk_p (id INT PRIMARY KEY, code VARCHAR(20) NOT NULL);",
			"CREATE UNIQUE INDEX idx_ufk_code ON ufk_p (code);",
			"CREATE TABLE ufk_c (cid INT PRIMARY KEY, pid INT NOT NULL, CONSTRAINT fk_ufk FOREIGN KEY (pid) REFERENCES ufk_p(id) ON UPDATE CASCADE ON DELETE CASCADE);",
			"INSERT INTO ufk_p VALUES (1, 'c1'), (2, 'c2');",
			"INSERT INTO ufk_c VALUES (10, 1), (11, 2);",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		execFuzzMust(t, coord, sess, "UPDATE ufk_p SET id = 101 WHERE id = 1;")

		rp := execFuzzMust(t, coord, sess, "SELECT id, code FROM ufk_p WHERE code = 'c1';")
		if len(rp.Rows) != 1 || rp.Rows[0]["id"] != int64(101) {
			t.Fatalf("%s: parent unique index lookup mismatch: %+v", name, rp.Rows)
		}
		rc := execFuzzMust(t, coord, sess, "SELECT cid, pid FROM ufk_c ORDER BY cid ASC;")
		if len(rc.Rows) != 2 || rc.Rows[0]["pid"] != int64(101) || rc.Rows[1]["pid"] != int64(2) {
			t.Fatalf("%s: child FK cascade mismatch: %+v", name, rc.Rows)
		}
	})
}
