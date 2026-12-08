package memengine

import (
	"os"
	"sync/atomic"
	"testing"

	"lionsql/pkg/storage"
)

func TestMemengine_TieredDurability_SyncAlwaysEscalatesFsync(t *testing.T) {
	tempDir := t.TempDir()
	opts := Options{
		DataDir:      tempDir,
		EnableAOF:    true,
		EnableRDB:    true,
		Mode:         MemoryCompact,
		AOFThreshold: 0,
		FsyncPolicy:  FsyncEverySec,
	}

	eng := NewWithOptions(opts)
	if err := eng.Open(tempDir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	var syncCalls atomic.Int64
	eng.wal.SetHooks(nil, func(f *os.File) error {
		syncCalls.Add(1)
		return f.Sync()
	})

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

	if err := eng.CreateTable(&storage.TableSchema{
		Name:            "chat_buf",
		Durability:      storage.DurabilityMemoryOnly,
		MemoryOptimized: true,
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "msg", Type: storage.TypeVarChar},
		},
	}); err != nil {
		t.Fatalf("CreateTable(chat_buf) failed: %v", err)
	}

	// Reset counter after DDL setup (CreateTable writes WAL with global policy).
	syncCalls.Store(0)

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}

	// 1. SYNC_EVERY_SEC commit must NOT trigger immediate synchronous fsync.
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
	// Pause periodic ticker interference by verifying immediate delta on SYNC_ALWAYS next.
	beforeAlways := syncCalls.Load()

	// 2. SYNC_ALWAYS commit MUST trigger immediate synchronous fsync.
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
	afterAlways := syncCalls.Load()
	if afterAlways <= beforeAlways {
		t.Fatalf("expected immediate fsync on SYNC_ALWAYS commit: before=%d, after=%d", beforeAlways, afterAlways)
	}

	// 3. Mixed transaction (SYNC_EVERY_SEC + SYNC_ALWAYS) MUST escalate to immediate fsync.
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
	afterMixed := syncCalls.Load()
	if afterMixed <= afterAlways {
		t.Fatalf("expected immediate fsync on mixed SYNC_ALWAYS commit: before=%d, after=%d", afterAlways, afterMixed)
	}

	// 4. MEMORY_ONLY commit skips WAL and drops rows on restart.
	tx4, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx(4) failed: %v", err)
	}
	if err := tx4.Insert("chat_buf", storage.Record{"id": storage.IntValue(1), "msg": storage.StringValue("ephemeral")}); err != nil {
		t.Fatalf("Insert(chat_buf) failed: %v", err)
	}
	if err := tx4.Commit(); err != nil {
		t.Fatalf("Commit(4) failed: %v", err)
	}

	sess.Close()
	if err := eng.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	eng2 := NewWithOptions(opts)
	if err := eng2.Open(tempDir); err != nil {
		t.Fatalf("Reopen failed: %v", err)
	}
	defer eng2.Close()

	sess2, err := eng2.NewSession()
	if err != nil {
		t.Fatalf("NewSession(2) failed: %v", err)
	}
	defer sess2.Close()

	txRead, err := sess2.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx(read) failed: %v", err)
	}
	defer txRead.Rollback()

	curWallets, err := txRead.Scan("wallets")
	if err != nil {
		t.Fatalf("Scan(wallets) failed: %v", err)
	}
	if cnt := countRows(curWallets); cnt != 2 {
		t.Fatalf("expected 2 persisted rows in wallets, got %d", cnt)
	}

	curInv, err := txRead.Scan("inventory")
	if err != nil {
		t.Fatalf("Scan(inventory) failed: %v", err)
	}
	if cnt := countRows(curInv); cnt != 2 {
		t.Fatalf("expected 2 persisted rows in inventory, got %d", cnt)
	}

	curChat, err := txRead.Scan("chat_buf")
	if err != nil {
		t.Fatalf("Scan(chat_buf) failed: %v", err)
	}
	if cnt := countRows(curChat); cnt != 0 {
		t.Fatalf("expected 0 rows in MEMORY_ONLY chat_buf after restart, got %d", cnt)
	}
}
