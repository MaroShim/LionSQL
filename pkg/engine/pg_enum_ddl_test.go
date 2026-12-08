package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestPG_CreateEnumTypeAndUseInTable(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sql := `
CREATE TYPE enum_file_operations_state AS ENUM (
    'creating',
    'uploading',
    'complete',
    'error'
);
CREATE TABLE file_operations (
    id UUID PRIMARY KEY,
    state enum_file_operations_state NOT NULL
);
INSERT INTO file_operations (id, state) VALUES ('00000000-0000-0000-0000-000000000001', 'creating');
`
	if _, err := coord.ExecuteSQL(sql); err != nil {
		t.Fatalf("CREATE TYPE AS ENUM + CREATE TABLE failed: %v", err)
	}
}
