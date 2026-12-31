package wire

import (
	"testing"

	"lionsql/pkg/storage"
)

func FuzzParseCopyFieldVal(f *testing.F) {
	seeds := []string{
		"",
		"0",
		"-1",
		"9223372036854775807",
		"-9223372036854775808",
		"9223372036854775808",
		"1e20",
		"-1e20",
		"1e309",
		"NaN",
		"Inf",
		"-Inf",
		"42.0",
		"42.5",
		"true",
		"false",
		"invalid",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	cols := []storage.Column{
		{Name: "i", Type: storage.TypeInt},
		{Name: "r", Type: storage.TypeReal},
		{Name: "f", Type: storage.TypeFloat},
		{Name: "b", Type: storage.TypeBool},
	}

	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 512 {
			return
		}
		for _, col := range cols {
			val, err := parseFieldVal(raw, col)
			if err == nil && col.Type == storage.TypeInt && (val.Type != storage.TypeInt && !val.IsNull) {
				t.Fatalf("expected TypeInt for raw=%q, got %v", raw, val.Type)
			}
		}
	})
}
