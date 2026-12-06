package slt_test

import (
	"path/filepath"
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/slt"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/wire"
)

func discoverSLTFiles(t *testing.T) []string {
	t.Helper()
	coreFiles, err := filepath.Glob("core/*.slt")
	if err != nil {
		t.Fatalf("failed to glob core files: %v", err)
	}
	wsFiles, err := filepath.Glob("whitespace/*.slt")
	if err != nil {
		t.Fatalf("failed to glob whitespace files: %v", err)
	}
	boundFiles, err := filepath.Glob("boundary/*.slt")
	if err != nil {
		t.Fatalf("failed to glob boundary files: %v", err)
	}

	allFiles := append(coreFiles, wsFiles...)
	allFiles = append(allFiles, boundFiles...)

	if len(allFiles) == 0 {
		t.Fatalf("no .slt test files discovered")
	}
	return allFiles
}

func TestSQLLogicTest_AllSuites_InProc(t *testing.T) {
	allFiles := discoverSLTFiles(t)

	for _, file := range allFiles {
		t.Run(file, func(t *testing.T) {
			records, err := slt.ParseFile(file)
			if err != nil {
				t.Fatalf("failed to parse %s: %v", file, err)
			}

			var eng storage.Engine = memengine.New()
			cat := catalog.New(eng)
			coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
			exec := slt.NewCoordinatorExecutor(coord)

			for _, rec := range records {
				if err := slt.RunRecord(exec, rec); err != nil {
					t.Fatalf("[%s:%d] SLT verification failure: %v\nSQL:\n%s", rec.FilePath, rec.LineNumber, err, rec.SQL)
				}
			}
		})
	}
}

func TestSQLLogicTest_AllSuites_PGWire(t *testing.T) {
	allFiles := discoverSLTFiles(t)

	for _, file := range allFiles {
		t.Run(file, func(t *testing.T) {
			records, err := slt.ParseFile(file)
			if err != nil {
				t.Fatalf("failed to parse %s: %v", file, err)
			}

			var eng storage.Engine = memengine.New()
			cat := catalog.New(eng)
			coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
			srv := wire.NewServer("127.0.0.1:0", cat, eng)
			srv.SetCoordinator(coord)
			if err := srv.Start(); err != nil {
				t.Fatalf("failed to start ephemeral pgwire server: %v", err)
			}
			defer func() {
				_ = srv.Close()
			}()

			pgExec, err := slt.NewPGWireExecutor(srv.Addr().String())
			if err != nil {
				t.Fatalf("failed to connect pgwire executor: %v", err)
			}
			defer func() {
				_ = pgExec.Close()
			}()

			for _, rec := range records {
				if shouldSkipRecordForPGWire(rec) {
					continue
				}
				if err := slt.RunRecord(pgExec, rec); err != nil {
					t.Fatalf("[%s:%d] SLT PGWire verification failure: %v\nSQL:\n%s", rec.FilePath, rec.LineNumber, err, rec.SQL)
				}
			}
		})
	}
}

// shouldSkipRecordForPGWire skips T-SQL-specific records whose operator semantics
// intentionally diverge in PostgreSQL dialect (e.g., '^' is bitwise XOR in T-SQL
// vs. exponentiation in PostgreSQL).
func shouldSkipRecordForPGWire(rec slt.Record) bool {
	return strings.HasSuffix(filepath.ToSlash(rec.FilePath), "core/arithmetic.slt") && strings.Contains(rec.SQL, "^")
}

// shouldSkipRecordForDualWire skips records whose behavior intentionally diverges
// between TDS (T-SQL) and PGWire (PostgreSQL), such as '^' (XOR vs power) and
// default NULL sort order (NULLS FIRST vs NULLS LAST) in un-sorted ORDER BY queries.
func shouldSkipRecordForDualWire(rec slt.Record) bool {
	if shouldSkipRecordForPGWire(rec) {
		return true
	}
	return strings.HasSuffix(filepath.ToSlash(rec.FilePath), "full/select3.slt") &&
		strings.Contains(strings.ToUpper(rec.SQL), "ORDER BY")
}
