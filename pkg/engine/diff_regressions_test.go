package engine

import (
	"fmt"
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestRegression_DistinctOrderedLimit(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE t_do (id INT PRIMARY KEY, a INT, b INT)`); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	// Insert 30 rows with only 25 distinct (a, b) pairs, with duplicates at the top of ORDER BY
	for i := 1; i <= 30; i++ {
		a := 10 - (i / 3)
		b := i % 5
		if i <= 6 {
			a = 10
			b = 1
		}
		if _, err := coord.ExecuteSQL(
			"INSERT INTO t_do VALUES (" + itoa(i) + ", " + itoa(a) + ", " + itoa(b) + ")",
		); err != nil {
			t.Fatalf("INSERT failed: %v", err)
		}
	}

	res, err := coord.ExecuteSQL(`SELECT DISTINCT a, b FROM t_do WHERE a IS NOT NULL ORDER BY a DESC NULLS LAST, b ASC NULLS LAST LIMIT 10`)
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	if len(res.Rows) != 10 {
		t.Fatalf("expected 10 distinct rows after LIMIT 10, got %d", len(res.Rows))
	}
}

func TestRegression_NestedCTE3JoinGroupBy(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE t_a (id INT PRIMARY KEY, grp INT, a INT, flag BOOLEAN)`); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE TABLE t_b (id INT PRIMARY KEY, grp INT, a INT)`); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_a VALUES (1, 6, 5, false), (2, 6, 5, false)`); err != nil {
		t.Fatalf("INSERT t_a failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_b VALUES (1, 0, 5), (2, 0, 5), (3, 0, 5)`); err != nil {
		t.Fatalf("INSERT t_b failed: %v", err)
	}

	res, err := coord.ExecuteSQL(`WITH c1 AS (SELECT id, grp, a FROM t_a WHERE flag = false), c2 AS (SELECT c1.grp, COUNT(*) AS cnt FROM c1 JOIN t_b y ON c1.a = y.a GROUP BY c1.grp), c3 AS (SELECT grp, cnt FROM c2 WHERE cnt > 0) SELECT grp, cnt FROM c3 ORDER BY grp`)
	if err != nil {
		t.Fatalf("CTE SELECT failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d: %+v", len(res.Rows), res.Rows)
	}
	if res.Rows[0]["cnt"] != int64(6) {
		t.Fatalf("expected cnt=6, got %+v", res.Rows[0])
	}
}

func TestRegression_BoolAndBoolOr(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE t_ba (id INT PRIMARY KEY, grp INT, flag BOOLEAN)`); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	for _, ins := range []string{
		`INSERT INTO t_ba VALUES (1, 1, true)`,
		`INSERT INTO t_ba VALUES (2, 1, false)`,
		`INSERT INTO t_ba VALUES (3, 1, NULL)`,
		`INSERT INTO t_ba VALUES (4, 2, true)`,
		`INSERT INTO t_ba VALUES (5, 2, true)`,
		`INSERT INTO t_ba VALUES (6, 3, false)`,
		`INSERT INTO t_ba VALUES (7, 4, NULL)`,
	} {
		if _, err := coord.ExecuteSQL(ins); err != nil {
			t.Fatalf("INSERT failed: %v", err)
		}
	}

	res, err := coord.ExecuteSQL(`SELECT grp, BOOL_AND(flag) AS ba, BOOL_OR(flag) AS bo FROM t_ba GROUP BY grp ORDER BY grp`)
	if err != nil {
		t.Fatalf("BOOL_AND/BOOL_OR query failed: %v", err)
	}
	if len(res.Rows) != 4 {
		t.Fatalf("expected 4 rows, got %d", len(res.Rows))
	}
	if res.Rows[0]["ba"] != false || res.Rows[0]["bo"] != true {
		t.Fatalf("grp 1 unexpected: %+v", res.Rows[0])
	}
	if res.Rows[1]["ba"] != true || res.Rows[1]["bo"] != true {
		t.Fatalf("grp 2 unexpected: %+v", res.Rows[1])
	}
	if res.Rows[2]["ba"] != false || res.Rows[2]["bo"] != false {
		t.Fatalf("grp 3 unexpected: %+v", res.Rows[2])
	}
	if res.Rows[3]["ba"] != nil || res.Rows[3]["bo"] != nil {
		t.Fatalf("grp 4 unexpected (expected NULL): %+v", res.Rows[3])
	}
}

func TestRegression_TupleInSubquery(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE t_ta (id INT PRIMARY KEY, a INT, b INT)`); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE TABLE t_tb (id INT PRIMARY KEY, a INT, b INT, flag BOOLEAN)`); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	for _, ins := range []string{
		`INSERT INTO t_ta VALUES (1, 1, 10), (2, 1, 20), (3, 2, 30), (4, NULL, 10)`,
		`INSERT INTO t_tb VALUES (1, 1, 10, true), (2, 2, 30, false), (3, 1, 20, true)`,
	} {
		if _, err := coord.ExecuteSQL(ins); err != nil {
			t.Fatalf("INSERT failed: %v", err)
		}
	}

	res, err := coord.ExecuteSQL(`SELECT id, a, b FROM t_ta WHERE (a, b) IN (SELECT a, b FROM t_tb WHERE flag = true) ORDER BY id`)
	if err != nil {
		t.Fatalf("tuple IN subquery failed: %v", err)
	}
	if len(res.Rows) != 2 || res.Rows[0]["id"] != int64(1) || res.Rows[1]["id"] != int64(2) {
		t.Fatalf("expected ids [1, 2], got %+v", res.Rows)
	}
}

func TestRegression_PreparedDMLPlan_AutocommitVsExplicitTx(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	cfg := DefaultConfig()
	cfg.MaxConflictSpinRetries = 3
	coord := NewCoordinator(cat, eng, cfg)
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE t_pdml (id INT PRIMARY KEY, v INT)`); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_pdml VALUES (1, 10)`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	dmlPlan, err := coord.PrepareDMLPlan(`UPDATE t_pdml SET v = v + 1 WHERE id = $1`)
	if err != nil || dmlPlan == nil {
		t.Fatalf("expected non-nil DMLPlan, err=%v", err)
	}

	// Hold an uncommitted explicit conflict in another session
	if _, err := coord.ExecuteSessionSQL("holder", "BEGIN TRANSACTION;"); err != nil {
		t.Fatalf("holder BEGIN failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("holder", "UPDATE t_pdml SET v = 99 WHERE id = 1;"); err != nil {
		t.Fatalf("holder UPDATE failed: %v", err)
	}
	defer func() {
		_, _ = coord.ExecuteSessionSQL("holder", "ROLLBACK TRANSACTION;")
	}()

	// 1. Explicit tx must NOT auto-retry (0 retries)
	if _, err := coord.ExecuteSessionSQL("exp_sess", "BEGIN TRANSACTION;"); err != nil {
		t.Fatalf("exp_sess BEGIN failed: %v", err)
	}
	retriesBefore := coord.Metrics().ConflictRetries()
	_, err = coord.ExecutePreparedDMLPlan("exp_sess", dmlPlan, []storage.Value{storage.IntValue(1)}, nil)
	if err == nil || !storage.IsWriteConflict(err) {
		t.Fatalf("expected write conflict in explicit tx, got: %v", err)
	}
	if got := coord.Metrics().ConflictRetries() - retriesBefore; got != 0 {
		t.Fatalf("explicit tx must do 0 retries, got %d", got)
	}
	_, _ = coord.ExecuteSessionSQL("exp_sess", "ROLLBACK TRANSACTION;")

	// 2. Top-level autocommit tx MUST retry (3 retries against static holder)
	retriesBefore = coord.Metrics().ConflictRetries()
	_, err = coord.ExecutePreparedDMLPlan("auto_sess", dmlPlan, []storage.Value{storage.IntValue(1)}, nil)
	if err == nil || !storage.IsWriteConflict(err) {
		t.Fatalf("expected write conflict in autocommit tx, got: %v", err)
	}
	if got := coord.Metrics().ConflictRetries() - retriesBefore; got != 3 {
		t.Fatalf("expected exact 3 retries in autocommit tx, got %d", got)
	}
}

func TestRegression_LeftRightAndLimitZero(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE t_lr (id INT PRIMARY KEY, s VARCHAR(50))`); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_lr VALUES (1, 'abcdef'), (2, 'xyz'), (3, NULL)`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	res, err := coord.ExecuteSQL(`SELECT id, LEFT(s, 3) AS l3, RIGHT(s, 2) AS r2 FROM t_lr ORDER BY id`)
	if err != nil {
		t.Fatalf("LEFT/RIGHT query failed: %v", err)
	}
	if len(res.Rows) != 3 {
		t.Fatalf("expected 3 rows, got %d", len(res.Rows))
	}
	if res.Rows[0]["l3"] != "abc" || res.Rows[0]["r2"] != "ef" {
		t.Fatalf("unexpected row 0: %+v", res.Rows[0])
	}

	res0, err := coord.ExecuteSQL(`SELECT id, s FROM t_lr WHERE id = 1 ORDER BY id LIMIT 0`)
	if err != nil {
		t.Fatalf("LIMIT 0 query failed: %v", err)
	}
	if len(res0.Rows) != 0 {
		t.Fatalf("expected 0 rows for LIMIT 0, got %d (%+v)", len(res0.Rows), res0.Rows)
	}
}

func TestRegression_DerivedTableCorrelatedScalarSubquery(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE t_dt_subq (id INT PRIMARY KEY, c2 INT)`); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_dt_subq VALUES (1, 10), (2, 20), (3, 30), (4, 40)`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	qA := `SELECT id, MAX(CASE WHEN id % 2 = 0 THEN c2 ELSE NULL END) AS even_val, MAX(CASE WHEN id % 2 != 0 THEN c2 ELSE NULL END) AS odd_val FROM t_dt_subq GROUP BY id ORDER BY id ASC;`
	qB := `SELECT t1.id, (SELECT MAX(t2.c2) FROM t_dt_subq t2 WHERE t2.id = t1.id AND t2.id % 2 = 0) AS even_val, (SELECT MAX(t3.c2) FROM t_dt_subq t3 WHERE t3.id = t1.id AND t3.id % 2 != 0) AS odd_val FROM (SELECT DISTINCT id FROM t_dt_subq) AS t1 ORDER BY t1.id ASC;`

	resA, err := coord.ExecuteSessionSQL("s1", qA)
	if err != nil {
		t.Fatalf("QueryA failed: %v", err)
	}
	resB, err := coord.ExecuteSessionSQL("s1", qB)
	if err != nil {
		t.Fatalf("QueryB failed: %v", err)
	}
	if len(resA.Rows) != len(resB.Rows) {
		t.Fatalf("row count mismatch: %d vs %d", len(resA.Rows), len(resB.Rows))
	}
}

func TestRegression_TrimAndAggFilter(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE t_tf (id INT PRIMARY KEY, grp VARCHAR(10), b INT, flag BOOLEAN, s VARCHAR(20))`); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_tf VALUES (1, 'A', 10, true, 'xxabc12'), (2, 'A', 20, false, 'x'), (3, 'B', 30, NULL, '12')`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	resTrim, err := coord.ExecuteSQL(`SELECT id, LTRIM(COALESCE(s, ''), 'x') AS lt, RTRIM(COALESCE(s, ''), '12') AS rt FROM t_tf ORDER BY id`)
	if err != nil {
		t.Fatalf("TRIM query failed: %v", err)
	}
	if resTrim.Rows[0]["lt"] != "abc12" || resTrim.Rows[0]["rt"] != "xxabc" {
		t.Fatalf("unexpected trim row 0: %+v", resTrim.Rows[0])
	}
	if resTrim.Rows[1]["lt"] != "" || resTrim.Rows[2]["rt"] != "" {
		t.Fatalf("expected empty strings for trimmed rows, got row1=%+v row2=%+v", resTrim.Rows[1], resTrim.Rows[2])
	}

	resFilt, err := coord.ExecuteSQL(`SELECT grp, COALESCE(SUM(b) FILTER (WHERE flag = true), 0) AS s_true FROM t_tf GROUP BY grp ORDER BY grp`)
	if err != nil {
		t.Fatalf("FILTER query failed: %v", err)
	}
	if len(resFilt.Rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(resFilt.Rows))
	}
	if resFilt.Rows[0]["s_true"] != int64(10) || resFilt.Rows[1]["s_true"] != int64(0) {
		t.Fatalf("unexpected FILTER sums: %+v", resFilt.Rows)
	}
}

func TestRegression_JoinCoalesce_ScalarSubq_RollupEmpty(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE t_ja (id INT PRIMARY KEY, grp VARCHAR(10), a INT, b INT)`); err != nil {
		t.Fatalf("DDL a failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE TABLE t_jb (id INT PRIMARY KEY, grp VARCHAR(10), a INT, b INT)`); err != nil {
		t.Fatalf("DDL b failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_ja VALUES (1, 'A', NULL, 10), (2, 'A', 1, 20), (3, 'B', 2, 30)`); err != nil {
		t.Fatalf("INSERT a failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_jb VALUES (1, 'A', 0, 100), (2, 'B', 2, 200), (3, 'B', 3, 300)`); err != nil {
		t.Fatalf("INSERT b failed: %v", err)
	}

	// 1. JOIN ON COALESCE(...)
	resJoin, err := coord.ExecuteSQL(`SELECT x.id, y.id AS yid FROM t_ja x INNER JOIN t_jb y ON COALESCE(x.a, 0) = COALESCE(y.a, 0) ORDER BY x.id, y.id`)
	if err != nil {
		t.Fatalf("JOIN ON COALESCE failed: %v", err)
	}
	if len(resJoin.Rows) != 2 {
		t.Fatalf("expected 2 matched rows, got %d (%+v)", len(resJoin.Rows), resJoin.Rows)
	}

	// 2. Scalar subquery in HAVING
	resHav, err := coord.ExecuteSQL(`SELECT grp, COUNT(*) AS cnt FROM t_ja GROUP BY grp HAVING COUNT(*) >= (SELECT COUNT(*) FROM t_jb WHERE id <= 2) ORDER BY grp`)
	if err != nil {
		t.Fatalf("HAVING scalar subq failed: %v", err)
	}
	if len(resHav.Rows) != 1 || resHav.Rows[0]["grp"] != "A" {
		t.Fatalf("expected [grp:A], got %+v", resHav.Rows)
	}

	// 3. Scalar subquery in ORDER BY
	resOrd, err := coord.ExecuteSQL(`SELECT x.id FROM t_ja x ORDER BY (SELECT MAX(y.b) FROM t_jb y WHERE y.grp = x.grp) DESC NULLS LAST, x.id ASC`)
	if err != nil {
		t.Fatalf("ORDER BY scalar subq failed: %v", err)
	}
	if len(resOrd.Rows) != 3 || resOrd.Rows[0]["id"] != int64(3) {
		t.Fatalf("expected id=3 first (grp B max=300), got %+v", resOrd.Rows)
	}

	// 4. Empty input ROLLUP / CUBE grand-total row
	resRoll, err := coord.ExecuteSQL(`SELECT grp, COUNT(*) AS cnt FROM t_ja WHERE id < 0 GROUP BY ROLLUP(grp)`)
	if err != nil {
		t.Fatalf("empty ROLLUP failed: %v", err)
	}
	if len(resRoll.Rows) != 1 || resRoll.Rows[0]["cnt"] != int64(0) || resRoll.Rows[0]["grp"] != nil {
		t.Fatalf("expected 1 grand-total row (NULL, 0), got %+v", resRoll.Rows)
	}
}

func TestRegression_GroupingSets_StringAggDistinct_NthValue(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE t_gb (id INT PRIMARY KEY, grp VARCHAR(10), flag BOOLEAN, a INT, s VARCHAR(20))`); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_gb VALUES (1, 'A', true, 10, 'x'), (2, 'A', true, 20, 'x'), (3, 'A', false, 30, 'y'), (4, 'B', true, 40, 'z')`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	// 1. GROUPING SETS
	resGS, err := coord.ExecuteSQL(`SELECT grp, flag, COUNT(*) AS cnt FROM t_gb GROUP BY GROUPING SETS ((grp), (flag), ()) ORDER BY grp NULLS LAST, flag NULLS LAST`)
	if err != nil {
		t.Fatalf("GROUPING SETS failed: %v", err)
	}
	// (A, NULL), (B, NULL), (NULL, false), (NULL, true), (NULL, NULL) = 5 rows
	if len(resGS.Rows) != 5 {
		t.Fatalf("expected 5 GROUPING SETS rows, got %d (%+v)", len(resGS.Rows), resGS.Rows)
	}

	// 2. STRING_AGG(DISTINCT s, '|')
	resSA, err := coord.ExecuteSQL(`SELECT grp, STRING_AGG(DISTINCT s, '|') AS agg FROM t_gb GROUP BY grp ORDER BY grp`)
	if err != nil {
		t.Fatalf("STRING_AGG DISTINCT failed: %v", err)
	}
	if len(resSA.Rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(resSA.Rows))
	}
	if resSA.Rows[0]["agg"] != "x|y" && resSA.Rows[0]["agg"] != "y|x" {
		t.Fatalf("expected 'x|y' or 'y|x' for grp A, got %v", resSA.Rows[0]["agg"])
	}

	// 3. NTH_VALUE(a, 2) OVER (...)
	resNV, err := coord.ExecuteSQL(`SELECT id, NTH_VALUE(a, 2) OVER (PARTITION BY grp ORDER BY id ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING) AS nv FROM t_gb ORDER BY id`)
	if err != nil {
		t.Fatalf("NTH_VALUE failed: %v", err)
	}
	if len(resNV.Rows) != 4 || resNV.Rows[0]["nv"] != int64(20) || resNV.Rows[3]["nv"] != nil {
		t.Fatalf("unexpected NTH_VALUE rows: %+v", resNV.Rows)
	}
}

func TestRegression_200PatternFixes(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE t_p200a (id INT PRIMARY KEY, grp INT, flag BOOLEAN)`); err != nil {
		t.Fatalf("DDL a failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE TABLE t_p200b (id INT PRIMARY KEY, grp INT)`); err != nil {
		t.Fatalf("DDL b failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_p200a VALUES (1, 1, true), (2, 1, false), (3, 1, NULL), (4, 2, true)`); err != nil {
		t.Fatalf("INSERT a failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_p200b VALUES (1, 1), (2, 1), (3, 2), (4, 2)`); err != nil {
		t.Fatalf("INSERT b failed: %v", err)
	}

	// 1. Correlated HAVING subquery
	resHav, err := coord.ExecuteSQL(`SELECT grp, COUNT(*) AS cnt FROM t_p200a GROUP BY grp HAVING COUNT(*) >= (SELECT COUNT(*) FROM t_p200b y WHERE y.grp = t_p200a.grp) ORDER BY grp`)
	if err != nil {
		t.Fatalf("correlated HAVING subq failed: %v", err)
	}
	if len(resHav.Rows) != 1 || resHav.Rows[0]["grp"] != int64(1) {
		t.Fatalf("expected [grp:1], got %+v", resHav.Rows)
	}

	// 2. IS UNKNOWN / IS NOT UNKNOWN
	resUnk, err := coord.ExecuteSQL(`SELECT id, (flag IS UNKNOWN) AS isu, (flag IS NOT UNKNOWN) AS isnu FROM t_p200a ORDER BY id`)
	if err != nil {
		t.Fatalf("IS UNKNOWN failed: %v", err)
	}
	if len(resUnk.Rows) != 4 || resUnk.Rows[2]["isu"] != true || resUnk.Rows[0]["isu"] != false || resUnk.Rows[2]["isnu"] != false {
		t.Fatalf("unexpected IS UNKNOWN rows: %+v", resUnk.Rows)
	}

	// 3. JSONB_TYPEOF
	resJ, err := coord.ExecuteSQL(`SELECT JSONB_TYPEOF(CAST('[1,2,3]' AS JSONB)) AS jt, JSONB_TYPEOF(CAST('{"a":1}' AS JSONB)) AS jo`)
	if err != nil {
		t.Fatalf("JSONB_TYPEOF failed: %v", err)
	}
	if resJ.Rows[0]["jt"] != "array" || resJ.Rows[0]["jo"] != "object" {
		t.Fatalf("unexpected JSONB_TYPEOF: %+v", resJ.Rows)
	}

	// 4. Window function with GROUP BY (ordered by COUNT(*) DESC: grp=1 has 3 rows -> rk 1, grp=2 has 1 row -> rk 2; also test ASC: grp=2 -> rk 1, grp=1 -> rk 2)
	resWG, err := coord.ExecuteSQL(`SELECT grp, COUNT(*) AS cnt, RANK() OVER (ORDER BY COUNT(*) DESC, grp ASC) AS rk, RANK() OVER (ORDER BY COUNT(*) ASC, grp ASC) AS rk_asc FROM t_p200a GROUP BY grp ORDER BY grp`)
	if err != nil {
		t.Fatalf("window with GROUP BY failed: %v", err)
	}
	if len(resWG.Rows) != 2 || resWG.Rows[0]["rk"] != int64(1) || resWG.Rows[1]["rk"] != int64(2) || resWG.Rows[0]["rk_asc"] != int64(2) || resWG.Rows[1]["rk_asc"] != int64(1) {
		t.Fatalf("unexpected window+groupby rows: %+v", resWG.Rows)
	}

	// 5. Caret (^) dialect parity: default SQL Server (XOR) vs DialectPostgres (exponentiation)
	resXor, err := coord.ExecuteSessionSQL("tsql_caret", `SELECT (9 ^ 7) AS v`)
	if err != nil || resXor.Rows[0]["v"] != int64(14) {
		t.Fatalf("expected T-SQL default 9^7 = 14 (XOR), got %+v err=%v", resXor, err)
	}
	coord.SetSessionDialect("pg_caret", DialectPostgres)
	resPow, err := coord.ExecuteSessionSQL("pg_caret", `SELECT (9 ^ 7) AS v`)
	if err != nil || resPow.Rows[0]["v"] != float64(4782969) {
		t.Fatalf("expected DialectPostgres 9^7 = 4782969 (Pow), got %+v err=%v", resPow, err)
	}
	resPowTbl, err := coord.ExecuteSessionSQL("pg_caret", `SELECT id, (COALESCE(grp, 0) ^ 2) AS p FROM t_p200a WHERE id = 1`)
	if err != nil || resPowTbl.Rows[0]["p"] != float64(1) {
		t.Fatalf("expected DialectPostgres table 1^2 = 1 (Pow), got %+v err=%v", resPowTbl, err)
	}
	resPowTbl2, err := coord.ExecuteSessionSQL("pg_caret", `SELECT id, (COALESCE(grp, 0) ^ 2) AS p FROM t_p200a WHERE id >= 4 ORDER BY id`)
	if err != nil || resPowTbl2.Rows[0]["p"] != float64(4) {
		t.Fatalf("expected DialectPostgres table 2^2 = 4 (Pow), got %+v err=%v", resPowTbl2, err)
	}
}

func TestRegression_FullFuzzFixes(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE SEQUENCE seq_ff START 500;
		CREATE TABLE t_ff_p (id INT PRIMARY KEY, grp INT, val INT, flag BOOLEAN);
		CREATE TABLE t_ff_c (id INT PRIMARY KEY, pid INT, qty INT);
		CREATE TABLE t_ff_u (id INT PRIMARY KEY, doc JSONB);
		INSERT INTO t_ff_p VALUES (1, 1, 20, true), (2, 1, 30, false), (3, 2, 10, true);
		INSERT INTO t_ff_c VALUES (10, 1, 5), (11, 2, 7), (12, 3, 3);
		INSERT INTO t_ff_u VALUES (1, '{"a":1}');
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// 1. CREATE SEQUENCE START 500 (without WITH)
	resSeq, err := coord.ExecuteSQL(`SELECT nextval('seq_ff') AS nv`)
	if err != nil || resSeq.Rows[0]["nv"] != int64(500) {
		t.Fatalf("expected nextval=500, got %+v err=%v", resSeq, err)
	}

	// 2. LEFT JOIN LATERAL ... ON true
	resLat, err := coord.ExecuteSQL(`SELECT p.id, c.qty FROM t_ff_p p LEFT JOIN LATERAL (SELECT qty FROM t_ff_c c WHERE c.pid = p.id ORDER BY qty DESC LIMIT 1) c ON true ORDER BY p.id`)
	if err != nil || len(resLat.Rows) != 3 || resLat.Rows[0]["qty"] != int64(5) || resLat.Rows[1]["qty"] != int64(7) || resLat.Rows[2]["qty"] != int64(3) {
		t.Fatalf("LEFT JOIN LATERAL failed: %+v err=%v", resLat, err)
	}

	// 3. DELETE ... USING ... RETURNING
	resDel, err := coord.ExecuteSQL(`DELETE FROM t_ff_c c USING t_ff_p p WHERE c.pid = p.id AND p.grp = 2 AND c.qty < 5 RETURNING c.id`)
	if err != nil || len(resDel.Rows) != 1 || resDel.Rows[0]["id"] != int64(12) {
		t.Fatalf("DELETE USING failed: %+v err=%v", resDel, err)
	}

	// 4. UPDATE ... RETURNING expression (doc ->> 'a')
	resUpd, err := coord.ExecuteSQL(`UPDATE t_ff_u SET doc = jsonb_set(doc, '{a}', '99') WHERE id = 1 RETURNING id, doc ->> 'a' AS da`)
	if err != nil || len(resUpd.Rows) != 1 || resUpd.Rows[0]["da"] != "99" {
		t.Fatalf("UPDATE RETURNING expr failed: %+v err=%v", resUpd, err)
	}

	// 5. Aggregate + FILTER + correlated scalar subquery in SELECT
	resAggSubq, err := coord.ExecuteSQL(`SELECT p.grp, COALESCE(SUM(p.val) FILTER (WHERE p.flag = true), 0) AS sv, (SELECT COUNT(*) FROM t_ff_c c JOIN t_ff_p p2 ON c.pid = p2.id WHERE p2.grp = p.grp) AS ccnt FROM t_ff_p p GROUP BY p.grp ORDER BY p.grp`)
	if err != nil || len(resAggSubq.Rows) != 2 || resAggSubq.Rows[0]["ccnt"] != int64(2) || resAggSubq.Rows[1]["ccnt"] != int64(0) {
		t.Fatalf("Aggregate + correlated subq failed: %+v err=%v", resAggSubq, err)
	}
}

func TestRegression_MSSQLDiffFixes(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE ms_fix_p (id INT PRIMARY KEY, grp INT, val INT);
		CREATE TABLE ms_fix_id (id INT IDENTITY(1,1) PRIMARY KEY, label VARCHAR(20) DEFAULT 'def');
		INSERT INTO ms_fix_p VALUES (1, 1, 20), (2, 1, 30), (3, 2, 10), (4, 2, NULL), (5, 3, 50);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// 1. INSERT DEFAULT VALUES + SCOPE_IDENTITY()
	resID, err := coord.ExecuteSessionSQL("s_ms", `INSERT INTO ms_fix_id DEFAULT VALUES; SELECT CAST(SCOPE_IDENTITY() AS INT) AS sid;`)
	if err != nil || len(resID.Rows) != 1 || resID.Rows[0]["sid"] != int64(1) {
		t.Fatalf("DEFAULT VALUES / SCOPE_IDENTITY failed: %+v err=%v", resID, err)
	}

	// 2. UPDATE ... OUTPUT DELETED.val, INSERTED.val
	resOut, err := coord.ExecuteSQL(`UPDATE ms_fix_p SET val = val + 5 OUTPUT DELETED.id, DELETED.val, INSERTED.val WHERE id = 1`)
	if err != nil || len(resOut.Values) != 1 || resOut.Values[0][1] != int64(20) || resOut.Values[0][2] != int64(25) {
		t.Fatalf("UPDATE OUTPUT DELETED/INSERTED failed: %+v err=%v", resOut, err)
	}

	// 3. COUNT_BIG / STDEV / VAR
	resStats, err := coord.ExecuteSQL(`SELECT COUNT_BIG(*) AS cb, ROUND(COALESCE(STDEV(val), 0), 2) AS sd, ROUND(COALESCE(VAR(val), 0), 2) AS vr FROM ms_fix_p`)
	if err != nil || len(resStats.Rows) != 1 || resStats.Rows[0]["cb"] != int64(5) {
		t.Fatalf("COUNT_BIG/STDEV/VAR failed: %+v err=%v", resStats, err)
	}

	// 4. @@ROWCOUNT after SELECT
	resRC, err := coord.ExecuteSessionSQL("s_ms", `SELECT id FROM ms_fix_p WHERE grp = 1; SELECT @@ROWCOUNT AS rc;`)
	if err != nil || resRC.Next == nil || len(resRC.Next.Rows) != 1 || resRC.Next.Rows[0]["rc"] != int64(2) {
		t.Fatalf("@@ROWCOUNT after SELECT failed: %+v err=%v", resRC, err)
	}

	// 5. TOP (1) WITH TIES
	resTies, err := coord.ExecuteSQL(`SELECT TOP (1) WITH TIES grp, id FROM ms_fix_p ORDER BY grp ASC`)
	if err != nil || len(resTies.Rows) != 2 {
		t.Fatalf("TOP (1) WITH TIES failed: expected 2 rows, got %+v err=%v", resTies, err)
	}

	// 6. TRY...CATCH ERROR_NUMBER() = 8134 on divide by zero
	resTry, err := coord.ExecuteSQL(`BEGIN TRY SELECT 1 / 0 AS x; END TRY BEGIN CATCH SELECT ERROR_NUMBER() AS err_num; END CATCH`)
	if err != nil || len(resTry.Rows) != 1 || resTry.Rows[0]["err_num"] != int64(8134) {
		t.Fatalf("TRY...CATCH ERROR_NUMBER() failed: %+v err=%v", resTry, err)
	}

	// 7. CAST(UNIQUEIDENTIFIER AS VARCHAR(36)) and CAST(TIME AS VARCHAR(8))
	if _, err := coord.ExecuteSQL(`CREATE TABLE ms_fix_types (id INT PRIMARY KEY, uid UNIQUEIDENTIFIER, tm TIME(0)); INSERT INTO ms_fix_types VALUES (1, '6F9619FF-8B86-D011-B42D-00C04FC964FF', '12:34:56');`); err != nil {
		t.Fatalf("types setup failed: %v", err)
	}
	resTypes, err := coord.ExecuteSQL(`SELECT UPPER(CAST(uid AS VARCHAR(36))) AS uid_s, CAST(tm AS VARCHAR(8)) AS tms FROM ms_fix_types WHERE id = 1`)
	if err != nil || len(resTypes.Rows) != 1 || resTypes.Rows[0]["uid_s"] != "6F9619FF-8B86-D011-B42D-00C04FC964FF" || resTypes.Rows[0]["tms"] != "12:34:56" {
		t.Fatalf("UNIQUEIDENTIFIER/TIME CAST failed: %+v err=%v", resTypes, err)
	}

	// 8. MinInt64 (-9223372036854775808) & SUBSTRING(VARBINARY) & BINARY/CHAR padding & CONVERT hex
	resMinI64, err := coord.ExecuteSQL(`SELECT CAST(-9223372036854775808 AS BIGINT) AS bmin, DATALENGTH(SUBSTRING(0x01020304, 1, 2)) AS sublen, DATALENGTH(CAST(0x0102 AS BINARY(6))) AS b6, DATALENGTH(CAST('ab' AS CHAR(5))) AS ch5, CONVERT(VARCHAR(20), SUBSTRING(0x01020304, 1, 2), 2) AS hex2`)
	if err != nil || len(resMinI64.Rows) != 1 || resMinI64.Rows[0]["bmin"] != int64(-9223372036854775808) || resMinI64.Rows[0]["sublen"] != int64(2) || resMinI64.Rows[0]["b6"] != int64(6) || resMinI64.Rows[0]["ch5"] != int64(5) || resMinI64.Rows[0]["hex2"] != "0102" {
		t.Fatalf("MinInt64/SUBSTRING/padding/CONVERT failed: %+v err=%v", resMinI64, err)
	}
}

func TestRegression_PG105DiffFixes(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSessionSQL("pg_s", `
		CREATE TABLE pg_fix_p (id INT PRIMARY KEY, grp INT, val INT, name VARCHAR(30));
		CREATE TABLE pg_fix_id (id SERIAL PRIMARY KEY, label VARCHAR(20) DEFAULT 'def');
		INSERT INTO pg_fix_p VALUES (1, 1, 20, 'alpha'), (2, 1, 30, 'beta'), (3, 2, 10, 'gamma');
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// 1. DEFAULT VALUES RETURNING
	resDef, err := coord.ExecuteSessionSQL("pg_s", `INSERT INTO pg_fix_id DEFAULT VALUES RETURNING label`)
	if err != nil || len(resDef.Rows) != 1 || resDef.Rows[0]["label"] != "def" {
		t.Fatalf("DEFAULT VALUES RETURNING failed: %+v err=%v", resDef, err)
	}

	// 2. TO_CHAR YYYY-MM-DD, DATE +/-, DIV, ENCODE, # XOR
	resScalar, err := coord.ExecuteSessionSQL("pg_s", `SELECT TO_CHAR(CAST('2024-03-15' AS DATE), 'YYYY-MM-DD') AS tc, (CAST('2024-02-28' AS DATE) + 1) AS d_add, (CAST('2024-03-15' AS DATE) - CAST('2024-03-01' AS DATE)) AS d_diff, DIV(17, 5) AS idiv, ENCODE(0x0102, 'hex') AS ehex, (5 # 3) AS pxor`)
	if err != nil || len(resScalar.Rows) != 1 || resScalar.Rows[0]["tc"] != "2024-03-15" || resScalar.Rows[0]["d_diff"] != int64(14) || resScalar.Rows[0]["idiv"] != int64(3) || resScalar.Rows[0]["ehex"] != "0102" || resScalar.Rows[0]["pxor"] != int64(6) {
		t.Fatalf("PG scalar fixes failed: %+v err=%v", resScalar, err)
	}

	// 3. STDDEV::numeric + ARRAY_AGG(ORDER BY) + JSONB_AGG(ORDER BY)
	resAgg, err := coord.ExecuteSessionSQL("pg_s", `SELECT grp, ARRAY_AGG(id ORDER BY id) AS aa, jsonb_agg(name ORDER BY id) AS ja FROM pg_fix_p GROUP BY grp ORDER BY grp`)
	if err != nil || len(resAgg.Rows) != 2 || resAgg.Rows[0]["aa"] != "{1,2}" || resAgg.Rows[0]["ja"] != `["alpha","beta"]` {
		t.Fatalf("ARRAY_AGG/JSONB_AGG ORDER BY failed: %+v err=%v", resAgg, err)
	}
	resStd, err := coord.ExecuteSessionSQL("pg_s", `SELECT COUNT(*) AS cnt, ROUND(COALESCE(STDDEV(val), 0)::numeric, 2) AS sd FROM pg_fix_p`)
	if err != nil || len(resStd.Rows) != 1 || resStd.Rows[0]["cnt"] != int64(3) {
		t.Fatalf("STDDEV::numeric failed: %+v err=%v", resStd, err)
	}
}

func TestRegression_1000DiffBugFixes(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSessionSQL("diff_s", `
		CREATE TABLE diff1k_t (id INT PRIMARY KEY, grp INT);
		INSERT INTO diff1k_t VALUES (1, 1), (2, 1), (3, 2), (4, 2), (5, 3);
		CREATE TABLE diff1k_e (id INT PRIMARY KEY, grp INT);
		CREATE TABLE diff1k_id (id INT IDENTITY(1,1) PRIMARY KEY, label VARCHAR(20) DEFAULT 'def');
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// 1. T-SQL INSERT ... OUTPUT ... DEFAULT VALUES
	resOut, err := coord.ExecuteSessionSQL("diff_s", `INSERT INTO diff1k_id OUTPUT inserted.label DEFAULT VALUES`)
	if err != nil || len(resOut.Rows) != 1 || resOut.Rows[0]["label"] != "def" {
		t.Fatalf("OUTPUT DEFAULT VALUES failed: res=%+v err=%v", resOut, err)
	}

	// 2. CHECKSUM_AGG(grp): 1^1^2^2^3 = 3, empty = NULL
	resChk, err := coord.ExecuteSessionSQL("diff_s", `SELECT CHECKSUM_AGG(grp) AS c FROM diff1k_t`)
	if err != nil || len(resChk.Rows) != 1 || resChk.Rows[0]["c"] != int64(3) {
		t.Fatalf("CHECKSUM_AGG failed: res=%+v err=%v", resChk, err)
	}
	resChkEmpty, err := coord.ExecuteSessionSQL("diff_s", `SELECT CHECKSUM_AGG(grp) AS c FROM diff1k_e`)
	if err != nil || len(resChkEmpty.Rows) != 1 || resChkEmpty.Rows[0]["c"] != nil {
		t.Fatalf("CHECKSUM_AGG empty failed: res=%+v err=%v", resChkEmpty, err)
	}

	// 3. PrepareQueryPlan must not bypass missing-column validation via VDBE precompile
	plan := coord.PrepareQueryPlan(`SELECT missing_col FROM diff1k_t`)
	if plan != nil && plan.Program != nil {
		t.Fatalf("expected PrepareQueryPlan not to precompile invalid column SELECT to VDBE")
	}
	if _, err := coord.ExecuteSessionSQL("diff_s", `SELECT missing_col FROM diff1k_t`); err == nil {
		t.Fatalf("expected error on missing_col")
	}

	// 4. POSITION() is case-sensitive (like PG STRPOS), and COALESCE rejects mixed non-numeric string + int
	resPos, err := coord.ExecuteSessionSQL("diff_s", `SELECT POSITION('e' IN 'UPPER_lower') AS p`)
	if err != nil || len(resPos.Rows) != 1 || resPos.Rows[0]["p"] != int64(10) {
		t.Fatalf("POSITION case-sensitivity failed: res=%+v err=%v", resPos, err)
	}
	if _, err := coord.ExecuteSessionSQL("diff_s", `SELECT COALESCE('a', 'b', 0) AS c`); err == nil {
		t.Fatalf("expected COALESCE('a', 'b', 0) type mismatch error, got nil")
	}
}

func TestRegression_SpecKit_PG_OrderByNullsLast(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-null-ord"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE pg_null_ord (id INT PRIMARY KEY, grp INT);
		INSERT INTO pg_null_ord VALUES (1, 20), (2, NULL), (3, 10);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// PG ASC default: NULLS LAST -> 10, 20, NULL
	resAsc, err := coord.ExecuteSessionSQL(pgSess, `SELECT grp FROM pg_null_ord ORDER BY grp ASC;`)
	if err != nil || len(resAsc.Rows) != 3 {
		t.Fatalf("PG ORDER BY ASC failed: %+v err=%v", resAsc, err)
	}
	if resAsc.Rows[0]["grp"] != int64(10) || resAsc.Rows[1]["grp"] != int64(20) || resAsc.Rows[2]["grp"] != nil {
		t.Fatalf("expected PG ASC NULLS LAST [10, 20, nil], got: %+v", resAsc.Rows)
	}

	// PG DESC default: NULLS FIRST -> NULL, 20, 10
	resDesc, err := coord.ExecuteSessionSQL(pgSess, `SELECT grp FROM pg_null_ord ORDER BY grp DESC;`)
	if err != nil || len(resDesc.Rows) != 3 {
		t.Fatalf("PG ORDER BY DESC failed: %+v err=%v", resDesc, err)
	}
	if resDesc.Rows[0]["grp"] != nil || resDesc.Rows[1]["grp"] != int64(20) || resDesc.Rows[2]["grp"] != int64(10) {
		t.Fatalf("expected PG DESC NULLS FIRST [nil, 20, 10], got: %+v", resDesc.Rows)
	}

	// PG GROUP BY + ORDER BY default: NULLS LAST
	resGrp, err := coord.ExecuteSessionSQL(pgSess, `SELECT grp, COUNT(*) AS cnt FROM pg_null_ord GROUP BY grp ORDER BY grp;`)
	if err != nil || len(resGrp.Rows) != 3 {
		t.Fatalf("PG GROUP BY ORDER BY failed: %+v err=%v", resGrp, err)
	}
	if resGrp.Rows[0]["grp"] != int64(10) || resGrp.Rows[1]["grp"] != int64(20) || resGrp.Rows[2]["grp"] != nil {
		t.Fatalf("expected PG GROUP BY ASC NULLS LAST [10, 20, nil], got: %+v", resGrp.Rows)
	}
}

func TestRegression_SpecKit_PG_LikeCaseSensitive(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-like-cs"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	tsqlSess := "tsql-like-ci"
	csTSQL, _ := coord.GetOrCreateSession(tsqlSess)
	csTSQL.Dialect = DialectTSQL
	defer coord.CloseSession(tsqlSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE like_tbl (id INT PRIMARY KEY, name VARCHAR(20));
		INSERT INTO like_tbl VALUES (1, 'Alpha'), (2, 'alpha');
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// PG LIKE must be case-sensitive: 'a%' matches only 'alpha' (id=2), NOT 'Alpha'
	resPGLike, err := coord.ExecuteSessionSQL(pgSess, `SELECT COUNT(*) AS cnt FROM like_tbl WHERE name LIKE 'a%';`)
	if err != nil || len(resPGLike.Rows) != 1 || resPGLike.Rows[0]["cnt"] != int64(1) {
		t.Fatalf("expected PG LIKE 'a%%' count=1, got %+v err=%v", resPGLike, err)
	}
	// PG ILIKE must be case-insensitive: 'a%' matches both (count=2)
	resPGILike, err := coord.ExecuteSessionSQL(pgSess, `SELECT COUNT(*) AS cnt FROM like_tbl WHERE name ILIKE 'a%';`)
	if err != nil || len(resPGILike.Rows) != 1 || resPGILike.Rows[0]["cnt"] != int64(2) {
		t.Fatalf("expected PG ILIKE 'a%%' count=2, got %+v err=%v", resPGILike, err)
	}
	// T-SQL LIKE must remain case-insensitive: 'a%' matches both (count=2)
	resTSQLLike, err := coord.ExecuteSessionSQL(tsqlSess, `SELECT COUNT(*) AS cnt FROM like_tbl WHERE name LIKE 'a%';`)
	if err != nil || len(resTSQLLike.Rows) != 1 || resTSQLLike.Rows[0]["cnt"] != int64(2) {
		t.Fatalf("expected T-SQL LIKE 'a%%' count=2, got %+v err=%v", resTSQLLike, err)
	}
}

func TestRegression_SpecKit_AmbiguousOrderBy(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE amb_tbl (id INT PRIMARY KEY, name VARCHAR(20));
		INSERT INTO amb_tbl VALUES (1, 'a'), (2, 'b');
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// Duplicate unaliased column in SELECT list referenced in ORDER BY -> must error as ambiguous
	if _, err := coord.ExecuteSQL(`SELECT id, id FROM amb_tbl ORDER BY id;`); err == nil {
		t.Fatalf("expected ambiguous column error for SELECT id, id FROM amb_tbl ORDER BY id, got nil")
	} else if !strings.Contains(strings.ToLower(err.Error()), "ambiguous") {
		t.Fatalf("expected ambiguous error message, got: %v", err)
	}

	// Distinct aliases in SELECT list -> must succeed
	if _, err := coord.ExecuteSQL(`SELECT id AS a, id AS b FROM amb_tbl ORDER BY a;`); err != nil {
		t.Fatalf("expected aliased ORDER BY a to succeed, got: %v", err)
	}

	// Single unaliased column in SELECT list -> must succeed
	if _, err := coord.ExecuteSQL(`SELECT id, name FROM amb_tbl ORDER BY id;`); err != nil {
		t.Fatalf("expected unambiguous ORDER BY id to succeed, got: %v", err)
	}

	// PostgreSQL dialect: SELECT id, id FROM amb_tbl ORDER BY id resolves to table column amb_tbl.id -> succeeds,
	// whereas duplicate aliases not matching a table column (SELECT 1 AS a, 2 AS a ... ORDER BY a) -> ambiguous error.
	pgSess := "pg-amb-order"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `SELECT id, id FROM amb_tbl ORDER BY id;`); err != nil {
		t.Fatalf("expected PG SELECT id, id FROM amb_tbl ORDER BY id to succeed, got: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(pgSess, `SELECT 1 AS a, 2 AS a FROM amb_tbl ORDER BY a;`); err == nil {
		t.Fatalf("expected PG duplicate alias ORDER BY a to fail as ambiguous, got nil")
	} else if !strings.Contains(strings.ToLower(err.Error()), "ambiguous") {
		t.Fatalf("expected ambiguous error for PG duplicate alias ORDER BY, got: %v", err)
	}
}

func TestRegression_SpecKit_PG_RightJoinOrderBy(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-rj"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE rj_p (id INT PRIMARY KEY, c1 INT);
		CREATE TABLE rj_s (id INT PRIMARY KEY, t1_id INT, c3 INT);
		INSERT INTO rj_p VALUES (1, 100), (2, 200);
		INSERT INTO rj_s VALUES (10, 1, 1000), (20, 99, 2000), (30, NULL, 3000);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	res, err := coord.ExecuteSessionSQL(pgSess, `
		SELECT p.id AS p_id, p.c1 AS p_c1, s.id AS s_id, s.c3 AS s_c3
		FROM rj_p p RIGHT JOIN rj_s s ON p.id = s.t1_id
		ORDER BY p.id, s.id;
	`)
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if len(res.Rows) != 3 {
		t.Fatalf("expected 3 rows, got %d: %+v", len(res.Rows), res.Rows)
	}
	// PG ORDER BY p.id, s.id -> NULLS LAST: matched row (p_id=1) first, unmatched rows (p_id=nil) last!
	if res.Rows[0]["p_id"] != int64(1) {
		t.Fatalf("expected first row p_id=1 (NULLS LAST in PG), got %+v", res.Rows)
	}
	if res.Rows[1]["p_id"] != nil || res.Rows[2]["p_id"] != nil {
		t.Fatalf("expected unmatched RIGHT JOIN rows at end with p_id=nil, got %+v", res.Rows)
	}
}

func TestRegression_SpecKit_WindowDenseRankAndLag(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE win_tbl (id INT PRIMARY KEY, c1 BIGINT);
		INSERT INTO win_tbl VALUES (10, 100), (11, -9223372036854775807), (12, 100), (13, 0), (14, 9223372036854775807);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	resRank, err := coord.ExecuteSQL(`SELECT id, DENSE_RANK() OVER (ORDER BY c1 ASC) AS rk FROM win_tbl ORDER BY id ASC;`)
	if err != nil {
		t.Fatalf("DENSE_RANK failed: %v", err)
	}
	wantRanks := map[int64]int64{11: 1, 13: 2, 10: 3, 12: 3, 14: 4}
	for _, r := range resRank.Rows {
		id := r["id"].(int64)
		if r["rk"] != wantRanks[id] {
			t.Fatalf("id=%d expected dense_rank=%d, got %v", id, wantRanks[id], r["rk"])
		}
	}

	resLag, err := coord.ExecuteSQL(`SELECT id, LAG(c1) OVER (ORDER BY id ASC) AS prev_val FROM win_tbl ORDER BY id ASC;`)
	if err != nil {
		t.Fatalf("LAG failed: %v", err)
	}
	if resLag.Rows[0]["prev_val"] != nil || resLag.Rows[2]["prev_val"] != int64(-9223372036854775807) {
		t.Fatalf("unexpected LAG values: %+v", resLag.Rows)
	}
}

func TestRegression_SpecKit_PG_BetweenCaseSensitive(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-bet-cs"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	tsqlSess := "tsql-bet-ci"
	csTSQL, _ := coord.GetOrCreateSession(tsqlSess)
	csTSQL.Dialect = DialectTSQL
	defer coord.CloseSession(tsqlSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE bet_tbl (id INT PRIMARY KEY, name VARCHAR(20));
		INSERT INTO bet_tbl VALUES (1, 'A'), (2, 'a'), (3, 'B'), (4, 'b');
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// PG BETWEEN must be case-sensitive: 'A'..'A' matches only 'A' (count=1)
	resPG, err := coord.ExecuteSessionSQL(pgSess, `SELECT COUNT(*) AS cnt FROM bet_tbl WHERE name BETWEEN 'A' AND 'A';`)
	if err != nil || len(resPG.Rows) != 1 || resPG.Rows[0]["cnt"] != int64(1) {
		t.Fatalf("expected PG BETWEEN 'A' AND 'A' count=1, got %+v err=%v", resPG, err)
	}
	// T-SQL BETWEEN must remain case-insensitive: 'A'..'A' matches 'A' and 'a' (count=2)
	resTSQL, err := coord.ExecuteSessionSQL(tsqlSess, `SELECT COUNT(*) AS cnt FROM bet_tbl WHERE name BETWEEN 'A' AND 'A';`)
	if err != nil || len(resTSQL.Rows) != 1 || resTSQL.Rows[0]["cnt"] != int64(2) {
		t.Fatalf("expected T-SQL BETWEEN 'A' AND 'A' count=2, got %+v err=%v", resTSQL, err)
	}
}

func TestRegression_SpecKit_SumOverflowNoWrapAround(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-sum-ovf"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	tsqlSess := "tsql-sum-ovf"
	csTSQL, _ := coord.GetOrCreateSession(tsqlSess)
	csTSQL.Dialect = DialectTSQL
	defer coord.CloseSession(tsqlSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE sum_ovf (id INT PRIMARY KEY, v BIGINT);
		INSERT INTO sum_ovf VALUES (1, 9223372036854775807), (2, 9223372036854775807);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// T-SQL SUM(bigint) overflow must fail with Msg 8115, never silently wrap around to -2
	if res, err := coord.ExecuteSessionSQL(tsqlSess, `SELECT SUM(v) AS s FROM sum_ovf;`); err == nil {
		t.Fatalf("expected T-SQL SUM(bigint) overflow error, got %+v", res)
	}

	// T-SQL Window SUM(bigint) overflow must fail, never wrap around to -2
	if res, err := coord.ExecuteSessionSQL(tsqlSess, `SELECT SUM(v) OVER () AS s FROM sum_ovf;`); err == nil {
		t.Fatalf("expected T-SQL window SUM(bigint) overflow error, got %+v", res)
	}

	// PG SUM(bigint) promotes to NUMERIC (18446744073709551614), never wraps around to -2
	resPG, err := coord.ExecuteSessionSQL(pgSess, `SELECT SUM(v) AS s FROM sum_ovf;`)
	if err != nil {
		t.Fatalf("expected PG SUM(bigint) to promote to NUMERIC without error, got %v", err)
	}
	if len(resPG.Rows) != 1 || fmt.Sprintf("%v", resPG.Rows[0]["s"]) != "18446744073709551614" {
		t.Fatalf("expected PG SUM(bigint)=18446744073709551614, got %+v", resPG.Rows)
	}
}

func TestRegression_SpecKit_CoalesceNullifTypeMismatch(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-cn-type"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE cn_tbl (id INT PRIMARY KEY, b BOOLEAN, ts DATETIME, s VARCHAR(20));
		INSERT INTO cn_tbl VALUES (1, true, '2026-01-01 00:00:00', 'abc');
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	badQueries := []string{
		`SELECT COALESCE(b, -999) FROM cn_tbl;`,
		`SELECT NULLIF(b, 0) FROM cn_tbl;`,
		`SELECT COALESCE(ts, -999) FROM cn_tbl;`,
		`SELECT NULLIF(ts, 0) FROM cn_tbl;`,
		`SELECT COALESCE(s, -999) FROM cn_tbl;`,
	}
	for _, q := range badQueries {
		if res, err := coord.ExecuteSessionSQL(pgSess, q); err == nil {
			t.Fatalf("expected type mismatch error for %q, got %+v", q, res)
		}
	}

	// Compatible types must succeed
	if _, err := coord.ExecuteSessionSQL(pgSess, `SELECT COALESCE(id, -999), NULLIF(id, 0), COALESCE(s, 'fallback') FROM cn_tbl;`); err != nil {
		t.Fatalf("expected compatible COALESCE/NULLIF to succeed, got: %v", err)
	}

	// T-SQL BIT (BOOL) + INT COALESCE must succeed
	if _, err := coord.ExecuteSQL(`SELECT COALESCE(b, 1) FROM cn_tbl;`); err != nil {
		t.Fatalf("expected T-SQL COALESCE(BIT, INT) to succeed, got: %v", err)
	}
}

func TestRegression_SpecKit_PG_JoinBoolProjection(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-join-bool"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE jb_p (id INT PRIMARY KEY, c1 VARCHAR(20));
		CREATE TABLE jb_s (id INT PRIMARY KEY, t1_id INT, c4 BOOLEAN);
		INSERT INTO jb_p VALUES (1, 'hello'), (2, 'world');
		INSERT INTO jb_s VALUES (3, 1, true), (4, 2, false);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	res, err := coord.ExecuteSessionSQL(pgSess, `
		SELECT p.id AS p_id, p.c1 AS p_c1, s.id AS s_id, s.c4 AS s_c4
		FROM jb_p p INNER JOIN jb_s s ON p.id = s.t1_id
		ORDER BY p.id, s.id;
	`)
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 rows, got %d: %+v", len(res.Rows), res.Rows)
	}
	if res.Rows[0]["s_c4"] != true || res.Rows[1]["s_c4"] != false {
		t.Fatalf("expected s_c4=[true, false], got [%v (%T), %v (%T)]",
			res.Rows[0]["s_c4"], res.Rows[0]["s_c4"],
			res.Rows[1]["s_c4"], res.Rows[1]["s_c4"])
	}
}

func TestRegression_SpecKit_PG_CoalesceNullifWithAlias(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-cn-alias"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE cn2_tbl (id INT PRIMARY KEY, t1_id INT, c2 BOOLEAN);
		INSERT INTO cn2_tbl VALUES (10, NULL, false), (12, NULL, true);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	q := `SELECT id, COALESCE(t1_id, -999) AS c1_val, NULLIF(c2, 0) AS c2_val FROM cn2_tbl ORDER BY id ASC;`
	if res, err := coord.ExecuteSessionSQL(pgSess, q); err == nil {
		t.Fatalf("expected type mismatch error for aliased NULLIF(bool, 0), got %+v", res)
	}
}

func TestRegression_SpecKit_PG_PreparedPlanDialect(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-prep-dialect"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE pp_cn (id INT PRIMARY KEY, t1_id INT, c2 BOOLEAN);
		INSERT INTO pp_cn VALUES (10, NULL, false), (12, NULL, true);
		CREATE TABLE pp_p (id INT PRIMARY KEY, c3 INT);
		CREATE TABLE pp_s (id INT PRIMARY KEY, t1_id INT);
		INSERT INTO pp_p VALUES (1, 100);
		INSERT INTO pp_s VALUES (2, 99), (13, 1);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// 1. PG PrepareQueryPlanForDialect must not pre-plan invalid NULLIF(bool, 0) into SelectPlan
	badSQL := `SELECT id, COALESCE(t1_id, -999) AS c1_val, NULLIF(c2, 0) AS c2_val FROM pp_cn ORDER BY id ASC`
	badPlan := coord.PrepareQueryPlanForDialect(badSQL, DialectPostgres)
	if badPlan != nil && badPlan.SelectPlan != nil {
		t.Fatalf("expected PrepareQueryPlanForDialect not to cache invalid PG NULLIF(bool, 0) as SelectPlan")
	}

	// 2. PG PrepareQueryPlanForDialect for RIGHT JOIN + ORDER BY p.id, s.id must use NULLS LAST
	rjSQL := `SELECT p.id AS p_id, p.c3 AS p_c3, s.id AS s_id, s.id AS s_id FROM pp_p p RIGHT JOIN pp_s s ON p.id = s.t1_id ORDER BY p.id, s.id`
	rjPlan := coord.PrepareQueryPlanForDialect(rjSQL, DialectPostgres)
	res, handled, err := coord.ExecutePreparedNonVDBEPlan(pgSess, rjPlan, nil, nil, nil)
	if !handled || err != nil || len(res.Rows) != 2 {
		t.Fatalf("expected handled RIGHT JOIN prepared execution with 2 rows, handled=%v err=%v res=%+v", handled, err, res)
	}
	if res.Rows[0]["p_id"] != int64(1) || res.Rows[1]["p_id"] != nil {
		t.Fatalf("expected PG prepared RIGHT JOIN ORDER BY NULLS LAST [p_id=1, p_id=nil], got %+v", res.Rows)
	}
}

func TestRegression_SpecKit_CoalesceSumDecimalPrecision(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE dec_agg (id INT PRIMARY KEY, c1 DECIMAL(24, 2));
		INSERT INTO dec_agg VALUES (1, -100000000000000000000), (2, -999.99), (3, -999.99);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	res, err := coord.ExecuteSQL(`
		SELECT c1, COUNT(*) AS total_cnt, COALESCE(SUM(c1), 0) AS sum_val
		FROM dec_agg
		GROUP BY c1
		HAVING COUNT(*) >= 1
		ORDER BY c1, total_cnt, sum_val;
	`)
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 rows, got %d: %+v", len(res.Rows), res.Rows)
	}
	sum0 := fmt.Sprintf("%v", res.Rows[0]["sum_val"])
	sum1 := fmt.Sprintf("%v", res.Rows[1]["sum_val"])
	if !strings.HasPrefix(sum0, "-100000000000000000000") {
		t.Fatalf("expected first group sum_val=-100000000000000000000, got %q (rows=%+v)", sum0, res.Rows)
	}
	if sum1 != "-1999.98" {
		t.Fatalf("expected second group sum_val=-1999.98, got %q (rows=%+v)", sum1, res.Rows)
	}
}

func TestRegression_SpecKit_PG_VDBECoalesceNullifVarcharInt(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-cn-vdbe"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE cn_v_tbl (id INT PRIMARY KEY, t1_id INT, c2 VARCHAR(20));
		INSERT INTO cn_v_tbl VALUES (10, 5, 'a'), (11, 25, NULL);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	q := `SELECT id, COALESCE(t1_id, -999) AS c1_val, NULLIF(c2, 0) AS c2_val FROM cn_v_tbl ORDER BY id ASC`
	if res, err := coord.ExecuteSessionSQL(pgSess, q); err == nil {
		t.Fatalf("expected PG ExecuteSessionSQL error for NULLIF(varchar, 0), got %+v", res)
	}
	plan := coord.PrepareQueryPlanForDialect(q, DialectPostgres)
	if plan != nil && (plan.SelectPlan != nil || plan.Program != nil) {
		t.Fatalf("expected PrepareQueryPlanForDialect not to precompile invalid PG NULLIF(varchar, 0), got tier=%v", plan.Tier)
	}
}

func TestRegression_SpecKit_PG_GroupByCaseSensitive(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-gb-cs"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	tsqlSess := "tsql-gb-ci"
	csTSQL, _ := coord.GetOrCreateSession(tsqlSess)
	csTSQL.Dialect = DialectTSQL
	defer coord.CloseSession(tsqlSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE gb_tbl (id INT PRIMARY KEY, c1 VARCHAR(30), c2 INT);
		INSERT INTO gb_tbl VALUES (1, 'A', 10), (2, 'a', 20), (3, ' ', 30), (4, '', 40);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	q := `SELECT c1, COUNT(*) AS cnt, SUM(c2) AS s FROM gb_tbl GROUP BY c1;`
	resPG, err := coord.ExecuteSessionSQL(pgSess, q)
	if err != nil {
		t.Fatalf("PG GROUP BY failed: %v", err)
	}
	if len(resPG.Rows) != 4 {
		t.Fatalf("expected PG GROUP BY to produce 4 distinct groups ('A','a',' ',''), got %d: %+v", len(resPG.Rows), resPG.Rows)
	}

	resTSQL, err := coord.ExecuteSessionSQL(tsqlSess, q)
	if err != nil {
		t.Fatalf("T-SQL GROUP BY failed: %v", err)
	}
	if len(resTSQL.Rows) != 2 {
		t.Fatalf("expected T-SQL GROUP BY to merge 'A'/'a' and ' '/'' into 2 groups, got %d: %+v", len(resTSQL.Rows), resTSQL.Rows)
	}
}

func TestRegression_SpecKit_TSQL_GroupByTrailingSpace(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE gb_space (id INT PRIMARY KEY, c1 VARCHAR(20), c3 INT);
		INSERT INTO gb_space VALUES (1, '', 1), (2, ' ', 0), (3, 'A ', 10), (4, 'a', 20);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	res, err := coord.ExecuteSQL(`SELECT c1, COUNT(*) AS cnt, SUM(c3) AS s FROM gb_space GROUP BY c1;`)
	if err != nil {
		t.Fatalf("T-SQL GROUP BY failed: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected T-SQL GROUP BY to treat ''==' ' and 'A '=='a' (2 groups), got %d: %+v", len(res.Rows), res.Rows)
	}
}

func TestRegression_SpecKit_PG_SubqueryInOrderByAmbiguity(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-subq-ord"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE sq_p (id INT PRIMARY KEY);
		CREATE TABLE sq_s (id INT PRIMARY KEY, t1_id INT);
		INSERT INTO sq_p VALUES (4), (6);
		INSERT INTO sq_s VALUES (1, 4), (2, 6);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	q := `SELECT id, id FROM sq_p WHERE id IN (SELECT t1_id FROM sq_s WHERE t1_id IS NOT NULL) ORDER BY id`
	if res, err := coord.ExecuteSessionSQL(pgSess, q); err != nil || len(res.Rows) != 2 {
		t.Fatalf("expected PG IN-subquery SELECT id, id ORDER BY id to succeed with 2 rows, got res=%+v err=%v", res, err)
	}
	plan := coord.PrepareQueryPlanForDialect(q, DialectPostgres)
	if plan != nil && plan.SelectPlan != nil {
		if res, handled, err := coord.ExecutePreparedNonVDBEPlan(pgSess, plan, nil, nil, nil); handled && err != nil {
			t.Fatalf("expected prepared PG IN-subquery to succeed, got err=%v res=%+v", err, res)
		}
	}
}

func TestRegression_SpecKit_PG_Int32ArithmeticOverflow(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-int32-ovf"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE i32_tbl (id INT PRIMARY KEY, c2 INT);
		INSERT INTO i32_tbl VALUES (1, 2147483647), (2, -2147483648);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	for _, q := range []string{
		`SELECT c2 + 1 FROM i32_tbl WHERE id = 1;`,
		`SELECT c2 - 1 FROM i32_tbl WHERE id = 2;`,
		`SELECT c2 * 2 FROM i32_tbl WHERE id = 1;`,
	} {
		if res, err := coord.ExecuteSessionSQL(pgSess, q); err == nil {
			t.Fatalf("expected PG INT32 overflow error for %q, got %+v", q, res)
		}
	}
}

func TestRegression_SpecKit_PG_ExistsSubqueryOrderByAmbiguity(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-exists-ord"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE ex_p (id INT PRIMARY KEY);
		CREATE TABLE ex_s (id INT PRIMARY KEY, t1_id INT);
		INSERT INTO ex_p VALUES (1), (4);
		INSERT INTO ex_s VALUES (10, 1), (20, 4);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	q := `SELECT id, id FROM ex_p WHERE EXISTS (SELECT 1 FROM ex_s WHERE ex_s.t1_id = ex_p.id) ORDER BY id`
	if res, err := coord.ExecuteSessionSQL(pgSess, q); err != nil || len(res.Rows) != 2 {
		t.Fatalf("expected PG EXISTS SELECT id, id ORDER BY id to succeed, got res=%+v err=%v", res, err)
	}
}

func TestRegression_SpecKit_TSQL_CoalesceNullifVarcharConversion(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE tsql_cn (id INT PRIMARY KEY, vc VARCHAR(30), dt DATETIME);
		INSERT INTO tsql_cn VALUES (1, 'SELECT * FROM t', '2020-02-29 12:00:00'), (2, '123', '2020-02-29 12:00:00');
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// 1. Non-numeric varchar in COALESCE(vc, -999) -> Msg 245 conversion failed
	if res, err := coord.ExecuteSQL(`SELECT COALESCE(vc, -999) FROM tsql_cn WHERE id = 1;`); err == nil {
		t.Fatalf("expected T-SQL Msg 245 for COALESCE('SELECT * FROM t', -999), got %+v", res)
	}
	// 2. Non-numeric varchar in NULLIF(vc, 0) -> Msg 245 conversion failed
	if res, err := coord.ExecuteSQL(`SELECT NULLIF(vc, 0) FROM tsql_cn WHERE id = 1;`); err == nil {
		t.Fatalf("expected T-SQL Msg 245 for NULLIF('SELECT * FROM t', 0), got %+v", res)
	}
	// 3. Numeric varchar in COALESCE(vc, -999) -> succeeds with 123
	resOK, err := coord.ExecuteSQL(`SELECT COALESCE(vc, -999) AS v FROM tsql_cn WHERE id = 2;`)
	if err != nil || len(resOK.Rows) != 1 || fmt.Sprintf("%v", resOK.Rows[0]["v"]) != "123" {
		t.Fatalf("expected COALESCE('123', -999) = 123, got %+v err=%v", resOK, err)
	}
	// 4. NULLIF(datetime, 0) in T-SQL -> succeeds (0 implicitly converts to 1900-01-01)
	if _, err := coord.ExecuteSQL(`SELECT NULLIF(dt, 0) FROM tsql_cn WHERE id = 1;`); err != nil {
		t.Fatalf("expected T-SQL NULLIF(datetime, 0) to succeed, got: %v", err)
	}
}

func TestRegression_SpecKit_TSQL_BooleanIsNullSyntaxError(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-bis"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE bis_tbl (id INT PRIMARY KEY, c5 INT);
		INSERT INTO bis_tbl VALUES (1, 0), (2, NULL);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	for _, q := range []string{
		`SELECT COUNT(*) AS total FROM bis_tbl WHERE (id = 1) IS NULL;`,
		`SELECT COUNT(*) AS total FROM bis_tbl WHERE ((c5 IN (0, NULL, 0))) IS NULL;`,
	} {
		if res, err := coord.ExecuteSQL(q); err == nil {
			t.Fatalf("expected T-SQL Msg 156 error for %q, got %+v", q, res)
		}
		if _, err := coord.ExecuteSessionSQL(pgSess, q); err != nil {
			t.Fatalf("expected PG boolean IS NULL to succeed for %q, got: %v", q, err)
		}
	}

	if _, err := coord.ExecuteSQL(`SELECT COUNT(*) AS total FROM bis_tbl WHERE c5 IS NULL;`); err != nil {
		t.Fatalf("expected T-SQL column IS NULL to succeed, got: %v", err)
	}
}

func TestRegression_SpecKit_TSQL_SumIntOverflow(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE t_sum_int (id INT PRIMARY KEY, grp INT, v INT);
		INSERT INTO t_sum_int VALUES (1, 1, 2147483647), (2, 1, 1);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// T-SQL: SUM(INT) exceeding int32 max -> Msg 8115
	if res, err := coord.ExecuteSQL(`SELECT grp, SUM(v) AS s FROM t_sum_int GROUP BY grp;`); err == nil {
		t.Fatalf("expected T-SQL SUM(INT) overflow Msg 8115, got %+v", res)
	}
	if res, err := coord.ExecuteSQL(`SELECT id, SUM(v) OVER (PARTITION BY grp) AS s FROM t_sum_int ORDER BY id;`); err == nil {
		t.Fatalf("expected T-SQL window SUM(INT) overflow Msg 8115, got %+v", res)
	}

	// PG: SUM(INT) promotes to bigint/numeric and succeeds
	pgSess := "pg-sum-int"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)
	if res, err := coord.ExecuteSessionSQL(pgSess, `SELECT grp, SUM(v) AS s FROM t_sum_int GROUP BY grp;`); err != nil || len(res.Rows) != 1 || fmt.Sprintf("%v", res.Rows[0]["s"]) != "2147483648" {
		t.Fatalf("expected PG SUM(INT)=2147483648, got res=%+v err=%v", res, err)
	}
}

func TestRegression_SpecKit_PG_WindowSumPartitionBool(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-win-bool"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE t_win_bool (id INT PRIMARY KEY, c2 BOOLEAN, c4 NUMERIC(18,4));
		INSERT INTO t_win_bool VALUES (10, false, -999.99), (11, true, -994.8484);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	res, err := coord.ExecuteSessionSQL(pgSess, `SELECT id, c2, SUM(c4) OVER (PARTITION BY c2) AS win_sum FROM t_win_bool WHERE c2 IS NOT NULL AND c4 IS NOT NULL ORDER BY id ASC;`)
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(res.Rows))
	}
	if got := fmt.Sprintf("%v", res.Rows[0]["win_sum"]); got != "-999.99" && got != "-999.9900" {
		t.Fatalf("expected false partition win_sum=-999.99, got %q (row=%+v)", got, res.Rows[0])
	}
}

func TestRegression_SpecKit_PG_SubqueryDuplicateOrderBy(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-in-ord"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE in_p (id INT PRIMARY KEY);
		CREATE TABLE in_s (id INT PRIMARY KEY, t1_id INT);
		INSERT INTO in_p VALUES (1), (4);
		INSERT INTO in_s VALUES (10, 1), (20, 4);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	q := `SELECT id, id FROM in_p WHERE id IN (SELECT t1_id FROM in_s WHERE t1_id IS NOT NULL) ORDER BY id;`
	if res, err := coord.ExecuteSessionSQL(pgSess, q); err != nil || len(res.Rows) != 2 {
		t.Fatalf("expected PG IN subquery SELECT id, id ORDER BY id to succeed, got res=%+v err=%v", res, err)
	}
}

func TestRegression_SpecKit_PG_LikeAndBooleanIsNull(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-like-3vl"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE t_pg_3vl (id INT PRIMARY KEY, c1 VARCHAR(50), c5 VARCHAR(50), t1_id INT);
		INSERT INTO t_pg_3vl VALUES (1, 'a', 'NULL', 1), (2, 'A', 'hello', 2), (3, 'null', NULL, 3), (4, NULL, 'world', 4);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// 1. PG LIKE is case-sensitive ('a%' matches only 'a', not 'A')
	res1, err := coord.ExecuteSessionSQL(pgSess, `SELECT COALESCE(SUM(CASE WHEN (c1 LIKE 'a%') THEN 1 ELSE 0 END), 0) AS total FROM t_pg_3vl;`)
	if err != nil || fmt.Sprintf("%v", res1.Rows[0]["total"]) != "1" {
		t.Fatalf("expected PG LIKE 'a%%' = 1, got res=%+v err=%v", res1, err)
	}

	// 2. CASE WHEN (c1 = 'null') matches only literal 'null', not SQL NULL
	res2, err := coord.ExecuteSessionSQL(pgSess, `SELECT COUNT(*) AS total FROM t_pg_3vl WHERE ((CASE WHEN (c1 = 'null') THEN 1 ELSE 0 END = 1));`)
	if err != nil || fmt.Sprintf("%v", res2.Rows[0]["total"]) != "1" {
		t.Fatalf("expected PG c1 = 'null' count = 1, got res=%+v err=%v", res2, err)
	}

	// 3. (NULL AND FALSE) IS NULL -> FALSE (0 rows), because CASE WHEN NULL THEN 1 ELSE 0 END = 0 -> 0 = 1 is FALSE
	res3, err := coord.ExecuteSessionSQL(pgSess, `SELECT COUNT(*) AS total FROM t_pg_3vl WHERE (((c5 LIKE '%NULL%') AND ((CASE WHEN (c5 < 'z') THEN 1 ELSE 0 END = 1) AND (t1_id = id)))) IS NULL;`)
	if err != nil {
		t.Fatalf("3VL IS NULL query failed: %v", err)
	}
	if fmt.Sprintf("%v", res3.Rows[0]["total"]) != "0" {
		t.Fatalf("expected 3VL (NULL AND FALSE) IS NULL count = 0, got res=%+v", res3)
	}

	// 4. (TRUE AND (TRUE AND NULL)) IS NULL -> TRUE
	if _, err := coord.ExecuteSessionSQL(pgSess, `INSERT INTO t_pg_3vl VALUES (5, 'x', 'NULL', NULL);`); err != nil {
		t.Fatalf("insert row 5 failed: %v", err)
	}
	res4, err := coord.ExecuteSessionSQL(pgSess, `SELECT COUNT(*) AS total FROM t_pg_3vl WHERE (((c5 LIKE '%NULL%') AND ((CASE WHEN (c5 < 'z') THEN 1 ELSE 0 END = 1) AND (t1_id = id)))) IS NULL;`)
	if err != nil || fmt.Sprintf("%v", res4.Rows[0]["total"]) != "1" {
		t.Fatalf("expected 3VL (TRUE AND NULL) IS NULL count = 1, got res=%+v err=%v", res4, err)
	}
}

func TestRegression_SpecKit_TSQL_BigintArithmeticOverflow(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE t_bi_ovf (id INT PRIMARY KEY, t1_id BIGINT, c2 BIGINT);
		INSERT INTO t_bi_ovf VALUES (1, -9223372036854775808, 9223372036854775807);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	for _, q := range []string{
		`SELECT (t1_id - 2) FROM t_bi_ovf;`,
		`SELECT (c2 * 10) FROM t_bi_ovf;`,
		`SELECT COUNT(*) FROM t_bi_ovf WHERE (c2 + 1) > 0;`,
	} {
		if res, err := coord.ExecuteSQL(q); err == nil {
			t.Fatalf("expected T-SQL BIGINT overflow Msg 8115 for %q, got %+v", q, res)
		}
	}
}

func TestRegression_SpecKit_PG_CaseSensitiveComparison(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-cs-cmp"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE t_pg_cs (id INT PRIMARY KEY, c2 VARCHAR(50), c5 VARCHAR(50));
		INSERT INTO t_pg_cs VALUES (1, 'null', 'a'), (2, 'NULL', 'A'), (3, 'hello', NULL);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// 1. WHERE NOT ((c2 = 'NULL')) -> id=1 ('null') and id=3 ('hello') = 2 rows
	res1, err := coord.ExecuteSessionSQL(pgSess, `SELECT COUNT(*) AS total FROM t_pg_cs WHERE NOT ((c2 = 'NULL'));`)
	if err != nil || fmt.Sprintf("%v", res1.Rows[0]["total"]) != "2" {
		t.Fatalf("expected PG NOT (c2 = 'NULL') = 2, got res=%+v err=%v", res1, err)
	}

	// 2. WHERE COALESCE(c5, 'A') = 'A' -> id=2 ('A') and id=3 (NULL->'A') = 2 rows, NOT id=1 ('a')
	res2, err := coord.ExecuteSessionSQL(pgSess, `SELECT COUNT(*) AS total FROM t_pg_cs WHERE (COALESCE(c5, 'A') = 'A');`)
	if err != nil || fmt.Sprintf("%v", res2.Rows[0]["total"]) != "2" {
		t.Fatalf("expected PG COALESCE(c5, 'A') = 'A' = 2, got res=%+v err=%v", res2, err)
	}
}

func TestRegression_SpecKit_PG_AbsFloatPreservesType(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-abs-flt"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE t_abs_f (id INT PRIMARY KEY, c1 DOUBLE PRECISION);
		INSERT INTO t_abs_f VALUES (1, 0.0), (2, -1e-20);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	res, err := coord.ExecuteSessionSQL(pgSess, `SELECT ABS(c1) AS a FROM t_abs_f ORDER BY id;`)
	if err != nil || len(res.Rows) != 2 {
		t.Fatalf("query failed: res=%+v err=%v", res, err)
	}
	if _, isFloat := res.Rows[0]["a"].(float64); !isFloat {
		t.Fatalf("expected ABS(0.0) to be float64, got %T (%v)", res.Rows[0]["a"], res.Rows[0]["a"])
	}
}

func TestRegression_SpecKit_TSQL_Int32ArithmeticOverflow(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE t_i32_tsql (id INT PRIMARY KEY, c1 INT, c2 INT);
		INSERT INTO t_i32_tsql VALUES (1, 2147483647, -2147483648);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	for _, q := range []string{
		`SELECT (c1 + 1) FROM t_i32_tsql;`,
		`SELECT (c2 - 1) FROM t_i32_tsql;`,
		`SELECT (c1 * 3) FROM t_i32_tsql;`,
		`SELECT COUNT(*) FROM t_i32_tsql WHERE (c1 * 3) > 255;`,
	} {
		if res, err := coord.ExecuteSQL(q); err == nil {
			t.Fatalf("expected T-SQL INT32 overflow Msg 8115 for %q, got %+v", q, res)
		}
	}
}

func TestRegression_SpecKit_PG_NoPadTrailingSpaces(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	pgSess := "pg-nopad"
	csPG, _ := coord.GetOrCreateSession(pgSess)
	csPG.Dialect = DialectPostgres
	defer coord.CloseSession(pgSess)

	if _, err := coord.ExecuteSessionSQL(pgSess, `
		CREATE TABLE t_pg_nopad (id INT PRIMARY KEY, c1 VARCHAR(20));
		INSERT INTO t_pg_nopad VALUES (1, ''), (2, ' '), (3, 'a'), (4, NULL);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// 1. PG NO PAD: '' = ' ' is FALSE, so only id=2 (' ') and id=4 (NULL -> ' ') match COALESCE(c1, ' ') = ' '.
	// Thus NOT (COALESCE(c1, ' ') = ' ') must match id=1 ('') and id=3 ('a') -> 2 rows.
	resPG, err := coord.ExecuteSessionSQL(pgSess, `SELECT COUNT(*) AS cnt FROM t_pg_nopad WHERE NOT ((COALESCE(c1, ' ') = ' '));`)
	if err != nil || fmt.Sprintf("%v", resPG.Rows[0]["cnt"]) != "2" {
		t.Fatalf("expected PG NO PAD count = 2, got res=%+v err=%v", resPG, err)
	}

	// 2. T-SQL PAD SPACE: '' = ' ' is TRUE, so only id=3 ('a') matches NOT (COALESCE(c1, ' ') = ' ') -> 1 row.
	resTSQL, err := coord.ExecuteSQL(`SELECT COUNT(*) AS cnt FROM t_pg_nopad WHERE NOT ((COALESCE(c1, ' ') = ' '));`)
	if err != nil || fmt.Sprintf("%v", resTSQL.Rows[0]["cnt"]) != "1" {
		t.Fatalf("expected T-SQL PAD SPACE count = 1, got res=%+v err=%v", resTSQL, err)
	}
}

func TestRegression_SpecKit_TSQL_NullifDatetimeInt(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE t_nullif_dt (id INT PRIMARY KEY, dt DATETIME);
		INSERT INTO t_nullif_dt VALUES (1, '1900-01-01'), (2, '2020-02-29 12:00:00');
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	res, err := coord.ExecuteSQL(`SELECT id, NULLIF(dt, 0) AS nv FROM t_nullif_dt ORDER BY id ASC;`)
	if err != nil || len(res.Rows) != 2 {
		t.Fatalf("query failed: res=%+v err=%v", res, err)
	}
	if res.Rows[0]["nv"] != nil {
		t.Fatalf("expected NULLIF('1900-01-01', 0) = nil, got %v (%T)", res.Rows[0]["nv"], res.Rows[0]["nv"])
	}
	if res.Rows[1]["nv"] == nil {
		t.Fatalf("expected NULLIF('2020-02-29 12:00:00', 0) != nil, got nil")
	}
}

func TestRegression_SpecKit_PKColumnEqualsOtherColumn(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE t_pk_col (id INT PRIMARY KEY, t1_id INT, c2 INT);
		INSERT INTO t_pk_col VALUES (1, 1, 10), (2, 5, 20), (3, 3, 30), (4, NULL, 40);
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	res, err := coord.ExecuteSQL(`SELECT id, t1_id FROM t_pk_col WHERE (id = t1_id) ORDER BY id;`)
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 rows for WHERE (id = t1_id), got %d (%+v)", len(res.Rows), res.Rows)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := false
	if n < 0 {
		neg = true
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
