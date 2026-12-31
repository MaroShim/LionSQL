package sqlutil

import "testing"

func FuzzLikeAndSelectClauses(f *testing.F) {
	f.Add("%a%b%c%", "aaabbbccc", "")
	f.Add("[a-z]_[0-9]%", "aX5hello", "")
	f.Add(`a\%b\_c`, "a%b_c", `\`)
	f.Add("%%%%%%%%%%", "aaaaaaaaaaaaaaaaaaaa", "")
	f.Add("[!a-z", "abc", "")
	f.Add("SELECT a, b FROM t WHERE x = 1 GROUP BY a HAVING COUNT(*) > 1 ORDER BY a LIMIT 10", "x", "")
	f.Add("SELECT 'FROM WHERE GROUP BY' FROM (SELECT 1) sub", "y", "")

	f.Fuzz(func(t *testing.T, pattern, str, esc string) {
		if len(pattern) > 256 || len(str) > 256 || len(esc) > 4 {
			return
		}
		_ = MatchLike(pattern, str, true)
		_ = MatchLike(pattern, str, false)
		_ = MatchLikeEscape(pattern, str, esc, true)
		_ = SplitSelectClauses(pattern)
	})
}
