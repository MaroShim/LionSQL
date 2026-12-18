package wire

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"net"
	"testing"

	_ "github.com/lib/pq"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestPGWire_E2E_Regressions(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("eng.Open failed: %v", err)
	}
	defer func() { _ = eng.Close() }()
	cat := catalog.New(eng)

	srv := NewServer("127.0.0.1:0", cat, eng)
	if err := srv.Start(); err != nil {
		t.Fatalf("srv.Start failed: %v", err)
	}
	defer func() { _ = srv.Close() }()

	tcpAddr, ok := srv.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("expected *net.TCPAddr")
	}
	dsn := fmt.Sprintf("postgres://postgres:secret@127.0.0.1:%d/test?sslmode=disable", tcpAddr.Port)

	// 1. Text-format BYTEA parameter (OID 17) must not be double-hex-encoded
	t.Run("TextFormatByteaRoundTrip", func(t *testing.T) {
		val := decodeTextParamValue(`\x6e756c6c`, 17)
		if val.Type != storage.TypeBinary || val.BinVal != "null" {
			t.Fatalf("expected TypeBinary('null'), got %+v", val)
		}
		sv := storage.BinaryValue([]byte("null"))
		formatted := formatParamForSQL(`\x6e756c6c`, 17, sv)
		if formatted != `'\x6e756c6c'` {
			t.Fatalf("expected single hex '\\x6e756c6c', got %q", formatted)
		}
	})

	// 2. SchemaVersion invalidation must not recompile virtual catalog queries (pg_tables) into VDBE
	t.Run("SchemaVersionInvalidationVirtualCatalog", func(t *testing.T) {
		db, err := sql.Open("postgres", dsn)
		if err != nil {
			t.Fatalf("sql.Open failed: %v", err)
		}
		defer db.Close()

		ctx := context.Background()
		stmt, err := db.PrepareContext(ctx, "SELECT tablename FROM pg_tables WHERE schemaname = $1")
		if err != nil {
			t.Fatalf("PrepareContext failed: %v", err)
		}
		defer stmt.Close()

		rows1, err := stmt.QueryContext(ctx, "public")
		if err != nil {
			t.Fatalf("first QueryContext failed: %v", err)
		}
		defer rows1.Close()
		if err := rows1.Err(); err != nil {
			t.Fatalf("first rows1.Err failed: %v", err)
		}

		if _, err := db.ExecContext(ctx, "CREATE TABLE pg_schema_inval_t (id INT PRIMARY KEY);"); err != nil {
			t.Fatalf("CREATE TABLE failed: %v", err)
		}

		rows2, err := stmt.QueryContext(ctx, "public")
		if err != nil {
			t.Fatalf("second QueryContext after DDL failed: %v", err)
		}
		defer rows2.Close()

		found := false
		for rows2.Next() {
			var tbl string
			if err := rows2.Scan(&tbl); err == nil && tbl == "pg_schema_inval_t" {
				found = true
			}
		}
		if err := rows2.Err(); err != nil {
			t.Fatalf("rows2.Err failed: %v", err)
		}
		if !found {
			t.Fatalf("expected pg_tables to list pg_schema_inval_t after DDL")
		}
	})

	// 3. Verify lib/pq []byte round-trip over real PGWire preserves exact bytes
	t.Run("LibPQByteaRoundTrip", func(t *testing.T) {
		db, err := sql.Open("postgres", dsn)
		if err != nil {
			t.Fatalf("sql.Open failed: %v", err)
		}
		defer db.Close()

		if _, err := db.Exec(`CREATE TABLE bytea_rt (id INT PRIMARY KEY, payload BYTEA);`); err != nil {
			t.Fatalf("CREATE TABLE failed: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO bytea_rt (id, payload) VALUES ($1, $2);`, 1, []byte("null")); err != nil {
			t.Fatalf("INSERT failed: %v", err)
		}
		var got []byte
		if err := db.QueryRow(`SELECT payload FROM bytea_rt WHERE id = $1;`, 1).Scan(&got); err != nil {
			t.Fatalf("SELECT failed: %v", err)
		}
		if !bytes.Equal(got, []byte("null")) {
			t.Fatalf("expected []byte('null'), got %q (%x)", string(got), got)
		}
	})
}
