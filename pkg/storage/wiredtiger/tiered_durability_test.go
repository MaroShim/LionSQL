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
