package wire

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestN8N_PGWire_JSONSubqueryOIDs(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	srv := NewServer("127.0.0.1:0", cat, eng)

	if _, err := srv.coordinator.ExecuteSQL(`CREATE TABLE "workflow_entity" ("id" varchar(36) PRIMARY KEY, "name" varchar(128), "settings" json)`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}

	query := `SELECT "id", "name", "settings", (SELECT COALESCE(json_agg(json_build_object('id', "id")), '[]'::json) FROM "workflow_entity") AS "workflow_collection_shared" FROM "workflow_entity"`
	colNames := []string{"id", "name", "settings", "workflow_collection_shared"}
	oids := srv.resolveColumnOIDs(query, colNames, nil)
	if len(oids) != 4 {
		t.Fatalf("expected 4 OIDs, got %v", oids)
	}
	if oids[2] != 114 {
		t.Errorf("expected json OID 114 for settings, got %d", oids[2])
	}
	if oids[3] != 114 {
		t.Errorf("expected json OID 114 for workflow_collection_shared, got %d", oids[3])
	}
}
