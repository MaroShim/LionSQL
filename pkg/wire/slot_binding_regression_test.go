package wire

import (
	"context"
	"net"
	"testing"

	"github.com/jackc/pgx/v5"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestPGWire_VDBESlotFastPath_IdentityNullAndFallback(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	srv := NewServer("127.0.0.1:0", cat, eng)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go srv.handleConnection(c)
		}
	}()
	defer ln.Close()

	conn, err := pgx.Connect(context.Background(), "postgres://postgres@"+ln.Addr().String()+"/postgres?sslmode=disable")
	if err != nil {
		t.Fatalf("pgx.Connect: %v", err)
	}
	defer conn.Close(context.Background())

	if _, err := conn.Exec(context.Background(), `CREATE TABLE pg_slot_t (id INT IDENTITY(1,1) PRIMARY KEY, name VARCHAR(50))`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := conn.Exec(context.Background(), `
		CREATE PROCEDURE sp_pg_slot_ins @id INT, @name VARCHAR(50) AS
		BEGIN
			INSERT INTO pg_slot_t (id, name) VALUES (@id, @name);
			SELECT id, name FROM pg_slot_t WHERE id = @id;
		END
	`); err != nil {
		t.Fatalf("create proc: %v", err)
	}

	// Extended query with explicit IDENTITY value (tests IdentityInsertAll) + non-null string
	var gotID string
	var gotName *string
	if err := conn.QueryRow(context.Background(), `EXEC sp_pg_slot_ins @id = $1, @name = $2`, int32(100), "slot_ok").Scan(&gotID, &gotName); err != nil {
		t.Fatalf("QueryRow slot fast-path: %v", err)
	}
	if gotID != "100" || gotName == nil || *gotName != "slot_ok" {
		t.Fatalf("got (%q, %v), want (\"100\", slot_ok)", gotID, gotName)
	}

	// Extended query with NULL parameter
	var nullName *string
	if err := conn.QueryRow(context.Background(), `EXEC sp_pg_slot_ins @id = $1, @name = $2`, int32(101), nil).Scan(&gotID, &nullName); err != nil {
		t.Fatalf("QueryRow NULL param: %v", err)
	}
	if gotID != "101" || nullName != nil {
		t.Fatalf("got (%q, %v), want (\"101\", nil)", gotID, nullName)
	}
}
