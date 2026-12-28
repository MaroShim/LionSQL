package backup

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
)

// RestoreOptions configures database restore behavior.
type RestoreOptions struct {
	// DropExisting drops existing tables with conflicting names before restoring. Default is true.
	DropExisting bool `json:"drop_existing"`
	// BatchSize specifies how many records to insert per transaction. Default is 1000.
	BatchSize int `json:"batch_size"`
}

// DefaultRestoreOptions returns safe defaults for restoring backups.
func DefaultRestoreOptions() RestoreOptions {
	return RestoreOptions{
		DropExisting: true,
		BatchSize:    1000,
	}
}

// RestoreResult provides detailed statistics on completed restore operations.
type RestoreResult struct {
	TablesRestored     int           `json:"tables_restored"`
	RecordsRestored    int64         `json:"records_restored"`
	ProceduresRestored int           `json:"procedures_restored"`
	FunctionsRestored  int           `json:"functions_restored"`
	TriggersRestored   int           `json:"triggers_restored"`
	ViewsRestored      int           `json:"views_restored"`
	Duration           time.Duration `json:"duration_ms"`
	Manifest           *Manifest     `json:"manifest,omitempty"`
}

// normalizeTableName strips quotes, brackets, and schema qualifiers for consistent lookup.
func normalizeTableName(s string) string {
	s = strings.Trim(strings.TrimSpace(s), "[]\"'`")
	if idx := strings.LastIndex(s, "."); idx != -1 {
		s = strings.Trim(s[idx+1:], "[]\"'`")
	}
	return strings.ToLower(s)
}

// TopologicalSortTables reorders table schemas so that parent tables referenced by
// foreign keys appear before the child tables that depend on them.
// [RULE:RadicalKISS] Kahn's algorithm is applied deterministically.
func TopologicalSortTables(tables []*storage.TableSchema) []*storage.TableSchema {
	if len(tables) <= 1 {
		return tables
	}

	nameMap := make(map[string]*storage.TableSchema, len(tables))
	for _, t := range tables {
		norm := normalizeTableName(t.Name)
		nameMap[norm] = t
	}

	// Graph: parent -> children (dependencies: child depends on parent)
	// inDegree: count of parent tables in the current set that the child depends on.
	inDegree := make(map[string]int, len(tables))
	children := make(map[string][]string, len(tables))

	for norm := range nameMap {
		inDegree[norm] = 0
	}

	for _, t := range tables {
		childNorm := normalizeTableName(t.Name)
		seenParents := make(map[string]struct{})
		for _, fk := range t.ForeignKeys {
			parentNorm := normalizeTableName(fk.ParentTable)
			// Ignore self-references or parents not present in this set
			if parentNorm == childNorm {
				continue
			}
			if _, exists := nameMap[parentNorm]; !exists {
				continue
			}
			if _, already := seenParents[parentNorm]; already {
				continue
			}
			seenParents[parentNorm] = struct{}{}
			children[parentNorm] = append(children[parentNorm], childNorm)
			inDegree[childNorm]++
		}
	}

	// Initialize queue with tables having 0 in-degree (no dependencies)
	queue := make([]string, 0, len(tables))
	for _, t := range tables {
		norm := normalizeTableName(t.Name)
		if inDegree[norm] == 0 {
			queue = append(queue, norm)
		}
	}

	sorted := make([]*storage.TableSchema, 0, len(tables))
	visited := make(map[string]bool, len(tables))

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		if visited[curr] {
			continue
		}
		visited[curr] = true
		sorted = append(sorted, nameMap[curr])

		for _, ch := range children[curr] {
			inDegree[ch]--
			if inDegree[ch] == 0 {
				queue = append(queue, ch)
			}
		}
	}

	// If cycles or disconnected vertices exist, append remaining tables deterministically
	if len(sorted) < len(tables) {
		for _, t := range tables {
			norm := normalizeTableName(t.Name)
			if !visited[norm] {
				visited[norm] = true
				sorted = append(sorted, t)
			}
		}
	}

	return sorted
}

// dropAllTablesSafely drops all tables in the engine in reverse topological order (children first).
func dropAllTablesSafely(eng storage.Engine) {
	if existingList, err := eng.ListTables(); err == nil && len(existingList) > 0 {
		sortedExisting := TopologicalSortTables(existingList)
		for i := len(sortedExisting) - 1; i >= 0; i-- {
			_ = eng.DropTable(sortedExisting[i].Name)
		}
	}
}

// clearCatalogSafely drops all catalog entities (procedures, functions, triggers, views).
func clearCatalogSafely(cat *catalog.Catalog) {
	if cat == nil {
		return
	}
	for _, p := range cat.ListProcedures() {
		_ = cat.DropProcedure(p.Name)
	}
	for _, f := range cat.ListFunctions() {
		_ = cat.DropFunction(f.Name)
	}
	for _, t := range cat.ListTriggers() {
		_ = cat.DropTrigger(t.Name)
	}
	for _, v := range cat.ListViews() {
		_ = cat.DropView(v.Name)
	}
}

// RestoreBackup restores tables, schemas, data, and catalog procedures from a tar.gz stream.
// It guarantees atomic restore: if any error occurs midway, the database is rolled back
// to its exact pre-restore snapshot state, preventing half-restored corruption ([RULE:AtomicSaves]).
func RestoreBackup(r io.Reader, eng storage.Engine, cat *catalog.Catalog, opts RestoreOptions) (*RestoreResult, error) {
	if opts.BatchSize <= 0 {
		opts.BatchSize = 1000
	}

	// 1. Check for existing database state and take an ephemeral pre-restore snapshot
	hasExistingState := false
	existingTables, err := eng.ListTables()
	if err == nil && len(existingTables) > 0 {
		hasExistingState = true
	} else if cat != nil && (len(cat.ListProcedures()) > 0 || len(cat.ListFunctions()) > 0 || len(cat.ListTriggers()) > 0 || len(cat.ListViews()) > 0) {
		hasExistingState = true
	}

	var preRestorePath string
	if hasExistingState {
		preRestoreFile, err := os.CreateTemp("", "lionsql-prerestore-*.tar.gz")
		if err != nil {
			return nil, fmt.Errorf("failed to create pre-restore snapshot temp file: %w", err)
		}
		preRestorePath = preRestoreFile.Name()
		defer func() {
			_ = os.Remove(preRestorePath)
		}()

		if _, err := CreateBackup(preRestoreFile, eng, cat); err != nil {
			_ = preRestoreFile.Close()
			return nil, fmt.Errorf("failed to capture pre-restore snapshot: %w", err)
		}
		if err := preRestoreFile.Close(); err != nil {
			return nil, fmt.Errorf("failed to close pre-restore snapshot: %w", err)
		}
	}

	// 2. Perform the primary restore operation
	result, restoreErr := restoreCore(r, eng, cat, opts)
	if restoreErr != nil {
		// Rollback: drop all tables created during the failed restore
		dropAllTablesSafely(eng)
		clearCatalogSafely(cat)

		// Restore the previous database state from snapshot if available
		if preRestorePath != "" {
			pf, err := os.Open(preRestorePath)
			if err == nil {
				defer func() { _ = pf.Close() }()
				_, rbErr := restoreCore(pf, eng, cat, RestoreOptions{
					DropExisting: true,
					BatchSize:    opts.BatchSize,
				})
				if rbErr != nil {
					return nil, fmt.Errorf("restore failed: %w (critical rollback error: %v)", restoreErr, rbErr)
				}
			}
		}
		return nil, restoreErr
	}

	return result, nil
}

// restoreCore performs the physical archive unpacking, schema creation, data insertion,
// and catalog registration.
func restoreCore(r io.Reader, eng storage.Engine, cat *catalog.Catalog, opts RestoreOptions) (*RestoreResult, error) {
	startTime := time.Now()

	// 1. Unpack tar.gz stream to temporary staging directory
	tmpDir, err := os.MkdirTemp("", "lionsql-restore-*")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp restore directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	gr, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("failed to open gzip stream: %w", err)
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(gr)
	const maxRestoreTotalBytes int64 = 16 << 30 // 16 GiB cumulative decompression bomb guard
	var totalWritten int64

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("tar read error: %w", err)
		}

		// Reject symlinks, hardlinks, devices, and non-regular files ([RULE:SymlinkSafety])
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA && hdr.Typeflag != tar.TypeDir {
			return nil, fmt.Errorf("unsafe archive entry %q: unsupported tar type %d", hdr.Name, hdr.Typeflag)
		}

		// Prevent path traversal ([RULE:PathSecurity])
		cleanName := filepath.Clean(hdr.Name)
		if strings.HasPrefix(cleanName, "..") || filepath.IsAbs(cleanName) {
			return nil, fmt.Errorf("unsafe archive entry path traversal: %q", hdr.Name)
		}

		targetPath := filepath.Join(tmpDir, cleanName)
		relPath, relErr := filepath.Rel(tmpDir, targetPath)
		if relErr != nil || strings.HasPrefix(relPath, "..") || filepath.IsAbs(relPath) {
			return nil, fmt.Errorf("unsafe archive entry path traversal: %q", hdr.Name)
		}
		if hdr.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(targetPath, 0755); err != nil {
				return nil, fmt.Errorf("failed to create directory in archive: %w", err)
			}
			continue
		}

		if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
			return nil, fmt.Errorf("failed to create parent directory for %s: %w", cleanName, err)
		}

		outFile, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
		if err != nil {
			return nil, fmt.Errorf("failed to create file %s: %w", targetPath, err)
		}

		remaining := maxRestoreTotalBytes - totalWritten
		written, err := io.Copy(outFile, io.LimitReader(tr, remaining+1))
		if err != nil {
			_ = outFile.Close()
			return nil, fmt.Errorf("failed to write archive entry %s: %w", cleanName, err)
		}
		totalWritten += written
		if totalWritten > maxRestoreTotalBytes {
			_ = outFile.Close()
			return nil, fmt.Errorf("archive entry %q exceeds maximum allowed total size (%d bytes)", cleanName, maxRestoreTotalBytes)
		}
		if err := outFile.Close(); err != nil {
			return nil, fmt.Errorf("failed to close archive entry %s: %w", cleanName, err)
		}
	}

	result := &RestoreResult{}

	// Read and record manifest if present
	manifestPath := filepath.Join(tmpDir, "manifest.json")
	if manifestData, err := os.ReadFile(manifestPath); err == nil {
		var m Manifest
		if err := json.Unmarshal(manifestData, &m); err == nil {
			result.Manifest = &m
		}
	}

	// 2. Read and restore schemas
	schemasPath := filepath.Join(tmpDir, "schemas.json")
	schemaData, err := os.ReadFile(schemasPath)
	if err != nil {
		return nil, fmt.Errorf("archive missing schemas.json: %w", err)
	}

	var tables []*storage.TableSchema
	if err := json.Unmarshal(schemaData, &tables); err != nil {
		return nil, fmt.Errorf("failed to parse schemas.json: %w", err)
	}

	// Reorder tables by foreign key topological dependency (parents before children)
	tables = TopologicalSortTables(tables)

	if opts.DropExisting {
		clearCatalogSafely(cat)
		// Drop existing tables in reverse topological order (children before parents)
		if existingList, err := eng.ListTables(); err == nil && len(existingList) > 0 {
			sortedExisting := TopologicalSortTables(existingList)
			for i := len(sortedExisting) - 1; i >= 0; i-- {
				_ = eng.DropTable(sortedExisting[i].Name)
			}
		}
		for i := len(tables) - 1; i >= 0; i-- {
			_ = eng.DropTable(tables[i].Name)
		}
	}

	for _, schema := range tables {
		// Create table
		if err := eng.CreateTable(schema); err != nil {
			// If already exists and not dropping, continue
			if !opts.DropExisting && errors.Is(err, storage.ErrObjectAlreadyExists) {
				continue
			}
			return nil, fmt.Errorf("failed to recreate table %s: %w", schema.Name, err)
		}

		// Create secondary indexes
		for idx := range schema.Indexes {
			if err := eng.CreateIndex(&schema.Indexes[idx]); err != nil && !errors.Is(err, storage.ErrIndexExists) {
				return nil, fmt.Errorf("failed to create index %s on table %s: %w", schema.Indexes[idx].Name, schema.Name, err)
			}
		}

		result.TablesRestored++
	}

	// 3. Restore data records for each table in topological order
	sess, err := eng.NewSession()
	if err != nil {
		return nil, fmt.Errorf("failed to open session for data restore: %w", err)
	}
	defer func() { _ = sess.Close() }()

	for _, schema := range tables {
		if err := validateTableArchiveName(schema.Name); err != nil {
			return nil, err
		}
		dataPath := filepath.Join(tmpDir, "data", fmt.Sprintf("%s.jsonl", schema.Name))
		dataFile, err := os.Open(dataPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				// Table may have had 0 rows or no data file
				continue
			}
			return nil, fmt.Errorf("failed to open data file for table %s: %w", schema.Name, err)
		}

		scanner := bufio.NewScanner(dataFile)
		buf := make([]byte, 1024*1024)
		scanner.Buffer(buf, 16*1024*1024)

		tx, err := sess.BeginTx(storage.TxOptions{})
		if err != nil {
			_ = dataFile.Close()
			return nil, fmt.Errorf("failed to begin transaction for %s: %w", schema.Name, err)
		}

		var countInTx int
		var tableRecords int64

		for scanner.Scan() {
			line := scanner.Bytes()
			if len(line) == 0 {
				continue
			}

			var rec storage.Record
			if err := json.Unmarshal(line, &rec); err != nil {
				_ = tx.Rollback()
				_ = dataFile.Close()
				return nil, fmt.Errorf("corrupt record in %s: %w", schema.Name, err)
			}

			if err := tx.Insert(schema.Name, rec); err != nil {
				_ = tx.Rollback()
				_ = dataFile.Close()
				return nil, fmt.Errorf("failed to insert record into %s: %w", schema.Name, err)
			}

			tableRecords++
			countInTx++

			if countInTx >= opts.BatchSize {
				if err := tx.Commit(); err != nil {
					_ = dataFile.Close()
					return nil, fmt.Errorf("failed to commit batch in %s: %w", schema.Name, err)
				}
				countInTx = 0
				tx, err = sess.BeginTx(storage.TxOptions{})
				if err != nil {
					_ = dataFile.Close()
					return nil, fmt.Errorf("failed to begin batch transaction in %s: %w", schema.Name, err)
				}
			}
		}

		if countInTx > 0 {
			if err := tx.Commit(); err != nil {
				_ = dataFile.Close()
				return nil, fmt.Errorf("failed to commit final batch in %s: %w", schema.Name, err)
			}
		} else {
			_ = tx.Rollback()
		}

		_ = dataFile.Close()
		if err := scanner.Err(); err != nil {
			return nil, fmt.Errorf("scan error in %s: %w", schema.Name, err)
		}
		result.RecordsRestored += tableRecords
	}

	// 4. Restore catalog objects (procedures, functions, triggers, views)
	if cat != nil {
		procsPath := filepath.Join(tmpDir, "catalog", "procedures.json")
		if data, err := os.ReadFile(procsPath); err == nil {
			var procs []*catalog.Procedure
			if err := json.Unmarshal(data, &procs); err != nil {
				return nil, fmt.Errorf("corrupt procedures catalog in backup: %w", err)
			}
			for _, p := range procs {
				if err := cat.RegisterProcedure(p); err != nil {
					return nil, fmt.Errorf("failed to register procedure %s: %w", p.Name, err)
				}
				result.ProceduresRestored++
			}
		}

		funcsPath := filepath.Join(tmpDir, "catalog", "functions.json")
		if data, err := os.ReadFile(funcsPath); err == nil {
			var funcs []*catalog.Function
			if err := json.Unmarshal(data, &funcs); err != nil {
				return nil, fmt.Errorf("corrupt functions catalog in backup: %w", err)
			}
			for _, f := range funcs {
				if err := cat.RegisterFunction(f); err != nil {
					return nil, fmt.Errorf("failed to register function %s: %w", f.Name, err)
				}
				result.FunctionsRestored++
			}
		}

		trigsPath := filepath.Join(tmpDir, "catalog", "triggers.json")
		if data, err := os.ReadFile(trigsPath); err == nil {
			var trigs []*catalog.Trigger
			if err := json.Unmarshal(data, &trigs); err != nil {
				return nil, fmt.Errorf("corrupt triggers catalog in backup: %w", err)
			}
			for _, t := range trigs {
				if err := cat.RegisterTrigger(t); err != nil {
					return nil, fmt.Errorf("failed to register trigger %s: %w", t.Name, err)
				}
				result.TriggersRestored++
			}
		}

		viewsPath := filepath.Join(tmpDir, "catalog", "views.json")
		if data, err := os.ReadFile(viewsPath); err == nil {
			var views []*catalog.View
			if err := json.Unmarshal(data, &views); err != nil {
				return nil, fmt.Errorf("corrupt views catalog in backup: %w", err)
			}
			for _, v := range views {
				if err := cat.CreateOrReplaceView(v); err != nil {
					return nil, fmt.Errorf("failed to restore view %s: %w", v.Name, err)
				}
				result.ViewsRestored++
			}
		}

		seqsPath := filepath.Join(tmpDir, "catalog", "sequences.json")
		if data, err := os.ReadFile(seqsPath); err == nil {
			var seqs []*catalog.SequenceDef
			if err := json.Unmarshal(data, &seqs); err != nil {
				return nil, fmt.Errorf("corrupt sequences catalog in backup: %w", err)
			}
			for _, seq := range seqs {
				if seq == nil {
					continue
				}
				if err := cat.RegisterSequence(seq); err != nil {
					return nil, fmt.Errorf("failed to restore sequence %s: %w", seq.Name, err)
				}
			}
		}

		synsPath := filepath.Join(tmpDir, "catalog", "synonyms.json")
		if data, err := os.ReadFile(synsPath); err == nil {
			var syns []*catalog.SynonymDef
			if err := json.Unmarshal(data, &syns); err != nil {
				return nil, fmt.Errorf("corrupt synonyms catalog in backup: %w", err)
			}
			for _, syn := range syns {
				if syn == nil {
					continue
				}
				_ = cat.DropSynonym(syn.Name)
				if err := cat.CreateSynonym(syn); err != nil {
					return nil, fmt.Errorf("failed to restore synonym %s: %w", syn.Name, err)
				}
			}
		}

		statsPath := filepath.Join(tmpDir, "catalog", "statistics.json")
		if data, err := os.ReadFile(statsPath); err == nil {
			var stats []*catalog.StatisticDef
			if err := json.Unmarshal(data, &stats); err != nil {
				return nil, fmt.Errorf("corrupt statistics catalog in backup: %w", err)
			}
			for _, st := range stats {
				if st == nil {
					continue
				}
				_ = cat.DropStatistics(st.TableName, st.Name)
				if err := cat.CreateStatistics(st); err != nil {
					return nil, fmt.Errorf("failed to restore statistics %s: %w", st.Name, err)
				}
			}
		}
	}

	result.Duration = time.Since(startTime)
	return result, nil
}

// RestoreBackupFile restores from a backup archive file located at filePath.
func RestoreBackupFile(filePath string, eng storage.Engine, cat *catalog.Catalog, opts RestoreOptions) (*RestoreResult, error) {
	cleanPath := filepath.Clean(filePath)
	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open backup file %s: %w", cleanPath, err)
	}
	defer func() { _ = f.Close() }()

	return RestoreBackup(f, eng, cat, opts)
}

// ReadBackupManifest reads only manifest.json from a backup archive stream without extracting table data.
func ReadBackupManifest(r io.Reader) (*Manifest, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("failed to open gzip stream: %w", err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("failed to read tar header: %w", err)
		}
		cleanName := filepath.Clean(hdr.Name)
		if cleanName == "manifest.json" {
			const maxManifestBytes int64 = 1 << 20 // 1 MiB manifest guard ([RULE:BoundedBuffers])
			data, err := io.ReadAll(io.LimitReader(tr, maxManifestBytes+1))
			if err != nil {
				return nil, fmt.Errorf("failed to read manifest.json: %w", err)
			}
			if int64(len(data)) > maxManifestBytes {
				return nil, fmt.Errorf("manifest.json exceeds maximum allowed size (%d bytes)", maxManifestBytes)
			}
			var manifest Manifest
			if err := json.Unmarshal(data, &manifest); err != nil {
				return nil, fmt.Errorf("failed to parse manifest.json: %w", err)
			}
			return &manifest, nil
		}
	}
	return nil, fmt.Errorf("backup archive missing manifest.json")
}

// ReadBackupManifestFile reads manifest.json from a backup file path.
func ReadBackupManifestFile(filePath string) (*Manifest, error) {
	cleanPath := filepath.Clean(filePath)
	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open backup file %s: %w", cleanPath, err)
	}
	defer func() { _ = f.Close() }()
	return ReadBackupManifest(f)
}

// validateTableArchiveName prevents path traversal via crafted table names in backup/restore ([RULE:PathSecurity]).
func validateTableArchiveName(name string) error {
	if name == "" || name == "." || name == ".." || strings.Contains(name, "..") || strings.ContainsAny(name, "/\\\x00") {
		return fmt.Errorf("unsafe table name in backup archive: %q", name)
	}
	return nil
}
