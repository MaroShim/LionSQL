package engine

import (
	"fmt"
	"testing"
	"time"
)

func TestEngine_TTLColumn_ValidationAndDropGuard(t *testing.T) {
	dir := t.TempDir()
	coord, eng := openPersistentCompactCoord(t, dir)
	defer func() {
		coord.Close()
		eng.Close()
	}()

	// 1. Missing TTL_COLUMN must fail
	if _, err := coord.ExecuteSQL(`CREATE TABLE bad_missing_ttl (id INT PRIMARY KEY) WITH (TTL_COLUMN = 'expire_at');`); err == nil {
		t.Fatalf("expected error when TTL_COLUMN does not exist, got nil")
	}

	// 2. Non-datetime TTL_COLUMN must fail
	if _, err := coord.ExecuteSQL(`CREATE TABLE bad_type_ttl (id INT PRIMARY KEY, expire_at INT) WITH (TTL_COLUMN = 'expire_at');`); err == nil {
		t.Fatalf("expected error when TTL_COLUMN is INT, got nil")
	}

	// 3. Valid TTL_COLUMN succeeds and blocks DROP COLUMN on TTL_COLUMN
	if _, err := coord.ExecuteSQL(`CREATE TABLE valid_ttl (id INT PRIMARY KEY, expire_at DATETIME) WITH (TTL_COLUMN = 'expire_at');`); err != nil {
		t.Fatalf("CREATE TABLE valid_ttl failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`ALTER TABLE valid_ttl DROP COLUMN expire_at;`); err == nil {
		t.Fatalf("expected error dropping TTL_COLUMN, got nil")
	}
}

func TestEngine_TTLColumn_ReadFilter_And_Sweeper(t *testing.T) {
	dir := t.TempDir()
	{
		coord, eng := openPersistentCompactCoord(t, dir)

		if _, err := coord.ExecuteSQL(`CREATE TABLE user_sessions (
			session_id VARCHAR(64) PRIMARY KEY,
			user_id INT NOT NULL,
			expire_at DATETIME
		) WITH (TTL_COLUMN = 'expire_at', DURABILITY = 'SYNC_EVERY_SEC');`); err != nil {
			t.Fatalf("CREATE TABLE user_sessions failed: %v", err)
		}

		if _, err := coord.ExecuteSQL(`INSERT INTO user_sessions VALUES ('s_expired', 1, '2020-01-01 00:00:00');`); err != nil {
			t.Fatalf("INSERT s_expired failed: %v", err)
		}
		if _, err := coord.ExecuteSQL(`INSERT INTO user_sessions VALUES ('s_active', 2, '2099-01-01 00:00:00');`); err != nil {
			t.Fatalf("INSERT s_active failed: %v", err)
		}
		if _, err := coord.ExecuteSQL(`INSERT INTO user_sessions VALUES ('s_never', 3, NULL);`); err != nil {
			t.Fatalf("INSERT s_never failed: %v", err)
		}

		// Read-time filter: expired row is immediately invisible in SELECT and point lookup.
		resAll, err := coord.ExecuteSQL(`SELECT session_id FROM user_sessions ORDER BY user_id;`)
		if err != nil {
			t.Fatalf("SELECT all failed: %v", err)
		}
		if len(resAll.Rows) != 2 {
			t.Fatalf("expected 2 visible rows (s_active, s_never), got %d: %v", len(resAll.Rows), resAll.Rows)
		}

		resPoint, err := coord.ExecuteSQL(`SELECT user_id FROM user_sessions WHERE session_id = 's_expired';`)
		if err != nil {
			t.Fatalf("point SELECT failed: %v", err)
		}
		if len(resPoint.Rows) != 0 {
			t.Fatalf("expected 0 rows for expired session_id, got %v", resPoint.Rows)
		}

		// UPDATE must not touch expired row.
		updRes, err := coord.ExecuteSQL(`UPDATE user_sessions SET user_id = 999 WHERE session_id = 's_expired';`)
		if err != nil {
			t.Fatalf("UPDATE failed: %v", err)
		}
		if updRes.RowsAffected != 0 {
			t.Fatalf("expected 0 RowsAffected updating expired row, got %d", updRes.RowsAffected)
		}

		// Background sweeper physically deletes expired row(s) deterministically.
		deleted, err := coord.SweepExpiredRows(time.Now().UTC(), 1000)
		if err != nil {
			t.Fatalf("SweepExpiredRows failed: %v", err)
		}
		if deleted != 1 {
			t.Fatalf("expected sweeper to delete 1 expired row, got %d", deleted)
		}

		// Second sweep finds 0 remaining expired rows.
		deleted2, err := coord.SweepExpiredRows(time.Now().UTC(), 1000)
		if err != nil {
			t.Fatalf("second SweepExpiredRows failed: %v", err)
		}
		if deleted2 != 0 {
			t.Fatalf("expected 0 deleted on second sweep, got %d", deleted2)
		}

		coord.Close()
		eng.Close()
	}

	// Verify TTLColumn metadata and surviving rows persist across restart.
	coord2, eng2 := openPersistentCompactCoord(t, dir)
	defer func() {
		coord2.Close()
		eng2.Close()
	}()

	sch, err := eng2.GetTable("user_sessions")
	if err != nil {
		t.Fatalf("GetTable after restart failed: %v", err)
	}
	if sch.TTLColumn != "expire_at" {
		t.Fatalf("expected TTLColumn 'expire_at' after restart, got %q", sch.TTLColumn)
	}

	resCnt, err := coord2.ExecuteSQL(`SELECT COUNT(*) AS cnt FROM user_sessions;`)
	if err != nil || len(resCnt.Rows) == 0 || fmt.Sprintf("%v", resCnt.Rows[0]["cnt"]) != "2" {
		t.Fatalf("expected 2 surviving rows after restart, got %v (err: %v)", resCnt, err)
	}
}
