package proc

import (
	"strings"
	"testing"
	"time"

	"lionsql/pkg/storage"
)

func TestCheckTsqlNumericCoercion(t *testing.T) {
	if err := CheckTsqlNumericCoercion(123); err != nil {
		t.Fatalf("expected nil for int, got %v", err)
	}
	if err := CheckTsqlNumericCoercion("  42.5 "); err != nil {
		t.Fatalf("expected nil for numeric string, got %v", err)
	}
	if err := CheckTsqlNumericCoercion(storage.StringValue("abc")); err == nil || !strings.Contains(err.Error(), "Msg 245") {
		t.Fatalf("expected Msg 245, got %v", err)
	}
	longStr := strings.Repeat("B", 300)
	if err := CheckTsqlNumericCoercion(longStr); err == nil || !strings.Contains(err.Error(), "Msg 245") {
		t.Fatalf("expected Msg 245 for >256 byte string, got %v", err)
	}
	str8000 := strings.Repeat("A", 8000)
	if err := CheckTsqlNumericCoercion(str8000); err == nil || !strings.Contains(err.Error(), "Msg 245") {
		t.Fatalf("expected Msg 245 for 8000 byte string, got %v", err)
	}
	str8001 := strings.Repeat("A", 8001)
	if err := CheckTsqlNumericCoercion(str8001); err == nil || !strings.Contains(err.Error(), "Msg 8152") {
		t.Fatalf("expected Msg 8152 for 8001 byte string, got %v", err)
	}
	str8200 := storage.StringValue(strings.Repeat("A", 8200))
	if err := CheckTsqlNumericCoercion(str8200); err == nil || !strings.Contains(err.Error(), "Msg 8152") {
		t.Fatalf("expected Msg 8152 for 8200 byte storage.Value string, got %v", err)
	}
}

func TestParseSQLInterval_And_LiteralDefault(t *testing.T) {
	if _, ok := ParseSQLInterval(""); ok {
		t.Fatal("expected empty interval to fail")
	}
	iv, ok := ParseSQLInterval("1 year 2 months 3 days 04:05:06")
	if !ok || iv.Months != 14 || iv.Days != 3 || iv.Duration == 0 || iv.String() == "" {
		t.Fatalf("unexpected interval: %+v, ok=%v", iv, ok)
	}
	if ivNeg, ok := ParseSQLInterval("-2 hours"); !ok || ivNeg.Duration != -2*time.Hour {
		t.Fatalf("unexpected negative interval: %+v, ok=%v", ivNeg, ok)
	}

	if v := ParseLiteralDefault("42", storage.TypeInt); v.IsNull || v.IVal != 42 {
		t.Fatalf("expected 42, got %+v", v)
	}
	if v := ParseLiteralDefault("NULL", storage.TypeInt); !v.IsNull {
		t.Fatalf("expected null, got %+v", v)
	}
	if v := ParseLiteralDefault("1 + 2", storage.TypeInt); v.IsNull || v.IVal != 3 {
		t.Fatalf("expected 3 from expr default, got %+v", v)
	}
}

func TestEvalAtTimeZone(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	if res, err := evalAtTimeZone(now, "UTC"); err != nil || res == nil {
		t.Fatalf("evalAtTimeZone time.Time: %v", err)
	}
	dtVal := storage.Value{Type: storage.TypeDateTime, IVal: now.Unix()}
	if res, err := evalAtTimeZone(dtVal, "Korea Standard Time"); err != nil || res == nil {
		t.Fatalf("evalAtTimeZone DateTime: %v", err)
	}
	if res, err := evalAtTimeZone(storage.StringValue("2026-06-01 12:00:00"), "Asia/Seoul"); err != nil || res == nil {
		t.Fatalf("evalAtTimeZone storage string: %v", err)
	}
	if res, err := evalAtTimeZone("2026-06-01T12:00:00Z", "America/New_York"); err != nil || res == nil {
		t.Fatalf("evalAtTimeZone RFC3339: %v", err)
	}
	if res, err := evalAtTimeZone("2026-06-01 12:00:00", "Invalid/Zone"); err != nil || res == nil {
		t.Fatalf("evalAtTimeZone fallback: %v", err)
	}
	if res, err := evalAtTimeZone(999, "UTC"); err != nil || res != 999 {
		t.Fatalf("evalAtTimeZone default passthrough: %v, err=%v", res, err)
	}
}

func TestParser_Scripts_Cursors_And_DDL(t *testing.T) {
	scripts := []string{
		"CREATE PROCEDURE p1 AS BEGIN SELECT 1; END",
		"CREATE OR ALTER PROCEDURE p2 AS BEGIN SELECT 2; END",
		"CREATE FUNCTION f1(@x INT) RETURNS INT AS BEGIN RETURN @x; END",
		"CREATE TRIGGER tr1 ON t1 AFTER INSERT AS BEGIN SELECT 1; END",
		"ALTER PROCEDURE p1 AS BEGIN SELECT 3; END",
	}
	for _, s := range scripts {
		if _, err := ParseScript(s); err != nil {
			t.Fatalf("ParseScript(%q): %v", s, err)
		}
	}
	if _, err := ParseScript("CREATE TABLE t1 (id INT)"); err == nil {
		t.Fatal("expected ParseScript error on CREATE TABLE")
	}

	if stmt, err := ParseServerCursorDeclare("DECLARE c1 BINARY SCROLL CURSOR WITH HOLD FOR SELECT 1"); err != nil || !stmt.Binary || !stmt.Scroll || !stmt.WithHold {
		t.Fatalf("ParseServerCursorDeclare: %+v, err=%v", stmt, err)
	}
	if stmt, err := ParseServerCursorFetchOrMove("FETCH NEXT FROM c1"); err != nil || stmt.CursorName != "c1" {
		t.Fatalf("ParseServerCursorFetchOrMove: %+v, err=%v", stmt, err)
	}
	if name, err := ParseServerCursorOpenOrClose("OPEN c1", "OPEN"); err != nil || name != "c1" {
		t.Fatalf("ParseServerCursorOpenOrClose(OPEN): %q, err=%v", name, err)
	}
	if name, err := ParseServerCursorOpenOrClose("CLOSE c1", "CLOSE"); err != nil || name != "c1" {
		t.Fatalf("ParseServerCursorOpenOrClose(CLOSE): %q, err=%v", name, err)
	}

	pReindex := NewParser(NewLexer("REINDEX TABLE dbo.users"))
	if r, err := pReindex.ParseReindex(); err != nil || r.Target == "" {
		t.Fatalf("ParseReindex: %+v, err=%v", r, err)
	}
	pDropTbl := NewParser(NewLexer("DROP TABLE IF EXISTS dbo.users"))
	if d, err := pDropTbl.ParseDropTable(); err != nil || d == nil {
		t.Fatalf("ParseDropTable: %+v, err=%v", d, err)
	}
	pDropView := NewParser(NewLexer("DROP VIEW IF EXISTS dbo.v_users"))
	if d, err := pDropView.ParseDropView(); err != nil || d == nil {
		t.Fatalf("ParseDropView: %+v, err=%v", d, err)
	}

	// Token-based parser & compiler entrypoints + OpCode String
	exprSQL := "1 + 2"
	el := NewLexer(exprSQL)
	var exprToks []Token
	for {
		tok := el.NextToken()
		exprToks = append(exprToks, tok)
		if tok.Type == TokenEOF {
			break
		}
	}
	tp := NewParserFromTokens(exprSQL, exprToks)
	if expr := tp.ParseExpression(precLowest); expr == nil {
		t.Fatal("expected ParseExpression non-nil")
	}

	sql := "SELECT 1 + 2"
	l := NewLexer(sql)
	var toks []Token
	for {
		tok := l.NextToken()
		toks = append(toks, tok)
		if tok.Type == TokenEOF {
			break
		}
	}
	if _, err := CompileStatementFromTokens(sql, toks); err != nil {
		t.Fatalf("CompileStatementFromTokens: %v", err)
	}

	if OpHalt.String() == "" {
		t.Fatal("expected non-empty OpCode.String()")
	}
}

func TestPlanCache_And_CompilerEntrypoints(t *testing.T) {
	pc := NewPlanCache()
	script := "CREATE PROCEDURE usp_cov_test AS BEGIN SELECT 1; END"
	p1, err := pc.GetOrCompile(script)
	if err != nil || p1 == nil {
		t.Fatalf("GetOrCompile: %v", err)
	}
	p2, err := pc.GetOrCompile(script)
	if err != nil || p2 != p1 {
		t.Fatalf("expected cache hit on second GetOrCompile")
	}
	if _, ok := pc.GetByName("usp_cov_test"); !ok {
		t.Fatal("expected GetByName hit")
	}
	if _, ok := pc.GetByName("missing_proc"); ok {
		t.Fatal("expected GetByName miss")
	}
	pc.PutByName("alias_proc", p1)
	if pc.Len() < 2 {
		t.Fatalf("expected Len >= 2, got %d", pc.Len())
	}
	hits, misses := pc.Stats()
	if hits == 0 || misses == 0 {
		t.Fatalf("expected non-zero hits and misses, got hits=%d misses=%d", hits, misses)
	}
	pc.Clear()
	if pc.Len() != 0 {
		t.Fatalf("expected Len == 0 after Clear, got %d", pc.Len())
	}
	if _, err := pc.GetOrCompile("CREATE PROCEDURE broken("); err == nil {
		t.Fatal("expected compile error")
	}

	if prog, err := CompileAnonymousBlock("BEGIN DECLARE @x INT; SET @x = 5; SELECT @x; END"); err != nil || prog == nil {
		t.Fatalf("CompileAnonymousBlock: %v", err)
	}
	if _, err := CompileAnonymousBlock("BEGIN SELECT ( FROM; END"); err == nil {
		t.Fatal("expected CompileAnonymousBlock syntax error")
	}

	stmt, err := NewParser(NewLexer("SELECT 1")).ParseStatement()
	if err != nil {
		t.Fatalf("ParseStatement: %v", err)
	}
	if prog, err := CompileStatements("batch1", []Statement{stmt}); err != nil || prog == nil {
		t.Fatalf("CompileStatements: %v", err)
	} else {
		_ = prog.HasOp(OpHalt)
		_ = prog.ResultColumns()
		_ = prog.AddInstruction(OpHalt, 0, 0, 0, nil)
	}
}

func TestBuiltins_FTS_Date_Sys_And_EvalHelpers(t *testing.T) {
	ftsNames := []string{
		"TO_TSVECTOR", "SETWEIGHT", "TO_TSQUERY", "PLAINTO_TSQUERY",
		"PHRASETO_TSQUERY", "WEBSEARCH_TO_TSQUERY", "TS_RANK", "TS_RANK_CD",
		"TS_HEADLINE", "ARRAY_TO_STRING", "NUMNODE", "UNACCENT", "F_UNACCENT",
	}
	for _, fn := range ftsNames {
		if !isFTSBuiltin(fn) {
			t.Fatalf("expected isFTSBuiltin(%q) == true", fn)
		}
	}
	if isFTSBuiltin("NOT_AN_FTS_FN") {
		t.Fatal("expected false for unknown builtin")
	}

	tsv, err := evalFTSBuiltin("TO_TSVECTOR", []storage.Value{storage.StringValue("quick brown fox")})
	if err != nil || tsv.IsNull {
		t.Fatalf("TO_TSVECTOR: %+v, err=%v", tsv, err)
	}
	if _, err := evalFTSBuiltin("SETWEIGHT", []storage.Value{tsv, storage.StringValue("A")}); err != nil {
		t.Fatalf("SETWEIGHT: %v", err)
	}
	tsq, err := evalFTSBuiltin("TO_TSQUERY", []storage.Value{storage.StringValue("quick & fox")})
	if err != nil || tsq.IsNull {
		t.Fatalf("TO_TSQUERY: %+v, err=%v", tsq, err)
	}
	if _, err := evalFTSBuiltin("PLAINTO_TSQUERY", []storage.Value{storage.StringValue("quick fox")}); err != nil {
		t.Fatalf("PLAINTO_TSQUERY: %v", err)
	}
	if _, err := evalFTSBuiltin("PHRASETO_TSQUERY", []storage.Value{storage.StringValue("quick brown")}); err != nil {
		t.Fatalf("PHRASETO_TSQUERY: %v", err)
	}
	if _, err := evalFTSBuiltin("TS_RANK", []storage.Value{tsv, tsq}); err != nil {
		t.Fatalf("TS_RANK: %v", err)
	}
	if _, err := evalFTSBuiltin("TS_HEADLINE", []storage.Value{storage.StringValue("quick brown fox"), tsq}); err != nil {
		t.Fatalf("TS_HEADLINE: %v", err)
	}
	if _, err := evalFTSBuiltin("UNACCENT", []storage.Value{storage.StringValue("café")}); err != nil {
		t.Fatalf("UNACCENT: %v", err)
	}

	if !IsDatePart("day") || IsDatePart("not_a_part") {
		t.Fatal("unexpected IsDatePart result")
	}
	now := time.Date(2026, 6, 1, 12, 34, 56, 0, time.UTC)
	_ = bucketTimeBySeconds(now, time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), 60, 0)

	_ = NextRowVersion()
	_ = AdvanceDBTS()
	if u := GenerateUUIDv4(); len(u) != 36 {
		t.Fatalf("expected 36-char UUIDv4, got %q", u)
	}
	_ = pgTypeOfValue(storage.IntValue(1))
	_ = parseStorageInt64(storage.IntValue(42))
	_ = formatPgTypeOID(storage.IntValue(23), storage.IntValue(-1))

	if v, err := EvalUpdateRowExpr(&LiteralExpr{Val: storage.IntValue(99)}, nil, nil); err != nil || v == nil {
		t.Fatalf("EvalUpdateRowExpr: %v, err=%v", v, err)
	}
	if ExprHasSubquery(&LiteralExpr{Val: storage.IntValue(1)}) {
		t.Fatal("expected LiteralExpr not to have subquery")
	}
	if subExpr := ParseExprLowest("(SELECT 1)"); subExpr != nil {
		_ = ExprHasSubquery(subExpr)
	}
}

func TestProc_ParserStatements_Cursors_Merge_Returning_And_SysBuiltins(t *testing.T) {
	// Cursor, Truncate, Merge inside stored procedure -> exercises parser_stmt.go & compiler.go
	procSQL := `
CREATE PROCEDURE usp_stmt_cov AS
BEGIN
	DECLARE @x INT;
	TRUNCATE TABLE t_tmp;
	MERGE INTO t1 USING t2 ON t1.id = t2.id WHEN MATCHED THEN DELETE;
	DECLARE c1 CURSOR FOR SELECT id FROM t1;
	OPEN c1;
	FETCH NEXT FROM c1 INTO @x;
	CLOSE c1;
	DEALLOCATE c1;
END`
	if _, err := Compile(procSQL); err != nil {
		t.Fatalf("Compile(usp_stmt_cov): %v", err)
	}

	// DML with OUTPUT / RETURNING
	for _, sql := range []string{
		"INSERT INTO t1 (id) OUTPUT INSERTED.id VALUES (1);",
		"INSERT INTO t1 (id) VALUES (1) RETURNING id;",
		"DELETE FROM t1 OUTPUT DELETED.id WHERE id = 1;",
	} {
		if _, err := CompileStatement(sql); err != nil {
			t.Fatalf("CompileStatement(%q): %v", sql, err)
		}
	}

	// evalSysBuiltinWithErr across system builtins
	for _, tc := range []struct {
		name string
		args []storage.Value
	}{
		{"PG_TRY_ADVISORY_LOCK", []storage.Value{storage.IntValue(1)}},
		{"XACT_STATE", nil},
		{"ISNULL", []storage.Value{storage.NullValue(storage.TypeInt), storage.IntValue(7)}},
		{"ISNULL", []storage.Value{storage.IntValue(3), storage.IntValue(7)}},
		{"COALESCE", []storage.Value{storage.NullValue(storage.TypeInt), storage.IntValue(9)}},
		{"NULLIF", []storage.Value{storage.IntValue(5), storage.IntValue(5)}},
		{"NULLIF", []storage.Value{storage.IntValue(5), storage.IntValue(6)}},
		{"DATALENGTH", []storage.Value{storage.StringValue("hello")}},
		{"NEWID", nil},
	} {
		if _, err := evalSysBuiltinWithErr(tc.name, tc.args); err != nil {
			t.Fatalf("evalSysBuiltinWithErr(%s): %v", tc.name, err)
		}
	}
}
