package engine_test

import (
	"strings"
	"testing"

	"lionsql/pkg/engine"
)

func assertPG25P02AndRecover(t *testing.T, coord *engine.Coordinator, sess, tbl string) {
	t.Helper()
	_, err := coord.ExecuteSessionSQL(sess, "SELECT COUNT(*) AS cnt FROM "+tbl+";")
	if err == nil {
		t.Fatalf("expected 25P02 aborted-transaction error, got nil")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "current transaction is aborted") {
		t.Fatalf("expected 25P02 'current transaction is aborted', got: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sess, "ROLLBACK;"); err != nil {
		t.Fatalf("ROLLBACK after 25P02 failed: %v", err)
	}
}

// TestTxErrorRecoveryParity_PG25P02 verifies that PostgreSQL 25P02 aborted-transaction
// semantics hold consistently across plain SQL, VDBE execution, stored procedures,
// dynamic SQL, and savepoint rollback recovery.
func TestTxErrorRecoveryParity_PG25P02(t *testing.T) {
	coord, _, cleanup := setupTestCoordinator(t)
	defer cleanup()

	sess := "pg-parity-matrix"
	cs, _ := coord.GetOrCreateSession(sess)
	cs.Dialect = engine.DialectPostgres
	defer coord.CloseSession(sess)

	setupSQL := `
CREATE TABLE t_pg_parity (id INT PRIMARY KEY, v INT);
INSERT INTO t_pg_parity VALUES (1, 100);
CREATE PROCEDURE sp_pg_err() AS
BEGIN
	INSERT INTO t_pg_parity VALUES (1, 999);
END;
`
	if _, err := coord.ExecuteSessionSQL(sess, setupSQL); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	t.Run("1_PlainSQL_PKViolation", func(t *testing.T) {
		if _, err := coord.ExecuteSessionSQL(sess, "BEGIN;"); err != nil {
			t.Fatalf("BEGIN failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "INSERT INTO t_pg_parity VALUES (2, 200);"); err != nil {
			t.Fatalf("INSERT failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "INSERT INTO t_pg_parity VALUES (1, 999);"); err == nil {
			t.Fatalf("expected PK violation error")
		}
		assertPG25P02AndRecover(t, coord, sess, "t_pg_parity")
	})

	t.Run("2_VDBE_DivByZero", func(t *testing.T) {
		if _, err := coord.ExecuteSessionSQL(sess, "BEGIN;"); err != nil {
			t.Fatalf("BEGIN failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "SELECT 1 / 0;"); err == nil {
			t.Fatalf("expected division by zero error")
		}
		assertPG25P02AndRecover(t, coord, sess, "t_pg_parity")
	})

	t.Run("3_StoredProcedure_Error", func(t *testing.T) {
		if _, err := coord.ExecuteSessionSQL(sess, "BEGIN;"); err != nil {
			t.Fatalf("BEGIN failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "CALL sp_pg_err();"); err == nil {
			t.Fatalf("expected stored procedure PK error")
		}
		assertPG25P02AndRecover(t, coord, sess, "t_pg_parity")
	})

	t.Run("4_DynamicSQL_Error", func(t *testing.T) {
		if _, err := coord.ExecuteSessionSQL(sess, "BEGIN;"); err != nil {
			t.Fatalf("BEGIN failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "EXECUTE 'INSERT INTO t_pg_parity VALUES (1, 999)';"); err == nil {
			t.Fatalf("expected dynamic SQL error")
		}
		assertPG25P02AndRecover(t, coord, sess, "t_pg_parity")
	})

	t.Run("5_Savepoint_Recovery", func(t *testing.T) {
		if _, err := coord.ExecuteSessionSQL(sess, "BEGIN;"); err != nil {
			t.Fatalf("BEGIN failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "INSERT INTO t_pg_parity VALUES (3, 300);"); err != nil {
			t.Fatalf("INSERT 3 failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "SAVEPOINT sp1;"); err != nil {
			t.Fatalf("SAVEPOINT sp1 failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "INSERT INTO t_pg_parity VALUES (1, 999);"); err == nil {
			t.Fatalf("expected PK violation error after savepoint")
		}
		if _, err := coord.ExecuteSessionSQL(sess, "ROLLBACK TO SAVEPOINT sp1;"); err != nil {
			t.Fatalf("ROLLBACK TO SAVEPOINT sp1 failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "COMMIT;"); err != nil {
			t.Fatalf("COMMIT after savepoint recovery failed: %v", err)
		}
		res, err := coord.ExecuteSessionSQL(sess, "SELECT v FROM t_pg_parity WHERE id = 3;")
		if err != nil || len(res.Rows) != 1 {
			t.Fatalf("expected row 3 preserved after savepoint recovery, res=%+v err=%v", res, err)
		}
	})
}

// TestTxErrorRecoveryParity_TSQL verifies T-SQL error recovery under XACT_ABORT OFF and ON
// across plain SQL, VDBE, stored procedures, dynamic SQL, nested TRY/CATCH, and savepoints.
func TestTxErrorRecoveryParity_TSQL(t *testing.T) {
	coord, _, cleanup := setupTestCoordinator(t)
	defer cleanup()

	sess := "tsql-parity-matrix"
	cs, _ := coord.GetOrCreateSession(sess)
	cs.Dialect = engine.DialectTSQL
	defer coord.CloseSession(sess)

	setupSQL := `
CREATE TABLE t_tsql_parity (id INT PRIMARY KEY, v INT);
INSERT INTO t_tsql_parity VALUES (1, 100);
CREATE PROCEDURE dbo.sp_tsql_err AS
BEGIN
	INSERT INTO t_tsql_parity VALUES (1, 999);
END;
CREATE PROCEDURE dbo.sp_tsql_nested_try AS
BEGIN
	BEGIN TRY
		BEGIN TRY
			SELECT 1 / 0;
		END TRY
		BEGIN CATCH
			INSERT INTO t_tsql_parity VALUES (10, 1000);
			THROW 50001, 'outer catch test', 1;
		END CATCH
	END TRY
	BEGIN CATCH
		SELECT XACT_STATE() AS xstate;
	END CATCH
END;
`
	if _, err := coord.ExecuteSessionSQL(sess, setupSQL); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	t.Run("1_XactAbortOff_PlainSQL_KeepsTxActive", func(t *testing.T) {
		if _, err := coord.ExecuteSessionSQL(sess, "SET XACT_ABORT OFF; BEGIN TRANSACTION;"); err != nil {
			t.Fatalf("BEGIN failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "INSERT INTO t_tsql_parity VALUES (2, 200);"); err != nil {
			t.Fatalf("INSERT 2 failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "INSERT INTO t_tsql_parity VALUES (1, 999);"); err == nil {
			t.Fatalf("expected PK violation error")
		}
		resState, err := coord.ExecuteSessionSQL(sess, "SELECT XACT_STATE() AS xstate;")
		if err != nil || len(resState.Rows) != 1 || resState.Rows[0]["xstate"] != int64(1) {
			t.Fatalf("expected XACT_STATE()=1 under XACT_ABORT OFF, got res=%+v err=%v", resState, err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "COMMIT TRANSACTION;"); err != nil {
			t.Fatalf("COMMIT failed: %v", err)
		}
	})

	t.Run("2_XactAbortOff_VDBE_DivByZero_KeepsTxActive", func(t *testing.T) {
		if _, err := coord.ExecuteSessionSQL(sess, "SET XACT_ABORT OFF; BEGIN TRANSACTION;"); err != nil {
			t.Fatalf("BEGIN failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "SELECT 1 / 0;"); err == nil {
			t.Fatalf("expected div by zero error")
		}
		resState, err := coord.ExecuteSessionSQL(sess, "SELECT XACT_STATE() AS xstate;")
		if err != nil || len(resState.Rows) != 1 || resState.Rows[0]["xstate"] != int64(1) {
			t.Fatalf("expected XACT_STATE()=1 after VDBE div-by-zero under XACT_ABORT OFF, got res=%+v err=%v", resState, err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "ROLLBACK TRANSACTION;"); err != nil {
			t.Fatalf("ROLLBACK failed: %v", err)
		}
	})

	t.Run("3_XactAbortOff_StoredProc_And_DynamicSQL", func(t *testing.T) {
		if _, err := coord.ExecuteSessionSQL(sess, "SET XACT_ABORT OFF; BEGIN TRANSACTION;"); err != nil {
			t.Fatalf("BEGIN failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "EXEC dbo.sp_tsql_err;"); err == nil {
			t.Fatalf("expected SP error")
		}
		if _, err := coord.ExecuteSessionSQL(sess, "EXEC('INSERT INTO t_tsql_parity VALUES (1, 999)');"); err == nil {
			t.Fatalf("expected dynamic SQL error")
		}
		resState, err := coord.ExecuteSessionSQL(sess, "SELECT XACT_STATE() AS xstate;")
		if err != nil || len(resState.Rows) != 1 || resState.Rows[0]["xstate"] != int64(1) {
			t.Fatalf("expected XACT_STATE()=1 after SP/dynamic SQL errors under XACT_ABORT OFF, got res=%+v err=%v", resState, err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "ROLLBACK TRANSACTION;"); err != nil {
			t.Fatalf("ROLLBACK failed: %v", err)
		}
	})

	t.Run("4_NestedTryCatch_XactState", func(t *testing.T) {
		if _, err := coord.ExecuteSessionSQL(sess, "SET XACT_ABORT OFF; BEGIN TRANSACTION;"); err != nil {
			t.Fatalf("BEGIN failed: %v", err)
		}
		res, err := coord.ExecuteSessionSQL(sess, "EXEC dbo.sp_tsql_nested_try;")
		// VDBE handleCatch marks active tx uncommittable (XACT_STATE() = -1) inside CATCH blocks.
		if err != nil || len(res.Rows) != 1 || res.Rows[0]["xstate"] != int64(-1) {
			t.Fatalf("expected nested TRY/CATCH to report xstate=-1, got res=%+v err=%v", res, err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "ROLLBACK TRANSACTION;"); err != nil {
			t.Fatalf("ROLLBACK after nested TRY/CATCH failed: %v", err)
		}
		resAfter, err := coord.ExecuteSessionSQL(sess, "SELECT XACT_STATE() AS xstate;")
		if err != nil || len(resAfter.Rows) != 1 || resAfter.Rows[0]["xstate"] != int64(0) {
			t.Fatalf("expected XACT_STATE()=0 after ROLLBACK, got res=%+v err=%v", resAfter, err)
		}
	})

	t.Run("5_Savepoint_TSQL", func(t *testing.T) {
		if _, err := coord.ExecuteSessionSQL(sess, "SET XACT_ABORT OFF; BEGIN TRANSACTION;"); err != nil {
			t.Fatalf("BEGIN failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "INSERT INTO t_tsql_parity VALUES (20, 2000);"); err != nil {
			t.Fatalf("INSERT 20 failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "SAVE TRANSACTION sp_tsql;"); err != nil {
			t.Fatalf("SAVE TRANSACTION failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "INSERT INTO t_tsql_parity VALUES (21, 2100);"); err != nil {
			t.Fatalf("INSERT 21 failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "ROLLBACK TRANSACTION sp_tsql;"); err != nil {
			t.Fatalf("ROLLBACK TRANSACTION sp_tsql failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "COMMIT TRANSACTION;"); err != nil {
			t.Fatalf("COMMIT failed: %v", err)
		}
		res21, err := coord.ExecuteSessionSQL(sess, "SELECT v FROM t_tsql_parity WHERE id = 21;")
		if err != nil || len(res21.Rows) != 0 {
			t.Fatalf("expected row 21 rolled back by SAVE TRANSACTION, got %+v err=%v", res21, err)
		}
	})

	t.Run("6_XactAbortOn_MarksTxUncommittable", func(t *testing.T) {
		if _, err := coord.ExecuteSessionSQL(sess, "SET XACT_ABORT ON; BEGIN TRANSACTION;"); err != nil {
			t.Fatalf("BEGIN failed: %v", err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "INSERT INTO t_tsql_parity VALUES (1, 999);"); err == nil {
			t.Fatalf("expected PK violation error")
		}
		resState, err := coord.ExecuteSessionSQL(sess, "SELECT XACT_STATE() AS xstate;")
		if err != nil || len(resState.Rows) != 1 || resState.Rows[0]["xstate"] != int64(-1) {
			t.Fatalf("expected XACT_STATE()=-1 under XACT_ABORT ON, got res=%+v err=%v", resState, err)
		}
		if _, err := coord.ExecuteSessionSQL(sess, "ROLLBACK TRANSACTION;"); err != nil {
			t.Fatalf("ROLLBACK failed: %v", err)
		}
	})
}
