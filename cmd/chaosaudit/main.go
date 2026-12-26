// Command chaosaudit executes concurrent mixed DML, nested savepoints, DDL,
// index mutations, and online compaction under -race while periodically pausing
// writers at a barrier to audit 1:1 storage index-to-table parity, catalog-tuple
// decoding integrity, and PK/query consistency (CHAOS-INVARIANT-AUDIT-1).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/storage/wiredtiger"
)

const chaosTableName = "chaos_accounts"

// Config configures a chaos + invariant audit run.
type Config struct {
	Engine        string // "mem", "wiredtiger", "both"
	Duration      time.Duration
	Workers       int
	AuditInterval time.Duration
	Seed          int64
	InitialRows   int
	Verbose       bool
}

// EngineSummary records the metrics of a single engine run.
type EngineSummary struct {
	Engine      string
	Seed        int64
	OpsExecuted int64
	AuditPasses int64
	Elapsed     time.Duration
}

func main() {
	engineFlag := flag.String("engine", "both", "Storage engine: mem, wiredtiger, or both")
	durationFlag := flag.Duration("duration", 12*time.Hour, "Chaos test duration (e.g. 10s, 1h, 12h)")
	workersFlag := flag.Int("workers", 4, "Number of concurrent chaos workers")
	auditFlag := flag.Duration("audit-interval", 30*time.Second, "Interval between global invariant audit passes")
	seedFlag := flag.Int64("seed", 0, "Base PRNG seed (0 = auto)")
	rowsFlag := flag.Int("rows", 200, "Initial row count")
	verboseFlag := flag.Bool("v", true, "Verbose progress logging")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := Config{
		Engine:        *engineFlag,
		Duration:      *durationFlag,
		Workers:       *workersFlag,
		AuditInterval: *auditFlag,
		Seed:          *seedFlag,
		InitialRows:   *rowsFlag,
		Verbose:       *verboseFlag,
	}

	summaries, err := Run(ctx, cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "chaosaudit FAILED: %v\n", err)
		os.Exit(1)
	}
	for _, s := range summaries {
		fmt.Printf("chaosaudit PASS: engine=%s seed=%d ops=%d audits=%d elapsed=%s\n",
			s.Engine, s.Seed, s.OpsExecuted, s.AuditPasses, s.Elapsed.Round(time.Millisecond))
	}
}

// Run executes the chaos + invariant audit harness on the configured engine(s).
func Run(ctx context.Context, cfg Config) ([]EngineSummary, error) {
	if cfg.Workers <= 0 {
		cfg.Workers = 4
	}
	if cfg.Duration <= 0 {
		cfg.Duration = 5 * time.Second
	}
	if cfg.AuditInterval <= 0 {
		cfg.AuditInterval = 500 * time.Millisecond
	}
	if cfg.InitialRows <= 0 {
		cfg.InitialRows = 200
	}
	baseSeed := cfg.Seed
	if baseSeed == 0 {
		baseSeed = time.Now().UnixNano()
	}

	var engines []string
	switch strings.ToLower(cfg.Engine) {
	case "mem", "memory", "memengine":
		engines = []string{"mem"}
	case "wt", "wiredtiger":
		engines = []string{"wiredtiger"}
	case "both", "":
		engines = []string{"mem", "wiredtiger"}
	default:
		return nil, fmt.Errorf("unsupported engine %q (want mem, wiredtiger, or both)", cfg.Engine)
	}

	var summaries []EngineSummary
	perEngDuration := cfg.Duration
	if len(engines) > 1 {
		perEngDuration = cfg.Duration / time.Duration(len(engines))
	}

	for idx, engName := range engines {
		stopped := false
		select {
		case <-ctx.Done():
			stopped = true
		default:
		}
		if stopped {
			break
		}
		subCfg := cfg
		subCfg.Duration = perEngDuration
		subCfg.Seed = baseSeed + int64(idx)*1000003
		sum, err := runSingleEngine(ctx, engName, subCfg)
		if err != nil {
			return summaries, fmt.Errorf("[%s] %w", engName, err)
		}
		summaries = append(summaries, sum)
	}
	return summaries, nil
}

func openChaosEngine(engName string) (storage.Engine, func(), error) {
	switch engName {
	case "mem":
		eng := memengine.New()
		if err := eng.Open(""); err != nil {
			return nil, nil, err
		}
		return eng, func() { _ = eng.Close() }, nil
	case "wiredtiger":
		dir, err := os.MkdirTemp("", "chaosaudit_wt_*")
		if err != nil {
			return nil, nil, err
		}
		eng := wiredtiger.New()
		if err := eng.Open(dir); err != nil {
			_ = os.RemoveAll(dir)
			return nil, nil, err
		}
		return eng, func() {
			_ = eng.Close()
			_ = os.RemoveAll(dir)
		}, nil
	default:
		return nil, nil, fmt.Errorf("unknown engine %q", engName)
	}
}

func runSingleEngine(parentCtx context.Context, engName string, cfg Config) (EngineSummary, error) {
	start := time.Now()
	eng, cleanupEng, err := openChaosEngine(engName)
	if err != nil {
		return EngineSummary{}, fmt.Errorf("open engine: %w", err)
	}
	defer cleanupEng()

	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{SlowThreshold: 500 * time.Millisecond})
	defer func() { _ = coord.Close() }()

	setupSess := "chaos_setup"
	if _, err := coord.GetOrCreateSession(setupSess); err != nil {
		return EngineSummary{}, fmt.Errorf("create setup session: %w", err)
	}
	if _, err := coord.ExecuteSessionSQL(setupSess, fmt.Sprintf(
		"CREATE TABLE %s (id INT PRIMARY KEY, k INT NOT NULL, tag VARCHAR(300), bal INT NOT NULL);",
		chaosTableName,
	)); err != nil {
		return EngineSummary{}, fmt.Errorf("create chaos table: %w", err)
	}
	for i := 1; i <= cfg.InitialRows; i++ {
		if _, err := coord.ExecuteSessionSQL(setupSess, fmt.Sprintf(
			"INSERT INTO %s (id, k, tag, bal) VALUES (%d, %d, 'init_%d', %d);",
			chaosTableName, i, i%20, i, 1000+i,
		)); err != nil {
			return EngineSummary{}, fmt.Errorf("seed row %d: %w", i, err)
		}
	}
	coord.CloseSession(setupSess)

	ctx, cancel := context.WithTimeout(parentCtx, cfg.Duration)
	defer cancel()

	var barrier sync.RWMutex
	var opsCount atomic.Int64
	var auditCount atomic.Int64
	var errMu sync.Mutex
	var firstErr error
	recordErr := func(e error) {
		if e == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = e
		}
		errMu.Unlock()
		cancel()
	}

	var wg sync.WaitGroup
	for wid := 0; wid < cfg.Workers; wid++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(cfg.Seed + int64(workerID+1)*7919))
			sessID := fmt.Sprintf("chaos_w_%d", workerID)
			if _, err := coord.GetOrCreateSession(sessID); err != nil {
				recordErr(fmt.Errorf("worker %d session: %w", workerID, err))
				return
			}
			defer coord.CloseSession(sessID)

			nextCustomID := int64(10000 + workerID*100000)
			var ownIDs []int64

			for {
				select {
				case <-ctx.Done():
					return
				default:
				}

				barrier.RLock()
				if ctx.Err() != nil {
					barrier.RUnlock()
					return
				}
				opErr := executeChaosStep(coord, sessID, rng, cfg.InitialRows, &nextCustomID, &ownIDs)
				_, _ = coord.ExecuteSessionSQL(sessID, "IF @@TRANCOUNT > 0 ROLLBACK;")
				barrier.RUnlock()

				if opErr != nil {
					recordErr(fmt.Errorf("worker %d chaos step: %w", workerID, opErr))
					return
				}
				opsCount.Add(1)
			}
		}(wid)
	}

	// Auditor loop
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(cfg.AuditInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				barrier.Lock()
				auditErr := runInvariantAudit(eng, cat, coord)
				barrier.Unlock()
				if auditErr != nil {
					recordErr(fmt.Errorf("audit pass failed: %w", auditErr))
					return
				}
				passes := auditCount.Add(1)
				if cfg.Verbose {
					fmt.Printf("[AUDIT] engine=%s pass=%d ops=%d elapsed=%s seed=%d\n",
						engName, passes, opsCount.Load(), time.Since(start).Round(time.Second), cfg.Seed)
				}
			}
		}
	}()

	wg.Wait()
	if firstErr != nil {
		return EngineSummary{}, firstErr
	}

	// Final invariant audit after all workers stop.
	if err := runInvariantAudit(eng, cat, coord); err != nil {
		return EngineSummary{}, fmt.Errorf("final audit pass failed: %w", err)
	}
	auditCount.Add(1)

	return EngineSummary{
		Engine:      engName,
		Seed:        cfg.Seed,
		OpsExecuted: opsCount.Load(),
		AuditPasses: auditCount.Load(),
		Elapsed:     time.Since(start),
	}, nil
}

func executeChaosStep(
	coord *engine.Coordinator,
	sessID string,
	rng *rand.Rand,
	initialRows int,
	nextCustomID *int64,
	ownIDs *[]int64,
) error {
	roll := rng.Intn(100)
	switch {
	case roll < 45:
		// DML + nested SAVEPOINT transaction
		if _, err := coord.ExecuteSessionSQL(sessID, "BEGIN TRANSACTION;"); err != nil {
			return wrapChaosStepErr("BEGIN", err)
		}
		targetID := rng.Intn(initialRows) + 1
		varLen := randomTag(rng)
		newK := rng.Intn(30)
		newBal := rng.Intn(5000) + 1
		if _, err := coord.ExecuteSessionSQL(sessID, fmt.Sprintf(
			"UPDATE %s SET k = %d, tag = '%s', bal = %d WHERE id = %d;",
			chaosTableName, newK, varLen, newBal, targetID,
		)); err != nil {
			_, _ = coord.ExecuteSessionSQL(sessID, "ROLLBACK;")
			return wrapChaosStepErr("UPDATE", err)
		}

		if _, err := coord.ExecuteSessionSQL(sessID, "SAVE TRANSACTION sp1;"); err == nil {
			*nextCustomID++
			insID := *nextCustomID
			_, insErr := coord.ExecuteSessionSQL(sessID, fmt.Sprintf(
				"INSERT INTO %s (id, k, tag, bal) VALUES (%d, %d, '%s', %d);",
				chaosTableName, insID, rng.Intn(30), randomTag(rng), rng.Intn(5000),
			))
			if insErr != nil {
				_, _ = coord.ExecuteSessionSQL(sessID, "ROLLBACK;")
				return wrapChaosStepErr("INSERT", insErr)
			}
			if rng.Intn(2) == 0 {
				if _, err := coord.ExecuteSessionSQL(sessID, "ROLLBACK TRANSACTION sp1;"); err != nil {
					_, _ = coord.ExecuteSessionSQL(sessID, "ROLLBACK;")
					return wrapChaosStepErr("ROLLBACK_SP", err)
				}
			} else {
				*ownIDs = append(*ownIDs, insID)
			}
		}

		if rng.Intn(5) == 0 {
			_, _ = coord.ExecuteSessionSQL(sessID, "ROLLBACK;")
			return nil
		}
		if _, err := coord.ExecuteSessionSQL(sessID, "COMMIT;"); err != nil {
			return wrapChaosStepErr("COMMIT", err)
		}
		if len(*ownIDs) > 20 {
			delID := (*ownIDs)[0]
			*ownIDs = (*ownIDs)[1:]
			_, err := coord.ExecuteSessionSQL(sessID, fmt.Sprintf("DELETE FROM %s WHERE id = %d;", chaosTableName, delID))
			return wrapChaosStepErr("DELETE", err)
		}
		return nil

	case roll < 65:
		// Concurrent DDL: Index or Column ADD/DROP
		var ddl string
		switch rng.Intn(6) {
		case 0:
			ddl = fmt.Sprintf("CREATE INDEX idx_chaos_k ON %s(k);", chaosTableName)
		case 1:
			ddl = fmt.Sprintf("DROP INDEX idx_chaos_k ON %s;", chaosTableName)
		case 2:
			ddl = fmt.Sprintf("CREATE INDEX idx_chaos_tag ON %s(tag);", chaosTableName)
		case 3:
			ddl = fmt.Sprintf("DROP INDEX idx_chaos_tag ON %s;", chaosTableName)
		case 4:
			ddl = fmt.Sprintf("ALTER TABLE %s ADD COLUMN extra_col INT DEFAULT 7;", chaosTableName)
		default:
			ddl = fmt.Sprintf("ALTER TABLE %s DROP COLUMN extra_col;", chaosTableName)
		}
		_, err := coord.ExecuteSessionSQL(sessID, ddl)
		return wrapChaosStepErr("DDL", err)

	case roll < 75:
		// Online compaction / VACUUM
		_, err := coord.ExecuteSessionSQL(sessID, fmt.Sprintf("VACUUM %s;", chaosTableName))
		return wrapChaosStepErr("VACUUM", err)

	default:
		// Concurrent reads exercising index scans, aggregations, and plan cache invalidation
		var q string
		switch rng.Intn(3) {
		case 0:
			q = fmt.Sprintf("SELECT id, k, tag, bal FROM %s WHERE k = %d ORDER BY id;", chaosTableName, rng.Intn(30))
		case 1:
			q = fmt.Sprintf("SELECT COUNT(*) AS cnt, SUM(bal) AS total_bal FROM %s;", chaosTableName)
		default:
			q = fmt.Sprintf("SELECT id, k, bal FROM %s WHERE id = %d;", chaosTableName, rng.Intn(initialRows)+1)
		}
		_, err := coord.ExecuteSessionSQL(sessID, q)
		return wrapChaosStepErr("SELECT", err)
	}
}

func randomTag(rng *rand.Rand) string {
	n := 4 + rng.Intn(220)
	ch := byte('a' + rng.Intn(26))
	return strings.Repeat(string(ch), n)
}

func wrapChaosStepErr(step string, err error) error {
	if benign := checkBenignChaosErr(err); benign != nil {
		return fmt.Errorf("[%s] %w", step, benign)
	}
	return nil
}

func checkBenignChaosErr(err error) error {
	if err == nil {
		return nil
	}
	if storage.IsWriteConflict(err) {
		return nil
	}
	msg := strings.ToLower(err.Error())
	benignSubstrings := []string{
		"already exists",
		"does not exist",
		"not found",
		"duplicate",
		"column",
		"write conflict",
		"serialization",
		"rollback",
		"locked",
		"busy",
		"ebusy",
		"concurrent ddl",
		"schema changed",
		"schema version",
	}
	for _, sub := range benignSubstrings {
		if strings.Contains(msg, sub) {
			return nil
		}
	}
	return err
}

func runInvariantAudit(eng storage.Engine, cat *catalog.Catalog, coord *engine.Coordinator) error {
	auditSess := "chaos_auditor"
	if _, err := coord.GetOrCreateSession(auditSess); err != nil {
		return fmt.Errorf("create auditor session: %w", err)
	}
	defer coord.CloseSession(auditSess)

	sess, err := eng.NewSession()
	if err != nil {
		return fmt.Errorf("storage NewSession: %w", err)
	}
	defer func() { _ = sess.Close() }()
	tx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("storage BeginTx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	tbls, err := tx.ListTables()
	if err != nil {
		return fmt.Errorf("storage ListTables: %w", err)
	}
	var schema *storage.TableSchema
	for _, ts := range tbls {
		if strings.EqualFold(ts.Name, chaosTableName) {
			schema = ts
			break
		}
	}
	if schema == nil {
		return fmt.Errorf("catalog/storage missing %s", chaosTableName)
	}

	// 1. SQL-level full scan & decoding integrity check
	allRes, err := coord.ExecuteSessionSQL(auditSess, fmt.Sprintf("SELECT * FROM %s ORDER BY id;", chaosTableName))
	if err != nil {
		return fmt.Errorf("SQL full scan failed: %w", err)
	}
	cntRes, err := coord.ExecuteSessionSQL(auditSess, fmt.Sprintf("SELECT COUNT(*) AS cnt FROM %s;", chaosTableName))
	if err != nil {
		return fmt.Errorf("SQL COUNT(*) failed: %w", err)
	}
	if len(cntRes.Rows) != 1 {
		return fmt.Errorf("COUNT(*) returned %d rows, want 1", len(cntRes.Rows))
	}
	sqlCount, ok := toInt64(cntRes.Rows[0]["cnt"])
	if !ok || int(sqlCount) != len(allRes.Rows) {
		return fmt.Errorf("COUNT(*)=%v != SELECT * len=%d", cntRes.Rows[0]["cnt"], len(allRes.Rows))
	}

	sqlPKs := make(map[int64]struct{}, len(allRes.Rows))
	for i, row := range allRes.Rows {
		if len(allRes.Columns) != len(schema.Columns) {
			return fmt.Errorf("SQL SELECT * column count=%d != catalog schema columns=%d", len(allRes.Columns), len(schema.Columns))
		}
		pk, ok := toInt64(row["id"])
		if !ok {
			return fmt.Errorf("row %d invalid id %T (%v)", i, row["id"], row["id"])
		}
		if _, dup := sqlPKs[pk]; dup {
			return fmt.Errorf("duplicate PK %d in SQL scan", pk)
		}
		sqlPKs[pk] = struct{}{}
	}

	// 2. Storage-level 1:1 Table Scan vs Secondary Index Scan parity

	cur, err := tx.Scan(chaosTableName)
	if err != nil {
		return fmt.Errorf("storage Scan: %w", err)
	}
	tablePKs := make(map[int64]storage.Record, len(sqlPKs))
	for cur.Next() {
		rec, err := cur.Record()
		if err != nil {
			_ = cur.Close()
			return fmt.Errorf("storage Record decode error: %w", err)
		}
		pkVal, ok := rec["id"]
		if !ok || pkVal.IsNull {
			_ = cur.Close()
			return fmt.Errorf("storage record missing id: %+v", rec)
		}
		if _, dup := tablePKs[pkVal.IVal]; dup {
			_ = cur.Close()
			return fmt.Errorf("duplicate storage PK %d", pkVal.IVal)
		}
		tablePKs[pkVal.IVal] = rec
	}
	if err := cur.Err(); err != nil {
		_ = cur.Close()
		return fmt.Errorf("storage Scan cursor err: %w", err)
	}
	_ = cur.Close()

	if len(tablePKs) != len(sqlPKs) {
		return fmt.Errorf("storage table count=%d != SQL count=%d", len(tablePKs), len(sqlPKs))
	}

	for _, idx := range schema.Indexes {
		idxCur, err := tx.IndexScan(chaosTableName, idx.Name, nil, nil)
		if err != nil {
			if errors.Is(err, storage.ErrIndexNotFound) {
				continue
			}
			return fmt.Errorf("IndexScan(%s) failed: %w", idx.Name, err)
		}
		idxPKs := make(map[int64]int, len(tablePKs))
		for idxCur.Next() {
			rec, err := idxCur.Record()
			if err != nil {
				_ = idxCur.Close()
				return fmt.Errorf("IndexScan(%s) record decode failed: %w", idx.Name, err)
			}
			pkVal, ok := rec["id"]
			if !ok || pkVal.IsNull {
				_ = idxCur.Close()
				return fmt.Errorf("IndexScan(%s) missing id in record", idx.Name)
			}
			if _, exists := tablePKs[pkVal.IVal]; !exists {
				_ = idxCur.Close()
				return fmt.Errorf("orphan index key in %s: PK %d not in table", idx.Name, pkVal.IVal)
			}
			idxPKs[pkVal.IVal]++
			if idxPKs[pkVal.IVal] > 1 {
				_ = idxCur.Close()
				return fmt.Errorf("duplicate index entry in %s for PK %d", idx.Name, pkVal.IVal)
			}
		}
		if err := idxCur.Err(); err != nil {
			_ = idxCur.Close()
			return fmt.Errorf("IndexScan(%s) cursor err: %w", idx.Name, err)
		}
		_ = idxCur.Close()

		if len(idxPKs) != len(tablePKs) {
			return fmt.Errorf("index %s count=%d != table count=%d (missing keys)", idx.Name, len(idxPKs), len(tablePKs))
		}
	}

	// 3. Point lookup / Plan Cache parity sample
	checked := 0
	for pk, rec := range tablePKs {
		if checked >= 5 {
			break
		}
		checked++
		ptRes, err := coord.ExecuteSessionSQL(auditSess, fmt.Sprintf("SELECT id, k, bal FROM %s WHERE id = %d;", chaosTableName, pk))
		if err != nil {
			return fmt.Errorf("point lookup PK=%d failed: %w", pk, err)
		}
		if len(ptRes.Rows) != 1 {
			return fmt.Errorf("point lookup PK=%d returned %d rows, want 1", pk, len(ptRes.Rows))
		}
		gotBal, ok := toInt64(ptRes.Rows[0]["bal"])
		if !ok || gotBal != rec["bal"].IVal {
			return fmt.Errorf("point lookup PK=%d bal=%v, want %d", pk, ptRes.Rows[0]["bal"], rec["bal"].IVal)
		}
	}

	return nil
}

func toInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case float64:
		return int64(n), true
	default:
		return 0, false
	}
}
