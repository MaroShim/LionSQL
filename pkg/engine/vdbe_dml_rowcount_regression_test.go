package engine_test

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
)

func TestVDBE_DeleteAndUpdateFrom_VarsAndRowCount(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer coord.Close()

	setup := []string{
		"CREATE TABLE t_target (id INT PRIMARY KEY, grp INT, val INT);",
		"CREATE TABLE t_filter (grp INT PRIMARY KEY, active INT);",
		"INSERT INTO t_target VALUES (1, 10, 100), (2, 10, 200), (3, 20, 300);",
		"INSERT INTO t_filter VALUES (10, 1), (20, 0);",
	}
	for _, sql := range setup {
		if _, err := coord.ExecuteSQL(sql); err != nil {
			t.Fatalf("setup %q failed: %v", sql, err)
		}
	}

	procSQL := `
		CREATE PROCEDURE usp_test_dml_rc
		AS
		BEGIN
			DECLARE @activeFlag INT;
			SET @activeFlag = 1;
			DECLARE @updCount INT;
			DECLARE @delCount INT;

			UPDATE t
			SET val = t.val + 50
			FROM t_target t
			JOIN t_filter f ON t.grp = f.grp
			WHERE f.active = @activeFlag;
			SET @updCount = @@ROWCOUNT;

			DELETE t
			FROM t_target t
			JOIN t_filter f ON t.grp = f.grp
			WHERE f.active = @activeFlag;
			SET @delCount = @@ROWCOUNT;

			SELECT @updCount AS upd_cnt, @delCount AS del_cnt;
		END;
	`
	if _, err := coord.ExecuteSQL(procSQL); err != nil {
		t.Fatalf("CREATE PROCEDURE failed: %v", err)
	}
	res, err := coord.ExecuteSQL("EXEC usp_test_dml_rc;")
	if err != nil {
		t.Fatalf("VDBE batch failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 result row, got %d (%+v)", len(res.Rows), res.Rows)
	}
	if got := res.Rows[0]["upd_cnt"]; got != int64(2) {
		t.Fatalf("upd_cnt = %#v (%T), want int64(2)", got, got)
	}
	if got := res.Rows[0]["del_cnt"]; got != int64(2) {
		t.Fatalf("del_cnt = %#v (%T), want int64(2)", got, got)
	}

	rem, err := coord.ExecuteSQL("SELECT id FROM t_target ORDER BY id;")
	if err != nil {
		t.Fatalf("verify remaining rows failed: %v", err)
	}
	if len(rem.Rows) != 1 || rem.Rows[0]["id"] != int64(3) {
		t.Fatalf("remaining rows = %+v, want [{id:3}]", rem.Rows)
	}
}
