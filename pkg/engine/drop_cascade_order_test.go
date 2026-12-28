package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestDropTableCascade_ChecksTargetExistenceFirst(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSessionSQL("sess_drop_cas", "DROP TABLE does_not_exist CASCADE"); err == nil {
		t.Fatalf("expected error for DROP TABLE does_not_exist CASCADE")
	}

	// Valid parent+child DROP TABLE parent CASCADE must still succeed.
	for _, stmt := range []string{
		"CREATE TABLE p_cas (id INT PRIMARY KEY)",
		"CREATE TABLE c_cas (id INT PRIMARY KEY, pid INT REFERENCES p_cas(id))",
		"DROP TABLE p_cas CASCADE",
	} {
		if _, err := coord.ExecuteSessionSQL("sess_drop_cas", stmt); err != nil {
			t.Fatalf("stmt %q failed: %v", stmt, err)
		}
	}
	childTbl, err := eng.GetTable("c_cas")
	if err != nil {
		t.Fatalf("get c_cas: %v", err)
	}
	if len(childTbl.ForeignKeys) != 0 {
		t.Fatalf("expected child FK to be removed by CASCADE, got %+v", childTbl.ForeignKeys)
	}
}
