package wire

import (
	"fmt"
	"sync"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/planner"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func setupPreparedSelectTestServer(t *testing.T) (*Server, *engine.Coordinator) {
	t.Helper()
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("eng.Open failed: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	t.Cleanup(func() { coord.Close() })

	for _, ddl := range []string{
		"CREATE TABLE prep_users (id INT PRIMARY KEY, name VARCHAR(50));",
		"CREATE TABLE prep_orders (id INT PRIMARY KEY, user_id INT, amount INT);",
		"INSERT INTO prep_users VALUES (1, 'Alice'), (2, 'Bob');",
		"INSERT INTO prep_orders VALUES (10, 1, 100), (11, 1, 50), (12, 2, 200);",
	} {
		if _, err := coord.ExecuteSQL(ddl); err != nil {
			t.Fatalf("setup SQL %q failed: %v", ddl, err)
		}
	}

	srv := NewServerWithCoordinator("127.0.0.1:0", cat, eng, nil, coord)
	return srv, coord
}

func TestPGWire_PreparedSelectPlan_JoinAndAgg(t *testing.T) {
	srv, _ := setupPreparedSelectTestServer(t)

	query := "SELECT u.name, SUM(o.amount) AS total FROM prep_orders o JOIN prep_users u ON o.user_id = u.id WHERE u.id >= $1 GROUP BY u.name ORDER BY u.name"
	prep, err := srv.coordinator.PrepareSelectPlan(query)
	if err != nil {
		t.Fatalf("PrepareSelectPlan failed: %v", err)
	}
	if prep == nil || prep.Plan == nil {
		t.Fatalf("expected non-nil PreparedSelectPlan for JOIN+GROUP BY query")
	}

	// Execute over PGWire extended query protocol with different parameters
	_, cols1, rows1, state1, msg1 := execExtendedQuery(t, srv, "stmt_join_agg", query, []string{"1"})
	if msg1 != "" {
		t.Fatalf("execExtendedQuery($1=1) failed: state=%s msg=%s", state1, msg1)
	}
	if len(cols1) != 2 || len(rows1) != 2 {
		t.Fatalf("expected 2 cols and 2 rows for $1=1, got cols=%v rows=%v", cols1, rows1)
	}

	_, _, rows2, state2, msg2 := execExtendedQuery(t, srv, "stmt_join_agg_2", query, []string{"2"})
	if msg2 != "" {
		t.Fatalf("execExtendedQuery($1=2) failed: state=%s msg=%s", state2, msg2)
	}
	if len(rows2) != 1 || rows2[0][0] != "Bob" || rows2[0][1] != "200" {
		t.Fatalf("expected [Bob 200] for $1=2, got %v", rows2)
	}
}

func TestPGWire_PreparedSelectPlan_SchemaEpochInvalidation(t *testing.T) {
	srv, coord := setupPreparedSelectTestServer(t)

	query := "SELECT u.name, o.amount FROM prep_orders o JOIN prep_users u ON o.user_id = u.id WHERE u.id = $1 ORDER BY o.id"
	prep1, err := srv.coordinator.PrepareSelectPlan(query)
	if err != nil || prep1 == nil {
		t.Fatalf("PrepareSelectPlan failed: prep=%v err=%v", prep1, err)
	}

	// Mutate schema: drop amount column referenced by prepared query
	if _, err := coord.ExecuteSQL("ALTER TABLE prep_orders DROP COLUMN amount;"); err != nil {
		t.Fatalf("ALTER TABLE DROP COLUMN failed: %v", err)
	}
	if coord.SchemaVersion() == prep1.SchemaVersion {
		t.Fatalf("expected SchemaVersion to increment after DDL")
	}

	// Re-preparing against mutated schema must reject dropped column (ValidateSelectScope)
	prep2, _ := srv.coordinator.PrepareSelectPlan(query)
	if prep2 != nil {
		t.Fatalf("expected PrepareSelectPlan to return nil after dropping referenced column")
	}

	// Extended query execution must return error for dropped column
	_, _, _, _, errMsg := execExtendedQuery(t, srv, "stmt_inv", query, []string{"1"})
	if errMsg == "" {
		t.Fatalf("expected error after dropping referenced column, got none")
	}
}

func TestPGWire_PreparedSelectPlan_ConcurrentRace(t *testing.T) {
	srv, _ := setupPreparedSelectTestServer(t)
	query := "SELECT u.name, SUM(o.amount) AS total FROM prep_orders o JOIN prep_users u ON o.user_id = u.id WHERE u.id = $1 GROUP BY u.name"
	prep, err := srv.coordinator.PrepareSelectPlan(query)
	if err != nil || prep == nil {
		t.Fatalf("PrepareSelectPlan failed: prep=%v err=%v", prep, err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			uid := int64(1)
			wantName := "Alice"
			wantTotal := int64(150)
			if idx%2 == 1 {
				uid = 2
				wantName = "Bob"
				wantTotal = 200
			}
			res, err := srv.coordinator.ExecutePreparedSelectPlan(
				fmt.Sprintf("prep-race-%d", idx),
				prep,
				nil,
				[]storage.Value{storage.IntValue(uid)},
				nil,
			)
			if err != nil {
				errCh <- err
				return
			}
			if len(res.Rows) != 1 || res.Rows[0]["name"] != wantName || res.Rows[0]["total"] != wantTotal {
				errCh <- fmt.Errorf("worker %d mismatch: got %v", idx, res.Rows)
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

func planContainsNodeType(node *planner.PlanNode, target planner.NodeType) bool {
	if node == nil {
		return false
	}
	if node.Type == target {
		return true
	}
	for _, ch := range node.Children {
		if planContainsNodeType(ch, target) {
			return true
		}
	}
	return false
}

func TestPGWire_PreparedSelectPlan_ParameterizedIndexScan(t *testing.T) {
	srv, _ := setupPreparedSelectTestServer(t)

	query := "SELECT u.id, u.name, COUNT(*) FROM prep_orders o JOIN prep_users u ON o.user_id = u.id WHERE o.id = $1 GROUP BY u.id, u.name"
	prep, err := srv.coordinator.PrepareSelectPlan(query)
	if err != nil || prep == nil || prep.Plan == nil {
		t.Fatalf("PrepareSelectPlan failed: prep=%v err=%v", prep, err)
	}
	if !planContainsNodeType(prep.Plan, planner.NodeIndexScan) && !planContainsNodeType(prep.Plan, planner.NodeIndexOnlyScan) {
		t.Fatalf("expected Index Scan in prepared plan for WHERE o.id = $1, got root=%s", prep.Plan.Type)
	}

	_, _, rows1, state1, msg1 := execExtendedQuery(t, srv, "stmt_param_idx_1", query, []string{"10"})
	if msg1 != "" || len(rows1) != 1 || rows1[0][0] != "1" || rows1[0][1] != "Alice" || rows1[0][2] != "1" {
		t.Fatalf("execExtendedQuery($1=10) mismatch: state=%s msg=%s rows=%v", state1, msg1, rows1)
	}

	_, _, rows2, state2, msg2 := execExtendedQuery(t, srv, "stmt_param_idx_2", query, []string{"12"})
	if msg2 != "" || len(rows2) != 1 || rows2[0][0] != "2" || rows2[0][1] != "Bob" || rows2[0][2] != "1" {
		t.Fatalf("execExtendedQuery($1=12) mismatch: state=%s msg=%s rows=%v", state2, msg2, rows2)
	}
}
