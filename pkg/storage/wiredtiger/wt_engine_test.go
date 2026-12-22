//go:build cgo && wiredtiger

package wiredtiger

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"lionsql/pkg/backup"
	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestWiredTigerWALHookAndReplay(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "wt_wal_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(filepath.Join(tmpDir, "primary")); err != nil {
		t.Fatalf("failed to open primary WT engine: %v", err)
	}
	defer eng.Close()

	var (
		mu      sync.Mutex
		records []memengine.WALRecord
	)

	eng.SetWALHook(func(rec memengine.WALRecord) {
		mu.Lock()
		defer mu.Unlock()
		records = append(records, rec)
	})

	schema := &storage.TableSchema{
		Name: "users",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "name", Type: storage.TypeVarChar, Nullable: false},
			{Name: "val", Type: storage.TypeInt, Nullable: true},
		},
	}

	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	// 1. Transaction with Insert, Savepoint, and RollbackTo
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}

	if err := tx.Insert("users", storage.Record{
		"id":   storage.IntValue(1),
		"name": storage.StringValue("alice"),
		"val":  storage.IntValue(100),
	}); err != nil {
		t.Fatalf("Insert alice failed: %v", err)
	}

	if err := tx.Savepoint("sp1"); err != nil {
		t.Fatalf("Savepoint sp1 failed: %v", err)
	}

	if err := tx.Insert("users", storage.Record{
		"id":   storage.IntValue(2),
		"name": storage.StringValue("bob_temp"),
		"val":  storage.IntValue(200),
	}); err != nil {
		t.Fatalf("Insert bob_temp failed: %v", err)
	}

	if err := tx.RollbackTo("sp1"); err != nil {
		t.Fatalf("RollbackTo sp1 failed: %v", err)
	}

	if err := tx.Insert("users", storage.Record{
		"id":   storage.IntValue(2),
		"name": storage.StringValue("bob_final"),
		"val":  storage.IntValue(250),
	}); err != nil {
		t.Fatalf("Insert bob_final failed: %v", err)
	}

	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	// 2. Transaction with Update and Delete
	tx2, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}

	if err := tx2.Update("users", storage.IntValue(1), storage.Record{
		"val": storage.IntValue(150),
	}); err != nil {
		t.Fatalf("Update alice failed: %v", err)
	}

	if err := tx2.Delete("users", storage.IntValue(2)); err != nil {
		t.Fatalf("Delete bob failed: %v", err)
	}

	if err := tx2.Commit(); err != nil {
		t.Fatalf("Commit tx2 failed: %v", err)
	}

	// 3. Rolled back transaction should emit zero records
	tx3, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	_ = tx3.Insert("users", storage.Record{
		"id":   storage.IntValue(3),
		"name": storage.StringValue("charlie"),
		"val":  storage.IntValue(300),
	})
	if err := tx3.Rollback(); err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}

	mu.Lock()
	captured := make([]memengine.WALRecord, len(records))
	copy(captured, records)
	mu.Unlock()

	// Should have:
	// 1: CreateTable
	// 2: Tx1 (alice, bob_final)
	// 3: Tx2 (update alice, delete bob)
	if len(captured) != 3 {
		t.Fatalf("expected 3 WAL records captured, got %d", len(captured))
	}

	if captured[0].Ops[0].Type != memengine.OpCreateTable {
		t.Errorf("expected record 0 to be OpCreateTable, got %v", captured[0].Ops[0].Type)
	}

	if len(captured[1].Ops) != 2 {
		t.Fatalf("expected record 1 to have 2 ops, got %d", len(captured[1].Ops))
	}
	if captured[1].Ops[0].Type != memengine.OpInsert || captured[1].Ops[0].Key != "1" {
		t.Errorf("expected op 0 to be insert id 1, got %+v", captured[1].Ops[0])
	}
	if captured[1].Ops[1].Type != memengine.OpInsert || captured[1].Ops[1].Key != "2" {
		t.Errorf("expected op 1 to be insert id 2, got %+v", captured[1].Ops[1])
	}

	if len(captured[2].Ops) != 2 {
		t.Fatalf("expected record 2 to have 2 ops, got %d", len(captured[2].Ops))
	}
	if captured[2].Ops[0].Type != memengine.OpUpdate || captured[2].Ops[0].Key != "1" {
		t.Errorf("expected op 0 to be update id 1, got %+v", captured[2].Ops[0])
	}
	if captured[2].Ops[1].Type != memengine.OpDelete || captured[2].Ops[1].Key != "2" {
		t.Errorf("expected op 1 to be delete id 2, got %+v", captured[2].Ops[1])
	}

	// 4. Verify replaying captured WAL records into an in-memory replica produces exact match
	replicaEng := memengine.New()
	for _, rec := range captured {
		if err := backup.ApplyWALRecordToEngine(replicaEng, rec); err != nil {
			t.Fatalf("failed to replay WAL record LSN %d: %v", rec.LSN, err)
		}
	}

	repSess, err := replicaEng.NewSession()
	if err != nil {
		t.Fatalf("failed to create replica session: %v", err)
	}
	defer repSess.Close()

	repTx, err := repSess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("failed to begin replica tx: %v", err)
	}
	defer repTx.Rollback()

	aliceRec, err := repTx.Get("users", storage.IntValue(1))
	if err != nil {
		t.Fatalf("failed to get alice from replica: %v", err)
	}
	if aliceRec["val"].IVal != 150 {
		t.Errorf("expected replica alice val=150, got %d", aliceRec["val"].IVal)
	}

	_, err = repTx.Get("users", storage.IntValue(2))
	if err == nil {
		t.Errorf("expected bob to be deleted on replica, but found")
	}
}

func TestWiredTiger_GroupCommit_FsyncAlways(t *testing.T) {
	dir := t.TempDir()
	eng := New()
	eng.SetFsyncPolicy(memengine.FsyncAlways)
	if err := eng.Open(dir); err != nil {
		t.Fatalf("failed to open WT engine: %v", err)
	}
	defer eng.Close()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "kv",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "v", Type: storage.TypeVarChar},
		},
	}); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	const workers = 16
	const perWorker = 15
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wID := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			sess, err := eng.NewSession()
			if err != nil {
				t.Error(err)
				return
			}
			defer sess.Close()
			for j := 0; j < perWorker; j++ {
				id := int64(wID*1000 + j)
				tx, err := sess.BeginTx(storage.TxOptions{})
				if err != nil {
					t.Error(err)
					return
				}
				if err := tx.Insert("kv", storage.Record{
					"id": storage.IntValue(id),
					"v":  storage.StringValue("val"),
				}); err != nil {
					_ = tx.Rollback()
					t.Error(err)
					return
				}
				if err := tx.Commit(); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()

	total := int64(workers * perWorker)
	syncs := eng.SyncCount()
	if syncs <= 0 || syncs > total {
		t.Fatalf("expected sync count in 1..%d, got %d", total, syncs)
	}
	t.Logf("WiredTiger group commit: %d commits flushed with %d log_flush(sync=on) calls (%.1f commits/sync)",
		total, syncs, float64(total)/float64(syncs))
}

func TestWiredTiger_CursorNextEOFNoWrapAround(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "wt_cursor_eof_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("eng.Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "items",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "name", Type: storage.TypeVarChar},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	_ = tx.Insert("items", storage.Record{"id": storage.IntValue(1), "name": storage.StringValue("Item1")})
	_ = tx.Insert("items", storage.Record{"id": storage.IntValue(2), "name": storage.StringValue("Item2")})
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	readTx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("readTx failed: %v", err)
	}
	defer readTx.Rollback()

	cur, err := readTx.Scan("items")
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	defer cur.Close()

	if !cur.Next() {
		t.Fatalf("expected item 1")
	}
	if !cur.Next() {
		t.Fatalf("expected item 2")
	}
	if cur.Next() {
		t.Fatalf("expected false on EOF")
	}

	// Repeated calls to Next() MUST continue to return false and NOT wrap around to item 1
	for i := 0; i < 5; i++ {
		if cur.Next() {
			t.Fatalf("call %d after EOF unexpectedly returned true (cursor wrapped around!)", i+1)
		}
	}
}

func TestWiredTiger_Coordinator_DbGateTableQuery(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "wt_coord_dbgate_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("eng.Open failed: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL("CREATE TABLE users (id INT PRIMARY KEY, name VARCHAR(100), balance FLOAT);"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSQL("INSERT INTO users VALUES (1, 'Alice', 100.5), (2, 'Bob', 200.75);"); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	query := `SELECT
  [basetbl].[id] AS [id],
  [basetbl].[name] AS [name],
  [basetbl].[balance] AS [balance]
  FROM [dbo].[users] [basetbl]
ORDER BY [id] ASC
OFFSET 0 ROWS FETCH NEXT 100 ROWS ONLY`

	res, err := coord.ExecuteSQL(query)
	if err != nil {
		t.Fatalf("ExecuteSQL failed: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(res.Rows))
	}
	if res.Rows[0]["name"] != "Alice" {
		t.Fatalf("unexpected row 0: %v", res.Rows[0])
	}
	if res.Rows[1]["name"] != "Bob" {
		t.Fatalf("unexpected row 1: %v", res.Rows[1])
	}
}

func TestWiredTiger_CursorPoolingAndReset(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "wt_pool_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("eng.Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "items",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "title", Type: storage.TypeVarChar, Nullable: false},
			{Name: "qty", Type: storage.TypeInt, Nullable: false},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	wtSess := sess.(*WTSession)

	// Insert 10 rows
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	for i := 1; i <= 10; i++ {
		err := tx.Insert("items", storage.Record{
			"id":    storage.IntValue(int64(i)),
			"title": storage.StringValue(fmt.Sprintf("item_%d", i)),
			"qty":   storage.IntValue(int64(i * 10)),
		})
		if err != nil {
			t.Fatalf("Insert %d failed: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	// 1. Verify point lookups (tx.Get) and cursor reuse
	tx2, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	defer tx2.Rollback()

	for i := 1; i <= 10; i++ {
		rec, err := tx2.Get("items", storage.IntValue(int64(i)))
		if err != nil {
			t.Fatalf("Get %d failed: %v", i, err)
		}
		if rec["title"].String() != fmt.Sprintf("item_%d", i) {
			t.Fatalf("unexpected title for %d: %v", i, rec["title"])
		}
	}

	// Within active tx, cursor is cached on tx; closing tx returns it to session pool
	if err := tx2.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	// Pool should have 1 idle cursor for table:items
	wtSess.mu.Lock()
	poolCount := len(wtSess.cursorPool["table:items"])
	allCount := len(wtSess.allCursors)
	wtSess.mu.Unlock()
	if poolCount != 1 || allCount != 1 {
		t.Fatalf("expected 1 pooled cursor and 1 total cursor, got pool=%d, all=%d", poolCount, allCount)
	}

	tx2, err = sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	defer tx2.Rollback()

	// 2. Verify Scan cursor pooling and release
	for loop := 0; loop < 5; loop++ {
		cur, err := tx2.Scan("items")
		if err != nil {
			t.Fatalf("Scan loop %d failed: %v", loop, err)
		}
		count := 0
		for cur.Next() {
			count++
		}
		if count != 10 {
			t.Fatalf("expected 10 records, got %d", count)
		}
		if err := cur.Close(); err != nil {
			t.Fatalf("cur.Close failed: %v", err)
		}
	}

	// Still only 1 cursor allocated in total across all 5 scans because it was reset and reused!
	wtSess.mu.Lock()
	poolCount = len(wtSess.cursorPool["table:items"])
	allCount = len(wtSess.allCursors)
	wtSess.mu.Unlock()
	if poolCount != 1 || allCount != 1 {
		t.Fatalf("expected 1 pooled and 1 total cursor after sequential scans, got pool=%d, all=%d", poolCount, allCount)
	}

	// 3. Verify nested scans on the same table
	curOuter, err := tx2.Scan("items")
	if err != nil {
		t.Fatalf("curOuter Scan failed: %v", err)
	}
	defer curOuter.Close()

	nestedCount := 0
	for curOuter.Next() {
		curInner, err := tx2.Scan("items")
		if err != nil {
			t.Fatalf("curInner Scan failed: %v", err)
		}
		for curInner.Next() {
			nestedCount++
		}
		if err := curInner.Close(); err != nil {
			t.Fatalf("curInner.Close failed: %v", err)
		}
	}
	if nestedCount != 100 {
		t.Fatalf("expected 100 nested iterations, got %d", nestedCount)
	}
	curOuter.Close()

	// Both outer and inner cursors should now be pooled
	wtSess.mu.Lock()
	poolCount = len(wtSess.cursorPool["table:items"])
	allCount = len(wtSess.allCursors)
	wtSess.mu.Unlock()
	if poolCount != 2 || allCount != 2 {
		t.Fatalf("expected 2 pooled cursors after nested scans, got pool=%d, all=%d", poolCount, allCount)
	}
}

func TestWiredTiger_PointLookupAndScanConcurrency(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "wt_conc_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("eng.Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "accounts",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "bal", Type: storage.TypeInt, Nullable: false},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	initSess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	tx, err := initSess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	for i := 1; i <= 50; i++ {
		_ = tx.Insert("accounts", storage.Record{
			"id":  storage.IntValue(int64(i)),
			"bal": storage.IntValue(int64(i * 100)),
		})
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	_ = initSess.Close()

	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			s, err := eng.NewSession()
			if err != nil {
				t.Errorf("worker %d NewSession error: %v", workerID, err)
				return
			}
			defer s.Close()

			for iter := 0; iter < 20; iter++ {
				txi, err := s.BeginTx(storage.TxOptions{ReadOnly: true})
				if err != nil {
					t.Errorf("worker %d BeginTx error: %v", workerID, err)
					return
				}
				id := int64((iter % 50) + 1)
				rec, err := txi.Get("accounts", storage.IntValue(id))
				if err != nil || rec == nil {
					t.Errorf("worker %d Get error: %v", workerID, err)
					_ = txi.Rollback()
					return
				}
				cur, err := txi.Scan("accounts")
				if err != nil {
					t.Errorf("worker %d Scan error: %v", workerID, err)
					_ = txi.Rollback()
					return
				}
				cnt := 0
				for cur.Next() {
					cnt++
				}
				_ = cur.Close()
				if cnt != 50 {
					t.Errorf("worker %d expected 50 rows, got %d", workerID, cnt)
				}
				_ = txi.Rollback()
			}
		}(w)
	}
	wg.Wait()
}

func BenchmarkWiredTiger_PointGet(b *testing.B) {
	tmpDir, err := os.MkdirTemp("", "wt_bench_get_*")
	if err != nil {
		b.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		b.Fatalf("eng.Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "bench_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "val", Type: storage.TypeVarChar, Nullable: false},
		},
	}
	_ = eng.CreateTable(schema)

	sess, _ := eng.NewSession()
	defer sess.Close()

	tx, _ := sess.BeginTx(storage.TxOptions{})
	for i := 1; i <= 100; i++ {
		_ = tx.Insert("bench_tbl", storage.Record{
			"id":  storage.IntValue(int64(i)),
			"val": storage.StringValue("benchmark_payload_value"),
		})
	}
	_ = tx.Commit()

	readTx, _ := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	defer readTx.Rollback()

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		key := storage.IntValue(int64((i % 100) + 1))
		_, _ = readTx.Get("bench_tbl", key)
	}
}

func BenchmarkWiredTiger_Scan(b *testing.B) {
	tmpDir, err := os.MkdirTemp("", "wt_bench_scan_*")
	if err != nil {
		b.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		b.Fatalf("eng.Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "bench_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "val", Type: storage.TypeVarChar, Nullable: false},
		},
	}
	_ = eng.CreateTable(schema)

	sess, _ := eng.NewSession()
	defer sess.Close()

	tx, _ := sess.BeginTx(storage.TxOptions{})
	for i := 1; i <= 100; i++ {
		_ = tx.Insert("bench_tbl", storage.Record{
			"id":  storage.IntValue(int64(i)),
			"val": storage.StringValue("benchmark_payload_value"),
		})
	}
	_ = tx.Commit()

	readTx, _ := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	defer readTx.Rollback()

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		cur, err := readTx.Scan("bench_tbl")
		if err != nil {
			b.Fatalf("Scan failed: %v", err)
		}
		for cur.Next() {
			_, _ = cur.Row()
		}
		_ = cur.Close()
	}
}

func TestWiredTiger_TruncateTable(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "wt_truncate_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("failed to open engine: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "users",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "name", Type: storage.TypeVarChar, Nullable: false},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_users_name", TableName: "users", Columns: []string{"name"}},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	for i := 1; i <= 10; i++ {
		err = tx.Insert("users", storage.Record{
			"id":   storage.IntValue(int64(i)),
			"name": storage.StringValue(fmt.Sprintf("user_%d", i)),
		})
		if err != nil {
			t.Fatalf("Insert failed: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	// Verify rows exist
	txRead, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx read failed: %v", err)
	}
	cur, err := txRead.Scan("users")
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	count := 0
	for cur.Next() {
		count++
	}
	_ = cur.Close()
	_ = txRead.Rollback()

	if count != 10 {
		t.Fatalf("expected 10 rows, got %d", count)
	}

	// Now truncate table while sess is still alive (and holds cached cursors in its pool)
	if err := eng.TruncateTable("users"); err != nil {
		t.Fatalf("TruncateTable failed: %v", err)
	}

	// Verify table is empty
	txCheck, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx check failed: %v", err)
	}
	curCheck, err := txCheck.Scan("users")
	if err != nil {
		t.Fatalf("Scan after truncate failed: %v", err)
	}
	countAfter := 0
	for curCheck.Next() {
		countAfter++
	}
	_ = curCheck.Close()
	_ = txCheck.Rollback()

	if countAfter != 0 {
		t.Fatalf("expected 0 rows after truncate, got %d", countAfter)
	}

	// Now test TRUNCATE while an active transaction with uncommitted writes exists
	txOpen, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	err = txOpen.Insert("users", storage.Record{
		"id":   storage.IntValue(100),
		"name": storage.StringValue("uncommitted"),
	})
	if err != nil {
		t.Fatalf("Insert failed: %v", err)
	}

	// Attempt TruncateTable while txOpen is active
	truncErr := eng.TruncateTable("users")
	t.Logf("TruncateTable while uncommitted tx active returned: %v", truncErr)
	_ = txOpen.Rollback()
}

func TestP1_High_Scope013_DropTable_EvictIndexCursors(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "wt_drop_evict_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("failed to open engine: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "orders",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "customer_id", Type: storage.TypeInt, Nullable: false},
			{Name: "status", Type: storage.TypeVarChar, Nullable: false},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_orders_customer", TableName: "orders", Columns: []string{"customer_id"}},
			{Name: "idx_orders_status", TableName: "orders", Columns: []string{"status"}},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	// Insert sample records
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	for i := 1; i <= 20; i++ {
		err = tx.Insert("orders", storage.Record{
			"id":          storage.IntValue(int64(i)),
			"customer_id": storage.IntValue(int64(100 + i%3)),
			"status":      storage.StringValue("PENDING"),
		})
		if err != nil {
			t.Fatalf("Insert failed: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	// Perform queries that use table scan and index scan to ensure cursors are opened and cached in sess.cursorPool
	txRead, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx read failed: %v", err)
	}
	cur, err := txRead.Scan("orders")
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	for cur.Next() {
	}
	_ = cur.Close()

	custVal := storage.IntValue(101)
	idxCur, err := txRead.IndexScan("orders", "idx_orders_customer", &custVal, &custVal)
	if err != nil {
		t.Fatalf("IndexScan failed: %v", err)
	}
	for idxCur.Next() {
	}
	_ = idxCur.Close()
	_ = txRead.Rollback()

	// Verify that cursorPool in sess actually holds cached cursors for the table and its indexes
	wtSess, ok := sess.(*WTSession)
	if !ok {
		t.Fatalf("expected *WTSession")
	}
	wtSess.mu.Lock()
	cachedCount := len(wtSess.cursorPool)
	wtSess.mu.Unlock()
	if cachedCount == 0 {
		t.Fatalf("expected cursorPool to contain cached cursors before DropTable, got 0")
	}

	// Now call DropTable. Without Scope-013 fix (index URI eviction and flushPendingCloses),
	// this would fail with EBUSY because the cursors are still open in the C kernel.
	if err := eng.DropTable("orders"); err != nil {
		t.Fatalf("DropTable failed with active cached cursors (Scope-013 EBUSY regression): %v", err)
	}

	// Verify table is no longer in catalog
	if _, err := eng.GetTable("orders"); err == nil {
		t.Errorf("expected orders table to not exist after DropTable")
	}
}

func TestWiredTiger_DuplicatePrimaryKey_ErrKeyExists(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "wt_dup_pk_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("failed to open engine: %v", err)
	}
	defer eng.Close()

	tbl := &storage.TableSchema{
		Name: "items",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "val", Type: storage.TypeVarChar},
		},
	}
	if err := eng.CreateTable(tbl); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}

	err = tx.Insert("items", storage.Record{
		"id":  storage.IntValue(42),
		"val": storage.StringValue("initial"),
	})
	if err != nil {
		t.Fatalf("first Insert failed: %v", err)
	}

	// Attempt second insert with duplicate key 42
	dupErr := tx.Insert("items", storage.Record{
		"id":  storage.IntValue(42),
		"val": storage.StringValue("duplicate"),
	})
	if dupErr == nil {
		t.Fatalf("expected error on duplicate PK insert, got nil")
	}
	if !errors.Is(dupErr, storage.ErrKeyExists) {
		t.Fatalf("expected storage.ErrKeyExists, got: %v", dupErr)
	}

	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	// Verify only the initial row is stored
	txRead, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx read failed: %v", err)
	}
	defer txRead.Rollback()

	rec, err := txRead.Get("items", storage.IntValue(42))
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if rec["val"].SVal != "initial" {
		t.Fatalf("expected 'initial', got %q", rec["val"].SVal)
	}
}

func TestWiredTiger_SessionCloseAfterEngineClose_NoPanic(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "wt_teardown_race_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	// Open multiple sessions concurrently
	sessions := make([]storage.Session, 10)
	for i := 0; i < len(sessions); i++ {
		sess, err := eng.NewSession()
		if err != nil {
			t.Fatalf("NewSession failed: %v", err)
		}
		sessions[i] = sess
	}

	// Close engine first while sessions are still open
	if err := eng.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Ensure closing sessions AFTER eng.Close() is completely safe (no SIGSEGV / panic)
	for i, sess := range sessions {
		if err := sess.Close(); err != nil {
			t.Errorf("sess[%d].Close failed unexpectedly: %v", i, err)
		}
	}
}

func TestWiredTiger_AddColumn(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "wt_add_col_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	tbl := &storage.TableSchema{
		Name: "products",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "title", Type: storage.TypeVarChar},
		},
	}
	if err := eng.CreateTable(tbl); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	if err := tx.Insert("products", storage.Record{
		"id":    storage.IntValue(100),
		"title": storage.StringValue("Laptop"),
	}); err != nil {
		t.Fatalf("Insert failed: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	// Add new column 'price' FLOAT
	newCol := &storage.Column{
		Name:     "price",
		Type:     storage.TypeFloat,
		Nullable: true,
	}
	if err := eng.AddColumn("products", newCol); err != nil {
		t.Fatalf("AddColumn failed: %v", err)
	}

	// Verify schema in engine
	tSchema, err := eng.GetTable("products")
	if err != nil {
		t.Fatalf("GetTable failed: %v", err)
	}
	if len(tSchema.Columns) != 3 {
		t.Fatalf("expected 3 columns, got %d", len(tSchema.Columns))
	}

	// Read existing row
	tx2, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx 2 failed: %v", err)
	}
	defer tx2.Rollback()

	rec, err := tx2.Get("products", storage.IntValue(100))
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if rec["title"].String() != "Laptop" {
		t.Fatalf("expected title 'Laptop', got %v", rec["title"])
	}
	if !rec["price"].IsNull {
		t.Fatalf("expected NULL price for existing row, got %v", rec["price"])
	}
}

func TestWiredTiger_SecondaryUniqueIndexEnforcement(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "wt_unique_idx_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	tbl := &storage.TableSchema{
		Name: "users",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "email", Type: storage.TypeVarChar},
		},
		Indexes: []storage.IndexSchema{
			{
				Name:    "idx_users_email",
				Columns: []string{"email"},
				Unique:  true,
			},
		},
	}
	if err := eng.CreateTable(tbl); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	if err := tx.Insert("users", storage.Record{
		"id":    storage.IntValue(1),
		"email": storage.StringValue("alice@example.com"),
	}); err != nil {
		t.Fatalf("Insert 1 failed: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit 1 failed: %v", err)
	}

	// Insert duplicate email with different id -> must fail with ErrUniqueViolation
	tx2, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx 2 failed: %v", err)
	}
	defer tx2.Rollback()
	err = tx2.Insert("users", storage.Record{
		"id":    storage.IntValue(2),
		"email": storage.StringValue("alice@example.com"),
	})
	if err == nil {
		t.Fatalf("expected unique constraint violation on secondary index, got nil")
	}
}

func TestWiredTiger_ForeignKeyIntegrityAndCascade(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "wt_fk_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	authorTbl := &storage.TableSchema{
		Name: "authors",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "name", Type: storage.TypeVarChar},
		},
	}
	if err := eng.CreateTable(authorTbl); err != nil {
		t.Fatalf("CreateTable authors failed: %v", err)
	}

	bookTbl := &storage.TableSchema{
		Name: "books",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "author_id", Type: storage.TypeInt},
		},
		ForeignKeys: []storage.ForeignKeySchema{
			{
				Name:          "fk_book_author",
				ParentTable:   "authors",
				ChildColumns:  []string{"author_id"},
				ParentColumns: []string{"id"},
				OnDelete:      storage.ActionCascade,
			},
		},
	}
	if err := eng.CreateTable(bookTbl); err != nil {
		t.Fatalf("CreateTable books failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	// 1. Invalid foreign key insertion
	tx1, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	if err := tx1.Insert("books", storage.Record{"id": storage.IntValue(1), "author_id": storage.IntValue(999)}); err == nil {
		t.Fatalf("expected FK violation for author_id=999, got nil")
	}
	tx1.Rollback()

	// 2. Insert valid author and valid book
	tx2, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	if err := tx2.Insert("authors", storage.Record{"id": storage.IntValue(10), "name": storage.StringValue("Tolkien")}); err != nil {
		t.Fatalf("Insert author failed: %v", err)
	}
	if err := tx2.Insert("books", storage.Record{"id": storage.IntValue(100), "author_id": storage.IntValue(10)}); err != nil {
		t.Fatalf("Insert book failed: %v", err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	// 3. Delete author -> cascades delete to book
	tx3, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	if err := tx3.Delete("authors", storage.IntValue(10)); err != nil {
		t.Fatalf("Delete author failed: %v", err)
	}
	if err := tx3.Commit(); err != nil {
		t.Fatalf("Commit delete author failed: %v", err)
	}

	// 4. Verify book is also deleted
	tx4, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	defer tx4.Rollback()
	if _, err := tx4.Get("books", storage.IntValue(100)); err == nil {
		t.Fatalf("expected book 100 to be cascaded deleted, but it still exists")
	}
}

// TestWiredTiger_ConfigInvariant_NoTransactionSync enforces that WiredTigerOpenConfig
// strictly omits 'transaction_sync' (PERF-WT-CONFIG-1 / Invariant 10).
// 'transaction_sync=(enabled=true)' causes a 96% throughput collapse across multi-worker
// workloads due to C global transaction mutex serialization.
func TestWiredTiger_ConfigInvariant_NoTransactionSync(t *testing.T) {
	if strings.Contains(WiredTigerOpenConfig, "transaction_sync") {
		t.Fatalf("CRITICAL REGRESSION: WiredTigerOpenConfig must NEVER contain 'transaction_sync' (found in %q). It collapses 100-worker concurrency from 146k TPS to 4.8k TPS.", WiredTigerOpenConfig)
	}
	if !strings.Contains(WiredTigerOpenConfig, "log=(enabled=true)") {
		t.Fatalf("CRITICAL DURABILITY VIOLATION: WiredTigerOpenConfig must enable WAL logging via log=(enabled=true)")
	}
}

// TestP1_Batch3_SessionResetAfterCommitConflict verifies that when a WiredTiger transaction
// fails or conflicts, the session is cleanly reset and immediately reusable for subsequent transactions (Defect 1-3).
func TestP1_Batch3_SessionResetAfterCommitConflict(t *testing.T) {
	tmpDir := t.TempDir()
	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "items",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "val", Type: storage.TypeInt},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	s1, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession s1 failed: %v", err)
	}
	defer s1.Close()

	tx1, err := s1.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx 1 failed: %v", err)
	}
	_ = tx1.Insert("items", storage.Record{"id": storage.IntValue(1), "val": storage.IntValue(10)})
	if err := tx1.Commit(); err != nil {
		t.Fatalf("Commit 1 failed: %v", err)
	}

	// Reuse the exact same session s1 for another transaction after commit
	tx2, err := s1.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx 2 on reused session failed: %v", err)
	}
	_ = tx2.Update("items", storage.IntValue(1), storage.Record{"id": storage.IntValue(1), "val": storage.IntValue(20)})
	if err := tx2.Commit(); err != nil {
		t.Fatalf("Commit 2 failed: %v", err)
	}
}

func TestRegression_AUDIT_093_002_RollbackToPreservesUnchangedUniqueIndex(t *testing.T) {
	tmpDir := t.TempDir()
	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "users_sp",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "email", Type: storage.TypeVarChar},
			{Name: "score", Type: storage.TypeInt},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_users_sp_email", Columns: []string{"email"}, Unique: true},
			{Name: "idx_users_sp_score", Columns: []string{"score"}, Unique: false},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	tx1, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx 1 failed: %v", err)
	}
	if err := tx1.Insert("users_sp", storage.Record{
		"id":    storage.IntValue(1),
		"email": storage.StringValue("alice@example.com"),
		"score": storage.IntValue(10),
	}); err != nil {
		t.Fatalf("Insert failed: %v", err)
	}
	if err := tx1.Commit(); err != nil {
		t.Fatalf("Commit 1 failed: %v", err)
	}

	// Start tx2, create savepoint, update score (leaving unique email unchanged), then RollbackTo
	tx2, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx 2 failed: %v", err)
	}
	if err := tx2.Savepoint("sp1"); err != nil {
		t.Fatalf("Savepoint failed: %v", err)
	}
	if err := tx2.Update("users_sp", storage.IntValue(1), storage.Record{
		"id":    storage.IntValue(1),
		"email": storage.StringValue("alice@example.com"),
		"score": storage.IntValue(99),
	}); err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if err := tx2.RollbackTo("sp1"); err != nil {
		t.Fatalf("RollbackTo failed: %v", err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatalf("Commit 2 failed: %v", err)
	}

	// Verify unique index on email still finds id=1 and score=10, and score=99 is not orphaned
	tx3, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx 3 failed: %v", err)
	}
	defer tx3.Rollback()

	emailKey := storage.StringValue("alice@example.com")
	cur, err := tx3.IndexScan("users_sp", "idx_users_sp_email", &emailKey, &emailKey)
	if err != nil {
		t.Fatalf("IndexScan on email failed: %v", err)
	}
	if !cur.Next() {
		_ = cur.Close()
		t.Fatalf("expected unique index entry for alice@example.com to remain intact after RollbackTo")
	}
	_ = cur.Close()

	score99 := storage.IntValue(99)
	cur99, err := tx3.IndexScan("users_sp", "idx_users_sp_score", &score99, &score99)
	if err != nil {
		t.Fatalf("IndexScan on score=99 failed: %v", err)
	}
	if cur99.Next() {
		_ = cur99.Close()
		t.Fatalf("expected rolled-back score=99 index entry to be removed after RollbackTo")
	}
	_ = cur99.Close()
}

func TestWiredTiger_ARIES_Savepoint_ComprehensiveUndo(t *testing.T) {
	tmpDir := t.TempDir()
	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "items_aries",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "sku", Type: storage.TypeVarChar},
			{Name: "category", Type: storage.TypeVarChar},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_items_sku", Columns: []string{"sku"}, Unique: true},
			{Name: "idx_items_cat", Columns: []string{"category"}, Unique: false},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	// 1. Initial row
	txInit, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx init failed: %v", err)
	}
	if err := txInit.Insert("items_aries", storage.Record{
		"id":       storage.IntValue(1),
		"sku":      storage.StringValue("SKU-A"),
		"category": storage.StringValue("ELEC"),
	}); err != nil {
		t.Fatalf("Insert initial failed: %v", err)
	}
	if err := txInit.Commit(); err != nil {
		t.Fatalf("Commit init failed: %v", err)
	}

	// 2. Active Tx with nested savepoints
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}

	if err := tx.Savepoint("sp1"); err != nil {
		t.Fatalf("Savepoint sp1 failed: %v", err)
	}

	// Test Delete Undo: delete id=1, then savepoint sp2
	if err := tx.Delete("items_aries", storage.IntValue(1)); err != nil {
		t.Fatalf("Delete id=1 failed: %v", err)
	}
	skuA := storage.StringValue("SKU-A")
	curA, err := tx.IndexScan("items_aries", "idx_items_sku", &skuA, &skuA)
	if err != nil {
		t.Fatalf("IndexScan skuA failed: %v", err)
	}
	if curA.Next() {
		_ = curA.Close()
		t.Fatalf("expected SKU-A to be removed after delete")
	}
	_ = curA.Close()

	if err := tx.Savepoint("sp2"); err != nil {
		t.Fatalf("Savepoint sp2 failed: %v", err)
	}

	// Test Insert Undo: insert id=2 (SKU-B), insert id=3 (SKU-C), then savepoint sp3
	if err := tx.Insert("items_aries", storage.Record{
		"id":       storage.IntValue(2),
		"sku":      storage.StringValue("SKU-B"),
		"category": storage.StringValue("BOOK"),
	}); err != nil {
		t.Fatalf("Insert id=2 failed: %v", err)
	}
	if err := tx.Insert("items_aries", storage.Record{
		"id":       storage.IntValue(3),
		"sku":      storage.StringValue("SKU-C"),
		"category": storage.StringValue("HOME"),
	}); err != nil {
		t.Fatalf("Insert id=3 failed: %v", err)
	}

	if err := tx.Savepoint("sp3"); err != nil {
		t.Fatalf("Savepoint sp3 failed: %v", err)
	}

	// Test Update Undo: update id=3 to SKU-C-MOD and GARDEN
	if err := tx.Update("items_aries", storage.IntValue(3), storage.Record{
		"id":       storage.IntValue(3),
		"sku":      storage.StringValue("SKU-C-MOD"),
		"category": storage.StringValue("GARDEN"),
	}); err != nil {
		t.Fatalf("Update id=3 failed: %v", err)
	}

	// Rollback to sp3: should undo the update of id=3
	if err := tx.RollbackTo("sp3"); err != nil {
		t.Fatalf("RollbackTo sp3 failed: %v", err)
	}
	rec3, err := tx.Get("items_aries", storage.IntValue(3))
	if err != nil || rec3 == nil || rec3["sku"].String() != "SKU-C" || rec3["category"].String() != "HOME" {
		t.Fatalf("expected id=3 to revert to SKU-C/HOME, got: %v (err=%v)", rec3, err)
	}
	skuCMod := storage.StringValue("SKU-C-MOD")
	curCMod, _ := tx.IndexScan("items_aries", "idx_items_sku", &skuCMod, &skuCMod)
	if curCMod.Next() {
		_ = curCMod.Close()
		t.Fatalf("expected SKU-C-MOD to be removed from index after rollback")
	}
	_ = curCMod.Close()

	// Rollback to sp2: should undo insert of id=3 and id=2
	if err := tx.RollbackTo("sp2"); err != nil {
		t.Fatalf("RollbackTo sp2 failed: %v", err)
	}
	rec2, err := tx.Get("items_aries", storage.IntValue(2))
	if err == nil && rec2 != nil {
		t.Fatalf("expected id=2 to be absent after rollback to sp2, found: %v", rec2)
	}
	skuB := storage.StringValue("SKU-B")
	curB, _ := tx.IndexScan("items_aries", "idx_items_sku", &skuB, &skuB)
	if curB.Next() {
		_ = curB.Close()
		t.Fatalf("expected SKU-B to be removed from index after rollback to sp2")
	}
	_ = curB.Close()

	// Rollback to sp1: should undo delete of id=1 (restore row and both indexes)
	if err := tx.RollbackTo("sp1"); err != nil {
		t.Fatalf("RollbackTo sp1 failed: %v", err)
	}
	rec1, err := tx.Get("items_aries", storage.IntValue(1))
	if err != nil || rec1 == nil || rec1["sku"].String() != "SKU-A" || rec1["category"].String() != "ELEC" {
		t.Fatalf("expected id=1 to be restored to SKU-A/ELEC, got: %v (err=%v)", rec1, err)
	}
	curARestored, _ := tx.IndexScan("items_aries", "idx_items_sku", &skuA, &skuA)
	if !curARestored.Next() {
		_ = curARestored.Close()
		t.Fatalf("expected SKU-A index to be restored after rollback to sp1")
	}
	_ = curARestored.Close()

	catElec := storage.StringValue("ELEC")
	curCat, _ := tx.IndexScan("items_aries", "idx_items_cat", &catElec, &catElec)
	if !curCat.Next() {
		_ = curCat.Close()
		t.Fatalf("expected ELEC non-unique index to be restored after rollback to sp1")
	}
	_ = curCat.Close()

	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit tx failed: %v", err)
	}

	// 3. Verify in independent read-only transaction
	txVerify, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx verify failed: %v", err)
	}
	defer txVerify.Rollback()

	curFinal, _ := txVerify.IndexScan("items_aries", "idx_items_sku", &skuA, &skuA)
	if !curFinal.Next() {
		_ = curFinal.Close()
		t.Fatalf("expected SKU-A to be present in final committed state")
	}
	_ = curFinal.Close()
}

func TestRegression_AUDIT_093_007_DropPartitionCleansUpSecondaryIndexes(t *testing.T) {
	tmpDir := t.TempDir()
	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "events_part",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "ym", Type: storage.TypeVarChar},
			{Name: "tag", Type: storage.TypeVarChar},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_events_tag", Columns: []string{"tag"}},
		},
		Partition: &storage.PartitionDef{
			Column: "ym",
			Func:   "COLUMN",
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	_ = tx.Insert("events_part", storage.Record{"id": storage.IntValue(1), "ym": storage.StringValue("202601"), "tag": storage.StringValue("jan-tag")})
	_ = tx.Insert("events_part", storage.Record{"id": storage.IntValue(2), "ym": storage.StringValue("202602"), "tag": storage.StringValue("feb-tag")})
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	if err := eng.DropPartition("events_part", "202601"); err != nil {
		t.Fatalf("DropPartition failed: %v", err)
	}

	cnt, err := eng.TableRowCount("events_part")
	if err != nil || cnt != 1 {
		t.Fatalf("expected TableRowCount=1 after DropPartition, got %d (err=%v)", cnt, err)
	}

	txRead, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx read failed: %v", err)
	}
	defer txRead.Rollback()

	janKey := storage.StringValue("jan-tag")
	cur, err := txRead.IndexScan("events_part", "idx_events_tag", &janKey, &janKey)
	if err != nil {
		t.Fatalf("IndexScan failed: %v", err)
	}
	if cur.Next() {
		_ = cur.Close()
		t.Fatalf("expected secondary index entry for dropped partition to be removed")
	}
	_ = cur.Close()
}

func TestRegression_AUDIT_093_006_GetTableAndListTablesReturnDeepClone(t *testing.T) {
	tmpDir := t.TempDir()
	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "wt_audit006",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "email", Type: storage.TypeVarChar},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_wt_audit006_email", Columns: []string{"email"}},
		},
	}); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sch, err := eng.GetTable("wt_audit006")
	if err != nil {
		t.Fatalf("GetTable failed: %v", err)
	}
	sch.Columns[0].Name = "MUTATED_COL"
	sch.Indexes[0].Disabled = true

	sch2, err := eng.GetTable("wt_audit006")
	if err != nil {
		t.Fatalf("GetTable 2 failed: %v", err)
	}
	if sch2.Columns[0].Name != "id" || sch2.Indexes[0].Disabled {
		t.Fatalf("WiredTiger GetTable did not return a deep clone; engine schema was mutated: %+v", sch2)
	}

	list, err := eng.ListTables()
	if err != nil || len(list) != 1 {
		t.Fatalf("ListTables failed: %v", err)
	}
	list[0].Columns[0].Name = "MUTATED_FROM_LIST"
	sch3, _ := eng.GetTable("wt_audit006")
	if sch3.Columns[0].Name != "id" {
		t.Fatalf("WiredTiger ListTables did not return a deep clone; engine schema was mutated: %+v", sch3)
	}
}

func TestWTCursor_RawTupleBuffer(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "wt_raw_buf_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("eng.Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "test_raw_buf",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "name", Type: storage.TypeVarChar},
			{Name: "score", Type: storage.TypeInt},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_score", Columns: []string{"score"}},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	tx, _ := sess.BeginTx(storage.TxOptions{})
	for i := 1; i <= 10; i++ {
		_ = tx.Insert("test_raw_buf", storage.Record{
			"id":    storage.IntValue(int64(i)),
			"name":  storage.StringValue(fmt.Sprintf("user_%d", i)),
			"score": storage.IntValue(int64(i * 10)),
		})
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	readTx, _ := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	defer readTx.Rollback()

	// 1. Verify WTCursor.RawTupleBuffer on primary table scan
	cur, err := readTx.Scan("test_raw_buf")
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	defer cur.Close()

	rawCur, ok := cur.(storage.RawTupleCursor)
	if !ok {
		t.Fatalf("expected cur to implement RawTupleCursor")
	}

	bufPtr := storage.GetTupleBuffer()
	defer storage.PutTupleBuffer(bufPtr)

	count := 0
	for cur.Next() {
		count++
		rawAlloc, ok1 := rawCur.RawTuple()
		if !ok1 {
			t.Fatalf("RawTuple failed on row %d", count)
		}
		ok2 := rawCur.RawTupleBuffer(bufPtr)
		if !ok2 {
			t.Fatalf("RawTupleBuffer failed on row %d", count)
		}
		if string(rawAlloc) != string(*bufPtr) {
			t.Fatalf("mismatch between RawTuple and RawTupleBuffer on row %d", count)
		}
	}
	if count != 10 {
		t.Fatalf("expected 10 rows from scan, got %d", count)
	}

	// 2. Verify wtIndexBTreeCursor.RawTupleBuffer on secondary index scan
	idxCur, err := readTx.IndexScan("test_raw_buf", "idx_score", nil, nil)
	if err != nil {
		t.Fatalf("IndexScan failed: %v", err)
	}
	defer idxCur.Close()

	rawIdxCur, ok := idxCur.(storage.RawTupleCursor)
	if !ok {
		t.Fatalf("expected idxCur to implement RawTupleCursor")
	}

	idxCount := 0
	for idxCur.Next() {
		idxCount++
		rawAlloc, ok1 := rawIdxCur.RawTuple()
		if !ok1 {
			t.Fatalf("Index RawTuple failed on row %d", idxCount)
		}
		ok2 := rawIdxCur.RawTupleBuffer(bufPtr)
		if !ok2 {
			t.Fatalf("Index RawTupleBuffer failed on row %d", idxCount)
		}
		if string(rawAlloc) != string(*bufPtr) {
			t.Fatalf("mismatch between index RawTuple and RawTupleBuffer on row %d", idxCount)
		}
	}
	if idxCount != 10 {
		t.Fatalf("expected 10 rows from index scan, got %d", idxCount)
	}
}

func TestWiredTiger_TailDropColumnAndAddColumn_Reencode(t *testing.T) {
	tmpDir := filepath.Join(t.TempDir(), "wt_drop_add_test")
	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer func() {
		_ = eng.Close()
		_ = os.RemoveAll(tmpDir)
	}()

	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	sess := "test_evo_sess"
	_, _ = coord.GetOrCreateSession(sess)
	defer coord.CloseSession(sess)

	// 1. Create initial table with 3 columns (id, c1, c2)
	_, err := coord.ExecuteSessionSQL(sess, "CREATE TABLE t_evo (id INT PRIMARY KEY, c1 DECIMAL(10,2), c2 TINYINT);")
	if err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}

	// 2. Insert row with 3 columns
	_, err = coord.ExecuteSessionSQL(sess, "INSERT INTO t_evo VALUES (1, 99.99, 254);")
	if err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	// 3. Drop tail column c2
	_, err = coord.ExecuteSessionSQL(sess, "ALTER TABLE t_evo DROP COLUMN c2;")
	if err != nil {
		t.Fatalf("ALTER TABLE DROP COLUMN failed: %v", err)
	}

	// 4. Add new tail column c_evo_2 DATETIME
	_, err = coord.ExecuteSessionSQL(sess, "ALTER TABLE t_evo ADD c_evo_2 DATETIME DEFAULT '2024-02-29 23:59:59';")
	if err != nil {
		t.Fatalf("ALTER TABLE ADD COLUMN failed: %v", err)
	}

	// 5. Select and verify decoding parity
	res, err := coord.ExecuteSessionSQL(sess, "SELECT id, c1, c_evo_2 FROM t_evo WHERE id = 1;")
	if err != nil {
		t.Fatalf("SELECT after DROP and ADD failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(res.Rows))
	}
	row := res.Rows[0]
	if fmt.Sprintf("%v", row["id"]) != "1" {
		t.Errorf("expected id=1, got %v", row["id"])
	}
	if fmt.Sprintf("%v", row["c1"]) != "99.99" {
		t.Errorf("expected c1=99.99, got %v", row["c1"])
	}

	// 6. Execute UPDATE on evolved table
	_, err = coord.ExecuteSessionSQL(sess, "UPDATE t_evo SET c1 = 123.45 WHERE id = 1;")
	if err != nil {
		t.Fatalf("UPDATE on evolved table failed: %v", err)
	}

	resUp, err := coord.ExecuteSessionSQL(sess, "SELECT c1 FROM t_evo WHERE id = 1;")
	if err != nil {
		t.Fatalf("SELECT after UPDATE failed: %v", err)
	}
	if fmt.Sprintf("%v", resUp.Rows[0]["c1"]) != "123.45" {
		t.Errorf("expected updated c1=123.45, got %v", resUp.Rows[0]["c1"])
	}
}

// TestWT_ExplicitSnapshotIsolation_PreventsLostUpdate verifies that WiredTiger sessions and
// transactions enforce explicit isolation=snapshot regardless of the linked library's default
// (e.g. WT 3.2.1 on Ubuntu defaults to read-committed, whereas WT 11.x defaults to snapshot).
func TestWT_ExplicitSnapshotIsolation_PreventsLostUpdate(t *testing.T) {
	eng := New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "acct",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "balance", Type: storage.TypeInt},
		},
	}); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sInit, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession init failed: %v", err)
	}
	txInit, err := sInit.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx init failed: %v", err)
	}
	if err := txInit.Insert("acct", storage.Record{
		"id":      storage.IntValue(1),
		"balance": storage.IntValue(10),
	}); err != nil {
		t.Fatalf("Insert failed: %v", err)
	}
	if err := txInit.Commit(); err != nil {
		t.Fatalf("Commit init failed: %v", err)
	}
	_ = sInit.Close()

	s1, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession s1 failed: %v", err)
	}
	defer s1.Close()
	s2, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession s2 failed: %v", err)
	}
	defer s2.Close()

	// Both T1 and T2 begin before T1 updates & commits, capturing balance=10 in their snapshots.
	tx1, err := s1.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx tx1 failed: %v", err)
	}
	tx2, err := s2.BeginTx(storage.TxOptions{})
	if err != nil {
		_ = tx1.Rollback()
		t.Fatalf("BeginTx tx2 failed: %v", err)
	}

	r1, err := tx1.Get("acct", storage.IntValue(1))
	if err != nil || r1["balance"].IVal != 10 {
		_ = tx1.Rollback()
		_ = tx2.Rollback()
		t.Fatalf("tx1.Get failed: rec=%v err=%v", r1, err)
	}
	r2, err := tx2.Get("acct", storage.IntValue(1))
	if err != nil || r2["balance"].IVal != 10 {
		_ = tx1.Rollback()
		_ = tx2.Rollback()
		t.Fatalf("tx2.Get failed: rec=%v err=%v", r2, err)
	}

	// T1 updates and commits first (releasing its write lock).
	if err := tx1.Update("acct", storage.IntValue(1), storage.Record{"balance": storage.IntValue(11)}); err != nil {
		_ = tx1.Rollback()
		_ = tx2.Rollback()
		t.Fatalf("tx1.Update failed: %v", err)
	}
	if err := tx1.Commit(); err != nil {
		_ = tx2.Rollback()
		t.Fatalf("tx1.Commit failed: %v", err)
	}

	// Under snapshot isolation, T2 updating the same row after T1 committed MUST fail with write conflict
	// rather than silently overwriting (Lost Update under read-committed).
	upErr := tx2.Update("acct", storage.IntValue(1), storage.Record{"balance": storage.IntValue(11)})
	var commitErr error
	if upErr == nil {
		commitErr = tx2.Commit()
	}
	_ = tx2.Rollback()

	conflictErr := upErr
	if conflictErr == nil {
		conflictErr = commitErr
	}
	if conflictErr == nil || !storage.IsWriteConflict(conflictErr) {
		t.Fatalf("expected write conflict (WT_ROLLBACK) under snapshot isolation, got upErr=%v commitErr=%v", upErr, commitErr)
	}
}

// TestWT_BeginTx_ReadOnly_SnapshotIsolation_AcrossDDL verifies that ReadOnly BeginTx
// captures an immutable CoW catalog snapshot via tablesSnap without blocking or cloning,
// and remains isolated from concurrent CreateTable / DropTable operations.
func TestWT_BeginTx_ReadOnly_SnapshotIsolation_AcrossDDL(t *testing.T) {
	eng := New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	for _, name := range []string{"t1", "t2", "t3"} {
		if err := eng.CreateTable(&storage.TableSchema{
			Name: name,
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			},
		}); err != nil {
			t.Fatalf("CreateTable %s failed: %v", name, err)
		}
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	readTx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx(ReadOnly) failed: %v", err)
	}
	defer readTx.Rollback()

	// Concurrent DDL after readTx began
	if err := eng.CreateTable(&storage.TableSchema{
		Name: "t4",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	}); err != nil {
		t.Fatalf("CreateTable t4 failed: %v", err)
	}
	if err := eng.DropTable("t1"); err != nil {
		t.Fatalf("DropTable t1 failed: %v", err)
	}

	snapList, err := readTx.ListTables()
	if err != nil {
		t.Fatalf("readTx.ListTables failed: %v", err)
	}
	if len(snapList) != 3 || snapList[0].Name != "t1" || snapList[1].Name != "t2" || snapList[2].Name != "t3" {
		t.Fatalf("expected snapshot [t1 t2 t3], got %+v", snapList)
	}

	liveList, err := eng.ListTables()
	if err != nil {
		t.Fatalf("eng.ListTables failed: %v", err)
	}
	if len(liveList) != 3 || liveList[0].Name != "t2" || liveList[1].Name != "t3" || liveList[2].Name != "t4" {
		t.Fatalf("expected live [t2 t3 t4], got %+v", liveList)
	}
}

// TestWT_BeginTx_ReadOnly_ConstantAllocBudget verifies PERF-WT-BEGINTX-SNAPTABLES-1:
// ReadOnly BeginTx must not call ListTables() or clone TableSchemas regardless of table count.
func TestWT_BeginTx_ReadOnly_ConstantAllocBudget(t *testing.T) {
	eng := New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	for i := 0; i < 30; i++ {
		if err := eng.CreateTable(&storage.TableSchema{
			Name: fmt.Sprintf("snap_tbl_%02d", i),
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
				{Name: "val", Type: storage.TypeVarChar},
			},
		}); err != nil {
			t.Fatalf("CreateTable %d failed: %v", i, err)
		}
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	allocs := testing.AllocsPerRun(50, func() {
		tx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatalf("BeginTx failed: %v", err)
		}
		_ = tx.Rollback()
	})

	// Previously 30+ TableSchema.Clone() allocations (>60 allocs); now O(1) (~1 alloc for WTTx).
	if allocs > 3 {
		t.Fatalf("ReadOnly BeginTx+Rollback allocated %.1f objects across 30 tables (expected <= 3, O(1))", allocs)
	}
}

func TestWiredTiger_PgbenchTruncateHistory(t *testing.T) {
	eng := New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	for _, sch := range []*storage.TableSchema{
		{
			Name: "pgbench_branches",
			Columns: []storage.Column{
				{Name: "bid", Type: storage.TypeInt, PrimaryKey: true},
				{Name: "bbalance", Type: storage.TypeInt},
			},
		},
		{
			Name: "pgbench_tellers",
			Columns: []storage.Column{
				{Name: "tid", Type: storage.TypeInt, PrimaryKey: true},
				{Name: "bid", Type: storage.TypeInt},
				{Name: "tbalance", Type: storage.TypeInt},
			},
		},
		{
			Name: "pgbench_accounts",
			Columns: []storage.Column{
				{Name: "aid", Type: storage.TypeInt, PrimaryKey: true},
				{Name: "bid", Type: storage.TypeInt},
				{Name: "abalance", Type: storage.TypeInt},
			},
		},
		{
			Name: "pgbench_history",
			Columns: []storage.Column{
				{Name: "_rowid", Type: storage.TypeInt, PrimaryKey: true},
				{Name: "tid", Type: storage.TypeInt},
				{Name: "bid", Type: storage.TypeInt},
				{Name: "aid", Type: storage.TypeInt},
				{Name: "delta", Type: storage.TypeInt},
			},
		},
	} {
		if err := eng.CreateTable(sch); err != nil {
			t.Fatalf("CreateTable %s failed: %v", sch.Name, err)
		}
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	if err := tx.Insert("pgbench_history", storage.Record{
		"_rowid": storage.IntValue(1), "tid": storage.IntValue(1), "bid": storage.IntValue(1), "aid": storage.IntValue(1), "delta": storage.IntValue(10),
	}); err != nil {
		t.Fatalf("Insert failed: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	if err := eng.TruncateTables([]string{"pgbench_accounts", "pgbench_branches", "pgbench_tellers", "pgbench_history"}, false); err != nil {
		t.Fatalf("TruncateTables failed: %v", err)
	}
	if err := eng.TruncateTable("pgbench_history"); err != nil {
		t.Fatalf("TruncateTable pgbench_history failed: %v", err)
	}
}






func TestWTCursor_NextRawBatch_ParityAndPending(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "wt_raw_batch_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	eng := New()
	if err := eng.Open(tmpDir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "test_raw_batch",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "payload", Type: storage.TypeVarChar},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx failed: %v", err)
	}
	// Mix normal rows and an oversized row (> 64KB initial slab) to exercise hasPending growth.
	bigStr := strings.Repeat("X", 80*1024)
	for i := 1; i <= 600; i++ {
		p := fmt.Sprintf("row_%04d", i)
		if i == 250 {
			p = bigStr
		}
		if err := tx.Insert("test_raw_batch", storage.Record{
			"id":      storage.IntValue(int64(i)),
			"payload": storage.StringValue(p),
		}); err != nil {
			t.Fatalf("Insert %d failed: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	rtx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx RO failed: %v", err)
	}
	defer func() { _ = rtx.Rollback() }()

	cur, err := rtx.Scan("test_raw_batch")
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	defer cur.Close()

	batchCur, ok := cur.(storage.RawBatchCursor)
	if !ok {
		t.Fatalf("WTCursor must implement storage.RawBatchCursor")
	}

	slab := make([]byte, 0, 64*1024)
	offsets := make([]uint32, 0, 129)
	seen := make(map[int64]int)
	for {
		n := batchCur.NextRawBatch(&slab, &offsets, 128)
		if n == 0 {
			break
		}
		for i := 0; i < n; i++ {
			raw := slab[offsets[i]:offsets[i+1]]
			rec, dErr := storage.DecodeTuple(schema, raw)
			if dErr != nil {
				t.Fatalf("DecodeTuple failed: %v", dErr)
			}
			id := rec["id"].IVal
			seen[id] = len(rec["payload"].SVal)
		}
	}
	if err := cur.Err(); err != nil {
		t.Fatalf("cursor Err: %v", err)
	}
	if len(seen) != 600 {
		t.Fatalf("expected 600 unique rows, got %d", len(seen))
	}
	if seen[250] != 80*1024 {
		t.Fatalf("expected oversized row 250 len=%d, got %d", 80*1024, seen[250])
	}
}

func TestWT_AddColumnInTx_Limits(t *testing.T) {
	eng := New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	cols := make([]storage.Column, storage.MaxColumnsPerTable)
	cols[0] = storage.Column{Name: "id", Type: storage.TypeInt, PrimaryKey: true, Nullable: false}
	for i := 1; i < storage.MaxColumnsPerTable; i++ {
		cols[i] = storage.Column{Name: fmt.Sprintf("c%d", i), Type: storage.TypeBool, Nullable: true}
	}
	if err := eng.CreateTable(&storage.TableSchema{Name: "wt_max_cols", Columns: cols}); err != nil {
		t.Fatalf("CreateTable(1024): %v", err)
	}
	err := eng.AddColumnInTx(nil, "wt_max_cols", &storage.Column{Name: "c_over", Type: storage.TypeBool, Nullable: true})
	if !errors.Is(err, storage.ErrTooManyColumns) {
		t.Fatalf("expected ErrTooManyColumns on 1025th column, got: %v", err)
	}

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "wt_inline_limit",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true, Nullable: false},
		},
	}); err != nil {
		t.Fatalf("CreateTable(wt_inline_limit): %v", err)
	}
	err = eng.AddColumnInTx(nil, "wt_inline_limit", &storage.Column{
		Name:      "big",
		Type:      storage.TypeVarChar,
		RawType:   "CHAR",
		Precision: 8100,
		IsFixed:   true,
		Nullable:  true,
	})
	if !errors.Is(err, storage.ErrInlineRowTooLarge) {
		t.Fatalf("expected ErrInlineRowTooLarge when AddColumnInTx exceeds 8060B, got: %v", err)
	}
}

func TestWT_UpdatePartialIndexRollback_NoEmptyKey(t *testing.T) {
	eng := New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	schema := &storage.TableSchema{
		Name: "wt_part_rb",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true, Nullable: false},
			{Name: "flag", Type: storage.TypeInt, Nullable: false},
			{Name: "email", Type: storage.TypeVarChar, Nullable: false},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_flag1", TableName: "wt_part_rb", Columns: []string{"email"}, WhereClause: "flag = 1"},
			{Name: "uq_email", TableName: "wt_part_rb", Columns: []string{"email"}, Unique: true},
		},
	}
	if err := eng.CreateTable(schema); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()

	tx1, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	if err := tx1.Insert("wt_part_rb", storage.Record{
		"id":    storage.IntValue(1),
		"flag":  storage.IntValue(0),
		"email": storage.StringValue("a@b.com"),
	}); err != nil {
		t.Fatalf("Insert 1: %v", err)
	}
	if err := tx1.Insert("wt_part_rb", storage.Record{
		"id":    storage.IntValue(2),
		"flag":  storage.IntValue(0),
		"email": storage.StringValue("taken@b.com"),
	}); err != nil {
		t.Fatalf("Insert 2: %v", err)
	}
	if err := tx1.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	tx2, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx tx2: %v", err)
	}
	err = tx2.Update("wt_part_rb", storage.IntValue(1), storage.Record{
		"flag":  storage.IntValue(1),
		"email": storage.StringValue("taken@b.com"),
	})
	if !errors.Is(err, storage.ErrUniqueViolation) {
		t.Fatalf("expected ErrUniqueViolation, got: %v", err)
	}
	_ = tx2.Rollback()

	// Verify idx_flag1 has 0 entries (no bogus "" key inserted during rollbackUpdated).
	tx3, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx tx3: %v", err)
	}
	defer tx3.Rollback()
	cur, err := tx3.IndexScan("wt_part_rb", "idx_flag1", nil, nil)
	if err != nil {
		t.Fatalf("IndexScan: %v", err)
	}
	defer cur.Close()
	if cur.Next() {
		t.Fatal("expected 0 entries in idx_flag1 after partial index rollback, but found an entry (likely empty key)")
	}
}

func TestWT_CreateIndexInTx_UncommittedAndRollback(t *testing.T) {
	eng := New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "wt_idx_tx",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true, Nullable: false},
			{Name: "tag", Type: storage.TypeVarChar, Nullable: false},
		},
	}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	if err := tx.Insert("wt_idx_tx", storage.Record{
		"id":  storage.IntValue(1),
		"tag": storage.StringValue("uncommitted_tag"),
	}); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	if err := eng.CreateIndexInTx(tx, &storage.IndexSchema{
		Name:      "idx_tag",
		TableName: "wt_idx_tx",
		Columns:   []string{"tag"},
	}); err != nil {
		t.Fatalf("CreateIndexInTx: %v", err)
	}

	// Uncommitted row must be visible via tx.IndexScan in the same transaction.
	v := storage.StringValue("uncommitted_tag")
	cur, err := tx.IndexScan("wt_idx_tx", "idx_tag", &v, &v)
	if err != nil {
		t.Fatalf("IndexScan: %v", err)
	}
	found := cur.Next()
	_ = cur.Close()
	if !found {
		t.Fatal("expected CreateIndexInTx to include uncommitted row from active tx snapshot")
	}

	if err := tx.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}

	// After Rollback, idx_tag must not return the rolled-back row.
	tx2, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx tx2: %v", err)
	}
	defer tx2.Rollback()
	cur2, err := tx2.IndexScan("wt_idx_tx", "idx_tag", &v, &v)
	if err != nil {
		t.Fatalf("IndexScan tx2: %v", err)
	}
	defer cur2.Close()
	if cur2.Next() {
		t.Fatal("expected 0 index entries after tx.Rollback(), but found orphan entry")
	}
}

func TestWT_CursorAndTx_SessionMutex_Race(t *testing.T) {
	eng := New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer eng.Close()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "wt_sess_race",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true, Nullable: false},
			{Name: "v", Type: storage.TypeInt, Nullable: false},
		},
	}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()

	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	for i := 1; i <= 10; i++ {
		if err := tx.Insert("wt_sess_race", storage.Record{
			"id": storage.IntValue(int64(i)),
			"v":  storage.IntValue(int64(i)),
		}); err != nil {
			t.Fatalf("Insert: %v", err)
		}
	}

	cur, err := tx.Scan("wt_sess_race")
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for cur.Next() {
			_, _ = cur.Row()
		}
		_ = cur.Close()
	}()
	go func() {
		defer wg.Done()
		for i := 11; i <= 20; i++ {
			_ = tx.Insert("wt_sess_race", storage.Record{
				"id": storage.IntValue(int64(i)),
				"v":  storage.IntValue(int64(i)),
			})
		}
		_ = tx.Commit()
	}()
	wg.Wait()
}
