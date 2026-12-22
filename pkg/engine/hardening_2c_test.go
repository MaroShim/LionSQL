package engine

import (
	"context"
	"fmt"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestPreparedPointLookup_SchemaVersionInvalidation(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL("CREATE TABLE pl_inv (id INT PRIMARY KEY, name VARCHAR(50), secret VARCHAR(50));"); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := coord.ExecuteSQL("INSERT INTO pl_inv VALUES (1, 'alice', 's1');"); err != nil {
		t.Fatalf("INSERT: %v", err)
	}

	sch, err := eng.GetTable("pl_inv")
	if err != nil {
		t.Fatalf("GetTable: %v", err)
	}
	plan := &PreparedPlan{
		Tier:          PlanTierPointLookup,
		SchemaVersion: coord.SchemaVersion(),
		PointLookup: &PreparedPointLookupPlan{
			TableName:   "pl_inv",
			Schema:      sch,
			ParamIndex:  0,
			Projections: []string{"id", "secret"},
		},
	}

	_, handled, err := coord.ExecutePreparedNonVDBEPlan("default", plan, nil, []storage.Value{storage.IntValue(1)}, nil)
	if err != nil || !handled {
		t.Fatalf("expected initial point lookup to be handled cleanly, handled=%v err=%v", handled, err)
	}

	if _, err := coord.ExecuteSQL("ALTER TABLE pl_inv DROP COLUMN secret;"); err != nil {
		t.Fatalf("ALTER TABLE DROP COLUMN: %v", err)
	}

	_, handled, _ = coord.ExecutePreparedNonVDBEPlan("default", plan, nil, []storage.Value{storage.IntValue(1)}, nil)
	if handled {
		t.Fatal("expected PlanTierPointLookup to be invalidated (handled=false) after SchemaVersion changed")
	}
}

func TestSpPrepare_HandleNoCollisionAndSyntaxError(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL("CREATE TABLE sp_tbl (id INT PRIMARY KEY, v INT);"); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := coord.ExecuteSQL("INSERT INTO sp_tbl VALUES (1, 100);"); err != nil {
		t.Fatalf("INSERT: %v", err)
	}

	const sess = "sp_prep_sess"
	if _, err := coord.ExecuteSessionSQLContext(context.Background(), sess, "DECLARE @h1 INT; EXEC sp_prepare @h1 OUT, '@p INT', 'SELECT id, v FROM sp_tbl WHERE id = @p';"); err != nil {
		t.Fatalf("sp_prepare 1: %v", err)
	}
	if _, err := coord.ExecuteSessionSQLContext(context.Background(), sess, "DECLARE @h2 INT; EXEC sp_prepare @h2 OUT, '@p INT', 'SELECT id, v FROM sp_tbl WHERE id = @p';"); err != nil {
		t.Fatalf("sp_prepare 2: %v", err)
	}
	if _, err := coord.ExecuteSessionSQLContext(context.Background(), sess, "EXEC sp_unprepare 1;"); err != nil {
		t.Fatalf("sp_unprepare 1: %v", err)
	}
	if _, err := coord.ExecuteSessionSQLContext(context.Background(), sess, "DECLARE @h3 INT; EXEC sp_prepare @h3 OUT, '@p INT', 'SELECT id, v FROM sp_tbl WHERE id = @p';"); err != nil {
		t.Fatalf("sp_prepare 3: %v", err)
	}

	cs := coord.GetSession(sess)
	if cs == nil {
		t.Fatal("expected session")
	}
	cs.Mu.Lock()
	h3Val := cs.Vars["@h3"]
	_, hasH2 := cs.PreparedStmts["2"]
	_, hasH3 := cs.PreparedStmts["3"]
	cs.Mu.Unlock()

	if fmt.Sprintf("%v", h3Val) != "3" || !hasH2 || !hasH3 {
		t.Fatalf("expected handle 3 without colliding with handle 2, got @h3=%v hasH2=%v hasH3=%v", h3Val, hasH2, hasH3)
	}

	if _, err := coord.ExecuteSessionSQLContext(context.Background(), sess, "DECLARE @herr INT; EXEC sp_prepare @herr OUT, '', 'SELEC * FORM broken_sql';"); err == nil {
		t.Fatal("expected sp_prepare to return syntax/compile error on invalid SQL")
	}
}

func TestCursor_ReopenWithSkipRowMaps(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL("CREATE TABLE cur_tbl (id INT PRIMARY KEY, name VARCHAR(50));"); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := coord.ExecuteSQL("INSERT INTO cur_tbl VALUES (1, 'a'), (2, 'b');"); err != nil {
		t.Fatalf("INSERT: %v", err)
	}

	const sess = "cur_skip_sess"
	cs, err := coord.GetOrCreateSession(sess)
	if err != nil {
		t.Fatalf("GetOrCreateSession: %v", err)
	}
	cs.Mu.Lock()
	cs.SkipRowMaps = true
	cs.Mu.Unlock()

	execMust(t, coord, sess, "DECLARE c_test CURSOR FOR SELECT id, name FROM cur_tbl ORDER BY id;")
	execMust(t, coord, sess, "OPEN c_test;")
	res1, err := coord.ExecuteSessionSQLContext(context.Background(), sess, "FETCH NEXT FROM c_test;")
	if err != nil || len(res1.Rows) != 1 || res1.Rows[0]["name"] != "a" {
		t.Fatalf("1st FETCH failed: res=%+v err=%v", res1, err)
	}
	execMust(t, coord, sess, "CLOSE c_test;")
	execMust(t, coord, sess, "OPEN c_test;")
	res2, err := coord.ExecuteSessionSQLContext(context.Background(), sess, "FETCH NEXT FROM c_test;")
	if err != nil || len(res2.Rows) != 1 || res2.Rows[0]["name"] != "a" {
		t.Fatalf("2nd FETCH after reopen with SkipRowMaps=true failed: res=%+v err=%v", res2, err)
	}
}
