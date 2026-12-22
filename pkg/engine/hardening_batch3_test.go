package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestBatch3B_DeleteFromJoinAndNestedLeftJoin(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	// 1. DELETE ... FROM ... JOIN inside stored procedure
	if _, err := coord.ExecuteSQL("CREATE TABLE del_t1 (id INT PRIMARY KEY, v INT);"); err != nil {
		t.Fatalf("CREATE del_t1: %v", err)
	}
	if _, err := coord.ExecuteSQL("CREATE TABLE del_t2 (id INT PRIMARY KEY, flag INT);"); err != nil {
		t.Fatalf("CREATE del_t2: %v", err)
	}
	if _, err := coord.ExecuteSQL("INSERT INTO del_t1 VALUES (1, 10), (2, 20);"); err != nil {
		t.Fatalf("INSERT del_t1: %v", err)
	}
	if _, err := coord.ExecuteSQL("INSERT INTO del_t2 VALUES (1, 1), (2, 0);"); err != nil {
		t.Fatalf("INSERT del_t2: %v", err)
	}
	if _, err := coord.ExecuteSQL("CREATE PROCEDURE sp_del_join AS BEGIN DELETE del_t1 FROM del_t1 JOIN del_t2 ON del_t1.id = del_t2.id WHERE del_t2.flag = 1; END;"); err != nil {
		t.Fatalf("CREATE PROCEDURE sp_del_join: %v", err)
	}
	if _, err := coord.ExecuteSQL("EXEC sp_del_join;"); err != nil {
		t.Fatalf("EXEC sp_del_join: %v", err)
	}
	resDel, err := coord.ExecuteSQL("SELECT id FROM del_t1 ORDER BY id;")
	if err != nil {
		t.Fatalf("SELECT del_t1: %v", err)
	}
	if len(resDel.Rows) != 1 || resDel.Rows[0]["id"] != int64(2) {
		t.Fatalf("expected only id=2 remaining after DELETE ... FROM ... JOIN, got %+v", resDel.Rows)
	}

	// 2. Right-associative LEFT JOIN (t2 INNER JOIN t3)
	if _, err := coord.ExecuteSQL("CREATE TABLE nj_t1 (id INT PRIMARY KEY);"); err != nil {
		t.Fatalf("CREATE nj_t1: %v", err)
	}
	if _, err := coord.ExecuteSQL("CREATE TABLE nj_t2 (id INT PRIMARY KEY);"); err != nil {
		t.Fatalf("CREATE nj_t2: %v", err)
	}
	if _, err := coord.ExecuteSQL("CREATE TABLE nj_t3 (id INT PRIMARY KEY);"); err != nil {
		t.Fatalf("CREATE nj_t3: %v", err)
	}
	if _, err := coord.ExecuteSQL("INSERT INTO nj_t1 VALUES (1);"); err != nil {
		t.Fatalf("INSERT nj_t1: %v", err)
	}
	if _, err := coord.ExecuteSQL("INSERT INTO nj_t2 VALUES (1);"); err != nil {
		t.Fatalf("INSERT nj_t2: %v", err)
	}
	// nj_t3 is empty, so (nj_t2 INNER JOIN nj_t3) is empty -> nj_t1 LEFT JOIN (...) must yield (1, NULL, NULL).
	resJoin, err := coord.ExecuteSQL("SELECT nj_t1.id AS c1, nj_t2.id AS c2, nj_t3.id AS c3 FROM nj_t1 LEFT JOIN (nj_t2 INNER JOIN nj_t3 ON nj_t2.id = nj_t3.id) ON nj_t1.id = nj_t2.id;")
	if err != nil {
		t.Fatalf("SELECT nested join: %v", err)
	}
	if len(resJoin.Rows) != 1 || resJoin.Rows[0]["c1"] != int64(1) || resJoin.Rows[0]["c2"] != nil || resJoin.Rows[0]["c3"] != nil {
		t.Fatalf("expected (1, NULL, NULL) for right-associative LEFT JOIN (t2 INNER JOIN t3), got %+v", resJoin.Rows)
	}
}
