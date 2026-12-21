package tds

import (
	"bytes"
	"context"
	"io"
	"net"
	"testing"
	"time"

	"lionsql/pkg/engine"
)

type slotTestConn struct {
	written bytes.Buffer
}

func (c *slotTestConn) Read(b []byte) (int, error)         { return 0, io.EOF }
func (c *slotTestConn) Write(b []byte) (int, error)        { return c.written.Write(b) }
func (c *slotTestConn) Close() error                       { return nil }
func (c *slotTestConn) LocalAddr() net.Addr                { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1433} }
func (c *slotTestConn) RemoteAddr() net.Addr               { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50000} }
func (c *slotTestConn) SetDeadline(t time.Time) error      { return nil }
func (c *slotTestConn) SetReadDeadline(t time.Time) error  { return nil }
func (c *slotTestConn) SetWriteDeadline(t time.Time) error { return nil }
func (c *slotTestConn) Reset()                             { c.written.Reset() }

func TestTDS_VDBESlotFastPath_NamedPositionalNullAndErrors(t *testing.T) {
	srv := setupTestServer(t)
	coord := srv.coordinator

	if _, err := coord.ExecuteSessionSQL("tds_setup", `CREATE TABLE tds_slot_t (id INT PRIMARY KEY, name VARCHAR(50))`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL("tds_setup", `
		CREATE PROCEDURE sp_tds_slot @id INT, @name VARCHAR(50) = 'def_tds' AS
		BEGIN
			INSERT INTO tds_slot_t (id, name) VALUES (@id, @name);
			SELECT id, name FROM tds_slot_t WHERE id = @id;
		END
	`); err != nil {
		t.Fatalf("create proc: %v", err)
	}

	plan := coord.PrepareQueryPlanForSession("tds_setup", "EXEC sp_tds_slot @id = @p1, @name = @p2", engine.DialectTSQL)
	if plan == nil || plan.Program == nil {
		t.Fatalf("failed to resolve sp_tds_slot program")
	}
	prog := plan.Program

	conn := &slotTestConn{}
	sess := &ConnectionSession{SessionID: "tds_slot_sess", PacketSize: 4096}

	// 1. Named RPC parameters
	conn.Reset()
	handled := srv.executeVDBEPreparedFastPath(
		context.Background(),
		conn,
		prog,
		[]RPCParam{
			{Name: "@id", Value: int64(1)},
			{Name: "@name", Value: "named_ok"},
		},
		sess,
		nil,
		nil,
		nil,
	)
	if !handled {
		t.Fatalf("expected named RPC fast-path to be handled")
	}

	// 2. Positional RPC parameters with NULL
	conn.Reset()
	handled = srv.executeVDBEPreparedFastPath(
		context.Background(),
		conn,
		prog,
		[]RPCParam{
			{Value: int64(2)},
			{Value: nil},
		},
		sess,
		nil,
		[]string{"@id", "@name"},
		prog.ResolvePositionalParamSlots(2, []string{"@id", "@name"}),
	)
	if !handled {
		t.Fatalf("expected positional NULL RPC fast-path to be handled")
	}

	// 3. Omitted parameter with DEFAULT value
	conn.Reset()
	handled = srv.executeVDBEPreparedFastPath(
		context.Background(),
		conn,
		prog,
		[]RPCParam{
			{Name: "@id", Value: int64(3)},
		},
		sess,
		nil,
		nil,
		nil,
	)
	if !handled {
		t.Fatalf("expected default param RPC fast-path to be handled")
	}

	// Verify all 3 rows were inserted accurately
	res, err := coord.ExecuteSessionSQL("tds_setup", `SELECT id, name FROM tds_slot_t ORDER BY id`)
	if err != nil {
		t.Fatalf("select verify: %v", err)
	}
	if len(res.Rows) != 3 {
		t.Fatalf("expected 3 rows, got %d: %+v", len(res.Rows), res.Rows)
	}
	if res.Rows[0]["name"] != "named_ok" || res.Rows[1]["name"] != nil || res.Rows[2]["name"] != "def_tds" {
		t.Fatalf("unexpected row values: %+v", res.Rows)
	}

	// 4. Unknown named parameter must still return Msg 8145 error
	conn.Reset()
	handled = srv.executeVDBEPreparedFastPath(
		context.Background(),
		conn,
		prog,
		[]RPCParam{{Name: "@bogus", Value: int64(1)}},
		sess,
		nil,
		nil,
		nil,
	)
	if !handled {
		t.Fatalf("expected unknown param error to be handled")
	}
	if !containsMsg8145(conn.written.Bytes()) {
		t.Fatalf("expected TDS error token for @bogus parameter")
	}
}

func containsMsg8145(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	var ascii []byte
	for i := 0; i < len(b); i++ {
		if b[i] != 0 {
			ascii = append(ascii, b[i])
		}
	}
	return bytes.Contains(ascii, []byte("not a parameter for procedure"))
}
