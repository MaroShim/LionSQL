package parser

import "testing"

func FuzzANTLRFallbackParser(f *testing.F) {
	seeds := []string{
		"",
		"SELECT 1;",
		"CREATE PROCEDURE [dbo].[p] @x INT WITH RECOMPILE AS BEGIN SELECT @x; END",
		"SELECT * FROM t WITH (NOLOCK) WHERE id = 1",
		"DECLARE @a INT = 1; IF @a > 0 BEGIN SET @a = @a + 1; END",
		"SELECT 'unterminated",
		"SELECT (((((1",
		"CREATE TABLE [dbo].[t] ([id] INT PRIMARY KEY, [v] NVARCHAR(MAX))",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, script string) {
		if len(script) > 512 {
			return
		}
		_, _ = ParseTSql(script)
	})
}
