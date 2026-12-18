package main

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestCLI_SeedDemoIfEmpty_SkipsNonEmptyCatalog(t *testing.T) {
	eng := memengine.New()
	_ = eng.Open("")
	defer eng.Close()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "existing_user_table",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	}); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer coord.Close()

	seeded := seedDemoIfEmpty(eng, coord.ExecuteSQL)
	if seeded {
		t.Fatalf("expected seedDemoIfEmpty to skip seeding when catalog already has tables")
	}

	tables, _ := eng.ListTables()
	if len(tables) != 1 || tables[0].Name != "existing_user_table" {
		t.Fatalf("expected existing_user_table to remain untouched, got: %v", tables)
	}
}
