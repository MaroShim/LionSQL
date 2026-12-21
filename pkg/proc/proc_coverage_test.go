package proc

import (
	"testing"
	"time"

	"lionsql/pkg/storage"
)

func TestProc_DateSysFTSAndBytecode_Coverage(t *testing.T) {
	// 1. FormatIdentPath, IsDatePart, bucketTimeBySeconds
	if got := FormatIdentPath("[dbo].[users]"); got == "" {
		t.Fatalf("expected non-empty FormatIdentPath")
	}
	if !IsDatePart("DAY") || !IsDatePart("month") || IsDatePart("not_a_part") {
		t.Fatalf("IsDatePart mismatch")
	}
	now := time.Date(2026, 12, 21, 10, 7, 30, 0, time.UTC)
	origin := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	bkt := bucketTimeBySeconds(now, origin, 5, 60)
	if bkt.Minute() != 5 || bkt.Second() != 0 {
		t.Fatalf("expected 5-minute bucket 10:05:00, got %v", bkt)
	}

	// 2. FTS builtins
	if !isFTSBuiltin("TO_TSVECTOR") || isFTSBuiltin("NON_FTS") {
		t.Fatalf("isFTSBuiltin mismatch")
	}
	if v, err := evalFTSBuiltin("TO_TSVECTOR", []storage.Value{storage.StringValue("hello world")}); err != nil || v.IsNull {
		t.Fatalf("TO_TSVECTOR failed: v=%+v err=%v", v, err)
	}
	if v, err := evalFTSBuiltin("TO_TSQUERY", []storage.Value{storage.StringValue("hello & world")}); err != nil || v.IsNull {
		t.Fatalf("TO_TSQUERY failed: v=%+v err=%v", v, err)
	}

	// 3. Sys builtins & helpers
	_ = AdvanceDBTS()
	if rv := NextRowVersion(); len(rv) != 8 {
		t.Fatalf("expected 8-byte rowversion, got %d", len(rv))
	}
	if u := GenerateUUIDv4(); len(u) != 36 {
		t.Fatalf("expected 36-char UUIDv4, got %q", u)
	}
	if got := pgTypeOfValue(storage.IntValue(1)); got != "integer" {
		t.Fatalf("pgTypeOfValue(Int) = %q", got)
	}
	if v := parseStorageInt64(storage.StringValue("123")); v != 123 {
		t.Fatalf("parseStorageInt64 = %d", v)
	}
	if s := formatPgTypeOID(storage.IntValue(23), storage.IntValue(-1)); s == "" {
		t.Fatalf("expected non-empty formatPgTypeOID(23, -1)")
	}
	if v, err := evalSysBuiltinWithErr("ISNULL", []storage.Value{storage.NullValue(storage.TypeInt), storage.IntValue(7)}); err != nil || v.IVal != 7 {
		t.Fatalf("evalSysBuiltinWithErr(ISNULL) = %+v (err=%v)", v, err)
	}
	if v, err := evalSysBuiltinWithErr("COALESCE", []storage.Value{storage.NullValue(storage.TypeVarChar), storage.StringValue("ok")}); err != nil || v.SVal != "ok" {
		t.Fatalf("evalSysBuiltinWithErr(COALESCE) = %+v (err=%v)", v, err)
	}

	// 4. RelQueryData / IndexScanData / ResultColsData String & cache methods
	rq := &RelQueryData{SQL: "SELECT 1", IntoVar: "v"}
	rq.SetCachedQueryInfo("dummyInfo")
	if rq.GetCachedQueryInfo() != "dummyInfo" {
		t.Fatalf("GetCachedQueryInfo mismatch")
	}
	rq.SetCachedPlan("dummyPlan")
	if rq.GetCachedPlan() != "dummyPlan" {
		t.Fatalf("GetCachedPlan mismatch")
	}
	if rq.String() == "" {
		t.Fatalf("expected non-empty RelQueryData.String()")
	}
	if (&IndexScanData{Table: "t", IndexName: "idx"}).String() == "" {
		t.Fatalf("expected non-empty IndexScanData.String()")
	}
	if (&ResultColsData{Columns: []string{"a"}}).String() == "" {
		t.Fatalf("expected non-empty ResultColsData.String()")
	}
	if OpHalt.String() == "" {
		t.Fatalf("expected non-empty OpCode.String()")
	}
}

func TestProc_DateBuiltins_Coverage(t *testing.T) {
	dt1 := storage.DateTimeValue(time.Date(2025, 3, 15, 14, 30, 45, 123000000, time.UTC))
	dt2 := storage.DateTimeValue(time.Date(2026, 6, 20, 16, 45, 50, 0, time.UTC))

	// DATEPART across all dateparts
	for _, part := range []string{"YEAR", "QUARTER", "MONTH", "DAYOFYEAR", "DAY", "WEEK", "WEEKDAY", "HOUR", "MINUTE", "SECOND", "MILLISECOND"} {
		if v := evalDateBuiltin("DATEPART", []storage.Value{storage.StringValue(part), dt1}); v.IsNull {
			t.Errorf("DATEPART(%s) returned NULL", part)
		}
	}

	// DATENAME across all dateparts
	for _, part := range []string{"YEAR", "QUARTER", "MONTH", "DAYOFYEAR", "DAY", "WEEK", "WEEKDAY", "HOUR", "MINUTE", "SECOND"} {
		if v := evalDateBuiltin("DATENAME", []storage.Value{storage.StringValue(part), dt1}); v.IsNull {
			t.Errorf("DATENAME(%s) returned NULL", part)
		}
	}

	// DATEDIFF across all dateparts
	for _, part := range []string{"YEAR", "QUARTER", "MONTH", "DAY", "WEEK", "HOUR", "MINUTE", "SECOND"} {
		if v := evalDateBuiltin("DATEDIFF", []storage.Value{storage.StringValue(part), dt1, dt2}); v.IsNull || v.IVal <= 0 {
			t.Errorf("DATEDIFF(%s) unexpected: %+v", part, v)
		}
	}

	// DATE_BUCKET across parts
	for _, part := range []string{"YEAR", "QUARTER", "MONTH", "WEEK", "DAY", "HOUR", "MINUTE", "SECOND"} {
		if v := evalDateBuiltin("DATE_BUCKET", []storage.Value{storage.StringValue(part), storage.IntValue(1), dt1}); v.IsNull {
			t.Errorf("DATE_BUCKET(%s) returned NULL", part)
		}
	}

	// DATEADD, EOMONTH, DATEFROMPARTS, TIMEFROMPARTS, DATETIMEFROMPARTS, ISDATE, DATE_TRUNC
	for _, part := range []string{"YEAR", "QUARTER", "MONTH", "WEEK", "DAY", "HOUR", "MINUTE", "SECOND"} {
		if v := evalDateBuiltin("DATEADD", []storage.Value{storage.StringValue(part), storage.IntValue(2), dt1}); v.IsNull {
			t.Errorf("DATEADD(%s) returned NULL", part)
		}
	}
	if v := evalDateBuiltin("EOMONTH", []storage.Value{dt1}); v.IsNull {
		t.Errorf("EOMONTH returned NULL")
	}
	if v := evalDateBuiltin("DATEFROMPARTS", []storage.Value{storage.IntValue(2026), storage.IntValue(12), storage.IntValue(21)}); v.IsNull {
		t.Errorf("DATEFROMPARTS returned NULL")
	}
	if v := evalDateBuiltin("TIMEFROMPARTS", []storage.Value{storage.IntValue(12), storage.IntValue(30), storage.IntValue(45), storage.IntValue(0), storage.IntValue(0)}); v.IsNull {
		t.Errorf("TIMEFROMPARTS returned NULL")
	}
	if v := evalDateBuiltin("DATETIMEFROMPARTS", []storage.Value{storage.IntValue(2026), storage.IntValue(12), storage.IntValue(21), storage.IntValue(10), storage.IntValue(20), storage.IntValue(30), storage.IntValue(0)}); v.IsNull {
		t.Errorf("DATETIMEFROMPARTS returned NULL")
	}
	if v := evalDateBuiltin("ISDATE", []storage.Value{storage.StringValue("2026-12-21")}); v.IVal != 1 {
		t.Errorf("ISDATE expected 1, got %+v", v)
	}
	if v := evalDateBuiltin("ISDATE", []storage.Value{storage.StringValue("not-a-date")}); v.IVal != 0 {
		t.Errorf("ISDATE invalid expected 0, got %+v", v)
	}
	if v := evalDateBuiltin("DATE_TRUNC", []storage.Value{storage.StringValue("month"), dt1}); v.IsNull {
		t.Errorf("DATE_TRUNC returned NULL")
	}
	for _, fmtStr := range []string{"yyyy-MM-dd HH:mm:ss", "d", "D", "t", "T", "yyyy/MM/dd"} {
		if s := formatDateCustom(dt1.TVal, fmtStr); s == "" {
			t.Errorf("formatDateCustom(%q) empty", fmtStr)
		}
	}
}

func TestProc_SysBuiltinsAndPgTypes_Coverage(t *testing.T) {
	// pgTypeOfValue across all storage types
	for _, v := range []storage.Value{
		storage.NullValue(storage.TypeInt),
		storage.IntValue(1),
		storage.FloatValue(1.5),
		storage.RealValue(1.5),
		storage.BoolValue(true),
		storage.StringValue("a"),
		storage.DateValue(time.Now()),
		storage.DateTimeValue(time.Now()),
		storage.TimeValue(time.Now()),
		storage.UUIDValue("550e8400-e29b-41d4-a716-446655440000"),
		storage.BinaryValue([]byte{1, 2}),
		{Type: storage.TypeJSON, SVal: "{}"},
	} {
		if got := pgTypeOfValue(v); got == "" {
			t.Errorf("pgTypeOfValue(%v) returned empty", v.Type)
		}
	}

	// formatPgTypeOID across common PostgreSQL OIDs
	for _, oid := range []int64{16, 17, 20, 21, 23, 25, 114, 700, 701, 1043, 1082, 1114, 1700, 2950, 99999} {
		if got := formatPgTypeOID(storage.IntValue(oid), storage.IntValue(-1)); got == "" {
			t.Errorf("formatPgTypeOID(%d) returned empty", oid)
		}
	}
	_ = formatPgTypeOID(storage.IntValue(1043), storage.IntValue(54))
	_ = formatPgTypeOID(storage.IntValue(1700), storage.IntValue((10<<16)|2+4))

	// Common evalSysBuiltin calls
	_ = evalSysBuiltin("NEWID", nil)
	_ = evalSysBuiltin("GEN_RANDOM_UUID", nil)
	_ = evalSysBuiltin("IIF", []storage.Value{storage.BoolValue(true), storage.IntValue(1), storage.IntValue(2)})
	_ = evalSysBuiltin("IIF", []storage.Value{storage.BoolValue(false), storage.IntValue(1), storage.IntValue(2)})
	_ = evalSysBuiltin("NULLIF", []storage.Value{storage.IntValue(5), storage.IntValue(5)})
	_ = evalSysBuiltin("GREATEST", []storage.Value{storage.IntValue(1), storage.IntValue(9), storage.IntValue(3)})
	_ = evalSysBuiltin("LEAST", []storage.Value{storage.IntValue(1), storage.IntValue(9), storage.IntValue(3)})
	_ = evalSysBuiltin("CHOOSE", []storage.Value{storage.IntValue(2), storage.StringValue("a"), storage.StringValue("b")})
	_ = evalSysBuiltin("ISNUMERIC", []storage.Value{storage.StringValue("123.45")})
	_ = evalSysBuiltin("ISNUMERIC", []storage.Value{storage.StringValue("abc")})
	_ = evalSysBuiltin("SERVERPROPERTY", []storage.Value{storage.StringValue("ProductVersion")})
	_ = evalSysBuiltin("VERSION", nil)
	_ = evalSysBuiltin("PG_TYPEOF", []storage.Value{storage.IntValue(1)})
	_ = evalSysBuiltin("FORMAT_TYPE", []storage.Value{storage.IntValue(23), storage.IntValue(-1)})
}

func TestProc_MathAndStringBuiltins_Coverage(t *testing.T) {
	// Math builtins
	for _, tc := range []struct {
		fn   string
		args []storage.Value
	}{
		{"ABS", []storage.Value{storage.IntValue(-5)}},
		{"CEILING", []storage.Value{storage.FloatValue(1.2)}},
		{"FLOOR", []storage.Value{storage.FloatValue(1.8)}},
		{"ROUND", []storage.Value{storage.FloatValue(1.2345), storage.IntValue(2)}},
		{"TRUNC", []storage.Value{storage.FloatValue(1.2345), storage.IntValue(2)}},
		{"POWER", []storage.Value{storage.IntValue(2), storage.IntValue(3)}},
		{"SQRT", []storage.Value{storage.IntValue(16)}},
		{"SIGN", []storage.Value{storage.IntValue(-10)}},
		{"MOD", []storage.Value{storage.IntValue(10), storage.IntValue(3)}},
		{"PI", nil},
		{"SIN", []storage.Value{storage.FloatValue(0)}},
		{"COS", []storage.Value{storage.FloatValue(0)}},
		{"TAN", []storage.Value{storage.FloatValue(0)}},
		{"EXP", []storage.Value{storage.FloatValue(1)}},
		{"LOG", []storage.Value{storage.FloatValue(10)}},
		{"LOG10", []storage.Value{storage.FloatValue(100)}},
		{"DEGREES", []storage.Value{storage.FloatValue(3.14159)}},
		{"RADIANS", []storage.Value{storage.FloatValue(180)}},
	} {
		if v := evalMathBuiltin(tc.fn, tc.args); v.IsNull {
			t.Errorf("evalMathBuiltin(%s) returned NULL", tc.fn)
		}
	}

	// String builtins
	for _, tc := range []struct {
		fn   string
		args []storage.Value
	}{
		{"LEFT", []storage.Value{storage.StringValue("hello"), storage.IntValue(2)}},
		{"RIGHT", []storage.Value{storage.StringValue("hello"), storage.IntValue(2)}},
		{"LTRIM", []storage.Value{storage.StringValue("  hi")}},
		{"RTRIM", []storage.Value{storage.StringValue("hi  ")}},
		{"TRIM", []storage.Value{storage.StringValue("  hi  ")}},
		{"REVERSE", []storage.Value{storage.StringValue("abc")}},
		{"SPACE", []storage.Value{storage.IntValue(3)}},
		{"SUBSTRING", []storage.Value{storage.StringValue("abcdef"), storage.IntValue(2), storage.IntValue(3)}},
		{"STUFF", []storage.Value{storage.StringValue("abcdef"), storage.IntValue(2), storage.IntValue(3), storage.StringValue("XYZ")}},
		{"TRANSLATE", []storage.Value{storage.StringValue("hello"), storage.StringValue("el"), storage.StringValue("ip")}},
		{"INITCAP", []storage.Value{storage.StringValue("hello world")}},
		{"SOUNDEX", []storage.Value{storage.StringValue("Robert")}},
		{"DIFFERENCE", []storage.Value{storage.StringValue("Robert"), storage.StringValue("Rupert")}},
		{"PATINDEX", []storage.Value{storage.StringValue("%ell%"), storage.StringValue("hello")}},
		{"ASCII", []storage.Value{storage.StringValue("A")}},
		{"CHAR", []storage.Value{storage.IntValue(65)}},
		{"UNICODE", []storage.Value{storage.StringValue("A")}},
		{"NCHAR", []storage.Value{storage.IntValue(65)}},
	} {
		if v := evalStringBuiltin(tc.fn, tc.args); v.IsNull {
			t.Errorf("evalStringBuiltin(%s) returned NULL", tc.fn)
		}
	}
}

func TestProc_CacheCompilerAndEvalHelpers_Coverage(t *testing.T) {
	// 1. PlanCache (cache.go)
	pc := NewPlanCache()
	script := "CREATE PROCEDURE p_cache_cov AS BEGIN SELECT 1; END"
	stmt1, err := pc.GetOrCompile(script)
	if err != nil || stmt1 == nil {
		t.Fatalf("GetOrCompile failed: %v", err)
	}
	stmt2, err := pc.GetOrCompile(script)
	if err != nil || stmt2 != stmt1 {
		t.Fatalf("expected cache hit returning same stmt")
	}
	pc.PutByName("p_cache_cov", stmt1)
	if got, ok := pc.GetByName("p_cache_cov"); !ok || got == nil {
		t.Fatalf("GetByName failed")
	}
	hits, misses := pc.Stats()
	if hits < 1 || misses < 1 || pc.Len() < 1 {
		t.Fatalf("unexpected PlanCache stats: hits=%d misses=%d len=%d", hits, misses, pc.Len())
	}

	// 2. CompileAnonymousBlock, CompileStatements, Program helpers
	prog, err := CompileAnonymousBlock("DECLARE @x INT = 5; SELECT @x + 1 AS res;")
	if err != nil || prog == nil {
		t.Fatalf("CompileAnonymousBlock failed: %v", err)
	}
	_ = prog.HasOp(OpHalt)
	_ = prog.ResultColumns()
	_ = prog.AddInstruction(OpHalt, 0, 0, 0, "cov_data")
	if !prog.HasOp(OpHalt) {
		t.Fatalf("expected Program to have OpHalt after AddInstruction")
	}

	if pBatch, err := CompileStatements("anon_cov", []Statement{&ReturnStmt{}}); err != nil || pBatch == nil {
		t.Fatalf("CompileStatements failed: %v", err)
	}

	// 3. ExprHasSubquery & EvalUpdateRowExpr
	subExpr := NewParser(NewLexer("id IN (SELECT id FROM t)")).ParseExpr()
	if !ExprHasSubquery(subExpr) {
		t.Fatalf("expected ExprHasSubquery=true")
	}
	litExpr := NewParser(NewLexer("1 + 2")).ParseExpr()
	if ExprHasSubquery(litExpr) {
		t.Fatalf("expected ExprHasSubquery=false")
	}
	val, err := EvalUpdateRowExpr(litExpr, map[string]any{"id": int64(1)}, nil)
	if err != nil || val == nil {
		t.Fatalf("EvalUpdateRowExpr(1+2) = %+v (err=%v)", val, err)
	}
}
