package engine

import (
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
