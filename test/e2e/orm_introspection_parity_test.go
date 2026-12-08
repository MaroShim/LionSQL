package e2e_test

import (
	"testing"
)

// TestE2E_ORM_SchemaIntrospectionParity verifies the catalog introspection queries
// issued during startup and SchemaDumper by Rails 8 ActiveRecord, XORM/GORM, and SSMS.
func TestE2E_ORM_SchemaIntrospectionParity(t *testing.T) {
	_, pgPort, _, tdsPort, cleanup := setupDualServer(t)
	defer cleanup()

	pgDB, tdsDB := openConnections(t, pgPort, tdsPort)
	defer pgDB.Close()
	defer tdsDB.Close()

	// Create sample schema with PK, secondary index, and FK via PGWire
	if _, err := pgDB.Exec(`CREATE TABLE projects (id BIGINT PRIMARY KEY, name VARCHAR(100) NOT NULL)`); err != nil {
		t.Fatalf("CREATE TABLE projects failed: %v", err)
	}
	if _, err := pgDB.Exec(`CREATE TABLE issues (id BIGINT PRIMARY KEY, project_id BIGINT NOT NULL, subject VARCHAR(200), CONSTRAINT fk_issues_proj FOREIGN KEY (project_id) REFERENCES projects(id))`); err != nil {
		t.Fatalf("CREATE TABLE issues failed: %v", err)
	}
	if _, err := pgDB.Exec(`CREATE INDEX idx_issues_project ON issues(project_id)`); err != nil {
		t.Fatalf("CREATE INDEX failed: %v", err)
	}

	// 1. Rails 8 ActiveRecord: SHOW max_identifier_length
	var maxIdent string
	if err := pgDB.QueryRow(`SHOW max_identifier_length`).Scan(&maxIdent); err != nil {
		t.Fatalf("SHOW max_identifier_length failed: %v", err)
	}
	if maxIdent != "63" {
		t.Fatalf("expected max_identifier_length '63', got %q", maxIdent)
	}

	// 2. Rails 8 SchemaDumper: format_type(oid, typmod)
	var fmtType string
	if err := pgDB.QueryRow(`SELECT format_type(23, -1)`).Scan(&fmtType); err != nil {
		t.Fatalf("format_type failed: %v", err)
	}
	if fmtType == "" {
		t.Fatalf("expected non-empty format_type output")
	}

	// 3. Rails 8 Primary Key lookup via pg_index + ::regclass (must return 'id', excluding _row_id)
	var pkCol string
	err := pgDB.QueryRow(`
		SELECT a.attname
		FROM pg_index i
		JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY(i.indkey)
		WHERE i.indrelid = 'issues'::regclass AND i.indisprimary
	`).Scan(&pkCol)
	if err != nil {
		t.Fatalf("Rails PK lookup failed: %v", err)
	}
	if pkCol != "id" {
		t.Fatalf("expected PK column 'id', got %q", pkCol)
	}

	// 4. Rails 8 index existence check: SELECT COUNT(*) ... WHERE i.relname = ...
	var idxCnt int
	err = pgDB.QueryRow(`
		SELECT COUNT(*)
		FROM pg_class t, pg_class i, pg_index ix
		WHERE t.oid = ix.indrelid AND i.oid = ix.indexrelid AND t.relname = 'issues' AND i.relname = 'idx_issues_project'
	`).Scan(&idxCnt)
	if err != nil {
		t.Fatalf("Rails index count lookup failed: %v", err)
	}
	if idxCnt != 1 {
		t.Fatalf("expected idxCnt=1 for idx_issues_project, got %d", idxCnt)
	}

	// 5. Benign ROLLBACK outside active transaction (PostgreSQL parity)
	if _, err := pgDB.Exec(`ROLLBACK`); err != nil {
		t.Fatalf("expected benign ROLLBACK outside tx to succeed, got: %v", err)
	}

	// 6. TDS / SSMS host platform parity (must always report Windows)
	var hostPlatform, hostDist, hostRelease string
	err = tdsDB.QueryRow(`SELECT host_platform, host_distribution, host_release FROM sys.dm_os_host_info`).Scan(&hostPlatform, &hostDist, &hostRelease)
	if err != nil {
		t.Fatalf("sys.dm_os_host_info over TDS failed: %v", err)
	}
	if hostPlatform != "Windows" || hostDist != "Windows" {
		t.Fatalf("expected Windows host parity over TDS, got platform=%q dist=%q", hostPlatform, hostDist)
	}
}
