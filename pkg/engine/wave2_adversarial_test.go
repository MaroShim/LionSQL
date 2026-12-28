package engine

import (
	"testing"

	"lionsql/pkg/auth"
	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestWave2_CloseDefaultSession_RemainsUsable(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	coord.CloseSession("default")
	res, err := coord.ExecuteSessionSQL("default", "SELECT 1 AS ok")
	if err != nil {
		t.Fatalf("expected default session to remain usable after CloseSession, got: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(res.Rows))
	}
}

func TestWave2_IsParamMarker_RejectsCompoundExpr(t *testing.T) {
	if !isParamMarker("@p1") || !isParamMarker("$1") || !isParamMarker("?") {
		t.Fatalf("expected valid param markers to be accepted")
	}
	for _, bad := range []string{"@p1 + 1", "@p1 OPTION (RECOMPILE)", "@"} {
		if isParamMarker(bad) {
			t.Fatalf("expected malformed param marker %q to be rejected", bad)
		}
	}
}

func TestWave2_GrantRevoke_LogicalDatabaseResolution(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	authSvc := auth.NewAuthService(auth.Config{DataDir: t.TempDir()})
	if _, err := authSvc.CreateLogin("alice", "pw"); err != nil {
		t.Fatalf("create login: %v", err)
	}
	if _, err := authSvc.CreateUser("alice", "alice"); err != nil {
		t.Fatalf("create user: %v", err)
	}
	coord.SetAuthService(authSvc, true)

	for _, stmt := range []string{
		"CREATE DATABASE salesdb",
		"USE salesdb",
		"CREATE TABLE orders (id INT PRIMARY KEY)",
		"GRANT SELECT ON orders TO alice",
	} {
		if _, err := coord.ExecuteSessionSQL("admin_sess", stmt); err != nil {
			t.Fatalf("stmt %q failed: %v", stmt, err)
		}
	}

	// Verify grant was applied to the logical composite table name, not master's "orders".
	if ok, err := authSvc.HasTablePermission("alice", "__db_salesdb_dbo_orders", auth.PrivSelect); err != nil || !ok {
		t.Fatalf("expected SELECT grant on __db_salesdb_dbo_orders for alice (ok=%v, err=%v)", ok, err)
	}
	if ok, err := authSvc.HasTablePermission("alice", "orders", auth.PrivSelect); err != nil || ok {
		t.Fatalf("did not expect SELECT grant on master's orders table for alice (ok=%v, err=%v)", ok, err)
	}
}
