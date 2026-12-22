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
	if err := CheckTsqlNumericCoercion(longStr); err == nil || !strings.Contains(err.Error(), "Msg 8152") {
		t.Fatalf("expected Msg 8152 for >256 byte string, got %v", err)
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
