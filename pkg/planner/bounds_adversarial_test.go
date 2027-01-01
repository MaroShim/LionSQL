package planner

import "testing"

func TestParseWhereConditions_QuotedLHSNotTreatedAsLiteral(t *testing.T) {
	eqs, _ := ParseWhereConditions(`"b" = b`)
	if _, ok := eqs["b"]; ok {
		t.Fatalf(`WHERE "b" = b must not treat unquoted RHS column b as literal 'b', got eqs=%v`, eqs)
	}
}
