package engine

import (
	"context"
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func newSynonymTestCoord(t *testing.T) (*Coordinator, func()) {
	t.Helper()
	eng := memengine.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("memengine.Open failed: %v", err)
	}
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	coord.SetSessionDialect("syn_sess", DialectTSQL)
	return coord, func() {
		coord.Close()
		_ = eng.Close()
	}
}

func TestSynonym_CRUD_Join_And_Drop(t *testing.T) {
	coord, cleanup := newSynonymTestCoord(t)
	defer cleanup()

	ctx := context.Background()
	sess := "syn_sess"

	for _, sql := range []string{
		"CREATE TABLE users (id INT PRIMARY KEY, name VARCHAR(64));",
		"CREATE TABLE orders (id INT PRIMARY KEY, user_id INT, amount INT);",
		"CREATE SYNONYM s_users FOR users;",
		"CREATE SYNONYM dbo.s_orders FOR dbo.orders;",
	} {
		if _, err := coord.ExecuteSessionSQLContext(ctx, sess, sql); err != nil {
			t.Fatalf("setup %q failed: %v", sql, err)
		}
	}

	// Duplicate CREATE SYNONYM must fail.
	if _, err := coord.ExecuteSessionSQLContext(ctx, sess, "CREATE SYNONYM s_users FOR users;"); err == nil {
		t.Fatalf("expected error on duplicate CREATE SYNONYM")
	}

	// DML via synonyms (INSERT, UPDATE, DELETE, SELECT, JOIN)
	for _, sql := range []string{
		"INSERT INTO s_users VALUES (1, 'Alice'), (2, 'Bob');",
		"INSERT INTO s_orders VALUES (10, 1, 100), (20, 2, 250);",
		"UPDATE s_users SET name = 'Alice2' WHERE id = 1;",
		"DELETE FROM s_orders WHERE id = 20;",
	} {
		if _, err := coord.ExecuteSessionSQLContext(ctx, sess, sql); err != nil {
			t.Fatalf("dml %q failed: %v", sql, err)
		}
	}

	res, err := coord.ExecuteSessionSQLContext(ctx, sess, "SELECT u.name, o.amount FROM s_users u JOIN s_orders o ON u.id = o.user_id ORDER BY u.id;")
	if err != nil {
		t.Fatalf("join via synonyms failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["name"] != "Alice2" {
		t.Fatalf("unexpected join result via synonyms: %+v", res.Rows)
	}

	// DROP TABLE on a synonym must NOT drop the underlying base table.
	if _, err := coord.ExecuteSessionSQLContext(ctx, sess, "DROP TABLE s_users;"); err == nil {
		t.Fatalf("expected DROP TABLE on synonym to fail")
	}

	// sys.synonyms virtual catalog view must list active synonyms.
	sysRes, err := coord.ExecuteSessionSQLContext(ctx, sess, "SELECT name, type, type_desc, base_object_name FROM sys.synonyms ORDER BY name;")
	if err != nil {
		t.Fatalf("sys.synonyms query failed: %v", err)
	}
	if len(sysRes.Rows) != 2 {
		t.Fatalf("expected 2 rows in sys.synonyms, got %d (%+v)", len(sysRes.Rows), sysRes.Rows)
	}
	if sysRes.Rows[0]["type"] != "SN" || sysRes.Rows[0]["type_desc"] != "SYNONYM" {
		t.Fatalf("unexpected sys.synonyms metadata: %+v", sysRes.Rows[0])
	}

	// DROP SYNONYM and DROP SYNONYM IF EXISTS
	if _, err := coord.ExecuteSessionSQLContext(ctx, sess, "DROP SYNONYM s_users;"); err != nil {
		t.Fatalf("DROP SYNONYM failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQLContext(ctx, sess, "DROP SYNONYM IF EXISTS s_users;"); err != nil {
		t.Fatalf("DROP SYNONYM IF EXISTS failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQLContext(ctx, sess, "DROP SYNONYM nonexistent_syn;"); err == nil {
		t.Fatalf("expected DROP SYNONYM on nonexistent synonym to fail")
	}

	// After dropping synonym, querying s_users fails, while base table users is intact.
	if _, err := coord.ExecuteSessionSQLContext(ctx, sess, "SELECT * FROM s_users;"); err == nil {
		t.Fatalf("expected error querying dropped synonym")
	}
	baseRes, err := coord.ExecuteSessionSQLContext(ctx, sess, "SELECT name FROM users WHERE id = 1;")
	if err != nil || len(baseRes.Rows) != 1 || baseRes.Rows[0]["name"] != "Alice2" {
		t.Fatalf("expected base table users intact, got err=%v rows=%+v", err, baseRes.Rows)
	}
}

func TestSynonym_Procedure_Sequence_And_NoChaining(t *testing.T) {
	coord, cleanup := newSynonymTestCoord(t)
	defer cleanup()

	ctx := context.Background()
	sess := "syn_sess"

	for _, sql := range []string{
		"CREATE TABLE syn_log (id INT PRIMARY KEY, val INT);",
		"CREATE PROCEDURE sp_insert_log @id INT, @val INT AS BEGIN INSERT INTO syn_log VALUES (@id, @val); END;",
		"CREATE SYNONYM s_proc FOR sp_insert_log;",
		"CREATE SEQUENCE seq_syn START WITH 100 INCREMENT BY 1;",
		"CREATE SYNONYM s_seq FOR seq_syn;",
		"CREATE SYNONYM s_tbl FOR syn_log;",
		"CREATE SYNONYM s_chain FOR s_tbl;",
	} {
		if _, err := coord.ExecuteSessionSQLContext(ctx, sess, sql); err != nil {
			t.Fatalf("setup %q failed: %v", sql, err)
		}
	}

	if _, err := coord.ExecuteSessionSQLContext(ctx, sess, "EXEC s_proc @id = 1, @val = 777;"); err != nil {
		t.Fatalf("EXEC via synonym failed: %v", err)
	}
	res, err := coord.ExecuteSessionSQLContext(ctx, sess, "SELECT val FROM s_tbl WHERE id = 1;")
	if err != nil {
		t.Fatalf("SELECT via s_tbl failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row via s_tbl, got %+v", res.Rows)
	}

	seqRes, err := coord.ExecuteSessionSQLContext(ctx, sess, "SELECT NEXT VALUE FOR s_seq AS next_id;")
	if err != nil {
		t.Fatalf("NEXT VALUE FOR synonym failed: %v", err)
	}
	if len(seqRes.Rows) != 1 {
		t.Fatalf("expected 1 row from NEXT VALUE FOR synonym, got %+v", seqRes.Rows)
	}

	// Synonym chaining (s_chain -> s_tbl) must fail closed.
	if _, err := coord.ExecuteSessionSQLContext(ctx, sess, "SELECT * FROM s_chain;"); err == nil {
		t.Fatalf("expected synonym chaining error for s_chain -> s_tbl")
	} else if !strings.Contains(strings.ToLower(err.Error()), "chain") {
		t.Fatalf("expected chaining diagnostic error, got: %v", err)
	}
}

func TestSynonym_Persistence_And_DumpSchema(t *testing.T) {
	dir := t.TempDir()
	eng1 := memengine.New()
	if err := eng1.Open(dir); err != nil {
		t.Fatalf("Open 1 failed: %v", err)
	}
	cat1 := catalog.New(eng1)
	if err := cat1.SetPersistenceDir(dir); err != nil {
		t.Fatalf("cat1.SetPersistenceDir failed: %v", err)
	}
	coord1 := NewCoordinator(cat1, eng1, DefaultConfig())
	if _, err := coord1.ExecuteSessionSQL("syn_sess", "CREATE TABLE items (id INT PRIMARY KEY);"); err != nil {
		t.Fatal(err)
	}
	if _, err := coord1.ExecuteSessionSQL("syn_sess", "CREATE SYNONYM s_items FOR items;"); err != nil {
		t.Fatal(err)
	}
	ddl, err := cat1.DumpSchemaDDL()
	if err != nil {
		t.Fatalf("cat1.DumpSchemaDDL failed: %v", err)
	}
	if !strings.Contains(ddl, "CREATE SYNONYM") || !strings.Contains(ddl, "s_items") {
		t.Fatalf("expected CREATE SYNONYM in DumpSchemaDDL, got:\n%s", ddl)
	}
	coord1.Close()
	_ = eng1.Close()

	// Reopen and verify synonym survived restart.
	eng2 := memengine.New()
	if err := eng2.Open(dir); err != nil {
		t.Fatalf("Open 2 failed: %v", err)
	}
	defer eng2.Close()
	cat2 := catalog.New(eng2)
	if err := cat2.SetPersistenceDir(dir); err != nil {
		t.Fatalf("cat2.SetPersistenceDir failed: %v", err)
	}
	coord2 := NewCoordinator(cat2, eng2, DefaultConfig())
	defer coord2.Close()

	if _, err := coord2.ExecuteSessionSQL("syn_sess", "INSERT INTO s_items VALUES (42);"); err != nil {
		t.Fatalf("INSERT via persisted synonym failed: %v", err)
	}
	res, err := coord2.ExecuteSessionSQL("syn_sess", "SELECT id FROM s_items;")
	if err != nil || len(res.Rows) != 1 {
		t.Fatalf("SELECT via persisted synonym failed: err=%v rows=%+v", err, res.Rows)
	}
}
