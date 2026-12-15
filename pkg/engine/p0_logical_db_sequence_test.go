package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestLogicalDB_SerialSequence_SetvalNextvalCurrval(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "logical_seq_sess"
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE DATABASE app_seq_db"); err != nil {
		t.Fatalf("create database: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "USE app_seq_db"); err != nil {
		t.Fatalf("use database: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE items (id SERIAL PRIMARY KEY, name VARCHAR(50))"); err != nil {
		t.Fatalf("create table: %v", err)
	}

	if _, err := coord.ExecuteSessionSQL(sessID, "SELECT setval('items_id_seq', 41)"); err != nil {
		t.Fatalf("setval in logical DB failed: %v", err)
	}
	resNext, err := coord.ExecuteSessionSQL(sessID, "SELECT nextval('items_id_seq') AS v")
	if err != nil {
		t.Fatalf("nextval in logical DB failed: %v", err)
	}
	if len(resNext.Rows) != 1 || resNext.Rows[0]["v"] != int64(42) {
		t.Fatalf("expected nextval=42, got %+v", resNext.Rows)
	}
	resCurr, err := coord.ExecuteSessionSQL(sessID, "SELECT currval('items_id_seq') AS v")
	if err != nil {
		t.Fatalf("currval in logical DB failed: %v", err)
	}
	if len(resCurr.Rows) != 1 || resCurr.Rows[0]["v"] != int64(42) {
		t.Fatalf("expected currval=42, got %+v", resCurr.Rows)
	}
}
