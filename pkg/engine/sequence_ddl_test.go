package engine

import (
	"context"
	"testing"
)

func TestEngine_Sequence_DDL_And_Catalog(t *testing.T) {
	coord, cleanup := setupTestCoordinator(t)
	defer cleanup()
	ctx := context.Background()
	sessID := "test-seq-sess"

	// 1. CREATE SEQUENCE
	res, err := coord.ExecuteSessionSQLContext(ctx, sessID, `
		CREATE SEQUENCE test_seq
		START WITH 100
		INCREMENT BY 10
		MINVALUE 50
		MAXVALUE 1000
		CYCLE;
	`)
	if err != nil {
		t.Fatalf("CREATE SEQUENCE failed: %v", err)
	}
	if !res.Success {
		t.Fatalf("CREATE SEQUENCE reported failure: %v", res.Messages)
	}

	// 2. Introspect via pg_sequences
	resPG, err := coord.ExecuteSessionSQLContext(ctx, sessID, "SELECT * FROM pg_sequences WHERE sequencename = 'test_seq';")
	if err != nil {
		t.Fatalf("SELECT from pg_sequences failed: %v", err)
	}
	if len(resPG.Rows) != 1 {
		t.Fatalf("expected 1 row in pg_sequences, got %d: %+v", len(resPG.Rows), resPG.Rows)
	}
	if resPG.Rows[0]["sequencename"] != "test_seq" || resPG.Rows[0]["start_value"] != int64(100) || resPG.Rows[0]["increment_by"] != int64(10) {
		t.Fatalf("unexpected pg_sequences data: %+v", resPG.Rows[0])
	}

	// 3. Introspect via information_schema.sequences
	resInfo, err := coord.ExecuteSessionSQLContext(ctx, sessID, "SELECT * FROM information_schema.sequences WHERE sequence_name = 'test_seq';")
	if err != nil {
		t.Fatalf("SELECT from information_schema.sequences failed: %v", err)
	}
	if len(resInfo.Rows) != 1 {
		t.Fatalf("expected 1 row in information_schema.sequences, got %d: %+v", len(resInfo.Rows), resInfo.Rows)
	}
	if resInfo.Rows[0]["cycle_option"] != "YES" || resInfo.Rows[0]["start_value"] != "100" {
		t.Fatalf("unexpected information_schema.sequences data: %+v", resInfo.Rows[0])
	}

	// 4. ALTER SEQUENCE
	resAlter, err := coord.ExecuteSessionSQLContext(ctx, sessID, `
		ALTER SEQUENCE test_seq
		RESTART WITH 200
		INCREMENT BY 20
		NO CYCLE;
	`)
	if err != nil {
		t.Fatalf("ALTER SEQUENCE failed: %v", err)
	}
	if !resAlter.Success {
		t.Fatalf("ALTER SEQUENCE reported failure: %v", resAlter.Messages)
	}

	seq, err := coord.catalog.GetSequence("test_seq")
	if err != nil {
		t.Fatalf("GetSequence failed: %v", err)
	}
	if seq.Increment != 20 || seq.Cycle != false {
		t.Fatalf("altered sequence properties mismatch: %+v", seq)
	}

	// 5. DROP SEQUENCE
	resDrop, err := coord.ExecuteSessionSQLContext(ctx, sessID, "DROP SEQUENCE test_seq;")
	if err != nil {
		t.Fatalf("DROP SEQUENCE failed: %v", err)
	}
	if !resDrop.Success {
		t.Fatalf("DROP SEQUENCE reported failure: %v", resDrop.Messages)
	}

	// Verify it's gone
	if _, err := coord.catalog.GetSequence("test_seq"); err == nil {
		t.Fatalf("expected error getting dropped sequence, got nil")
	}

	// 6. DROP SEQUENCE IF EXISTS on non-existent
	resDropIE, err := coord.ExecuteSessionSQLContext(ctx, sessID, "DROP SEQUENCE IF EXISTS nonexistent_seq;")
	if err != nil {
		t.Fatalf("DROP SEQUENCE IF EXISTS failed: %v", err)
	}
	if !resDropIE.Success {
		t.Fatalf("DROP SEQUENCE IF EXISTS reported failure: %v", resDropIE.Messages)
	}
}
