package engine

import (
	"context"
	"testing"
)

func TestEngine_PG_Regex_And_ILike(t *testing.T) {
	coord, cleanup := setupTestCoordinator(t)
	defer cleanup()
	ctx := context.Background()
	sessID := "test-regex-sess"

	// 1. Literal expressions evaluation
	tests := []struct {
		name     string
		sql      string
		expected int64
	}{
		{"ILike_Match", "SELECT CASE WHEN 'Hello World' ILIKE 'hello%' THEN 1 ELSE 0 END AS res;", 1},
		{"ILike_NoMatch", "SELECT CASE WHEN 'Hello World' ILIKE 'bye%' THEN 1 ELSE 0 END AS res;", 0},
		{"NotILike_Match", "SELECT CASE WHEN 'Hello World' NOT ILIKE 'bye%' THEN 1 ELSE 0 END AS res;", 1},
		{"NotILike_NoMatch", "SELECT CASE WHEN 'Hello World' NOT ILIKE 'hello%' THEN 1 ELSE 0 END AS res;", 0},
		{"Regex_CS_Match", "SELECT CASE WHEN 'abc123xyz' ~ '^[a-z]+[0-9]+[a-z]+$' THEN 1 ELSE 0 END AS res;", 1},
		{"Regex_CS_NoMatch", "SELECT CASE WHEN 'ABC123xyz' ~ '^[a-z]+[0-9]+[a-z]+$' THEN 1 ELSE 0 END AS res;", 0},
		{"Regex_CI_Match", "SELECT CASE WHEN 'ABC123xyz' ~* '^[a-z]+[0-9]+[a-z]+$' THEN 1 ELSE 0 END AS res;", 1},
		{"NotRegex_CS_Match", "SELECT CASE WHEN '123' !~ '^[a-z]+' THEN 1 ELSE 0 END AS res;", 1},
		{"NotRegex_CS_NoMatch", "SELECT CASE WHEN 'abc' !~ '^[a-z]+' THEN 1 ELSE 0 END AS res;", 0},
		{"NotRegex_CI_Match", "SELECT CASE WHEN '123' !~* '^[a-z]+' THEN 1 ELSE 0 END AS res;", 1},
		{"NotRegex_CI_NoMatch", "SELECT CASE WHEN 'ABC' !~* '^[a-z]+' THEN 1 ELSE 0 END AS res;", 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := coord.ExecuteSessionSQLContext(ctx, sessID, tt.sql)
			if err != nil {
				t.Fatalf("%s failed: %v", tt.name, err)
			}
			if len(res.Rows) == 0 {
				t.Fatalf("%s returned no rows", tt.name)
			}
			var got int64
			switch v := res.Rows[0]["res"].(type) {
			case int64:
				got = v
			case int:
				got = int64(v)
			case int32:
				got = int64(v)
			case float64:
				got = int64(v)
			default:
				t.Fatalf("%s returned non-integer: %v (%T)", tt.name, res.Rows[0]["res"], res.Rows[0]["res"])
			}
			if got != tt.expected {
				t.Errorf("%s: expected %d, got %d", tt.name, tt.expected, got)
			}
		})
	}

	// 2. Table-driven WHERE clause filtering with Volcano and Direct Fast-path
	_, err := coord.ExecuteSessionSQLContext(ctx, sessID, `
		CREATE TABLE test_regex_tbl (
			id INT PRIMARY KEY,
			name VARCHAR(50),
			code VARCHAR(50)
		);
	`)
	if err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}

	_, err = coord.ExecuteSessionSQLContext(ctx, sessID, `
		INSERT INTO test_regex_tbl (id, name, code) VALUES
			(1, 'Alice', 'ENG-101'),
			(2, 'BOB', 'sales-202'),
			(3, 'Charlie', 'MGR-303'),
			(4, 'david', 'eng-404');
	`)
	if err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	// Query with ~* (case-insensitive regex)
	resCI, err := coord.ExecuteSessionSQLContext(ctx, sessID, "SELECT id FROM test_regex_tbl WHERE code ~* '^eng-[0-9]+' ORDER BY id ASC;")
	if err != nil {
		t.Fatalf("SELECT with ~* failed: %v", err)
	}
	if len(resCI.Rows) != 2 {
		t.Fatalf("expected 2 rows for code ~* '^eng-[0-9]+', got %d: %+v", len(resCI.Rows), resCI.Rows)
	}

	// Query with ~ (case-sensitive regex)
	resCS, err := coord.ExecuteSessionSQLContext(ctx, sessID, "SELECT id FROM test_regex_tbl WHERE code ~ '^ENG-[0-9]+';")
	if err != nil {
		t.Fatalf("SELECT with ~ failed: %v", err)
	}
	if len(resCS.Rows) != 1 {
		t.Fatalf("expected 1 row for code ~ '^ENG-[0-9]+', got %d: %+v", len(resCS.Rows), resCS.Rows)
	}

	// Query with ILIKE
	resILike, err := coord.ExecuteSessionSQLContext(ctx, sessID, "SELECT id FROM test_regex_tbl WHERE name ILIKE 'bob';")
	if err != nil {
		t.Fatalf("SELECT with ILIKE failed: %v", err)
	}
	if len(resILike.Rows) != 1 || resILike.Rows[0]["id"] != int64(2) {
		t.Fatalf("expected bob with id=2, got %+v", resILike.Rows)
	}

	// Query with !~ (case-sensitive regex not match)
	resNotCS, err := coord.ExecuteSessionSQLContext(ctx, sessID, "SELECT id FROM test_regex_tbl WHERE code !~ '^[a-z]+' ORDER BY id ASC;")
	if err != nil {
		t.Fatalf("SELECT with !~ failed: %v", err)
	}
	if len(resNotCS.Rows) != 2 { // ENG-101 and MGR-303
		t.Fatalf("expected 2 rows for code !~ '^[a-z]+', got %d: %+v", len(resNotCS.Rows), resNotCS.Rows)
	}
}
