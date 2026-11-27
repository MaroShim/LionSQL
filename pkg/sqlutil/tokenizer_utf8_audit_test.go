package sqlutil

import (
	"testing"
)

func TestTokenizer_ReplaceCorrelatedTokens_UnicodeUTF8(t *testing.T) {
	sqlInput := "SELECT [가격], 이름, [고객].[주문번호] FROM [주문] WHERE [고객].[주문번호] = 10 AND 가격 > 50"
	replacements := map[string]string{
		"고객.주문번호": "123",
		"가격":      "1000",
		"이름":      "'홍길동'",
	}

	res := ReplaceCorrelatedTokens(sqlInput, replacements)
	expected := "SELECT 1000, '홍길동', 123 FROM [주문] WHERE 123 = 10 AND 1000 > 50"
	if res != expected {
		t.Fatalf("ReplaceCorrelatedTokens failed for Unicode UTF-8:\nExpected: %s\nGot:      %s", expected, res)
	}
}

func TestTokenizer_IsCorrelatedSubquery_UnicodeUTF8(t *testing.T) {
	subquerySQL := "SELECT 1 FROM [주문] WHERE 주문.고객번호 = [고객].고객번호"
	outers := []string{"고객"}

	if !IsCorrelatedSubquery(subquerySQL, outers) {
		t.Fatalf("IsCorrelatedSubquery failed: expected true for outer table '고객' in subquery %q", subquerySQL)
	}
}

func TestTokenizer_UnclosedBracketAndQuotes_FailSafe(t *testing.T) {
	// Malformed inputs with unclosed brackets and quotes at EOF
	inputs := []string{
		"SELECT [미완성_컬럼",
		"SELECT \"미완성_따옴표",
		"SELECT `미완성_백틱",
		"SELECT * FROM [테이블]]이중괄호",
	}

	for _, inp := range inputs {
		// Should not panic, loop indefinitely, or crash
		res := ReplaceCorrelatedTokens(inp, map[string]string{"dummy": "1"})
		if len(res) == 0 {
			t.Fatalf("ReplaceCorrelatedTokens returned empty for input %q", inp)
		}
		_ = IsCorrelatedSubquery(inp, []string{"dummy"})
		_ = IsVolatileSubquery(inp)
	}
}
