package engine

import (
	"fmt"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/wiredtiger"
)

func openWTTestCoord(t *testing.T) (*Coordinator, func()) {
	t.Helper()
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("open WT: %v", err)
	}
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	return coord, func() {
		coord.Close()
		_ = eng.Close()
	}
}

// #2: Savepoint DDL rollback (ADD + RENAME + DROP inside SAVEPOINT -> ROLLBACK TO -> COMMIT)
func TestHardening_SavepointDDLRollback_WT(t *testing.T) {
	coord, cleanup := openWTTestCoord(t)
	defer cleanup()

	sess := "sess_sp_ddl"
	for _, q := range []string{
		`CREATE TABLE sp_ddl_tbl (id INT PRIMARY KEY, note VARCHAR(40) NOT NULL, tmp INT)`,
		`INSERT INTO sp_ddl_tbl VALUES (1, 'before_tx', 10)`,
		`BEGIN`,
		`INSERT INTO sp_ddl_tbl VALUES (2, 'before_sp', 20)`,
		`SAVEPOINT sp1`,
		`ALTER TABLE sp_ddl_tbl ADD COLUMN extra VARCHAR(20)`,
		`ALTER TABLE sp_ddl_tbl RENAME COLUMN note TO note_renamed`,
		`ALTER TABLE sp_ddl_tbl DROP COLUMN tmp`,
		`ROLLBACK TO SAVEPOINT sp1`,
		`COMMIT`,
	} {
		if _, err := coord.ExecuteSessionSQL(sess, q); err != nil {
			t.Fatalf("stmt %q failed: %v", q, err)
		}
	}

	res, err := coord.ExecuteSessionSQL(sess, `SELECT id, note, tmp FROM sp_ddl_tbl ORDER BY id ASC`)
	if err != nil {
		t.Fatalf("SELECT after savepoint DDL rollback failed: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 rows, got %d: %v", len(res.Rows), res.Rows)
	}
	if res.Rows[0]["note"] != "before_tx" || fmt.Sprint(res.Rows[0]["tmp"]) != "10" {
		t.Fatalf("row 1 mismatch: %v", res.Rows[0])
	}
	if res.Rows[1]["note"] != "before_sp" || fmt.Sprint(res.Rows[1]["tmp"]) != "20" {
		t.Fatalf("row 2 mismatch: %v", res.Rows[1])
	}
}

// #3: Table rename preserves data, index queries, and rejects old name
func TestHardening_RenameTablePreservesDataAndIndex_WT(t *testing.T) {
	coord, cleanup := openWTTestCoord(t)
	defer cleanup()

	sess := "sess_ren_tbl"
	for _, q := range []string{
		`CREATE TABLE orig_tbl (id INT PRIMARY KEY, k INT, val VARCHAR(20))`,
		`CREATE INDEX idx_orig_k ON orig_tbl (k)`,
		`INSERT INTO orig_tbl VALUES (1, 100, 'a'), (2, 200, 'b')`,
		`ALTER TABLE orig_tbl RENAME TO renamed_tbl`,
		`INSERT INTO renamed_tbl VALUES (3, 300, 'c')`,
	} {
		if _, err := coord.ExecuteSessionSQL(sess, q); err != nil {
			t.Fatalf("stmt %q failed: %v", q, err)
		}
	}

	res, err := coord.ExecuteSessionSQL(sess, `SELECT id, k, val FROM renamed_tbl WHERE k >= 200 ORDER BY id ASC`)
	if err != nil {
		t.Fatalf("SELECT from renamed_tbl failed: %v", err)
	}
	if len(res.Rows) != 2 || fmt.Sprint(res.Rows[0]["val"]) != "b" || fmt.Sprint(res.Rows[1]["val"]) != "c" {
		t.Fatalf("unexpected rows from renamed_tbl: %v", res.Rows)
	}
	if _, err := coord.ExecuteSessionSQL(sess, `SELECT * FROM orig_tbl`); err == nil {
		t.Fatalf("expected query on old table name orig_tbl to fail")
	}
}

// #4: Negative integer boundaries and mixed-scale NUMERIC/DECIMAL through view and derived table
func TestHardening_NegativeIntAndMixedScaleDecimalView_WT(t *testing.T) {
	coord, cleanup := openWTTestCoord(t)
	defer cleanup()

	sess := "sess_num_view"
	if _, err := coord.ExecuteSessionSQL(sess, `CREATE VIEW v_num_bounds AS SELECT CAST(-32768 AS SMALLINT) AS sm_min, CAST(-2147483649 AS BIGINT) AS bg_neg, (CAST(12.3456 AS NUMERIC(18, 4)) + CAST(0.05 AS NUMERIC(18, 2))) AS dec_sum`); err != nil {
		t.Fatalf("CREATE VIEW failed: %v", err)
	}

	res, err := coord.ExecuteSessionSQL(sess, `SELECT * FROM v_num_bounds`)
	if err != nil {
		t.Fatalf("SELECT from view failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(res.Rows))
	}
	row := res.Rows[0]
	if fmt.Sprint(row["sm_min"]) != "-32768" {
		t.Fatalf("sm_min = %v, want -32768", row["sm_min"])
	}
	if fmt.Sprint(row["bg_neg"]) != "-2147483649" {
		t.Fatalf("bg_neg = %v, want -2147483649", row["bg_neg"])
	}
	if fmt.Sprint(row["dec_sum"]) != "12.3956" {
		t.Fatalf("dec_sum = %v, want 12.3956", row["dec_sum"])
	}
}

// #5: 3-tier logical DB isolation with identical table names, cross-DB join, and isolated RENAME COLUMN
func TestHardening_ThreeTierLogicalDB_CrossJoinAndRenameIsolation_WT(t *testing.T) {
	coord, cleanup := openWTTestCoord(t)
	defer cleanup()

	sess := "sess_3tier_iso"
	for _, q := range []string{
		`CREATE DATABASE app_a`,
		`CREATE DATABASE app_b`,
		`CREATE TABLE app_a.dbo.items (id INT PRIMARY KEY, name VARCHAR(30))`,
		`CREATE TABLE app_b.dbo.items (id INT PRIMARY KEY, name VARCHAR(30))`,
		`INSERT INTO app_a.dbo.items VALUES (1, 'alpha')`,
		`INSERT INTO app_b.dbo.items VALUES (1, 'beta')`,
		`ALTER TABLE app_a.dbo.items RENAME COLUMN name TO title`,
	} {
		if _, err := coord.ExecuteSessionSQL(sess, q); err != nil {
			t.Fatalf("stmt %q failed: %v", q, err)
		}
	}

	res, err := coord.ExecuteSessionSQL(sess, `SELECT a.id, a.title, b.name FROM app_a.dbo.items a JOIN app_b.dbo.items b ON a.id = b.id`)
	if err != nil {
		t.Fatalf("cross-DB JOIN failed: %v", err)
	}
	if len(res.Rows) != 1 || fmt.Sprint(res.Rows[0]["title"]) != "alpha" || fmt.Sprint(res.Rows[0]["name"]) != "beta" {
		t.Fatalf("unexpected cross-DB JOIN rows: %v", res.Rows)
	}
}

// #4: Chained RENAME TABLE + CREATE TABLE reusing old name inside SAVEPOINT -> ROLLBACK TO
func TestHardening_RenameTableAndReuseName_SavepointRollback_WT(t *testing.T) {
	coord, cleanup := openWTTestCoord(t)
	defer cleanup()

	sess := "sess_ren_reuse"
	for _, q := range []string{
		`CREATE TABLE reuse_t (id INT PRIMARY KEY, v VARCHAR(20))`,
		`INSERT INTO reuse_t VALUES (1, 'orig')`,
		`BEGIN`,
		`SAVEPOINT sp1`,
		`ALTER TABLE reuse_t RENAME TO reuse_old`,
		`CREATE TABLE reuse_t (id INT PRIMARY KEY, v VARCHAR(20))`,
		`INSERT INTO reuse_t VALUES (2, 'new')`,
		`ROLLBACK TO SAVEPOINT sp1`,
		`COMMIT`,
	} {
		if _, err := coord.ExecuteSessionSQL(sess, q); err != nil {
			t.Fatalf("stmt %q failed: %v", q, err)
		}
	}

	res, err := coord.ExecuteSessionSQL(sess, `SELECT id, v FROM reuse_t ORDER BY id ASC`)
	if err != nil {
		t.Fatalf("SELECT reuse_t after rollback failed: %v", err)
	}
	if len(res.Rows) != 1 || fmt.Sprint(res.Rows[0]["v"]) != "orig" {
		t.Fatalf("expected original row [orig] after savepoint rollback, got: %v", res.Rows)
	}
	if _, err := coord.ExecuteSessionSQL(sess, `SELECT * FROM reuse_old`); err == nil {
		t.Fatalf("expected reuse_old to not exist after savepoint rollback")
	}
}

// Nested savepoints (sp1 -> sp2 -> ROLLBACK TO sp2 -> ROLLBACK TO sp1 -> COMMIT) with mixed ADD/RENAME/DROP/INSERT
func TestHardening_NestedSavepointDDLRollback_WT(t *testing.T) {
	coord, cleanup := openWTTestCoord(t)
	defer cleanup()

	sess := "sess_nested_sp_ddl"
	for _, q := range []string{
		`CREATE TABLE nsp_t (id INT PRIMARY KEY, a VARCHAR(20) NOT NULL, b INT)`,
		`INSERT INTO nsp_t VALUES (1, 'base', 10)`,
		`BEGIN`,
		`INSERT INTO nsp_t VALUES (2, 'in_tx', 20)`,
		`SAVEPOINT sp1`,
		`ALTER TABLE nsp_t ADD COLUMN c VARCHAR(20)`,
		`UPDATE nsp_t SET c = 'sp1_val' WHERE id = 2`,
		`SAVEPOINT sp2`,
		`ALTER TABLE nsp_t RENAME COLUMN a TO a_sp2`,
		`ALTER TABLE nsp_t DROP COLUMN b`,
		`INSERT INTO nsp_t (id, a_sp2, c) VALUES (3, 'sp2_row', 'x')`,
		`ROLLBACK TO SAVEPOINT sp2`,
		`INSERT INTO nsp_t VALUES (4, 'after_sp2_rb', 40, 'kept_sp1')`,
		`ROLLBACK TO SAVEPOINT sp1`,
		`COMMIT`,
	} {
		if _, err := coord.ExecuteSessionSQL(sess, q); err != nil {
			t.Fatalf("stmt %q failed: %v", q, err)
		}
	}

	res, err := coord.ExecuteSessionSQL(sess, `SELECT id, a, b FROM nsp_t ORDER BY id ASC`)
	if err != nil {
		t.Fatalf("SELECT after nested savepoint rollback failed: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 rows after nested savepoint rollback, got %d: %v", len(res.Rows), res.Rows)
	}
	if res.Rows[0]["a"] != "base" || fmt.Sprint(res.Rows[0]["b"]) != "10" {
		t.Fatalf("row 1 mismatch: %v", res.Rows[0])
	}
	if res.Rows[1]["a"] != "in_tx" || fmt.Sprint(res.Rows[1]["b"]) != "20" {
		t.Fatalf("row 2 mismatch: %v", res.Rows[1])
	}
}

// One more check: Savepoint DDL rollback (ADD/RENAME/DROP + CREATE INDEX) followed by full WT reopen
func TestHardening_SavepointDDLAndIndexRollback_Reopen_WT(t *testing.T) {
	dir := t.TempDir()
	eng := wiredtiger.New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("open WT: %v", err)
	}
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	sess := "sess_sp_reopen"
	for _, q := range []string{
		`CREATE TABLE sp_reopen_t (id INT PRIMARY KEY, name VARCHAR(30) NOT NULL, k INT)`,
		`CREATE INDEX idx_sp_reopen_k ON sp_reopen_t (k)`,
		`INSERT INTO sp_reopen_t VALUES (1, 'keep', 100)`,
		`BEGIN`,
		`INSERT INTO sp_reopen_t VALUES (2, 'in_tx', 200)`,
		`SAVEPOINT sp1`,
		`ALTER TABLE sp_reopen_t ADD COLUMN extra VARCHAR(20)`,
		`ALTER TABLE sp_reopen_t RENAME COLUMN name TO full_name`,
		`DROP INDEX idx_sp_reopen_k ON sp_reopen_t`,
		`CREATE INDEX idx_sp_reopen_new ON sp_reopen_t (full_name)`,
		`UPDATE sp_reopen_t SET k = 999 WHERE id = 2`,
		`ROLLBACK TO SAVEPOINT sp1`,
		`COMMIT`,
	} {
		if _, err := coord.ExecuteSessionSQL(sess, q); err != nil {
			coord.Close()
			_ = eng.Close()
			t.Fatalf("stmt %q failed: %v", q, err)
		}
	}
	coord.Close()
	if err := eng.Close(); err != nil {
		t.Fatalf("close WT: %v", err)
	}

	eng2 := wiredtiger.New()
	if err := eng2.Open(dir); err != nil {
		t.Fatalf("reopen WT: %v", err)
	}
	defer eng2.Close()
	cat2 := catalog.New(eng2)
	coord2 := NewCoordinator(cat2, eng2, DefaultConfig())
	defer coord2.Close()

	res, err := coord2.ExecuteSQL(`SELECT id, name, k FROM sp_reopen_t WHERE k >= 100 ORDER BY id ASC`)
	if err != nil {
		t.Fatalf("SELECT after reopen failed: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 rows after reopen, got %d: %v", len(res.Rows), res.Rows)
	}
	if res.Rows[0]["name"] != "keep" || fmt.Sprint(res.Rows[0]["k"]) != "100" {
		t.Fatalf("row 1 mismatch after reopen: %v", res.Rows[0])
	}
	if res.Rows[1]["name"] != "in_tx" || fmt.Sprint(res.Rows[1]["k"]) != "200" {
		t.Fatalf("row 2 mismatch after reopen: %v", res.Rows[1])
	}
	if _, err := coord2.ExecuteSQL(`SELECT extra FROM sp_reopen_t`); err == nil {
		t.Fatalf("expected rolled-back column 'extra' to not exist after reopen")
	}
}
