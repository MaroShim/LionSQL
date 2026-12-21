//go:build wiredtiger

package backup_test

import (
	"testing"

	"lionsql/pkg/backup"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/storage/wiredtiger"
)

func TestPITR_ApplyWALRecordWithOptions_WiredTiger(t *testing.T) {
	wtDir := t.TempDir()
	eng := wiredtiger.New()
	if err := eng.Open(wtDir); err != nil {
		t.Fatalf("wiredtiger Open failed: %v", err)
	}
	defer func() { _ = eng.Close() }()

	schema := &storage.TableSchema{
		Name: "wt_pitr_cov",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "name", Type: storage.TypeVarChar, Precision: 32},
		},
	}
	schemaAlt := &storage.TableSchema{
		Name: "wt_pitr_cov",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "name", Type: storage.TypeVarChar, Precision: 64},
		},
	}

	var ddlSeen []memengine.WALOpType
	hook := func(op memengine.WALOp) {
		ddlSeen = append(ddlSeen, op.Type)
	}

	rec := memengine.WALRecord{
		LSN: 1,
		Ops: []memengine.WALOp{
			{Type: memengine.OpCreateTable, Table: "wt_pitr_cov", Schema: schema},
			{Type: memengine.OpInsert, Table: "wt_pitr_cov", Key: "1", Record: storage.Record{"id": storage.IntValue(1), "name": storage.StringValue("alice")}},
			{Type: memengine.OpUpdate, Table: "wt_pitr_cov", Key: "1", Record: storage.Record{"id": storage.IntValue(1), "name": storage.StringValue("bob")}},
			{Type: memengine.OpAlterTable, Table: "wt_pitr_cov", Schema: schemaAlt},
			{Type: memengine.OpDelete, Table: "wt_pitr_cov", Key: "1"},
			{Type: memengine.OpDropTable, Table: "wt_pitr_cov"},
		},
	}

	if err := backup.ApplyWALRecordWithOptions(eng, rec, hook); err != nil {
		t.Fatalf("ApplyWALRecordWithOptions failed: %v", err)
	}
	if len(ddlSeen) != 3 {
		t.Fatalf("expected 3 DDL hook calls (Create/Alter/Drop), got %d (%v)", len(ddlSeen), ddlSeen)
	}
}
