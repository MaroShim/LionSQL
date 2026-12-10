package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestExecutePreparedSelectPlan_SessionVarsAndParams(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`CREATE TABLE items_ps (id INT PRIMARY KEY, grp INT, name VARCHAR(50));`); err != nil {
		t.Fatalf("CREATE failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`INSERT INTO items_ps VALUES (1, 10, 'alpha'), (2, 10, 'beta'), (3, 20, 'gamma');`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	// 1. Positional PG parameter query (no session vars)
	prep, err := coord.PrepareSelectPlanForDialect(`SELECT id, name FROM items_ps WHERE grp = $1 ORDER BY id`, DialectPostgres)
	if err != nil || prep == nil {
		t.Fatalf("PrepareSelectPlanForDialect failed: %v", err)
	}
	res, err := coord.ExecutePreparedSelectPlan("s-ps", prep, nil, []storage.Value{storage.IntValue(10)}, nil)
	if err != nil || len(res.Rows) != 2 {
		t.Fatalf("ExecutePreparedSelectPlan failed: err=%v rows=%+v", err, res)
	}

	// 2. Query referencing @@ROWCOUNT must still receive session registers
	if _, err := coord.ExecuteSessionSQL("s-reg", `SELECT id FROM items_ps WHERE grp = 10`); err != nil {
		t.Fatalf("warmup failed: %v", err)
	}
	prepReg, err := coord.PrepareSelectPlan(`SELECT id, @@ROWCOUNT AS rc FROM items_ps WHERE grp = @p1 ORDER BY id`)
	if err != nil || prepReg == nil {
		t.Fatalf("PrepareSelectPlan @@ROWCOUNT failed: %v", err)
	}
	resReg, err := coord.ExecutePreparedSelectPlan("s-reg", prepReg, nil, []storage.Value{storage.IntValue(20)}, nil)
	if err != nil || len(resReg.Rows) != 1 {
		t.Fatalf("ExecutePreparedSelectPlan @@ROWCOUNT failed: err=%v res=%+v", err, resReg)
	}
	if resReg.Rows[0]["rc"] != int64(2) {
		t.Fatalf("expected @@ROWCOUNT=2, got %v", resReg.Rows[0]["rc"])
	}
}

func BenchmarkExecutePreparedSelectPlan(b *testing.B) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		b.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	_, _ = coord.ExecuteSQL(`CREATE TABLE items_bench (id INT PRIMARY KEY, grp INT, name VARCHAR(50));`)
	_, _ = coord.ExecuteSQL(`INSERT INTO items_bench VALUES (1, 10, 'alpha'), (2, 10, 'beta'), (3, 20, 'gamma');`)

	prep, err := coord.PrepareSelectPlanForDialect(`SELECT id, name FROM items_bench WHERE grp = $1 ORDER BY id`, DialectPostgres)
	if err != nil || prep == nil {
		b.Fatalf("PrepareSelectPlanForDialect failed: %v", err)
	}

	params := []storage.Value{storage.IntValue(10)}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		res, err := coord.ExecutePreparedSelectPlan("bench-ps", prep, nil, params, nil)
		if err != nil || len(res.Rows) != 2 {
			b.Fatalf("ExecutePreparedSelectPlan failed: err=%v", err)
		}
	}
}
