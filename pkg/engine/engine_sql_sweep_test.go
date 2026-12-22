package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestEngine_TableDriven_SQLSweep(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = eng.Close() }()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	setup := `
		CREATE TABLE sw_dept (id INT PRIMARY KEY, name VARCHAR(50));
		CREATE TABLE sw_emp (id INT PRIMARY KEY, dept_id INT, salary INT, name VARCHAR(50));
		CREATE INDEX idx_sw_emp_dept ON sw_emp(dept_id);
		INSERT INTO sw_dept VALUES (1, 'Eng'), (2, 'Sales'), (3, 'Ops');
		INSERT INTO sw_emp VALUES
			(1, 1, 100, 'Alice'),
			(2, 1, 200, 'Bob'),
			(3, 2, 150, 'Carol'),
			(4, 2, 250, 'Dave'),
			(5, 4, 300, 'Eve');
	`
	if _, err := coord.ExecuteSQL(setup); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	queries := []string{
		// Window functions & frames
		"SELECT id, ROW_NUMBER() OVER (PARTITION BY dept_id ORDER BY salary DESC) AS rn, RANK() OVER (ORDER BY salary) AS rk, DENSE_RANK() OVER (ORDER BY salary) AS drk, NTILE(2) OVER (ORDER BY id) AS nt FROM sw_emp;",
		"SELECT id, LAG(salary, 1, 0) OVER (ORDER BY id) AS prev_s, LEAD(salary, 1, 0) OVER (ORDER BY id) AS next_s, FIRST_VALUE(name) OVER (PARTITION BY dept_id ORDER BY salary) AS fv, LAST_VALUE(name) OVER (PARTITION BY dept_id ORDER BY salary ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING) AS lv FROM sw_emp;",
		"SELECT id, SUM(salary) OVER (ORDER BY id ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING) AS win_sum, AVG(salary) OVER (ORDER BY id RANGE BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS win_avg FROM sw_emp;",
		// Aggregates, DISTINCT, ROLLUP, CUBE, GROUPING SETS, STRING_AGG, JSON_OBJECTAGG
		"SELECT dept_id, COUNT(*) AS cnt, COUNT(DISTINCT salary) AS dcnt, SUM(salary) AS total, MIN(salary) AS mn, MAX(salary) AS mx, STRING_AGG(name, ',') AS names, JSON_OBJECTAGG(name, salary) AS jmap FROM sw_emp GROUP BY dept_id HAVING COUNT(*) >= 1;",
		"SELECT dept_id, SUM(salary) FROM sw_emp GROUP BY ROLLUP(dept_id);",
		"SELECT dept_id, SUM(salary) FROM sw_emp GROUP BY CUBE(dept_id);",
		"SELECT dept_id, SUM(salary) FROM sw_emp GROUP BY GROUPING SETS((dept_id), ());",
		// Joins & APPLY & Subqueries & Recursive CTE
		"SELECT d.name, e.name FROM sw_dept d INNER JOIN sw_emp e ON d.id = e.dept_id;",
		"SELECT d.name, e.name FROM sw_dept d LEFT JOIN sw_emp e ON d.id = e.dept_id;",
		"SELECT d.name, e.name FROM sw_dept d RIGHT JOIN sw_emp e ON d.id = e.dept_id;",
		"SELECT d.name, e.name FROM sw_dept d FULL OUTER JOIN sw_emp e ON d.id = e.dept_id;",
		"SELECT d.name, x.name FROM sw_dept d CROSS APPLY (SELECT TOP 1 e.name FROM sw_emp e WHERE e.dept_id = d.id ORDER BY e.salary DESC) x;",
		"SELECT d.name, x.name FROM sw_dept d OUTER APPLY (SELECT TOP 1 e.name FROM sw_emp e WHERE e.dept_id = d.id ORDER BY e.salary DESC) x;",
		"SELECT name FROM sw_dept d WHERE EXISTS (SELECT 1 FROM sw_emp e WHERE e.dept_id = d.id);",
		"SELECT name FROM sw_dept d WHERE NOT EXISTS (SELECT 1 FROM sw_emp e WHERE e.dept_id = d.id);",
		"SELECT name FROM sw_emp WHERE dept_id IN (SELECT id FROM sw_dept);",
		"WITH nums(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM nums WHERE n < 5) SELECT n FROM nums;",
		// Set Ops + OFFSET/FETCH
		"SELECT id FROM sw_dept UNION SELECT dept_id FROM sw_emp ORDER BY id;",
		"SELECT id FROM sw_dept UNION ALL SELECT dept_id FROM sw_emp;",
		"SELECT id FROM sw_dept INTERSECT SELECT dept_id FROM sw_emp;",
		"SELECT id FROM sw_dept EXCEPT SELECT dept_id FROM sw_emp;",
		"SELECT id, name FROM sw_emp ORDER BY id OFFSET 1 ROWS FETCH NEXT 2 ROWS ONLY;",
		// Views & ALTER TABLE
		"CREATE VIEW v_sw_emp AS SELECT id, name, salary FROM sw_emp WHERE salary >= 150;",
		"SELECT * FROM v_sw_emp ORDER BY id;",
		"DROP VIEW v_sw_emp;",
		"ALTER TABLE sw_dept ADD region VARCHAR(20) DEFAULT 'KR';",
		"ALTER TABLE sw_dept DROP COLUMN region;",
	}

	for _, q := range queries {
		res, err := coord.ExecuteSQL(q)
		if err != nil {
			t.Errorf("ExecuteSQL(%q) failed: %v", q, err)
			continue
		}
		if res == nil {
			t.Errorf("ExecuteSQL(%q) returned nil result", q)
		}
	}
}

func TestEngine_TableDriven_Pivot_Merge_AnyAll_And_Gather(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = eng.Close() }()

	cat := catalog.New(eng)
	cfg := DefaultConfig()
	coord := NewCoordinator(cat, eng, cfg)
	defer coord.Close()

	setup := `
		CREATE TABLE pm_dept (id INT PRIMARY KEY, name VARCHAR(50));
		CREATE TABLE pm_emp (id INT PRIMARY KEY, dept_id INT, salary INT);
		CREATE TABLE pm_tgt (id INT PRIMARY KEY, val INT);
		CREATE TABLE pm_src (id INT PRIMARY KEY, val INT);
		INSERT INTO pm_dept VALUES (1, 'Eng'), (2, 'Sales');
		INSERT INTO pm_emp VALUES (1, 1, 100), (2, 1, 200), (3, 2, 150);
		INSERT INTO pm_tgt VALUES (1, 10), (2, 20);
		INSERT INTO pm_src VALUES (2, 200), (3, 300);
	`
	if _, err := coord.ExecuteSQL(setup); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	queries := []string{
		// ANY / ALL / correlated scalar subquery
		"SELECT id FROM pm_emp WHERE salary > ANY (SELECT salary FROM pm_emp WHERE dept_id = 1);",
		"SELECT id FROM pm_emp WHERE salary >= ALL (SELECT salary FROM pm_emp WHERE dept_id = 1);",
		"SELECT d.name, (SELECT MAX(e.salary) FROM pm_emp e WHERE e.dept_id = d.id) AS max_sal FROM pm_dept d;",
		// PIVOT
		"SELECT * FROM (SELECT dept_id, salary FROM pm_emp) src PIVOT (SUM(salary) FOR dept_id IN ([1], [2])) p;",
		// MERGE
		"MERGE INTO pm_tgt AS t USING pm_src AS s ON t.id = s.id WHEN MATCHED THEN UPDATE SET t.val = s.val WHEN NOT MATCHED THEN INSERT (id, val) VALUES (s.id, s.val);",
		"SELECT id, val FROM pm_tgt ORDER BY id;",
	}

	for _, q := range queries {
		res, err := coord.ExecuteSQL(q)
		if err != nil {
			t.Errorf("ExecuteSQL(%q) failed: %v", q, err)
			continue
		}
		if res == nil {
			t.Errorf("ExecuteSQL(%q) returned nil", q)
		}
	}

	// Bulk table for GatherIterator parallel scan
	if err := eng.CreateTable(&storage.TableSchema{
		Name: "pm_big",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "v", Type: storage.TypeInt},
		},
	}); err != nil {
		t.Fatalf("CreateTable pm_big: %v", err)
	}
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = sess.Close() }()
	tx, _ := sess.BeginTx(storage.TxOptions{})
	recs := make([]storage.Record, 3000)
	for i := 0; i < 3000; i++ {
		recs[i] = storage.Record{"id": storage.IntValue(int64(i + 1)), "v": storage.IntValue(int64(i % 500))}
	}
	if err := tx.BatchInsert("pm_big", recs); err != nil {
		t.Fatalf("BatchInsert: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	if res, err := coord.ExecuteSQL("SELECT COUNT(*) AS cnt, SUM(v) AS total FROM pm_big WHERE v >= 100;"); err != nil || len(res.Rows) != 1 {
		t.Fatalf("parallel scan query failed: res=%v err=%v", res, err)
	}
}
