package virtual

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
)

type countingSource struct {
	tables    map[string]*storage.TableSchema
	listCalls int
	getCalls  int
}

func (s *countingSource) ListTables() ([]*storage.TableSchema, error) {
	s.listCalls++
	out := make([]*storage.TableSchema, 0, len(s.tables))
	for _, t := range s.tables {
		out = append(out, t)
	}
	return out, nil
}

func (s *countingSource) GetTable(name string) (*storage.TableSchema, error) {
	s.getCalls++
	if t, ok := s.tables[name]; ok {
		return t, nil
	}
	return nil, storage.ErrTableNotFound
}

func (s *countingSource) ListProcedures() []*catalog.Procedure       { return nil }
func (s *countingSource) ListFunctions() []*catalog.Function         { return nil }
func (s *countingSource) ListViews() []*catalog.View                 { return nil }
func (s *countingSource) GetView(string) (*catalog.View, error)      { return nil, nil }
func (s *countingSource) ListSequences() []*catalog.SequenceDef      { return nil }
func (s *countingSource) ListSynonyms() []*catalog.SynonymDef        { return nil }
func (s *countingSource) GetSortedTables() []*storage.TableSchema    { t, _ := s.ListTables(); return t }
func (s *countingSource) GetSortedViews() []*catalog.View            { return nil }
func (s *countingSource) GetSortedProcedures() []*catalog.Procedure  { return nil }

func TestPGVirtual_SingleTableGetTableFastPath(t *testing.T) {
	src := &countingSource{
		tables: map[string]*storage.TableSchema{
			"t1": {
				Name: "t1",
				Columns: []storage.Column{
					{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
					{Name: "name", Type: storage.TypeVarChar, Precision: 64},
				},
				Indexes: []storage.IndexSchema{
					{Name: "idx_t1_name", Columns: []string{"name"}},
				},
			},
			"t2": {
				Name: "t2",
				Columns: []storage.Column{
					{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
				},
			},
		},
	}

	queries := []string{
		`SELECT columns.*, "col_attr"."atttypid" FROM "information_schema"."columns" LEFT JOIN "pg_catalog"."pg_attribute" AS "col_attr" ON "col_attr"."attname" = "columns"."column_name" WHERE "table_schema" = 'public' AND "table_name" = 't1'`,
		`SELECT "ns"."nspname" AS "table_schema", "t"."relname" AS "table_name", "cnst"."conname" AS "constraint_name", pg_get_constraintdef("cnst"."oid") AS "expression", CASE "cnst"."contype" WHEN 'p' THEN 'PRIMARY' END AS "constraint_type", "a"."attname" AS "column_name" FROM "pg_constraint" "cnst" INNER JOIN "pg_class" "t" ON "t"."oid" = "cnst"."conrelid" INNER JOIN "pg_namespace" "ns" ON "ns"."oid" = "cnst"."connamespace" LEFT JOIN "pg_attribute" "a" ON "a"."attrelid" = "cnst"."conrelid" WHERE "ns"."nspname" = 'public' AND "t"."relname" = 't1'`,
		`SELECT "ns"."nspname" AS "table_schema", "t"."relname" AS "table_name", "i"."relname" AS "index_name" FROM "pg_index" "idx" INNER JOIN "pg_class" "t" ON "t"."oid" = "idx"."indrelid" INNER JOIN "pg_class" "i" ON "i"."oid" = "idx"."indexrelid" INNER JOIN "pg_namespace" "ns" ON "ns"."oid" = "t"."relnamespace" WHERE "ns"."nspname" = 'public' AND "t"."relname" = 't1'`,
	}

	for _, q := range queries {
		src.listCalls = 0
		src.getCalls = 0
		res, err := Execute(src, q)
		if err != nil || res == nil || len(res.Rows) == 0 {
			t.Fatalf("Execute(%s) failed: err=%v res=%+v", q, err, res)
		}
		if src.listCalls != 0 {
			t.Errorf("expected 0 ListTables() calls for filtered query %s, got %d", q, src.listCalls)
		}
		if src.getCalls == 0 {
			t.Errorf("expected >=1 GetTable() calls for filtered query %s, got 0", q)
		}
	}
}
