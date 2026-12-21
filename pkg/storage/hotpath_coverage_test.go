package storage

import (
	"testing"
	"time"
)

func TestStorage_PartitionKey_And_IndexHelpers(t *testing.T) {
	ts := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		fn   string
		want string
	}{
		{"TOYYYYMM", "202612"},
		{"TOYYYYMMDD", "20261221"},
		{"TOYYYY", "2026"},
	} {
		sch := &TableSchema{
			Name:      "p_tbl",
			Partition: &PartitionDef{Column: "created_at", Func: tc.fn},
			Columns: []Column{
				{Name: "id", Type: TypeInt, PrimaryKey: true, Identity: true},
				{Name: "created_at", Type: TypeDateTime},
			},
		}
		got, err := sch.ComputePartitionKey(Record{"created_at": DateTimeValue(ts)})
		if err != nil || got != tc.want {
			t.Fatalf("ComputePartitionKey(%s) = (%q, %v), want %q", tc.fn, got, err, tc.want)
		}
		gotRow, err := sch.ComputePartitionKeyFromRow(Row{Values: []Value{IntValue(1), DateTimeValue(ts)}})
		if err != nil || gotRow != tc.want {
			t.Fatalf("ComputePartitionKeyFromRow(%s) = (%q, %v), want %q", tc.fn, gotRow, err, tc.want)
		}
		gotNull, err := sch.ComputePartitionKey(Record{})
		if err != nil || gotNull != "null" {
			t.Fatalf("ComputePartitionKey(missing) = (%q, %v), want null", gotNull, err)
		}
	}

	schCol := &TableSchema{
		Name:      "p_col",
		Partition: &PartitionDef{Column: "region", Func: "COLUMN"},
		Columns: []Column{
			{Name: "id", Type: TypeInt, PrimaryKey: true, Identity: true},
			{Name: "dept", Type: TypeVarChar},
			{Name: "yr", Type: TypeInt},
			{Name: "region", Type: TypeVarChar},
			{Name: "payload", Type: TypeJSON},
		},
		Indexes: []IndexSchema{
			{Name: "idx_disabled", Columns: []string{"dept"}, Disabled: true},
			{Name: "idx_partial", Columns: []string{"dept"}, WhereClause: "yr > 2020"},
			{Name: "idx_dept_yr", Columns: []string{"dept", "yr"}},
			{Name: "idx_dept", Columns: []string{"dept"}},
			{Name: "idx_expr", Columns: []string{"payload"}, ExprColumn: "payload", ExprPath: "$.user.id"},
		},
	}
	if got, err := schCol.ComputePartitionKeyFromValue(StringValue("ap-northeast")); err != nil || got != "ap-northeast" {
		t.Fatalf("ComputePartitionKeyFromValue(COLUMN) = (%q, %v)", got, err)
	}
	if len(schCol.PrimaryKeyColumns()) != 1 {
		t.Fatalf("expected 1 PK column")
	}
	if idCol, ok := schCol.IdentityColumn(); !ok || idCol == nil || idCol.Name != "id" {
		t.Fatalf("expected identity column 'id', got (%+v, %v)", idCol, ok)
	}
	if _, _, ok := schCol.FindActiveIndex("idx_disabled"); ok {
		t.Fatalf("disabled index must not be returned by FindActiveIndex")
	}
	if idx, i, ok := schCol.FindActiveIndex("IDX_DEPT_YR"); !ok || idx.Name != "idx_dept_yr" || i != 2 {
		t.Fatalf("FindActiveIndex mismatch: (%+v, %d, %v)", idx, i, ok)
	}
	if idx, ok := schCol.FindIndexByColumn("DEPT"); !ok || idx.Name != "idx_dept_yr" {
		t.Fatalf("FindIndexByColumn mismatch: (%+v, %v)", idx, ok)
	}
	if idx, ok := schCol.FindExpressionIndex("payload", "user.id"); !ok || idx.Name != "idx_expr" {
		t.Fatalf("FindExpressionIndex mismatch: (%+v, %v)", idx, ok)
	}
	best, prefLen := schCol.FindBestCompositeIndex(map[string]bool{"dept": true, "yr": true})
	if best == nil || best.Name != "idx_dept_yr" || prefLen != 2 {
		t.Fatalf("FindBestCompositeIndex = (%+v, %d), want idx_dept_yr, 2", best, prefLen)
	}
	if !NullValue(TypeInt).IsNullValue() || IntValue(1).IsNullValue() {
		t.Fatalf("IsNullValue mismatch")
	}
}

func TestStorage_JSONHelpers_ExtractDeleteContains(t *testing.T) {
	doc := `{"user":{"name":"alice","tags":["go","db"]},"active":true}`

	if v, ok := ExtractJSONPath(doc, "{user,tags,1}", true); !ok || v != "db" {
		t.Fatalf("ExtractJSONPath text = (%q, %v), want (db, true)", v, ok)
	}
	if v, ok := ExtractJSONPath(doc, "{user,name}", false); !ok || v != `"alice"` {
		t.Fatalf("ExtractJSONPath json = (%q, %v), want (\"alice\", true)", v, ok)
	}
	if _, ok := ExtractJSONPath("", "{a}", true); ok {
		t.Fatalf("expected false for empty doc")
	}

	outMap, err := DeleteJSONKey(`{"a":1,"b":2}`, "a")
	if err != nil || outMap != `{"b":2}` {
		t.Fatalf("DeleteJSONKey map = (%q, %v)", outMap, err)
	}
	outArrIdx, err := DeleteJSONKey(`["x","y","z"]`, -1)
	if err != nil || outArrIdx != `["x","y"]` {
		t.Fatalf("DeleteJSONKey array neg idx = (%q, %v)", outArrIdx, err)
	}
	outArrVal, err := DeleteJSONKey(`["x","y","z"]`, "y")
	if err != nil || outArrVal != `["x","z"]` {
		t.Fatalf("DeleteJSONKey array val = (%q, %v)", outArrVal, err)
	}

	if !JSONContains(doc, `{"user":{"name":"alice"}}`) {
		t.Fatalf("expected JSONContains nested object true")
	}
	if !JSONContains(doc, `{"user":{"tags":["db"]}}`) {
		t.Fatalf("expected JSONContains array subset true")
	}
	if JSONContains(doc, `{"user":{"name":"bob"}}`) {
		t.Fatalf("expected JSONContains mismatch false")
	}
}
