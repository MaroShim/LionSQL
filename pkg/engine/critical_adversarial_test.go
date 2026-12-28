package engine

import (
	"testing"

	"lionsql/pkg/auth"
	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestCritical_DDL_RBAC_Enforced(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	authSvc := auth.NewAuthService(auth.Config{DataDir: t.TempDir()})
	coord.SetAuthService(authSvc, true)

	if _, err := coord.ExecuteSessionSQL("admin_sess", "CREATE TABLE secret_tbl (id INT PRIMARY KEY, v INT)"); err != nil {
		t.Fatalf("admin create table: %v", err)
	}

	cs, err := coord.GetOrCreateSession("unpriv_sess")
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	cs.Mu.Lock()
	cs.User = "alice"
	cs.Mu.Unlock()

	for _, stmt := range []string{
		"DROP TABLE secret_tbl",
		"TRUNCATE TABLE secret_tbl",
		"CREATE INDEX idx_s ON secret_tbl(v)",
		"ALTER TABLE secret_tbl DROP COLUMN v",
	} {
		if _, err := coord.ExecuteSessionSQL("unpriv_sess", stmt); err == nil {
			t.Errorf("expected unprivileged user to be denied %q, but it succeeded", stmt)
		}
	}
}

func TestCritical_DropDatabase_NoCrossDatabaseCollision(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	setup := []string{
		"CREATE DATABASE a",
		"CREATE DATABASE a_b",
		"USE a",
		"CREATE TABLE t (id INT PRIMARY KEY)",
		"USE a_b",
		"CREATE TABLE t (id INT PRIMARY KEY, keep_me INT)",
		"INSERT INTO t VALUES (1, 99)",
		"USE master",
		"DROP DATABASE a",
		"USE a_b",
	}
	for _, stmt := range setup {
		if _, err := coord.ExecuteSessionSQL("sess_dropdb", stmt); err != nil {
			t.Fatalf("stmt %q failed: %v", stmt, err)
		}
	}

	res, err := coord.ExecuteSessionSQL("sess_dropdb", "SELECT keep_me FROM t WHERE id = 1")
	if err != nil {
		t.Fatalf("table in database a_b was damaged by DROP DATABASE a: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["keep_me"] != int64(99) {
		t.Fatalf("unexpected row in a_b.dbo.t: %+v", res.Rows)
	}
}

func TestCritical_PKBypassCache_NotPoisonedByShadowCatalog(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSessionSQL("s_a", "CREATE TABLE items (id INT PRIMARY KEY, name TEXT)"); err != nil {
		t.Fatalf("create items: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("s_a", "INSERT INTO items VALUES (1, 'one')"); err != nil {
		t.Fatalf("insert items: %v", err)
	}

	// Session A starts a transaction and registers an uncommitted schema override in ShadowCatalog.
	if _, err := coord.ExecuteSessionSQL("s_a", "BEGIN TRANSACTION"); err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	csA, err := coord.GetOrCreateSession("s_a")
	if err != nil {
		t.Fatalf("get s_a: %v", err)
	}
	baseSchema, err := eng.GetTable("items")
	if err != nil {
		t.Fatalf("get items schema: %v", err)
	}
	shadowSchema := baseSchema.Clone()
	shadowSchema.Columns = append(shadowSchema.Columns, storage.Column{Name: "secret_col", Type: storage.TypeInt})
	shadow := csA.GetShadowCatalog()
	if shadow == nil {
		t.Fatalf("expected active ShadowCatalog inside transaction")
	}
	shadow.MarkTableAltered(&shadowSchema)

	// Populate pkBypassCache path from Session A.
	if _, err := coord.ExecuteSessionSQL("s_a", "SELECT * FROM items WHERE id = 1"); err != nil {
		t.Fatalf("sess A select: %v", err)
	}

	// Session B must NOT see uncommitted secret_col.
	resB, err := coord.ExecuteSessionSQL("s_b", "SELECT * FROM items WHERE id = 1")
	if err != nil {
		t.Fatalf("sess B select: %v", err)
	}
	for _, col := range resB.Columns {
		if col == "secret_col" {
			t.Fatalf("Session B observed uncommitted column %q via poisoned pkBypassCache", col)
		}
	}

	_, _ = coord.ExecuteSessionSQL("s_a", "ROLLBACK")
}
