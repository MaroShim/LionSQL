package catalog

import (
	"os"
	"path/filepath"
	"testing"

	"lionsql/pkg/planner"
	"lionsql/pkg/storage/memengine"
)

func TestCatalog_LoadObjectsSkipsNullEntries(t *testing.T) {
	dir := t.TempDir()
	objsPath := filepath.Join(dir, "catalog_objects.json")
	raw := `{"procedures":[null],"functions":[null],"triggers":[null],"views":[null],"sequences":[null],"synonyms":[null],"statistics":[null]}`
	if err := os.WriteFile(objsPath, []byte(raw), 0644); err != nil {
		t.Fatalf("write catalog_objects.json: %v", err)
	}

	eng := memengine.New()
	defer eng.Close()
	cat := New(eng)
	cat.persistenceDir = dir
	if err := cat.loadObjectsFileLocked(objsPath); err != nil {
		t.Fatalf("loadObjectsFileLocked with null entries panicked or failed: %v", err)
	}
}

func TestCatalog_TableStatsCaseInsensitive(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := New(eng)

	cat.SetTableStats("USERS", &planner.TableStats{RowCount: 42})
	st, ok := cat.GetTableStats("users")
	if !ok || st == nil || st.RowCount != 42 {
		t.Fatalf("expected case-insensitive TableStats hit for 'users', got ok=%v st=%+v", ok, st)
	}
}
