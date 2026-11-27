package tds

import (
	"bytes"
	"encoding/binary"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/proc"
	"lionsql/pkg/storage/memengine"
)

// TestTDS_PreparedStatement_SchemaMutation_Invalidation verifies that when DDL mutates a table schema,
// any existing prepared statements in the TDS session referencing dropped columns are invalidated and fail
// with Msg 207 instead of executing stale bytecode against a mutated schema ([AUDIT-PLAN-CACHE-DDL-INVALIDATION-1]).
func TestTDS_PreparedStatement_SchemaMutation_Invalidation(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	// Create test table with 3 columns and insert 1 row
	_ = sendSQLBatch(t, conn, `CREATE TABLE t_cache_audit (id INT PRIMARY KEY, name VARCHAR(50), age INT);`)
	_ = sendSQLBatch(t, conn, `INSERT INTO t_cache_audit (id, name, age) VALUES (1, 'Alice', 30);`)

	// 1. sp_prepare (ProcID 11): Prepare query referencing 'age'
	var prepParams bytes.Buffer
	prepParams.Write(buildIntParam("@handle", true, 0))
	prepParams.Write(buildNVarCharParam("@params", false, "@p1 INT"))
	prepParams.Write(buildNVarCharParam("@stmt", false, "SELECT id, name, age FROM t_cache_audit WHERE id = @p1;"))

	respPrep := sendRPC(t, conn, 11, 0, prepParams.Bytes())
	if !bytes.Contains(respPrep, []byte{TokenReturnValue}) {
		t.Fatalf("sp_prepare: expected TokenReturnValue (0xAC) for @handle")
	}

	rvIdx := bytes.Index(respPrep, []byte{TokenReturnValue})
	valOffset := rvIdx + 1 + 2 + 1 + 14 + 1 + 4 + 2 + 1
	var handle int32 = 1
	if len(respPrep) >= valOffset+4 {
		handle = int32(binary.LittleEndian.Uint32(respPrep[valOffset : valOffset+4]))
	}

	// 2. sp_execute (ProcID 12): Execute before schema mutation (must succeed)
	var execParams bytes.Buffer
	execParams.Write(buildIntParam("@handle", false, handle))
	execParams.Write(buildIntParam("@p1", false, 1))

	respExec := sendRPC(t, conn, 12, 0, execParams.Bytes())
	if !bytes.Contains(respExec, []byte{TokenRow}) {
		t.Fatalf("sp_execute before DDL: expected TokenRow (0xD1), got: %v", respExec)
	}

	// 3. Mutate table schema: DROP COLUMN age
	dropResp := sendSQLBatch(t, conn, `ALTER TABLE t_cache_audit DROP COLUMN age;`)
	if bytes.Contains(dropResp, []byte{TokenError}) {
		t.Fatalf("ALTER TABLE DROP COLUMN failed: %v", dropResp)
	}

	// 4. sp_execute (ProcID 12) again after DDL:
	// The statement references dropped column 'age', so re-validation/re-compilation must detect
	// the missing column and return TokenError (Msg 207) instead of succeeding with stale bytecode!
	var execParams2 bytes.Buffer
	execParams2.Write(buildIntParam("@handle", false, handle))
	execParams2.Write(buildIntParam("@p1", false, 1))

	respExec2 := sendRPC(t, conn, 12, 0, execParams2.Bytes())
	if !bytes.Contains(respExec2, []byte{TokenError}) {
		t.Fatalf("sp_execute after DDL: expected TokenError (0xAA) due to dropped column 'age', but got: %v", respExec2)
	}
}

// TestCoordinator_DDL_Invalidates_ASTPlanCache verifies that DDL invalidation hooks in Coordinator
// also clear the AST proc.PlanCache so stale parsed AST trees are never retained.
func TestCoordinator_DDL_Invalidates_ASTPlanCache(t *testing.T) {
	eng := memengine.New()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())

	pc := coord.PlanCache()
	if pc == nil {
		t.Fatalf("expected non-nil PlanCache on Coordinator")
	}

	// Seed an AST plan into PlanCache
	dummyProc := &proc.CreateProcStmt{
		Name: "dbo.test_proc",
	}
	pc.PutByName("dbo.test_proc", dummyProc)

	if pc.Len() == 0 {
		t.Fatalf("expected PlanCache to contain seeded entry")
	}

	// Trigger DDL invalidation
	coord.InvalidatePKBypassCache()

	if pc.Len() != 0 {
		t.Fatalf("expected PlanCache to be cleared after InvalidatePKBypassCache, but Len() = %d", pc.Len())
	}
}
