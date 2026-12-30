package engine

import (
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func setupTestCoordinatorWithSession(t *testing.T) (*Coordinator, string) {
	t.Helper()
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	sessID := "seq-test-session"
	return coord, sessID
}

func TestPostgresSequence_BasicNextVal(t *testing.T) {
	coord, sessID := setupTestCoordinatorWithSession(t)
	defer coord.Close()

	// Create sequence
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE SEQUENCE test_seq START WITH 1 INCREMENT BY 1;"); err != nil {
		t.Fatalf("CREATE SEQUENCE failed: %v", err)
	}

	// 1. nextval('test_seq')
	res, err := coord.ExecuteSessionSQL(sessID, "SELECT nextval('test_seq');")
	if err != nil {
		t.Fatalf("SELECT nextval failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["nextval"] != int64(1) {
		t.Fatalf("expected nextval 1, got %v", res.Rows)
	}

	// 2. nextval('test_seq'::regclass)
	res, err = coord.ExecuteSessionSQL(sessID, "SELECT nextval('test_seq'::regclass);")
	if err != nil {
		t.Fatalf("SELECT nextval with regclass failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["nextval"] != int64(2) {
		t.Fatalf("expected nextval 2, got %v", res.Rows)
	}

	// 3. nextval('"public"."test_seq"')
	res, err = coord.ExecuteSessionSQL(sessID, `SELECT nextval('"public"."test_seq"');`)
	if err != nil {
		t.Fatalf("SELECT nextval with schema quotes failed: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["nextval"] != int64(3) {
		t.Fatalf("expected nextval 3, got %v", res.Rows)
	}

	// 4. Non-existent sequence fails closed
	_, err = coord.ExecuteSessionSQL(sessID, "SELECT nextval('nonexistent_seq');")
	if err == nil {
		t.Fatalf("expected error for non-existent sequence, got nil")
	}
	if !strings.Contains(err.Error(), "relation \"nonexistent_seq\" does not exist") {
		t.Fatalf("expected relation does not exist error, got %v", err)
	}
}

func TestPostgresSequence_CurrValAndLastVal(t *testing.T) {
	coord, sessID := setupTestCoordinatorWithSession(t)
	defer coord.Close()

	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE SEQUENCE item_seq START WITH 10 INCREMENT BY 5;"); err != nil {
		t.Fatalf("CREATE SEQUENCE failed: %v", err)
	}

	// 1. currval before nextval in session must fail with 55000
	_, err := coord.ExecuteSessionSQL(sessID, "SELECT currval('item_seq');")
	if err == nil {
		t.Fatalf("expected error for currval before nextval, got nil")
	}
	if !strings.Contains(err.Error(), "currval of sequence \"item_seq\" is not yet defined in this session") {
		t.Fatalf("expected undefined session currval error, got %v", err)
	}

	// 2. lastval before nextval in session must fail with 55000
	_, err = coord.ExecuteSessionSQL(sessID, "SELECT lastval();")
	if err == nil {
		t.Fatalf("expected error for lastval before nextval, got nil")
	}
	if !strings.Contains(err.Error(), "lastval is not yet defined in this session") {
		t.Fatalf("expected undefined session lastval error, got %v", err)
	}

	// 3. Advance with nextval
	res, err := coord.ExecuteSessionSQL(sessID, "SELECT nextval('item_seq');")
	if err != nil {
		t.Fatalf("nextval failed: %v", err)
	}
	if res.Rows[0]["nextval"] != int64(10) {
		t.Fatalf("expected nextval 10, got %v", res.Rows[0]["nextval"])
	}

	// 4. currval now returns 10 without advancing
	res, err = coord.ExecuteSessionSQL(sessID, "SELECT currval('item_seq');")
	if err != nil {
		t.Fatalf("currval failed: %v", err)
	}
	if res.Rows[0]["currval"] != int64(10) {
		t.Fatalf("expected currval 10, got %v", res.Rows[0]["currval"])
	}

	// 5. lastval returns 10
	res, err = coord.ExecuteSessionSQL(sessID, "SELECT lastval();")
	if err != nil {
		t.Fatalf("lastval failed: %v", err)
	}
	if res.Rows[0]["lastval"] != int64(10) {
		t.Fatalf("expected lastval 10, got %v", res.Rows[0]["lastval"])
	}

	// 6. Advance again
	res, err = coord.ExecuteSessionSQL(sessID, "SELECT nextval('item_seq');")
	if err != nil {
		t.Fatalf("nextval second failed: %v", err)
	}
	if res.Rows[0]["nextval"] != int64(15) {
		t.Fatalf("expected nextval 15, got %v", res.Rows[0]["nextval"])
	}

	res, err = coord.ExecuteSessionSQL(sessID, "SELECT currval('item_seq');")
	if err != nil {
		t.Fatalf("currval failed: %v", err)
	}
	if res.Rows[0]["currval"] != int64(15) {
		t.Fatalf("expected currval 15, got %v", res.Rows[0]["currval"])
	}

	res, err = coord.ExecuteSessionSQL(sessID, "SELECT lastval();")
	if err != nil {
		t.Fatalf("lastval failed: %v", err)
	}
	if res.Rows[0]["lastval"] != int64(15) {
		t.Fatalf("expected lastval 15, got %v", res.Rows[0]["lastval"])
	}
}

func TestPostgresSequence_SessionIsolation(t *testing.T) {
	coord, sess1 := setupTestCoordinatorWithSession(t)
	defer coord.Close()

	sess2 := "seq-test-session-2"

	if _, err := coord.ExecuteSessionSQL(sess1, "CREATE SEQUENCE iso_seq START WITH 1 INCREMENT BY 1;"); err != nil {
		t.Fatalf("CREATE SEQUENCE failed: %v", err)
	}

	// Sess1 calls nextval -> returns 1
	res, err := coord.ExecuteSessionSQL(sess1, "SELECT nextval('iso_seq');")
	if err != nil || res.Rows[0]["nextval"] != int64(1) {
		t.Fatalf("sess1 nextval failed: %v", err)
	}

	// Sess1 currval is 1
	res, err = coord.ExecuteSessionSQL(sess1, "SELECT currval('iso_seq');")
	if err != nil || res.Rows[0]["currval"] != int64(1) {
		t.Fatalf("sess1 currval failed: %v", err)
	}

	// Sess2 currval is still undefined!
	_, err = coord.ExecuteSessionSQL(sess2, "SELECT currval('iso_seq');")
	if err == nil {
		t.Fatalf("expected sess2 currval to fail before calling nextval in sess2")
	}

	// Sess2 calls nextval -> returns 2
	res, err = coord.ExecuteSessionSQL(sess2, "SELECT nextval('iso_seq');")
	if err != nil || res.Rows[0]["nextval"] != int64(2) {
		t.Fatalf("sess2 nextval failed: %v", err)
	}

	// Sess2 currval is 2
	res, err = coord.ExecuteSessionSQL(sess2, "SELECT currval('iso_seq');")
	if err != nil || res.Rows[0]["currval"] != int64(2) {
		t.Fatalf("sess2 currval failed: %v", err)
	}

	// Sess1 currval is still 1! (Session isolation guaranteed)
	res, err = coord.ExecuteSessionSQL(sess1, "SELECT currval('iso_seq');")
	if err != nil || res.Rows[0]["currval"] != int64(1) {
		t.Fatalf("sess1 currval expected 1, got %v", res.Rows[0]["currval"])
	}
}

func TestPostgresSequence_SetVal(t *testing.T) {
	coord, sessID := setupTestCoordinatorWithSession(t)
	defer coord.Close()

	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE SEQUENCE set_seq START WITH 1 INCREMENT BY 1;"); err != nil {
		t.Fatalf("CREATE SEQUENCE failed: %v", err)
	}

	// 1. setval with default is_called=true
	res, err := coord.ExecuteSessionSQL(sessID, "SELECT setval('set_seq', 50);")
	if err != nil {
		t.Fatalf("setval failed: %v", err)
	}
	if res.Rows[0]["setval"] != int64(50) {
		t.Fatalf("expected setval 50, got %v", res.Rows[0]["setval"])
	}

	// currval reflects 50
	res, err = coord.ExecuteSessionSQL(sessID, "SELECT currval('set_seq');")
	if err != nil || res.Rows[0]["currval"] != int64(50) {
		t.Fatalf("expected currval 50, got %v", res.Rows[0]["currval"])
	}

	// next nextval advances to 51
	res, err = coord.ExecuteSessionSQL(sessID, "SELECT nextval('set_seq');")
	if err != nil || res.Rows[0]["nextval"] != int64(51) {
		t.Fatalf("expected nextval 51, got %v", res.Rows[0]["nextval"])
	}

	// 2. setval with is_called=false
	res, err = coord.ExecuteSessionSQL(sessID, "SELECT setval('set_seq', 100, false);")
	if err != nil {
		t.Fatalf("setval false failed: %v", err)
	}
	if res.Rows[0]["setval"] != int64(100) {
		t.Fatalf("expected setval 100, got %v", res.Rows[0]["setval"])
	}

	// next nextval returns 100 without advancing!
	res, err = coord.ExecuteSessionSQL(sessID, "SELECT nextval('set_seq');")
	if err != nil || res.Rows[0]["nextval"] != int64(100) {
		t.Fatalf("expected nextval 100, got %v", res.Rows[0]["nextval"])
	}

	// subsequent nextval advances to 101
	res, err = coord.ExecuteSessionSQL(sessID, "SELECT nextval('set_seq');")
	if err != nil || res.Rows[0]["nextval"] != int64(101) {
		t.Fatalf("expected nextval 101, got %v", res.Rows[0]["nextval"])
	}
}

func TestPostgresSequence_SerialColumnDesugaring(t *testing.T) {
	coord, sessID := setupTestCoordinatorWithSession(t)
	defer coord.Close()

	// 1. Create table with SERIAL PRIMARY KEY
	createSQL := "CREATE TABLE products (id SERIAL PRIMARY KEY, name VARCHAR(50) NOT NULL, price INT NOT NULL);"
	if _, err := coord.ExecuteSessionSQL(sessID, createSQL); err != nil {
		t.Fatalf("CREATE TABLE with SERIAL failed: %v", err)
	}

	// 2. Verify sequence was created automatically in catalog
	seq, err := coord.catalog.GetSequence("products_id_seq")
	if err != nil || seq == nil {
		t.Fatalf("expected auto sequence 'products_id_seq' to exist in catalog, got err: %v", err)
	}

	// 3. Insert rows without specifying id
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO products (name, price) VALUES ('MacBook Pro', 2500);"); err != nil {
		t.Fatalf("INSERT 1 failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO products (name, price) VALUES ('iPhone 16', 1200);"); err != nil {
		t.Fatalf("INSERT 2 failed: %v", err)
	}

	// 4. Verify IDs auto-incremented
	res, err := coord.ExecuteSessionSQL(sessID, "SELECT id, name FROM products ORDER BY id;")
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(res.Rows))
	}
	if res.Rows[0]["id"] != int64(1) || res.Rows[1]["id"] != int64(2) {
		t.Fatalf("expected IDs 1 and 2, got %v, %v", res.Rows[0]["id"], res.Rows[1]["id"])
	}

	// 5. Verify currval and lastval reflect 2
	res, err = coord.ExecuteSessionSQL(sessID, "SELECT currval('products_id_seq');")
	if err != nil {
		t.Fatalf("currval failed: %v", err)
	}
	if len(res.Rows) == 0 || res.Rows[0]["currval"] != int64(2) {
		t.Fatalf("expected currval 2, got %v", res.Rows)
	}

	res, err = coord.ExecuteSessionSQL(sessID, "SELECT lastval();")
	if err != nil {
		t.Fatalf("lastval failed: %v", err)
	}
	if len(res.Rows) == 0 || res.Rows[0]["lastval"] != int64(2) {
		t.Fatalf("expected lastval 2, got %v", res.Rows)
	}

	// 6. Insert with explicit DEFAULT
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO products (id, name, price) VALUES (DEFAULT, 'iPad Air', 800);"); err != nil {
		t.Fatalf("INSERT with DEFAULT failed: %v", err)
	}

	res, err = coord.ExecuteSessionSQL(sessID, "SELECT currval('products_id_seq');")
	if err != nil {
		t.Fatalf("currval 3 failed: %v", err)
	}
	if len(res.Rows) == 0 || res.Rows[0]["currval"] != int64(3) {
		t.Fatalf("expected currval 3, got %v", res.Rows)
	}

	// 7. DROP TABLE drops the owned serial sequence
	if _, err := coord.ExecuteSessionSQL(sessID, "DROP TABLE products;"); err != nil {
		t.Fatalf("DROP TABLE failed: %v", err)
	}

	if _, err := coord.catalog.GetSequence("products_id_seq"); err == nil {
		t.Fatalf("expected products_id_seq to be dropped when table was dropped")
	}
}

func TestPostgresSequence_BigSerialAndSmallSerial(t *testing.T) {
	coord, sessID := setupTestCoordinatorWithSession(t)
	defer coord.Close()

	// BIGSERIAL
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE big_items (id BIGSERIAL PRIMARY KEY, tag VARCHAR(20));"); err != nil {
		t.Fatalf("CREATE TABLE with BIGSERIAL failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO big_items (tag) VALUES ('alpha');"); err != nil {
		t.Fatalf("INSERT big_items failed: %v", err)
	}
	res, err := coord.ExecuteSessionSQL(sessID, "SELECT currval('big_items_id_seq');")
	if err != nil || res.Rows[0]["currval"] != int64(1) {
		t.Fatalf("expected currval 1 for big_items, got %v", res.Rows)
	}

	// SMALLSERIAL
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE small_items (id SMALLSERIAL PRIMARY KEY, tag VARCHAR(20));"); err != nil {
		t.Fatalf("CREATE TABLE with SMALLSERIAL failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO small_items (tag) VALUES ('beta');"); err != nil {
		t.Fatalf("INSERT small_items failed: %v", err)
	}
	res, err = coord.ExecuteSessionSQL(sessID, "SELECT currval('small_items_id_seq');")
	if err != nil || res.Rows[0]["currval"] != int64(1) {
		t.Fatalf("expected currval 1 for small_items, got %v", res.Rows)
	}
}

func TestPostgresSequence_PgGetSerialSequenceAndNestedSetval(t *testing.T) {
	coord, sessID := setupTestCoordinatorWithSession(t)
	defer coord.Close()

	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE qe_old (id SERIAL PRIMARY KEY, label VARCHAR(20));"); err != nil {
		t.Fatalf("CREATE TABLE qe_old failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO qe_old (label) VALUES ('a'), ('b');"); err != nil {
		t.Fatalf("INSERT qe_old failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE qe_new (LIKE qe_old INCLUDING ALL);"); err != nil {
		t.Fatalf("CREATE TABLE qe_new LIKE failed: %v", err)
	}
	res, err := coord.ExecuteSessionSQL(sessID, "SELECT setval(pg_get_serial_sequence('qe_new', 'id'), nextval(pg_get_serial_sequence('qe_old', 'id')));")
	if err != nil {
		t.Fatalf("nested setval(pg_get_serial_sequence) failed: %v", err)
	}
	if len(res.Rows) == 0 || res.Rows[0]["setval"] != int64(3) {
		t.Fatalf("expected setval 3, got %v", res.Rows)
	}
}

func TestPGGetSerialSequence_InBuiltinExpr(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "test_pg_serial_seq_builtin"
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE qe_mb (id SERIAL PRIMARY KEY, label VARCHAR(20));"); err != nil {
		t.Fatalf("CREATE TABLE qe_mb failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO qe_mb (label) VALUES ('a'), ('b'), ('c');"); err != nil {
		t.Fatalf("INSERT qe_mb failed: %v", err)
	}
	res, err := coord.ExecuteSessionSQL(sessID, "SELECT setval(pg_get_serial_sequence('qe_mb', 'id'), (SELECT COALESCE(MAX(id), 1) FROM qe_mb));")
	if err != nil {
		t.Fatalf("setval(pg_get_serial_sequence, subquery) failed: %v", err)
	}
	if len(res.Rows) == 0 {
		t.Fatalf("expected 1 row from setval, got 0")
	}
}
