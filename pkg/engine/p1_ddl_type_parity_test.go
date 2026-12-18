package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestEngine_ConvertValue_InvalidNumericReturnsNull(t *testing.T) {
	vInt := ConvertValue("not_an_int", storage.TypeInt)
	if vInt.Type != storage.TypeInt || !vInt.IsNull {
		t.Fatalf("expected NULL TypeInt for invalid int string, got type=%v isNull=%v val=%v", vInt.Type, vInt.IsNull, vInt)
	}

	vReal := ConvertValue("not_a_real", storage.TypeReal)
	if vReal.Type != storage.TypeReal || !vReal.IsNull {
		t.Fatalf("expected NULL TypeReal for invalid real string, got type=%v isNull=%v val=%v", vReal.Type, vReal.IsNull, vReal)
	}
}

func TestEngine_SequenceAndSynonymDDL_BlockedInReadOnlyTx(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL("BEGIN TRANSACTION READ ONLY"); err != nil {
		t.Fatalf("BEGIN READ ONLY failed: %v", err)
	}
	defer func() { _, _ = coord.ExecuteSQL("ROLLBACK") }()

	ddls := []string{
		"CREATE SEQUENCE seq_ro START WITH 1",
		"ALTER SEQUENCE seq_ro RESTART WITH 10",
		"DROP SEQUENCE seq_ro",
		"CREATE SYNONYM syn_ro FOR dbo.some_tbl",
		"DROP SYNONYM syn_ro",
	}
	for _, q := range ddls {
		if _, err := coord.ExecuteSQL(q); err == nil {
			t.Fatalf("expected %q to be blocked in READ ONLY transaction, got nil", q)
		}
	}
}
