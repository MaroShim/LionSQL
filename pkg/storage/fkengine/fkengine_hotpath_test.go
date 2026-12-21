package fkengine

import (
	"errors"
	"testing"

	"lionsql/pkg/storage"
)

type mockFKTx struct {
	schemas       map[string]*storage.TableSchema
	hasPK         bool
	hasUnique     bool
	uniqueErr     error
	scanFound     bool
	childPKs      []storage.Value
	cascadeDelCnt int
	cascadeUpdCnt int
	lastPatch     storage.Record
}

func (m *mockFKTx) GetSchema(tbl string) (*storage.TableSchema, error) {
	if s, ok := m.schemas[tbl]; ok {
		return s, nil
	}
	return nil, storage.ErrTableNotFound
}
func (m *mockFKTx) HasRowByPK(tbl, pk string, forFK bool) (bool, error) { return m.hasPK, nil }
func (m *mockFKTx) SeekUniqueIndex(tbl string, cols []string, vals []storage.Value, forFK bool) (bool, error) {
	return m.hasUnique, m.uniqueErr
}
func (m *mockFKTx) ScanRowsForFK(tbl string, match func(storage.Row) bool, forFK bool) (bool, error) {
	return m.scanFound, nil
}
func (m *mockFKTx) FindChildPKs(tbl string, fk storage.ForeignKeySchema, vals []storage.Value) ([]storage.Value, error) {
	return m.childPKs, nil
}
func (m *mockFKTx) CascadeDelete(tbl string, pk storage.Value, depth int) error {
	m.cascadeDelCnt++
	return nil
}
func (m *mockFKTx) CascadeUpdate(tbl string, pk storage.Value, patch storage.Record, depth int) error {
	m.cascadeUpdCnt++
	m.lastPatch = patch
	return nil
}

func TestFKEngine_RowMatchesFK_And_ParentRecordExists(t *testing.T) {
	parentSch := &storage.TableSchema{
		Name: "parent",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "code", Type: storage.TypeVarChar},
		},
	}

	if RowMatchesFK(nil, storage.Row{}, nil, nil) {
		t.Fatalf("nil schema must return false")
	}
	if RowMatchesFK(parentSch, storage.Row{Values: []storage.Value{storage.IntValue(1), storage.NullValue(storage.TypeVarChar)}}, []string{"code"}, []storage.Value{storage.StringValue("a")}) {
		t.Fatalf("NULL row value must return false")
	}
	if !RowMatchesFK(parentSch, storage.Row{Values: []storage.Value{storage.IntValue(1), storage.StringValue("A")}}, []string{"code"}, []storage.Value{storage.StringValue("a")}) {
		t.Fatalf("case-insensitive varchar should match in RowMatchesFK")
	}
	if RecordMatchesFK(storage.Record{"code": storage.StringValue("x")}, []string{"code", "id"}, []storage.Value{storage.StringValue("x")}) {
		t.Fatalf("len mismatch must return false")
	}

	tx := &mockFKTx{
		schemas: map[string]*storage.TableSchema{"parent": parentSch},
		hasPK:   true,
	}
	fke := New(tx)

	// Missing parent table
	if _, err := fke.ParentRecordExists(storage.ForeignKeySchema{ParentTable: "missing", ChildColumns: []string{"pid"}}, storage.Record{"pid": storage.IntValue(1)}); !errors.Is(err, storage.ErrTableNotFound) {
		t.Fatalf("expected ErrTableNotFound, got %v", err)
	}
	// NULL child FK is allowed
	if ok, err := fke.ParentRecordExists(storage.ForeignKeySchema{ParentTable: "parent", ChildColumns: []string{"pid"}}, storage.Record{}); err != nil || !ok {
		t.Fatalf("NULL child FK = (%v, %v), want (true, nil)", ok, err)
	}
	// PK fast-path
	if ok, err := fke.ParentRecordExists(storage.ForeignKeySchema{ParentTable: "parent", ParentColumns: []string{"id"}, ChildColumns: []string{"pid"}}, storage.Record{"pid": storage.IntValue(1)}); err != nil || !ok {
		t.Fatalf("PK fast-path = (%v, %v), want (true, nil)", ok, err)
	}
	// Unique index fast-path -> fallback scan
	tx.uniqueErr = storage.ErrIndexNotFound
	tx.scanFound = true
	if ok, err := fke.ParentRecordExists(storage.ForeignKeySchema{ParentTable: "parent", ParentColumns: []string{"code"}, ChildColumns: []string{"pcode"}}, storage.Record{"pcode": storage.StringValue("A")}); err != nil || !ok {
		t.Fatalf("fallback scan = (%v, %v), want (true, nil)", ok, err)
	}
}

func TestFKEngine_HandleParentDelete_ActionsAndDepthLimit(t *testing.T) {
	parentSch := &storage.TableSchema{
		Name:    "parent",
		Columns: []storage.Column{{Name: "id", Type: storage.TypeInt, PrimaryKey: true}},
	}
	childSch := &storage.TableSchema{
		Name: "child",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "pid", Type: storage.TypeInt, Default: "0"},
		},
	}
	tx := &mockFKTx{
		schemas:  map[string]*storage.TableSchema{"parent": parentSch, "child": childSch},
		childPKs: []storage.Value{storage.IntValue(10), storage.IntValue(11)},
	}
	fke := New(tx)

	// Depth limit
	err := fke.HandleParentDelete("parent", storage.Record{"id": storage.IntValue(1)}, nil, maxFKCascadeDepth)
	if !errors.Is(err, storage.ErrForeignKeyViolation) {
		t.Fatalf("expected ErrForeignKeyViolation on max depth, got %v", err)
	}

	// CASCADE
	err = fke.HandleParentDelete("parent", storage.Record{"id": storage.IntValue(1)}, []ChildReference{
		{ChildTable: "child", FK: storage.ForeignKeySchema{ChildColumns: []string{"pid"}, OnDelete: storage.ActionCascade}},
	}, 0)
	if err != nil || tx.cascadeDelCnt != 2 {
		t.Fatalf("CASCADE = (err=%v, delCnt=%d), want (nil, 2)", err, tx.cascadeDelCnt)
	}

	// SET NULL
	err = fke.HandleParentDelete("parent", storage.Record{"id": storage.IntValue(1)}, []ChildReference{
		{ChildTable: "child", FK: storage.ForeignKeySchema{ChildColumns: []string{"pid"}, OnDelete: storage.ActionSetNull}},
	}, 0)
	if err != nil || tx.cascadeUpdCnt != 2 || !tx.lastPatch["pid"].IsNull {
		t.Fatalf("SET NULL = (err=%v, updCnt=%d, patch=%+v)", err, tx.cascadeUpdCnt, tx.lastPatch)
	}

	// RESTRICT
	err = fke.HandleParentDelete("parent", storage.Record{"id": storage.IntValue(1)}, []ChildReference{
		{ChildTable: "child", FK: storage.ForeignKeySchema{ChildColumns: []string{"pid"}, OnDelete: storage.ActionRestrict}},
	}, 0)
	if !errors.Is(err, storage.ErrForeignKeyViolation) {
		t.Fatalf("expected ErrForeignKeyViolation on RESTRICT, got %v", err)
	}
}
