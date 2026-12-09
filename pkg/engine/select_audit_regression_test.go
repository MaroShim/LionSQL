package engine_test

import (
	"fmt"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
)

func TestSelectAudit_CommaLiteralsAndOrderByAliases(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer coord.Close()

	// 1. CHARINDEX / PATINDEX / STUFF with comma inside string literals
	res1, err := coord.ExecuteSQL(`SELECT CHARINDEX(',', 'a,b,c') AS pos;`)
	if err != nil || len(res1.Rows) != 1 || fmt.Sprintf("%v", res1.Rows[0]["pos"]) != "2" {
		t.Fatalf("CHARINDEX comma literal failed: rows=%v err=%v", res1, err)
	}

	res2, err := coord.ExecuteSQL(`SELECT STUFF('hello, world', 1, 5, 'hi') AS out_str;`)
	if err != nil || len(res2.Rows) != 1 || fmt.Sprintf("%v", res2.Rows[0]["out_str"]) != "hi, world" {
		t.Fatalf("STUFF comma literal failed: rows=%v err=%v", res2, err)
	}

	res3, err := coord.ExecuteSQL(`SELECT PATINDEX('%,%', 'ab,cd') AS pos;`)
	if err != nil || len(res3.Rows) != 1 || fmt.Sprintf("%v", res3.Rows[0]["pos"]) != "3" {
		t.Fatalf("PATINDEX comma literal failed: rows=%v err=%v", res3, err)
	}

	// 2. ORDER BY lowercase alias & CAST(... AS ...) AS alias
	if _, err := coord.ExecuteSQL(`CREATE TABLE alias_sort_t (id INT PRIMARY KEY, val INT NOT NULL);`); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO alias_sort_t VALUES (1, 10), (2, 30), (3, 20);`); err != nil {
		t.Fatalf("INSERT: %v", err)
	}

	res4, err := coord.ExecuteSQL(`SELECT id, val * 2 as doubled FROM alias_sort_t ORDER BY doubled DESC;`)
	if err != nil || len(res4.Rows) != 3 {
		t.Fatalf("ORDER BY lowercase alias failed: rows=%v err=%v", res4, err)
	}
	if fmt.Sprintf("%v", res4.Rows[0]["id"]) != "2" || fmt.Sprintf("%v", res4.Rows[1]["id"]) != "3" || fmt.Sprintf("%v", res4.Rows[2]["id"]) != "1" {
		t.Fatalf("unexpected ORDER BY lowercase alias order: %v", res4.Rows)
	}

	res5, err := coord.ExecuteSQL(`SELECT id, CAST(val AS INT) AS casted_val FROM alias_sort_t ORDER BY casted_val DESC;`)
	if err != nil || len(res5.Rows) != 3 {
		t.Fatalf("ORDER BY CAST AS alias failed: rows=%v err=%v", res5, err)
	}
	if fmt.Sprintf("%v", res5.Rows[0]["id"]) != "2" || fmt.Sprintf("%v", res5.Rows[1]["id"]) != "3" || fmt.Sprintf("%v", res5.Rows[2]["id"]) != "1" {
		t.Fatalf("unexpected ORDER BY CAST AS alias order: %v", res5.Rows)
	}
}
