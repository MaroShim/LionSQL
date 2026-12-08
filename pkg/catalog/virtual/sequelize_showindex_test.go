package virtual_test

import (
	"strings"
	"testing"

	"lionsql/pkg/catalog/virtual"
	"lionsql/pkg/storage"
)

func TestVirtual_SequelizeShowIndex(t *testing.T) {
	src := &mockSource{
		tables: []*storage.TableSchema{
			{
				Name: "SequelizeMeta",
				Columns: []storage.Column{
					{Name: "name", Type: storage.TypeVarChar, PrimaryKey: true},
				},
				Indexes: []storage.IndexSchema{
					{Name: "idx_seq_meta_name", Columns: []string{"name"}, Unique: true},
				},
			},
		},
	}

	sql := `SELECT i.relname AS name, ix.indisprimary AS primary, ix.indisunique AS unique, ix.indkey AS indkey, array_agg(a.attnum) as column_indexes, array_agg(a.attname) AS column_names, pg_get_indexdef(ix.indexrelid) AS definition FROM pg_class t, pg_class i, pg_index ix, pg_attribute a WHERE t.oid = ix.indrelid AND i.oid = ix.indexrelid AND a.attrelid = t.oid AND t.relkind = 'r' and t.relname = 'SequelizeMeta' GROUP BY i.relname, ix.indexrelid, ix.indisprimary, ix.indisunique, ix.indkey ORDER BY i.relname;`

	res, err := virtual.Execute(src, sql)
	if err != nil || res == nil {
		t.Fatalf("Execute failed: res=%v err=%v", res, err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 index rows (PK + secondary), got %d: %+v", len(res.Rows), res.Rows)
	}
	for _, r := range res.Rows {
		def, _ := r["definition"].(string)
		if !strings.Contains(def, "USING btree (") {
			t.Fatalf("expected valid pg_get_indexdef definition, got %q (row=%+v)", def, r)
		}
	}
}
