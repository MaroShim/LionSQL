package engine_test

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
)

func TestLogicalNamespace_Stage1_DatabaseIsolation(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer coord.Close()

	// 1. Default DB (master): create employees(id, name) and insert Alice
	if _, err := coord.ExecuteSessionSQL("sess-main", `
		CREATE TABLE employees (id INT PRIMARY KEY, name VARCHAR(50));
		INSERT INTO employees (id, name) VALUES (1, 'Alice');
	`); err != nil {
		t.Fatalf("default DB setup failed: %v", err)
	}

	// 2. Create isolated logical database and switch to it
	if _, err := coord.ExecuteSessionSQL("sess-test", `
		CREATE DATABASE grove_p1_test;
		USE grove_p1_test;
	`); err != nil {
		t.Fatalf("CREATE DATABASE / USE failed: %v", err)
	}

	// Duplicate CREATE DATABASE without IF NOT EXISTS must fail; with IF NOT EXISTS must succeed
	if _, err := coord.ExecuteSessionSQL("sess-test", `CREATE DATABASE grove_p1_test;`); err == nil {
		t.Fatalf("expected error on duplicate CREATE DATABASE")
	}
	if _, err := coord.ExecuteSessionSQL("sess-test", `CREATE DATABASE IF NOT EXISTS grove_p1_test;`); err != nil {
		t.Fatalf("CREATE DATABASE IF NOT EXISTS failed: %v", err)
	}

	// 3. Create employees with DIFFERENT schema in grove_p1_test -> zero collision
	if _, err := coord.ExecuteSessionSQL("sess-test", `
		CREATE TABLE departments (id INT PRIMARY KEY, title VARCHAR(50));
		CREATE TABLE employees (id INT PRIMARY KEY, employee_number VARCHAR(50), dept_id INT);
		INSERT INTO departments (id, title) VALUES (10, 'Engineering');
		INSERT INTO employees (id, employee_number, dept_id) VALUES (1, 'EMP-001', 10);
	`); err != nil {
		t.Fatalf("isolated DB DDL/DML failed: %v", err)
	}

	// 4. Verify PK-bypass & JOIN in isolated DB
	resPK, err := coord.ExecuteSessionSQL("sess-test", `SELECT employee_number FROM employees WHERE id = 1;`)
	if err != nil || len(resPK.Rows) != 1 || resPK.Rows[0]["employee_number"] != "EMP-001" {
		t.Fatalf("isolated DB PK lookup failed: err=%v rows=%+v", err, resPK)
	}

	resJoin, err := coord.ExecuteSessionSQL("sess-test", `
		SELECT e.employee_number, d.title
		FROM employees e
		JOIN departments d ON e.dept_id = d.id
		WHERE e.id = 1;
	`)
	if err != nil || len(resJoin.Rows) != 1 || resJoin.Rows[0]["title"] != "Engineering" {
		t.Fatalf("isolated DB JOIN failed: err=%v rows=%+v", err, resJoin)
	}

	// 5. Update & Delete in isolated DB must not touch default DB
	if _, err := coord.ExecuteSessionSQL("sess-test", `UPDATE employees SET employee_number = 'EMP-999' WHERE id = 1;`); err != nil {
		t.Fatalf("isolated DB UPDATE failed: %v", err)
	}

	// 6. Verify default DB employees is completely untouched
	resMain, err := coord.ExecuteSessionSQL("sess-main", `SELECT name FROM employees WHERE id = 1;`)
	if err != nil || len(resMain.Rows) != 1 || resMain.Rows[0]["name"] != "Alice" {
		t.Fatalf("default DB employees corrupted: err=%v rows=%+v", err, resMain)
	}

	// 7. Explicit 3-tier reference from default DB
	res3Tier, err := coord.ExecuteSessionSQL("sess-main", `SELECT employee_number FROM grove_p1_test.dbo.employees WHERE id = 1;`)
	if err != nil || len(res3Tier.Rows) != 1 || res3Tier.Rows[0]["employee_number"] != "EMP-999" {
		t.Fatalf("3-tier reference failed: err=%v rows=%+v", err, res3Tier)
	}

	// 8. DROP DATABASE removes isolated tables but preserves default DB
	if _, err := coord.ExecuteSessionSQL("sess-main", `DROP DATABASE grove_p1_test;`); err != nil {
		t.Fatalf("DROP DATABASE failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("sess-main", `SELECT * FROM grove_p1_test.dbo.departments;`); err == nil {
		t.Fatalf("expected error querying dropped database table")
	}
	resMainAfter, err := coord.ExecuteSessionSQL("sess-main", `SELECT name FROM employees WHERE id = 1;`)
	if err != nil || len(resMainAfter.Rows) != 1 || resMainAfter.Rows[0]["name"] != "Alice" {
		t.Fatalf("default DB affected by DROP DATABASE: err=%v rows=%+v", err, resMainAfter)
	}
}
