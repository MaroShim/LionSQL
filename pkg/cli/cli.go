package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"lionsql/pkg/engine"
	"lionsql/pkg/pathutil"
)

// Config configures non-interactive offline SQL execution.
type Config struct {
	Execute    string    // inline SQL string
	File       string    // -f / --file SQL script path
	DataDir    string    // data directory
	DiskType   string    // disk engine backend
	MemoryType string    // memory engine backend
	Out        io.Writer // output stream (defaults to os.Stdout)
	Err        io.Writer // error stream (defaults to os.Stderr)
}

// FormatQueryResult writes tabular query results to the given writer.
// If multiple result sets are chained via res.Next, all result sets are rendered sequentially.
func FormatQueryResult(w io.Writer, res *engine.QueryResult) {
	if res == nil {
		return
	}
	for cur := res; cur != nil; cur = cur.Next {
		if len(cur.Columns) > 0 {
			tw := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
			fmt.Fprintln(tw, strings.Join(cur.Columns, "\t"))
			for _, row := range cur.Rows {
				var vals []string
				for _, col := range cur.Columns {
					v := row[col]
					if v == nil {
						vals = append(vals, "NULL")
					} else {
						vals = append(vals, fmt.Sprintf("%v", v))
					}
				}
				fmt.Fprintln(tw, strings.Join(vals, "\t"))
			}
			tw.Flush()
		}
		for _, msg := range cur.Messages {
			if strings.TrimSpace(msg) != "" {
				fmt.Fprintln(w, msg)
			}
		}
		fmt.Fprintf(w, "(%d row(s) affected, %d µs)\n", cur.RowsAffected, cur.DurationUS)
		if cur.Next != nil {
			fmt.Fprintln(w)
		}
	}
}

// RunCLI executes SQL statements non-interactively (inline query or -f script file).
func RunCLI(cfg Config, coord *engine.Coordinator) error {
	out := cfg.Out
	if out == nil {
		out = os.Stdout
	}

	// 1. Headless inline query execution (-e / --execute)
	if cfg.Execute != "" {
		res, err := coord.ExecuteSQL(cfg.Execute)
		if err != nil {
			return err
		}
		if res.Error != "" {
			return fmt.Errorf("sql execution error: %s", res.Error)
		}
		FormatQueryResult(out, res)
		return nil
	}

	// 2. Headless script file execution (-f / --file)
	if cfg.File != "" {
		cleanPath := filepath.Clean(cfg.File)
		if err := pathutil.ValidateRegularFile(cleanPath, true); err != nil {
			return fmt.Errorf("invalid file path %q: %w", cfg.File, err)
		}
		content, err := os.ReadFile(cleanPath)
		if err != nil {
			return fmt.Errorf("failed to read script file %q: %w", cfg.File, err)
		}
		res, err := coord.ExecuteSQL(string(content))
		if err != nil {
			return err
		}
		if res.Error != "" {
			return fmt.Errorf("sql execution error in %s: %s", cfg.File, res.Error)
		}
		FormatQueryResult(out, res)
		return nil
	}

	return fmt.Errorf("missing SQL statement or script file")
}
