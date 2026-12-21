package virtual

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
)

type infoMockSource struct {
	tables     []*storage.TableSchema
	procedures []*catalog.Procedure
	functions  []*catalog.Function
	views      []*catalog.View
	sequences  []*catalog.SequenceDef
}

func (m *infoMockSource) ListTables() ([]*storage.TableSchema, error) { return m.tables, nil }
func (m *infoMockSource) GetTable(name string) (*storage.TableSchema, error) {
	for _, t := range m.tables {
		if t.Name == name {
			return t, nil
		}
	}
	return nil, storage.ErrTableNotFound
}
func (m *infoMockSource) ListProcedures() []*catalog.Procedure     { return m.procedures }
func (m *infoMockSource) ListFunctions() []*catalog.Function       { return m.functions }
func (m *infoMockSource) ListViews() []*catalog.View               { return m.views }
func (m *infoMockSource) GetView(name string) (*catalog.View, error) {
	for _, v := range m.views {
		if v.Name == name {
			return v, nil
		}
	}
	return nil, storage.ErrTableNotFound
}
func (m *infoMockSource) ListSequences() []*catalog.SequenceDef   { return m.sequences }
func (m *infoMockSource) ListSynonyms() []*catalog.SynonymDef     { return nil }
func (m *infoMockSource) GetSortedTables() []*storage.TableSchema { return m.tables }
func (m *infoMockSource) GetSortedViews() []*catalog.View         { return m.views }
func (m *infoMockSource) GetSortedProcedures() []*catalog.Procedure { return m.procedures }

func TestVirtual_InformationSchema_AllViews(t *testing.T) {
	src := &infoMockSource{
		tables: []*storage.TableSchema{
			{
				Name: "users",
				Columns: []storage.Column{
					{Name: "id", Type: storage.TypeInt, PrimaryKey: true, Identity: true},
					{Name: "email", Type: storage.TypeVarChar, RawType: "VARCHAR(120)", Nullable: false, Default: "''"},
					{Name: "score", Type: storage.TypeDecimal, Precision: 10, Scale: 2, Nullable: true},
				},
				Indexes: []storage.IndexSchema{
					{Name: "uq_users_email", Columns: []string{"email"}, Unique: true},
				},
			},
			{
				Name: "orders",
				Columns: []storage.Column{
					{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
					{Name: "user_id", Type: storage.TypeInt},
				},
				ForeignKeys: []storage.ForeignKeySchema{
					{Name: "fk_orders_user", ChildColumns: []string{"user_id"}, ParentTable: "users", ParentColumns: []string{"id"}},
				},
			},
		},
		procedures: []*catalog.Procedure{
			{
				Name: "sp_get_user",
				Params: []catalog.ParamDef{
					{Name: "@id", Type: storage.TypeInt},
				},
			},
		},
		functions: []*catalog.Function{
			{
				Name:       "fn_add",
				ReturnType: storage.TypeInt,
				Params: []catalog.ParamDef{
					{Name: "@a", Type: storage.TypeInt},
				},
			},
		},
		views: []*catalog.View{
			{Name: "v_users", Query: "SELECT id, email FROM users"},
		},
		sequences: []*catalog.SequenceDef{
			{Name: "seq_id", StartWith: 1, Increment: 1},
		},
	}

	nonEmptyChecks := []struct {
		name string
		fn   func(Source, string) ([]string, []map[string]any)
	}{
		{"tables", generateInfoSchemaTables},
		{"columns", generateInfoSchemaColumns},
		{"schemata", generateInfoSchemaSchemata},
		{"routines", generateInfoSchemaRoutines},
		{"parameters", generateInfoSchemaParameters},
		{"table_constraints", generateInfoSchemaTableConstraints},
		{"key_column_usage", generateInfoSchemaKeyColumnUsage},
		{"referential_constraints", generateInfoSchemaReferentialConstraints},
		{"constraint_column_usage", generateInfoSchemaConstraintColumnUsage},
		{"views", generateInfoSchemaViews},
		{"sequences", generateInfoSchemaSequences},
	}
	for _, tc := range nonEmptyChecks {
		cols, rows := tc.fn(src, "")
		if len(cols) == 0 || len(rows) == 0 {
			t.Fatalf("information_schema.%s returned cols=%d rows=%d", tc.name, len(cols), len(rows))
		}
	}

	emptyAllowedChecks := []struct {
		name string
		fn   func(Source, string) ([]string, []map[string]any)
	}{
		{"constraint_table_usage", generateInfoSchemaConstraintTableUsage},
		{"check_constraints", generateInfoSchemaCheckConstraints},
		{"role_table_grants", generateInfoSchemaRoleTableGrants},
		{"role_column_grants", generateInfoSchemaRoleColumnGrants},
		{"enabled_roles", generateInfoSchemaEnabledRoles},
		{"applicable_roles", generateInfoSchemaApplicableRoles},
	}
	for _, tc := range emptyAllowedChecks {
		cols, _ := tc.fn(src, "")
		if len(cols) == 0 {
			t.Fatalf("information_schema.%s returned 0 columns", tc.name)
		}
	}

	_, dboRows := generateInfoSchemaTables(src, "table_schema = 'DBO'")
	if len(dboRows) == 0 || dboRows[0]["table_schema"] != "dbo" {
		t.Fatalf("expected dbo schema on DBO filter, got %+v", dboRows)
	}
	resCols, err := execInformationSchemaColumnsWithTables(src, "SELECT * FROM information_schema.columns")
	if err != nil || len(resCols.Rows) == 0 {
		t.Fatalf("execInformationSchemaColumnsWithTables failed: err=%v rows=%d", err, len(resCols.Rows))
	}
}
