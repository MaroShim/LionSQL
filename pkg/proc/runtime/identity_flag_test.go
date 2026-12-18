package runtime

import (
	"testing"

	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestVDBE_Identity_DoesNotTriggerOnForeignKeyIDColumns(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "child_fk",
		Columns: []storage.Column{
			{Name: "code", Type: storage.TypeVarChar, PrimaryKey: true},
			{Name: "parent_id", Type: storage.TypeInt},
		},
	}); err != nil {
		t.Fatalf("create child_fk: %v", err)
	}

	cache := NewPlanCache()
	exec := NewExecutor(cache)
	exec.SetTableGetter(eng.GetTable)

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()

	script := `
CREATE PROCEDURE TestFKIdentityProc AS
BEGIN
    INSERT INTO child_fk (code, parent_id) VALUES ('c1', 777);
    PRINT SCOPE_IDENTITY();
END
`
	prog, err := cache.GetOrCompile(script)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	res, err := exec.Run(prog, "TestFKIdentityProc", nil, sess)
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if len(res.Logs) != 1 || (res.Logs[0] != "NULL" && res.Logs[0] != "") {
		t.Fatalf("expected NULL SCOPE_IDENTITY() for non-identity FK column parent_id, got %v", res.Logs)
	}
}
