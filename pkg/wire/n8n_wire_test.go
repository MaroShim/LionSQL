package wire

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"testing"
	"time"

	_ "github.com/lib/pq"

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

func TestN8N_PGWire_LiveExtendedQueries(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	srv := NewServer("127.0.0.1:0", cat, eng)
	if err := srv.Start(); err != nil {
		t.Fatalf("srv.Start failed: %v", err)
	}
	defer srv.Close()

	tcpAddr, ok := srv.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("expected TCPAddr")
	}
	dsn := fmt.Sprintf("postgres://admin@127.0.0.1:%d/lionsql?sslmode=disable", tcpAddr.Port)
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatalf("sql.Open failed: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec(`CREATE TABLE "deployment_key" ("id" varchar(36) PRIMARY KEY, "type" varchar(64) NOT NULL, "value" text NOT NULL, "status" varchar(20) NOT NULL)`); err != nil {
		t.Fatalf("CREATE TABLE deployment_key failed: %v", err)
	}

	var retID string
	err = db.QueryRow(
		`INSERT INTO "public"."deployment_key" AS "DeploymentKey"("id", "type", "value", "status") VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING RETURNING "id"`,
		"dk1", "oauth-server.signing-key", "secret", "active",
	).Scan(&retID)
	if err != nil || retID != "dk1" {
		t.Fatalf("extended INSERT ... AS alias RETURNING failed: id=%q err=%v", retID, err)
	}

	if _, err := db.Exec(`CREATE TABLE "n8n_user" ("id" varchar(36) PRIMARY KEY, "settings" json)`); err != nil {
		t.Fatalf("CREATE TABLE n8n_user failed: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO "n8n_user" ("id", "settings") VALUES ($1, $2)`, "u1", "{}"); err != nil {
		t.Fatalf("INSERT n8n_user failed: %v", err)
	}
	if _, err := db.Exec(`UPDATE "n8n_user" SET "settings" = JSONB_SET(COALESCE("settings"::jsonb, '{}'), '{userActivated}', 'false', true) WHERE "id" = $1`, "u1"); err != nil {
		t.Fatalf("UPDATE JSONB_SET failed: %v", err)
	}
	var rawSettings string
	if err := db.QueryRow(`SELECT "settings" FROM "n8n_user" WHERE "id" = $1`, "u1").Scan(&rawSettings); err != nil {
		t.Fatalf("SELECT settings failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(rawSettings), &parsed); err != nil {
		t.Fatalf("invalid JSON %q: %v", rawSettings, err)
	}
	if b, ok := parsed["userActivated"].(bool); !ok || b {
		t.Fatalf("expected userActivated=false boolean, got %T (%v)", parsed["userActivated"], parsed["userActivated"])
	}

	var nextTS time.Time
	if err := db.QueryRow(`SELECT CURRENT_TIMESTAMP(3) + make_interval(secs => 120)`).Scan(&nextTS); err != nil {
		t.Fatalf("make_interval over PGWire failed: %v", err)
	}
	var futureTS time.Time
	if err := db.QueryRow(`SELECT CURRENT_TIMESTAMP(3) + (18000 || ' milliseconds')::interval`).Scan(&futureTS); err != nil {
		t.Fatalf("::interval over PGWire failed: %v", err)
	}
}
