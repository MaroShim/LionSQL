package engine

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

// 1. Float/int64 boundary values across JSON_VALUE, OPENJSON, and PIVOT SUM
// must never silently clamp out-of-range floats (e.g. 1e20, -1e20, 2^63) to MaxInt64/MinInt64.
func TestFuzzBatch11_1_FloatBoundaries_JSON_OpenJSON_Pivot(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b11_flt_json"

		// JSON_VALUE with 1e20 and -1e20
		r := execFuzzMust(t, coord, sess, `SELECT JSON_VALUE('{"big":1e20,"neg":-1e20,"ok":42}', '$.big') AS big_v, JSON_VALUE('{"big":1e20,"neg":-1e20,"ok":42}', '$.neg') AS neg_v, JSON_VALUE('{"big":1e20,"neg":-1e20,"ok":42}', '$.ok') AS ok_v;`)
		if len(r.Rows) != 1 {
			t.Fatalf("%s: expected 1 row from JSON_VALUE, got %+v", name, r.Rows)
		}
		bigStr := fmt.Sprintf("%v", r.Rows[0]["big_v"])
		negStr := fmt.Sprintf("%v", r.Rows[0]["neg_v"])
		if strings.Contains(bigStr, "9223372036854775807") || strings.Contains(bigStr, "9223372036854775808") {
			t.Fatalf("%s: JSON_VALUE big clamped to int64 bound: %s", name, bigStr)
		}
		if strings.Contains(negStr, "9223372036854775808") {
			t.Fatalf("%s: JSON_VALUE neg clamped to MinInt64: %s", name, negStr)
		}
		if okStr := fmt.Sprintf("%v", r.Rows[0]["ok_v"]); okStr != "42" {
			t.Fatalf("%s: JSON_VALUE ok expected 42, got %s", name, okStr)
		}

		// OPENJSON with out-of-range float numbers
		ro := execFuzzMust(t, coord, sess, `SELECT [key], [value] FROM OPENJSON('{"big":1e20,"neg":-1e20,"small":7}');`)
		if len(ro.Rows) != 3 {
			t.Fatalf("%s: expected 3 rows from OPENJSON, got %+v", name, ro.Rows)
		}
		for _, row := range ro.Rows {
			k := fmt.Sprintf("%v", row["key"])
			v := fmt.Sprintf("%v", row["value"])
			if (k == "big" || k == "neg") && (strings.Contains(v, "9223372036854775807") || strings.Contains(v, "9223372036854775808")) {
				t.Fatalf("%s: OPENJSON key=%s clamped to int64 bound: %s", name, k, v)
			}
			if k == "small" && v != "7" {
				t.Fatalf("%s: OPENJSON small expected 7, got %s", name, v)
			}
		}

		// PIVOT SUM with 1e20 and 2e20
		for _, q := range []string{
			"CREATE TABLE pvt_b11 (id INT PRIMARY KEY, cat VARCHAR(10), amt FLOAT);",
			"INSERT INTO pvt_b11 VALUES (1, 'A', 1e20), (2, 'A', 2e20), (3, 'B', 10.0);",
		} {
			execFuzzMust(t, coord, sess, q)
		}
		rp := execFuzzMust(t, coord, sess, "SELECT [A], [B] FROM (SELECT cat, amt FROM pvt_b11) AS src PIVOT (SUM(amt) FOR cat IN ([A], [B])) AS p;")
		if len(rp.Rows) != 1 {
			t.Fatalf("%s: expected 1 row from PIVOT, got %+v", name, rp.Rows)
		}
		av, ok := rp.Rows[0]["A"].(float64)
		if !ok {
			t.Fatalf("%s: PIVOT [A] expected float64 for 3e20, got %T (%v)", name, rp.Rows[0]["A"], rp.Rows[0]["A"])
		}
		if math.Abs(av-3e20) > 1e14 {
			t.Fatalf("%s: PIVOT [A] corrupted/clamped: got %g, want 3e20", name, av)
		}
	})
}

// 2. Schema-qualified DML (e.g. [SalesLT].[Items]) must execute cleanly without
// leaking IDENTITY allocations on failed VDBE fast-path attempts.
func TestFuzzBatch11_2_SchemaQualifiedDML_IdentityNoLeak(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b11_schema_dml"
		for _, q := range []string{
			"CREATE TABLE [SalesLT].[Items] ([ItemID] INT IDENTITY(1,1) PRIMARY KEY, [Name] VARCHAR(50) NOT NULL, [Qty] INT NOT NULL);",
			"CREATE TABLE [SalesLT].[ItemLog] ([LogID] INT IDENTITY(1,1) PRIMARY KEY, [ItemID] INT NOT NULL, [Note] VARCHAR(50), FOREIGN KEY ([ItemID]) REFERENCES [SalesLT].[Items]([ItemID]));",
			"INSERT INTO [SalesLT].[Items] ([Name], [Qty]) VALUES ('Alpha', 10), ('Beta', 20), ('Gamma', 30);",
		} {
			execFuzzMust(t, coord, sess, q)
		}

		// Verify contiguous 1, 2, 3 identity sequence (no gap from fallback)
		r := execFuzzMust(t, coord, sess, "SELECT ItemID, Name, Qty FROM [SalesLT].[Items] ORDER BY ItemID ASC;")
		if len(r.Rows) != 3 {
			t.Fatalf("%s: expected 3 items, got %+v", name, r.Rows)
		}
		for i, wantID := range []int64{1, 2, 3} {
			got := fmt.Sprintf("%v", r.Rows[i]["ItemID"])
			if got != fmt.Sprintf("%d", wantID) {
				t.Fatalf("%s: row %d ItemID mismatch: got %s, want %d (rows=%+v)", name, i, got, wantID, r.Rows)
			}
		}

		// FK referencing identity PK 1, 2, 3 must succeed
		execFuzzMust(t, coord, sess, "INSERT INTO [SalesLT].[ItemLog] ([ItemID], [Note]) VALUES (1, 'a'), (2, 'b'), (3, 'c');")

		// Schema-qualified UPDATE & DELETE
		execFuzzMust(t, coord, sess, "UPDATE [SalesLT].[Items] SET Qty = 99 WHERE ItemID = 2;")
		ru := execFuzzMust(t, coord, sess, "SELECT Qty FROM [SalesLT].[Items] WHERE ItemID = 2;")
		if len(ru.Rows) != 1 || fmt.Sprintf("%v", ru.Rows[0]["Qty"]) != "99" {
			t.Fatalf("%s: schema-qualified UPDATE failed: %+v", name, ru.Rows)
		}
		execFuzzMust(t, coord, sess, "DELETE FROM [SalesLT].[ItemLog] WHERE ItemID = 3;")
		execFuzzMust(t, coord, sess, "DELETE FROM [SalesLT].[Items] WHERE ItemID = 3;")
		rc := execFuzzMust(t, coord, sess, "SELECT COUNT(*) AS cnt FROM [SalesLT].[Items];")
		if len(rc.Rows) != 1 || fmt.Sprintf("%v", rc.Rows[0]["cnt"]) != "2" {
			t.Fatalf("%s: schema-qualified DELETE failed: %+v", name, rc.Rows)
		}
	})
}

// 3. Cursor batch routing boundary (session cursor vs procedural WHILE/BEGIN cursor)
// and DROP INDEX strict / IF EXISTS / Tolerant DDL idempotency.
func TestFuzzBatch11_3_CursorBoundary_And_DropIndexTolerantIdempotency(t *testing.T) {
	openBothForBatch2(t, func(t *testing.T, name string, coord *Coordinator) {
		sess := "b11_cur_ddl"

		// Session cursor without WHILE/BEGIN must route through session cursor engine
		execFuzzMust(t, coord, sess, "DECLARE c_b11 CURSOR FOR SELECT 1; OPEN c_b11; FETCH NEXT FROM c_b11;")
		rs1 := execFuzzMust(t, coord, sess, "SELECT @@FETCH_STATUS AS fs;")
		if len(rs1.Rows) == 0 || fmt.Sprintf("%v", rs1.Rows[0]["fs"]) != "0" {
			t.Fatalf("%s: expected @@FETCH_STATUS=0, got %+v", name, rs1.Rows)
		}
		execFuzzMust(t, coord, sess, "FETCH NEXT FROM c_b11;")
		rs2 := execFuzzMust(t, coord, sess, "SELECT @@FETCH_STATUS AS fs;")
		if len(rs2.Rows) == 0 || fmt.Sprintf("%v", rs2.Rows[0]["fs"]) != "-1" {
			t.Fatalf("%s: expected @@FETCH_STATUS=-1 after EOF, got %+v", name, rs2.Rows)
		}
		execFuzzMust(t, coord, sess, "CLOSE c_b11; DEALLOCATE c_b11;")

		// FORWARD_ONLY rejects FETCH LAST with Msg 16911
		_, err := coord.ExecuteSessionSQL(sess, "DECLARE c_fwd CURSOR FORWARD_ONLY FOR SELECT 1 UNION SELECT 2; OPEN c_fwd; FETCH LAST FROM c_fwd;")
		if err == nil || (!strings.Contains(err.Error(), "Msg 16911") && !strings.Contains(err.Error(), "forward only")) {
			t.Fatalf("%s: expected Msg 16911 on FORWARD_ONLY FETCH LAST, got: %v", name, err)
		}
		_, _ = coord.ExecuteSessionSQL(sess, "CLOSE c_fwd; DEALLOCATE c_fwd;")

		// Procedural cursor batch with WHILE/BEGIN executes in a single VM frame
		execFuzzMust(t, coord, sess, "CREATE TABLE cur_src_b11 (id INT PRIMARY KEY, v INT NOT NULL);")
		execFuzzMust(t, coord, sess, "INSERT INTO cur_src_b11 VALUES (1, 10), (2, 20), (3, 30);")
		batch := "DECLARE @s INT = 0, @v INT; DECLARE cur_p CURSOR FOR SELECT v FROM cur_src_b11 ORDER BY id; OPEN cur_p; FETCH NEXT FROM cur_p INTO @v; WHILE @@FETCH_STATUS = 0 BEGIN SET @s = @s + @v; FETCH NEXT FROM cur_p INTO @v; END; CLOSE cur_p; DEALLOCATE cur_p; SELECT @s AS total;"
		rp := execFuzzMust(t, coord, sess, batch)
		if len(rp.Rows) != 1 || fmt.Sprintf("%v", rp.Rows[0]["total"]) != "60" {
			t.Fatalf("%s: procedural cursor total expected 60, got %+v", name, rp.Rows)
		}

		// DROP INDEX strict vs IF EXISTS vs Tolerant DDL idempotency
		if _, err := coord.ExecuteSessionSQL(sess, "DROP INDEX idx_missing_b11;"); err == nil {
			t.Fatalf("%s: expected error for DROP INDEX missing in strict mode", name)
		}
		for i := 0; i < 2; i++ {
			execFuzzMust(t, coord, sess, "DROP INDEX IF EXISTS idx_missing_b11;")
		}
		coord.SetTolerantDDL(true)
		for i := 0; i < 2; i++ {
			execFuzzMust(t, coord, sess, "DROP INDEX idx_missing_b11;")
		}
		coord.SetTolerantDDL(false)
		if _, err := coord.ExecuteSessionSQL(sess, "DROP INDEX idx_missing_b11;"); err == nil {
			t.Fatalf("%s: expected error after restoring strict DDL mode", name)
		}
	})
}
