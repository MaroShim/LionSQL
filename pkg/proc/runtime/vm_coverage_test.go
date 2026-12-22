package runtime

import (
	"errors"
	"math"
	"testing"
	"time"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

type mockIdentProvider struct {
	vals map[string]int64
}

func (m *mockIdentProvider) GetTableLastIdentity(tbl string) (int64, bool) {
	v, ok := m.vals[tbl]
	return v, ok
}

func (m *mockIdentProvider) SetTableLastIdentity(tbl string, id int64) {
	m.vals[tbl] = id
}

func (m *mockIdentProvider) AllocTableIdentity(tbl string, count int64, _ func() int64) int64 {
	m.vals[tbl] += count
	return m.vals[tbl]
}

func (m *mockIdentProvider) AllocTableIdentityWithStep(tbl string, count, _, step int64, _ func() (int64, bool)) int64 {
	m.vals[tbl] += count * step
	return m.vals[tbl]
}

func TestRuntime_ExecutionResult_And_ExecutorHooks(t *testing.T) {
	var nilRes *ExecutionResult
	if nilRes.RowCount() != 0 {
		t.Fatal("expected nil ExecutionResult RowCount() == 0")
	}
	resRows := &ExecutionResult{Rows: []map[string]any{{"a": int64(1)}}}
	if resRows.RowCount() != 1 {
		t.Fatalf("expected RowCount() == 1, got %d", resRows.RowCount())
	}
	resVals := &ExecutionResult{Values: [][]any{{int64(1)}, {int64(2)}}}
	if resVals.RowCount() != 2 {
		t.Fatalf("expected RowCount() == 2, got %d", resVals.RowCount())
	}

	exec := NewExecutor(nil)
	if exec.GetQueryExecutor() != nil {
		t.Fatal("expected nil QueryExecutor initially")
	}
	exec.SetViewRewriter(func(sql string) (string, bool) { return sql, false })
	if exec.getViewRewriter() == nil {
		t.Fatal("expected non-nil ViewRewriter")
	}

	// Local identity tracking before provider
	exec.SetLastIdentity("t1", 42)
	if id, ok := exec.GetLastIdentity("t1"); !ok || id != 42 {
		t.Fatalf("expected (42, true), got (%d, %v)", id, ok)
	}
	if got := exec.AllocIdentity("t1", 2, func() int64 { return 100 }); got <= 0 {
		t.Fatalf("expected positive AllocIdentity, got %d", got)
	}

	// External IdentityProvider
	prov := &mockIdentProvider{vals: map[string]int64{}}
	exec.SetIdentityProvider(prov)
	exec.SetLastIdentity("t2", 77)
	if id, ok := exec.GetLastIdentity("t2"); !ok || id != 77 {
		t.Fatalf("expected provider (77, true), got (%d, %v)", id, ok)
	}
}

func TestRuntime_StorageSub_IntDiv_Like_And_Hash(t *testing.T) {
	// storageSub
	if v := storageSub(storage.NullValue(storage.TypeInt), storage.IntValue(1)); !v.IsNull {
		t.Fatal("expected NULL from storageSub with NULL")
	}
	d1 := storage.Value{Type: storage.TypeDate, TVal: time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)}
	d2 := storage.Value{Type: storage.TypeDate, TVal: time.Date(2026, 6, 5, 0, 0, 0, 0, time.UTC)}
	if v := storageSub(d1, d2); v.IVal != 5 {
		t.Fatalf("expected 5 days diff, got %+v", v)
	}
	if v := storageSub(d1, storage.IntValue(2)); v.TVal.Day() != 8 {
		t.Fatalf("expected June 8, got %v", v.TVal)
	}
	dec1 := storage.DecimalValue("10.50")
	dec2 := storage.DecimalValue("2.25")
	if v := storageSub(dec1, dec2); v.String() != "8.25" {
		t.Fatalf("expected 8.25, got %q", v.String())
	}
	if v := storageSub(storage.IntValue(10), storage.IntValue(3)); v.IVal != 7 {
		t.Fatalf("expected 7, got %+v", v)
	}

	// storageIntDiv
	if v, err := storageIntDiv(storage.NullValue(storage.TypeInt), storage.IntValue(2)); err != nil || !v.IsNull {
		t.Fatalf("expected NULL, got %+v, err=%v", v, err)
	}
	if _, err := storageIntDiv(storage.StringValue("abc"), storage.IntValue(2)); err == nil {
		t.Fatal("expected conversion error")
	}
	if _, err := storageIntDiv(storage.IntValue(10), storage.IntValue(0)); !errors.Is(err, storage.ErrDivisionByZero) {
		t.Fatalf("expected ErrDivisionByZero, got %v", err)
	}
	if _, err := storageIntDiv(storage.IntValue(math.MinInt64), storage.IntValue(-1)); !errors.Is(err, storage.ErrArithmeticOverflow) {
		t.Fatalf("expected ErrArithmeticOverflow, got %v", err)
	}
	if v, err := storageIntDiv(storage.IntValue(17), storage.IntValue(5)); err != nil || v.IVal != 3 {
		t.Fatalf("expected 3, got %+v, err=%v", v, err)
	}

	// matchLike & hashScript
	if !matchLike("hello_world", "hello!_%", "!") {
		t.Fatal("expected matchLike with escape to match")
	}
	if matchLike("helloXworld", "hello!_%", "!") {
		t.Fatal("expected matchLike with escape not to match X")
	}
	if h1, h2 := hashScript("SELECT 1"), hashScript("SELECT 2"); len(h1) != 64 || h1 == h2 {
		t.Fatalf("unexpected hashScript outputs: %q vs %q", h1, h2)
	}
}

func TestRuntime_VDBE_ControlFlow_TryCatch_And_DML(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = eng.Close() }()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "rt_items",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "val", Type: storage.TypeInt},
			{Name: "name", Type: storage.TypeVarChar},
		},
	}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = sess.Close() }()

	exec := NewExecutor(nil)

	script := `
CREATE PROCEDURE usp_rt_cov (@limit INT) AS
BEGIN
	DECLARE @i INT;
	DECLARE @sum INT;
	DECLARE @caught INT;
	SET @i = 0;
	SET @sum = 0;
	SET @caught = 0;

	WHILE @i < @limit
	BEGIN
		SET @i = @i + 1;
		IF @i = 2 CONTINUE;
		IF @i = 5 BREAK;
		INSERT INTO rt_items (id, val, name) VALUES (@i, @i * 10, CASE WHEN @i = 1 THEN 'one' ELSE 'other' END);
		SET @sum = @sum + @i;
	END

	UPDATE rt_items SET val = val + 1 WHERE id = 1;
	SELECT @sum = val FROM rt_items WHERE id = 1;

	BEGIN TRY
		DECLARE @z INT;
		SET @z = 1 / 0;
	END TRY
	BEGIN CATCH
		SET @caught = ERROR_NUMBER();
	END CATCH

	SELECT @sum AS s, @caught AS c, IIF(@caught > 0, 'ok', 'no') AS status;
END`
	prog, err := proc.Compile(script)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	res, err := exec.Run(prog, "usp_rt_cov", map[string]any{"@limit": int64(10)}, sess)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.RowCount() == 0 {
		t.Fatal("expected non-empty result from usp_rt_cov")
	}
}
