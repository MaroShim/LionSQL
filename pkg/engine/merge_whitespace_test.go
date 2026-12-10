package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestMerge_PreservesWhitespaceString(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE sp_ms_4_mut (id INT PRIMARY KEY, c4 NVARCHAR(64))`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO sp_ms_4_mut (id, c4) VALUES (13, 'init')`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	// 1. WHEN MATCHED -> UPDATE SET c4 = s.v where s.v is a single space N' '
	if _, err := coord.ExecuteSQL(`MERGE INTO sp_ms_4_mut AS t USING (SELECT 13 AS id, N' ' AS v) AS s ON t.id = s.id WHEN MATCHED THEN UPDATE SET c4 = s.v WHEN NOT MATCHED THEN INSERT (id, c4) VALUES (s.id, s.v)`); err != nil {
		t.Fatalf("MERGE UPDATE failed: %v", err)
	}
	// 2. WHEN NOT MATCHED -> INSERT (id, c4) VALUES (s.id, s.v) where s.v is '  pad  '
	if _, err := coord.ExecuteSQL(`MERGE INTO sp_ms_4_mut AS t USING (SELECT 14 AS id, N'  pad  ' AS v) AS s ON t.id = s.id WHEN MATCHED THEN UPDATE SET c4 = s.v WHEN NOT MATCHED THEN INSERT (id, c4) VALUES (s.id, s.v)`); err != nil {
		t.Fatalf("MERGE INSERT failed: %v", err)
	}

	res, err := coord.ExecuteSQL(`SELECT id, c4 FROM sp_ms_4_mut ORDER BY id ASC`)
	if err != nil {
		t.Fatalf("SELECT verify failed: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("got %d rows, want 2", len(res.Rows))
	}
	if got := res.Rows[0]["c4"]; got != " " {
		t.Fatalf("row 13 c4 = %q, want single space %q", got, " ")
	}
	if got := res.Rows[1]["c4"]; got != "  pad  " {
		t.Fatalf("row 14 c4 = %q, want %q", got, "  pad  ")
	}
}
