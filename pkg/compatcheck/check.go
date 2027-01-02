package compatcheck

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage/memengine"
)

const (
	maxCheckFiles      = 256
	maxCheckStatements = 50000
	maxPreviewLen      = 120
)

// Status classifies how a SQL statement executed under the offline compatibility checker.
type Status string

const (
	StatusNative   Status = "native"
	StatusFallback Status = "fallback"
	StatusStub     Status = "stub"
	StatusError    Status = "error"
)

// StatementRecord captures the diagnostic result for a single SQL statement.
type StatementRecord struct {
	File    string   `json:"file"`
	Line    int      `json:"line"`
	Status  Status   `json:"status"`
	Traces  []string `json:"traces,omitempty"`
	Error   string   `json:"error,omitempty"`
	Preview string   `json:"preview"`
}

// Report summarizes an offline SQL compatibility check run.
type Report struct {
	Dialect  string            `json:"dialect"`
	Files    int               `json:"files"`
	Total    int               `json:"total"`
	Native   int               `json:"native"`
	Fallback int               `json:"fallback"`
	Stub     int               `json:"stub"`
	Errors   int               `json:"errors"`
	Items    []StatementRecord `json:"items,omitempty"`
}

// NativePct returns the percentage of statements executed natively without fallback, stub, or error.
func (r Report) NativePct() float64 {
	if r.Total == 0 {
		return 100.0
	}
	return float64(r.Native) * 100.0 / float64(r.Total)
}

// CompatiblePct returns the percentage of statements that succeeded (native + fallback + stub).
func (r Report) CompatiblePct() float64 {
	if r.Total == 0 {
		return 100.0
	}
	return float64(r.Native+r.Fallback+r.Stub) * 100.0 / float64(r.Total)
}

// CheckPaths evaluates all .sql files under paths against an ephemeral in-memory LionSQL instance.
func CheckPaths(paths []string, dialect string) (rep Report, retErr error) {
	files, err := collectSQLFiles(paths)
	if err != nil {
		return Report{}, err
	}
	if len(files) == 0 {
		return Report{}, fmt.Errorf("no .sql files found in specified path(s)")
	}

	eng := memengine.New()
	defer func() {
		if cErr := eng.Close(); cErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close memengine: %w", cErr))
		}
	}()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.DefaultConfig())
	defer func() {
		if cErr := coord.Close(); cErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close coordinator: %w", cErr))
		}
	}()

	normDialect := strings.ToLower(strings.TrimSpace(dialect))
	if normDialect == "" {
		normDialect = "tsql"
	}
	sessID := "compat-check"
	cs, _ := coord.GetOrCreateSession(sessID)
	switch normDialect {
	case "postgres", "pg", "postgresql":
		cs.Dialect = engine.DialectPostgres
		normDialect = "postgres"
	default:
		cs.Dialect = engine.DialectTSQL
		normDialect = "tsql"
	}
	defer coord.CloseSession(sessID)

	prevEnabled := sqlutil.CompatTraceEnabled()
	sqlutil.SetCompatTraceLogger(func(string, string, string) {})
	sqlutil.SetCompatTraceEnabled(true)
	defer func() {
		sqlutil.SetCompatTraceEnabled(prevEnabled)
		sqlutil.SetCompatTraceLogger(nil)
	}()

	rep = Report{
		Dialect: normDialect,
		Files:   len(files),
	}

	for _, f := range files {
		rawBytes, rErr := os.ReadFile(filepath.Clean(f))
		if rErr != nil {
			return Report{}, fmt.Errorf("read %s: %w", f, rErr)
		}
		stmts := SplitStatements(string(rawBytes))
		for _, st := range stmts {
			if rep.Total >= maxCheckStatements {
				return Report{}, fmt.Errorf("statement count exceeds limit (%d)", maxCheckStatements)
			}
			rep.Total++
			before := sqlutil.CompatTraceSnapshot()
			_, execErr := coord.ExecuteSessionSQL(sessID, st.SQL)
			after := sqlutil.CompatTraceSnapshot()

			var traces []string
			for _, k := range []string{
				sqlutil.TraceAntlrFallback,
				sqlutil.TracePlpgsqlStub,
				sqlutil.TracePGTriggerRewrite,
				sqlutil.TraceDMLSlowFallback,
			} {
				if after[k] > before[k] {
					traces = append(traces, k)
				}
			}

			rec := StatementRecord{
				File:    f,
				Line:    st.Line,
				Traces:  traces,
				Preview: previewSQL(st.SQL),
			}
			switch {
			case execErr != nil:
				rec.Status = StatusError
				rec.Error = execErr.Error()
				rep.Errors++
				rep.Items = append(rep.Items, rec)
			case hasTrace(traces, sqlutil.TracePlpgsqlStub):
				rec.Status = StatusStub
				rep.Stub++
				rep.Items = append(rep.Items, rec)
			case len(traces) > 0:
				rec.Status = StatusFallback
				rep.Fallback++
				rep.Items = append(rep.Items, rec)
			default:
				rec.Status = StatusNative
				rep.Native++
			}
		}
	}

	return rep, nil
}

// WriteSummary renders a compact human-readable report to w.
func WriteSummary(w io.Writer, rep Report, maxItems int) {
	if maxItems <= 0 {
		maxItems = 50
	}
	fmt.Fprintf(w, "LionSQL Compatibility Check (dialect=%s)\n", rep.Dialect)
	fmt.Fprintf(w, "Files: %d | Statements: %d\n", rep.Files, rep.Total)
	fmt.Fprintf(w, "  native:   %d (%.1f%%)\n", rep.Native, rep.NativePct())
	fmt.Fprintf(w, "  fallback: %d\n", rep.Fallback)
	fmt.Fprintf(w, "  stub:     %d\n", rep.Stub)
	fmt.Fprintf(w, "  error:    %d\n", rep.Errors)
	fmt.Fprintf(w, "Compatible (native+fallback+stub): %.1f%%\n", rep.CompatiblePct())
	if len(rep.Items) == 0 {
		return
	}
	fmt.Fprintln(w, "\nFindings:")
	limit := len(rep.Items)
	if limit > maxItems {
		limit = maxItems
	}
	for i := 0; i < limit; i++ {
		it := rep.Items[i]
		tag := strings.ToUpper(string(it.Status))
		if len(it.Traces) > 0 {
			tag += ":" + strings.Join(it.Traces, ",")
		}
		fmt.Fprintf(w, "  [%s] %s:%d  %s\n", tag, it.File, it.Line, it.Preview)
		if it.Error != "" {
			errMsg := it.Error
			if len(errMsg) > 240 {
				errMsg = errMsg[:240] + "..."
			}
			fmt.Fprintf(w, "    error: %s\n", errMsg)
		}
	}
	if len(rep.Items) > limit {
		fmt.Fprintf(w, "  ... and %d more finding(s) (use --json for full output)\n", len(rep.Items)-limit)
	}
}

// StatementSpan represents a single SQL statement and its 1-indexed start line.
type StatementSpan struct {
	SQL  string
	Line int
}

// SplitStatements strips UTF-8 BOM, normalizes CRLF to LF, splits T-SQL GO batch
// separators, and splits top-level semicolons outside quotes, brackets, and comments.
func SplitStatements(script string) []StatementSpan {
	script = strings.TrimPrefix(script, "\xef\xbb\xbf")
	script = strings.ReplaceAll(script, "\r\n", "\n")

	var out []StatementSpan
	lines := strings.Split(script, "\n")
	var batchLines []string
	batchStartLine := 1

	flushBatch := func() {
		if len(batchLines) == 0 {
			return
		}
		batch := strings.Join(batchLines, "\n")
		if isProceduralBatch(batch) {
			if st, ok := trimStatementSpan(batch, batchStartLine); ok {
				out = append(out, st)
			}
		} else {
			out = append(out, splitSemicolons(batch, batchStartLine)...)
		}
		batchLines = nil
	}

	for idx, line := range lines {
		if strings.EqualFold(strings.TrimSpace(line), "GO") {
			flushBatch()
			batchStartLine = idx + 2
			continue
		}
		batchLines = append(batchLines, line)
	}
	flushBatch()
	return out
}

func isProceduralBatch(batch string) bool {
	cleaned := strings.TrimSpace(sqlutil.StripLeadingComments(batch))
	return sqlutil.HasAnyPrefixKeyword(cleaned,
		"CREATE PROCEDURE", "CREATE PROC",
		"CREATE OR ALTER PROCEDURE", "CREATE OR ALTER PROC",
		"ALTER PROCEDURE", "ALTER PROC",
		"CREATE FUNCTION", "CREATE OR ALTER FUNCTION", "ALTER FUNCTION",
		"CREATE TRIGGER", "CREATE OR ALTER TRIGGER", "ALTER TRIGGER",
	)
}

func splitSemicolons(batch string, baseLine int) []StatementSpan {
	var out []StatementSpan
	start := 0
	sqlutil.ScanOutsideQuotes(batch, func(i int) (int, bool) {
		if batch[i] == ';' {
			if st, ok := trimStatementSpan(batch[start:i], baseLine+strings.Count(batch[:start], "\n")); ok {
				out = append(out, st)
			}
			start = i + 1
		}
		return 0, false
	})
	if start < len(batch) {
		if st, ok := trimStatementSpan(batch[start:], baseLine+strings.Count(batch[:start], "\n")); ok {
			out = append(out, st)
		}
	}
	return out
}

func trimStatementSpan(raw string, startLine int) (StatementSpan, bool) {
	cleaned := sqlutil.StripLeadingComments(raw)
	offset := len(raw) - len(cleaned)
	line := startLine
	if offset > 0 && offset <= len(raw) {
		line += strings.Count(raw[:offset], "\n")
	}
	trimmed := strings.TrimSpace(cleaned)
	if trimmed == "" {
		return StatementSpan{}, false
	}
	leadingWS := len(cleaned) - len(strings.TrimLeft(cleaned, " \t\n\r"))
	if leadingWS > 0 && leadingWS <= len(cleaned) {
		line += strings.Count(cleaned[:leadingWS], "\n")
	}
	return StatementSpan{SQL: trimmed, Line: line}, true
}

func collectSQLFiles(paths []string) ([]string, error) {
	var files []string
	seen := make(map[string]struct{})
	for _, raw := range paths {
		p := filepath.Clean(raw)
		info, err := os.Stat(p)
		if err != nil {
			return nil, fmt.Errorf("stat %s: %w", raw, err)
		}
		if !info.IsDir() {
			if _, ok := seen[p]; !ok {
				seen[p] = struct{}{}
				files = append(files, p)
			}
			continue
		}
		err = filepath.WalkDir(p, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			if strings.EqualFold(filepath.Ext(d.Name()), ".sql") {
				cp := filepath.Clean(path)
				if _, ok := seen[cp]; !ok {
					seen[cp] = struct{}{}
					files = append(files, cp)
					if len(files) >= maxCheckFiles {
						return fmt.Errorf("too many .sql files (limit %d)", maxCheckFiles)
					}
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(files)
	return files, nil
}

func hasTrace(traces []string, want string) bool {
	for _, t := range traces {
		if t == want {
			return true
		}
	}
	return false
}

func previewSQL(s string) string {
	oneLine := strings.Join(strings.Fields(s), " ")
	if len(oneLine) > maxPreviewLen {
		return oneLine[:maxPreviewLen] + "..."
	}
	return oneLine
}
