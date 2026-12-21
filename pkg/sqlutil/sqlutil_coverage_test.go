package sqlutil

import (
	"testing"
)

func TestSqlutil_ParamsTokenizerAndFTS_Coverage(t *testing.T) {
	// 1. SubstituteParamsSinglePass / SubstituteParamOutsideQuotes / SubstituteIdentsSinglePass
	q := "SELECT * FROM users WHERE name = '@x' AND id = @x AND status = @status_id"
	got := SubstituteParamsSinglePass(q, map[string]string{"@x": "42", "@status_id": "'active'"})
	want := "SELECT * FROM users WHERE name = '@x' AND id = 42 AND status = 'active'"
	if got != want {
		t.Errorf("SubstituteParamsSinglePass = %q, want %q", got, want)
	}

	gotSingle := SubstituteParamOutsideQuotes("SELECT '@a', @a", "@a", "99")
	if gotSingle != "SELECT '@a', 99" {
		t.Errorf("SubstituteParamOutsideQuotes = %q", gotSingle)
	}

	gotIdents := SubstituteIdentsSinglePass("SELECT col_a, 'col_a' FROM t WHERE col_a > 0", map[string]string{"col_a": "col_b"})
	if gotIdents != "SELECT col_b, 'col_a' FROM t WHERE col_b > 0" {
		t.Errorf("SubstituteIdentsSinglePass = %q", gotIdents)
	}

	// 2. UnquoteSQLString & UnescapePostgresStringLiteral & FormatSQLLiteral
	if s := UnquoteSQLString("'it''s ok'"); s != "it's ok" {
		t.Errorf("UnquoteSQLString = %q", s)
	}
	if s := UnescapePostgresStringLiteral(`line1\nline2`); s != "line1\nline2" {
		t.Errorf("UnescapePostgresStringLiteral = %q", s)
	}
	if s := FormatSQLLiteral("o'reilly"); s != "'o''reilly'" {
		t.Errorf("FormatSQLLiteral(string) = %q", s)
	}
	if s := FormatSQLLiteral(nil); s != "NULL" {
		t.Errorf("FormatSQLLiteral(nil) = %q", s)
	}
	if s := FormatSQLLiteral(int64(123)); s != "123" {
		t.Errorf("FormatSQLLiteral(int64) = %q", s)
	}

	// 3. ParameterizeSubquery & ContainsIdentifier
	paramSub := ParameterizeSubquery("SELECT * FROM orders o WHERE o.user_id = u.id AND o.tag = 'u.id'", map[string]any{"u.id": int64(7)})
	if paramSub != "SELECT * FROM orders o WHERE o.user_id = 7 AND o.tag = 'u.id'" {
		t.Errorf("ParameterizeSubquery = %q", paramSub)
	}
	if !ContainsIdentifier("SELECT user_id FROM orders", "user_id") {
		t.Errorf("expected ContainsIdentifier to find user_id")
	}
	if ContainsIdentifier("SELECT 'user_id' FROM orders", "user_id") {
		t.Errorf("expected ContainsIdentifier to ignore quoted string")
	}

	// 4. ExtractRegclassCall & PhraseToTSQuery
	if tbl, ok := ExtractRegclassCall("'public.users'::regclass"); !ok || tbl != "users" {
		t.Errorf("ExtractRegclassCall = %q/%v", tbl, ok)
	}
	if tsq := PhraseToTSQuery("hello world"); tsq == "" {
		t.Errorf("expected non-empty PhraseToTSQuery")
	}
}
