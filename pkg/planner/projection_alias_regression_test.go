package planner

import (
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestDeriveProjectionOutputAlias_QuotedReservedKeyword(t *testing.T) {
	cases := []struct {
		expr string
		want string
	}{
		{expr: "group", want: "group"},
		{expr: "mkv.group", want: "group"},
		{expr: `"order"`, want: "order"},
		{expr: `mkv."select"`, want: "select"},
		{expr: "*", want: "col0"},
	}
	for _, tc := range cases {
		p := proc.Projection{Expr: &proc.ColumnRefExpr{Name: tc.expr}}
		if got := DeriveProjectionOutputAlias(p, 0); got != tc.want {
			t.Errorf("DeriveProjectionOutputAlias(%q) = %q, want %q", tc.expr, got, tc.want)
		}
	}
}

func TestValidateDMLStmt_InsertSelectDerivedReservedKeywordJoin(t *testing.T) {
	sch := &storage.TableSchema{
		Name: "resource_history",
		Columns: []storage.Column{
			{Name: "guid", Type: storage.TypeVarChar},
			{Name: "resource_version", Type: storage.TypeInt},
			{Name: "group", Type: storage.TypeVarChar},
			{Name: "resource", Type: storage.TypeVarChar},
			{Name: "namespace", Type: storage.TypeVarChar},
			{Name: "name", Type: storage.TypeVarChar},
			{Name: "action", Type: storage.TypeInt},
		},
	}
	target := &storage.TableSchema{
		Name: "resource",
		Columns: []storage.Column{
			{Name: "guid", Type: storage.TypeVarChar},
			{Name: "resource_version", Type: storage.TypeInt},
			{Name: "group", Type: storage.TypeVarChar},
			{Name: "resource", Type: storage.TypeVarChar},
			{Name: "namespace", Type: storage.TypeVarChar},
			{Name: "name", Type: storage.TypeVarChar},
		},
	}
	schemas := map[string]*storage.TableSchema{
		"resource_history": sch,
		"resource":         target,
	}

	sql := `INSERT INTO "resource"
SELECT kv."guid", kv."resource_version", kv."group", kv."resource", kv."namespace", kv."name"
FROM "resource_history" AS kv
INNER JOIN (
    SELECT "namespace", "group", "resource", "name", max("resource_version") AS "resource_version"
    FROM "resource_history" AS mkv
    WHERE "namespace" = 'default' AND "group" = 'dashboard.grafana.app' AND "resource" = 'dashboards'
    GROUP BY mkv."namespace", mkv."group", mkv."resource", mkv."name"
) AS maxkv
ON maxkv."resource_version" = kv."resource_version"
AND maxkv."namespace" = kv."namespace"
AND maxkv."group" = kv."group"
AND maxkv."resource" = kv."resource"
AND maxkv."name" = kv."name"
WHERE kv."action" != 3`

	parsed, err := proc.ParseSQL(sql)
	if err != nil {
		t.Fatalf("ParseSQL failed: %v", err)
	}
	if err := ValidateDMLStmt(parsed, schemas); err != nil {
		t.Fatalf("ValidateDMLStmt failed: %v", err)
	}
}
