package oracle

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/speckit/grammar"
	"lionsql/pkg/storage/memengine"
)

func TestCheckProtocolParity_MatchesAcrossInProcessPGWireAndTDS(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	defer coord.Close()

	sessID := "proto_parity_test"
	if _, err := coord.GetOrCreateSession(sessID); err != nil {
		t.Fatalf("create session: %v", err)
	}
	defer coord.CloseSession(sessID)

	h, err := NewProtocolHarness(cat, eng, coord)
	if err != nil {
		t.Fatalf("NewProtocolHarness failed: %v", err)
	}
	defer h.Close()

	ddl := "CREATE TABLE proto_t (id INT PRIMARY KEY, name VARCHAR(50), active BIT);"
	if _, err := coord.ExecuteSessionSQL(sessID, ddl); err != nil {
		t.Fatalf("create table: %v", err)
	}
	dmls := []string{
		"INSERT INTO proto_t (id, name, active) VALUES (1, 'alpha', 1);",
		"INSERT INTO proto_t (id, name, active) VALUES (2, NULL, 0);",
	}
	for _, dml := range dmls {
		if _, err := coord.ExecuteSessionSQL(sessID, dml); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}

	q := grammar.SelectQuery{
		SQL:         "SELECT id, name, active FROM proto_t ORDER BY id;",
		Projections: []string{"id", "name", "active"},
	}

	disc, err := CheckProtocolParity(coord, sessID, h, q, ddl, dmls)
	if err != nil {
		t.Fatalf("CheckProtocolParity failed: %v", err)
	}
	if disc != nil {
		t.Fatalf("expected zero protocol discrepancies, got: %s", disc.String())
	}
}
