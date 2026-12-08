package virtual_test

import (
	"testing"

	"lionsql/pkg/catalog/virtual"
	"lionsql/pkg/storage"
)

func TestVirtual_DjangoGetTableList(t *testing.T) {
	src := &mockSource{
		tables: []*storage.TableSchema{
			{
				Name: "django_migrations",
				Columns: []storage.Column{
					{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
				},
			},
		},
	}

	sql := `SELECT
                c.relname,
                CASE
                    WHEN c.relispartition THEN 'p'
                    WHEN c.relkind IN ('m', 'v') THEN 'v'
                    ELSE 't'
                END,
                obj_description(c.oid, 'pg_class')
            FROM pg_catalog.pg_class c
            LEFT JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
            WHERE c.relkind IN ('f', 'm', 'p', 'r', 'v')
                AND n.nspname NOT IN ('pg_catalog', 'pg_toast')
                AND pg_catalog.pg_table_is_visible(c.oid)`

	res, err := virtual.Execute(src, sql)
	if err != nil || res == nil {
		t.Fatalf("Execute failed: res=%v err=%v", res, err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row for django_migrations, got %d: %+v", len(res.Rows), res.Rows)
	}
	if got := res.Rows[0]["relname"]; got != "django_migrations" {
		t.Fatalf("expected relname=django_migrations, got %v", got)
	}
	if len(res.Columns) != 3 {
		t.Fatalf("expected 3 columns, got %v", res.Columns)
	}
	if got := res.Rows[0][res.Columns[1]]; got != "t" {
		t.Fatalf("expected table type 't', got %v (row=%+v)", got, res.Rows[0])
	}
}

func TestVirtual_DjangoGetConstraintsIndexes(t *testing.T) {
	src := &mockSource{
		tables: []*storage.TableSchema{
			{
				Name: "cycle_issue",
				Columns: []storage.Column{
					{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
					{Name: "issue_id", Type: storage.TypeInt},
				},
				Indexes: []storage.IndexSchema{
					{Name: "idx_cycle_issue_id", Columns: []string{"issue_id"}, Unique: false},
				},
			},
		},
	}

	sql := `SELECT
                indexname,
                array_agg(attname ORDER BY arridx),
                indisunique,
                indisprimary,
                array_agg(ordering ORDER BY arridx),
                amname,
                exprdef,
                s2.attoptions
            FROM (
                SELECT
                    c2.relname as indexname, idx.*, attr.attname, am.amname,
                    CASE
                        WHEN idx.indexprs IS NOT NULL THEN
                            pg_get_indexdef(idx.indexrelid)
                    END AS exprdef,
                    CASE am.amname
                        WHEN 'btree' THEN
                            CASE (option & 1)
                                WHEN 1 THEN 'DESC' ELSE 'ASC'
                            END
                    END as ordering,
                    c2.reloptions as attoptions
                FROM (
                    SELECT *
                    FROM
                        pg_index i,
                        unnest(i.indkey, i.indoption)
                            WITH ORDINALITY koi(key, option, arridx)
                ) idx
                LEFT JOIN pg_class c ON idx.indrelid = c.oid
                LEFT JOIN pg_class c2 ON idx.indexrelid = c2.oid
                LEFT JOIN pg_am am ON c2.relam = am.oid
                LEFT JOIN
                    pg_attribute attr ON attr.attrelid = c.oid AND attr.attnum = idx.key
                WHERE c.relname = 'cycle_issue' AND pg_catalog.pg_table_is_visible(c.oid)
            ) s2
            GROUP BY indexname, indisunique, indisprimary, amname, exprdef, attoptions;`

	res, err := virtual.Execute(src, sql)
	if err != nil || res == nil {
		t.Fatalf("Execute failed: res=%v err=%v", res, err)
	}
	if len(res.Columns) != 8 {
		t.Fatalf("expected 8 columns, got %d: %v", len(res.Columns), res.Columns)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 index rows (PK + secondary), got %d: %+v", len(res.Rows), res.Rows)
	}
}
