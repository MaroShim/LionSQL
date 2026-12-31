package main

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"lionsql/pkg/speckit/grammar"

	_ "github.com/microsoft/go-mssqldb"
)

func execMSConn(ctx context.Context, conn *sql.Conn, q string, sortRows bool) queryRes {
	return execMSConnArgs(ctx, conn, q, sortRows)
}

func execMSConnArgs(ctx context.Context, conn *sql.Conn, q string, sortRows bool, args ...any) queryRes {
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rows, err := conn.QueryContext(qCtx, q, args...)
	if err != nil {
		return queryRes{err: err.Error()}
	}
	defer rows.Close()

	var out []string
	for {
		cols, err := rows.Columns()
		if err != nil {
			return queryRes{err: err.Error()}
		}
		if len(cols) > 0 {
			for rows.Next() {
				vals := make([]any, len(cols))
				ptrs := make([]any, len(cols))
				for i := range vals {
					ptrs[i] = &vals[i]
				}
				if err := rows.Scan(ptrs...); err != nil {
					return queryRes{err: err.Error()}
				}
				parts := make([]string, len(cols))
				for i, v := range vals {
					parts[i] = normMSVal(v)
				}
				out = append(out, strings.Join(parts, "|"))
			}
		}
		if !rows.NextResultSet() {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return queryRes{err: err.Error()}
	}
	if sortRows {
		sort.Strings(out)
	}
	return queryRes{rows: out}
}

func execMSNonQuery(ctx context.Context, conn *sql.Conn, q string) string {
	_, err := conn.ExecContext(ctx, q)
	if err != nil {
		return err.Error()
	}
	return ""
}

func normDecimalStr(s string) (string, bool) {
	dot := strings.IndexByte(s, '.')
	if dot == -1 {
		return s, false
	}
	if _, err := strconv.ParseFloat(s, 64); err != nil {
		return s, false
	}
	intPart := s[:dot]
	fracPart := strings.TrimRight(s[dot+1:], "0")
	if fracPart == "" {
		if intPart == "-0" {
			return "0", true
		}
		return intPart, true
	}
	return intPart + "." + fracPart, true
}

func normMSVal(v any) string {
	if strictTypes.Load() {
		return normMSValStrict(v)
	}
	return normMSValBase(v)
}

func normMSValBase(v any) string {
	if v == nil {
		return sqlNullSentinel
	}
	switch x := v.(type) {
	case int16:
		return strconv.FormatInt(int64(x), 10)
	case int32:
		return strconv.FormatInt(int64(x), 10)
	case int64:
		return strconv.FormatInt(x, 10)
	case int:
		return strconv.Itoa(x)
	case float32:
		return normFloat(float64(x))
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return fmt.Sprintf("%v", x)
		}
		return normFloat(x)
	case bool:
		if x {
			return "1"
		}
		return "0"
	case string:
		if ns, ok := normDecimalStr(x); ok {
			return ns
		}
		return x
	case []byte:
		// go-mssqldb returns DECIMAL/NUMERIC values as ASCII numeric []byte.
		if len(x) > 0 {
			s := string(x)
			if ns, ok := normDecimalStr(s); ok {
				return ns
			}
			if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				return s
			}
		}
		return fmt.Sprintf("0x%x", x)
	case time.Time:
		if x.Hour() == 0 && x.Minute() == 0 && x.Second() == 0 && x.Nanosecond() == 0 {
			return x.Format("2006-01-02")
		}
		return x.UTC().Format("2006-01-02 15:04:05")
	default:
		return fmt.Sprintf("%v", x)
	}
}

func sampleMSVal(t grammar.SQLType, rng *rand.Rand, nullable bool) string {
	v := grammar.SampleValues(t, rng, nullable)
	if strings.HasPrefix(v, "'") {
		return "N" + v
	}
	return v
}

func setupMSSQLMultiTable(ctx context.Context, conn *sql.Conn, rng *rand.Rand, wid int) (grammar.MultiTableSchema, error) {
	multi := grammar.GenerateMultiTableSchema(rng, fmt.Sprintf("sp_ms_%d", wid), 6)
	for _, tbl := range []grammar.TableSchema{multi.Primary, multi.Secondary} {
		if err := initMSSQLTable(ctx, conn, rng, tbl, 25); err != nil {
			return multi, err
		}
		rngIdx := rand.New(rand.NewSource(int64(wid)*4099 + int64(len(tbl.Name))))
		for _, idxDDL := range buildDQLIndexDDLs(rngIdx, tbl) {
			if msg := execMSNonQuery(ctx, conn, idxDDL); msg != "" {
				return multi, fmt.Errorf("create index %s: %s", idxDDL, msg)
			}
		}
	}
	return multi, nil
}

func setupMSSQLSingleTable(ctx context.Context, conn *sql.Conn, rng *rand.Rand, name string) (grammar.TableSchema, error) {
	tbl := grammar.GenerateTableSchema(rng, name, 5)
	if err := initMSSQLTable(ctx, conn, rng, tbl, 10); err != nil {
		return tbl, err
	}
	return tbl, nil
}

func initMSSQLTable(ctx context.Context, conn *sql.Conn, rng *rand.Rand, tbl grammar.TableSchema, rowCount int) error {
	_ = execMSNonQuery(ctx, conn, fmt.Sprintf("DROP TABLE IF EXISTS %s", tbl.Name))
	ddl := strings.ReplaceAll(tbl.GenerateCreateTableDDL(), "VARCHAR(", "NVARCHAR(")
	if msg := execMSNonQuery(ctx, conn, ddl); msg != "" {
		return fmt.Errorf("create %s: %s", tbl.Name, msg)
	}
	for id := 1; id <= rowCount; id++ {
		var vals []string
		for _, c := range tbl.Columns {
			if c.IsPK {
				vals = append(vals, strconv.Itoa(id))
			} else if c.Name == "t1_id" {
				if c.Nullable && rng.Float64() < 0.2 {
					vals = append(vals, "NULL")
				} else {
					vals = append(vals, strconv.Itoa(rng.Intn(rowCount)+1))
				}
			} else {
				vals = append(vals, sampleMSVal(c.Type, rng, c.Nullable))
			}
		}
		ins := fmt.Sprintf("INSERT INTO %s VALUES (%s)", tbl.Name, strings.Join(vals, ", "))
		if msg := execMSNonQuery(ctx, conn, ins); msg != "" {
			return fmt.Errorf("insert %s: %s", ins, msg)
		}
	}
	return nil
}

func prefixMSSQLUnicodeLiterals(q string) string {
	var out strings.Builder
	out.Grow(len(q) + 16)
	i := 0
	for i < len(q) {
		if q[i] == '\'' {
			start := i
			i++
			hasNonASCII := false
			for i < len(q) {
				if q[i] >= 0x80 {
					hasNonASCII = true
				}
				if q[i] == '\'' {
					if i+1 < len(q) && q[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			if hasNonASCII && (start == 0 || (q[start-1] != 'N' && q[start-1] != 'n')) {
				out.WriteByte('N')
			}
			out.WriteString(q[start:i])
			continue
		}
		out.WriteByte(q[i])
		i++
	}
	return out.String()
}

func genMSSQLQuery(rng *rand.Rand, multi grammar.MultiTableSchema) (kind, q string, sortRows bool) {
	kind, q, sortRows = genMSSQLQueryRaw(rng, multi)
	return kind, prefixMSSQLUnicodeLiterals(q), sortRows
}

func genMSSQLQueryRaw(rng *rand.Rand, multi grammar.MultiTableSchema) (kind, q string, sortRows bool) {
	tbl := multi.Primary
	if rng.Intn(2) == 1 {
		tbl = multi.Secondary
	}
	switch rng.Intn(23) {
	case 0:
		sq := grammar.GenerateSelectQuery(rng, tbl, 3)
		return "SelectQuery", sq.SQL, false
	case 1:
		sq := grammar.GenerateJoinQuery(rng, multi, 2)
		return "JoinQuery", sq.SQL, !strings.Contains(strings.ToUpper(sq.SQL), "ORDER BY")
	case 2:
		sq := grammar.GenerateAggregateQuery(rng, tbl)
		return "AggregateQuery", sq.SQL, !strings.Contains(strings.ToUpper(sq.SQL), "ORDER BY")
	case 3:
		sq := grammar.GenerateSubquery(rng, multi)
		return "Subquery", sq.SQL, !strings.Contains(strings.ToUpper(sq.SQL), "ORDER BY")
	case 4:
		p := grammar.GenerateNoRECPair(rng, tbl, 3)
		if rng.Intn(2) == 0 {
			return "NoREC_Opt", p.OptimizedSQL, false
		}
		return "NoREC_Unopt", p.UnoptimizedSQL, false
	case 5:
		p := grammar.GenerateTLPPair(rng, tbl, 3)
		switch rng.Intn(3) {
		case 0:
			return "TLP_True", p.TrueSQL, false
		case 1:
			return "TLP_False", p.FalseSQL, false
		default:
			return "TLP_Null", p.NullSQL, false
		}
	case 6:
		p := grammar.GenerateDeMorganDualityPair(rng, tbl)
		return "DeMorgan", p.QueryA, true
	case 7:
		p := grammar.GenerateCoalesceNullifDualityPair(rng, tbl)
		return "CoalesceNullif", p.QueryA, true
	case 8:
		p := grammar.GenerateSetOpDualityPair(rng, multi)
		return "SetOp", p.QueryA, true
	case 9:
		p := grammar.GenerateSemiJoinDualityPair(rng, multi)
		return "SemiJoin", p.QueryA, true
	case 10:
		p := grammar.GenerateAntiJoinDualityPair(rng, multi)
		return "AntiJoin", p.QueryA, true
	case 11:
		p := grammar.GenerateFullOuterJoinDualityPair(rng, multi)
		return "FullOuterJoin", p.QueryA, true
	case 12:
		p := grammar.GenerateWindowFunctionDualityPair(rng, tbl)
		return "WindowFunc", p.QueryA, true
	case 13:
		p := grammar.GenerateWindowRankDualityPair(rng, tbl)
		return "WindowRank", p.QueryA, true
	case 14:
		p := grammar.GenerateWindowOffsetDualityPair(rng, tbl)
		return "WindowOffset", p.QueryA, true
	case 15:
		p := grammar.GenerateMultiCTEDualityPair(rng, tbl)
		return "MultiCTE", p.QueryA, true
	case 16:
		p := grammar.GenerateRecursiveCTEDualityPair(rng, tbl)
		return "RecursiveCTE", p.QueryA, true
	case 17:
		p := grammar.GenerateSlidingWindowDualityPair(rng, tbl)
		return "SlidingWindow", p.QueryA, false
	case 18:
		p := grammar.GenerateWindowFirstLastDualityPair(rng, tbl)
		return "WindowFirstLast", p.QueryA, false
	case 19:
		p := grammar.GenerateQuantifiedComparisonDualityPair(rng, multi)
		return "QuantifiedCmp", p.QueryA, false
	case 20:
		p := grammar.GenerateCompositeSortDualityPair(rng, tbl)
		return "CompositeSort", p.QueryA, false
	case 21:
		p := grammar.GenerateConditionalAggDualityPair(rng, tbl)
		return "ConditionalAgg", p.QueryA, true
	default:
		p := grammar.GenerateNestedDerivedTopDualityPair(rng, tbl)
		return "NestedDerivedTop", p.QueryA, false
	}
}

func runMSSQL(ctx context.Context, cfg gateConfig) (*diffStats, error) {
	msDB, err := sql.Open("sqlserver", cfg.msDSN)
	if err != nil {
		return nil, fmt.Errorf("mssql open: %w", err)
	}
	defer msDB.Close()
	msDB.SetMaxOpenConns(16)

	lionDB, err := sql.Open("sqlserver", cfg.lionMSDSN)
	if err != nil {
		return nil, fmt.Errorf("lionsql tds open: %w", err)
	}
	defer lionDB.Close()
	lionDB.SetMaxOpenConns(16)

	var pingErr error
	pingDeadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(pingDeadline) {
		pingCtx, cancelPing := context.WithTimeout(ctx, 5*time.Second)
		pingErr = msDB.PingContext(pingCtx)
		cancelPing()
		if pingErr == nil {
			break
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("mssql ping: %w", ctx.Err())
		case <-time.After(1 * time.Second):
		}
	}
	if pingErr != nil {
		return nil, fmt.Errorf("mssql ping: %w", pingErr)
	}
	lionPingCtx, cancelLionPing := context.WithTimeout(ctx, 5*time.Second)
	defer cancelLionPing()
	if err := lionDB.PingContext(lionPingCtx); err != nil {
		return nil, fmt.Errorf("lionsql tds ping: %w", err)
	}

	start := time.Now()
	deadline := start.Add(cfg.dur)
	stats := newDiffStats()
	doneCh := startProgressReporter("MSSQL-SpecKit", start, stats)

	var firstErr error
	var errOnce sync.Once
	var wg sync.WaitGroup
	for w := 0; w < cfg.workers; w++ {
		wg.Add(1)
		go func(wid int) {
			defer wg.Done()
			msConn, err := msDB.Conn(ctx)
			if err != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("mssql conn: %w", err) })
				return
			}
			defer func() { _ = msConn.Close() }()
			lionConn, err := lionDB.Conn(ctx)
			if err != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("lionsql tds conn: %w", err) })
				return
			}
			defer func() { _ = lionConn.Close() }()

			rngSetup := rand.New(rand.NewSource(cfg.seed + int64(wid)*1009))
			multi, err := setupMSSQLMultiTable(ctx, msConn, rngSetup, wid)
			if err != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("mssql setup: %w", err) })
				return
			}
			rngMirror := rand.New(rand.NewSource(cfg.seed + int64(wid)*1009))
			if _, err := setupMSSQLMultiTable(ctx, lionConn, rngMirror, wid); err != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("lionsql setup: %w", err) })
				return
			}

			mutName := fmt.Sprintf("sp_ms_%d_mut", wid)
			rngMutMS := rand.New(rand.NewSource(cfg.seed + int64(wid)*3001))
			mutTbl, err := setupMSSQLSingleTable(ctx, msConn, rngMutMS, mutName)
			if err != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("mssql mut setup: %w", err) })
				return
			}
			rngMutLion := rand.New(rand.NewSource(cfg.seed + int64(wid)*3001))
			if _, err := setupMSSQLSingleTable(ctx, lionConn, rngMutLion, mutName); err != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("lionsql mut setup: %w", err) })
				return
			}

			rng := rand.New(rand.NewSource(cfg.seed + int64(wid)*7919))
			var nextMutID int64 = 100
			for iter := 0; time.Now().Before(deadline); iter++ {
				if iter > 0 && iter%50 == 0 {
					scen := genDDLSchemaEvolutionScenario(wid, false)
					ok := true
					for _, stmt := range scen.Stmts {
						msErr := execMSNonQuery(ctx, msConn, stmt)
						lionErr := execMSNonQuery(ctx, lionConn, stmt)
						if !recordDDLStepResult(stats, scen.Kind, stmt, msErr, lionErr) {
							ok = false
							break
						}
					}
					if ok && scen.ReturnSQL != "" {
						msRet := execMSConn(ctx, msConn, scen.ReturnSQL, false)
						lionRet := execMSConn(ctx, lionConn, scen.ReturnSQL, false)
						stats.record(scen.Kind+"_NonLeadingIdx", scen.ReturnSQL, msRet, lionRet)
					}
					if ok {
						for _, chk := range scen.ExtraChecks {
							msChk := execMSConn(ctx, msConn, chk.SQL, false)
							lionChk := execMSConn(ctx, lionConn, chk.SQL, false)
							stats.record(scen.Kind+"_"+chk.Name, chk.SQL, msChk, lionChk)
						}
					}
					msSnap := execMSConn(ctx, msConn, scen.SnapSQL, false)
					lionSnap := execMSConn(ctx, lionConn, scen.SnapSQL, false)
					stats.record(scen.Kind, strings.Join(scen.Stmts, " "), msSnap, lionSnap)
					if ok {
						txScen := genDDLTransactionalRollbackScenario(wid, false)
						for _, stmt := range txScen.Stmts {
							msErr := execMSNonQuery(ctx, msConn, stmt)
							lionErr := execMSNonQuery(ctx, lionConn, stmt)
							if !recordDDLStepResult(stats, txScen.Kind, stmt, msErr, lionErr) {
								_ = execMSNonQuery(ctx, msConn, "IF @@TRANCOUNT > 0 ROLLBACK TRANSACTION;")
								_ = execMSNonQuery(ctx, lionConn, "IF @@TRANCOUNT > 0 ROLLBACK TRANSACTION;")
								break
							}
						}
						msTxSnap := execMSConn(ctx, msConn, txScen.SnapSQL, false)
						lionTxSnap := execMSConn(ctx, lionConn, txScen.SnapSQL, false)
						stats.record(txScen.Kind, strings.Join(txScen.Stmts, " "), msTxSnap, lionTxSnap)
					}
					continue
				}
				if iter > 0 && iter%60 == 0 {
					scen := genRandomizedDDLScenario(rng, wid, false)
					ok := true
					for _, stmt := range scen.Stmts {
						msErr := execMSNonQuery(ctx, msConn, stmt)
						lionErr := execMSNonQuery(ctx, lionConn, stmt)
						if !recordDDLStepResult(stats, scen.Kind, stmt, msErr, lionErr) {
							ok = false
							break
						}
					}
					if ok && scen.SnapSQL != "" {
						msSnap := execMSConn(ctx, msConn, scen.SnapSQL, false)
						lionSnap := execMSConn(ctx, lionConn, scen.SnapSQL, false)
						stats.record(scen.Kind, scen.SnapSQL, msSnap, lionSnap)
					}
					continue
				}
				if iter > 0 && iter%80 == 0 {
					scen := genProgrammabilityScenario(rng, wid, false)
					ok := true
					for _, stmt := range scen.Stmts {
						msErr := execMSNonQuery(ctx, msConn, stmt)
						lionErr := execMSNonQuery(ctx, lionConn, stmt)
						if !recordDDLStepResult(stats, scen.Kind, stmt, msErr, lionErr) {
							ok = false
							break
						}
					}
					if ok && scen.SnapSQL != "" {
						msSnap := execMSConn(ctx, msConn, scen.SnapSQL, false)
						lionSnap := execMSConn(ctx, lionConn, scen.SnapSQL, false)
						stats.record(scen.Kind, scen.SnapSQL, msSnap, lionSnap)
					}
					continue
				}
				if iter > 0 && iter%90 == 0 {
					scen := genNamespaceScenario(wid, false)
					ok := true
					for _, stmt := range scen.Stmts {
						msErr := execMSNonQuery(ctx, msConn, stmt)
						lionErr := execMSNonQuery(ctx, lionConn, stmt)
						if !recordDDLStepResult(stats, scen.Kind, stmt, msErr, lionErr) {
							ok = false
							break
						}
					}
					if ok && scen.SnapSQL != "" {
						msSnap := execMSConn(ctx, msConn, scen.SnapSQL, false)
						lionSnap := execMSConn(ctx, lionConn, scen.SnapSQL, false)
						stats.record(scen.Kind, scen.SnapSQL, msSnap, lionSnap)
					}
					continue
				}
				if iter > 0 && iter%20 == 0 {
					scen := genDMLScenario(rng, mutTbl, &nextMutID, false, sampleMSVal)
					for _, stmt := range scen.Stmts {
						msErr := execMSNonQuery(ctx, msConn, stmt)
						lionErr := execMSNonQuery(ctx, lionConn, stmt)
						if !recordDDLStepResult(stats, scen.Kind, stmt, msErr, lionErr) {
							_ = execMSNonQuery(ctx, msConn, "IF @@TRANCOUNT > 0 ROLLBACK TRANSACTION;")
							_ = execMSNonQuery(ctx, lionConn, "IF @@TRANCOUNT > 0 ROLLBACK TRANSACTION;")
							break
						}
					}
					if scen.ReturnSQL != "" {
						msRet := execMSConn(ctx, msConn, scen.ReturnSQL, false)
						lionRet := execMSConn(ctx, lionConn, scen.ReturnSQL, false)
						stats.record(scen.Kind, scen.ReturnSQL, msRet, lionRet)
					}
					msSnap := execMSConn(ctx, msConn, scen.SnapSQL, false)
					lionSnap := execMSConn(ctx, lionConn, scen.SnapSQL, false)
					stats.record(scen.Kind+"_Snap", strings.Join(append(scen.Stmts, scen.ReturnSQL), " "), msSnap, lionSnap)
					continue
				}
				if iter > 0 && iter%10 == 0 {
					kind, q, args, sortRows := genParamQueryScenario(rng, multi.Primary, false)
					msRes := execMSConnArgs(ctx, msConn, q, sortRows, args...)
					lionRes := execMSConnArgs(ctx, lionConn, q, sortRows, args...)
					stats.record(kind, fmt.Sprintf("%s %v", q, args), msRes, lionRes)
					continue
				}
				if iter > 0 && iter%15 == 0 {
					ps := genParamScenario(rng, false)
					msR := execMSParams(ctx, msConn, ps.SQL, ps.Args)
					lionR := execMSParams(ctx, lionConn, ps.SQL, ps.Args)
					stats.record(ps.Kind, ps.SQL, msR, lionR)
					continue
				}
				var kind, q string
				var sortRows bool
				if iter%5 == 0 {
					kind, q, sortRows = genMSSQLDialectBucket(rng, multi)
				} else {
					kind, q, sortRows = genMSSQLQuery(rng, multi)
				}
				msR := execMSConn(ctx, msConn, q, sortRows)
				lionR := execMSConn(ctx, lionConn, q, sortRows)
				stats.recordWithOptions(kind, q, msR, lionR, kind == "AggregateQuery")
			}
		}(w)
	}
	wg.Wait()
	close(doneCh)

	if firstErr != nil {
		return nil, firstErr
	}
	stats.report("SQL Server (:11434) vs LionSQL TDS (:11433)", time.Since(start), cfg.seed)
	return stats, nil
}
