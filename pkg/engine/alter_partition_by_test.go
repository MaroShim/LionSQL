package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/storage/wiredtiger"
)

func runAlterPartitionBySuite(t *testing.T, newEng func(dir string) (storage.Engine, error)) {
	t.Helper()
	dir := t.TempDir()

	eng, err := newEng(dir)
	if err != nil {
		t.Fatalf("open engine failed: %v", err)
	}
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())

	if _, err := coord.ExecuteSQL(`CREATE TABLE logs (
		id INT PRIMARY KEY,
		created_at DATETIME,
		msg VARCHAR(100)
	);`); err != nil {
		coord.Close()
		_ = eng.Close()
		t.Fatalf("CREATE TABLE failed: %v", err)
	}

	if _, err := coord.ExecuteSQL(`INSERT INTO logs (id, created_at, msg) VALUES
		(1, '2026-08-10 10:00:00', 'aug'),
		(2, '2026-09-15 11:00:00', 'sep'),
		(3, '2026-10-01 12:00:00', 'oct');`); err != nil {
		coord.Close()
		_ = eng.Close()
		t.Fatalf("INSERT failed: %v", err)
	}

	// Non-partitioned -> partitioned transition succeeds and backfills existing rows
	if _, err := coord.ExecuteSQL(`ALTER TABLE logs PARTITION BY toYYYYMM(created_at);`); err != nil {
		coord.Close()
		_ = eng.Close()
		t.Fatalf("ALTER TABLE PARTITION BY failed: %v", err)
	}

	// Re-partitioning an already partitioned table must fail closed
	if _, err := coord.ExecuteSQL(`ALTER TABLE logs PARTITION BY YEAR(created_at);`); err == nil {
		coord.Close()
		_ = eng.Close()
		t.Fatalf("expected error when re-partitioning an already partitioned table")
	}

	// Missing column or unsupported function must fail closed on a fresh non-partitioned table
	if _, err := coord.ExecuteSQL(`CREATE TABLE logs_bad (id INT PRIMARY KEY, created_at DATETIME);`); err != nil {
		coord.Close()
		_ = eng.Close()
		t.Fatalf("CREATE TABLE logs_bad failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`ALTER TABLE logs_bad PARTITION BY toYYYYMM(missing_col);`); err == nil {
		coord.Close()
		_ = eng.Close()
		t.Fatalf("expected error for missing partition column")
	}
	if _, err := coord.ExecuteSQL(`ALTER TABLE logs_bad PARTITION BY HASH(created_at);`); err == nil {
		coord.Close()
		_ = eng.Close()
		t.Fatalf("expected error for unsupported partition function")
	}

	// Verify SHOW PARTITIONS reflects backfilled rows
	resParts, err := coord.ExecuteSQL(`SHOW PARTITIONS logs;`)
	if err != nil {
		coord.Close()
		_ = eng.Close()
		t.Fatalf("SHOW PARTITIONS failed: %v", err)
	}
	if len(resParts.Rows) != 3 {
		coord.Close()
		_ = eng.Close()
		t.Fatalf("expected 3 partitions, got %d (%+v)", len(resParts.Rows), resParts.Rows)
	}

	// Close & reopen to verify WAL / catalog persistence
	coord.Close()
	if err := eng.Close(); err != nil {
		t.Fatalf("close engine failed: %v", err)
	}

	eng2, err := newEng(dir)
	if err != nil {
		t.Fatalf("reopen engine failed: %v", err)
	}
	defer eng2.Close()
	cat2 := catalog.New(eng2)
	coord2 := NewCoordinator(cat2, eng2, DefaultConfig())
	defer coord2.Close()

	resParts2, err := coord2.ExecuteSQL(`SHOW PARTITIONS logs;`)
	if err != nil {
		t.Fatalf("SHOW PARTITIONS after reopen failed: %v", err)
	}
	if len(resParts2.Rows) != 3 {
		t.Fatalf("expected 3 partitions after reopen, got %d", len(resParts2.Rows))
	}

	// Insert new row after reopen + DROP PARTITION
	if _, err := coord2.ExecuteSQL(`INSERT INTO logs (id, created_at, msg) VALUES (4, '2026-11-02 09:00:00', 'nov');`); err != nil {
		t.Fatalf("INSERT after reopen failed: %v", err)
	}
	if _, err := coord2.ExecuteSQL(`ALTER TABLE logs DROP PARTITION '202608';`); err != nil {
		t.Fatalf("DROP PARTITION failed: %v", err)
	}

	resSel, err := coord2.ExecuteSQL(`SELECT id FROM logs ORDER BY id ASC;`)
	if err != nil {
		t.Fatalf("SELECT after DROP PARTITION failed: %v", err)
	}
	if len(resSel.Rows) != 3 || resSel.Rows[0]["id"] != int64(2) {
		t.Fatalf("expected ids [2,3,4], got %+v", resSel.Rows)
	}
}

func TestAlterTablePartitionBy_DualEngine(t *testing.T) {
	t.Run("MemEngine", func(t *testing.T) {
		runAlterPartitionBySuite(t, func(dir string) (storage.Engine, error) {
			eng := memengine.New()
			if err := eng.Open(dir); err != nil {
				return nil, err
			}
			return eng, nil
		})
	})

	t.Run("WiredTiger", func(t *testing.T) {
		runAlterPartitionBySuite(t, func(dir string) (storage.Engine, error) {
			eng := wiredtiger.New()
			if err := eng.Open(dir); err != nil {
				return nil, err
			}
			return eng, nil
		})
	})
}
