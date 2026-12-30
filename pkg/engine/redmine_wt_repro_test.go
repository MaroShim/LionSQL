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
