package planner

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestBounds_ParseWhereConditions(t *testing.T) {
	where := "age >= 18 AND age <= 65 AND status = 'active' AND score BETWEEN 80 AND 100 AND name = \"Alice\""
	eqs, ranges := ParseWhereConditions(where)

	if eqs["status"] != "active" {
		t.Fatalf("expected status='active', got %q", eqs["status"])
	}
	if eqs["name"] != "Alice" {
		t.Fatalf("expected name='Alice', got %q", eqs["name"])
	}

	ageRange, ok := ranges["age"]
	if !ok || !ageRange.HasMin || !ageRange.HasMax || ageRange.MinVal != "18" || ageRange.MaxVal != "65" {
		t.Fatalf("expected age in [18, 65], got %+v", ageRange)
	}

	scoreRange, ok := ranges["score"]
	if !ok || !scoreRange.HasMin || !scoreRange.HasMax || scoreRange.MinVal != "80" || scoreRange.MaxVal != "100" {
		t.Fatalf("expected score in [80, 100], got %+v", scoreRange)
	}
}

func TestBounds_ParseValueToType(t *testing.T) {
	tests := []struct {
		input    string
		dataType storage.DataType
		check    func(v storage.Value) bool
	}{
		{"12345", storage.TypeInt, func(v storage.Value) bool { return v.Type == storage.TypeInt && v.IVal == 12345 }},
		{"3.1415", storage.TypeFloat, func(v storage.Value) bool { return v.Type == storage.TypeFloat && v.FVal > 3.14 }},
		{"99.95", storage.TypeDecimal, func(v storage.Value) bool { return v.Type == storage.TypeDecimal && v.SVal == "99.95" }},
		{"true", storage.TypeBool, func(v storage.Value) bool { return v.Type == storage.TypeBool && v.BVal }},
		{"2026-10-16T09:00:00Z", storage.TypeDateTime, func(v storage.Value) bool { return v.Type == storage.TypeDateTime && v.TVal.Year() == 2026 }},
		{"2026-10-16", storage.TypeDate, func(v storage.Value) bool { return v.Type == storage.TypeDate && v.IVal > 0 }},
		{"09:30:00", storage.TypeTime, func(v storage.Value) bool { return v.Type == storage.TypeTime && v.IVal > 0 }},
		{"A0EEBC99-9C0B-4EF8-BB6D-6BB9BD380A11", storage.TypeUUID, func(v storage.Value) bool { return v.Type == storage.TypeUUID && len(v.SVal) == 36 }},
		{"hello", storage.TypeVarChar, func(v storage.Value) bool { return v.Type == storage.TypeVarChar && v.SVal == "hello" }},
		{"NULL", storage.TypeInt, func(v storage.Value) bool { return v.IsNull }},
	}

	for _, tt := range tests {
		val := ParseValueToType(tt.input, tt.dataType)
		if !tt.check(val) {
			t.Errorf("ParseValueToType(%q, %v) failed verification, got: %+v", tt.input, tt.dataType, val)
		}
	}
}

func TestBounds_FindIndexAndBounds(t *testing.T) {
	schema := &storage.TableSchema{
		Name: "users",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt},
			{Name: "tenant_id", Type: storage.TypeInt},
			{Name: "created_at", Type: storage.TypeDateTime},
			{Name: "email", Type: storage.TypeVarChar},
			{Name: "profile", Type: storage.TypeJSON},
		},
		Indexes: []storage.IndexSchema{
			{
				Name:    "idx_tenant_created",
				Columns: []string{"tenant_id", "created_at"},
			},
			{
				Name:    "idx_email",
				Columns: []string{"email"},
			},
			{
				Name:       "idx_profile_city",
				Columns:    []string{"profile"},
				ExprColumn: "profile",
				ExprPath:   "$.city",
			},
		},
	}

	// 1. Single-column equality
	idx, low, high, ok := FindIndexAndBounds(schema, "email = 'user@example.com'")
	if !ok || idx.Name != "idx_email" || low == nil || high == nil || low.SVal != "user@example.com" {
		t.Fatalf("expected idx_email match, got ok=%v, idx=%v, low=%v", ok, idx, low)
	}

	// 2. Composite index prefix match
	idx, low, high, ok = FindIndexAndBounds(schema, "tenant_id = 100")
	if !ok || idx.Name != "idx_tenant_created" || low == nil || high == nil {
		t.Fatalf("expected idx_tenant_created match, got ok=%v, idx=%v", ok, idx)
	}

	// 3. Functional expression match
	idx, low, high, ok = FindIndexAndBounds(schema, "profile->>'city' = 'Seoul'")
	if !ok || idx.Name != "idx_profile_city" || low == nil || low.SVal != "Seoul" {
		t.Fatalf("expected idx_profile_city match, got ok=%v, idx=%v, low=%v", ok, idx, low)
	}

	// 4. No matching index
	_, _, _, ok = FindIndexAndBounds(schema, "nonexistent_col = 'val'")
	if ok {
		t.Fatalf("expected ok=false for non-indexed col")
	}
}

func TestBounds_ParseIndexCond(t *testing.T) {
	schema := &storage.TableSchema{
		Name: "orders",
		Columns: []storage.Column{
			{Name: "order_id", Type: storage.TypeInt},
			{Name: "amount", Type: storage.TypeFloat},
			{Name: "doc", Type: storage.TypeJSON},
		},
	}

	// 1. Simple equality
	low, high := ParseIndexCond("(order_id = 500)", schema)
	if low == nil || high == nil || low.IVal != 500 || high.IVal != 500 {
		t.Fatalf("expected order_id = 500, got low=%+v, high=%+v", low, high)
	}

	// 2. Range condition
	low, high = ParseIndexCond("amount >= 10.5 AND amount <= 99.9", schema)
	if low == nil || high == nil || low.FVal != 10.5 || high.FVal != 99.9 {
		t.Fatalf("expected amount in [10.5, 99.9], got low=%+v, high=%+v", low, high)
	}

	// 3. Functional expression
	low, high = ParseIndexCond("doc->>'status' = 'shipped'", schema)
	if low == nil || high == nil || low.SVal != "shipped" {
		t.Fatalf("expected doc->>'status' = 'shipped', got low=%+v", low)
	}
}

func TestHasDisjunction_LexicalBoundaries(t *testing.T) {
	tests := []struct {
		name string
		expr string
		want bool
	}{
		{"Standard space separated OR", "a = 1 OR b = 2", true},
		{"Lowercase or with spaces", "a = 1 or b = 2", true},
		{"Mixed case Or with spaces", "a = 1 Or b = 2", true},
		{"Newline before OR", "a = 1\nOR b = 2", true},
		{"Newline after OR", "a = 1 OR\nb = 2", true},
		{"Newline both sides", "a = 1\nOR\nb = 2", true},
		{"CRLF both sides", "a = 1\r\nOR\r\nb = 2", true},
		{"Tab before OR", "a = 1\tOR b = 2", true},
		{"Tab after OR", "a = 1 OR\tb = 2", true},
		{"Tabs both sides", "a = 1\tOR\tb = 2", true},
		{"Parentheses adjacent to OR", "(a = 1)OR(b = 2)", true},
		{"Left paren adjacent to OR", "a = 1 OR(b = 2)", true},
		{"Right paren adjacent to OR", "(a = 1)OR b = 2", true},
		{"Inside single quotes literal", "status = 'FOO OR BAR'", false},
		{"Inside single quotes with escaped quote", "status = 'DON''T PANIC OR QUIT'", false},
		{"Inside double quoted identifier", `"MY OR COLUMN" = 1`, false},
		{"Inside bracketed identifier", `[MY OR COLUMN] = 1`, false},
		{"Identifier containing or prefix (order)", "orders = 1", false},
		{"Identifier containing or suffix (color)", "color = 'blue'", false},
		{"Identifier containing or middle (short)", "short_id = 'abc'", false},
		{"Identifier containing or middle (error)", "error_count = 0", false},
		{"OR inside line comment", "-- this is OR test\na = 1", false},
		{"OR inside block comment", "/* this is OR test */ a = 1", false},
		{"Real OR after line comment", "-- comment\na = 1 OR b = 2", true},
		{"Real OR with literal containing or", "status = 'ERROR' OR code = 5", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := HasDisjunction(tt.expr)
			if got != tt.want {
				t.Errorf("HasDisjunction(%q) = %v; want %v", tt.expr, got, tt.want)
			}
		})
	}
}

// TestSplitOnAnd_MultilineAndTabs verifies that SplitOnAnd properly recognizes word boundaries
// formed by newlines (\n), carriage returns (\r), tabs (\t), and parens around AND and BETWEEN (AUDIT-FULL-021).
func TestSplitOnAnd_MultilineAndTabs(t *testing.T) {
	where := "col1 = 1\nAND col2 = 2\r\n\tAND score BETWEEN\n\t10 AND 20\nAND col3 = 3"
	parts := SplitOnAnd(where)
	expected := []string{
		"col1 = 1",
		"col2 = 2",
		"score BETWEEN\n\t10 AND 20",
		"col3 = 3",
	}
	if len(parts) != len(expected) {
		t.Fatalf("expected %d parts, got %d: %+v", len(expected), len(parts), parts)
	}
	for i, exp := range expected {
		if parts[i] != exp {
			t.Errorf("part %d: expected %q, got %q", i, exp, parts[i])
		}
	}
}

func TestBounds_FindPKLookupValue(t *testing.T) {
	strSchema := &storage.TableSchema{
		Name: "inventories",
		Columns: []storage.Column{
			{Name: "item_id", Type: storage.TypeVarChar, PrimaryKey: true},
			{Name: "quantity", Type: storage.TypeInt},
			{Name: "reserved_quantity", Type: storage.TypeInt},
		},
	}

	val, ok := FindPKLookupValue(strSchema, "item_id = 'bench_item_088' AND (quantity - reserved_quantity) >= 1")
	if !ok || val.SVal != "bench_item_088" {
		t.Fatalf("expected PK lookup 'bench_item_088', got ok=%v val=%+v", ok, val)
	}

	if _, ok := FindPKLookupValue(strSchema, "item_id = 'a' OR item_id = 'b'"); ok {
		t.Fatalf("expected disjunction OR to disable PK lookup")
	}

	if _, ok := FindPKLookupValue(strSchema, "quantity = 10"); ok {
		t.Fatalf("expected non-PK column to disable PK lookup")
	}

	intSchema := &storage.TableSchema{
		Name: "orders",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "status", Type: storage.TypeVarChar},
		},
	}
	intVal, ok := FindPKLookupValue(intSchema, "id = 42 AND status = 'open'")
	if !ok || intVal.IVal != 42 {
		t.Fatalf("expected INT PK lookup 42, got ok=%v val=%+v", ok, intVal)
	}

	compSchema := &storage.TableSchema{
		Name: "comp",
		Columns: []storage.Column{
			{Name: "k1", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "k2", Type: storage.TypeInt, PrimaryKey: true},
		},
	}
	if _, ok := FindPKLookupValue(compSchema, "k1 = 1"); ok {
		t.Fatalf("expected composite PK to disable single-column PK lookup")
	}
}
