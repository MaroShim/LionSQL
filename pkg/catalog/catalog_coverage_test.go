package catalog

import (
	"testing"

	"lionsql/pkg/storage/memengine"
)

func TestCatalog_SynonymsSequencesViewsFunctionsTriggers_Coverage(t *testing.T) {
	eng := memengine.New()
	defer func() { _ = eng.Close() }()
	cat := New(eng)
	if cat.Engine() != eng {
		t.Fatalf("expected Engine() to return underlying memengine")
	}

	// 1. Synonyms CRUD + duplicate/not-found errors
	if err := cat.CreateSynonym(&SynonymDef{Name: "dbo.syn_users", BaseObjectName: "users"}); err != nil {
		t.Fatalf("CreateSynonym failed: %v", err)
	}
	if err := cat.CreateSynonym(&SynonymDef{Name: "syn_users", BaseObjectName: "users"}); err == nil {
		t.Fatalf("expected duplicate synonym error")
	}
	syn, err := cat.GetSynonym("syn_users")
	if err != nil || syn.BaseObjectName != "users" {
		t.Fatalf("GetSynonym failed: syn=%+v, err=%v", syn, err)
	}
	if len(cat.ListSynonyms()) != 1 {
		t.Fatalf("expected 1 synonym")
	}
	if err := cat.DropSynonym("syn_users"); err != nil {
		t.Fatalf("DropSynonym failed: %v", err)
	}
	if _, err := cat.GetSynonym("syn_users"); err == nil {
		t.Fatalf("expected not-found after DropSynonym")
	}
	if err := cat.DropSynonym("missing_syn"); err == nil {
		t.Fatalf("expected error dropping missing synonym")
	}

	// 2. Sequence Next, CurrentVal, SetVal, Restart, AlterSequence
	seq := &SequenceDef{Name: "seq_cov", StartWith: 10, Increment: 2, MinValue: 1, MaxValue: 100}
	if err := cat.RegisterSequence(seq); err != nil {
		t.Fatalf("RegisterSequence failed: %v", err)
	}
	if _, err := seq.Next(); err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	if cur := seq.CurrentVal(); cur != 10 {
		t.Fatalf("expected CurrentVal=10, got %d", cur)
	}
	if _, err := seq.SetVal(50, false); err != nil {
		t.Fatalf("SetVal failed: %v", err)
	}
	if v, err := seq.Next(); err != nil || v != 50 {
		t.Fatalf("expected Next after SetVal(50, false) = 50, got %d (err=%v)", v, err)
	}
	if err := seq.Restart(20); err != nil {
		t.Fatalf("Restart failed: %v", err)
	}
	if err := cat.AlterSequence("seq_cov", func(s *SequenceDef) error {
		s.Increment = 5
		return nil
	}); err != nil {
		t.Fatalf("AlterSequence failed: %v", err)
	}
	if len(cat.ListSequences()) != 1 {
		t.Fatalf("expected 1 sequence")
	}

	// 3. Views CreateOrReplaceView & AlterView
	if err := cat.CreateOrReplaceView(&View{Name: "v_cov", Query: "SELECT 1"}); err != nil {
		t.Fatalf("CreateOrReplaceView failed: %v", err)
	}
	if err := cat.CreateOrReplaceView(&View{Name: "v_cov", Query: "SELECT 2"}); err != nil {
		t.Fatalf("CreateOrReplaceView replace failed: %v", err)
	}
	if err := cat.AlterView(&View{Name: "v_cov", Query: "SELECT 3"}); err != nil {
		t.Fatalf("AlterView failed: %v", err)
	}
	if err := cat.AlterView(&View{Name: "v_missing", Query: "SELECT 1"}); err == nil {
		t.Fatalf("expected AlterView on missing view to fail")
	}

	// 4. Functions & Triggers Create / Alter / Drop
	if err := cat.CreateFunction(&Function{Name: "fn_cov", Body: "RETURN 1"}); err != nil {
		t.Fatalf("CreateFunction failed: %v", err)
	}
	if err := cat.AlterFunction(&Function{Name: "fn_cov", Body: "RETURN 2"}); err != nil {
		t.Fatalf("AlterFunction failed: %v", err)
	}
	if err := cat.DropFunction("fn_cov"); err != nil {
		t.Fatalf("DropFunction failed: %v", err)
	}
	if err := cat.DropFunction("fn_cov"); err == nil {
		t.Fatalf("expected DropFunction on missing fn to fail")
	}

	if err := cat.CreateTrigger(&Trigger{Name: "trg_cov", Table: "t_cov"}); err != nil {
		t.Fatalf("CreateTrigger failed: %v", err)
	}
	if err := cat.DropTrigger("trg_cov"); err != nil {
		t.Fatalf("DropTrigger failed: %v", err)
	}
	if err := cat.DropTrigger("trg_cov"); err == nil {
		t.Fatalf("expected DropTrigger on missing trigger to fail")
	}
}
