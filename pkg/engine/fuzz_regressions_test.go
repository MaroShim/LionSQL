package engine

import (
	"fmt"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestFuzz_TLP2_Float3VLInList(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("open: %v", err)
	}
	defer eng.Close()
	coord := NewCoordinator(catalog.New(eng), eng, Config{})
	defer coord.Close()

	sessID := "fuzz_tlp2_sess"
	cs, _ := coord.GetOrCreateSession(sessID)
	cs.Dialect = DialectPostgres
	defer coord.CloseSession(sessID)

	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE t_tlp2 (id INT PRIMARY KEY, c1 FLOAT, c2 DATETIME, c3 DECIMAL(10,2) NOT NULL);"); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	inserts := []string{
		"INSERT INTO t_tlp2 VALUES (1, -0.0, '2020-02-29 12:00:00', 1.00);",
		"INSERT INTO t_tlp2 VALUES (2, NULL, '2024-02-29 23:59:59', 0.10);",
		"INSERT INTO t_tlp2 VALUES (3, 0.00001, '1753-01-01 00:00:00', 99999999.99);",
		"INSERT INTO t_tlp2 VALUES (4, 3.14159, NULL, 1.00);",
		"INSERT INTO t_tlp2 VALUES (5, -1e20, '2020-02-29 12:00:00', -0.10);",
		"INSERT INTO t_tlp2 VALUES (6, 1.0, '2026-01-01 00:00:00', -1.00);",
		"INSERT INTO t_tlp2 VALUES (7, -999.99, '2024-02-29 23:59:59', 99.99);",
		"INSERT INTO t_tlp2 VALUES (8, NULL, '2024-02-29 23:59:59', 1234.56);",
		"INSERT INTO t_tlp2 VALUES (9, NULL, '1900-01-01 00:00:00', 1.00);",
		"INSERT INTO t_tlp2 VALUES (10, -1e20, NULL, 1.00);",
		"BEGIN TRANSACTION; UPDATE t_tlp2 SET c1 = 0.00001 WHERE id = 3; SAVE TRANSACTION sp_lvl1; UPDATE t_tlp2 SET c1 = 3.14159 WHERE id = 2; SAVE TRANSACTION sp_lvl2; UPDATE t_tlp2 SET c1 = 0.0 WHERE id = 3; ROLLBACK TRANSACTION sp_lvl2; UPDATE t_tlp2 SET c1 = 3.14159 WHERE id = 4; ROLLBACK TRANSACTION sp_lvl1; UPDATE t_tlp2 SET c1 = NULL WHERE id = 7; COMMIT;",
	}
	for _, dml := range inserts {
		if _, err := coord.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("dml failed: %v", err)
		}
	}

	queries := []string{
		"SELECT COUNT(*) AS total FROM t_tlp2 WHERE ((c1 IN (3.14159, NULL, -1e20)));",
		"SELECT COUNT(*) AS total FROM t_tlp2 WHERE NOT ((c1 IN (3.14159, NULL, -1e20)));",
		"SELECT COUNT(*) AS total FROM t_tlp2 WHERE ((c1 IN (3.14159, NULL, -1e20))) IS NULL;",
	}
	var sum int64
	for i, q := range queries {
		res, err := coord.ExecuteSessionSQL(sessID, q)
		if err != nil {
			t.Fatalf("q%d failed: %v", i, err)
		}
		var c int64
		fmt.Sscanf(fmt.Sprintf("%v", res.Rows[0]["total"]), "%d", &c)
		t.Logf("q%d = %d", i, c)
		sum += c
	}
	if sum != 10 {
		t.Fatalf("expected sum 10, got %d", sum)
	}
}

func TestFuzz_DualEngine1_ExistsHashJoin(t *testing.T) {
	eng1 := memengine.New()
	_ = eng1.Open("")
	defer eng1.Close()
	coord1 := NewCoordinator(catalog.New(eng1), eng1, Config{})
	defer coord1.Close()

	eng2 := memengine.New()
	_ = eng2.Open("")
	defer eng2.Close()
	coord2 := NewCoordinator(catalog.New(eng2), eng2, Config{})
	defer coord2.Close()

	sessID := "fuzz_de1_sess"
	_, _ = coord1.GetOrCreateSession(sessID)
	defer coord1.CloseSession(sessID)
	_, _ = coord2.GetOrCreateSession(sessID)
	defer coord2.CloseSession(sessID)

	ddl := "CREATE TABLE p (id INT PRIMARY KEY, c1 DECIMAL(10,2)); CREATE TABLE s (id INT PRIMARY KEY, t1_id INT NOT NULL);"
	if _, err := coord1.ExecuteSessionSQL(sessID, ddl); err != nil {
		t.Fatalf("ddl1: %v", err)
	}
	if _, err := coord2.ExecuteSessionSQL(sessID, ddl); err != nil {
		t.Fatalf("ddl2: %v", err)
	}
	_, _ = coord1.ExecuteSessionSQL(sessID, "CREATE INDEX idx_p_c1 ON p(c1);")

	dmls := []string{
		"INSERT INTO p VALUES (1, -99.99), (2, 1.00), (3, 0.00), (6, 1234.56);",
		"INSERT INTO s VALUES (1, 1), (2, 6), (3, 10);",
		"BEGIN TRANSACTION; UPDATE p SET c1 = NULL WHERE id = 2; SAVE TRANSACTION sp_fuzz; DELETE FROM p WHERE id = 3; ROLLBACK TRANSACTION sp_fuzz; COMMIT;",
	}
	for _, dml := range dmls {
		if _, err := coord1.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("dml1: %v", err)
		}
		if _, err := coord2.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("dml2: %v", err)
		}
	}

	q := "SELECT id, c1 FROM p WHERE EXISTS (SELECT 1 FROM s WHERE s.t1_id = p.id) ORDER BY id;"
	r1, err1 := coord1.ExecuteSessionSQL(sessID, q)
	r2, err2 := coord2.ExecuteSessionSQL(sessID, q)
	if err1 != nil || err2 != nil {
		t.Fatalf("err1=%v err2=%v", err1, err2)
	}
	if fmt.Sprintf("%v", r1.Rows) != fmt.Sprintf("%v", r2.Rows) {
		t.Fatalf("mismatch: r1=%v vs r2=%v", r1.Rows, r2.Rows)
	}
}

func TestFuzz_NoREC_TrailingSpace(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	coord := NewCoordinator(catalog.New(eng), eng, Config{})
	defer coord.Close()

	for _, dialect := range []Dialect{DialectTSQL, DialectPostgres} {
		sessID := fmt.Sprintf("norec_space_%d", dialect)
		cs, _ := coord.GetOrCreateSession(sessID)
		cs.Dialect = dialect
		tbl := fmt.Sprintf("t_space_%d", dialect)
		if _, err := coord.ExecuteSessionSQL(sessID, fmt.Sprintf("CREATE TABLE %s (id INT PRIMARY KEY, c1 VARCHAR(50), c3 INT);", tbl)); err != nil {
			t.Fatalf("ddl: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sessID, fmt.Sprintf("CREATE INDEX idx_%s_c1 ON %s(c1);", tbl, tbl)); err != nil {
			t.Fatalf("idx: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sessID, fmt.Sprintf("INSERT INTO %s VALUES (1, '', 1), (2, ' ', 2), (3, 'a', 3), (4, 'A', 4), (5, 'hello', 5), (6, NULL, 6);", tbl)); err != nil {
			t.Fatalf("ins: %v", err)
		}
		rExp, _ := coord.ExecuteSessionSQL(sessID, fmt.Sprintf("EXPLAIN SELECT COUNT(*) AS total FROM %s WHERE (c1 IN ('', ' ', 'a'));", tbl))
		rRows, _ := coord.ExecuteSessionSQL(sessID, fmt.Sprintf("SELECT id, c1 FROM %s WHERE (c1 IN ('', ' ', 'a')) ORDER BY id;", tbl))
		t.Logf("dialect=%d explain=%v rows=%v", dialect, rExp.Rows, rRows.Rows)
		rWhere, err := coord.ExecuteSessionSQL(sessID, fmt.Sprintf("SELECT COUNT(*) AS total FROM %s WHERE (c1 IN ('', ' ', 'a'));", tbl))
		if err != nil {
			t.Fatalf("where: %v", err)
		}
		rSum, err := coord.ExecuteSessionSQL(sessID, fmt.Sprintf("SELECT COALESCE(SUM(CASE WHEN (c1 IN ('', ' ', 'a')) THEN 1 ELSE 0 END), 0) AS total FROM %s;", tbl))
		if err != nil {
			t.Fatalf("sum: %v", err)
		}
		t.Logf("dialect=%d where=%v sum=%v", dialect, rWhere.Rows[0]["total"], rSum.Rows[0]["total"])
		if fmt.Sprintf("%v", rWhere.Rows[0]["total"]) != fmt.Sprintf("%v", rSum.Rows[0]["total"]) {
			t.Fatalf("dialect=%d NoREC mismatch: where=%v vs sum=%v", dialect, rWhere.Rows[0]["total"], rSum.Rows[0]["total"])
		}
	}
}

func TestFuzz_INList_Plus_EqualityFilter(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	coord := NewCoordinator(catalog.New(eng), eng, Config{})
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE t_in_eq (id INT PRIMARY KEY, c1 INT);`); err != nil {
		t.Fatalf("ddl: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE INDEX idx_t_in_eq_c1 ON t_in_eq(c1);`); err != nil {
		t.Fatalf("idx: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_in_eq VALUES (1, 32767), (2, -32767), (3, -1), (4, 32766);`); err != nil {
		t.Fatalf("ins: %v", err)
	}
	res, err := coord.ExecuteSQL(`SELECT COUNT(*) AS total FROM t_in_eq WHERE ((c1 = 32766) AND (c1 IN (32767, -32767, -1)));`)
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if fmt.Sprintf("%v", res.Rows[0]["total"]) != "0" {
		t.Fatalf("expected 0 rows for contradictory c1=32766 AND c1 IN (...), got %v", res.Rows)
	}
}
