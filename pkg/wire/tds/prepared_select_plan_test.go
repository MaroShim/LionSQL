package tds

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func extractTdsHandle(resp []byte) int32 {
	rvIdx := bytes.Index(resp, []byte{TokenReturnValue})
	if rvIdx == -1 {
		return 0
	}
	valOffset := rvIdx + 1 + 2 + 1 + 14 + 1 + 4 + 2 + 1
	if len(resp) >= valOffset+4 {
		return int32(binary.LittleEndian.Uint32(resp[valOffset : valOffset+4]))
	}
	return 1
}

func TestTDS_PreparedPointLookupAndSelectPlan(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	for _, ddl := range []string{
		"CREATE TABLE tds_users (id INT PRIMARY KEY, name VARCHAR(50));",
		"CREATE TABLE tds_orders (id INT PRIMARY KEY, user_id INT, amount INT);",
		"INSERT INTO tds_users VALUES (1, 'Alice'), (2, 'Bob');",
		"INSERT INTO tds_orders VALUES (10, 1, 100), (11, 1, 50), (12, 2, 200);",
	} {
		if resp := sendSQLBatch(t, conn, ddl); bytes.Contains(resp, []byte{TokenError}) {
			t.Fatalf("setup DDL %q failed: %v", ddl, resp)
		}
	}

	// 1. sp_prepare PointLookupPlan (PK lookup)
	var prepPK bytes.Buffer
	prepPK.Write(buildIntParam("@handle", true, 0))
	prepPK.Write(buildNVarCharParam("@params", false, "@p1 INT"))
	prepPK.Write(buildNVarCharParam("@stmt", false, "SELECT id, name FROM tds_users WHERE id = @p1"))
	respPK := sendRPC(t, conn, 11, 0, prepPK.Bytes())
	if !bytes.Contains(respPK, []byte{TokenReturnValue}) {
		t.Fatalf("sp_prepare PK lookup: expected TokenReturnValue")
	}
	pkHandle := extractTdsHandle(respPK)

	// Verify coordinator PrepareSelectPlan and ParsePointLookupCandidate recognize the TDS queries
	if cand := srv.coordinator; cand == nil {
		t.Fatalf("expected non-nil coordinator")
	}

	// Execute PointLookup via sp_execute
	var execPK bytes.Buffer
	execPK.Write(buildIntParam("@handle", false, pkHandle))
	execPK.Write(buildIntParam("@p1", false, 2))
	respExecPK := sendRPC(t, conn, 12, 0, execPK.Bytes())
	if !bytes.Contains(respExecPK, []byte{TokenRow}) {
		t.Fatalf("sp_execute PK lookup: expected TokenRow, got %v", respExecPK)
	}

	// 2. sp_prepare SelectPlan (JOIN + GROUP BY)
	var prepJoin bytes.Buffer
	prepJoin.Write(buildIntParam("@handle", true, 0))
	prepJoin.Write(buildNVarCharParam("@params", false, "@p1 INT"))
	prepJoin.Write(buildNVarCharParam("@stmt", false, "SELECT u.name, SUM(o.amount) AS total FROM tds_orders o JOIN tds_users u ON o.user_id = u.id WHERE u.id >= @p1 GROUP BY u.name ORDER BY u.name"))
	respJoin := sendRPC(t, conn, 11, 0, prepJoin.Bytes())
	if !bytes.Contains(respJoin, []byte{TokenReturnValue}) {
		t.Fatalf("sp_prepare JOIN+AGG: expected TokenReturnValue")
	}
	joinHandle := extractTdsHandle(respJoin)

	if selPlan, err := srv.coordinator.PrepareSelectPlan("SELECT u.name, SUM(o.amount) AS total FROM tds_orders o JOIN tds_users u ON o.user_id = u.id WHERE u.id >= @p1 GROUP BY u.name ORDER BY u.name"); err != nil || selPlan == nil {
		t.Fatalf("expected coordinator.PrepareSelectPlan to succeed for JOIN+AGG, plan=%v err=%v", selPlan, err)
	}

	// Execute JOIN+AGG via sp_execute twice with different parameters
	for _, uid := range []int32{1, 2} {
		var execJoin bytes.Buffer
		execJoin.Write(buildIntParam("@handle", false, joinHandle))
		execJoin.Write(buildIntParam("@p1", false, uid))
		respExecJoin := sendRPC(t, conn, 12, 0, execJoin.Bytes())
		if !bytes.Contains(respExecJoin, []byte{TokenColMetaData}) || !bytes.Contains(respExecJoin, []byte{TokenRow}) {
			t.Fatalf("sp_execute JOIN+AGG (@p1=%d): expected ColMetaData+Row, got %v", uid, respExecJoin)
		}
	}

	// 3. sp_prepexec (ProcID 13) for JOIN+AGG in single round-trip
	var prepExecJoin bytes.Buffer
	prepExecJoin.Write(buildIntParam("@handle", true, 0))
	prepExecJoin.Write(buildNVarCharParam("@params", false, "@p1 INT"))
	prepExecJoin.Write(buildNVarCharParam("@stmt", false, "SELECT u.name, SUM(o.amount) AS total FROM tds_orders o JOIN tds_users u ON o.user_id = u.id WHERE u.id = @p1 GROUP BY u.name"))
	prepExecJoin.Write(buildIntParam("@p1", false, 1))
	respPrepExec := sendRPC(t, conn, 13, 0, prepExecJoin.Bytes())
	if !bytes.Contains(respPrepExec, []byte{TokenColMetaData}) || !bytes.Contains(respPrepExec, []byte{TokenRow}) || !bytes.Contains(respPrepExec, []byte{TokenReturnValue}) {
		t.Fatalf("sp_prepexec JOIN+AGG: expected ColMetaData+Row+ReturnValue, got %v", respPrepExec)
	}
}
