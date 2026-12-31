package api

import (
	"testing"

	"lionsql/pkg/storage"
)

func FuzzRecordsFilter(f *testing.F) {
	seeds := []string{
		"",
		"status='active' && age >= 18",
		"(a=1 || b=2) && c != 'test'",
		"name ~ 'foo%' && score <= 1e20",
		"unterminated='abc",
		"((((a=1))))",
		"id=9223372036854775808 || id=-9223372036854775808",
		"flag=true && x=null",
		"a=1 OR b=2 AND c~'%'",
		"!",
		"&",
		"|",
		"status!active",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	schema := &storage.TableSchema{
		Name: "fuzz_records",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt},
			{Name: "name", Type: storage.TypeVarChar},
			{Name: "score", Type: storage.TypeFloat},
			{Name: "flag", Type: storage.TypeBool},
		},
	}
	row := map[string]any{
		"id":    int64(42),
		"name":  "foobar",
		"score": float64(1e20),
		"flag":  true,
	}

	f.Fuzz(func(t *testing.T, filterStr string) {
		if len(filterStr) > 1024 {
			return
		}
		expr, err := ParseFilter(filterStr)
		if err == nil && expr != nil {
			_ = expr.Matches(row, schema)
		}
	})
}
