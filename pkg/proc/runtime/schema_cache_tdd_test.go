package runtime

import (
	"sync/atomic"
	"testing"

	"lionsql/pkg/storage"
)

func TestVMFrame_SchemaCache_HitsAndInvalidates(t *testing.T) {
	var calls atomic.Int64
	exec := NewExecutor(nil)
	exec.SetTableGetter(func(name string) (*storage.TableSchema, error) {
		n := calls.Add(1)
		return &storage.TableSchema{
			Name: name,
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
				{Name: "v", Type: storage.TypeInt},
			},
		}, func() error { _ = n; return nil }()
	})

	f := exec.framePool.Get().(*VMFrame)
	f.executor = exec
	defer exec.releaseFrame(f)

	s1, err := f.getTableSchema("t_cache")
	if err != nil || s1 == nil {
		t.Fatalf("first getTableSchema failed: %v", err)
	}
	callsAfterFirst := calls.Load()
	s2, err := f.getTableSchema("t_cache")
	if err != nil || s2 != s1 {
		t.Fatalf("expected cached schema pointer, got s1=%p s2=%p err=%v", s1, s2, err)
	}
	if got := calls.Load(); got != callsAfterFirst {
		t.Fatalf("expected 0 extra GetTable calls on cache hit (before=%d, after=%d)", callsAfterFirst, got)
	}

	f.invalidateSchemaCache()
	s3, err := f.getTableSchema("t_cache")
	if err != nil || s3 == nil || s3 == s1 {
		t.Fatalf("expected fresh schema after invalidateSchemaCache, got s1=%p s3=%p err=%v", s1, s3, err)
	}
	if got := calls.Load(); got <= callsAfterFirst {
		t.Fatalf("expected additional GetTable call after invalidate (before=%d, after=%d)", callsAfterFirst, got)
	}
}

func TestVMFrame_ResolveTable_UsesHasTableWithoutCloning(t *testing.T) {
	var getTableCalls atomic.Int64
	var hasTableCalls atomic.Int64
	exec := NewExecutor(nil)
	exec.SetTableGetter(func(name string) (*storage.TableSchema, error) {
		getTableCalls.Add(1)
		return &storage.TableSchema{Name: name}, nil
	})
	exec.SetTableExists(func(name string) bool {
		hasTableCalls.Add(1)
		return name == "orders"
	})

	f := exec.framePool.Get().(*VMFrame)
	f.executor = exec
	defer exec.releaseFrame(f)

	if got := f.resolveTable("dbo.orders"); got != "orders" {
		t.Fatalf("expected 'orders', got %q", got)
	}
	if getTableCalls.Load() != 0 {
		t.Fatalf("expected 0 GetTable calls during resolveTable, got %d", getTableCalls.Load())
	}
	if hasTableCalls.Load() != 1 {
		t.Fatalf("expected 1 HasTable call, got %d", hasTableCalls.Load())
	}
}

func TestExecutor_SharedSchemaCache_VersionInvalidates(t *testing.T) {
	var ver atomic.Uint64
	ver.Store(1)
	var getTableCalls atomic.Int64

	exec := NewExecutor(nil)
	exec.SetSchemaVersionGetter(ver.Load)
	exec.SetTableExists(func(name string) bool { return name == "warehouse" })
	exec.SetTableGetter(func(name string) (*storage.TableSchema, error) {
		n := getTableCalls.Add(1)
		return &storage.TableSchema{Name: name, Columns: []storage.Column{{Name: "w_id", Type: storage.TypeInt, PrimaryKey: true}}}, func() error { _ = n; return nil }()
	})

	// Frame 1 populates shared cache
	f1 := exec.framePool.Get().(*VMFrame)
	f1.executor = exec
	s1, err := f1.getTableSchema("warehouse")
	exec.releaseFrame(f1)
	if err != nil || s1 == nil {
		t.Fatalf("f1 getTableSchema failed: %v", err)
	}

	// Frame 2 hits shared cache with 0 extra GetTable calls
	f2 := exec.framePool.Get().(*VMFrame)
	f2.executor = exec
	s2, err := f2.getTableSchema("warehouse")
	exec.releaseFrame(f2)
	if err != nil || s2 != s1 {
		t.Fatalf("expected shared schema hit across frames, got s1=%p s2=%p err=%v", s1, s2, err)
	}
	if getTableCalls.Load() != 1 {
		t.Fatalf("expected 1 GetTable call across 2 frames, got %d", getTableCalls.Load())
	}

	// DDL bumps SchemaVersion -> Frame 3 refreshes
	ver.Add(1)
	f3 := exec.framePool.Get().(*VMFrame)
	f3.executor = exec
	s3, err := f3.getTableSchema("warehouse")
	exec.releaseFrame(f3)
	if err != nil || s3 == nil || s3 == s1 {
		t.Fatalf("expected fresh schema after SchemaVersion bump, got s1=%p s3=%p err=%v", s1, s3, err)
	}
	if getTableCalls.Load() != 2 {
		t.Fatalf("expected 2 GetTable calls after version bump, got %d", getTableCalls.Load())
	}
}
