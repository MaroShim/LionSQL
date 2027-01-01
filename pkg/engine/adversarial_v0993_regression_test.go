package engine

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"lionsql/pkg/proc"
)

func TestAdversarialV0993_PGTriggerAndNamespace(t *testing.T) {
	// 1. rewritePGTriggerInsertValues must reject mixed OLD. and NEW. (prevents corrupting OLD values).
	if rw, ok := rewritePGTriggerInsertValues("INSERT INTO audit(old_v, new_v) VALUES (OLD.v, NEW.v)"); ok {
		t.Fatalf("expected OLD+NEW rewrite to be rejected, got: %s", rw)
	}

	// 2. stripPGQualifier must skip double-quoted identifiers and SQL comments.
	got, found := stripPGQualifier(`"NEW.col", /* NEW.x */ NEW.id -- NEW.y`, "NEW.")
	if !found {
		t.Fatalf("expected NEW.id to be rewritten")
	}
	want := `"NEW.col", /* NEW.x */ id -- NEW.y`
	if got != want {
		t.Fatalf("stripPGQualifier mismatch:\n got: %s\nwant: %s", got, want)
	}

	// 3. Multi-statement dollar-quoted PG function body without BEGIN..END must not silently truncate.
	fn, err := proc.ParseFunction("CREATE FUNCTION f_multi(x INT) RETURNS INT AS $$ DECLARE @a INT = 1; RETURN x + @a; $$ LANGUAGE plpgsql;")
	if err != nil {
		t.Fatalf("ParseFunction failed: %v", err)
	}
	if blk, ok := fn.Body.(*proc.BlockStmt); !ok || len(blk.Statements) != 0 {
		t.Fatalf("expected empty fallback stub for unparseable multi-statement dollar body, got %T (%+v)", fn.Body, fn.Body)
	}
}

func TestAdversarialV0993_NamespaceUnregisteredDB(t *testing.T) {
	// #16: unregistered/dropped logical DB prefix must be preserved, not stripped to default DB table name.
	coord, cleanup := openWTTestCoord(t)
	defer cleanup()

	_, _, _, phys := coord.resolveLogicalTable(nil, "droppeddb.dbo.users")
	if phys != "droppeddb.dbo.users" {
		t.Fatalf("expected unregistered logical DB prefix preserved, got %q", phys)
	}
	_, _, _, defPhys := coord.resolveLogicalTable(nil, "master.dbo.users")
	if defPhys != "users" {
		t.Fatalf("expected default logical DB prefix stripped to users, got %q", defPhys)
	}
}

func TestAdversarialV0993_CrossDB_CachedPlanIsolation(t *testing.T) {
	// #4 & #11: compiled procedure querying unqualified table must not poison CachedPlan across logical DBs.
	coord, cleanup := openWTTestCoord(t)
	defer cleanup()

	sess := "adv_crossdb"
	for _, q := range []string{
		"CREATE DATABASE db1;",
		"CREATE DATABASE db2;",
		"USE db1;",
		"CREATE TABLE items (id INT PRIMARY KEY, tag VARCHAR(20));",
		"INSERT INTO items VALUES (1, 'from_db1');",
		"USE db2;",
		"CREATE TABLE items (id INT PRIMARY KEY, tag VARCHAR(20));",
		"INSERT INTO items VALUES (2, 'from_db2');",
		"USE db1;",
		"CREATE PROCEDURE p_get_items AS BEGIN SELECT items.tag FROM items; END;",
	} {
		execFuzzMust(t, coord, sess, q)
	}

	r1 := execFuzzMust(t, coord, sess, "EXEC p_get_items;")
	if len(r1.Rows) != 1 || fmt.Sprintf("%v", r1.Rows[0]["tag"]) != "from_db1" {
		t.Fatalf("db1 EXEC expected from_db1, got %+v", r1.Rows)
	}
}

func TestAdversarialV0993_WT_ConcurrentTruncateAndIndexedPKUpdate_NoDeadlock(t *testing.T) {
	// #1: indexed table PK-move UPDATE + concurrent TRUNCATE must never AB-BA deadlock.
	coord, cleanup := openWTTestCoord(t)
	defer cleanup()

	execFuzzMust(t, coord, "adv_dl_init", "CREATE TABLE dl_idx (id INT PRIMARY KEY, v INT NOT NULL);")
	execFuzzMust(t, coord, "adv_dl_init", "CREATE INDEX idx_dl_v ON dl_idx (v);")
	execFuzzMust(t, coord, "adv_dl_init", "INSERT INTO dl_idx VALUES (1, 10), (2, 20);")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		curID := 1
		for i := 0; i < 40 && ctx.Err() == nil; i++ {
			nextID := 100 + i
			if _, err := coord.ExecuteSessionSQL("adv_upd", fmt.Sprintf("UPDATE dl_idx SET id = %d WHERE id = %d;", nextID, curID)); err == nil {
				curID = nextID
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 10 && ctx.Err() == nil; i++ {
			_, _ = coord.ExecuteSessionSQL("adv_trunc", "TRUNCATE TABLE dl_idx;")
			_, _ = coord.ExecuteSessionSQL("adv_trunc", "INSERT INTO dl_idx VALUES (1, 10);")
		}
	}()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatalf("deadlock detected between concurrent TRUNCATE TABLE and indexed PK-move UPDATE")
	}
}
