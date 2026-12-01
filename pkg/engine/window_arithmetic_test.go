package engine

import (
	"fmt"
	"math"
	"strconv"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestWindowFunctionArithmeticExpressions(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE metrics (
			id INT PRIMARY KEY,
			dept VARCHAR(20),
			val INT
		);
	`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}

	if _, err := coord.ExecuteSQL(`
		INSERT INTO metrics (id, dept, val) VALUES
			(1, 'A', 10),
			(2, 'A', 25),
			(3, 'A', 40),
			(4, 'B', 100),
			(5, 'B', 130);
	`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	t.Run("RHS_Minus_LAG_WithNullFirstRow", func(t *testing.T) {
		res, err := coord.ExecuteSQL(`
			SELECT id, val - LAG(val) OVER (ORDER BY id) AS diff
			FROM metrics
			WHERE dept = 'A'
			ORDER BY id;
		`)
		if err != nil {
			t.Fatalf("query failed: %v", err)
		}
		if len(res.Rows) != 3 {
			t.Fatalf("expected 3 rows, got %d", len(res.Rows))
		}
		if res.Rows[0]["diff"] != nil {
			t.Errorf("row 0: expected nil diff, got %#v", res.Rows[0]["diff"])
		}
		if fmt.Sprintf("%v", res.Rows[1]["diff"]) != "15" {
			t.Errorf("row 1: expected diff=15, got %#v", res.Rows[1]["diff"])
		}
		if fmt.Sprintf("%v", res.Rows[2]["diff"]) != "15" {
			t.Errorf("row 2: expected diff=15, got %#v", res.Rows[2]["diff"])
		}
	})

	t.Run("RHS_Plus_LEAD_WithNullLastRow", func(t *testing.T) {
		res, err := coord.ExecuteSQL(`
			SELECT id, val + LEAD(val) OVER (ORDER BY id) AS next_sum
			FROM metrics
			WHERE dept = 'A'
			ORDER BY id;
		`)
		if err != nil {
			t.Fatalf("query failed: %v", err)
		}
		if len(res.Rows) != 3 {
			t.Fatalf("expected 3 rows, got %d", len(res.Rows))
		}
		if fmt.Sprintf("%v", res.Rows[0]["next_sum"]) != "35" {
			t.Errorf("row 0: expected next_sum=35, got %#v", res.Rows[0]["next_sum"])
		}
		if fmt.Sprintf("%v", res.Rows[1]["next_sum"]) != "65" {
			t.Errorf("row 1: expected next_sum=65, got %#v", res.Rows[1]["next_sum"])
		}
		if res.Rows[2]["next_sum"] != nil {
			t.Errorf("row 2: expected nil next_sum, got %#v", res.Rows[2]["next_sum"])
		}
	})

	t.Run("RHS_Minus_LAG_WithDefaultArg", func(t *testing.T) {
		res, err := coord.ExecuteSQL(`
			SELECT id, val - LAG(val, 1, 0) OVER (ORDER BY id) AS diff
			FROM metrics
			WHERE dept = 'A'
			ORDER BY id;
		`)
		if err != nil {
			t.Fatalf("query failed: %v", err)
		}
		expected := []string{"10", "15", "15"}
		for i, exp := range expected {
			if got := fmt.Sprintf("%v", res.Rows[i]["diff"]); got != exp {
				t.Errorf("row %d: expected diff=%s, got %s", i, exp, got)
			}
		}
	})

	t.Run("LHS_LAG_Plus_Constant", func(t *testing.T) {
		res, err := coord.ExecuteSQL(`
			SELECT id, LAG(val, 1, 0) OVER (ORDER BY id) + 5 AS shifted
			FROM metrics
			WHERE dept = 'A'
			ORDER BY id;
		`)
		if err != nil {
			t.Fatalf("query failed: %v", err)
		}
		expected := []string{"5", "15", "30"}
		for i, exp := range expected {
			if got := fmt.Sprintf("%v", res.Rows[i]["shifted"]); got != exp {
				t.Errorf("row %d: expected shifted=%s, got %s", i, exp, got)
			}
		}
	})

	t.Run("Dual_Window_LEAD_Minus_LAG", func(t *testing.T) {
		res, err := coord.ExecuteSQL(`
			SELECT id, LEAD(val, 1, 0) OVER (ORDER BY id) - LAG(val, 1, 0) OVER (ORDER BY id) AS span
			FROM metrics
			WHERE dept = 'A'
			ORDER BY id;
		`)
		if err != nil {
			t.Fatalf("query failed: %v", err)
		}
		// row 1: 25 - 0 = 25
		// row 2: 40 - 10 = 30
		// row 3: 0 - 25 = -25
		expected := []string{"25", "30", "-25"}
		for i, exp := range expected {
			if got := fmt.Sprintf("%v", res.Rows[i]["span"]); got != exp {
				t.Errorf("row %d: expected span=%s, got %s", i, exp, got)
			}
		}
	})

	t.Run("Parenthesized_And_Multiplied", func(t *testing.T) {
		res, err := coord.ExecuteSQL(`
			SELECT id, (val - LAG(val, 1, 0) OVER (ORDER BY id)) * 2 AS doubled
			FROM metrics
			WHERE dept = 'A'
			ORDER BY id;
		`)
		if err != nil {
			t.Fatalf("query failed: %v", err)
		}
		expected := []string{"20", "30", "30"}
		for i, exp := range expected {
			if got := fmt.Sprintf("%v", res.Rows[i]["doubled"]); got != exp {
				t.Errorf("row %d: expected doubled=%s, got %s", i, exp, got)
			}
		}
	})

	t.Run("COALESCE_Wrapping_Window_Arithmetic", func(t *testing.T) {
		res, err := coord.ExecuteSQL(`
			SELECT id, COALESCE(val - LAG(val) OVER (ORDER BY id), 0) AS safe_diff
			FROM metrics
			WHERE dept = 'A'
			ORDER BY id;
		`)
		if err != nil {
			t.Fatalf("query failed: %v", err)
		}
		expected := []string{"0", "15", "15"}
		for i, exp := range expected {
			if got := fmt.Sprintf("%v", res.Rows[i]["safe_diff"]); got != exp {
				t.Errorf("row %d: expected safe_diff=%s, got %s", i, exp, got)
			}
		}
	})

	t.Run("CASE_With_Duplicate_LAG", func(t *testing.T) {
		res, err := coord.ExecuteSQL(`
			SELECT id,
				CASE WHEN LAG(val) OVER (ORDER BY id) IS NULL THEN -1
				     ELSE val - LAG(val) OVER (ORDER BY id) END AS cdiff
			FROM metrics
			WHERE dept = 'A'
			ORDER BY id;
		`)
		if err != nil {
			t.Fatalf("query failed: %v", err)
		}
		expected := []string{"-1", "15", "15"}
		for i, exp := range expected {
			if got := fmt.Sprintf("%v", res.Rows[i]["cdiff"]); got != exp {
				t.Errorf("row %d: expected cdiff=%s, got %s", i, exp, got)
			}
		}
	})

	t.Run("RHS_Division_By_SUM_OVER", func(t *testing.T) {
		res, err := coord.ExecuteSQL(`
			SELECT id, val * 100.0 / SUM(val) OVER () AS pct
			FROM metrics
			WHERE dept = 'A'
			ORDER BY id;
		`)
		if err != nil {
			t.Fatalf("query failed: %v", err)
		}
		// sum = 75 -> 10/75*100 = 13.3333, 25/75*100 = 33.3333, 40/75*100 = 53.3333
		expected := []float64{1000.0 / 75.0, 2500.0 / 75.0, 4000.0 / 75.0}
		for i, exp := range expected {
			var got float64
			switch v := res.Rows[i]["pct"].(type) {
			case float64:
				got = v
			case int64:
				got = float64(v)
			case string:
				parsed, pErr := strconv.ParseFloat(v, 64)
				if pErr != nil {
					t.Fatalf("row %d: failed to parse pct string %q: %v", i, v, pErr)
				}
				got = parsed
			default:
				t.Fatalf("row %d: unexpected pct type %T (%v)", i, v, v)
			}
			if math.Abs(got-exp) > 0.01 {
				t.Errorf("row %d: expected pct=%.4f, got %.4f", i, exp, got)
			}
		}
	})

	t.Run("Partitioned_FIRST_VALUE_RHS", func(t *testing.T) {
		res, err := coord.ExecuteSQL(`
			SELECT id, val - FIRST_VALUE(val) OVER (PARTITION BY dept ORDER BY id) AS from_first
			FROM metrics
			ORDER BY id;
		`)
		if err != nil {
			t.Fatalf("query failed: %v", err)
		}
		expected := []string{"0", "15", "30", "0", "30"}
		for i, exp := range expected {
			if got := fmt.Sprintf("%v", res.Rows[i]["from_first"]); got != exp {
				t.Errorf("row %d: expected from_first=%s, got %s", i, exp, got)
			}
		}
	})

	t.Run("RHS_ROW_NUMBER_And_OrderByAlias", func(t *testing.T) {
		res, err := coord.ExecuteSQL(`
			SELECT id, val - ROW_NUMBER() OVER (ORDER BY id) AS rn_diff
			FROM metrics
			WHERE dept = 'A'
			ORDER BY rn_diff DESC;
		`)
		if err != nil {
			t.Fatalf("query failed: %v", err)
		}
		// id=1: 10-1=9, id=2: 25-2=23, id=3: 40-3=37 -> DESC: 37, 23, 9
		expected := []string{"37", "23", "9"}
		for i, exp := range expected {
			if got := fmt.Sprintf("%v", res.Rows[i]["rn_diff"]); got != exp {
				t.Errorf("row %d: expected rn_diff=%s, got %s", i, exp, got)
			}
		}
	})

	t.Run("RHS_WithoutAlias_And_StarProjection", func(t *testing.T) {
		res, err := coord.ExecuteSQL(`
			SELECT *, val - LAG(val, 1, 0) OVER (ORDER BY id)
			FROM metrics
			WHERE dept = 'A'
			ORDER BY id;
		`)
		if err != nil {
			t.Fatalf("query failed: %v", err)
		}
		if len(res.Columns) != 4 {
			t.Fatalf("expected 4 columns (id, dept, val, expr), got %v", res.Columns)
		}
		lastCol := res.Columns[3]
		expected := []string{"10", "15", "15"}
		for i, exp := range expected {
			if got := fmt.Sprintf("%v", res.Rows[i][lastCol]); got != exp {
				t.Errorf("row %d: expected %s=%s, got %s", i, lastCol, exp, got)
			}
		}
	})

	t.Run("RHS_PERCENTILE_CONT_WithinGroup", func(t *testing.T) {
		res, err := coord.ExecuteSQL(`
			SELECT id, val - PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY val) OVER () AS med_diff
			FROM metrics
			WHERE dept = 'A'
			ORDER BY id;
		`)
		if err != nil {
			t.Fatalf("query failed: %v", err)
		}
		// median of (10, 25, 40) = 25 -> diffs: -15, 0, 15
		expected := []float64{-15, 0, 15}
		for i, exp := range expected {
			got, pErr := strconv.ParseFloat(fmt.Sprintf("%v", res.Rows[i]["med_diff"]), 64)
			if pErr != nil {
				t.Fatalf("row %d: failed to parse med_diff %#v: %v", i, res.Rows[i]["med_diff"], pErr)
			}
			if math.Abs(got-exp) > 0.01 {
				t.Errorf("row %d: expected med_diff=%.2f, got %.2f", i, exp, got)
			}
		}
	})
}
