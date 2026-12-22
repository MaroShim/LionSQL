package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestBatch5A_SessionSourceGetTableRowCountWithUseDB(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "b5a_sess"
	if _, err := coord.ExecuteSessionSQL(sessID, "USE SalesDB"); err != nil {
		t.Fatalf("USE SalesDB: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE orders (id INT PRIMARY KEY)"); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "INSERT INTO orders VALUES (1), (2), (3)"); err != nil {
		t.Fatalf("INSERT: %v", err)
	}

	cs := coord.GetSession(sessID)
	ss := &sessionSource{Source: coord, cs: cs, currDb: "SalesDB"}
	if cnt := ss.GetTableRowCount("orders"); cnt != 3 {
		t.Fatalf("expected row count 3 for SalesDB.orders via sessionSource, got %d", cnt)
	}
}
