package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/wiredtiger"
)

func TestRepro_Redmine_RenameColumnInTx_WT(t *testing.T) {
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("open WT: %v", err)
	}
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sess := "repro_redmine_wt"
	stmts := []string{
		`CREATE TABLE "users" ("id" SERIAL PRIMARY KEY, "login" VARCHAR(255) NOT NULL, "mail_notification" BOOLEAN DEFAULT true NOT NULL)`,
		`INSERT INTO "users" ("login") VALUES ('anon')`,
		`BEGIN`,
		`ALTER TABLE "users" RENAME COLUMN "mail_notification" TO "mail_notification_bool"`,
		`ALTER TABLE "users" ADD "mail_notification" character varying DEFAULT '' NOT NULL`,
		`UPDATE "users" SET mail_notification = 'all' WHERE (mail_notification_bool = TRUE)`,
		`UPDATE "users" SET mail_notification = 'only_my_events' WHERE (mail_notification NOT IN ('all', 'selected'))`,
		`COMMIT`,
	}
	for _, q := range stmts {
		res, err := coord.ExecuteSessionSQL(sess, q)
		if err != nil {
			t.Fatalf("stmt %q failed: %v", q, err)
		}
		t.Logf("OK rows=%d: %s", res.RowsAffected, q)
		if q == `INSERT INTO "users" ("login") VALUES ('anon')` {
			r2, _ := coord.ExecuteSessionSQL(sess, `SELECT * FROM "users"`)
			t.Logf("  after INSERT: %v", r2.Rows)
		}
		if q == `ALTER TABLE "users" RENAME COLUMN "mail_notification" TO "mail_notification_bool"` {
			r2, _ := coord.ExecuteSessionSQL(sess, `SELECT * FROM "users"`)
			t.Logf("  after RENAME: %v", r2.Rows)
		}
		if q == `ALTER TABLE "users" ADD "mail_notification" character varying DEFAULT '' NOT NULL` {
			r2, _ := coord.ExecuteSessionSQL(sess, `SELECT * FROM "users"`)
			t.Logf("  after ADD: %v", r2.Rows)
		}
	}
	res, err := coord.ExecuteSessionSQL(sess, `SELECT "login", "mail_notification_bool", "mail_notification" FROM "users"`)
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	t.Logf("FINAL rows=%v", res.Rows)
}

func TestRepro_Redmine_RenameColumn_ReopenPersistence_WT(t *testing.T) {
	dir := t.TempDir()
	eng := wiredtiger.New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("open WT: %v", err)
	}
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	sess := "repro_redmine_reopen"
	for _, q := range []string{
		`CREATE TABLE users_reopen (id INT PRIMARY KEY, note VARCHAR(40) NOT NULL DEFAULT 'def', tmp_drop INT)`,
		`INSERT INTO users_reopen (id, note, tmp_drop) VALUES (1, 'kept', 99)`,
		`ALTER TABLE users_reopen RENAME COLUMN note TO note_label`,
		`INSERT INTO users_reopen (id, tmp_drop) VALUES (2, 100)`,
		`ALTER TABLE users_reopen DROP COLUMN tmp_drop`,
	} {
		if _, err := coord.ExecuteSessionSQL(sess, q); err != nil {
			coord.Close()
			eng.Close()
			t.Fatalf("stmt %q failed: %v", q, err)
		}
	}
	coord.Close()
	if err := eng.Close(); err != nil {
		t.Fatalf("close WT: %v", err)
	}

	eng2 := wiredtiger.New()
	if err := eng2.Open(dir); err != nil {
		t.Fatalf("reopen WT: %v", err)
	}
	defer eng2.Close()
	cat2 := catalog.New(eng2)
	coord2 := NewCoordinator(cat2, eng2, DefaultConfig())
	defer coord2.Close()

	res, err := coord2.ExecuteSQL(`SELECT id, note_label FROM users_reopen ORDER BY id ASC`)
	if err != nil {
		t.Fatalf("SELECT after reopen failed: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 rows after reopen, got %d: %v", len(res.Rows), res.Rows)
	}
	if got := res.Rows[0]["note_label"]; got != "kept" {
		t.Fatalf("row 1 note_label = %v, want %q", got, "kept")
	}
	if got := res.Rows[1]["note_label"]; got != "def" {
		t.Fatalf("row 2 note_label = %v, want %q", got, "def")
	}
}
