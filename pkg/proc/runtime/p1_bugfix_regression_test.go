package runtime

import (
	"math"
	"strings"
	"sync"
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestVM_BindWhereVariables_NullVarBindsAsSQLNull(t *testing.T) {
	f := &VMFrame{
		vars: map[string]storage.Value{
			"@s": storage.NullValue(storage.TypeVarChar),
			"@b": storage.NullValue(storage.TypeBinary),
		},
	}
	bound := f.bindWhereVariables("name = @s OR data = @b")
	if strings.Contains(bound, "'NULL'") || strings.Contains(bound, "0x") {
		t.Fatalf("expected NULL variables to bind as SQL NULL, got %q", bound)
	}
	if !strings.Contains(bound, "name = NULL") || !strings.Contains(bound, "data = NULL") {
		t.Fatalf("unexpected bound WHERE: %q", bound)
	}
}

func TestVM_ConcurrentNonPKUpdate_NoDataRaceOnWhereExpr(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "race_upd_tbl",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "tag", Type: storage.TypeVarChar},
			{Name: "val", Type: storage.TypeInt},
		},
	}); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	sess, _ := eng.NewSession()
	wtx, _ := sess.BeginTx(storage.TxOptions{})
	_ = wtx.Insert("race_upd_tbl", storage.Record{"id": storage.IntValue(1), "tag": storage.StringValue("a"), "val": storage.IntValue(0)})
	_ = wtx.Commit()
	sess.Close()

	prog, err := proc.CompileQuery("UPDATE race_upd_tbl SET val = 1 WHERE tag = 'a'")
	if err != nil {
		t.Fatalf("CompileQuery failed: %v", err)
	}

	exec := NewExecutor(NewPlanCache())
	exec.SetTableGetter(eng.GetTable)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, _ := eng.NewSession()
			defer s.Close()
			for j := 0; j < 10; j++ {
				tx, _ := s.BeginTx(storage.TxOptions{})
				_, _ = exec.ExecuteInTx(prog, nil, tx, nil)
				_ = tx.Rollback()
			}
		}()
	}
	wg.Wait()
}

func TestVM_EvalUpdateExprFast_Int64OverflowFallsBack(t *testing.T) {
	f := &VMFrame{}
	cases := []proc.Expr{
		&proc.BinaryExpr{Op: proc.TokenPlus, Left: &proc.LiteralExpr{Val: storage.IntValue(math.MaxInt64)}, Right: &proc.LiteralExpr{Val: storage.IntValue(1)}},
		&proc.BinaryExpr{Op: proc.TokenMinus, Left: &proc.LiteralExpr{Val: storage.IntValue(math.MinInt64)}, Right: &proc.LiteralExpr{Val: storage.IntValue(1)}},
		&proc.BinaryExpr{Op: proc.TokenAsterisk, Left: &proc.LiteralExpr{Val: storage.IntValue(math.MaxInt64)}, Right: &proc.LiteralExpr{Val: storage.IntValue(2)}},
		&proc.BinaryExpr{Op: proc.TokenSlash, Left: &proc.LiteralExpr{Val: storage.IntValue(math.MinInt64)}, Right: &proc.LiteralExpr{Val: storage.IntValue(-1)}},
		&proc.BinaryExpr{Op: proc.TokenPercent, Left: &proc.LiteralExpr{Val: storage.IntValue(math.MinInt64)}, Right: &proc.LiteralExpr{Val: storage.IntValue(-1)}},
		&proc.UnaryExpr{Op: proc.TokenMinus, Expr: &proc.LiteralExpr{Val: storage.IntValue(math.MinInt64)}},
	}
	for i, expr := range cases {
		if _, ok := f.evalUpdateExprFast(expr, nil, storage.Row{}); ok {
			t.Errorf("case %d: expected evalUpdateExprFast to fall back (ok=false) on int64 overflow", i)
		}
	}
}
