package storage

import "testing"

func FuzzJSONAndDecimal(f *testing.F) {
	f.Add(`{"a":1,"b":1e20,"c":-1e20,"arr":[1,2,3]}`, "$.b")
	f.Add(`{"a":{"b":{"c":42}}}`, "STRICT $.a.b.c")
	f.Add(`[1, 2, 3]`, "$[999999999]")
	f.Add(`{"x":9223372036854775808}`, "$.x")
	f.Add(`{"unterminated`, "$")
	f.Add(`9223372036854775807.9999`, "$.a")
	f.Add(`-9223372036854775808.0001`, "$.a")
	f.Add(`1e309`, "$.a")
	f.Add(`NaN`, "$.a")

	f.Fuzz(func(t *testing.T, doc, path string) {
		if len(doc) > 2048 || len(path) > 256 {
			return
		}
		_ = IsValidJSON(doc)
		_, _ = JSONValueByPath(doc, path)
		_, _, _ = JSONValueByPathStrict(doc, path)
		_, _ = JSONQueryByPath(doc, path)
		_, _, _ = JSONQueryByPathStrict(doc, path)
		_, _ = ParseDecimal(doc)
	})
}
