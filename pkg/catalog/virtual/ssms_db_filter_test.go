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
