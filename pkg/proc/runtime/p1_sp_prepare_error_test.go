package runtime

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/proc"
	"lionsql/pkg/storage/memengine"
)

func TestVDBE_SpPrepare_InvalidSQL_ReturnsError(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()
	_ = catalog.New(eng)

	cache := NewPlanCache()
	exec := NewExecutor(cache)
	exec.SetTableGetter(eng.GetTable)

	prog, err := proc.Compile(`
		CREATE PROCEDURE p_test_sp_prep AS
		BEGIN
			DECLARE @h INT;
			EXEC sp_prepare @h OUTPUT, N'@a INT', N'INVALID SYNTAX $$$ @@@';
		END
	`)
	if err != nil {
		t.Fatalf("compile wrapper failed: %v", err)
	}

	sess, _ := eng.NewSession()
	defer sess.Close()

	_, runErr := exec.Run(prog, "test_sp_prepare_err", nil, sess)
	if runErr == nil {
		t.Fatalf("expected sp_prepare with invalid SQL to return an error, got nil")
	}
}
