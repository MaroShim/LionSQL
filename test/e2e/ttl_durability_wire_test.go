package e2e_test

import (
	"database/sql"
	"testing"
	"time"
)

// TestE2E_TTLAndDurability_WireProtocols verifies 3-Tier DURABILITY and TTL_COLUMN
// end-to-end across both PGWire Extended Query (lib/pq) and TDS RPC (go-mssqldb).
func TestE2E_TTLAndDurability_WireProtocols(t *testing.T) {
	_, pgPort, _, tdsPort, cleanup := setupDualServer(t)
	defer cleanup()

	pgDB, tdsDB := openConnections(t, pgPort, tdsPort)
	defer pgDB.Close()
	defer tdsDB.Close()

	// 1. PGWire Extended Query: Create table with SYNC_ALWAYS + TTL_COLUMN
	if _, err := pgDB.Exec(`CREATE TABLE wire_sessions (
		session_id VARCHAR(64) PRIMARY KEY,
		user_id INT NOT NULL,
		expire_at DATETIME
	) WITH (TTL_COLUMN = 'expire_at', DURABILITY = 'SYNC_ALWAYS')`); err != nil {
		t.Fatalf("PGWire CREATE TABLE failed: %v", err)
	}

	expiredAt := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	activeAt := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)

	// Parameterized Extended Query INSERTs
	if _, err := pgDB.Exec(`INSERT INTO wire_sessions (session_id, user_id, expire_at) VALUES ($1, $2, $3)`, "pg_exp", 1, expiredAt); err != nil {
		t.Fatalf("PGWire INSERT expired failed: %v", err)
	}
	if _, err := pgDB.Exec(`INSERT INTO wire_sessions (session_id, user_id, expire_at) VALUES ($1, $2, $3)`, "pg_act", 2, activeAt); err != nil {
		t.Fatalf("PGWire INSERT active failed: %v", err)
	}
	if _, err := pgDB.Exec(`INSERT INTO wire_sessions (session_id, user_id, expire_at) VALUES ($1, $2, $3)`, "pg_null", 3, nil); err != nil {
		t.Fatalf("PGWire INSERT null TTL failed: %v", err)
	}

	// Expired row must be invisible via parameterized point lookup over PGWire
	var uid int
	err := pgDB.QueryRow(`SELECT user_id FROM wire_sessions WHERE session_id = $1`, "pg_exp").Scan(&uid)
	if err != sql.ErrNoRows {
		t.Fatalf("expected sql.ErrNoRows for expired PGWire lookup, got uid=%d err=%v", uid, err)
	}

	// Active & NULL TTL rows remain visible
	if err := pgDB.QueryRow(`SELECT user_id FROM wire_sessions WHERE session_id = $1`, "pg_act").Scan(&uid); err != nil || uid != 2 {
		t.Fatalf("expected active row user_id=2 over PGWire, got uid=%d err=%v", uid, err)
	}
	if err := pgDB.QueryRow(`SELECT user_id FROM wire_sessions WHERE session_id = $1`, "pg_null").Scan(&uid); err != nil || uid != 3 {
		t.Fatalf("expected null-TTL row user_id=3 over PGWire, got uid=%d err=%v", uid, err)
	}

	// Parameterized UPDATE on expired row must affect 0 rows
	res, err := pgDB.Exec(`UPDATE wire_sessions SET user_id = $1 WHERE session_id = $2`, 99, "pg_exp")
	if err != nil {
		t.Fatalf("PGWire UPDATE expired failed: %v", err)
	}
	if n, _ := res.RowsAffected(); n != 0 {
		t.Fatalf("expected 0 RowsAffected updating expired row over PGWire, got %d", n)
	}

	// 2. TDS RPC: Create MEMORY_ONLY + TTL_COLUMN table and verify parameterized lookup
	if _, err := tdsDB.Exec(`CREATE TABLE tds_tokens (
		token VARCHAR(64) PRIMARY KEY,
		owner_id INT NOT NULL,
		expire_at DATETIME
	) WITH (TTL_COLUMN = 'expire_at', DURABILITY = 'MEMORY_ONLY')`); err != nil {
		t.Fatalf("TDS CREATE TABLE failed: %v", err)
	}

	if _, err := tdsDB.Exec(`INSERT INTO tds_tokens (token, owner_id, expire_at) VALUES (@p1, @p2, @p3)`, "tok_exp", 10, expiredAt); err != nil {
		t.Fatalf("TDS INSERT expired failed: %v", err)
	}
	if _, err := tdsDB.Exec(`INSERT INTO tds_tokens (token, owner_id, expire_at) VALUES (@p1, @p2, @p3)`, "tok_act", 20, activeAt); err != nil {
		t.Fatalf("TDS INSERT active failed: %v", err)
	}

	var ownerID int
	err = tdsDB.QueryRow(`SELECT owner_id FROM tds_tokens WHERE token = @p1`, "tok_exp").Scan(&ownerID)
	if err != sql.ErrNoRows {
		t.Fatalf("expected sql.ErrNoRows for expired TDS lookup, got ownerID=%d err=%v", ownerID, err)
	}
	if err := tdsDB.QueryRow(`SELECT owner_id FROM tds_tokens WHERE token = @p1`, "tok_act").Scan(&ownerID); err != nil || ownerID != 20 {
		t.Fatalf("expected active row owner_id=20 over TDS, got ownerID=%d err=%v", ownerID, err)
	}
}
