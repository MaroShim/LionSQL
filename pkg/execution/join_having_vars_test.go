package execution_test

import (
	"context"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/execution"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestArena_NewSubArena_CascadeReset(t *testing.T) {
	parent := storage.NewArena()
	sub1 := parent.NewSubArena()
	sub2 := parent.NewSubArena()

	s1 := sub1.AllocAnySlice(8)
	s2 := sub2.AllocAnySlice(8)
	s1[0] = "a"
	s2[0] = "b"

	if sub1.TotalAllocated() == 0 || sub2.TotalAllocated() == 0 {
		t.Fatalf("expected sub-arenas to track allocations")
	}
	parent.Release()
	if sub1.TotalAllocated() != 0 || sub2.TotalAllocated() != 0 {
		t.Fatalf("expected parent.Release() to reset sub-arenas, got %d, %d", sub1.TotalAllocated(), sub2.TotalAllocated())
	}
}

func TestHashJoinAndHaving_SessionVarsBinding(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer coord.Close()

	ddls := []string{
		`CREATE TABLE hj_a (id INT PRIMARY KEY, grp INT NOT NULL);`,
		`CREATE TABLE hj_b (id INT PRIMARY KEY, a_id INT NOT NULL, score INT NOT NULL);`,
		`INSERT INTO hj_a VALUES (1, 10), (2, 10), (3, 20);`,
		`INSERT INTO hj_b VALUES (1, 1, 50), (2, 2, 150), (3, 3, 200);`,
	}
	for _, q := range ddls {
		if _, err := coord.ExecuteSQL(q); err != nil {
			t.Fatalf("setup %q failed: %v", q, err)
		}
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()
	tx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer tx.Rollback()

	schA, _ := eng.GetTable("hj_a")
	schB, _ := eng.GetTable("hj_b")

	// 1. HashJoinIterator joinFilter with @min_score sessionVar
	scanA := execution.NewSeqScanIterator(tx, "hj_a", "a", schA)
	scanB := execution.NewSeqScanIterator(tx, "hj_b", "b", schB)
	hj := execution.NewHashJoinIterator(scanA, scanB, "INNER", "a.id", "b.a_id")
	hj.SetJoinFilter("b.score >= @min_score")
	hj.SetSessionVars(map[string]any{"@min_score": int64(100)})

	ctx := context.Background()
	if err := hj.Open(ctx); err != nil {
		t.Fatalf("HashJoin.Open: %v", err)
	}
	defer hj.Close()

	var matched int
	for {
		_, err := hj.Next(ctx)
		if err != nil {
			break
		}
		matched++
	}
	if matched != 2 {
		t.Fatalf("expected 2 rows matching b.score >= @min_score(100), got %d", matched)
	}

	// 2. AggregateIterator HAVING with @min_sum sessionVar
	scanB2 := execution.NewSeqScanIterator(tx, "hj_b", "b", schB)
	agg := execution.NewAggregateIterator(scanB2, []string{"b.a_id"}, []string{"b.a_id", "SUM(b.score) AS total"}, "SUM(b.score) >= @min_sum")
	agg.SetSessionVars(map[string]any{"@min_sum": int64(160)})
	if err := agg.Open(ctx); err != nil {
		t.Fatalf("Aggregate.Open: %v", err)
	}
	defer agg.Close()

	var aggCount int
	for {
		_, err := agg.Next(ctx)
		if err != nil {
			break
		}
		aggCount++
	}
	if aggCount != 1 {
		t.Fatalf("expected 1 group matching HAVING SUM(b.score) >= @min_sum(160), got %d", aggCount)
	}
}
