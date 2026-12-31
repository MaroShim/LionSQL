package sqlutil

import "testing"

func FuzzTokenizerAndParams(f *testing.F) {
	seeds := []string{
		"",
		"SELECT a, b AS c FROM t WHERE x = $1 AND y = '$2' -- $3\nORDER BY a DESC",
		"SELECT 'unterminated string ($1",
		"SELECT /* unterminated comment $1",
		"SELECT $$dollar $1 quoted$$, $tag$body$tag$, $10",
		"UPDATE t SET a = '1,2', b = COALESCE(c, 'x') WHERE (d = 1 AND e = 2) OR f IS NULL",
		"(((((nested)))))",
		"a, b, [c,d], \"e,f\", 'g''h'",
		"SELECT \x00\xff\xfe FROM [weird",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, s string) {
		// Guard against pathological fuzz input sizes causing slow tests
		if len(s) > 4096 {
			return
		}
		_ = SplitTopLevel(s, ',')
		_ = SplitTopLevelTokens(s)
		_ = SplitAndConditions(s)
		_ = ParseOrderBy(s)
		_ = HasTopLevelOr(s)
		_ = SplitSetClauses(s)
		_, _, _ = SplitAsAlias(s)
		_, _, _ = SplitProjectionAlias(s)
		_ = StripLeadingComments(s)
		ScanPgParams(s, func(PgParamToken) {})
		_ = TranslatePgParamsToAtParams(s)
		_ = MaxPgParamIndex(s)
	})
}
