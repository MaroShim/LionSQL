package virtual

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestSSMS_FilterTablesForCurrentDB_ExcludesSystemTemplates(t *testing.T) {
	tables := []*storage.TableSchema{
		{Name: "users"},
		{Name: "orders", Database: "SalesDB"},
	}

	if got := filterTablesForCurrentDB(tables, "master"); len(got) != 1 || got[0].Name != "users" {
		t.Fatalf("master expected [users], got %+v", got)
	}
	if got := filterTablesForCurrentDB(tables, "lionsql"); len(got) != 1 || got[0].Name != "users" {
		t.Fatalf("lionsql expected [users], got %+v", got)
	}
	if got := filterTablesForCurrentDB(tables, "SalesDB"); len(got) != 2 {
		t.Fatalf("SalesDB expected [users, orders], got %+v", got)
	}
	for _, sysDB := range []string{"model", "msdb", "tempdb"} {
		if got := filterTablesForCurrentDB(tables, sysDB); len(got) != 0 {
			t.Fatalf("%s expected 0 user tables, got %+v", sysDB, got)
		}
	}
}

func TestSSMS_SysColumns_IsNullableIsBool(t *testing.T) {
	tables := []*storage.TableSchema{
		{
			Name: "users",
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt, PrimaryKey: true, Nullable: false},
				{Name: "name", Type: storage.TypeVarChar, Nullable: true},
			},
		},
	}
	filtered := filterTablesForCurrentDB(tables, "master")
	if len(filtered) != 1 {
		t.Fatalf("expected 1 table, got %d", len(filtered))
	}
	// Verify sys.columns is_nullable is a native bool (TypeBitN), never "YES"/"NO" string
	src := &stubVirtualSource{tables: tables}
	_, rows, handled, err := GenerateSysCatalogRows(src, "sys.columns", "master")
	if err != nil || !handled || len(rows) != 2 {
		t.Fatalf("GenerateSysCatalogRows(sys.columns): handled=%v len=%d err=%v", handled, len(rows), err)
	}
	for _, r := range rows {
		if _, isBool := r["is_nullable"].(bool); !isBool {
			t.Fatalf("expected sys.columns.is_nullable to be bool, got %T (%v)", r["is_nullable"], r["is_nullable"])
		}
	}
}

type stubVirtualSource struct {
	Source
	tables []*storage.TableSchema
}

func (s *stubVirtualSource) GetSortedTables() []*storage.TableSchema {
	return s.tables
}
