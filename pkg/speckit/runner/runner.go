package runner

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/speckit/grammar"
	"lionsql/pkg/speckit/minimizer"
	"lionsql/pkg/speckit/oracle"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/storage/wiredtiger"
)

// Config configures the Spec Discovery Runner.
type Config struct {
	Duration         time.Duration
	Workers          int
	MaxDepth         int
	OracleType       string        // "norec", "dualengine", "protocol", "all"
	OutputDir        string        // Directory to write TDD Red test files (e.g. "test/spec_defects")
	Verbose          bool
	Hardcore         bool          // Enables heterogeneous engines, multi-table joins, subqueries, adversarial types, transaction chaos
	MutationRatio    float64       // Frequency of interleaved DML and transaction rollbacks (e.g. 0.20)
	AsymmetricIndex  bool          // Asymmetrically build secondary indexes on engine 2
	Seed             int64         // Base PRNG seed for deterministic replay (0 = auto)
	ProtocolParity   bool          // Enable PGWire/TDS vs In-Process protocol parity checks
	MaxDiscrepancies int           // Stop early after recording N discrepancies (0 = unlimited)
	ReportInterval   time.Duration // Periodic progress log interval (0 = disabled)
}

// Result summarizes the discovery run.
type Result struct {
	TotalQueries    int64
	TotalTables     int64
	Discrepancies   []*oracle.Discrepancy
	TDDTestFiles    []string
	ElapsedDuration time.Duration
	OracleExecuted  oracle.DiscrepancyType
	Seed            int64
}

// Run executes the autonomous discovery loop.
func Run(ctx context.Context, cfg Config) (*Result, error) {
	if cfg.Workers <= 0 {
		cfg.Workers = 2
	}
	if cfg.MaxDepth <= 0 {
		cfg.MaxDepth = 3
	}
	if cfg.Duration <= 0 {
		cfg.Duration = 10 * time.Second
	}
	if cfg.OutputDir != "" {
		_ = os.MkdirAll(cfg.OutputDir, 0755)
	}

	baseSeed := cfg.Seed
	if baseSeed == 0 {
		baseSeed = time.Now().UnixNano()
	}

	res := &Result{Seed: baseSeed}
	switch strings.ToLower(cfg.OracleType) {
	case "dualengine":
		res.OracleExecuted = oracle.DiscrepancyDualEngine
	case "protocol":
		res.OracleExecuted = oracle.DiscrepancyProtocol
	case "tlp":
		res.OracleExecuted = oracle.DiscrepancyTLP
	case "pqs":
		res.OracleExecuted = oracle.DiscrepancyPQS
	case "norec":
		res.OracleExecuted = oracle.DiscrepancyNoREC
	case "all":
		res.OracleExecuted = "All"
	default:
		res.OracleExecuted = oracle.DiscrepancyNoREC
	}
	var queryCount atomic.Int64
	var tableCount atomic.Int64
	var discMu sync.Mutex

	ctx, cancel := context.WithTimeout(ctx, cfg.Duration)
	defer cancel()

	var wg sync.WaitGroup
	start := time.Now()

	if cfg.ReportInterval > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ticker := time.NewTicker(cfg.ReportInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					elapsed := time.Since(start)
					q := queryCount.Load()
					t := tableCount.Load()
					discMu.Lock()
					d := len(res.Discrepancies)
					discMu.Unlock()
					qps := float64(q) / elapsed.Seconds()
					fmt.Printf("[PROGRESS] elapsed=%s tables=%d queries=%d qps=%.1f discrepancies=%d seed=%d\n",
						elapsed.Round(time.Second), t, q, qps, d, baseSeed)
				}
			}
		}()
	}

	for workerID := 0; workerID < cfg.Workers; workerID++ {
		wg.Add(1)
		go func(wid int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(baseSeed + int64(wid)*1000003))

			// Primary Engine: In-Memory OCC
			eng := memengine.New()
			_ = eng.Open("")
			defer func() { _ = eng.Close() }()
			const fuzzSlowThreshold = 500 * time.Millisecond
			cat := catalog.New(eng)
			coord := engine.NewCoordinator(cat, eng, engine.Config{SlowThreshold: fuzzSlowThreshold})
			defer func() { _ = coord.Close() }()

			var protoH *oracle.ProtocolHarness
			if cfg.ProtocolParity || strings.EqualFold(cfg.OracleType, "protocol") {
				var protoErr error
				protoH, protoErr = oracle.NewProtocolHarness(cat, eng, coord)
				if protoErr != nil {
					if cfg.Verbose {
						fmt.Printf("[WARN] Worker %d protocol harness unavailable: %v\n", wid, protoErr)
					}
				} else {
					defer protoH.Close()
				}
			}

			sessID := fmt.Sprintf("spec_runner_worker_%d", wid)
			_, _ = coord.GetOrCreateSession(sessID)
			defer coord.CloseSession(sessID)

			// Secondary Engine for differential verification
			var coord2 *engine.Coordinator
			var sessID2 string
			var engine1Name = "MemEngine"
			var engine2Name = "MemEngine2"
			var wtEng *wiredtiger.Engine
			var wtDir string
			var cat2 *catalog.Catalog

			if cfg.OracleType == "dualengine" || cfg.OracleType == "all" {
				// Try WiredTiger first for true heterogeneous differential testing
				wtDir = filepath.Join(os.TempDir(), fmt.Sprintf("wt_spec_fuzz_%d_%d", wid, time.Now().UnixNano()))
				_ = os.MkdirAll(wtDir, 0755)
				wtEng = wiredtiger.New()
				if err := wtEng.Open(wtDir); err == nil {
					cat2 = catalog.New(wtEng)
					coord2 = engine.NewCoordinator(cat2, wtEng, engine.Config{SlowThreshold: fuzzSlowThreshold})
					engine2Name = "WiredTiger"
					defer func() {
						if wtEng != nil {
							_ = wtEng.Close()
						}
						_ = os.RemoveAll(wtDir)
					}()
				} else {
					// Fallback to second MemEngine instance if WiredTiger is not compiled
					_ = os.RemoveAll(wtDir)
					wtDir = ""
					wtEng = nil
					eng2 := memengine.New()
					_ = eng2.Open("")
					defer func() { _ = eng2.Close() }()
					cat2 = catalog.New(eng2)
					coord2 = engine.NewCoordinator(cat2, eng2, engine.Config{SlowThreshold: fuzzSlowThreshold})
					engine2Name = "MemEngine2"
				}
				// Register coord2.Close() after engine Close() so LIFO runs coord2.Close() first.
				defer func() {
					if coord2 != nil {
						_ = coord2.Close()
					}
				}()
				sessID2 = fmt.Sprintf("spec_runner_worker2_%d", wid)
				_, _ = coord2.GetOrCreateSession(sessID2)
			}

			for {
				select {
				case <-ctx.Done():
					return
				default:
				}

				// 1. Generate Table Schema and Seed Data
				isMultiTable := cfg.Hardcore && (rng.Float64() < 0.4)
				var table grammar.TableSchema
				var multi grammar.MultiTableSchema
				var allDDLs []string
				var allDMLs []string
				var tblNamesToDrop []string

				if isMultiTable {
					baseName := fmt.Sprintf("fuzz_m%d_%d", wid, rng.Intn(100000))
					numCols := rng.Intn(3) + 3
					multi = grammar.GenerateMultiTableSchema(rng, baseName, numCols)
					table = multi.Primary
					allDDLs = multi.GenerateAllDDL()
					allDMLs = multi.GenerateAllInsertDML(rng, 10)
					tblNamesToDrop = []string{multi.Primary.Name, multi.Secondary.Name}
				} else {
					tblName := fmt.Sprintf("fuzz_w%d_%d", wid, rng.Intn(100000))
					numCols := rng.Intn(4) + 3 // 3 to 6 columns
					table = grammar.GenerateTableSchema(rng, tblName, numCols)
					allDDLs = []string{table.GenerateCreateTableDDL()}
					allDMLs = table.GenerateInsertDML(rng, 10)
					tblNamesToDrop = []string{tblName}
				}
				tableCount.Add(int64(len(tblNamesToDrop)))

				// Reset session transaction state before creating new tables
				_, _ = coord.ExecuteSessionSQL(sessID, "IF @@TRANCOUNT > 0 ROLLBACK;")
				_, _ = coord.ExecuteSessionSQL(sessID, "SET TRANSACTION ISOLATION LEVEL READ COMMITTED;")
				if cs, err := coord.GetOrCreateSession(sessID); err == nil && cs != nil {
					cs.ResetTranCount()
					cs.ClearTxFailed()
					if cs.TxMgr != nil {
						_ = cs.TxMgr.Rollback(context.Background())
						cs.TxMgr.SetActiveStorageTx(nil)
					}
					if cs.Tx() != nil {
						_ = cs.Tx().Rollback()
					}
				}
				if coord2 != nil {
					_, _ = coord2.ExecuteSessionSQL(sessID2, "IF @@TRANCOUNT > 0 ROLLBACK;")
					_, _ = coord2.ExecuteSessionSQL(sessID2, "SET TRANSACTION ISOLATION LEVEL READ COMMITTED;")
					if cs2, err := coord2.GetOrCreateSession(sessID2); err == nil && cs2 != nil {
						cs2.ResetTranCount()
						cs2.ClearTxFailed()
						if cs2.TxMgr != nil {
							_ = cs2.TxMgr.Rollback(context.Background())
							cs2.TxMgr.SetActiveStorageTx(nil)
						}
						if cs2.Tx() != nil {
							_ = cs2.Tx().Rollback()
						}
					}
				}

				// Setup Schema & Data on both engines
				setupFailed := false
				for _, ddl := range allDDLs {
					if _, err := coord.ExecuteSessionSQL(sessID, ddl); err != nil {
						setupFailed = true
						break
					}
					if coord2 != nil {
						if _, err := coord2.ExecuteSessionSQL(sessID2, ddl); err != nil {
							setupFailed = true
							break
						}
					}
				}
				if setupFailed {
					_, _ = coord.ExecuteSessionSQL(sessID, "IF @@TRANCOUNT > 0 ROLLBACK;")
					if coord2 != nil {
						_, _ = coord2.ExecuteSessionSQL(sessID2, "IF @@TRANCOUNT > 0 ROLLBACK;")
					}
					for _, tName := range tblNamesToDrop {
						_, _ = coord.ExecuteSessionSQL(sessID, fmt.Sprintf("DROP TABLE IF EXISTS %s;", tName))
						if coord2 != nil {
							_, _ = coord2.ExecuteSessionSQL(sessID2, fmt.Sprintf("DROP TABLE IF EXISTS %s;", tName))
						}
					}
					continue
				}

				// Duality Dimensions 1~4: Asymmetric Secondary Indexing Configuration
				var eng1IndexDDL string
				var eng2IndexDDL string
				var eng1IndexPreDML bool
				var eng2IndexPreDML bool

				if (cfg.Hardcore || cfg.AsymmetricIndex) && len(table.Columns) > 1 {
					// Duality 1: Target Inversion (0: Engine 1 only, 1: Engine 2 only, 2: Both engines)
					targetChoice := rng.Intn(3)
					hasEng1 := (targetChoice == 0 || targetChoice == 2)
					hasEng2 := (targetChoice == 1 || targetChoice == 2) && coord2 != nil

					// Helper to generate index DDL with Duality 3 (Direction) & Duality 4 (Covering/Composite)
					genIdxDDL := func(engineTag string, forceDir string) string {
						col1 := table.Columns[1].Name
						dir := forceDir
						if dir == "" {
							if rng.Float64() < 0.35 {
								dir = " DESC"
							} else if rng.Float64() < 0.70 {
								dir = " ASC"
							}
						} else {
							dir = " " + dir
						}

						idxName := fmt.Sprintf("idx_%s_%s_%s", table.Name, col1, engineTag)
						if len(table.Columns) >= 3 {
							col2 := table.Columns[2].Name
							choice := rng.Intn(3)
							if choice == 1 {
								// Composite index: (col1 [ASC|DESC], col2)
								return fmt.Sprintf("CREATE INDEX %s ON %s(%s%s, %s);", idxName, table.Name, col1, dir, col2)
							} else if choice == 2 {
								// Covering index: (col1 [ASC|DESC]) INCLUDE (col2)
								return fmt.Sprintf("CREATE INDEX %s ON %s(%s%s) INCLUDE (%s);", idxName, table.Name, col1, dir, col2)
							}
						}
						// Uncovered single-column index
						return fmt.Sprintf("CREATE INDEX %s ON %s(%s%s);", idxName, table.Name, col1, dir)
					}

					// Duality 2: Timing Duality (Pre-DML vs Post-DML)
					if hasEng1 && hasEng2 {
						// Pits Incremental Insertion (Pre-DML) against Bulk Build (Post-DML)
						if rng.Float64() < 0.5 {
							eng1IndexPreDML = true
							eng2IndexPreDML = false
						} else {
							eng1IndexPreDML = false
							eng2IndexPreDML = true
						}
						// Duality 3: Direction Inversion (ASC vs DESC)
						eng1IndexDDL = genIdxDDL("eng1", "ASC")
						eng2IndexDDL = genIdxDDL("eng2", "DESC")
					} else {
						if hasEng1 {
							eng1IndexPreDML = rng.Float64() < 0.5
							eng1IndexDDL = genIdxDDL("eng1", "")
						}
						if hasEng2 {
							eng2IndexPreDML = rng.Float64() < 0.5
							eng2IndexDDL = genIdxDDL("eng2", "")
						}
					}
				}

				// Execute Pre-DML Indexes
				if eng1IndexDDL != "" && eng1IndexPreDML {
					_, _ = coord.ExecuteSessionSQL(sessID, eng1IndexDDL)
				}
				if eng2IndexDDL != "" && eng2IndexPreDML && coord2 != nil {
					_, _ = coord2.ExecuteSessionSQL(sessID2, eng2IndexDDL)
				}

				// Execute DMLs
				for _, dml := range allDMLs {
					_, _ = coord.ExecuteSessionSQL(sessID, dml)
					if coord2 != nil {
						_, _ = coord2.ExecuteSessionSQL(sessID2, dml)
					}
				}

				// Execute Post-DML Indexes
				if eng1IndexDDL != "" && !eng1IndexPreDML {
					_, _ = coord.ExecuteSessionSQL(sessID, eng1IndexDDL)
				}
				if eng2IndexDDL != "" && !eng2IndexPreDML && coord2 != nil {
					_, _ = coord2.ExecuteSessionSQL(sessID2, eng2IndexDDL)
				}

				// 2. Generate and Evaluate Queries
				for qIdx := 0; qIdx < 15; qIdx++ {
					select {
					case <-ctx.Done():
						for _, tName := range tblNamesToDrop {
							_, _ = coord.ExecuteSessionSQL(sessID, fmt.Sprintf("DROP TABLE IF EXISTS %s;", tName))
							if coord2 != nil {
								_, _ = coord2.ExecuteSessionSQL(sessID2, fmt.Sprintf("DROP TABLE IF EXISTS %s;", tName))
							}
						}
						return
					default:
					}

					var disc *oracle.Discrepancy
					var err error

					// Interleave Transactional Mutation Chaos & Dimension 1, 2, 4
					if cfg.Hardcore && cfg.MutationRatio > 0 && rng.Float64() < cfg.MutationRatio {
						chaosChoice := rng.Intn(11)
						switch chaosChoice {
						case 0:
							// Dimension 1: Online Schema Evolution Duality (ALTER TABLE ADD/DROP tail COLUMN)
							if !isMultiTable {
								evoDDL, updatedTable, ok := grammar.GenerateSchemaEvolutionDDL(rng, table)
								if ok {
									_, err1 := coord.ExecuteSessionSQL(sessID, evoDDL)
									var err2 error
									if coord2 != nil {
										_, err2 = coord2.ExecuteSessionSQL(sessID2, evoDDL)
										if (err1 != nil) != (err2 != nil) {
											disc = &oracle.Discrepancy{
												Type:       oracle.DiscrepancyDualEngine,
												Table:      table,
												TableDDL:   strings.Join(allDDLs, "\n"),
												InsertDMLs: allDMLs,
												Query:      evoDDL,
												Engine1:    engine1Name,
												Engine2:    engine2Name,
												Expected:   "Schema evolution error parity",
												Actual:     fmt.Sprintf("[%s] err=%v vs [%s] err=%v", engine1Name, err1, engine2Name, err2),
												Details:    "Schema evolution (ALTER TABLE) error divergence between engines",
											}
										}
									}
									if err1 == nil && (coord2 == nil || err2 == nil) {
										table = updatedTable
										allDMLs = append(allDMLs, evoDDL)
										if coord2 != nil && disc == nil {
											qC := fmt.Sprintf("SELECT COUNT(*) AS total FROM %s;", table.Name)
											res1, _ := coord.ExecuteSessionSQL(sessID, qC)
											res2, _ := coord2.ExecuteSessionSQL(sessID2, qC)
											c1, _ := oracle.ExtractCount(res1)
											c2, _ := oracle.ExtractCount(res2)
											if c1 != c2 {
												disc = &oracle.Discrepancy{
													Type:       oracle.DiscrepancyDualEngine,
													Table:      table,
													TableDDL:   strings.Join(allDDLs, "\n"),
													InsertDMLs: allDMLs,
													Query:      evoDDL + " -> " + qC,
													Engine1:    engine1Name,
													Engine2:    engine2Name,
													Expected:   fmt.Sprintf("[%s] %d rows", engine1Name, c1),
													Actual:     fmt.Sprintf("[%s] %d rows", engine2Name, c2),
													Details:    "Schema evolution row count divergence after ALTER TABLE!",
												}
											}
										}
									}
								}
							}

						case 1:
							// Dimension 2: Nested Savepoint Partial Rollback Duality
							spSQL := grammar.GenerateSavepointDMLSequence(rng, table)
							_, err1 := coord.ExecuteSessionSQL(sessID, spSQL)
							var err2 error
							if coord2 != nil {
								_, err2 = coord2.ExecuteSessionSQL(sessID2, spSQL)
								if (err1 != nil) != (err2 != nil) {
									disc = &oracle.Discrepancy{
										Type:       oracle.DiscrepancyDualEngine,
										Table:      table,
										TableDDL:   strings.Join(allDDLs, "\n"),
										InsertDMLs: allDMLs,
										Query:      spSQL,
										Engine1:    engine1Name,
										Engine2:    engine2Name,
										Expected:   "Savepoint sequence error parity",
										Actual:     fmt.Sprintf("[%s] err=%v vs [%s] err=%v", engine1Name, err1, engine2Name, err2),
										Details:    "Nested savepoint execution error divergence",
									}
								}
							}
							if err1 == nil && (coord2 == nil || err2 == nil) && disc == nil {
								allDMLs = append(allDMLs, spSQL)
								if coord2 != nil {
									qC := fmt.Sprintf("SELECT COUNT(*) AS total FROM %s;", table.Name)
									res1, _ := coord.ExecuteSessionSQL(sessID, qC)
									res2, _ := coord2.ExecuteSessionSQL(sessID2, qC)
									c1, _ := oracle.ExtractCount(res1)
									c2, _ := oracle.ExtractCount(res2)
									if c1 != c2 {
										disc = &oracle.Discrepancy{
											Type:       oracle.DiscrepancyDualEngine,
											Table:      table,
											TableDDL:   strings.Join(allDDLs, "\n"),
											InsertDMLs: allDMLs,
											Query:      spSQL + " -> " + qC,
											Engine1:    engine1Name,
											Engine2:    engine2Name,
											Expected:   fmt.Sprintf("[%s] %d rows after Savepoint Rollback", engine1Name, c1),
											Actual:     fmt.Sprintf("[%s] %d rows after Savepoint Rollback", engine2Name, c2),
											Details:    "Nested savepoint partial rollback row count divergence!",
										}
									}
								}
							}

						case 2:
							// Dimension 4: Concurrent Row-Level OCC Conflict Duality
							if len(table.Columns) > 1 {
								sessID_occ := sessID + "_occ"
								_, _ = coord.GetOrCreateSession(sessID_occ)
								col := table.Columns[1]
								valA := grammar.SampleValues(col.Type, rng, false)
								valB := grammar.SampleValues(col.Type, rng, false)

								// Tx1 starts and writes id=1
								_, _ = coord.ExecuteSessionSQL(sessID, "BEGIN TRANSACTION;")
								_, _ = coord.ExecuteSessionSQL(sessID, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 1;", table.Name, col.Name, valA))

								// Tx2 concurrently attempts to write id=1
								_, _ = coord.ExecuteSessionSQL(sessID_occ, "BEGIN TRANSACTION;")
								_, _ = coord.ExecuteSessionSQL(sessID_occ, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 1;", table.Name, col.Name, valB))

								// Safely rollback both transactions to keep tables identical
								_, _ = coord.ExecuteSessionSQL(sessID, "IF @@TRANCOUNT > 0 ROLLBACK;")
								_, _ = coord.ExecuteSessionSQL(sessID_occ, "IF @@TRANCOUNT > 0 ROLLBACK;")
								coord.CloseSession(sessID_occ)

								// Same concurrency pattern on coord2 if present
								if coord2 != nil {
									sessID2_occ := sessID2 + "_occ"
									_, _ = coord2.GetOrCreateSession(sessID2_occ)
									_, _ = coord2.ExecuteSessionSQL(sessID2, "BEGIN TRANSACTION;")
									_, _ = coord2.ExecuteSessionSQL(sessID2, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 1;", table.Name, col.Name, valA))
									_, _ = coord2.ExecuteSessionSQL(sessID2_occ, "BEGIN TRANSACTION;")
									_, _ = coord2.ExecuteSessionSQL(sessID2_occ, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 1;", table.Name, col.Name, valB))
									_, _ = coord2.ExecuteSessionSQL(sessID2, "IF @@TRANCOUNT > 0 ROLLBACK;")
									_, _ = coord2.ExecuteSessionSQL(sessID2_occ, "IF @@TRANCOUNT > 0 ROLLBACK;")
									coord2.CloseSession(sessID2_occ)
								}
							}

						case 3:
							// Frontier Dimension 4: Snapshot Isolation & Non-Blocking Read Duality
							if len(table.Columns) > 1 {
								col := table.Columns[1]
								// Read current committed value of id=1
								resPre, errPre := coord.ExecuteSessionSQL(sessID, fmt.Sprintf("SELECT %s FROM %s WHERE id = 1;", col.Name, table.Name))
								if errPre == nil && len(resPre.Rows) > 0 {
									preVal := fmt.Sprintf("%v", resPre.Rows[0][col.Name])
									// Pick a new value distinct from preVal
									var valA string
									for attempt := 0; attempt < 5; attempt++ {
										valA = grammar.SampleValues(col.Type, rng, false)
										if strings.Trim(valA, "'") != preVal {
											break
										}
									}
									cleanValA := strings.Trim(valA, "'")
									if cleanValA != preVal {
										sessID_snap := sessID + "_snap_reader"
										_, _ = coord.GetOrCreateSession(sessID_snap)

										// Tx1 starts and mutates id=1 without committing
										_, _ = coord.ExecuteSessionSQL(sessID, "BEGIN TRANSACTION;")
										_, _ = coord.ExecuteSessionSQL(sessID, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 1;", table.Name, col.Name, valA))

										// Concurrent Tx2 reads id=1: under Snapshot Isolation, uncommitted mutation must NOT be visible!
										resSnap, errSnap := coord.ExecuteSessionSQL(sessID_snap, fmt.Sprintf("SELECT %s FROM %s WHERE id = 1;", col.Name, table.Name))
										if errSnap == nil && len(resSnap.Rows) > 0 {
											rawVal := fmt.Sprintf("%v", resSnap.Rows[0][col.Name])
											if rawVal == cleanValA {
												disc = &oracle.Discrepancy{
													Type:       oracle.DiscrepancyDualEngine,
													Table:      table,
													TableDDL:   strings.Join(allDDLs, "\n"),
													InsertDMLs: allDMLs,
													Query:      fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 1 (uncommitted) -> Concurrent SELECT", table.Name, col.Name, valA),
													Engine1:    engine1Name,
													Engine2:    engine2Name,
													Expected:   fmt.Sprintf("Committed snapshot preVal=%q (zero dirty reads)", preVal),
													Actual:     fmt.Sprintf("Dirty read leaked uncommitted value %q", rawVal),
													Details:    "Snapshot isolation violation: uncommitted dirty read detected in concurrent session!",
												}
											}
										}
										_, _ = coord.ExecuteSessionSQL(sessID, "IF @@TRANCOUNT > 0 ROLLBACK;")
										coord.CloseSession(sessID_snap)

										// Dual-engine parity check on coord2 if present
										if coord2 != nil && disc == nil {
											sessID2_snap := sessID2 + "_snap_reader"
											_, _ = coord2.GetOrCreateSession(sessID2_snap)
											_, _ = coord2.ExecuteSessionSQL(sessID2, "BEGIN TRANSACTION;")
											_, _ = coord2.ExecuteSessionSQL(sessID2, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 1;", table.Name, col.Name, valA))
											resSnap2, errSnap2 := coord2.ExecuteSessionSQL(sessID2_snap, fmt.Sprintf("SELECT %s FROM %s WHERE id = 1;", col.Name, table.Name))
											if errSnap2 == nil && len(resSnap2.Rows) > 0 {
												rawVal2 := fmt.Sprintf("%v", resSnap2.Rows[0][col.Name])
												if rawVal2 == cleanValA {
													disc = &oracle.Discrepancy{
														Type:       oracle.DiscrepancyDualEngine,
														Table:      table,
														TableDDL:   strings.Join(allDDLs, "\n"),
														InsertDMLs: allDMLs,
														Query:      fmt.Sprintf("[%s] UPDATE %s SET %s = %s WHERE id = 1 (uncommitted) -> Concurrent SELECT", engine2Name, table.Name, col.Name, valA),
														Engine1:    engine1Name,
														Engine2:    engine2Name,
														Expected:   fmt.Sprintf("Committed snapshot preVal=%q (zero dirty reads)", preVal),
														Actual:     fmt.Sprintf("[%s] Dirty read leaked uncommitted value %q", engine2Name, rawVal2),
														Details:    "Snapshot isolation violation on secondary engine!",
													}
												}
											}
											_, _ = coord2.ExecuteSessionSQL(sessID2, "IF @@TRANCOUNT > 0 ROLLBACK;")
											coord2.CloseSession(sessID2_snap)
										}
									}
								}
							}

						case 4:
							// Session 10 Dimension 1: Multi-Session 3-Way Deadlock / Concurrency Conflict
							if len(table.Columns) > 1 {
								col := table.Columns[1]
								sessA := sessID + "_dl_a"
								sessB := sessID + "_dl_b"
								sessC := sessID + "_dl_c"
								_, _ = coord.GetOrCreateSession(sessA)
								_, _ = coord.GetOrCreateSession(sessB)
								_, _ = coord.GetOrCreateSession(sessC)

								valA := grammar.SampleValues(col.Type, rng, false)
								valB := grammar.SampleValues(col.Type, rng, false)
								valC := grammar.SampleValues(col.Type, rng, false)

								_, _ = coord.ExecuteSessionSQL(sessA, "BEGIN TRANSACTION;")
								_, _ = coord.ExecuteSessionSQL(sessB, "BEGIN TRANSACTION;")
								_, _ = coord.ExecuteSessionSQL(sessC, "BEGIN TRANSACTION;")

								_, _ = coord.ExecuteSessionSQL(sessA, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 1;", table.Name, col.Name, valA))
								_, _ = coord.ExecuteSessionSQL(sessB, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 2;", table.Name, col.Name, valB))
								_, _ = coord.ExecuteSessionSQL(sessC, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 3;", table.Name, col.Name, valC))

								_, _ = coord.ExecuteSessionSQL(sessA, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 2;", table.Name, col.Name, valA))
								_, _ = coord.ExecuteSessionSQL(sessB, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 3;", table.Name, col.Name, valB))
								_, _ = coord.ExecuteSessionSQL(sessC, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 1;", table.Name, col.Name, valC))

								// Safely rollback all concurrent sessions to prevent cross-engine state divergence
								_, _ = coord.ExecuteSessionSQL(sessA, "IF @@TRANCOUNT > 0 ROLLBACK;")
								_, _ = coord.ExecuteSessionSQL(sessB, "IF @@TRANCOUNT > 0 ROLLBACK;")
								_, _ = coord.ExecuteSessionSQL(sessC, "IF @@TRANCOUNT > 0 ROLLBACK;")
								coord.CloseSession(sessA)
								coord.CloseSession(sessB)
								coord.CloseSession(sessC)

								if coord2 != nil {
									sess2A := sessID2 + "_dl_a"
									sess2B := sessID2 + "_dl_b"
									sess2C := sessID2 + "_dl_c"
									_, _ = coord2.GetOrCreateSession(sess2A)
									_, _ = coord2.GetOrCreateSession(sess2B)
									_, _ = coord2.GetOrCreateSession(sess2C)

									_, _ = coord2.ExecuteSessionSQL(sess2A, "BEGIN TRANSACTION;")
									_, _ = coord2.ExecuteSessionSQL(sess2B, "BEGIN TRANSACTION;")
									_, _ = coord2.ExecuteSessionSQL(sess2C, "BEGIN TRANSACTION;")

									_, _ = coord2.ExecuteSessionSQL(sess2A, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 1;", table.Name, col.Name, valA))
									_, _ = coord2.ExecuteSessionSQL(sess2B, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 2;", table.Name, col.Name, valB))
									_, _ = coord2.ExecuteSessionSQL(sess2C, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 3;", table.Name, col.Name, valC))

									_, _ = coord2.ExecuteSessionSQL(sess2A, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 2;", table.Name, col.Name, valA))
									_, _ = coord2.ExecuteSessionSQL(sess2B, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 3;", table.Name, col.Name, valB))
									_, _ = coord2.ExecuteSessionSQL(sess2C, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 1;", table.Name, col.Name, valC))

									_, _ = coord2.ExecuteSessionSQL(sess2A, "IF @@TRANCOUNT > 0 ROLLBACK;")
									_, _ = coord2.ExecuteSessionSQL(sess2B, "IF @@TRANCOUNT > 0 ROLLBACK;")
									_, _ = coord2.ExecuteSessionSQL(sess2C, "IF @@TRANCOUNT > 0 ROLLBACK;")
									coord2.CloseSession(sess2A)
									coord2.CloseSession(sess2B)
									coord2.CloseSession(sess2C)
								}
							}

						case 5:
							// Session 10 Dimension 3: Massive Bulk Splits & Tower Elevation Stress
							if !isMultiTable && len(table.Columns) > 1 {
								bulkBaseID := 10000 + rng.Intn(50000)
								for bIdx := 0; bIdx < 10; bIdx++ {
									rowID := bulkBaseID + bIdx
									var colVals []string
									colVals = append(colVals, fmt.Sprintf("%d", rowID))
									for _, c := range table.Columns[1:] {
										colVals = append(colVals, grammar.SampleValues(c.Type, rng, false))
									}
									dml := fmt.Sprintf("INSERT INTO %s VALUES (%s);", table.Name, strings.Join(colVals, ", "))
									_, err1 := coord.ExecuteSessionSQL(sessID, dml)
									var err2 error
									if coord2 != nil {
										_, err2 = coord2.ExecuteSessionSQL(sessID2, dml)
									}
									if err1 == nil && (coord2 == nil || err2 == nil) {
										allDMLs = append(allDMLs, dml)
									}
								}
							}

						case 6:
							// Session 11 Dimension 4: Optimistic Concurrency Retry Resilience Duality
							if len(table.Columns) > 1 {
								col := table.Columns[1]
								sessRetry := sessID + "_retry"
								_, _ = coord.GetOrCreateSession(sessRetry)
								valTarget := grammar.SampleValues(col.Type, rng, false)

								_, _ = coord.ExecuteSessionSQL(sessID, "BEGIN TRANSACTION;")
								_, _ = coord.ExecuteSessionSQL(sessID, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 1;", table.Name, col.Name, valTarget))

								for retry := 0; retry < 3; retry++ {
									_, _ = coord.ExecuteSessionSQL(sessRetry, "BEGIN TRANSACTION;")
									_, errUpdate := coord.ExecuteSessionSQL(sessRetry, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 1;", table.Name, col.Name, valTarget))
									if errUpdate == nil {
										_, errCommit := coord.ExecuteSessionSQL(sessRetry, "COMMIT;")
										if errCommit == nil {
											break
										}
									}
									_, _ = coord.ExecuteSessionSQL(sessRetry, "IF @@TRANCOUNT > 0 ROLLBACK;")
									if retry == 0 {
										_, _ = coord.ExecuteSessionSQL(sessID, "IF @@TRANCOUNT > 0 ROLLBACK;")
									}
								}
								_, _ = coord.ExecuteSessionSQL(sessID, "IF @@TRANCOUNT > 0 ROLLBACK;")
								_, _ = coord.ExecuteSessionSQL(sessRetry, "IF @@TRANCOUNT > 0 ROLLBACK;")
								coord.CloseSession(sessRetry)

								if coord2 != nil {
									sess2Retry := sessID2 + "_retry"
									_, _ = coord2.GetOrCreateSession(sess2Retry)
									_, _ = coord2.ExecuteSessionSQL(sessID2, "BEGIN TRANSACTION;")
									_, _ = coord2.ExecuteSessionSQL(sessID2, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 1;", table.Name, col.Name, valTarget))
									for retry := 0; retry < 3; retry++ {
										_, _ = coord2.ExecuteSessionSQL(sess2Retry, "BEGIN TRANSACTION;")
										_, errUpdate2 := coord2.ExecuteSessionSQL(sess2Retry, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 1;", table.Name, col.Name, valTarget))
										if errUpdate2 == nil {
											_, errCommit2 := coord2.ExecuteSessionSQL(sess2Retry, "COMMIT;")
											if errCommit2 == nil {
												break
											}
										}
										_, _ = coord2.ExecuteSessionSQL(sess2Retry, "IF @@TRANCOUNT > 0 ROLLBACK;")
										if retry == 0 {
											_, _ = coord2.ExecuteSessionSQL(sessID2, "IF @@TRANCOUNT > 0 ROLLBACK;")
										}
									}
									_, _ = coord2.ExecuteSessionSQL(sessID2, "IF @@TRANCOUNT > 0 ROLLBACK;")
									_, _ = coord2.ExecuteSessionSQL(sess2Retry, "IF @@TRANCOUNT > 0 ROLLBACK;")
									coord2.CloseSession(sess2Retry)
								}
							}

						case 7:
							// Session 12 Dimension 4: Snapshot Range Non-Interference (Zero-Phantom Duality)
							sessTx := sessID + "_snap_range"
							_, _ = coord.GetOrCreateSession(sessTx)
							qRange := fmt.Sprintf("SELECT COUNT(*) AS total FROM %s WHERE id BETWEEN 1 AND 100;", table.Name)
							_, _ = coord.ExecuteSessionSQL(sessTx, "BEGIN TRANSACTION;")
							resBefore, errB := coord.ExecuteSessionSQL(sessTx, qRange)
							if errB == nil {
								cntBefore, _ := oracle.ExtractCount(resBefore)
								newID := 50000 + rng.Intn(10000)
								dmlInsert := fmt.Sprintf("INSERT INTO %s (id) VALUES (%d);", table.Name, newID)
								if len(table.Columns) > 1 {
									var vals []string
									vals = append(vals, fmt.Sprintf("%d", newID))
									for _, col := range table.Columns[1:] {
										vals = append(vals, grammar.SampleValues(col.Type, rng, false))
									}
									dmlInsert = fmt.Sprintf("INSERT INTO %s VALUES (%s);", table.Name, strings.Join(vals, ", "))
								}
								_, errIns := coord.ExecuteSessionSQL(sessID, dmlInsert)
								if errIns == nil {
									if coord2 != nil {
										_, _ = coord2.ExecuteSessionSQL(sessID2, dmlInsert)
									}
									allDMLs = append(allDMLs, dmlInsert)

									resDuring, errD := coord.ExecuteSessionSQL(sessTx, qRange)
									if errD == nil {
										cntDuring, _ := oracle.ExtractCount(resDuring)
										if cntBefore != cntDuring {
											disc = &oracle.Discrepancy{
												Type:       oracle.DiscrepancyNoREC,
												Table:      table,
												TableDDL:   strings.Join(allDDLs, "\n"),
												InsertDMLs: allDMLs,
												Query:      qRange,
												Expected:   fmt.Sprintf("Snapshot count before (%d)", cntBefore),
												Actual:     fmt.Sprintf("Phantom count during (%d)", cntDuring),
												Details:    "Snapshot Isolation Range Non-Interference violation: concurrent insert leaked into snapshot transaction!",
											}
										}
									}
								}
							}
							_, _ = coord.ExecuteSessionSQL(sessTx, "IF @@TRANCOUNT > 0 ROLLBACK;")
							coord.CloseSession(sessTx)

						case 8:
							// Session 13 Dimension 5: Cascading Multi-Level Savepoints Partial Rollback
							if len(table.Columns) > 1 {
								cascadingSQL := grammar.GenerateCascadingSavepointSequence(rng, table)
								_, err1 := coord.ExecuteSessionSQL(sessID, cascadingSQL)
								var err2 error
								if coord2 != nil {
									_, err2 = coord2.ExecuteSessionSQL(sessID2, cascadingSQL)
									if (err1 != nil) != (err2 != nil) {
										disc = &oracle.Discrepancy{
											Type:       oracle.DiscrepancyDualEngine,
											Table:      table,
											TableDDL:   strings.Join(allDDLs, "\n"),
											InsertDMLs: allDMLs,
											Query:      cascadingSQL,
											Engine1:    engine1Name,
											Engine2:    engine2Name,
											Expected:   "Cascading savepoint error parity",
											Actual:     fmt.Sprintf("[%s] err=%v vs [%s] err=%v", engine1Name, err1, engine2Name, err2),
											Details:    "Cascading savepoint execution error divergence",
										}
									}
								}
								if err1 == nil && (coord2 == nil || err2 == nil) && disc == nil {
									allDMLs = append(allDMLs, cascadingSQL)
									if coord2 != nil {
										qC := fmt.Sprintf("SELECT COUNT(*) AS total FROM %s;", table.Name)
										res1, _ := coord.ExecuteSessionSQL(sessID, qC)
										res2, _ := coord2.ExecuteSessionSQL(sessID2, qC)
										c1, _ := oracle.ExtractCount(res1)
										c2, _ := oracle.ExtractCount(res2)
										if c1 != c2 {
											disc = &oracle.Discrepancy{
												Type:       oracle.DiscrepancyDualEngine,
												Table:      table,
												TableDDL:   strings.Join(allDDLs, "\n"),
												InsertDMLs: allDMLs,
												Query:      cascadingSQL + " -> " + qC,
												Engine1:    engine1Name,
												Engine2:    engine2Name,
												Expected:   fmt.Sprintf("[%s] %d rows after Cascading Savepoint", engine1Name, c1),
												Actual:     fmt.Sprintf("[%s] %d rows after Cascading Savepoint", engine2Name, c2),
												Details:    "Cascading savepoint row count divergence between engines!",
											}
										}
									}
								}
							}

						case 9:
							// Session 14 Dimension 4: Dynamic Isolation Level Transition Chaos
							if len(table.Columns) > 1 {
								col := table.Columns[1]
								valSnap := grammar.SampleValues(col.Type, rng, false)
								snapScript := fmt.Sprintf("SET TRANSACTION ISOLATION LEVEL SNAPSHOT; BEGIN TRANSACTION; UPDATE %s SET %s = %s WHERE id = 1; COMMIT; SET TRANSACTION ISOLATION LEVEL READ COMMITTED;", table.Name, col.Name, valSnap)
								_, err1 := coord.ExecuteSessionSQL(sessID, snapScript)
								var err2 error
								if coord2 != nil {
									_, err2 = coord2.ExecuteSessionSQL(sessID2, snapScript)
									if (err1 != nil) != (err2 != nil) {
										disc = &oracle.Discrepancy{
											Type:       oracle.DiscrepancyDualEngine,
											Table:      table,
											TableDDL:   strings.Join(allDDLs, "\n"),
											InsertDMLs: allDMLs,
											Query:      snapScript,
											Engine1:    engine1Name,
											Engine2:    engine2Name,
											Expected:   "Isolation level transition error parity",
											Actual:     fmt.Sprintf("[%s] err=%v vs [%s] err=%v", engine1Name, err1, engine2Name, err2),
											Details:    "Dynamic isolation level transition error divergence",
										}
									}
								}
								if err1 == nil && (coord2 == nil || err2 == nil) && disc == nil {
									allDMLs = append(allDMLs, fmt.Sprintf("UPDATE %s SET %s = %s WHERE id = 1;", table.Name, col.Name, valSnap))
								}
								_, _ = coord.ExecuteSessionSQL(sessID, "IF @@TRANCOUNT > 0 ROLLBACK;")
								_, _ = coord.ExecuteSessionSQL(sessID, "SET TRANSACTION ISOLATION LEVEL READ COMMITTED;")
								if coord2 != nil {
									_, _ = coord2.ExecuteSessionSQL(sessID2, "IF @@TRANCOUNT > 0 ROLLBACK;")
									_, _ = coord2.ExecuteSessionSQL(sessID2, "SET TRANSACTION ISOLATION LEVEL READ COMMITTED;")
								}
							}

						default:
							// Standard Mutation DML
							mutDML, isTx, isRollback := grammar.GenerateMutationDML(rng, table)
							_, err1 := coord.ExecuteSessionSQL(sessID, mutDML)
							var err2 error
							if coord2 != nil {
								_, err2 = coord2.ExecuteSessionSQL(sessID2, mutDML)
								if (err1 != nil) != (err2 != nil) {
									disc = &oracle.Discrepancy{
										Type:       oracle.DiscrepancyDualEngine,
										Table:      table,
										TableDDL:   strings.Join(allDDLs, "\n"),
										InsertDMLs: allDMLs,
										Query:      mutDML,
										Engine1:    engine1Name,
										Engine2:    engine2Name,
										Expected:   "Mutation error parity",
										Actual:     fmt.Sprintf("[%s] err=%v vs [%s] err=%v", engine1Name, err1, engine2Name, err2),
										Details:    "Transactional mutation error divergence between engines",
									}
								}
							}

							if isTx && (err1 != nil || (coord2 != nil && err2 != nil)) {
								_, _ = coord.ExecuteSessionSQL(sessID, "IF @@TRANCOUNT > 0 ROLLBACK;")
								_, _ = coord.ExecuteSessionSQL(sessID, "SET TRANSACTION ISOLATION LEVEL READ COMMITTED;")
								if coord2 != nil {
									_, _ = coord2.ExecuteSessionSQL(sessID2, "IF @@TRANCOUNT > 0 ROLLBACK;")
									_, _ = coord2.ExecuteSessionSQL(sessID2, "SET TRANSACTION ISOLATION LEVEL READ COMMITTED;")
								}
							}

							// If rollback, check that row count matches pre-existing rows (Zero-Phantom Invariant)
							if isRollback && disc == nil {
								qCheck := fmt.Sprintf("SELECT COUNT(*) AS total FROM %s;", table.Name)
								resM1, _ := coord.ExecuteSessionSQL(sessID, qCheck)
								if coord2 != nil {
									resM2, _ := coord2.ExecuteSessionSQL(sessID2, qCheck)
									cnt1, _ := oracle.ExtractCount(resM1)
									cnt2, _ := oracle.ExtractCount(resM2)
									if cnt1 != cnt2 {
										disc = &oracle.Discrepancy{
											Type:       oracle.DiscrepancyDualEngine,
											Table:      table,
											TableDDL:   strings.Join(allDDLs, "\n"),
											InsertDMLs: allDMLs,
											Query:      mutDML + " -> " + qCheck,
											Engine1:    engine1Name,
											Engine2:    engine2Name,
											Expected:   fmt.Sprintf("[%s] %d rows after ROLLBACK", engine1Name, cnt1),
											Actual:     fmt.Sprintf("[%s] %d rows after ROLLBACK", engine2Name, cnt2),
											Details:    "Zero-Phantom violation: ROLLBACK resulted in divergent row count!",
										}
									}
								}
							} else if !isRollback && err1 == nil && (coord2 == nil || err2 == nil) {
								allDMLs = append(allDMLs, mutDML)
							}
						}
					}

					if disc == nil {
						mode := strings.ToLower(cfg.OracleType)
						if mode == "all" {
							modes := []string{"norec", "tlp", "pqs", "dualengine", "algebraic"}
							if protoH != nil {
								modes = append(modes, "protocol")
							}
							mode = modes[rng.Intn(len(modes))]
						}

						// If multi-table, prefer dualengine testing or algebraic duality
						if isMultiTable && (mode == "norec" || mode == "tlp" || mode == "pqs") {
							if rng.Float64() < 0.4 {
								mode = "algebraic"
							} else {
								mode = "dualengine"
							}
						}

						switch mode {
						case "algebraic":
							if isMultiTable {
								var pair grammar.AlgebraicDualityPair
								multiChoice := rng.Intn(6)
								switch multiChoice {
								case 0:
									pair = grammar.GenerateAlgebraicDualityPair(rng, multi)
								case 1:
									pair = grammar.GenerateSetOpDualityPair(rng, multi)
								case 2:
									pair = grammar.GenerateSemiJoinDualityPair(rng, multi)
								case 3:
									pair = grammar.GenerateAntiJoinDualityPair(rng, multi)
								case 4:
									pair = grammar.GenerateFullOuterJoinDualityPair(rng, multi)
								default:
									pair = grammar.GenerateQuantifiedComparisonDualityPair(rng, multi)
								}
								queryCount.Add(2)
								disc, err = oracle.CheckAlgebraic(coord, sessID, pair, strings.Join(allDDLs, "\n"), allDMLs)
							} else if rng.Float64() < 0.65 {
								var pair grammar.AlgebraicDualityPair
								algChoice := rng.Intn(15)
								switch algChoice {
								case 0:
									pair = grammar.GenerateWindowFunctionDualityPair(rng, table)
								case 1:
									pair = grammar.GenerateSlidingWindowDualityPair(rng, table)
								case 2:
									pair = grammar.GenerateRecursiveCTEDualityPair(rng, table)
								case 3:
									pair = grammar.GenerateFibonacciCTEDualityPair(rng, table)
								case 4:
									pair = grammar.GenerateDeMorganDualityPair(rng, table)
								case 5:
									pair = grammar.GenerateNestedDerivedTopDualityPair(rng, table)
								case 6:
									pair = grammar.GenerateWindowRankDualityPair(rng, table)
								case 7:
									pair = grammar.GenerateConditionalAggDualityPair(rng, table)
								case 8:
									pair = grammar.GenerateCompositeSortDualityPair(rng, table)
								case 9:
									pair = grammar.GenerateCoalesceNullifDualityPair(rng, table)
								case 10:
									pair = grammar.GenerateWindowOffsetDualityPair(rng, table)
								case 11:
									pair = grammar.GenerateWindowFirstLastDualityPair(rng, table)
								case 12:
									pair = grammar.GenerateMultiCTEDualityPair(rng, table)
								case 13:
									pair = grammar.GenerateLogical3TierDualityPair(rng, table)
								default:
									pair = grammar.GenerateAggregationDualityPair(rng, table)
								}
								queryCount.Add(2)
								disc, err = oracle.CheckAlgebraic(coord, sessID, pair, strings.Join(allDDLs, "\n"), allDMLs)
							} else {
								pair := grammar.GenerateNoRECPair(rng, table, cfg.MaxDepth)
								queryCount.Add(2)
								disc, err = oracle.CheckNoREC(coord, sessID, pair, strings.Join(allDDLs, "\n"), allDMLs)
							}
						case "dualengine":
							q := generateSelectForParity(rng, cfg, isMultiTable, multi, table)
							queryCount.Add(2)
							if coord2 != nil {
								disc, err = oracle.CheckDualEngine(coord, sessID, engine1Name, coord2, sessID2, engine2Name, q, strings.Join(allDDLs, "\n"), allDMLs, eng2IndexDDL, eng1IndexDDL)
							}
						case "protocol":
							if protoH != nil {
								q := generateSelectForParity(rng, cfg, isMultiTable, multi, table)
								queryCount.Add(3)
								disc, err = oracle.CheckProtocolParity(coord, sessID, protoH, q, strings.Join(allDDLs, "\n"), allDMLs)
							}
						case "tlp":
							pair := grammar.GenerateTLPPair(rng, table, cfg.MaxDepth)
							queryCount.Add(4)
							disc, err = oracle.CheckTLP(coord, sessID, pair, strings.Join(allDDLs, "\n"), allDMLs)
						case "pqs":
							pkName := table.PKColumn().Name
							resIDs, errIDs := coord.ExecuteSessionSQL(sessID, fmt.Sprintf("SELECT %s FROM %s;", pkName, table.Name))
							if errIDs == nil && len(resIDs.Rows) > 0 {
								pickedRow := resIDs.Rows[rng.Intn(len(resIDs.Rows))]
								var pivotID int64
								for _, v := range pickedRow {
									switch val := v.(type) {
									case int64:
										pivotID = val
									case int:
										pivotID = int64(val)
									case int32:
										pivotID = int64(val)
									default:
										_, _ = fmt.Sscanf(fmt.Sprintf("%v", v), "%d", &pivotID)
									}
									if pivotID != 0 {
										break
									}
								}
								if pivotID != 0 {
									pair := grammar.GeneratePQSPair(rng, table, pivotID)
									queryCount.Add(1)
									disc, err = oracle.CheckPQS(coord, sessID, pair, strings.Join(allDDLs, "\n"), allDMLs)
								}
							}
						case "norec":
							fallthrough
						default:
							pair := grammar.GenerateNoRECPair(rng, table, cfg.MaxDepth)
							queryCount.Add(2)
							disc, err = oracle.CheckNoREC(coord, sessID, pair, strings.Join(allDDLs, "\n"), allDMLs)
						}
					}

					// Dimension 5: Crash & Reopen Duality (WiredTiger Runtime Engine Reopen)
					if disc == nil && coord2 != nil && engine2Name == "WiredTiger" && wtEng != nil && wtDir != "" && rng.Float64() < 0.05 {
						_ = coord2.Close()
						coord2 = nil
						_ = wtEng.Close()
						wtEng = wiredtiger.New()
						if errOpen := wtEng.Open(wtDir); errOpen == nil {
							cat2 = catalog.New(wtEng)
							coord2 = engine.NewCoordinator(cat2, wtEng, engine.Config{SlowThreshold: 500 * time.Millisecond})
							_, _ = coord2.GetOrCreateSession(sessID2)
							qV := fmt.Sprintf("SELECT COUNT(*) AS total FROM %s;", table.Name)
							r1, _ := coord.ExecuteSessionSQL(sessID, qV)
							r2, _ := coord2.ExecuteSessionSQL(sessID2, qV)
							c1, _ := oracle.ExtractCount(r1)
							c2, _ := oracle.ExtractCount(r2)
							if c1 != c2 {
								disc = &oracle.Discrepancy{
									Type:       oracle.DiscrepancyDualEngine,
									Table:      table,
									TableDDL:   strings.Join(allDDLs, "\n"),
									InsertDMLs: allDMLs,
									Query:      "Crash & Reopen Parity -> " + qV,
									Engine1:    engine1Name,
									Engine2:    engine2Name,
									Expected:   fmt.Sprintf("[%s] %d rows", engine1Name, c1),
									Actual:     fmt.Sprintf("[%s] %d rows after WiredTiger Reopen", engine2Name, c2),
									Details:    "Durable crash recovery mismatch between memory state and re-opened WiredTiger B-Tree",
								}
							}
						}
					}

					if err == nil && disc != nil {
						// Discrepancy Found!
						minDisc := minimizer.Minimize(coord, sessID, disc)

						discMu.Lock()
						defectNum := len(res.Discrepancies) + 1
						res.Discrepancies = append(res.Discrepancies, minDisc)

						if cfg.OutputDir != "" {
							testName := fmt.Sprintf("TestSpecDefect_%s_%d", minDisc.Type, defectNum)
							defectID := fmt.Sprintf("DEFECT-ENGINE-%s-%d", minDisc.Type, defectNum)
							content := minimizer.GenerateTDDTestFile("spec_defects", testName, defectID, minDisc)
							filePath := filepath.Join(cfg.OutputDir, fmt.Sprintf("spec_defect_%s_%d_test.go", minDisc.Type, defectNum))
							_ = os.WriteFile(filePath, []byte(content), 0644)
							res.TDDTestFiles = append(res.TDDTestFiles, filePath)
						}
						reachedLimit := cfg.MaxDiscrepancies > 0 && defectNum >= cfg.MaxDiscrepancies
						discMu.Unlock()

						if cfg.Verbose {
							fmt.Printf("[DISCOVERY] Worker %d found discrepancy #%d (%s): %s\n", wid, defectNum, disc.Type, disc.Details)
						}
						if reachedLimit {
							cancel()
						}
					}
				}

				// Cleanup Transactions & Tables
				_, _ = coord.ExecuteSessionSQL(sessID, "IF @@TRANCOUNT > 0 ROLLBACK;")
				if coord2 != nil {
					_, _ = coord2.ExecuteSessionSQL(sessID2, "IF @@TRANCOUNT > 0 ROLLBACK;")
				}
				for _, tName := range tblNamesToDrop {
					_, _ = coord.ExecuteSessionSQL(sessID, fmt.Sprintf("DROP TABLE IF EXISTS %s;", tName))
					if coord2 != nil {
						_, _ = coord2.ExecuteSessionSQL(sessID2, fmt.Sprintf("DROP TABLE IF EXISTS %s;", tName))
					}
				}
			}
		}(workerID)
	}

	wg.Wait()
	res.ElapsedDuration = time.Since(start)
	res.TotalQueries = queryCount.Load()
	res.TotalTables = tableCount.Load()

	return res, nil
}

func generateSelectForParity(rng *rand.Rand, cfg Config, isMultiTable bool, multi grammar.MultiTableSchema, table grammar.TableSchema) grammar.SelectQuery {
	if isMultiTable {
		if rng.Float64() < 0.6 {
			return grammar.GenerateJoinQuery(rng, multi, cfg.MaxDepth)
		}
		return grammar.GenerateSubquery(rng, multi)
	}
	if cfg.Hardcore && rng.Float64() < 0.35 {
		return grammar.GenerateAggregateQuery(rng, table)
	}
	return grammar.GenerateSelectQuery(rng, table, cfg.MaxDepth)
}
