package wire

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestPGWire_JSONAndJSONBOIDs(t *testing.T) {
	if got := typeToPgOID(storage.TypeJSON); got != 3802 {
		t.Fatalf("expected typeToPgOID(TypeJSON) = 3802 (jsonb), got %d", got)
	}
	if got := columnToPgOID(storage.Column{Name: "flags", Type: storage.TypeJSON, RawType: "JSONB"}); got != 3802 {
		t.Fatalf("expected columnToPgOID(JSONB) = 3802, got %d", got)
	}
	if got := columnToPgOID(storage.Column{Name: "meta", Type: storage.TypeJSON, RawType: "JSON"}); got != 114 {
		t.Fatalf("expected columnToPgOID(JSON) = 114, got %d", got)
	}
	if got := inferExprPgOID("array_agg(a.attname)", "column_names", nil, nil, 0); got != 1003 {
		t.Fatalf("expected inferExprPgOID(array_agg(a.attname)) = 1003 (_name), got %d", got)
	}
}

func TestPGWire_ResolveColumnOIDs_WildcardWithJoinAliases(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	if err := eng.Open(""); err != nil {
		t.Fatalf("eng.Open: %v", err)
	}
	cat := catalog.New(eng)
	if err := eng.CreateTable(&storage.TableSchema{
		Name: "documents",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeUUID, PrimaryKey: true},
			{Name: "title", Type: storage.TypeVarChar},
			{Name: "createdAt", Type: storage.TypeDateTime},
		},
	}); err != nil {
		t.Fatalf("CreateTable documents: %v", err)
	}
	if err := eng.CreateTable(&storage.TableSchema{
		Name: "users",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeUUID, PrimaryKey: true},
			{Name: "flags", Type: storage.TypeJSON, RawType: "JSONB"},
		},
	}); err != nil {
		t.Fatalf("CreateTable users: %v", err)
	}

	srv := NewServer("127.0.0.1:0", cat, eng)
	query := `SELECT "document".*, "createdBy"."id" AS "createdBy.id", "createdBy"."flags" AS "createdBy.flags" FROM (SELECT "document"."id", "document"."title", "document"."createdAt" FROM "documents" AS "document") AS "document" LEFT OUTER JOIN "users" AS "createdBy" ON "document"."id" = "createdBy"."id"`
	colNames := []string{"id", "title", "createdAt", "createdBy.id", "createdBy.flags"}
	oids := srv.resolveColumnOIDsWithTypes(query, colNames, nil, nil, nil)

	// "createdAt" (index 2) MUST be 1114 (TIMESTAMP), NOT 3802 (JSONB) from rawProjExprs[2] ("createdBy"."flags")!
	if oids[2] != 1114 {
		t.Fatalf("expected oids[2] (createdAt) = 1114, got %d (all=%v)", oids[2], oids)
	}
	if oids[4] != 3802 {
		t.Fatalf("expected oids[4] (createdBy.flags) = 3802, got %d (all=%v)", oids[4], oids)
	}
}
