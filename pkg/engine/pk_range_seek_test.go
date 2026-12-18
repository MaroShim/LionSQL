//go:build wiredtiger

package engine_test

import (
	"fmt"
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
)

func runPKRangeSeekSuite(t *testing.T, coord *engine.Coordinator) {
	t.Helper()
	if _, err := coord.ExecuteSQL(`CREATE TABLE pk_range_items (id INT PRIMARY KEY, val INT NOT NULL);`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	for batch := 1; batch <= 5000; batch += 500 {
		var sb strings.Builder
		sb.WriteString("INSERT INTO pk_range_items (id, val) VALUES ")
		for i := batch; i < batch+500; i++ {
			if i > batch {
				sb.WriteByte(',')
			}
			fmt.Fprintf(&sb, "(%d, %d)", i, i*10)
		}
		if _, err := coord.ExecuteSQL(sb.String()); err != nil {
			t.Fatalf("INSERT batch %d failed: %v", batch, err)
		}
	}
	if _, err := coord.AnalyzeTable("pk_range_items"); err != nil {
		t.Fatalf("AnalyzeTable failed: %v", err)
	}

	// 1. EXPLAIN must select Index Scan on __pk__ for BETWEEN
	expRes, err := coord.ExecuteSQL(`EXPLAIN SELECT id, val FROM pk_range_items WHERE id BETWEEN 100 AND 199;`)
	if err != nil {
		t.Fatalf("EXPLAIN failed: %v", err)
	}
	var planLines []string
	if len(expRes.Columns) > 0 {
		col0 := expRes.Columns[0]
		for _, r := range expRes.Rows {
			planLines = append(planLines, fmt.Sprintf("%v", r[col0]))
		}
	}
	planText := strings.Join(planLines, "\n")
	if !strings.Contains(planText, "Index Scan") || !strings.Contains(planText, "__pk__") {
		t.Fatalf("expected Index Scan on __pk__, got:\n%s", planText)
	}

	// 2. Normal bounded range (100..199 -> 100 rows, sum = 149500)
	res, err := coord.ExecuteSQL(`SELECT COUNT(*) AS cnt, SUM(val) AS total FROM pk_range_items WHERE id BETWEEN 100 AND 199;`)
	if err != nil {
		t.Fatalf("BETWEEN 100 AND 199 failed: %v", err)
	}
	if len(res.Rows) != 1 || fmt.Sprintf("%v", res.Rows[0]["cnt"]) != "100" || fmt.Sprintf("%v", res.Rows[0]["total"]) != "149500" {
		t.Fatalf("unexpected BETWEEN 100..199 result: %v", res.Rows)
	}

	// 3. Reversed/empty range (200..100 -> 0 rows)
	emptyRes, err := coord.ExecuteSQL(`SELECT id FROM pk_range_items WHERE id BETWEEN 200 AND 100;`)
	if err != nil {
		t.Fatalf("BETWEEN 200 AND 100 failed: %v", err)
	}
	if len(emptyRes.Rows) != 0 {
		t.Fatalf("expected 0 rows for reversed BETWEEN, got %d", len(emptyRes.Rows))
	}

	// 4. Large range (>= maxPKRangeSeek 4096) fallback to scan + filter must still return exact count
	largeRes, err := coord.ExecuteSQL(`SELECT COUNT(*) AS cnt FROM pk_range_items WHERE id BETWEEN 1 AND 4500;`)
	if err != nil {
		t.Fatalf("BETWEEN 1 AND 4500 failed: %v", err)
	}
	if len(largeRes.Rows) != 1 || fmt.Sprintf("%v", largeRes.Rows[0]["cnt"]) != "4500" {
		t.Fatalf("expected 4500 rows for large BETWEEN, got %v", largeRes.Rows)
	}

	// 5. Signed int64 overflow guard: MinInt64..MaxInt64 must fall back to full scan, never enter pkRangeMode
	overflowRes, err := coord.ExecuteSQL(`SELECT COUNT(*) AS cnt FROM pk_range_items WHERE id BETWEEN -9223372036854775808 AND 9223372036854775807;`)
	if err != nil {
		t.Fatalf("extreme BETWEEN failed: %v", err)
	}
	if len(overflowRes.Rows) != 1 || fmt.Sprintf("%v", overflowRes.Rows[0]["cnt"]) != "5000" {
		t.Fatalf("expected 5000 rows for extreme BETWEEN, got %v", overflowRes.Rows)
	}

	// 6. Non-literal BETWEEN bound on secondary index must preserve Filter and return exact rows
	if _, err := coord.ExecuteSQL(`CREATE INDEX idx_pk_range_val ON pk_range_items (val);`); err != nil {
		t.Fatalf("CREATE INDEX failed: %v", err)
	}
	nonLitRes, err := coord.ExecuteSQL(`SELECT COUNT(*) AS cnt FROM pk_range_items WHERE val BETWEEN 100 AND id * 5;`)
	if err != nil {
		t.Fatalf("non-literal BETWEEN failed: %v", err)
	}
	// Since val = id * 10 > id * 5 for all positive id, 0 rows must match.
	if len(nonLitRes.Rows) != 1 || fmt.Sprintf("%v", nonLitRes.Rows[0]["cnt"]) != "0" {
		t.Fatalf("expected 0 rows for val BETWEEN 100 AND id*5, got %v", nonLitRes.Rows)
	}

	// Regression: wide integer PK range (>= maxPKRangeSeek=4096) falls back to unsorted
	// table scan, so ORDER BY id must NOT be bypassed by __pk__ IndexScan.
	wideRes, err := coord.ExecuteSQL(`SELECT id FROM pk_range_items WHERE id BETWEEN -1 AND 2147483647 ORDER BY id LIMIT 15;`)
	if err != nil {
		t.Fatalf("wide PK BETWEEN ORDER BY failed: %v", err)
	}
	if len(wideRes.Rows) != 15 {
		t.Fatalf("expected 15 rows from wide PK BETWEEN ORDER BY, got %d", len(wideRes.Rows))
	}
	for i, row := range wideRes.Rows {
		want := fmt.Sprintf("%d", i+1)
		if got := fmt.Sprintf("%v", row["id"]); got != want {
			t.Fatalf("wide PK BETWEEN ORDER BY row %d: expected id=%s, got %s", i, want, got)
		}
	}

	// Regression: IN (...) multi-seek must NOT bypass ORDER BY id.
	inOrderRes, err := coord.ExecuteSQL(`SELECT id FROM pk_range_items WHERE id IN (11, 2, 10, 1) ORDER BY id;`)
	if err != nil {
		t.Fatalf("IN multi-seek ORDER BY failed: %v", err)
	}
	wantIn := []string{"1", "2", "10", "11"}
	if len(inOrderRes.Rows) != len(wantIn) {
		t.Fatalf("expected %d rows for IN ORDER BY, got %d", len(wantIn), len(inOrderRes.Rows))
	}
	for i, w := range wantIn {
		if got := fmt.Sprintf("%v", inOrderRes.Rows[i]["id"]); got != w {
			t.Fatalf("IN ORDER BY row %d: expected id=%s, got %s", i, w, got)
		}
	}
}

func TestPKRangeSeek_Compact(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("memengine open failed: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer coord.Close()
	runPKRangeSeekSuite(t, coord)
}

func TestPKRangeSeek_WiredTiger(t *testing.T) {
	coord, _, cleanup := startTestWTCoordinator(t)
	defer cleanup()
	runPKRangeSeekSuite(t, coord)
}
