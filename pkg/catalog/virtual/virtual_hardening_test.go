package virtual_test

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/catalog/virtual"
	"lionsql/pkg/storage"
)

type mockBatch5Source struct {
	tables []*storage.TableSchema
	procs  []*catalog.Procedure
	views  []*catalog.View
}

func (m *mockBatch5Source) ListTables() ([]*storage.TableSchema, error) { return m.tables, nil }
func (m *mockBatch5Source) GetSortedTables() []*storage.TableSchema    { return m.tables }
func (m *mockBatch5Source) GetTableIndex(name string) (int, bool) {
	for i, t := range m.tables {
		if t.Name == name {
			return i, true
		}
	}
	return 0, false
}
func (m *mockBatch5Source) GetTable(name string) (*storage.TableSchema, error) {
	for _, t := range m.tables {
		if t.Name == name {
			return t, nil
		}
	}
	return nil, storage.ErrTableNotFound
}
func (m *mockBatch5Source) ListProcedures() []*catalog.Procedure    { return m.procs }
func (m *mockBatch5Source) GetSortedProcedures() []*catalog.Procedure { return m.procs }
func (m *mockBatch5Source) ListFunctions() []*catalog.Function      { return nil }
func (m *mockBatch5Source) ListViews() []*catalog.View              { return m.views }
func (m *mockBatch5Source) GetSortedViews() []*catalog.View         { return m.views }
func (m *mockBatch5Source) GetView(name string) (*catalog.View, error) {
	return nil, storage.ErrObjectNotFound
}
func (m *mockBatch5Source) ListSequences() []*catalog.SequenceDef { return nil }
func (m *mockBatch5Source) ListSynonyms() []*catalog.SynonymDef   { return nil }

func TestBatch5A_VirtualCatalogRoutingTypeIDsAndOID(t *testing.T) {
	src := &mockBatch5Source{
		tables: []*storage.TableSchema{
			{
				Name: "alpha_tbl",
				Columns: []storage.Column{
					{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
				},
			},
			{
				Name: "beta_tbl",
				Columns: []storage.Column{
					{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
					{Name: "title", Type: storage.TypeVarChar, Nullable: true},
				},
				Indexes: []storage.IndexSchema{
					{Name: "idx_beta_title", Columns: []string{"title"}},
				},
			},
		},
		procs: []*catalog.Procedure{
			{
				Name: "p_a",
				Params: []catalog.ParamDef{
					{Name: "@s", Type: storage.TypeVarChar},
					{Name: "@n", Type: storage.TypeInt},
				},
			},
		},
	}

	// 1. Single-table sys.indexes must NOT be intercepted into pg_class
	sqlIdx := "SELECT name, index_id, type_desc FROM sys.indexes"
	if virtual.IsVirtualCatalogJoinQuery(sqlIdx) {
		t.Fatalf("expected single-table sys.indexes NOT to be intercepted")
	}
	cols, rows, handled, err := virtual.GenerateSysCatalogRows(src, "sys.indexes", "master")
	if err != nil || !handled || len(cols) == 0 || len(rows) == 0 {
		t.Fatalf("GenerateSysCatalogRows(sys.indexes) failed: handled=%v err=%v rows=%d", handled, err, len(rows))
	}

	// 2. PG_ConstraintsColumnIntrospection must not be shadowed by PG_ConstraintsPrimary
	sqlPGCon := "SELECT contype, has_auto_increment FROM pg_constraint"
	if !virtual.IsVirtualCatalogJoinQuery(sqlPGCon) {
		t.Fatalf("expected pg_constraint introspection to be intercepted")
	}
	resCon, err := virtual.Execute(src, sqlPGCon)
	if err != nil {
		t.Fatalf("Execute(%q) failed: %v", sqlPGCon, err)
	}
	hasAutoCol := false
	for _, c := range resCon.Columns {
		if c == "has_auto_increment" {
			hasAutoCol = true
			break
		}
	}
	if !hasAutoCol {
		t.Fatalf("expected has_auto_increment column from PG_ConstraintsColumnIntrospection, got %v", resCon.Columns)
	}

	// 3. sys.columns and sys.parameters SQL Server system_type_id mapping
	_, sysCols, handled, err := virtual.GenerateSysCatalogRows(src, "sys.columns", "master")
	if err != nil || !handled {
		t.Fatalf("sys.columns failed: handled=%v err=%v", handled, err)
	}
	foundTitle := false
	for _, r := range sysCols {
		if r["name"] == "title" {
			foundTitle = true
			if r["system_type_id"] != 167 || r["user_type_id"] != 167 {
				t.Fatalf("expected varchar system_type_id=167, got sys=%v user=%v", r["system_type_id"], r["user_type_id"])
			}
		}
	}
	if !foundTitle {
		t.Fatalf("expected 'title' in sys.columns")
	}

	_, sysParams, handled, err := virtual.GenerateSysCatalogRows(src, "sys.parameters", "master")
	if err != nil || !handled || len(sysParams) != 2 {
		t.Fatalf("sys.parameters failed: handled=%v err=%v len=%d", handled, err, len(sysParams))
	}
	if sysParams[0]["system_type_id"] != int32(167) || sysParams[1]["system_type_id"] != int32(56) {
		t.Fatalf("expected param type IDs (167, 56), got (%v, %v)", sysParams[0]["system_type_id"], sysParams[1]["system_type_id"])
	}

	// 4. Filtered pg_index preserves real tableBaseOID (16385 for beta_tbl, not 16384)
	resIdx, err := virtual.Execute(src, "SELECT oid, index_name FROM pg_index i JOIN pg_class c ON c.oid = i.indrelid WHERE c.relname = 'beta_tbl'")
	if err != nil {
		t.Fatalf("Execute filtered pg_index failed: %v", err)
	}
	if len(resIdx.Rows) == 0 {
		t.Fatalf("expected rows for beta_tbl in pg_index")
	}
	if resIdx.Rows[0]["oid"] != 16385 {
		t.Fatalf("expected preserved OID 16385 for second table beta_tbl, got %#v (cols=%v)", resIdx.Rows[0], resIdx.Columns)
	}
}
