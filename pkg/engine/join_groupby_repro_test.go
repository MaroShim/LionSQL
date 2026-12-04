package engine

import (
	"fmt"
	"math/rand"
	"strconv"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestRegression_LeftJoinCoalesceSum(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	for _, q := range []string{
		`CREATE TABLE t_diff_a (id INT PRIMARY KEY, grp INT, a INT, b INT, f DOUBLE PRECISION, s VARCHAR(32), flag BOOLEAN)`,
		`CREATE TABLE t_diff_b (id INT PRIMARY KEY, grp INT, a INT, b INT, f DOUBLE PRECISION, s VARCHAR(32), flag BOOLEAN)`,
	} {
		if _, err := coord.ExecuteSQL(q); err != nil {
			t.Fatalf("DDL failed: %v", err)
		}
	}

	rngInit := rand.New(rand.NewSource(42))
	words := []string{"alpha", "beta", "gamma", "x1", "x2", "test", "NULL_str", ""}
	for _, tbl := range []string{"t_diff_a", "t_diff_b"} {
		for id := 1; id <= 100; id++ {
			grp := rngInit.Intn(10)
			aExpr := strconv.Itoa(rngInit.Intn(15) - 3)
			if rngInit.Intn(7) == 0 {
				aExpr = "NULL"
			}
			bExpr := strconv.Itoa(rngInit.Intn(15) - 3)
			if rngInit.Intn(7) == 0 {
				bExpr = "NULL"
			}
			fExpr := fmt.Sprintf("%.2f", float64(rngInit.Intn(200)-50)/10.0)
			if rngInit.Intn(7) == 0 {
				fExpr = "NULL"
			}
			sExpr := fmt.Sprintf("'%s'", words[rngInit.Intn(len(words))])
			if rngInit.Intn(7) == 0 {
				sExpr = "NULL"
			}
			flagExpr := fmt.Sprintf("%t", rngInit.Intn(2) == 0)
			if rngInit.Intn(7) == 0 {
				flagExpr = "NULL"
			}
			ins := fmt.Sprintf("INSERT INTO %s VALUES (%d, %d, %s, %s, %s, %s, %s)", tbl, id, grp, aExpr, bExpr, fExpr, sExpr, flagExpr)
			if _, err := coord.ExecuteSQL(ins); err != nil {
				t.Fatalf("INSERT failed: %v", err)
			}
		}
	}

	expRes, err := coord.ExecuteSQL(`EXPLAIN SELECT x.grp, COUNT(*) AS cnt, COALESCE(SUM(y.b), 0) AS s FROM t_diff_a x LEFT JOIN t_diff_b y ON x.a = y.a WHERE x.id IS DISTINCT FROM 5 GROUP BY x.grp ORDER BY x.grp`)
	if err == nil {
		for _, r := range expRes.Rows {
			t.Logf("EXPLAIN: %v", r)
		}
	}

	rawRes, err := coord.ExecuteSQL(`SELECT x.grp, COUNT(*) AS cnt, SUM(y.b) AS raw_s FROM t_diff_a x LEFT JOIN t_diff_b y ON x.a = y.a WHERE x.id IS DISTINCT FROM 5 GROUP BY x.grp ORDER BY x.grp`)
	if err != nil {
		t.Fatalf("raw Query failed: %v", err)
	}
	res, err := coord.ExecuteSQL(`SELECT x.grp, COUNT(*) AS cnt, COALESCE(SUM(y.b), 0) AS s FROM t_diff_a x LEFT JOIN t_diff_b y ON x.a = y.a WHERE x.id IS DISTINCT FROM 5 GROUP BY x.grp ORDER BY x.grp`)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if len(res.Rows) == 0 {
		t.Fatalf("expected rows, got 0")
	}
	t.Logf("raw row[0]: %+v", rawRes.Rows[0])
	t.Logf("coalesce row[0]: %+v", res.Rows[0])
	if fmt.Sprintf("%v", res.Rows[0]["s"]) != fmt.Sprintf("%v", rawRes.Rows[0]["raw_s"]) {
		t.Fatalf("mismatch between raw_s=%v and COALESCE(SUM(y.b),0)=%v", rawRes.Rows[0]["raw_s"], res.Rows[0]["s"])
	}
}
