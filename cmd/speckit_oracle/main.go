// Command speckit_oracle runs differential SQL fuzzing between LionSQL and an
// external oracle database (PostgreSQL 16 or SQL Server) and enforces release
// gate pass-rate and error-mismatch thresholds.
package main

import (
	"context"
	"flag"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultPG16GateSeed  int64 = 1796478296699919000
	defaultMSSQLGateSeed int64 = 1796479850378103000
	// sqlNullSentinel distinguishes SQL NULL from literal string "NULL" during row comparison.
	sqlNullSentinel string = "\x00NULL"
)

type gateConfig struct {
	target     string
	dur        time.Duration
	workers    int
	seed        int64
	minPass     float64
	maxErrPct   float64
	strictTypes bool
	pgDSN       string
	lionPGDSN  string
	msDSN      string
	lionMSDSN  string
}

var strictTypes atomic.Bool

type queryRes struct {
	rows []string
	err  string
}

type mismatchSample struct {
	kind   string
	sql    string
	oracle queryRes
	lion   queryRes
	cnt    int
}

type diffStats struct {
	totalOps    atomic.Int64
	matched     atomic.Int64
	bothErr     atomic.Int64
	errMismatch atomic.Int64
	valMismatch atomic.Int64
	mu          sync.Mutex
	samples     map[string]*mismatchSample
}

func newDiffStats() *diffStats {
	return &diffStats{
		samples: make(map[string]*mismatchSample),
	}
}

func rowsMatch(oracleRow, lionRow string, ciFirstCol bool) bool {
	if oracleRow == lionRow {
		return true
	}
	if !ciFirstCol {
		return false
	}
	oParts := strings.SplitN(oracleRow, "|", 2)
	lParts := strings.SplitN(lionRow, "|", 2)
	if len(oParts) != len(lParts) {
		return false
	}
	if (oParts[0] == sqlNullSentinel) != (lParts[0] == sqlNullSentinel) {
		return false
	}
	if !strings.EqualFold(strings.TrimRight(oParts[0], " "), strings.TrimRight(lParts[0], " ")) {
		return false
	}
	if len(oParts) == 2 && oParts[1] != lParts[1] {
		return false
	}
	return true
}

func (s *diffStats) record(kind, sql string, oracleR, lionR queryRes) {
	s.recordWithOptions(kind, sql, oracleR, lionR, false)
}

func (s *diffStats) recordWithOptions(kind, sql string, oracleR, lionR queryRes, ciFirstCol bool) {
	s.totalOps.Add(1)
	if oracleR.err == "" && lionR.err == "" {
		if len(oracleR.rows) == len(lionR.rows) {
			eq := true
			for i := range oracleR.rows {
				if !rowsMatch(oracleR.rows[i], lionR.rows[i], ciFirstCol) {
					eq = false
					break
				}
			}
			if eq {
				s.matched.Add(1)
				return
			}
		}
		s.valMismatch.Add(1)
		s.recordSample(kind+"_val", sql, oracleR, lionR)
		return
	}
	if oracleR.err != "" && lionR.err != "" {
		oc := classifyError(oracleR.err)
		lc := classifyError(lionR.err)
		if oc != "other" && lc != "other" && oc != lc {
			s.errMismatch.Add(1)
			s.recordSample(kind+"_err_class", sql, oracleR, lionR)
			return
		}
		s.bothErr.Add(1)
		return
	}
	s.errMismatch.Add(1)
	s.recordSample(kind+"_err", sql, oracleR, lionR)
}

func (s *diffStats) recordSample(bucket, sql string, oracleR, lionR queryRes) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, ok := s.samples[bucket]; ok {
		cur.cnt++
		return
	}
	s.samples[bucket] = &mismatchSample{
		kind:   bucket,
		sql:    sql,
		oracle: oracleR,
		lion:   lionR,
		cnt:    1,
	}
}

func (s *diffStats) passRate() float64 {
	tot := s.totalOps.Load()
	if tot <= 0 {
		return 0
	}
	return float64(s.matched.Load()+s.bothErr.Load()) * 100.0 / float64(tot)
}

func (s *diffStats) errMismatchPct() float64 {
	tot := s.totalOps.Load()
	if tot <= 0 {
		return 100.0
	}
	return float64(s.errMismatch.Load()) * 100.0 / float64(tot)
}

func checkGateCriteria(tot, matched, bothErr, errMismatch int64, minPass, maxErrPct float64) error {
	if tot <= 0 {
		return fmt.Errorf("oracle gate failed: zero operations executed")
	}
	pass := float64(matched+bothErr) * 100.0 / float64(tot)
	errPct := float64(errMismatch) * 100.0 / float64(tot)
	if pass < minPass {
		return fmt.Errorf("oracle gate failed: pass rate %.2f%% < required %.2f%%", pass, minPass)
	}
	if maxErrPct >= 0 && errPct > maxErrPct {
		return fmt.Errorf("oracle gate failed: err_mismatch %.2f%% > allowed %.2f%%", errPct, maxErrPct)
	}
	return nil
}

func resolveSeed(target string, flagSeed int64) int64 {
	if flagSeed > 0 {
		return flagSeed
	}
	if flagSeed == 0 {
		return time.Now().UnixNano()
	}
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "pg16", "pg", "postgres":
		return defaultPG16GateSeed
	case "mssql", "tsql", "sqlserver":
		return defaultMSSQLGateSeed
	default:
		return time.Now().UnixNano()
	}
}

func classifyError(errMsg string) string {
	low := strings.ToLower(errMsg)
	switch {
	case strings.Contains(low, "division by zero"), strings.Contains(low, "divide by zero"):
		return "div_zero"
	case strings.Contains(low, "unique"), strings.Contains(low, "primary key"),
		strings.Contains(low, "foreign key"), strings.Contains(low, "check constraint"),
		strings.Contains(low, "not null"), strings.Contains(low, "null value in column"),
		strings.Contains(low, "violates"), strings.Contains(low, "sqlstate 23"),
		strings.Contains(low, "2627"), strings.Contains(low, "547"), strings.Contains(low, "515"):
		return "constraint"
	case strings.Contains(low, "does not exist"), strings.Contains(low, "not found"),
		strings.Contains(low, "invalid object name"), strings.Contains(low, "invalid column name"),
		strings.Contains(low, "unknown column"), strings.Contains(low, "undefined"):
		return "not_found"
	case strings.Contains(low, "syntax error"), strings.Contains(low, "incorrect syntax"),
		strings.Contains(low, "parse error"), strings.Contains(low, "unexpected"):
		return "syntax"
	case strings.Contains(low, "overflow"), strings.Contains(low, "out of range"),
		strings.Contains(low, "truncat"):
		return "overflow"
	case strings.Contains(low, "invalid input syntax"), strings.Contains(low, "cannot cast"),
		strings.Contains(low, "conversion failed"), strings.Contains(low, "type mismatch"),
		strings.Contains(low, "cannot convert"):
		return "type"
	default:
		return "other"
	}
}

func recordDDLStepResult(stats *diffStats, kind, stmt, oracleErr, lionErr string) bool {
	if oracleErr == "" && lionErr == "" {
		return true
	}
	stats.record(kind+"_DDL", stmt, queryRes{err: oracleErr}, queryRes{err: lionErr})
	return false
}

func normFloat(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return fmt.Sprintf("%v", f)
	}
	if math.Abs(f) < 1e-12 {
		return "0"
	}
	s := strconv.FormatFloat(f, 'g', 12, 64)
	if s == "-0" {
		return "0"
	}
	return s
}

func truncRows(r []string) []string {
	if len(r) <= 5 {
		return r
	}
	return append(append([]string{}, r[:5]...), fmt.Sprintf("...(%d total)", len(r)))
}

func firstDiff(a, b []string) string {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return fmt.Sprintf("\n  Diff@%d: oracle=%q vs lion=%q", i, a[i], b[i])
		}
	}
	if len(a) != len(b) {
		return fmt.Sprintf("\n  DiffLen: oracle=%d vs lion=%d", len(a), len(b))
	}
	return ""
}

func (s *diffStats) report(label string, elapsed time.Duration, seed int64) {
	tot := s.totalOps.Load()
	m := s.matched.Load()
	be := s.bothErr.Load()
	em := s.errMismatch.Load()
	vm := s.valMismatch.Load()
	fmt.Printf("\n=== SpecKit Random SQL: %s (%s, %d ops, seed=%d) ===\n",
		label, elapsed.Round(time.Millisecond), tot, seed)
	fmt.Printf("  Matched (same rows):        %d\n", m)
	fmt.Printf("  Both errored (parity):      %d\n", be)
	fmt.Printf("  Error vs Success mismatch:  %d (%.2f%%)\n", em, float64(em)*100.0/math.Max(1, float64(tot)))
	fmt.Printf("  Row/Value mismatch:         %d\n", vm)
	fmt.Printf("  Total pass rate:            %.2f%%\n\n", s.passRate())

	s.mu.Lock()
	defer s.mu.Unlock()
	var keys []string
	for k := range s.samples {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Printf("--- Discrepancy Samples by Generator Kind (%d buckets) ---\n", len(keys))
	for _, k := range keys {
		smp := s.samples[k]
		fmt.Printf("[%s] (count=%d)\n  SQL:    %s\n  Oracle: err=%q rows=%v\n  Lion:   err=%q rows=%v%s\n",
			smp.kind, smp.cnt, smp.sql, smp.oracle.err, truncRows(smp.oracle.rows),
			smp.lion.err, truncRows(smp.lion.rows), firstDiff(smp.oracle.rows, smp.lion.rows))
	}
}

func startProgressReporter(tag string, start time.Time, stats *diffStats) chan struct{} {
	doneCh := make(chan struct{})
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-doneCh:
				return
			case <-ticker.C:
				tot := stats.totalOps.Load()
				m := stats.matched.Load()
				be := stats.bothErr.Load()
				em := stats.errMismatch.Load()
				vm := stats.valMismatch.Load()
				fmt.Printf("[%s t=%s] ops=%d matched=%d both_err=%d err_mismatch=%d val_mismatch=%d pass=%.2f%%\n",
					tag, time.Since(start).Round(time.Second), tot, m, be, em, vm, stats.passRate())
			}
		}
	}()
	return doneCh
}

func main() {
	cfg := gateConfig{}
	flag.StringVar(&cfg.target, "target", "pg16", "Oracle target: pg16 or mssql")
	flag.DurationVar(&cfg.dur, "duration", 1*time.Minute, "Fuzz duration")
	flag.IntVar(&cfg.workers, "workers", 8, "Concurrent workers")
	flag.Int64Var(&cfg.seed, "seed", -1, "PRNG seed (-1 = deterministic release gate seed, 0 = random)")
	flag.Float64Var(&cfg.minPass, "min-pass", 98.0, "Minimum required pass rate percentage")
	flag.Float64Var(&cfg.maxErrPct, "max-err-pct", 0.5, "Maximum allowed error-mismatch percentage (<0 disables)")
	flag.BoolVar(&cfg.strictTypes, "strict-types", false, "Compare wire integer widths, exact NUMERIC precision, and microsecond timestamps")
	flag.StringVar(&cfg.pgDSN, "pg-dsn", "postgres://maro@127.0.0.1:5432/postgres?sslmode=disable", "PostgreSQL 16 oracle DSN")
	flag.StringVar(&cfg.lionPGDSN, "lion-pg-dsn", "postgres://postgres@127.0.0.1:15433/postgres?sslmode=disable", "LionSQL PGWire DSN")
	flag.StringVar(&cfg.msDSN, "ms-dsn", "sqlserver://sa:YourStrong!Passw0rd@127.0.0.1:11434?database=master&encrypt=disable", "SQL Server oracle DSN")
	flag.StringVar(&cfg.lionMSDSN, "lion-ms-dsn", "sqlserver://sa:YourStrong!Passw0rd@127.0.0.1:11433?database=master&encrypt=disable", "LionSQL TDS DSN")
	flag.Parse()

	cfg.seed = resolveSeed(cfg.target, cfg.seed)
	strictTypes.Store(cfg.strictTypes)
	ctx := context.Background()

	var stats *diffStats
	var runErr error
	start := time.Now()

	switch strings.ToLower(strings.TrimSpace(cfg.target)) {
	case "pg16", "pg", "postgres":
		stats, runErr = runPG16(ctx, cfg)
	case "mssql", "tsql", "sqlserver":
		stats, runErr = runMSSQL(ctx, cfg)
	default:
		fmt.Fprintf(os.Stderr, "unsupported -target %q (expected pg16 or mssql)\n", cfg.target)
		os.Exit(2)
	}
	if runErr != nil {
		fmt.Fprintf(os.Stderr, "oracle runner error: %v\n", runErr)
		os.Exit(1)
	}

	if err := checkGateCriteria(
		stats.totalOps.Load(),
		stats.matched.Load(),
		stats.bothErr.Load(),
		stats.errMismatch.Load(),
		cfg.minPass,
		cfg.maxErrPct,
	); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
	fmt.Printf("[PASS] %s oracle gate satisfied in %s (pass=%.2f%% >= %.2f%%, err_mismatch=%.2f%% <= %.2f%%)\n",
		cfg.target, time.Since(start).Round(time.Millisecond), stats.passRate(), cfg.minPass, stats.errMismatchPct(), cfg.maxErrPct)
}
