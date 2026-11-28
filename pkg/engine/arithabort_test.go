package engine

import (
	"strings"
	"testing"
)

// TestEngine_TsqlArithAbortSemantics verifies Microsoft SQL Server T-SQL standard
// ARITHABORT and ANSI_WARNINGS session semantics:
// - Under ARITHABORT ON (default), zero-division and integer arithmetic overflow fail fast.
// - Under SET ARITHABORT OFF and SET ANSI_WARNINGS OFF, zero-division and arithmetic overflow return NULL.
// - Switching back to SET ARITHABORT ON restores strict fail-fast error enforcement.
func TestEngine_TsqlArithAbortSemantics(t *testing.T) {
	coord, cleanup := setupTestCoordinator(t)
	defer cleanup()

	sessID := "arithabort-test-session"
	_, err := coord.GetOrCreateSession(sessID)
	if err != nil {
		t.Fatalf("GetOrCreateSession failed: %v", err)
	}

	// 1. Default session: ARITHABORT ON -> Fail Fast
	res1, err1 := coord.ExecuteSessionSQL(sessID, "SELECT 10 / 0 AS val;")
	if err1 == nil {
		t.Fatalf("expected division by zero error under default ARITHABORT ON, got %+v", res1)
	}
	if !strings.Contains(err1.Error(), "divide by zero") && !strings.Contains(err1.Error(), "division by zero") {
		t.Fatalf("expected division by zero error, got: %v", err1)
	}

	res2, err2 := coord.ExecuteSessionSQL(sessID, "SELECT 2147483647 + 1 AS val;")
	if err2 == nil {
		t.Fatalf("expected arithmetic overflow error under default ARITHABORT ON, got %+v", res2)
	}
	if !strings.Contains(err2.Error(), "Arithmetic overflow") {
		t.Fatalf("expected Msg 8115 arithmetic overflow, got: %v", err2)
	}

	// 2. Set ARITHABORT OFF and ANSI_WARNINGS OFF -> Return NULL
	if _, err := coord.ExecuteSessionSQL(sessID, "SET ARITHABORT OFF;"); err != nil {
		t.Fatalf("SET ARITHABORT OFF failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "SET ANSI_WARNINGS OFF;"); err != nil {
		t.Fatalf("SET ANSI_WARNINGS OFF failed: %v", err)
	}

	// 2a. Zero division returns NULL
	resDiv, errDiv := coord.ExecuteSessionSQL(sessID, "SELECT 10 / 0 AS val;")
	if errDiv != nil {
		t.Fatalf("expected NULL under ARITHABORT OFF, got error: %v", errDiv)
	}
	if len(resDiv.Rows) != 1 || resDiv.Rows[0]["val"] != nil {
		t.Fatalf("expected NULL result for 10 / 0, got: %+v", resDiv.Rows)
	}

	// 2b. Arithmetic overflow returns NULL
	resOvf, errOvf := coord.ExecuteSessionSQL(sessID, "SELECT 2147483647 + 1 AS val;")
	if errOvf != nil {
		t.Fatalf("expected NULL under ARITHABORT OFF, got error: %v", errOvf)
	}
	if len(resOvf.Rows) != 1 || resOvf.Rows[0]["val"] != nil {
		t.Fatalf("expected NULL result for 2147483647 + 1, got: %+v", resOvf.Rows)
	}

	// 3. Switch back to ARITHABORT ON -> Fail Fast Restored
	if _, err := coord.ExecuteSessionSQL(sessID, "SET ARITHABORT ON;"); err != nil {
		t.Fatalf("SET ARITHABORT ON failed: %v", err)
	}

	resRestored, errRestored := coord.ExecuteSessionSQL(sessID, "SELECT 10 / 0 AS val;")
	if errRestored == nil {
		t.Fatalf("expected division by zero error after SET ARITHABORT ON, got: %+v", resRestored)
	}
	if !strings.Contains(errRestored.Error(), "divide by zero") && !strings.Contains(errRestored.Error(), "division by zero") {
		t.Fatalf("expected division by zero error, got: %v", errRestored)
	}
}
