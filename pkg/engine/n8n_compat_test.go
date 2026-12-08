package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestN8N_InsertIntoWithAsAlias(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE "deployment_key" ("id" varchar(36) PRIMARY KEY, "type" varchar(64) NOT NULL, "value" text NOT NULL)`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	res, err := coord.ExecuteSQL(`INSERT INTO "public"."deployment_key" AS "DeploymentKey"("id", "type", "value") VALUES ('k1', 'oauth', 'val1') ON CONFLICT DO NOTHING RETURNING "id"`)
	if err != nil {
		t.Fatalf("INSERT INTO ... AS alias failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["id"] != "k1" {
		t.Fatalf("expected 1 inserted row with id='k1', got %+v", res.Rows)
	}
}

func TestN8N_PartialIndexNotSelectedForOtherPredicates(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE "deployment_key" ("id" varchar(36) PRIMARY KEY, "type" varchar(64) NOT NULL, "algorithm" varchar(20), "status" varchar(20) NOT NULL)`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE UNIQUE INDEX "IDX_dk_data_enc" ON "deployment_key" ("type") WHERE status = 'active' AND type = 'data_encryption'`); err != nil {
		t.Fatalf("CREATE partial INDEX 1 failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE UNIQUE INDEX "IDX_dk_jwe" ON "deployment_key" ("type", "algorithm") WHERE status = 'active' AND type = 'jwe.private-key'`); err != nil {
		t.Fatalf("CREATE partial INDEX 2 failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "deployment_key" ("id", "type", "algorithm", "status") VALUES ('k1', 'oauth-server.signing-key', 'ES256', 'active')`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	res, err := coord.ExecuteSQL(`SELECT "id", "type" FROM "public"."deployment_key" "DeploymentKey" WHERE (("DeploymentKey"."type" = 'oauth-server.signing-key') AND ("DeploymentKey"."algorithm" = 'ES256') AND ("DeploymentKey"."status" = 'active')) LIMIT 1`)
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["id"] != "k1" {
		t.Fatalf("expected 1 row (partial index must not hide non-matching rows), got %+v", res.Rows)
	}
}

func TestN8N_JsonbSetBooleanLiteralAndNestedJsonBuildObject(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE "n8n_user" ("id" varchar(36) PRIMARY KEY, "settings" json)`); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "n8n_user" ("id", "settings") VALUES ('u1', '{}')`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`UPDATE "n8n_user" SET "settings" = JSONB_SET(COALESCE("settings"::jsonb, '{}'), '{userActivated}', 'false', true) WHERE "id" = 'u1'`); err != nil {
		t.Fatalf("UPDATE JSONB_SET failed: %v", err)
	}
	res, err := coord.ExecuteSQL(`SELECT "settings" FROM "n8n_user" WHERE "id" = 'u1'`)
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %+v", res.Rows)
	}
	rawSettings, _ := res.Rows[0]["settings"].(string)
	var parsedSettings map[string]any
	if err := json.Unmarshal([]byte(rawSettings), &parsedSettings); err != nil {
		t.Fatalf("invalid JSON in settings %q: %v", rawSettings, err)
	}
	bVal, ok := parsedSettings["userActivated"].(bool)
	if !ok || bVal {
		t.Fatalf("expected settings.userActivated to be boolean false, got %T (%v) in %s", parsedSettings["userActivated"], parsedSettings["userActivated"], rawSettings)
	}

	nestedRes, err := coord.ExecuteSQL(`SELECT json_build_object('id', 's1', 'project', json_build_object('updatedAt', '2026-12-08', 'id', 'p1')) AS obj`)
	if err != nil {
		t.Fatalf("nested json_build_object failed: %v", err)
	}
	if len(nestedRes.Rows) != 1 {
		t.Fatalf("expected 1 row, got %+v", nestedRes.Rows)
	}
	rawObj, _ := nestedRes.Rows[0]["obj"].(string)
	var parsedObj map[string]any
	if err := json.Unmarshal([]byte(rawObj), &parsedObj); err != nil {
		t.Fatalf("invalid JSON %q: %v", rawObj, err)
	}
	proj, ok := parsedObj["project"].(map[string]any)
	if !ok || proj["id"] != "p1" {
		t.Fatalf("expected nested project object, got %T (%v) in %s", parsedObj["project"], parsedObj["project"], rawObj)
	}
}

func TestN8N_InTxAlterTableAndDMLAndMiscSyntax(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	// In-tx ADD COLUMN / UPDATE / DROP COLUMN
	if _, err := coord.ExecuteSQL(`BEGIN`); err != nil {
		t.Fatalf("BEGIN failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE TABLE "role" ("slug" varchar(64) PRIMARY KEY)`); err != nil {
		t.Fatalf("CREATE TABLE role failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "role" ("slug") VALUES ('global:member')`); err != nil {
		t.Fatalf("INSERT role failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE TABLE "tx_users" ("id" int PRIMARY KEY, "role" varchar(64))`); err != nil {
		t.Fatalf("CREATE TABLE tx_users failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO "tx_users" ("id", "role") VALUES (1, 'unknown')`); err != nil {
		t.Fatalf("INSERT tx_users failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`ALTER TABLE "tx_users" ADD COLUMN "roleSlug" varchar(64)`); err != nil {
		t.Fatalf("ADD COLUMN failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`UPDATE "tx_users" SET "roleSlug" = 'global:member', "role" = 'global:member' WHERE NOT EXISTS (SELECT 1 FROM "role" WHERE "slug" = "role")`); err != nil {
		t.Fatalf("correlated UPDATE WHERE NOT EXISTS failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`COMMIT`); err != nil {
		t.Fatalf("COMMIT failed: %v", err)
	}

	selRes, err := coord.ExecuteSQL(`SELECT COUNT(*) AS count FROM "tx_users"`)
	if err != nil {
		t.Fatalf("SELECT COUNT(*) AS count failed: %v", err)
	}
	if len(selRes.Rows) != 1 || selRes.Rows[0]["count"] == nil {
		t.Fatalf("expected lowercase 'count' alias, got %+v", selRes.Rows)
	}

	// setval with NULL
	if _, err := coord.ExecuteSQL(`CREATE SEQUENCE IF NOT EXISTS "seq_n8n_test"`); err != nil {
		t.Fatalf("CREATE SEQUENCE failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`SELECT setval('seq_n8n_test', NULL)`); err != nil {
		t.Fatalf("setval(..., NULL) failed: %v", err)
	}

	// COALESCE in index expression and PRIMARY KEY USING INDEX
	if _, err := coord.ExecuteSQL(`CREATE TABLE "idx_tbl" ("a" varchar(32) NOT NULL, "b" varchar(32))`); err != nil {
		t.Fatalf("CREATE TABLE idx_tbl failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE UNIQUE INDEX "IDX_pk_tbl" ON "idx_tbl" ("a")`); err != nil {
		t.Fatalf("CREATE UNIQUE INDEX failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`ALTER TABLE "idx_tbl" ADD CONSTRAINT "PK_idx_tbl" PRIMARY KEY USING INDEX "IDX_pk_tbl"`); err != nil {
		t.Fatalf("PRIMARY KEY USING INDEX failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE INDEX "IDX_coalesce_tbl" ON "idx_tbl" ("a", COALESCE("b", ''))`); err != nil {
		t.Fatalf("CREATE INDEX with COALESCE failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`SELECT 1 FROM "idx_tbl" WHERE "a" = 'x'`); err != nil {
		t.Fatalf("SELECT 1 point lookup failed: %v", err)
	}

	// BEFORE TRUNCATE trigger
	if _, err := coord.ExecuteSQL(`CREATE OR REPLACE FUNCTION "prevent_trunc"() RETURNS trigger AS $$ BEGIN RETURN NULL; END; $$ LANGUAGE plpgsql`); err != nil {
		t.Fatalf("CREATE FUNCTION failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE TRIGGER "trg_prevent_trunc" BEFORE TRUNCATE ON "idx_tbl" FOR EACH STATEMENT EXECUTE FUNCTION "prevent_trunc"()`); err != nil {
		if !strings.Contains(err.Error(), "already exists") {
			t.Fatalf("CREATE TRIGGER BEFORE TRUNCATE failed: %v", err)
		}
	}
}
