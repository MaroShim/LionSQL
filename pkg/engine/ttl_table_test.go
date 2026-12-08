package engine

import (
	"fmt"
	"testing"
	"time"

	"lionsql/pkg/storage"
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

func TestEngine_AlterTable_SetDurabilityAndTTLColumn(t *testing.T) {
	dir := t.TempDir()
	{
		coord, eng := openPersistentCompactCoord(t, dir)

		if _, err := coord.ExecuteSQL(`CREATE TABLE execution_entity (
			id INT PRIMARY KEY,
			payload VARCHAR(64) NOT NULL,
			expires_at DATETIME
		);`); err != nil {
			t.Fatalf("CREATE TABLE execution_entity failed: %v", err)
		}

		// Fail-closed validation checks
		if _, err := coord.ExecuteSQL(`ALTER TABLE execution_entity SET (DURABILITY = 'INVALID_MODE');`); err == nil {
			t.Fatalf("expected error for invalid DURABILITY mode, got nil")
		}
		if _, err := coord.ExecuteSQL(`ALTER TABLE execution_entity SET (TTL_COLUMN = 'missing_col');`); err == nil {
			t.Fatalf("expected error for missing TTL_COLUMN, got nil")
		}
		if _, err := coord.ExecuteSQL(`ALTER TABLE execution_entity SET (TTL_COLUMN = 'id');`); err == nil {
			t.Fatalf("expected error for non-datetime TTL_COLUMN, got nil")
		}
		if _, err := coord.ExecuteSQL(`ALTER TABLE execution_entity SET (TTL_COLUMN = '');`); err == nil {
			t.Fatalf("expected error for empty TTL_COLUMN, got nil")
		}

		// Tolerant PG storage params remain no-op
		if _, err := coord.ExecuteSQL(`ALTER TABLE execution_entity SET (fillfactor = 70);`); err != nil {
			t.Fatalf("tolerant PG storage param SET failed: %v", err)
		}

		// Combined ALTER TABLE SET (DURABILITY = ..., TTL_COLUMN = ...)
		if _, err := coord.ExecuteSQL(`ALTER TABLE execution_entity SET (DURABILITY = 'SYNC_EVERY_SEC', TTL_COLUMN = 'expires_at');`); err != nil {
			t.Fatalf("ALTER TABLE SET (DURABILITY, TTL_COLUMN) failed: %v", err)
		}

		if _, err := coord.ExecuteSQL(`INSERT INTO execution_entity VALUES (1, 'old', '2020-01-01 00:00:00');`); err != nil {
			t.Fatalf("INSERT old failed: %v", err)
		}
		if _, err := coord.ExecuteSQL(`INSERT INTO execution_entity VALUES (2, 'new', '2099-01-01 00:00:00');`); err != nil {
			t.Fatalf("INSERT new failed: %v", err)
		}

		res, err := coord.ExecuteSQL(`SELECT id FROM execution_entity ORDER BY id;`)
		if err != nil {
			t.Fatalf("SELECT failed: %v", err)
		}
		if len(res.Rows) != 1 || fmt.Sprintf("%v", res.Rows[0]["id"]) != "2" {
			t.Fatalf("expected only active row 2, got %v", res.Rows)
		}

		// Post-hoc ADD COLUMN with dynamic DEFAULT + SET (TTL_COLUMN = ...)
		if _, err := coord.ExecuteSQL(`CREATE TABLE app_events (id INT PRIMARY KEY, msg VARCHAR(64));`); err != nil {
			t.Fatalf("CREATE TABLE app_events failed: %v", err)
		}
		if _, err := coord.ExecuteSQL(`ALTER TABLE app_events ADD COLUMN ttl_expires_at TIMESTAMP DEFAULT (NOW() + INTERVAL '30 days');`); err != nil {
			t.Fatalf("ALTER TABLE ADD COLUMN ttl_expires_at failed: %v", err)
		}
		if _, err := coord.ExecuteSQL(`ALTER TABLE app_events SET (DURABILITY = MEMORY_ONLY, TTL_COLUMN = 'ttl_expires_at');`); err != nil {
			t.Fatalf("ALTER TABLE app_events SET failed: %v", err)
		}
		if _, err := coord.ExecuteSQL(`INSERT INTO app_events (id, msg) VALUES (10, 'hello');`); err != nil {
			t.Fatalf("INSERT into app_events omitting ttl_expires_at failed: %v", err)
		}
		evRes, err := coord.ExecuteSQL(`SELECT id, ttl_expires_at FROM app_events WHERE id = 10;`)
		if err != nil || len(evRes.Rows) != 1 || evRes.Rows[0]["ttl_expires_at"] == nil {
			t.Fatalf("expected row 10 with populated ttl_expires_at, got %v (err: %v)", evRes, err)
		}

		coord.Close()
		eng.Close()
	}

	// Verify persistence across restart
	coord2, eng2 := openPersistentCompactCoord(t, dir)
	defer func() {
		coord2.Close()
		eng2.Close()
	}()

	sch, err := eng2.GetTable("execution_entity")
	if err != nil {
		t.Fatalf("GetTable execution_entity failed: %v", err)
	}
	if sch.Durability != storage.DurabilitySyncEverySec {
		t.Fatalf("expected DurabilitySyncEverySec after restart, got %q", sch.Durability)
	}
	if sch.TTLColumn != "expires_at" {
		t.Fatalf("expected TTLColumn 'expires_at' after restart, got %q", sch.TTLColumn)
	}

	// Disable TTL via SET (TTL_COLUMN = NULL) -> previously hidden row 1 becomes visible again
	if _, err := coord2.ExecuteSQL(`ALTER TABLE execution_entity SET (TTL_COLUMN = NULL);`); err != nil {
		t.Fatalf("ALTER TABLE SET (TTL_COLUMN = NULL) failed: %v", err)
	}
	resAll, err := coord2.ExecuteSQL(`SELECT id FROM execution_entity ORDER BY id;`)
	if err != nil {
		t.Fatalf("SELECT after disabling TTL failed: %v", err)
	}
	if len(resAll.Rows) != 2 {
		t.Fatalf("expected 2 rows after disabling TTL, got %v", resAll.Rows)
	}
}
