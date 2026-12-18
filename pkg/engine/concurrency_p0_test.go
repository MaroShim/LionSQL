package engine

import (
	"sync"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestReadOnlyAutocommitSelect_LexerLiteralSafety(t *testing.T) {
	if _, ok := isReadOnlyAutocommitSelect("SELECT 'FOR UPDATE'"); !ok {
		t.Fatalf("expected literal 'FOR UPDATE' to remain eligible for read-only fast path")
	}
	if _, ok := isReadOnlyAutocommitSelect("SELECT * FROM users FOR UPDATE"); ok {
		t.Fatalf("expected FOR UPDATE lock clause to bypass read-only fast path")
	}
	if _, ok := isReadOnlyAutocommitSelect("SELECT NEXTVAL('seq_id')"); ok {
		t.Fatalf("expected NEXTVAL() to bypass read-only fast path")
	}
	if _, ok := isReadOnlyAutocommitSelect("SELECT NEXT VALUE FOR seq_id"); ok {
		t.Fatalf("expected NEXT VALUE FOR to bypass read-only fast path")
	}
}

func TestSequence_AlterAndDumpSchemaDDL_RaceFree(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	if _, err := coord.ExecuteSQL("CREATE SEQUENCE seq_race START WITH 1 INCREMENT BY 1;"); err != nil {
		t.Fatalf("create sequence: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if j%2 == 0 {
					_, _ = coord.ExecuteSQL("ALTER SEQUENCE seq_race INCREMENT BY 2 CYCLE;")
				} else {
					_, _ = coord.ExecuteSQL("ALTER SEQUENCE seq_race INCREMENT BY 1 NO CYCLE;")
				}
				_, _ = coord.ExecuteSQL("SELECT NEXT VALUE FOR seq_race;")
				_, _ = cat.DumpSchemaDDL()
			}
		}(i)
	}
	wg.Wait()
}

func TestSessionFields_ConcurrentDialectAndLogicalDB_RaceFree(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	cs, err := coord.GetOrCreateSession("race_sess")
	if err != nil {
		t.Fatalf("GetOrCreateSession: %v", err)
	}
	defer coord.CloseSession("race_sess")

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if j%2 == 0 {
					coord.SetSessionDialect("race_sess", DialectPostgres)
					cs.SetDatabase("master")
				} else {
					coord.SetSessionDialect("race_sess", DialectTSQL)
					cs.SetDatabase("tempdb")
				}
				_ = cs.IsPostgres()
				_ = cs.IsTSQL()
				_ = coord.activeLogicalDB(cs)
				restore := cs.withoutSkipRowMaps()
				restore()
			}
		}(i)
	}
	wg.Wait()
}
