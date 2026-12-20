package proc

import (
	"strings"
	"testing"

	"lionsql/pkg/storage"
)

func TestFormatNumericBounds(t *testing.T) {
	badFormats := []string{"D999999999", "D-999999999", "N999999999", "C999999999", "P999999999", strings.Repeat("0", 2000)}
	for _, f := range badFormats {
		if _, err := EvalBuiltinWithErr("FORMAT", []storage.Value{storage.IntValue(1), storage.StringValue(f)}); err == nil {
			t.Fatalf("expected FORMAT(1, %q) to fail", f)
		}
	}
	if _, err := EvalBuiltinWithErr("TO_CHAR", []storage.Value{storage.IntValue(1), storage.StringValue("C999999999")}); err == nil {
		t.Fatal("expected TO_CHAR(1, 'C999999999') to fail")
	}

	v, err := EvalBuiltinWithErr("FORMAT", []storage.Value{storage.FloatValue(1234.5), storage.StringValue("N2")})
	if err != nil || v.String() != "1,234.50" {
		t.Fatalf("unexpected normal FORMAT result: %v, err=%v", v, err)
	}
	v2, err := EvalBuiltinWithErr("FORMAT", []storage.Value{storage.IntValue(42), storage.StringValue("D5")})
	if err != nil || v2.String() != "00042" {
		t.Fatalf("unexpected normal FORMAT D5 result: %v, err=%v", v2, err)
	}
}

func TestCastFixedWidthBounds(t *testing.T) {
	if _, err := EvalCast(storage.StringValue("a"), storage.TypeVarChar, 1000000000, 0, 0, false, true); err == nil {
		t.Fatal("expected oversized CHAR cast to fail")
	}
	if _, err := EvalCast(storage.BinaryValue([]byte{1}), storage.TypeBinary, 1000000000, 0, 0, false, true); err == nil {
		t.Fatal("expected oversized BINARY cast to fail")
	}

	v, err := EvalCast(storage.StringValue("hi"), storage.TypeVarChar, 5, 0, 0, false, true)
	if err != nil || v.String() != "hi   " {
		t.Fatalf("unexpected normal CHAR(5) cast: %q, err=%v", v.String(), err)
	}
	vb, err := EvalCast(storage.BinaryValue([]byte{1, 2}), storage.TypeBinary, 4, 0, 0, false, true)
	if err != nil || len(vb.Bytes()) != 4 {
		t.Fatalf("unexpected normal BINARY(4) cast: %v, err=%v", vb, err)
	}
}

func TestStringExpansionBounds(t *testing.T) {
	bigHalf := strings.Repeat("a", storage.MaxRowSize/2+1024)
	bigTenK := strings.Repeat("a", 10000)
	bigTenKB := strings.Repeat("b", 10000)

	if _, err := EvalBuiltinWithErr("REPLACE", []storage.Value{storage.StringValue(bigTenK), storage.StringValue("a"), storage.StringValue(bigTenKB)}); err == nil {
		t.Fatal("expected multiplicative REPLACE to fail")
	}
	if _, err := EvalBuiltinWithErr("CONCAT", []storage.Value{storage.StringValue(bigHalf), storage.StringValue(bigHalf)}); err == nil {
		t.Fatal("expected oversized CONCAT to fail")
	}
	if _, err := EvalBuiltinWithErr("CONCAT_WS", []storage.Value{storage.StringValue(bigHalf), storage.StringValue("x"), storage.StringValue(bigHalf)}); err == nil {
		t.Fatal("expected oversized CONCAT_WS to fail")
	}
	if _, err := EvalBuiltinWithErr("QUOTE_LITERAL", []storage.Value{storage.StringValue(strings.Repeat("'", storage.MaxRowSize/2+10))}); err == nil {
		t.Fatal("expected oversized QUOTE_LITERAL to fail")
	}
	if _, err := EvalBuiltinWithErr("STRING_ESCAPE", []storage.Value{storage.StringValue(strings.Repeat(`\`, storage.MaxRowSize/2+10))}); err == nil {
		t.Fatal("expected oversized STRING_ESCAPE to fail")
	}
	if _, err := EvalBuiltinWithErr("ENCODE", []storage.Value{storage.StringValue(bigHalf), storage.StringValue("hex")}); err == nil {
		t.Fatal("expected oversized ENCODE(hex) to fail")
	}
	if _, err := EvalBuiltinWithErr("HEX", []storage.Value{storage.StringValue(bigHalf)}); err == nil {
		t.Fatal("expected oversized HEX to fail")
	}
	if _, err := EvalBuiltinWithErr("FN_VARBINTOHEXSTR", []storage.Value{storage.StringValue(bigHalf)}); err == nil {
		t.Fatal("expected oversized FN_VARBINTOHEXSTR to fail")
	}
}

func TestJSONModifyDepthBounds(t *testing.T) {
	deepPath := "$" + strings.Repeat(".a", 200)
	if _, err := modifyJSONByPath("{}", deepPath, storage.IntValue(1)); err == nil {
		t.Fatal("expected deep JSON_MODIFY path to fail")
	}
	res, err := modifyJSONByPath("{}", "$.a.b", storage.IntValue(42))
	if err != nil || res != `{"a":{"b":42}}` {
		t.Fatalf("unexpected normal modifyJSONByPath result: %q, err=%v", res, err)
	}
}

func TestStuffCharindexSplitAndArrayBounds(t *testing.T) {
	bigHalf := strings.Repeat("a", storage.MaxRowSize/2+1024)
	if _, err := EvalBuiltinWithErr("STUFF", []storage.Value{
		storage.StringValue(bigHalf), storage.IntValue(1), storage.IntValue(1), storage.StringValue(bigHalf),
	}); err == nil {
		t.Fatal("expected oversized STUFF to fail")
	}
	if _, err := EvalBuiltinWithErr("SPLIT_PART", []storage.Value{
		storage.StringValue(strings.Repeat(",", 100001)), storage.StringValue(","), storage.IntValue(1),
	}); err == nil {
		t.Fatal("expected oversized SPLIT_PART to fail")
	}

	pos, err := EvalBuiltinWithErr("CHARINDEX", []storage.Value{storage.StringValue("abc"), storage.StringValue("xxABCyy")})
	if err != nil || pos.IVal != 3 {
		t.Fatalf("expected CHARINDEX('abc', 'xxABCyy') == 3, got %v, err=%v", pos, err)
	}

	bigElems := make([]string, 100050)
	for i := range bigElems {
		bigElems[i] = "x"
	}
	if got := extractArrayElements(bigElems); len(got) != 100000 {
		t.Fatalf("expected extractArrayElements cap at 100000, got %d", len(got))
	}
}

func TestSubqueryHashSetRegistryBounded(t *testing.T) {
	first := RegisterSubqueryHashSet(NewSubqueryHashSet(1))
	var last string
	for i := 0; i < 1100; i++ {
		last = RegisterSubqueryHashSet(NewSubqueryHashSet(1))
	}
	if _, ok := LookupSubqueryHashSet(first); ok {
		t.Fatal("expected oldest subquery hashset token to be evicted")
	}
	if _, ok := LookupSubqueryHashSet(last); !ok {
		t.Fatal("expected newest subquery hashset token to remain registered")
	}
}
