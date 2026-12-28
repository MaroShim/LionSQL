package engine

import (
	"context"
	"sync"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/proc"
	"lionsql/pkg/proc/runtime"
	"lionsql/pkg/storage/memengine"
)

func TestHigh_ClientSession_DatabaseAndSkipRowMaps_RaceFree(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	cs, err := coord.GetOrCreateSession("race_db_skip")
	if err != nil {
		t.Fatalf("GetOrCreateSession: %v", err)
	}
	cs.stateMu.Lock()
	cs.SkipRowMaps = true
	cs.stateMu.Unlock()
	prog, err := proc.Compile("CREATE PROCEDURE sp_noop AS BEGIN SELECT 1; END")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	exec := runtime.NewExecutor(runtime.NewPlanCache())

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			if i%2 == 0 {
				cs.SetDatabase("db_a")
			} else {
				cs.SetDatabase("db_b")
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			restore := cs.withoutSkipRowMaps()
			restore()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_, _, _ = cs.ExecuteProgram(context.Background(), prog, exec, map[string]any{}, eng, "sp_noop")
		}
	}()
	wg.Wait()
}

func TestHigh_PointLookup_RejectsInvalidProjectionQualifier(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "test_invalid_proj_qual"
	if _, err := coord.ExecuteSessionSQL(sessID, `CREATE TABLE "typeorm_smoke_items" ("id" INT PRIMARY KEY, "label" TEXT)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, `INSERT INTO "typeorm_smoke_items" ("id", "label") VALUES (1, 'ok')`); err != nil {
		t.Fatalf("insert: %v", err)
	}

	// Candidate parser must NOT match a bogus projection qualifier onto the fast-path.
	qBad := `SELECT "bogus_alias"."label" FROM "typeorm_smoke_items" "TypeormSmokeItem" WHERE "TypeormSmokeItem"."id" = 1`
	if cand := ParsePointLookupCandidate(qBad); cand != nil {
		t.Fatalf("expected ParsePointLookupCandidate to reject bogus projection qualifier, got %+v", cand)
	}

	// Valid alias qualifier must still match.
	qGood := `SELECT "TypeormSmokeItem"."label" AS "l" FROM "typeorm_smoke_items" "TypeormSmokeItem" WHERE "TypeormSmokeItem"."id" = 1`
	if cand := ParsePointLookupCandidate(qGood); cand == nil {
		t.Fatalf("expected ParsePointLookupCandidate to accept valid alias qualifier")
	}
}
