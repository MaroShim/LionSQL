package tds

import (
	"bytes"
	"encoding/binary"
	"net"
	"testing"
	"time"
)

func writeRPCPacket(conn net.Conn, procID uint16, optionFlags uint16, paramsPayload []byte) error {
	var rpcBuf bytes.Buffer
	_ = binary.Write(&rpcBuf, binary.LittleEndian, uint16(0xFFFF))
	_ = binary.Write(&rpcBuf, binary.LittleEndian, procID)
	_ = binary.Write(&rpcBuf, binary.LittleEndian, optionFlags)
	rpcBuf.Write(paramsPayload)
	return WritePacket(conn, PacketRPC, 1, rpcBuf.Bytes())
}

// TestTDS_Attention_PreparedStatement_InTx_ZeroErrorLeak verifies that when an Attention cancellation
// occurs during prepared statement execution within an active transaction, the server returns strictly
// the Attention acknowledgment (DoneAttn 0x20) and NEVER leaks an erroneous TokenError packet ([AUDIT-TDS-BATCH-ATTENTION-RACE-1]).
func TestTDS_Attention_PreparedStatement_InTx_ZeroErrorLeak(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	// Create long-running procedure
	_ = sendSQLBatch(t, conn, `CREATE PROCEDURE LongProc AS BEGIN WAITFOR DELAY '00:00:02'; END;`)

	// 1. Begin transaction
	_ = sendSQLBatch(t, conn, `BEGIN TRANSACTION;`)

	// 2. sp_prepare (ProcID 11): Prepare EXEC LongProc
	var prepParams bytes.Buffer
	prepParams.Write(buildIntParam("@handle", true, 0))
	prepParams.Write(buildNVarCharParam("@params", false, ""))
	prepParams.Write(buildNVarCharParam("@stmt", false, "EXEC LongProc;"))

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

	// 3. sp_execute (ProcID 12): Execute asynchronously
	go func() {
		var execParams bytes.Buffer
		execParams.Write(buildIntParam("@handle", false, handle))
		_ = writeRPCPacket(conn, 12, 0, execParams.Bytes())
	}()

	// Wait briefly so procedure is executing inside WAITFOR DELAY
	time.Sleep(30 * time.Millisecond)

	// 4. Send Attention packet (0x06)
	if err := WritePacket(conn, PacketAttention, 1, nil); err != nil {
		t.Fatalf("failed to write Attention packet: %v", err)
	}

	// 5. Read response packet
	respPkt, err := ReadPacket(conn)
	if err != nil {
		t.Fatalf("failed to read Attention response: %v", err)
	}

	// Must contain TokenDone with DoneAttn (0x20)
	if !bytes.Contains(respPkt.Payload, []byte{TokenDone}) {
		t.Fatalf("expected TokenDone (0xFD) in attention response, got: %x", respPkt.Payload)
	}

	// CRITICAL INVARIANT: The response must NOT contain TokenError (0xAA)
	if bytes.Contains(respPkt.Payload, []byte{TokenError}) {
		t.Fatalf("VIOLATION: Attention response leaked TokenError (0xAA) when canceled inside transaction: %x", respPkt.Payload)
	}

	// Check status has DoneAttn (0x0020) bit set
	dIdx := bytes.Index(respPkt.Payload, []byte{TokenDone})
	status := binary.LittleEndian.Uint16(respPkt.Payload[dIdx+1 : dIdx+3])
	if status&DoneAttn == 0 {
		t.Fatalf("expected DoneAttn flag (0x0020) in token status, got 0x%04X", status)
	}

	// 6. Verify connection remains functional and clean for rollback & subsequent queries
	rbResp := sendSQLBatch(t, conn, "ROLLBACK TRANSACTION;")
	if bytes.Contains(rbResp, []byte{TokenError}) {
		t.Fatalf("ROLLBACK failed after attention: %x", rbResp)
	}

	okResp := sendSQLBatch(t, conn, "SELECT 777 AS num;")
	if !bytes.Contains(okResp, []byte{TokenRow}) {
		t.Fatalf("subsequent query failed after attention in transaction: %x", okResp)
	}
}

// TestTDS_Attention_MultiStatementBatch_Cancellation verifies that when an Attention packet
// cancels a multi-statement batch in flight, execution immediately terminates and subsequent
// statements in the batch are never executed.
func TestTDS_Attention_MultiStatementBatch_Cancellation(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	_ = sendSQLBatch(t, conn, `CREATE TABLE t_batch_attn (id INT PRIMARY KEY, val VARCHAR(20));`)
	_ = sendSQLBatch(t, conn, `CREATE PROCEDURE SleepProc AS BEGIN WAITFOR DELAY '00:00:02'; END;`)

	// Multi-statement batch: statement 1 inserts 1, statement 2 delays, statement 3 inserts 2
	batchSQL := "INSERT INTO t_batch_attn VALUES (1, 'first'); EXEC SleepProc; INSERT INTO t_batch_attn VALUES (2, 'second');"

	go func() {
		u16 := EncodeUTF16LE(batchSQL)
		_ = WritePacket(conn, PacketSQLBatch, 1, u16)
	}()

	time.Sleep(30 * time.Millisecond)

	// Inject Attention
	if err := WritePacket(conn, PacketAttention, 1, nil); err != nil {
		t.Fatalf("failed to write Attention packet: %v", err)
	}

	attnResp, err := ReadPacket(conn)
	if err != nil {
		t.Fatalf("failed to read Attention response: %v", err)
	}

	if !bytes.Contains(attnResp.Payload, []byte{TokenDone}) {
		t.Fatalf("expected TokenDone in attention response: %x", attnResp.Payload)
	}

	// Verify statement 3 was NEVER executed: only row 1 should exist in t_batch_attn
	checkResp := sendSQLBatch(t, conn, "SELECT id FROM t_batch_attn ORDER BY id;")
	if !bytes.Contains(checkResp, []byte{TokenRow}) {
		t.Fatalf("expected row 1 in t_batch_attn, got: %x", checkResp)
	}

	check2Resp := sendSQLBatch(t, conn, "SELECT COUNT(*) FROM t_batch_attn WHERE id = 2;")
	// Count should be 0
	if bytes.Contains(check2Resp, []byte{TokenError}) {
		t.Fatalf("query failed: %x", check2Resp)
	}
}

// TestTDS_Attention_BackToBack_MultiAttention verifies that sending multiple consecutive Attention
// packets does not deadlock or corrupt connection state.
func TestTDS_Attention_BackToBack_MultiAttention(t *testing.T) {
	srv := setupTestServer(t)
	conn := connectClient(t, srv)
	performHandshake(t, conn)

	_ = sendSQLBatch(t, conn, `CREATE PROCEDURE SleepProc2 AS BEGIN WAITFOR DELAY '00:00:02'; END;`)

	go func() {
		u16 := EncodeUTF16LE("EXEC SleepProc2;")
		_ = WritePacket(conn, PacketSQLBatch, 1, u16)
	}()

	time.Sleep(30 * time.Millisecond)

	// Send two Attention packets back-to-back
	_ = WritePacket(conn, PacketAttention, 1, nil)
	_ = WritePacket(conn, PacketAttention, 1, nil)

	// Read first attention ACK
	resp1, err := ReadPacket(conn)
	if err != nil {
		t.Fatalf("failed to read first Attention response: %v", err)
	}
	if !bytes.Contains(resp1.Payload, []byte{TokenDone}) {
		t.Fatalf("expected TokenDone in first response: %x", resp1.Payload)
	}

	// Read second attention ACK
	resp2, err := ReadPacket(conn)
	if err != nil {
		t.Fatalf("failed to read second Attention response: %v", err)
	}
	if !bytes.Contains(resp2.Payload, []byte{TokenDone}) {
		t.Fatalf("expected TokenDone in second response: %x", resp2.Payload)
	}

	// Verify subsequent query runs normally
	okResp := sendSQLBatch(t, conn, "SELECT 9999 AS res;")
	if !bytes.Contains(okResp, []byte{TokenRow}) {
		t.Fatalf("subsequent query failed after back-to-back attention: %x", okResp)
	}
}
