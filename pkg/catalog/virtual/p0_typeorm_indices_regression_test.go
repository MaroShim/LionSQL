package virtual_test

import (
	"testing"

	"lionsql/pkg/catalog/virtual"
	"lionsql/pkg/storage"
)

func TestTypeORM_IndicesSQL_RoutesToExecPgIndexSelect(t *testing.T) {
	src := &mockSource{
		tables: []*storage.TableSchema{
			{
				Name: "shared_credentials",
				Columns: []storage.Column{
					{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
					{Name: "credId", Type: storage.TypeVarChar},
				},
				Indexes: []storage.IndexSchema{
					{Name: "IDX_shared_cred_id", Columns: []string{"credId"}, Unique: false},
				},
			},
		},
	}

	sql := `SELECT "ns"."nspname" AS "table_schema", "t"."relname" AS "table_name", "i"."relname" AS "constraint_name", "a"."attname" AS "column_name", CASE "ix"."indisunique" WHEN 't' THEN 'TRUE' ELSE'FALSE' END AS "is_unique", pg_get_expr("ix"."indpred", "ix"."indrelid") AS "condition", "types"."typname" AS "type_name", "am"."amname" AS "index_type" FROM "pg_class" "t" INNER JOIN "pg_index" "ix" ON "ix"."indrelid" = "t"."oid" INNER JOIN "pg_attribute" "a" ON "a"."attrelid" = "t"."oid" AND "a"."attnum" = ANY ("ix"."indkey") INNER JOIN "pg_namespace" "ns" ON "ns"."oid" = "t"."relnamespace" INNER JOIN "pg_class" "i" ON "i"."oid" = "ix"."indexrelid" INNER JOIN "pg_type" "types" ON "types"."oid" = "a"."atttypid" INNER JOIN "pg_am" "am" ON "i"."relam" = "am"."oid" LEFT JOIN "pg_constraint" "cnst" ON "cnst"."conname" = "i"."relname" WHERE "t"."relkind" IN ('r', 'p') AND ("ns"."nspname" = 'public' AND "t"."relname" = 'shared_credentials')`

	if !virtual.IsVirtualCatalogJoinQuery(sql) {
		t.Fatalf("expected IsVirtualCatalogJoinQuery to return true")
	}
	res, err := virtual.Execute(src, sql)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 index row, got %d: %+v", len(res.Rows), res.Rows)
	}
	row := res.Rows[0]
	if row["constraint_name"] != "IDX_shared_cred_id" || row["index_type"] != "btree" {
		t.Fatalf("expected constraint_name=IDX_shared_cred_id and index_type=btree, got %+v", row)
	}
}
