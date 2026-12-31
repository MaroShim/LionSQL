package proc

import "testing"

func FuzzLexerParserAndFold(f *testing.F) {
	seeds := []string{
		"",
		"SELECT 1 + 2 * 3;",
		"SELECT 9223372036854775807 + 1, -9223372036854775808 / -1;",
		"SELECT 1e20 + 1.0, CAST(1e20 AS FLOAT);",
		"CREATE PROCEDURE p @a INT = 1 AS BEGIN IF @a > 0 SELECT @a; END;",
		"SELECT 'unterminated",
		"SELECT /* unterminated",
		"SELECT ((((((((((1))))))))))",
		"UPDATE t SET x = 'a' WHERE y IN (1, 2, 3) AND z LIKE '%foo%';",
		"SELECT CASE WHEN 1=1 THEN 1e20 ELSE -1e20 END;",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 2048 {
			return
		}
		l := NewLexer(input)
		for i := 0; i < 4096; i++ {
			tok := l.NextToken()
			if tok.Type == TokenEOF {
				break
			}
		}
		_, _ = CompileStatement(input)
		if expr, ok := ParseExpr(input); ok && expr != nil {
			_ = FoldConstants(expr)
		}
	})
}
