package engine

import (
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestRegression_BUG_EXP_1_ExplainSubqueryCaseInsensitiveCols(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	setupSQL := []string{
		"CREATE TABLE departments (DeptID INT PRIMARY KEY, DepartmentName VARCHAR(50), ExtraCode VARCHAR(20));",
		"INSERT INTO departments (DeptID, DepartmentName, ExtraCode) VALUES (10, 'Engineering', 'ENG-01');",
		"INSERT INTO departments (DeptID, DepartmentName, ExtraCode) VALUES (20, 'Sales', 'SLS-02');",
	}

	for _, sql := range setupSQL {
		if _, err := coord.ExecuteSQL(sql); err != nil {
			t.Fatalf("setup failed on %s: %v", sql, err)
		}
	}

	// Subquery with lowercase column alias/name matching uppercase schema DeptID
	// and multiple columns in departments table to catch random map iteration.
	whereClause := "DeptID IN (SELECT deptid FROM departments WHERE DepartmentName = 'Engineering')"

	for i := 0; i < 20; i++ {
		resolved, err := coord.resolveSubqueries(whereClause)
		if err != nil {
			t.Fatalf("run %d resolveSubqueries failed: %v", i, err)
		}

		// Must deterministically resolve to DeptID IN (10) and NEVER to 'Engineering' or 'ENG-01'
		if !strings.Contains(resolved, "DeptID IN (10)") {
			t.Fatalf("run %d: expected 'DeptID IN (10)', got: %q", i, resolved)
		}
	}

	// Also test NOT IN
	whereNotClause := "DeptID NOT IN (SELECT deptid FROM departments WHERE DepartmentName = 'Engineering')"
	for i := 0; i < 20; i++ {
		resolved, err := coord.resolveSubqueries(whereNotClause)
		if err != nil {
			t.Fatalf("run %d resolveSubqueries NOT IN failed: %v", i, err)
		}
		if !strings.Contains(resolved, "DeptID NOT IN ('10')") {
			t.Fatalf("run %d: expected 'DeptID NOT IN ('10')', got: %q", i, resolved)
		}
	}

	// Also test scalar subquery comparison: > (SELECT deptid FROM ...)
	whereScalarClause := "DeptID = (SELECT deptid FROM departments WHERE DepartmentName = 'Engineering')"
	for i := 0; i < 20; i++ {
		resolved, err := coord.resolveSubqueries(whereScalarClause)
		if err != nil {
			t.Fatalf("run %d resolveSubqueries scalar failed: %v", i, err)
		}
		if !strings.Contains(resolved, "DeptID = 10") {
			t.Fatalf("run %d: expected 'DeptID = 10', got: %q", i, resolved)
		}
	}
}

func TestRegression_IndexViewSubqueryWhere(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL("CREATE TABLE tab0(pk INTEGER PRIMARY KEY, col0 INTEGER, col1 FLOAT, col2 TEXT, col3 INTEGER, col4 FLOAT, col5 TEXT)"); err != nil {
		t.Fatalf("create table: %v", err)
	}

	sql := "SELECT pk, col0 FROM tab0 WHERE NOT (col4 <= 142.77 AND col4 = 64.41 AND col1 >= 487.86 AND (col4 IN (SELECT col1 FROM tab0 WHERE col4 = 521.70)))"
	res, err := coord.ExecuteSQL(sql)
	if err != nil {
		t.Fatalf("ExecuteSQL failed: %v", err)
	}
	t.Logf("rows: %d", len(res.Rows))

	coord.ExecuteSQL("CREATE TABLE tab1(pk INTEGER PRIMARY KEY, col0 INTEGER, col1 FLOAT, col2 TEXT, col3 INTEGER, col4 FLOAT, col5 TEXT)")
	coord.ExecuteSQL("CREATE INDEX idx_tab1_0 on tab1 (col0)")
	coord.ExecuteSQL("INSERT INTO tab1 VALUES(0,13,22.43,'zqarr',6,97.62,'tyywc')")
	sqlNullReal := "SELECT COUNT ( * ) AS col0 FROM tab1 AS cor0 WHERE CAST ( NULL AS REAL ) <= col0"
	expRes, _ := coord.ExecuteSQL("EXPLAIN " + sqlNullReal)
	for _, r := range expRes.Rows {
		t.Logf("PLAN sqlNullReal: %v", r)
	}
	resNullReal, err := coord.ExecuteSQL(sqlNullReal)
	if err != nil {
		t.Fatalf("sqlNullReal failed: %v", err)
	}
	t.Logf("resNullReal rows: %v", resNullReal.Rows)

	sqlDistinct13 := "SELECT DISTINCT 13 FROM tab1 WHERE - 77 <= col1"
	exp13, _ := coord.ExecuteSQL("EXPLAIN " + sqlDistinct13)
	for _, r := range exp13.Rows {
		t.Logf("PLAN sqlDistinct13: %v", r)
	}
	res13, err := coord.ExecuteSQL(sqlDistinct13)
	if err != nil {
		t.Fatalf("sqlDistinct13 failed: %v", err)
	}
	t.Logf("res13 rows: %v", res13.Rows)

	sql2 := "SELECT pk, col0 FROM tab0 WHERE NOT (col3 IN (SELECT col0 FROM tab0 WHERE col0 > 39))"
	p := coord.newPlanner()
	qInfo, err := p.ParseSelect(sql2)
	t.Logf("ParseSelect: qInfo.WhereClause=%q, err=%v", qInfo.WhereClause, err)
	err = p.DecorrelateSubqueries(qInfo, func(s string) bool { return true })
	t.Logf("Decorrelate: qInfo.WhereClause=%q, joins=%d, err=%v", qInfo.WhereClause, len(qInfo.Joins), err)

	res2, err := coord.ExecuteSQL(sql2)
	if err != nil {
		t.Fatalf("sql2 failed: %v", err)
	}
	t.Logf("sql2 rows: %d", len(res2.Rows))
}

func TestRegression_IndexBetweenBoundsRow2(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	coord.ExecuteSQL("CREATE TABLE tab0(pk INTEGER PRIMARY KEY, col0 INTEGER, col1 FLOAT, col2 TEXT, col3 INTEGER, col4 FLOAT, col5 TEXT)")
	coord.ExecuteSQL("INSERT INTO tab0 VALUES(0,13,22.43,'zqarr',6,97.62,'tyywc')")
	coord.ExecuteSQL("INSERT INTO tab0 VALUES(1,21,62.55,'qbncn',88,6.20,'wsnhp')")
	coord.ExecuteSQL("INSERT INTO tab0 VALUES(2,65,52.3,'mwuaq',7,33.85,'jjfjj')")
	coord.ExecuteSQL("INSERT INTO tab0 VALUES(3,66,26.95,'ibhby',74,36.19,'lpmpw')")
	coord.ExecuteSQL("INSERT INTO tab0 VALUES(4,89,63.36,'fazud',89,11.59,'ftlft')")
	coord.ExecuteSQL("INSERT INTO tab0 VALUES(5,28,83.88,'mjtst',94,8.80,'otcdd')")
	coord.ExecuteSQL("INSERT INTO tab0 VALUES(6,53,68.29,'xhglg',48,46.57,'jhkis')")
	coord.ExecuteSQL("INSERT INTO tab0 VALUES(7,74,76.21,'ujdsg',90,22.29,'qyjpt')")
	coord.ExecuteSQL("INSERT INTO tab0 VALUES(8,7,47.70,'cdhum',70,24.58,'skcdi')")
	coord.ExecuteSQL("INSERT INTO tab0 VALUES(9,38,23.86,'srugc',71,42.95,'dieej')")

	coord.ExecuteSQL("CREATE TABLE tab1(pk INTEGER PRIMARY KEY, col0 INTEGER, col1 FLOAT, col2 TEXT, col3 INTEGER, col4 FLOAT, col5 TEXT)")
	coord.ExecuteSQL("CREATE INDEX idx_tab1_0 on tab1 (col0)")
	coord.ExecuteSQL("CREATE INDEX idx_tab1_1 on tab1 (col1)")
	coord.ExecuteSQL("CREATE INDEX idx_tab1_3 on tab1 (col3)")
	coord.ExecuteSQL("CREATE INDEX idx_tab1_4 on tab1 (col4)")
	coord.ExecuteSQL("INSERT INTO tab1 SELECT * FROM tab0")

	sql := `SELECT pk FROM tab1 WHERE (col3 <= 87) AND (col3 IN (47,86,99) OR ((((col1 <= 63.17 AND (col0 IS NULL) OR (col4 >= 34.68) AND col3 < 93 AND (((((col3 = 58 AND (col0 IS NULL) AND col1 >= 20.19 AND col1 >= 65.57 AND col0 > 53 AND col4 >= 19.0) AND (col3 > 86) OR ((col1 <= 8.81 AND col3 < 41 AND col0 < 56 AND col0 >= 64 OR col3 IN (85,12,73) AND col1 IN (59.48,2.59,47.89,87.80,86.36,64.56) OR col0 < 55 AND col3 > 63 OR col0 <= 11 AND ((((col3 IS NULL) OR (col3 IS NULL) OR ((col4 >= 59.21)) OR col4 = 62.43 OR (col4 IS NULL) AND col3 <= 20 OR col3 >= 79 AND col4 < 79.7 OR col3 < 21 AND ((col1 BETWEEN 2.39 AND 68.94) OR (col4 > 12.5 AND (col4 = 69.88) OR (col0 > 14) OR col3 >= 67))))) AND col0 > 82 AND (col4 IS NULL) OR col0 > 14 AND (col3 > 74 AND ((col4 < 11.1 AND col4 > 85.3)) AND col0 <= 30 OR ((col3 <= 65)) AND col0 >= 41 AND (col4 < 94.87 OR (col0 > 51)) AND col0 > 68) AND col4 > 11.48 AND col3 < 59 AND col1 BETWEEN 0.24 AND 67.98 OR col1 >= 57.52)) AND (col3 < 38) AND col3 < 43) OR (((col4 < 71.18 OR (col1 IS NULL) AND col0 IN (42,22,67) OR (col1 < 84.38 AND col0 <= 17 AND col1 < 18.72 OR col4 <= 31.56 OR ((col0 IS NULL)) AND col0 BETWEEN 88 AND 14 AND (col3 >= 21 AND col1 IN (64.78,43.82,28.27) AND (col3 <= 99) OR col0 > 85) AND col3 < 27 OR col3 > 57) OR col3 > 7 AND (((col0 >= 6 AND col4 <= 34.60 AND ((((col1 < 23.40))) AND (((col4 IS NULL)))))) OR (col3 >= 3 AND col1 <= 31.78 OR ((col0 <= 63)))) OR col3 > 41 OR col0 < 67)) AND (col0 >= 19))) OR col4 = 39.58)) AND (col4 > 4.44) OR col3 > 74 OR col1 IS NULL OR col3 IN (SELECT col0 FROM tab1 WHERE (col1 < 66.45 OR col3 > 10 OR col4 IS NULL)) AND (col0 > 90 OR (col0 > 67) OR (col0 <= 79)) OR (col3 < 71 AND col0 > 82 OR (col1 IN (24.6,10.98) AND col1 > 88.78 OR (((((((col0 > 60 AND col4 >= 9.69 OR ((col3 <= 40)))))) AND ((col1 > 46.26) AND col1 BETWEEN 15.59 AND 64.97 AND ((col3 < 32)) AND ((col3 IN (19,41,60)))) OR col3 > 76))) AND (col0 > 78))) AND col0 IN (34,67,29) AND col0 < 82 AND col1 IS NULL OR col3 > 46 AND col0 IN (88) OR (((((col0 = 79 AND (col1 > 49.3 AND col3 IS NULL) AND (col0 > 63) AND col3 > 4)) AND (col1 <= 38.63 AND col3 > 83 AND col0 >= 97)) OR (col4 >= 49.84) OR col4 IS NULL) AND col4 IN (68.26) OR col0 = 40) OR (((col0 <= 57) AND (col0 < 62) AND col3 < 12 AND col0 IN (SELECT col3 FROM tab1 WHERE (col0 < 38) OR col3 IN (60,40,87,65))) OR col1 IS NULL AND (col0 IS NULL) OR col0 < 75) AND ((col1 > 29.72 OR (col0 BETWEEN 16 AND 80 AND col3 >= 63) OR col0 > 67) AND col0 < 40) OR ((col3 >= 67 AND (col1 = 58.0 OR (col0 < 2 AND col1 < 45.66) AND ((col4 < 3.41)) OR col3 < 56 OR (col3 <= 47 OR ((((col0 >= 77 OR col3 < 0 OR col0 > 77 AND col4 < 76.43)))))) AND col3 BETWEEN 77 AND 90)) AND col3 > 72 OR col0 <= 29 OR (((((col3 > 55 OR col3 < 77 AND ((col3 = 61)) AND col4 <= 90.35))) AND (((col0 > 80 OR (((col0 >= 89 AND (col0 IS NULL) AND col1 < 21.93))) AND col0 >= 22) OR col3 <= 6 AND col0 <= 86)))) AND ((col1 >= 24.44)) AND col0 > 42 AND (col0 = 53) OR col0 < 0)))))`

	p := coord.newPlanner()
	qInfo, _ := p.ParseSelect(sql)
	sch, _ := coord.getTable(nil, "tab1")
	pPlan := p.BuildPlan(qInfo, sch, 10)
	t.Logf("pPlan.RequiredCols = %v", pPlan.RequiredCols)
	if len(pPlan.Children) > 0 {
		t.Logf("pPlan child RequiredCols = %v", pPlan.Children[0].RequiredCols)
		if len(pPlan.Children[0].Children) > 0 {
			t.Logf("pPlan grandchild RequiredCols = %v", pPlan.Children[0].Children[0].RequiredCols)
		}
	}

	expRes, _ := coord.ExecuteSQL("EXPLAIN " + sql)
	for _, r := range expRes.Rows {
		t.Logf("PLAN: %v", r)
	}

	res, err := coord.ExecuteSQL(sql)
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	var pks []any
	for _, r := range res.Rows {
		pks = append(pks, r["pk"])
	}
	if len(pks) != 6 {
		t.Fatalf("expected 6 rows for tab1, got %d: %v", len(pks), pks)
	}
}

func TestRegression_BetweenNullLogic(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	coord.ExecuteSQL("CREATE TABLE tab0(pk INTEGER PRIMARY KEY, col0 INTEGER, col1 FLOAT, col2 TEXT, col3 INTEGER, col4 FLOAT, col5 TEXT)")
	coord.ExecuteSQL("INSERT INTO tab0 VALUES(0,6315,4591.25,'bphbr',5710,9969.54,'ntqly')")

	sql1 := "SELECT col3, col4, col3 * + + col4 / - col4 FROM tab0"
	r1, _ := coord.ExecuteSQL(sql1)
	t.Logf("r1: %+v", r1.Rows)

	sql := "SELECT + + col5 AS col0 FROM tab0 WHERE NOT col3 BETWEEN NULL AND col3 * + + col4 / - col4"
	res, err := coord.ExecuteSQL(sql)
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(res.Rows))
	}
}
