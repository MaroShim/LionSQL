//go:build cgo && wiredtiger

package wire_test

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/microsoft/go-mssqldb"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/wiredtiger"
	"lionsql/pkg/wire"
	"lionsql/pkg/wire/tds"
)

func startWT_DualWire(t *testing.T, dir string) (*wire.Server, int, *tds.Server, int, func()) {
	t.Helper()
	eng := wiredtiger.New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("wiredtiger.Open(%s) failed: %v", dir, err)
	}
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())

	pgSrv := wire.NewServerWithCoordinator("127.0.0.1:0", cat, eng, coord.BytecodePlanCache(), coord)
	if err := pgSrv.Start(); err != nil {
		coord.Close()
		eng.Close()
		t.Fatalf("PGWire start failed: %v", err)
	}
	pgPort := pgSrv.Addr().(*net.TCPAddr).Port

	tdsSrv := tds.NewServerWithCoordinator("127.0.0.1:0", cat, eng, coord.BytecodePlanCache(), coord)
	if err := tdsSrv.Start(); err != nil {
		pgSrv.Close()
		coord.Close()
		eng.Close()
		t.Fatalf("TDS start failed: %v", err)
	}
	tdsPort := tdsSrv.Addr().(*net.TCPAddr).Port

	cleanup := func() {
		tdsSrv.Close()
		pgSrv.Close()
		coord.Close()
		eng.Close()
	}
	return pgSrv, pgPort, tdsSrv, tdsPort, cleanup
}

// TestWT_MultiService_SingleInstance_DBIsolation verifies that multiple services
// (Gitea, Grafana, Metabase, Casdoor) can share a single WiredTiger LionSQL instance
// via PGWire and TDS with colliding table names, isolated metadata, and full
// persistence across server restart.
func TestWT_MultiService_SingleInstance_DBIsolation(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Phase 1: Boot single WiredTiger instance with PGWire + TDS
	_, pgPort, _, tdsPort, stop := startWT_DualWire(t, dir)

	adminConn, err := pgx.Connect(ctx, fmt.Sprintf("postgres://admin:@127.0.0.1:%d/postgres?sslmode=disable", pgPort))
	if err != nil {
		stop()
		t.Fatalf("admin PGWire connect failed: %v", err)
	}
	for _, db := range []string{"gitea_db", "grafana_db", "metabase_db", "casdoor_db"} {
		if _, err := adminConn.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s;", db)); err != nil {
			adminConn.Close(ctx)
			stop()
			t.Fatalf("CREATE DATABASE %s failed: %v", db, err)
		}
	}
	// Default DB table with same name "users" must remain isolated
	if _, err := adminConn.Exec(ctx, `CREATE TABLE users (id INT PRIMARY KEY, role VARCHAR(30)); INSERT INTO users VALUES (1, 'root-admin');`); err != nil {
		adminConn.Close(ctx)
		stop()
		t.Fatalf("default DB users setup failed: %v", err)
	}

	// Service 1: Gitea via PGWire (database=gitea_db)
	giteaConn, err := pgx.Connect(ctx, fmt.Sprintf("postgres://admin:@127.0.0.1:%d/gitea_db?sslmode=disable", pgPort))
	if err != nil {
		adminConn.Close(ctx)
		stop()
		t.Fatalf("gitea PGWire connect failed: %v", err)
	}
	if _, err := giteaConn.Exec(ctx, `
		CREATE TABLE users (id INT PRIMARY KEY, login VARCHAR(50));
		CREATE TABLE repositories (id INT PRIMARY KEY, owner_id INT, slug VARCHAR(50));
		INSERT INTO users VALUES (1, 'gitea-alice');
		INSERT INTO repositories VALUES (10, 1, 'lionsql');
	`); err != nil {
		t.Fatalf("gitea setup failed: %v", err)
	}

	// Service 2: Grafana via PGWire (database=grafana_db)
	grafanaConn, err := pgx.Connect(ctx, fmt.Sprintf("postgres://admin:@127.0.0.1:%d/grafana_db?sslmode=disable", pgPort))
	if err != nil {
		t.Fatalf("grafana PGWire connect failed: %v", err)
	}
	if _, err := grafanaConn.Exec(ctx, `
		CREATE TABLE users (id INT PRIMARY KEY, org_id INT, email VARCHAR(80));
		CREATE TABLE dashboards (id INT PRIMARY KEY, title VARCHAR(80));
		INSERT INTO users VALUES (1, 42, 'admin@grafana.local');
		INSERT INTO dashboards VALUES (100, 'LionSQL Metrics');
	`); err != nil {
		t.Fatalf("grafana setup failed: %v", err)
	}

	// Service 3: Metabase via TDS (Login7 database=metabase_db)
	metabaseDB, err := sql.Open("sqlserver", fmt.Sprintf("sqlserver://admin:@127.0.0.1:%d?database=metabase_db&encrypt=disable", tdsPort))
	if err != nil {
		t.Fatalf("metabase TDS open failed: %v", err)
	}
	var mbCurDB string
	if err := metabaseDB.QueryRowContext(ctx, `SELECT DB_NAME()`).Scan(&mbCurDB); err != nil || mbCurDB != "metabase_db" {
		t.Fatalf("metabase initial DB_NAME=%q err=%v", mbCurDB, err)
	}
	if _, err := metabaseDB.ExecContext(ctx, `
		CREATE TABLE users (id INT PRIMARY KEY, first_name VARCHAR(50));
		INSERT INTO users VALUES (1, 'MetabaseAdmin');
	`); err != nil {
		t.Fatalf("metabase setup failed: %v", err)
	}

	// Service 4: Casdoor via TDS (explicit USE casdoor_db on single connection)
	casdoorDB, err := sql.Open("sqlserver", fmt.Sprintf("sqlserver://admin:@127.0.0.1:%d?encrypt=disable", tdsPort))
	if err != nil {
		t.Fatalf("casdoor TDS open failed: %v", err)
	}
	casdoorConn, err := casdoorDB.Conn(ctx)
	if err != nil {
		t.Fatalf("casdoor TDS conn failed: %v", err)
	}
	if _, err := casdoorConn.ExecContext(ctx, `USE casdoor_db;`); err != nil {
		t.Fatalf("USE casdoor_db failed: %v", err)
	}
	if _, err := casdoorConn.ExecContext(ctx, `
		CREATE TABLE users (id INT PRIMARY KEY, owner VARCHAR(50));
		INSERT INTO users VALUES (1, 'built-in');
	`); err != nil {
		t.Fatalf("casdoor setup failed: %v", err)
	}

	verifyAllServices := func(phase string, aConn, gtConn, gfConn *pgx.Conn, mbDB *sql.DB, cdConn *sql.Conn) {
		var role string
		if err := aConn.QueryRow(ctx, `SELECT role FROM users WHERE id = 1`).Scan(&role); err != nil || role != "root-admin" {
			t.Fatalf("[%s] default DB users mismatch: role=%q err=%v", phase, role, err)
		}

		var login string
		if err := gtConn.QueryRow(ctx, `SELECT login FROM users WHERE id = 1`).Scan(&login); err != nil || login != "gitea-alice" {
			t.Fatalf("[%s] gitea_db users mismatch: login=%q err=%v", phase, login, err)
		}
		var slug string
		if err := gtConn.QueryRow(ctx, `SELECT r.slug FROM repositories r JOIN users u ON r.owner_id = u.id WHERE u.id = 1`).Scan(&slug); err != nil || slug != "lionsql" {
			t.Fatalf("[%s] gitea_db JOIN mismatch: slug=%q err=%v", phase, slug, err)
		}

		var orgID int
		var email string
		if err := gfConn.QueryRow(ctx, `SELECT org_id, email FROM users WHERE id = 1`).Scan(&orgID, &email); err != nil || orgID != 42 || email != "admin@grafana.local" {
			t.Fatalf("[%s] grafana_db users mismatch: org=%d email=%q err=%v", phase, orgID, email, err)
		}

		var firstName string
		if err := mbDB.QueryRowContext(ctx, `SELECT first_name FROM users WHERE id = 1`).Scan(&firstName); err != nil || firstName != "MetabaseAdmin" {
			t.Fatalf("[%s] metabase_db users mismatch: firstName=%q err=%v", phase, firstName, err)
		}

		var owner string
		if err := cdConn.QueryRowContext(ctx, `SELECT owner FROM users WHERE id = 1`).Scan(&owner); err != nil || owner != "built-in" {
			t.Fatalf("[%s] casdoor_db users mismatch: owner=%q err=%v", phase, owner, err)
		}

		// Cross-DB 3-tier read from default DB
		var crossLogin string
		if err := aConn.QueryRow(ctx, `SELECT login FROM gitea_db.dbo.users WHERE id = 1`).Scan(&crossLogin); err != nil || crossLogin != "gitea-alice" {
			t.Fatalf("[%s] 3-tier cross-DB query failed: login=%q err=%v", phase, crossLogin, err)
		}

		// Metadata isolation: information_schema.tables on grafana_db must not leak gitea/metabase/casdoor or __db_
		rows, err := gfConn.Query(ctx, `SELECT table_name FROM information_schema.tables`)
		if err != nil {
			t.Fatalf("[%s] grafana information_schema.tables failed: %v", phase, err)
		}
		gfTables := make(map[string]bool)
		for rows.Next() {
			var tbl string
			if err := rows.Scan(&tbl); err != nil {
				rows.Close()
				t.Fatalf("[%s] scan table_name failed: %v", phase, err)
			}
			if strings.HasPrefix(tbl, "__db_") {
				rows.Close()
				t.Fatalf("[%s] internal prefix leaked in information_schema.tables: %s", phase, tbl)
			}
			gfTables[tbl] = true
		}
		rows.Close()
		if !gfTables["users"] || !gfTables["dashboards"] || gfTables["repositories"] {
			t.Fatalf("[%s] unexpected grafana_db tables: %v", phase, gfTables)
		}

		// Metadata isolation: TDS sys.tables on metabase_db must only show users
		tRows, err := mbDB.QueryContext(ctx, `SELECT name FROM sys.tables`)
		if err != nil {
			t.Fatalf("[%s] metabase sys.tables failed: %v", phase, err)
		}
		defer tRows.Close()
		mbTables := make(map[string]bool)
		for tRows.Next() {
			var tbl string
			if err := tRows.Scan(&tbl); err != nil {
				t.Fatalf("[%s] scan sys.tables failed: %v", phase, err)
			}
			mbTables[tbl] = true
		}
		if err := tRows.Err(); err != nil {
			t.Fatalf("[%s] sys.tables rows.Err failed: %v", phase, err)
		}
		if !mbTables["users"] || mbTables["dashboards"] || mbTables["repositories"] {
			t.Fatalf("[%s] unexpected metabase_db sys.tables: %v", phase, mbTables)
		}
	}

	verifyAllServices("before-restart", adminConn, giteaConn, grafanaConn, metabaseDB, casdoorConn)

	// Close all connections and shut down instance
	adminConn.Close(ctx)
	giteaConn.Close(ctx)
	grafanaConn.Close(ctx)
	metabaseDB.Close()
	casdoorConn.Close()
	casdoorDB.Close()
	stop()

	// Phase 2: Reopen same WiredTiger directory and verify hydrateLogicalDatabases + persistence
	_, pgPort2, _, tdsPort2, stop2 := startWT_DualWire(t, dir)
	defer stop2()

	adminConn2, err := pgx.Connect(ctx, fmt.Sprintf("postgres://admin:@127.0.0.1:%d/postgres?sslmode=disable", pgPort2))
	if err != nil {
		t.Fatalf("restarted admin PGWire connect failed: %v", err)
	}
	defer adminConn2.Close(ctx)

	giteaConn2, err := pgx.Connect(ctx, fmt.Sprintf("postgres://admin:@127.0.0.1:%d/gitea_db?sslmode=disable", pgPort2))
	if err != nil {
		t.Fatalf("restarted gitea PGWire connect failed: %v", err)
	}
	defer giteaConn2.Close(ctx)

	grafanaConn2, err := pgx.Connect(ctx, fmt.Sprintf("postgres://admin:@127.0.0.1:%d/grafana_db?sslmode=disable", pgPort2))
	if err != nil {
		t.Fatalf("restarted grafana PGWire connect failed: %v", err)
	}
	defer grafanaConn2.Close(ctx)

	metabaseDB2, err := sql.Open("sqlserver", fmt.Sprintf("sqlserver://admin:@127.0.0.1:%d?database=metabase_db&encrypt=disable", tdsPort2))
	if err != nil {
		t.Fatalf("restarted metabase TDS open failed: %v", err)
	}
	defer metabaseDB2.Close()

	casdoorDB2, err := sql.Open("sqlserver", fmt.Sprintf("sqlserver://admin:@127.0.0.1:%d?encrypt=disable", tdsPort2))
	if err != nil {
		t.Fatalf("restarted casdoor TDS open failed: %v", err)
	}
	defer casdoorDB2.Close()
	casdoorConn2, err := casdoorDB2.Conn(ctx)
	if err != nil {
		t.Fatalf("restarted casdoor TDS conn failed: %v", err)
	}
	defer casdoorConn2.Close()
	if _, err := casdoorConn2.ExecContext(ctx, `USE casdoor_db;`); err != nil {
		t.Fatalf("restarted USE casdoor_db failed: %v", err)
	}

	verifyAllServices("after-restart", adminConn2, giteaConn2, grafanaConn2, metabaseDB2, casdoorConn2)
}
