//go:build cgo && wiredtiger

package wiredtiger

import (
	"testing"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestWiredTiger_TieredDurability_SyncAlwaysEscalatesSync(t *testing.T) {
	homeDir := t.TempDir()
	eng := New()
	if err := eng.Open(homeDir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	// Disable background 1s ticker so SyncCount reflects strictly per-commit escalation.
	eng.SetFsyncPolicy(memengine.FsyncNone)

	if err := eng.CreateTable(&storage.TableSchema{
		Name:       "wallets",
		Durability: storage.DurabilitySyncAlways,
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "gems", Type: storage.TypeInt},
		},
	}); err != nil {
		t.Fatalf("CreateTable(wallets) failed: %v", err)
	}

	if err := eng.CreateTable(&storage.TableSchema{
		Name:       "inventory",
		Durability: storage.DurabilitySyncEverySec,
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "owner_id", Type: storage.TypeInt},
		},
	}); err != nil {
		t.Fatalf("CreateTable(inventory) failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	baseSyncs := eng.SyncCount()

	// 1. SYNC_EVERY_SEC table write does not escalate synchronous log_flush(sync=on).
	tx1, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx(1) failed: %v", err)
	}
	if err := tx1.Insert("inventory", storage.Record{"id": storage.IntValue(1), "owner_id": storage.IntValue(10)}); err != nil {
		t.Fatalf("Insert(inventory) failed: %v", err)
	}
	if err := tx1.Commit(); err != nil {
		t.Fatalf("Commit(1) failed: %v", err)
	}
	if got := eng.SyncCount(); got != baseSyncs {
		t.Fatalf("expected no synchronous fsync for SYNC_EVERY_SEC under FsyncNone: got %d, want %d", got, baseSyncs)
	}

	// 2. SYNC_ALWAYS table write MUST trigger synchronous log_flush(sync=on).
	tx2, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx(2) failed: %v", err)
	}
	if err := tx2.Insert("wallets", storage.Record{"id": storage.IntValue(1), "gems": storage.IntValue(500)}); err != nil {
		t.Fatalf("Insert(wallets) failed: %v", err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatalf("Commit(2) failed: %v", err)
	}
	if got := eng.SyncCount(); got != baseSyncs+1 {
		t.Fatalf("expected SyncCount=%d after SYNC_ALWAYS commit, got %d", baseSyncs+1, got)
	}

	// 3. Mixed transaction (SYNC_EVERY_SEC + SYNC_ALWAYS) MUST escalate.
	tx3, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx(3) failed: %v", err)
	}
	if err := tx3.Insert("inventory", storage.Record{"id": storage.IntValue(2), "owner_id": storage.IntValue(10)}); err != nil {
		t.Fatalf("Insert(inventory 2) failed: %v", err)
	}
	if err := tx3.Insert("wallets", storage.Record{"id": storage.IntValue(2), "gems": storage.IntValue(900)}); err != nil {
		t.Fatalf("Insert(wallets 2) failed: %v", err)
	}
	if err := tx3.Commit(); err != nil {
		t.Fatalf("Commit(3) failed: %v", err)
	}
	if got := eng.SyncCount(); got != baseSyncs+2 {
		t.Fatalf("expected SyncCount=%d after mixed SYNC_ALWAYS commit, got %d", baseSyncs+2, got)
	}
}

func TestWiredTiger_MemoryOnlyDurability_ResetOnRestart(t *testing.T) {
	dir := t.TempDir()

	// Phase 1: Create MEMORY_ONLY and SYNC_EVERY_SEC tables, insert rows, and close.
	eng1 := New()
	if err := eng1.Open(dir); err != nil {
		t.Fatalf("Open(1) failed: %v", err)
	}
	if err := eng1.CreateTable(&storage.TableSchema{
		Name:       "wt_cache",
		Durability: storage.DurabilityMemoryOnly,
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "tok", Type: storage.TypeVarChar},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_wt_cache_tok", TableName: "wt_cache", Columns: []string{"tok"}, Unique: true},
		},
	}); err != nil {
		t.Fatalf("CreateTable(wt_cache) failed: %v", err)
	}
	if err := eng1.CreateTable(&storage.TableSchema{
		Name:       "wt_persist",
		Durability: storage.DurabilitySyncEverySec,
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "val", Type: storage.TypeVarChar},
		},
	}); err != nil {
		t.Fatalf("CreateTable(wt_persist) failed: %v", err)
	}

	sess1, err := eng1.NewSession()
	if err != nil {
		t.Fatalf("NewSession(1): %v", err)
	}
	tx1, err := sess1.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx(1): %v", err)
	}
	if err := tx1.Insert("wt_cache", storage.Record{"id": storage.IntValue(1), "tok": storage.StringValue("t1")}); err != nil {
		t.Fatalf("Insert(wt_cache): %v", err)
	}
	if err := tx1.Insert("wt_persist", storage.Record{"id": storage.IntValue(1), "val": storage.StringValue("keep")}); err != nil {
		t.Fatalf("Insert(wt_persist): %v", err)
	}
	if err := tx1.Commit(); err != nil {
		t.Fatalf("Commit(1): %v", err)
	}
	sess1.Close()
	if err := eng1.Close(); err != nil {
		t.Fatalf("Close(1): %v", err)
	}

	// Phase 2: Re-open and verify wt_cache is reset to 0 rows while schema/index & wt_persist remain intact.
	eng2 := New()
	if err := eng2.Open(dir); err != nil {
		t.Fatalf("Open(2) failed: %v", err)
	}
	defer eng2.Close()

	sess2, err := eng2.NewSession()
	if err != nil {
		t.Fatalf("NewSession(2): %v", err)
	}
	defer sess2.Close()

	tx2, err := sess2.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx(2): %v", err)
	}
	if _, err := tx2.Get("wt_cache", storage.IntValue(1)); err == nil {
		t.Fatalf("expected wt_cache row 1 to be reset on restart")
	}
	persisted, err := tx2.Get("wt_persist", storage.IntValue(1))
	if err != nil || persisted["val"].String() != "keep" {
		t.Fatalf("expected wt_persist row 1 to survive restart, got %+v (err=%v)", persisted, err)
	}
	// Unique index on wt_cache must also have been reset so reusing 't1' succeeds cleanly.
	if err := tx2.Insert("wt_cache", storage.Record{"id": storage.IntValue(1), "tok": storage.StringValue("t1")}); err != nil {
		t.Fatalf("re-insert into reset wt_cache failed: %v", err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatalf("Commit(2): %v", err)
	}
}
