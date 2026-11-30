package engine

import (
	"context"
	"testing"

	"lionsql/pkg/tx"
)

func TestFirstClassSessionRegisters_AndTxOptions(t *testing.T) {
	coord, cleanup := setupTestCoordinator(t)
	defer cleanup()

	ctx := context.Background()
	sessID := "first-class-test-sess"
	cs, err := coord.GetOrCreateSession(sessID)
	if err != nil {
		t.Fatalf("GetOrCreateSession failed: %v", err)
	}

	// 1. Initial Defaults Verification
	if cs.IsArithAbortOff() {
		t.Fatalf("expected ARITHABORT to be ON by default")
	}
	if !cs.IsArithAbort() {
		t.Fatalf("expected IsArithAbort to be true by default")
	}
	if cs.IsReadOnly() {
		t.Fatalf("expected session not to be read-only by default")
	}
	if cs.TxMgr.IsReadOnly() {
		t.Fatalf("expected TxMgr not to be read-only by default")
	}
	if cs.Isolation() != tx.ReadCommitted {
		t.Fatalf("expected default isolation to be ReadCommitted, got %v", cs.Isolation())
	}
	if cs.FetchStatus() != -1 {
		t.Fatalf("expected initial FetchStatus = -1, got %d", cs.FetchStatus())
	}

	// 2. System Register Defaults via SQL
	res, err := coord.ExecuteSessionSQLContext(ctx, sessID, "SELECT @@ROWCOUNT AS rc, @@FETCH_STATUS AS fs, @@ERROR AS err, @@IDENTITY AS id, SCOPE_IDENTITY() AS sid;")
	if err != nil {
		t.Fatalf("initial SELECT system registers failed: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(res.Rows))
	}
	if res.Rows[0]["rc"] != int64(0) {
		t.Errorf("expected @@ROWCOUNT = 0, got %v", res.Rows[0]["rc"])
	}
	if res.Rows[0]["fs"] != int64(-1) {
		t.Errorf("expected @@FETCH_STATUS = -1, got %v", res.Rows[0]["fs"])
	}
	if res.Rows[0]["err"] != int64(0) {
		t.Errorf("expected @@ERROR = 0, got %v", res.Rows[0]["err"])
	}
	if res.Rows[0]["id"] != nil {
		t.Errorf("expected @@IDENTITY = nil, got %v", res.Rows[0]["id"])
	}

	// 3. SetIdentity and Verify First-Class & Synthesized Projection
	cs.SetIdentity(1001, 2002)
	if cs.LastIdentity() != 1001 {
		t.Errorf("expected LastIdentity = 1001, got %d", cs.LastIdentity())
	}
	if cs.ScopeIdentity() != 2002 {
		t.Errorf("expected ScopeIdentity = 2002, got %d", cs.ScopeIdentity())
	}
	cs.Mu.Lock()
	if cs.sysRegs.LastIdentity != 1001 || cs.sysRegs.ScopeIdentity != 2002 {
		t.Errorf("expected sysRegs to store 1001 and 2002, got %+v", cs.sysRegs)
	}
	// Verify that system options are purged from physical map cs.Vars
	if cs.Vars != nil {
		if cs.Vars["identity"] != nil || cs.Vars["scope_identity"] != nil {
			t.Errorf("expected cs.Vars not to store duplicate system registers, got %+v", cs.Vars)
		}
	}
	cs.Mu.Unlock()

	// Verify synthesized GetVar and SystemOptions projection
	if idVal, ok := cs.GetVar("identity"); !ok || idVal != int64(1001) {
		t.Errorf("expected GetVar(identity) = 1001, got %v (ok=%v)", idVal, ok)
	}
	if sidVal, ok := cs.GetVar("scope_identity"); !ok || sidVal != int64(2002) {
		t.Errorf("expected GetVar(scope_identity) = 2002, got %v (ok=%v)", sidVal, ok)
	}
	sysOpts := cs.SystemOptions()
	if sysOpts["identity"] != int64(1001) || sysOpts["scope_identity"] != int64(2002) {
		t.Errorf("expected SystemOptions to synthesize identity registers, got %+v", sysOpts)
	}

	// Query via SQL to verify SELECT @@IDENTITY and SCOPE_IDENTITY()
	res, err = coord.ExecuteSessionSQLContext(ctx, sessID, "SELECT @@IDENTITY AS id, SCOPE_IDENTITY() AS sid;")
	if err != nil {
		t.Fatalf("SELECT @@IDENTITY failed: %v", err)
	}
	if res.Rows[0]["id"] != int64(1001) {
		t.Errorf("expected @@IDENTITY = 1001, got %v", res.Rows[0]["id"])
	}
	if res.Rows[0]["sid"] != int64(2002) {
		t.Errorf("expected SCOPE_IDENTITY() = 2002, got %v", res.Rows[0]["sid"])
	}

	// 4. SetRowsAffected and SetFetchStatus
	cs.SetRowsAffected(42)
	cs.SetFetchStatus(0)
	if cs.RowsAffected() != 42 {
		t.Errorf("expected RowsAffected = 42, got %d", cs.RowsAffected())
	}
	if cs.FetchStatus() != 0 {
		t.Errorf("expected FetchStatus = 0, got %d", cs.FetchStatus())
	}
	res, err = coord.ExecuteSessionSQLContext(ctx, sessID, "SELECT @@ROWCOUNT AS rc, @@FETCH_STATUS AS fs;")
	if err != nil {
		t.Fatalf("SELECT @@ROWCOUNT failed: %v", err)
	}
	if res.Rows[0]["rc"] != int64(42) {
		t.Errorf("expected @@ROWCOUNT = 42, got %v", res.Rows[0]["rc"])
	}
	if res.Rows[0]["fs"] != int64(0) {
		t.Errorf("expected @@FETCH_STATUS = 0, got %v", res.Rows[0]["fs"])
	}

	// 5. SET ARITHABORT OFF / ON
	if _, err := coord.ExecuteSessionSQLContext(ctx, sessID, "SET ARITHABORT OFF;"); err != nil {
		t.Fatalf("SET ARITHABORT OFF failed: %v", err)
	}
	if !cs.IsArithAbortOff() || cs.IsArithAbort() {
		t.Errorf("expected ARITHABORT to be OFF")
	}
	cs.Mu.Lock()
	if cs.arithAbort != false {
		t.Errorf("expected cs.arithAbort to be false, got %v", cs.arithAbort)
	}
	if cs.Vars != nil && cs.Vars["arithabort"] != nil {
		t.Errorf("expected cs.Vars not to contain arithabort, got %v", cs.Vars["arithabort"])
	}
	cs.Mu.Unlock()

	if arithVal, ok := cs.GetVar("arithabort"); !ok || arithVal != false {
		t.Errorf("expected GetVar(arithabort) = false, got %v (ok=%v)", arithVal, ok)
	}

	if _, err := coord.ExecuteSessionSQLContext(ctx, sessID, "SET ARITHABORT ON;"); err != nil {
		t.Fatalf("SET ARITHABORT ON failed: %v", err)
	}
	if cs.IsArithAbortOff() || !cs.IsArithAbort() {
		t.Errorf("expected ARITHABORT to be ON")
	}

	// 6. SET TRANSACTION ISOLATION LEVEL
	if _, err := coord.ExecuteSessionSQLContext(ctx, sessID, "SET TRANSACTION ISOLATION LEVEL SERIALIZABLE;"); err != nil {
		t.Fatalf("SET TRANSACTION ISOLATION LEVEL failed: %v", err)
	}
	if cs.Isolation() != tx.Serializable || cs.TxMgr.Isolation() != tx.Serializable {
		t.Errorf("expected Isolation = Serializable, got %v (TxMgr=%v)", cs.Isolation(), cs.TxMgr.Isolation())
	}

	// 7. SET TRANSACTION READ ONLY
	if _, err := coord.ExecuteSessionSQLContext(ctx, sessID, "SET TRANSACTION READ ONLY;"); err != nil {
		t.Fatalf("SET TRANSACTION READ ONLY failed: %v", err)
	}
	if !cs.IsReadOnly() || !cs.TxMgr.IsReadOnly() {
		t.Errorf("expected session and TxMgr to be ReadOnly")
	}

	// 8. Coordinator.SetSessionVar sync test
	coord.SetSessionVar(sessID, "arithabort", false)
	if !cs.IsArithAbortOff() || cs.IsArithAbort() {
		t.Errorf("expected SetSessionVar(arithabort, false) to turn ARITHABORT OFF")
	}
	coord.SetSessionVar(sessID, "arithabort", true)
	if cs.IsArithAbortOff() || !cs.IsArithAbort() {
		t.Errorf("expected SetSessionVar(arithabort, true) to turn ARITHABORT ON")
	}
	coord.SetSessionVar(sessID, "xact_abort", true)
	if !cs.IsXactAbortOn() || !cs.TxMgr.IsXactAbort() {
		t.Errorf("expected SetSessionVar(xact_abort, true) to turn XACT_ABORT ON")
	}
	coord.SetSessionVar(sessID, "xact_abort", false)
	if cs.IsXactAbortOn() || cs.TxMgr.IsXactAbort() {
		t.Errorf("expected SetSessionVar(xact_abort, false) to turn XACT_ABORT OFF")
	}

	// 9. Session Reset Restores Clean State
	if err := coord.ResetSession(sessID, true); err != nil {
		t.Fatalf("ResetSession failed: %v", err)
	}
	if cs.IsReadOnly() || cs.TxMgr.IsReadOnly() {
		t.Errorf("expected ReadOnly to be reset to false")
	}
	if cs.Isolation() != tx.ReadCommitted || cs.TxMgr.Isolation() != tx.ReadCommitted {
		t.Errorf("expected Isolation to be reset to ReadCommitted")
	}
	if cs.IsArithAbortOff() || !cs.IsArithAbort() {
		t.Errorf("expected ARITHABORT to be reset to true (ON)")
	}
	if cs.FetchStatus() != -1 {
		t.Errorf("expected FetchStatus to be reset to -1, got %d", cs.FetchStatus())
	}
	if cs.LastIdentity() != 0 || cs.ScopeIdentity() != 0 {
		t.Errorf("expected identity registers to be cleared, got last=%d scope=%d", cs.LastIdentity(), cs.ScopeIdentity())
	}
}

func TestFirstClassSessionRegisters_DMLAndErrorPropagation(t *testing.T) {
	coord, cleanup := setupTestCoordinator(t)
	defer cleanup()

	ctx := context.Background()
	sessID := "dml-error-sess"

	if _, err := coord.ExecuteSessionSQLContext(ctx, sessID, "CREATE TABLE items (id INT IDENTITY(1,1) PRIMARY KEY, name VARCHAR(50));"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}

	// 1. Single INSERT: check @@IDENTITY, SCOPE_IDENTITY(), @@ROWCOUNT
	if _, err := coord.ExecuteSessionSQLContext(ctx, sessID, "INSERT INTO items (name) VALUES ('Alpha');"); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}
	cs, _ := coord.GetOrCreateSession(sessID)
	if cs.LastIdentity() != 1 {
		t.Errorf("expected LastIdentity = 1, got %d", cs.LastIdentity())
	}
	if cs.ScopeIdentity() != 1 {
		t.Errorf("expected ScopeIdentity = 1, got %d", cs.ScopeIdentity())
	}

	res, err := coord.ExecuteSessionSQLContext(ctx, sessID, "SELECT @@IDENTITY AS id, SCOPE_IDENTITY() AS sid;")
	if err != nil {
		t.Fatalf("SELECT identity failed: %v", err)
	}
	if res.Rows[0]["id"] != int64(1) || res.Rows[0]["sid"] != int64(1) {
		t.Errorf("expected id=1 sid=1, got %+v", res.Rows[0])
	}

	// 2. Error propagation: @@ERROR updates on error and resets to 0 on subsequent success
	_, err = coord.ExecuteSessionSQLContext(ctx, sessID, "SELECT * FROM non_existent_table_xyz;")
	if err == nil {
		t.Fatalf("expected error for non-existent table")
	}
	if cs.LastError() == 0 {
		t.Errorf("expected non-zero LastError after error, got %d", cs.LastError())
	}

	// Subsequent successful statement should clear @@ERROR
	if _, err := coord.ExecuteSessionSQLContext(ctx, sessID, "SELECT @@IDENTITY AS id;"); err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	if cs.LastError() != 0 {
		t.Errorf("expected LastError to reset to 0 after success, got %d", cs.LastError())
	}
}
