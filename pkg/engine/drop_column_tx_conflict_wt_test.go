//go:build cgo && wiredtiger

package engine_test

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/wiredtiger"
)

// TestWT_DropColumn_InActiveTx_AfterUpdate verifies that ALTER TABLE ... DROP COLUMN
// inside an explicit transaction after UPDATE on the same table re-encodes rows on the
// active transaction's WT_SESSION without triggering WT_ROLLBACK (-31800).
func TestWT_DropColumn_InActiveTx_AfterUpdate(t *testing.T) {
	dir := t.TempDir()
	eng := wiredtiger.New()
	if err := eng.Open(dir); err != nil {
		t.Fatalf("wiredtiger.Open failed: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSessionSQL("s_drop_tx", `
		CREATE TABLE users (id INT PRIMARY KEY, mail_notification VARCHAR(32), name VARCHAR(50));
		INSERT INTO users VALUES (1, 'all', 'Alice'), (2, 'only_assigned', 'Bob');
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// Simulate Redmine migration: BEGIN -> RENAME COLUMN -> ADD COLUMN -> UPDATE -> DROP COLUMN -> COMMIT
	if _, err := coord.ExecuteSessionSQL("s_drop_tx", `
		BEGIN TRANSACTION;
		ALTER TABLE users RENAME COLUMN mail_notification TO mail_notification_bool;
		ALTER TABLE users ADD COLUMN mail_notification VARCHAR(32) DEFAULT '';
		UPDATE users SET mail_notification = 'selected' WHERE id = 1;
		ALTER TABLE users DROP COLUMN mail_notification_bool;
		COMMIT;
	`); err != nil {
		t.Fatalf("in-transaction DROP COLUMN after UPDATE failed: %v", err)
	}

	res, err := coord.ExecuteSessionSQL("s_drop_tx", `SELECT id, mail_notification, name FROM users ORDER BY id;`)
	if err != nil {
		t.Fatalf("select after commit failed: %v", err)
	}
	if len(res.Rows) != 2 || res.Rows[0]["mail_notification"] != "selected" || res.Rows[1]["name"] != "Bob" {
		t.Fatalf("unexpected rows after DROP COLUMN commit: %+v", res.Rows)
	}
}
