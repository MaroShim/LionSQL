package engine

import (
	"fmt"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestSlidingWindowOverflowParity(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	// 1. Both queries overflow when final sum > MaxInt64
	if _, err := coord.ExecuteSQL(`CREATE TABLE t_sw (id INT PRIMARY KEY, c1 BIGINT)`); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO t_sw VALUES (1, 5000000000000000000), (2, 5000000000000000000)`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	qA := `SELECT t1.id, t1.c1, SUM(t1.c1) OVER (ORDER BY t1.id ASC ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS running_total FROM t_sw t1 WHERE t1.c1 IS NOT NULL ORDER BY t1.id ASC;`
	qB := `SELECT t1.id, t1.c1, (SELECT COALESCE(SUM(t2.c1), 0) FROM t_sw t2 WHERE t2.id <= t1.id AND t2.c1 IS NOT NULL) AS running_total FROM t_sw t1 WHERE t1.c1 IS NOT NULL ORDER BY t1.id ASC;`

	_, errA := coord.ExecuteSQL(qA)
	_, errB := coord.ExecuteSQL(qB)
	if (errA == nil) != (errB == nil) {
		t.Fatalf("overflow parity mismatch: qA err=%v, qB err=%v", errA, errB)
	}

	// 2. Order-independent INT sum (intermediate partial sum exceeds int32 in hash/map scan order, final sum fits in int32)
	if _, err := coord.ExecuteSQL(`CREATE TABLE t_sw_int (id INT PRIMARY KEY, c2 INT NOT NULL)`); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	inserts := []string{
		"INSERT INTO t_sw_int VALUES (1, 2147483646);",
		"INSERT INTO t_sw_int VALUES (2, -2147483647);",
		"INSERT INTO t_sw_int VALUES (3, 1);",
		"INSERT INTO t_sw_int VALUES (4, -2147483648);",
		"INSERT INTO t_sw_int VALUES (5, 2147483646);",
		"INSERT INTO t_sw_int VALUES (6, 100);",
		"INSERT INTO t_sw_int VALUES (7, 1);",
		"INSERT INTO t_sw_int VALUES (8, 0);",
		"INSERT INTO t_sw_int VALUES (9, 1);",
		"INSERT INTO t_sw_int VALUES (10, -2147483647);",
	}
	for _, dml := range inserts {
		if _, err := coord.ExecuteSQL(dml); err != nil {
			t.Fatalf("insert failed: %v", err)
		}
	}
	qIntA := `SELECT t1.id, t1.c2, SUM(t1.c2) OVER (ORDER BY t1.id ASC ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS running_total FROM t_sw_int t1 WHERE t1.c2 IS NOT NULL ORDER BY t1.id ASC;`
	qIntB := `SELECT t1.id, t1.c2, (SELECT COALESCE(SUM(t2.c2), 0) FROM t_sw_int t2 WHERE t2.id <= t1.id AND t2.c2 IS NOT NULL) AS running_total FROM t_sw_int t1 WHERE t1.c2 IS NOT NULL ORDER BY t1.id ASC;`
	resIntA, errIntA := coord.ExecuteSQL(qIntA)
	resIntB, errIntB := coord.ExecuteSQL(qIntB)
	if (errIntA != nil) != (errIntB != nil) {
		t.Fatalf("INT sliding window error parity mismatch: errA=%v vs errB=%v", errIntA, errIntB)
	}
	if errIntA == nil && fmt.Sprintf("%v", resIntA.Rows) != fmt.Sprintf("%v", resIntB.Rows) {
		t.Fatalf("INT sliding window result mismatch: A=%v vs B=%v", resIntA.Rows, resIntB.Rows)
	}

	// 3. Order-independent BIGINT sum (intermediate partial sum exceeds int64, final sum fits in int64)
	if _, err := coord.ExecuteSQL(`CREATE TABLE t_sw_big (id INT PRIMARY KEY, c4 BIGINT NOT NULL)`); err != nil {
		t.Fatalf("DDL failed: %v", err)
	}
	bigInserts := []string{
		"INSERT INTO t_sw_big VALUES (1, 6000000000000000000);",
		"INSERT INTO t_sw_big VALUES (2, -6000000000000000000);",
		"INSERT INTO t_sw_big VALUES (3, 6000000000000000000);",
		"INSERT INTO t_sw_big VALUES (4, -6000000000000000000);",
		"INSERT INTO t_sw_big VALUES (5, 6000000000000000000);",
	}
	for _, dml := range bigInserts {
		if _, err := coord.ExecuteSQL(dml); err != nil {
			t.Fatalf("insert failed: %v", err)
		}
	}
	qBigA := `SELECT t1.id, t1.c4, SUM(t1.c4) OVER (ORDER BY t1.id ASC ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS running_total FROM t_sw_big t1 WHERE t1.c4 IS NOT NULL ORDER BY t1.id ASC;`
	qBigB := `SELECT t1.id, t1.c4, (SELECT COALESCE(SUM(t2.c4), 0) FROM t_sw_big t2 WHERE t2.id <= t1.id AND t2.c4 IS NOT NULL) AS running_total FROM t_sw_big t1 WHERE t1.c4 IS NOT NULL ORDER BY t1.id ASC;`
	resBigA, errBigA := coord.ExecuteSQL(qBigA)
	resBigB, errBigB := coord.ExecuteSQL(qBigB)
	if (errBigA != nil) != (errBigB != nil) {
		t.Fatalf("BIGINT sliding window error parity mismatch: errA=%v vs errB=%v", errBigA, errBigB)
	}
	if errBigA == nil && fmt.Sprintf("%v", resBigA.Rows) != fmt.Sprintf("%v", resBigB.Rows) {
		t.Fatalf("BIGINT sliding window result mismatch: A=%v vs B=%v", resBigA.Rows, resBigB.Rows)
	}
}
