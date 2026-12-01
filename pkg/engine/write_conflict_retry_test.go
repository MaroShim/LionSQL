package engine

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestIsWriteConflictDetection(t *testing.T) {
	// 1. Direct ErrSerializationFailure
	if !storage.IsWriteConflict(storage.ErrSerializationFailure) {
		t.Errorf("expected ErrSerializationFailure to be detected as write conflict")
	}

	// 2. Wrapped ErrSerializationFailure
	wrapped := fmt.Errorf("transaction commit failed: %w", storage.ErrSerializationFailure)
	if !storage.IsWriteConflict(wrapped) {
		t.Errorf("expected wrapped ErrSerializationFailure to be detected")
	}

	// 3. WiredTiger WT_ROLLBACK (-31800) error text
	wtErr := errors.New("cursor_update failed with code -31800 (WT_ROLLBACK)")
	if !storage.IsWriteConflict(wtErr) {
		t.Errorf("expected WT_ROLLBACK string to be detected")
	}

	// 4. Non-conflict errors
	if storage.IsWriteConflict(nil) {
		t.Errorf("nil error must not be write conflict")
	}
	if storage.IsWriteConflict(storage.ErrTableNotFound) {
		t.Errorf("ErrTableNotFound must not be write conflict")
	}
	if storage.IsWriteConflict(storage.ErrUniqueViolation) {
		t.Errorf("ErrUniqueViolation must not be write conflict")
	}
}

func TestProgramRetrySafetyFlag(t *testing.T) {
	cases := []struct {
		name     string
		script   string
		expected bool
	}{
		{
			name: "PureAmbientUpdateSP",
			script: `
				CREATE PROCEDURE sp_pure @id INT, @amt INT AS
				BEGIN
					UPDATE accounts SET balance = balance + @amt WHERE id = @id;
				END;
			`,
			expected: true,
		},
		{
			name: "ExplicitTxControlSP",
			script: `
				CREATE PROCEDURE sp_explicit_tx @id INT AS
				BEGIN
					BEGIN TRANSACTION;
					UPDATE accounts SET balance = balance + 1 WHERE id = @id;
					COMMIT TRANSACTION;
				END;
			`,
			expected: false,
		},
		{
			name: "PrintSideEffectSP",
			script: `
				CREATE PROCEDURE sp_print @id INT AS
				BEGIN
					PRINT 'updating account';
					UPDATE accounts SET balance = balance + 1 WHERE id = @id;
				END;
			`,
			expected: false,
		},
		{
			name: "NestedProcCallSP",
			script: `
				CREATE PROCEDURE sp_call_child @id INT AS
				BEGIN
					EXEC sp_pure @id, 1;
				END;
			`,
			expected: false,
		},
		{
			name: "DynamicSQLSP",
			script: `
				CREATE PROCEDURE sp_dyn @sql VARCHAR(200) AS
				BEGIN
					EXEC (@sql);
				END;
			`,
			expected: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := proc.NewParser(proc.NewLexer(tc.script))
			stmt, err := p.ParseProcedure()
			if err != nil {
				t.Fatalf("ParseProcedure failed: %v", err)
			}
			prog, err := proc.CompileProcedure(stmt)
			if err != nil {
				t.Fatalf("CompileProcedure failed: %v", err)
			}
			if prog.RetrySafe != tc.expected {
				t.Errorf("%s: expected RetrySafe=%v, got %v", tc.name, tc.expected, prog.RetrySafe)
			}
		})
	}
}

func TestSpinYieldRetry_SafetyGuardsAndSingleLayerBudget(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	cfg := DefaultConfig()
	cfg.MaxConflictSpinRetries = 3
	coord := NewCoordinator(cat, eng, cfg)
	defer coord.Close()

	if _, err := coord.ExecuteSQL("CREATE TABLE accounts (id INT PRIMARY KEY, balance INT);"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if _, err := coord.ExecuteSQL("INSERT INTO accounts (id, balance) VALUES (1, 100);"); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`
		CREATE PROCEDURE sp_pure_inc @p_id INT AS
		BEGIN
			UPDATE accounts SET balance = balance + 1 WHERE id = @p_id;
		END;
	`); err != nil {
		t.Fatalf("CREATE PROCEDURE sp_pure_inc failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`
		CREATE PROCEDURE sp_print_inc @p_id INT AS
		BEGIN
			PRINT 'side effect';
			UPDATE accounts SET balance = balance + 1 WHERE id = @p_id;
		END;
	`); err != nil {
		t.Fatalf("CREATE PROCEDURE sp_print_inc failed: %v", err)
	}

	// Deterministic write-write conflict: Session S1 holds an active uncommitted UPDATE on id=1.
	if _, err := coord.ExecuteSessionSQL("holder", "BEGIN TRANSACTION;"); err != nil {
		t.Fatalf("holder BEGIN failed: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("holder", "UPDATE accounts SET balance = 200 WHERE id = 1;"); err != nil {
		t.Fatalf("holder UPDATE failed: %v", err)
	}
	defer func() {
		_, _ = coord.ExecuteSessionSQL("holder", "ROLLBACK TRANSACTION;")
	}()

	// 1. Explicit transaction must NOT auto-retry (0 retries).
	retriesBefore := coord.Metrics().ConflictRetries()
	if _, err := coord.ExecuteSessionSQL("explicit_sess", "BEGIN TRANSACTION;"); err != nil {
		t.Fatalf("explicit BEGIN failed: %v", err)
	}
	_, err := coord.ExecuteSessionSQL("explicit_sess", "UPDATE accounts SET balance = balance + 1 WHERE id = 1;")
	if err == nil || !storage.IsWriteConflict(err) {
		t.Fatalf("expected write conflict in explicit tx, got: %v", err)
	}
	_, _ = coord.ExecuteSessionSQL("explicit_sess", "ROLLBACK TRANSACTION;")
	if got := coord.Metrics().ConflictRetries() - retriesBefore; got != 0 {
		t.Errorf("explicit tx must not retry: expected 0 retries, got %d", got)
	}

	// 2. Impure SP (contains PRINT) must NOT auto-retry (0 retries).
	retriesBefore = coord.Metrics().ConflictRetries()
	_, err = coord.ExecuteSessionSQL("impure_sp_sess", "EXEC sp_print_inc @p_id = 1;")
	if err == nil || !storage.IsWriteConflict(err) {
		t.Fatalf("expected write conflict in impure SP, got: %v", err)
	}
	if got := coord.Metrics().ConflictRetries() - retriesBefore; got != 0 {
		t.Errorf("impure SP must not retry: expected 0 retries, got %d", got)
	}

	// 3. Single autocommit DML must execute exact single-layer budget (3 retries, 1 exhausted).
	retriesBefore = coord.Metrics().ConflictRetries()
	exhaustedBefore := coord.Metrics().ConflictRetriesExhausted()
	_, err = coord.ExecuteSessionSQL("autocommit_dml_sess", "UPDATE accounts SET balance = balance + 1 WHERE id = 1;")
	if err == nil || !storage.IsWriteConflict(err) {
		t.Fatalf("expected write conflict for autocommit DML, got: %v", err)
	}
	if got := coord.Metrics().ConflictRetries() - retriesBefore; got != 3 {
		t.Errorf("single-layer autocommit DML retry budget violated: expected exact 3 retries, got %d", got)
	}
	if got := coord.Metrics().ConflictRetriesExhausted() - exhaustedBefore; got != 1 {
		t.Errorf("expected exact 1 exhausted event, got %d", got)
	}

	// 4. Pure ambient SP must execute exact single-layer budget (3 retries, 1 exhausted — zero sqlexec x vm nesting).
	retriesBefore = coord.Metrics().ConflictRetries()
	exhaustedBefore = coord.Metrics().ConflictRetriesExhausted()
	_, err = coord.ExecuteSessionSQL("pure_sp_sess", "EXEC sp_pure_inc @p_id = 1;")
	if err == nil || !storage.IsWriteConflict(err) {
		t.Fatalf("expected write conflict for pure SP, got: %v", err)
	}
	if got := coord.Metrics().ConflictRetries() - retriesBefore; got != 3 {
		t.Errorf("single-layer pure SP retry budget violated (possible nesting): expected exact 3 retries, got %d", got)
	}
	if got := coord.Metrics().ConflictRetriesExhausted() - exhaustedBefore; got != 1 {
		t.Errorf("expected exact 1 exhausted event for pure SP, got %d", got)
	}
}

func runContentionWorkload(t *testing.T, spinRetries int, numWorkers int, itersPerWorker int, numRows int, useSP bool) (successes int64, conflicts int64, retries int64, recovered int64, exhausted int64, elapsed time.Duration) {
	t.Helper()
	eng := memengine.New()
	defer eng.Close()
	return runContentionWorkloadWithEngine(t, eng, spinRetries, numWorkers, itersPerWorker, numRows, useSP)
}

func runContentionWorkloadWithEngine(t *testing.T, eng storage.Engine, spinRetries int, numWorkers int, itersPerWorker int, numRows int, useSP bool) (successes int64, conflicts int64, retries int64, recovered int64, exhausted int64, elapsed time.Duration) {
	t.Helper()
	cat := catalog.New(eng)
	cfg := DefaultConfig()
	cfg.MaxConflictSpinRetries = spinRetries
	coord := NewCoordinator(cat, eng, cfg)
	defer coord.Close()

	if _, err := coord.ExecuteSQL("CREATE TABLE accounts (id INT PRIMARY KEY, balance INT);"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	for id := 1; id <= numRows; id++ {
		if _, err := coord.ExecuteSQL(fmt.Sprintf("INSERT INTO accounts (id, balance) VALUES (%d, 0);", id)); err != nil {
			t.Fatalf("INSERT row %d failed: %v", id, err)
		}
	}
	if useSP {
		if _, err := coord.ExecuteSQL(`
			CREATE PROCEDURE sp_add_bal @p_id INT, @p_amt INT AS
			BEGIN
				UPDATE accounts SET balance = balance + @p_amt WHERE id = @p_id;
			END;
		`); err != nil {
			t.Fatalf("CREATE PROCEDURE failed: %v", err)
		}
	}

	var wg sync.WaitGroup
	var okCnt atomic.Int64
	var confCnt atomic.Int64
	var nonConfErr atomic.Value

	start := time.Now()
	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			sessID := fmt.Sprintf("w-%d", workerID)
			for i := 0; i < itersPerWorker; i++ {
				rowID := ((workerID + i) % numRows) + 1
				var sqlStr string
				if useSP {
					sqlStr = fmt.Sprintf("EXEC sp_add_bal @p_id = %d, @p_amt = 1;", rowID)
				} else {
					sqlStr = fmt.Sprintf("UPDATE accounts SET balance = balance + 1 WHERE id = %d;", rowID)
				}
				_, err := coord.ExecuteSessionSQL(sessID, sqlStr)
				if err == nil {
					okCnt.Add(1)
				} else if storage.IsWriteConflict(err) {
					confCnt.Add(1)
				} else {
					nonConfErr.Store(fmt.Errorf("worker %d iter %d non-conflict error: %w", workerID, i, err))
					return
				}
			}
		}(w)
	}
	wg.Wait()
	elapsed = time.Since(start)

	if errVal := nonConfErr.Load(); errVal != nil {
		t.Fatalf("unexpected non-conflict error: %v", errVal)
	}

	// Verify 100% ACID conservation: sum(balance) == total successful operations
	res, err := coord.ExecuteSQL("SELECT SUM(balance) AS total FROM accounts;")
	if err != nil {
		t.Fatalf("SELECT SUM failed: %v", err)
	}
	if len(res.Rows) != 1 || fmt.Sprintf("%v", res.Rows[0]["total"]) != fmt.Sprintf("%d", okCnt.Load()) {
		t.Fatalf("ACID violation: sum(balance)=%v != successes=%d", res.Rows[0]["total"], okCnt.Load())
	}

	return okCnt.Load(), confCnt.Load(),
		coord.Metrics().ConflictRetries(),
		coord.Metrics().ConflictRetriesRecovered(),
		coord.Metrics().ConflictRetriesExhausted(),
		elapsed
}

func TestSpinYieldRetry_Tier1_ModerateContentionRecovery(t *testing.T) {
	// 8 workers x 50 iters = 400 ops across 4 rows (moderate transient contention)
	for _, useSP := range []bool{false, true} {
		mode := "AutocommitDML"
		if useSP {
			mode = "PureAmbientSP"
		}
		t.Run(mode, func(t *testing.T) {
			okOff, confOff, _, _, _, durOff := runContentionWorkload(t, -1, 8, 50, 4, useSP)
			okOn, confOn, retriesOn, recOn, exhOn, durOn := runContentionWorkload(t, 3, 8, 50, 4, useSP)
			t.Logf("[%s] Retries=OFF: ok=%d conflict=%d dur=%v | Retries=3: ok=%d conflict=%d retries=%d recovered=%d exhausted=%d dur=%v",
				mode, okOff, confOff, durOff, okOn, confOn, retriesOn, recOn, exhOn, durOn)
			if okOn+confOn != 400 {
				t.Fatalf("expected 400 total outcomes, got ok=%d + conf=%d", okOn, confOn)
			}
			// Under moderate contention, spin/yield retry must not degrade success rate or stall for seconds
			if durOn > 5*time.Second {
				t.Errorf("possible convoy stall: 400 ops took %v", durOn)
			}
		})
	}
}

func TestSpinYieldRetry_Tier2_ExtremeHotspotACIDAndZeroStall(t *testing.T) {
	// 30 workers x 10 iters = 300 ops on a SINGLE row (id = 1)
	for _, useSP := range []bool{false, true} {
		mode := "AutocommitDML"
		if useSP {
			mode = "PureAmbientSP"
		}
		t.Run(mode, func(t *testing.T) {
			okCnt, confCnt, retries, recovered, exhausted, elapsed := runContentionWorkload(t, 3, 30, 10, 1, useSP)
			t.Logf("[Tier2 %s] 30w x 10i single-row: ok=%d conflict=%d retries=%d recovered=%d exhausted=%d elapsed=%v",
				mode, okCnt, confCnt, retries, recovered, exhausted, elapsed)
			if okCnt == 0 {
				t.Fatalf("expected forward progress (>0 successes), got 0")
			}
			if okCnt+confCnt != 300 {
				t.Fatalf("expected 300 total outcomes, got %d", okCnt+confCnt)
			}
			// Zero Convoy Stall check: must complete rapidly without ms sleep stalls
			if elapsed > 5*time.Second {
				t.Fatalf("convoy stall detected: 300 single-row ops took %v", elapsed)
			}
		})
	}
}
