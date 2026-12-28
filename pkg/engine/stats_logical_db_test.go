package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestStatistics_LogicalDatabaseResolution(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sess := "sess_stats_ldb"
	for _, stmt := range []string{
		"CREATE DATABASE statsdb",
		"USE statsdb",
		"CREATE TABLE events (id INT PRIMARY KEY, a INT, b INT)",
		"CREATE STATISTICS st_ab ON events (a, b)",
		"DROP STATISTICS st_ab ON events",
	} {
		if _, err := coord.ExecuteSessionSQL(sess, stmt); err != nil {
			t.Fatalf("stmt %q failed: %v", stmt, err)
		}
	}
}
