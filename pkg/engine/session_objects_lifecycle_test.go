package engine

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"lionsql/pkg/storage"
)

func TestClientSession_SessionObjectsLifecycle_SSOT(t *testing.T) {
	cs := &ClientSession{
		ID:         "sess_lifecycle_test",
		arithAbort: true,
		sysRegs:    SystemRegisters{FetchStatus: -1},
	}

	// 1. Register Table Variables
	cs.RegisterTableVar("@my_tbl_var", "phys_tbl_var_1")
	phys, exists := cs.GetTableVarPhysical("@my_tbl_var")
	if !exists || phys != "phys_tbl_var_1" {
		t.Fatalf("expected phys_tbl_var_1, got %q (exists=%v)", phys, exists)
	}
	phys2, exists2 := cs.GetTableVarPhysical("my_tbl_var")
	if !exists2 || phys2 != "phys_tbl_var_1" {
		t.Fatalf("expected lookup without @ to match, got %q (exists=%v)", phys2, exists2)
	}

	// 2. Register Temp Tables
	tempPhys := cs.RegisterTempTable("#my_temp")
	if tempPhys == "" {
		t.Fatalf("expected non-empty physical name for #my_temp")
	}
	pgTempPhys := cs.RegisterTempTable("pg_temp_tbl")
	if pgTempPhys == "" {
		t.Fatalf("expected non-empty physical name for pg_temp_tbl")
	}

	// 3. Register Ephemeral Table, Prepared Stmt, and Cursor
	cs.EphemeralTables = map[string]*EphemeralTable{
		"cte_mat": {Schema: &storage.TableSchema{Name: "cte_mat"}},
	}
	cs.PreparedStmts = map[string]*PreparedStatement{
		"stmt1": {Query: "SELECT 1"},
	}
	cs.Cursors = map[string]*SessionCursor{
		"cur1": {Name: "cur1"},
	}

	// 4. Drain all storage tables
	toDrop := cs.DrainStorageTablesToDrop()
	if len(toDrop) != 3 {
		t.Fatalf("expected 3 physical tables to drop, got %d (%v)", len(toDrop), toDrop)
	}

	// Verify all temporary maps are nil or cleared
	cs.Mu.Lock()
	if cs.TableVars != nil {
		t.Errorf("expected TableVars to be nil, got %v", cs.TableVars)
	}
	if cs.TempTableMap != nil {
		t.Errorf("expected TempTableMap to be nil, got %v", cs.TempTableMap)
	}
	if cs.EphemeralTables != nil {
		t.Errorf("expected EphemeralTables to be nil, got %v", cs.EphemeralTables)
	}
	if cs.PreparedStmts != nil {
		t.Errorf("expected PreparedStmts to be nil, got %v", cs.PreparedStmts)
	}
	if len(cs.Cursors) != 0 {
		t.Errorf("expected Cursors to be cleared, got len %d", len(cs.Cursors))
	}
	cs.Mu.Unlock()

	// 5. Subsequent Drain returns nil
	toDropSecond := cs.DrainStorageTablesToDrop()
	if len(toDropSecond) != 0 {
		t.Fatalf("expected 0 tables on second drain, got %d", len(toDropSecond))
	}
}

func TestCoordinator_SessionObjectsLifecycle_DropOnCloseAndReset(t *testing.T) {
	coord, cleanup := setupTestCoordinator(t)
	defer cleanup()

	sessID := "sess_coord_lifecycle"
	_, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE #tmp_coord (id INT PRIMARY KEY);")
	if err != nil {
		t.Fatalf("CREATE TABLE #tmp_coord failed: %v", err)
	}

	sess := coord.GetSession(sessID)
	if sess == nil {
		t.Fatalf("expected active session %s", sessID)
	}

	// Verify temp table exists in storage
	phys, exists := sess.GetTempTablePhysical("#tmp_coord")
	if !exists || phys == "" {
		t.Fatalf("expected physical table for #tmp_coord")
	}
	_, err = coord.engine.GetTable(phys)
	if err != nil {
		t.Fatalf("expected physical table %s to exist in engine: %v", phys, err)
	}

	// ResetSession must drop the physical table from engine and clear session maps
	if err := coord.ResetSession(sessID, true); err != nil {
		t.Fatalf("ResetSession failed: %v", err)
	}

	sess.Mu.Lock()
	if len(sess.TempTableMap) != 0 || len(sess.TableVars) != 0 {
		sess.Mu.Unlock()
		t.Fatalf("expected session temp tables and table vars to be drained after ResetSession")
	}
	sess.Mu.Unlock()

	_, err = coord.engine.GetTable(phys)
	if err == nil {
		t.Fatalf("expected physical table %s to be dropped from engine after ResetSession", phys)
	}
}

func TestCoordinator_CloseSession_GlobalTempTable_Race(t *testing.T) {
	coord, cleanup := setupTestCoordinator(t)
	defer cleanup()

	for iter := 0; iter < 50; iter++ {
		sessID := fmt.Sprintf("race_sess_%d", iter)
		oldTbl := fmt.Sprintf("##old_temp_%d", iter)
		newTbl := fmt.Sprintf("##new_temp_%d", iter)

		// 1. Session 1 creates old global temp table
		s1, err := coord.GetOrCreateSession(sessID)
		if err != nil {
			t.Fatalf("iter %d: GetOrCreateSession failed: %v", iter, err)
		}
		coord.RegisterGlobalTemp(oldTbl, sessID, s1.InstanceID)

		// 2. Goroutine A closes old session, while Goroutine B immediately acquires new session and registers new global temp
		var wg sync.WaitGroup
		wg.Add(2)

		go func() {
			defer wg.Done()
			coord.CloseSession(sessID)
		}()

		go func() {
			defer wg.Done()
			s2, err := coord.GetOrCreateSession(sessID)
			if err == nil && s2 != nil {
				coord.RegisterGlobalTemp(newTbl, sessID, s2.InstanceID)
			}
		}()

		wg.Wait()

		// Verify that if new session is active and registered newTbl, newTbl was not wiped by old session's close
		coord.globalTempMu.RLock()
		_, newTblOwnerExists := coord.globalTempCreators[newTbl]
		coord.globalTempMu.RUnlock()

		coord.sessMu.RLock()
		activeSess := coord.sessions[sessID]
		coord.sessMu.RUnlock()

		if activeSess != nil && !newTblOwnerExists {
			t.Fatalf("iter %d: [RACE DETECTED] active session %s lost its global temp table %s due to recycled CloseSession!", iter, sessID, newTbl)
		}
	}
}

// TestCoordinator_CloseSession_GlobalTempTable_BarrierDeterministic deterministically forces the exact 5-step
// lifecycle interleaving requested in architecture review:
// 1. Old session close begins (deletes session from registry)
// 2. New session created with same session ID (receives new InstanceID)
// 3. New global temp table registered under new InstanceID
// 4. Old session cleanup completes (drops tables belonging to old InstanceID)
// 5. New global temp table survives with case-normalization verified
func TestCoordinator_CloseSession_GlobalTempTable_BarrierDeterministic(t *testing.T) {
	coord, cleanup := setupTestCoordinator(t)
	defer cleanup()

	sessID := "recycled_sess_barrier"
	oldTbl := "##OLD_TEMP_UPPER"
	newTbl := "##NEW_TEMP_UPPER"

	// Create physical tables in engine
	schemaOld := &storage.TableSchema{
		Name: oldTbl,
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	}
	schemaNew := &storage.TableSchema{
		Name: newTbl,
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	}
	if err := coord.engine.CreateTable(schemaOld); err != nil {
		t.Fatalf("CreateTable old failed: %v", err)
	}
	if err := coord.engine.CreateTable(schemaNew); err != nil {
		t.Fatalf("CreateTable new failed: %v", err)
	}

	// 1. Session 1 created
	s1, err := coord.GetOrCreateSession(sessID)
	if err != nil {
		t.Fatalf("GetOrCreateSession s1 failed: %v", err)
	}
	coord.RegisterGlobalTemp(oldTbl, sessID, s1.InstanceID)

	step2Done := make(chan struct{})
	step3Done := make(chan struct{})
	allowStep4 := make(chan struct{})

	coord.SetOnCloseSessionMidway(func(closedID string) {
		if closedID == sessID {
			// Step 1 is in progress (session removed, but cleanup not yet done).
			// Execute Step 2 & 3 in another goroutine.
			go func() {
				// Step 2: New session created with recycled session ID
				s2, err := coord.GetOrCreateSession(sessID)
				if err != nil {
					t.Errorf("GetOrCreateSession s2 failed: %v", err)
					return
				}
				if s2.InstanceID == s1.InstanceID {
					t.Errorf("expected new InstanceID, got same %d", s2.InstanceID)
					return
				}
				close(step2Done)

				// Step 3: New global temp table registered under new session
				coord.RegisterGlobalTemp(newTbl, sessID, s2.InstanceID)
				close(step3Done)

				// Allow Step 4 (old session cleanup) to proceed
				close(allowStep4)
			}()

			<-allowStep4
		}
	})

	// Trigger Step 1
	coord.CloseSession(sessID)

	// Wait for goroutines
	<-step2Done
	<-step3Done

	// Step 5: Verification
	// 5a. Old table must be dropped from engine and registry
	_, errOld := coord.engine.GetTable(oldTbl)
	if errOld == nil {
		t.Fatalf("expected %s to be dropped from engine, but it still exists", oldTbl)
	}

	// 5b. New table must survive in engine and registry
	_, errNew := coord.engine.GetTable(newTbl)
	if errNew != nil {
		t.Fatalf("expected %s to survive in engine, got error: %v", newTbl, errNew)
	}

	// 5c. Case normalization: check lower and upper case in global temp registry
	coord.globalTempMu.RLock()
	owner, exists := coord.globalTempCreators[strings.ToLower(newTbl)]
	coord.globalTempMu.RUnlock()
	if !exists {
		t.Fatalf("expected %s (lowercased) in globalTempCreators, but not found", strings.ToLower(newTbl))
	}

	s2Current, err := coord.GetOrCreateSession(sessID)
	if err != nil {
		t.Fatalf("GetOrCreateSession s2Current failed: %v", err)
	}
	if owner.instanceID != s2Current.InstanceID {
		t.Fatalf("expected owner.instanceID to match s2 (%d), got %d", s2Current.InstanceID, owner.instanceID)
	}
}
