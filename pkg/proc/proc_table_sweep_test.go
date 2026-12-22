package proc

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestProc_TableDriven_BuiltinAndExprSweep(t *testing.T) {
	row := map[string]any{
		"id":   storage.IntValue(42),
		"f":    storage.FloatValue(12.345),
		"s":    storage.StringValue("  Hello, LionSQL World!  "),
		"js":   storage.StringValue(`{"a":1,"b":{"c":"hello"},"arr":[10,20,30]}`),
		"dt":   storage.StringValue("2026-06-15 14:30:45"),
		"null": storage.NullValue(storage.TypeVarChar),
		"@n":   int64(5),
		"@s":   "abc",
	}

	exprs := []string{
		// String functions
		"LEN(s)", "LENGTH(s)", "TRIM(s)", "LTRIM(s)", "RTRIM(s)",
		"UPPER(s)", "LOWER(s)", "LEFT(TRIM(s), 5)", "RIGHT(TRIM(s), 6)",
		"SUBSTRING(TRIM(s), 1, 5)", "REPLACE(TRIM(s), 'LionSQL', 'SQL')",
		"CHARINDEX('LionSQL', s)", "PATINDEX('%Lion%', s)", "REPLICATE('ab', 3)",
		"REVERSE('abcd')", "SPACE(4)", "STUFF('abcdef', 2, 3, 'XYZ')",
		"CONCAT('a', '-', 'b', 1)", "CONCAT_WS(',', 'a', NULL, 'b')",
		"ASCII('A')", "CHAR(65)", "UNICODE('A')", "NCHAR(65)",
		"QUOTENAME('tbl')", "TRANSLATE('2*[3+4]/{7-2}', '[]{}', '()()')",
		// Math functions
		"ABS(-42)", "CEILING(12.1)", "FLOOR(12.9)", "ROUND(f, 2)",
		"POWER(2, 10)", "SQRT(144)", "SIGN(-5)", "PI()",
		"LOG(10)", "LOG10(100)", "EXP(1)", "SIN(0)", "COS(0)", "TAN(0)",
		"RADIANS(180)", "DEGREES(3.14159)", "SQUARE(9)",
		// Date functions
		"GETDATE()", "GETUTCDATE()", "SYSDATETIME()", "CURRENT_TIMESTAMP",
		"YEAR(dt)", "MONTH(dt)", "DAY(dt)", "DATEPART(hour, dt)",
		"DATENAME(month, dt)", "DATEADD(day, 5, dt)", "DATEDIFF(day, '2026-06-01', dt)",
		"EOMONTH(dt)", "DATEFROMPARTS(2026, 6, 15)",
		// Conversion & conditional
		"CAST(id AS VARCHAR(20))", "CONVERT(VARCHAR(20), f)",
		"TRY_CAST('123' AS INT)", "TRY_CAST('bad' AS INT)",
		"TRY_CONVERT(INT, '456')", "TRY_CONVERT(INT, 'bad')",
		"ISNULL(null, 'fallback')", "COALESCE(null, @s, 'x')",
		"NULLIF(id, 42)", "NULLIF(id, 99)",
		"IIF(id > 10, 'big', 'small')", "CHOOSE(2, 'one', 'two', 'three')",
		"CASE id WHEN 42 THEN 'forty-two' ELSE 'other' END",
		"CASE WHEN id > 100 THEN 'hi' WHEN id > 10 THEN 'mid' ELSE 'lo' END",
		// JSON functions
		"ISJSON(js)", "ISJSON('not json')",
		"JSON_VALUE(js, '$.b.c')", "JSON_QUERY(js, '$.arr')",
		"JSON_MODIFY(js, '$.a', 99)",
		// Bitwise & arithmetic & predicates
		"(id & 15) | 32 ^ 1",
		"id BETWEEN 10 AND 50", "id NOT BETWEEN 1 AND 10",
		"id IN (1, 42, 99)", "id NOT IN (1, 2, 3)",
		"TRIM(s) LIKE 'Hello%'", "TRIM(s) NOT LIKE 'Bye%'",
		"null IS NULL", "id IS NOT NULL",
		"FORMAT(1234.5, 'N2')",
	}

	for _, e := range exprs {
		parsed := ParseExprLowest(e)
		if parsed == nil {
			t.Errorf("ParseExprLowest(%q) returned nil", e)
			continue
		}
		folded := FoldConstants(parsed)
		if _, err := EvalRowExpr(folded, row, nil); err != nil {
			t.Errorf("EvalRowExpr(%q) error: %v", e, err)
		}
	}
}

func TestProc_TableDriven_ParserSweep(t *testing.T) {
	stmts := []string{
		"CREATE TABLE t_sweep (id INT PRIMARY KEY, code VARCHAR(20) NOT NULL DEFAULT 'x', amt DECIMAL(10,2) CHECK (amt >= 0), pid INT REFERENCES t_parent(id));",
		"ALTER TABLE t_sweep ADD note VARCHAR(100) NULL;",
		"ALTER TABLE t_sweep DROP COLUMN note;",
		"CREATE INDEX idx_t_sweep_amt ON t_sweep (amt DESC) INCLUDE (code) WHERE amt > 0;",
		"CREATE UNIQUE INDEX idx_t_sweep_code ON t_sweep (code);",
		"DROP INDEX idx_t_sweep_amt ON t_sweep;",
		"WITH cte AS (SELECT id, amt FROM t_sweep) SELECT id, SUM(amt) OVER (ORDER BY id ROWS BETWEEN 1 PRECEDING AND 1 FOLLOWING) FROM cte;",
		"SELECT a.id FROM t_sweep a CROSS APPLY (SELECT TOP 1 b.id FROM t_sweep b WHERE b.id = a.id) c;",
	}

	for _, sql := range stmts {
		l := NewLexer(sql)
		p := NewParser(l)
		st, err := p.ParseStatement()
		if err != nil || st == nil {
			t.Errorf("ParseStatement(%q) failed: st=%v err=%v", sql, st, err)
		}
	}

	if d, err := NewParser(NewLexer("DROP VIEW IF EXISTS v_sweep;")).ParseDropView(); err != nil || d == nil {
		t.Errorf("ParseDropView failed: %v", err)
	}
}
