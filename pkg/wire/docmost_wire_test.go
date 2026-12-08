package wire

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestDocmost_PGWire_JSONAndBoolOIDs(t *testing.T) {
	// Verify inferExprPgOID returns JSON (114) / JSONB (3802) for scalar subqueries & to_json/json_agg
	cases := []struct {
		expr    string
		wantOID int32
	}{
		{`(select coalesce(json_agg(agg), '[]') from (select "auth_providers"."id" from "auth_providers") as agg)`, 114},
		{`(select to_json(obj) from (select "spaces"."id", "spaces"."name" from "spaces") as obj)`, 114},
		{`to_json(obj)`, 114},
		{`to_jsonb(obj)`, 3802},
		{`jsonb_agg(agg)`, 3802},
		{`coalesce(json_agg(agg), '[]')`, 114},
	}
	for _, tc := range cases {
		if got := inferExprPgOID(tc.expr, "", nil, nil, 0); got != tc.wantOID {
			t.Errorf("inferExprPgOID(%q) = %d, want %d", tc.expr, got, tc.wantOID)
		}
	}

	// Verify resolveColumnOIDs resolves bool columns (is_locked, is_base) to OID 16 and scalar JSON subquery to OID 114
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	srv := NewServer("127.0.0.1:0", cat, eng)
	if _, err := srv.coordinator.ExecuteSQL(`CREATE TABLE "doc_pages" ("id" UUID PRIMARY KEY, "title" VARCHAR(255), "is_locked" BOOLEAN, "is_base" BOOLEAN)`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	query := `select "id", "title", "is_locked", "is_base", (select to_json(obj) from (select "id" from "doc_pages") as obj) as "space" from "doc_pages"`
	colNames := []string{"id", "title", "is_locked", "is_base", "space"}
	oids := srv.resolveColumnOIDs(query, colNames, nil)
	if len(oids) != 5 {
		t.Fatalf("expected 5 OIDs, got %v", oids)
	}
	if oids[0] != 2950 {
		t.Errorf("expected uuid OID 2950 for id, got %d", oids[0])
	}
	if oids[2] != 16 || oids[3] != 16 {
		t.Errorf("expected bool OID 16 for is_locked/is_base, got %d, %d", oids[2], oids[3])
	}
	if oids[4] != 114 {
		t.Errorf("expected json OID 114 for space, got %d", oids[4])
	}
}
