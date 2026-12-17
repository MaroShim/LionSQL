package storage

import (
	"fmt"
	"testing"
)

func TestErrorCodeMappings_SymmetricCompleteness(t *testing.T) {
	if len(ErrorCodeMappings) == 0 {
		t.Fatal("ErrorCodeMappings must not be empty")
	}
	seen := make(map[error]bool, len(ErrorCodeMappings))
	for i, entry := range ErrorCodeMappings {
		if entry.Target == nil {
			t.Fatalf("ErrorCodeMappings[%d] has nil Target", i)
		}
		if seen[entry.Target] {
			t.Fatalf("ErrorCodeMappings[%d] duplicates Target %v", i, entry.Target)
		}
		seen[entry.Target] = true
		if len(entry.PGSQLState) != 5 {
			t.Fatalf("ErrorCodeMappings[%d] (%v) has invalid PGSQLState %q", i, entry.Target, entry.PGSQLState)
		}
		if entry.MSSQLNumber <= 0 {
			t.Fatalf("ErrorCodeMappings[%d] (%v) has invalid MSSQLNumber %d", i, entry.Target, entry.MSSQLNumber)
		}
		wrapped := fmt.Errorf("wrapped: %w", entry.Target)
		got, ok := LookupErrorCode(wrapped)
		if !ok || got.PGSQLState != entry.PGSQLState || got.MSSQLNumber != entry.MSSQLNumber {
			t.Fatalf("LookupErrorCode(%v) = (%+v, %v), want %+v", entry.Target, got, ok, entry)
		}
	}
}
