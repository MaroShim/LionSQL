package virtual

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
)

func TestVirtual_GenerateSysCatalogRows_AllViews(t *testing.T) {
	src := &infoMockSource{
		tables: []*storage.TableSchema{
			{
				Name: "users",
				Columns: []storage.Column{
					{Name: "id", Type: storage.TypeInt, PrimaryKey: true, Identity: true},
					{Name: "name", Type: storage.TypeVarChar, RawType: "VARCHAR(50)"},
					{Name: "flag", Type: storage.TypeBool},
					{Name: "amt", Type: storage.TypeDecimal, Precision: 10, Scale: 2},
					{Name: "created_at", Type: storage.TypeDateTime},
				},
				Indexes: []storage.IndexSchema{
					{Name: "idx_users_name", Columns: []string{"name"}, Unique: true},
				},
			},
			{
				Name: "orders",
				Columns: []storage.Column{
					{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
					{Name: "user_id", Type: storage.TypeInt},
				},
				ForeignKeys: []storage.ForeignKeySchema{
					{Name: "fk_orders_user", ChildColumns: []string{"user_id"}, ParentTable: "users", ParentColumns: []string{"id"}, OnDelete: storage.ActionCascade},
				},
			},
		},
		procedures: []*catalog.Procedure{
			{Name: "sp_test", Params: []catalog.ParamDef{{Name: "@x", Type: storage.TypeInt}}},
		},
		functions: []*catalog.Function{
			{Name: "fn_test", ReturnType: storage.TypeInt, Params: []catalog.ParamDef{{Name: "@a", Type: storage.TypeInt}}},
		},
		views: []*catalog.View{
			{Name: "v_users", Query: "SELECT id, name FROM users"},
		},
		sequences: []*catalog.SequenceDef{
			{Name: "seq_u", StartWith: 1, Increment: 1},
		},
	}

	sysViews := []string{
		"sys.tables",
		"sys.columns",
		"sys.indexes",
		"sys.databases",
		"sys.resource_governor_configuration",
		"sys.procedures",
		"sys.parameters",
		"sys.table_stats",
		"sys.column_stats",
		"sys.schemas",
		"sys.objects",
		"sys.views",
		"sys.types",
		"sys.partitions",
		"sys.computed_columns",
		"sys.triggers",
		"sys.server_triggers",
		"sys.server_assembly_modules",
		"sys.database_service_objectives",
		"sys.database_scoped_configurations",
		"sys.foreign_keys",
		"sys.foreign_key_columns",
		"sys.configurations",
		"sys.syslanguages",
		"sys.dm_exec_sessions",
		"sys.dm_exec_connections",
		"sys.database_principals",
		"sys.server_principals",
		"sys.dm_os_sys_info",
		"sys.dm_os_host_info",
		"sys.endpoints",
		"sys.data_spaces",
		"sys.extended_properties",
		"sys.synonyms",
		"sys.sql_modules",
		"sys.syscomments",
		"sys.database_files",
		"syspolicy_configuration",
		"syspolicy_policies",
		"syspolicy_conditions",
		"syspolicy_facets",
		"syspolicy_policy_categories",
		"syspolicy_target_sets",
		"syspolicy_target_set_levels",
		"syspolicy_policy_execution_history",
		"syspolicy_policy_execution_history_details",
		"syscategories",
		"sysalerts",
		"sysoperators",
		"sys.master_files",
		"backupset",
		"backupmediafamily",
		"backupfile",
	}

	for _, name := range sysViews {
		cols, rows, handled, err := GenerateSysCatalogRows(src, name, "master")
		if err != nil || !handled || len(cols) == 0 {
			t.Fatalf("%s returned handled=%v err=%v cols=%d", name, handled, err, len(cols))
		}
		switch name {
		case "sys.tables", "sys.columns", "sys.indexes", "sys.databases",
			"sys.procedures", "sys.parameters", "sys.schemas", "sys.objects",
			"sys.views", "sys.types", "sys.foreign_keys",
			"sys.dm_os_host_info", "sys.dm_os_sys_info":
			if len(rows) == 0 {
				t.Fatalf("%s returned 0 rows", name)
			}
		}
	}

	// PG & MSSQL helper views
	if pgFKActionCode(storage.ActionCascade) != "c" || pgFKActionCode(storage.ActionSetNull) != "n" {
		t.Fatalf("pgFKActionCode mismatch")
	}
	if pgFKActionName(storage.ActionCascade) != "CASCADE" || pgFKActionName(storage.ActionRestrict) != "RESTRICT" {
		t.Fatalf("pgFKActionName mismatch")
	}
	if res, err := execPgTriggerSelect(src, "SELECT * FROM pg_trigger"); err != nil || len(res.Columns) == 0 {
		t.Fatalf("execPgTriggerSelect failed: %v", err)
	}
	if res, err := execPgConstraintColumnIntrospectionSelect(src, "SELECT * FROM pg_constraint"); err != nil || len(res.Rows) == 0 {
		t.Fatalf("execPgConstraintColumnIntrospectionSelect failed: %v", err)
	}
	if res, err := execSysCheckConstraintsMSSQL(src, "SELECT * FROM sys.check_constraints"); err != nil || len(res.Columns) == 0 {
		t.Fatalf("execSysCheckConstraintsMSSQL failed: %v", err)
	}
	if res, err := execSysDefaultConstraintsMSSQL(src, "SELECT * FROM sys.default_constraints"); err != nil || len(res.Columns) == 0 {
		t.Fatalf("execSysDefaultConstraintsMSSQL failed: %v", err)
	}
}
