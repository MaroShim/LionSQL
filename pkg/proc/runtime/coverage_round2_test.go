package runtime

import (
	"testing"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestCoverageRound2_Runtime_TriggersAndHelpers(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	if err := eng.CreateTable(&storage.TableSchema{
		Name: "rt_r2_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "v", Type: storage.TypeInt},
		},
	}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	exec := NewExecutor(NewPlanCache())
	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer tx.Rollback()

	if err := exec.FireRecordTriggers(t.Context(), tx, sess, "rt_r2_tbl", "INSERT", nil, []storage.Record{{"id": storage.IntValue(1)}}); err != nil {
		t.Fatalf("FireRecordTriggers: %v", err)
	}

	_ = exec.getProcedureGetter()
	if canSkipRawTuple(nil, nil, nil) {
		t.Fatalf("expected canSkipRawTuple false for nil inputs")
	}
}
