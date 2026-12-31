package main

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"lionsql/pkg/speckit/grammar"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

func execPGConn(ctx context.Context, conn *pgxpool.Conn, sql string, sortRows bool) queryRes {
	return execPGConnArgs(ctx, conn, sql, sortRows)
}

func execPGConnArgs(ctx context.Context, conn *pgxpool.Conn, sql string, sortRows bool, args ...any) queryRes {
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rows, err := conn.Query(qCtx, sql, args...)
	if err != nil {
		return queryRes{err: err.Error()}
	}
	defer rows.Close()

	descs := rows.FieldDescriptions()
	var out []string
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return queryRes{err: err.Error()}
		}
		parts := make([]string, len(descs))
		for i, v := range vals {
			parts[i] = normPGVal(v)
		}
		out = append(out, strings.Join(parts, "|"))
	}
	if err := rows.Err(); err != nil {
		return queryRes{err: err.Error()}
	}
	if sortRows {
		sort.Strings(out)
	}
	return queryRes{rows: out}
}

func execPGNonQuery(ctx context.Context, conn *pgxpool.Conn, sql string) string {
	_, err := conn.Exec(ctx, sql)
	if err != nil {
		return err.Error()
	}
	return ""
}

func normPGVal(v any) string {
	if strictTypes.Load() {
		return normPGValStrict(v)
	}
	return normPGValBase(v)
}

func normPGValBase(v any) string {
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
	case pgtype.Numeric:
		if !x.Valid {
			return sqlNullSentinel
		}
		f8, err := x.Float64Value()
		if err == nil && f8.Valid {
			return normFloat(f8.Float64)
		}
		return fmt.Sprintf("%v", x)
	case bool:
		if x {
			return "true"
		}
		return "false"
	case string:
		return x
	case []byte:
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

var pgCompatTypes = []grammar.SQLType{
	grammar.TypeInt,
	grammar.TypeBigInt,
	grammar.TypeSmallInt,
	grammar.TypeFloat,
	grammar.TypeDecimal,
	grammar.TypeVarChar,
	grammar.SQLType("BOOLEAN"),
	grammar.SQLType("TIMESTAMP"),
}

func makePGTableSchema(rng *rand.Rand, name string, numCols int) grammar.TableSchema {
	ts := grammar.TableSchema{
		Name: name,
		Columns: []grammar.ColumnDef{
			{Name: "id", Type: grammar.TypeInt, IsPK: true, Nullable: false},
		},
	}
	for i := 1; i < numCols; i++ {
		t := pgCompatTypes[rng.Intn(len(pgCompatTypes))]
		ts.Columns = append(ts.Columns, grammar.ColumnDef{
			Name:     fmt.Sprintf("c%d", i),
			Type:     t,
			Nullable: rng.Float64() < 0.5,
		})
	}
	return ts
}

func samplePGVal(t grammar.SQLType, rng *rand.Rand, nullable bool) string {
	switch string(t) {
	case "BOOLEAN":
		if nullable && rng.Float64() < 0.3 {
			return "NULL"
		}
		if rng.Intn(2) == 0 {
			return "false"
		}
		return "true"
	case "TIMESTAMP":
		if nullable && rng.Float64() < 0.3 {
			return "NULL"
		}
		return grammar.SampleValues(grammar.TypeDateTime, rng, false)
	default:
		return grammar.SampleValues(t, rng, nullable)
	}
}

func generatePGCreateTableDDL(tbl grammar.TableSchema, collateC bool) string {
	if !collateC {
		return tbl.GenerateCreateTableDDL()
	}
	var cols []string
	for _, c := range tbl.Columns {
		s := fmt.Sprintf("%s %s", c.Name, c.Type)
		upperType := strings.ToUpper(string(c.Type))
		if strings.HasPrefix(upperType, "VARCHAR") || strings.HasPrefix(upperType, "CHAR") || upperType == "TEXT" {
			s += ` COLLATE "C"`
		}
		if c.IsPK {
			s += " PRIMARY KEY"
		} else if !c.Nullable {
			s += " NOT NULL"
		}
		cols = append(cols, s)
	}
	return fmt.Sprintf("CREATE TABLE %s (%s);", tbl.Name, strings.Join(cols, ", "))
}

func setupPGMultiTable(ctx context.Context, conn *pgxpool.Conn, rng *rand.Rand, wid int, collateC bool) (grammar.MultiTableSchema, error) {
	p := makePGTableSchema(rng, fmt.Sprintf("sp_pg_%d_p", wid), 6)
	s := makePGTableSchema(rng, fmt.Sprintf("sp_pg_%d_s", wid), 6)
	s.Columns[1] = grammar.ColumnDef{Name: "t1_id", Type: grammar.TypeInt, Nullable: true}

	multi := grammar.MultiTableSchema{
		Primary:          p,
		Secondary:        s,
		JoinColPrimary:   "id",
		JoinColSecondary: "t1_id",
	}
	for _, tbl := range []grammar.TableSchema{p, s} {
		if err := initPGTable(ctx, conn, rng, tbl, collateC, 25); err != nil {
			return multi, err
		}
		rngIdx := rand.New(rand.NewSource(int64(wid)*4099 + int64(len(tbl.Name))))
		for _, idxDDL := range buildDQLIndexDDLs(rngIdx, tbl) {
			if msg := execPGNonQuery(ctx, conn, idxDDL); msg != "" {
				return multi, fmt.Errorf("create index %s: %s", idxDDL, msg)
			}
		}
	}
	return multi, nil
}

func setupPGSingleTable(ctx context.Context, conn *pgxpool.Conn, rng *rand.Rand, name string, collateC bool) (grammar.TableSchema, error) {
	tbl := makePGTableSchema(rng, name, 5)
	if err := initPGTable(ctx, conn, rng, tbl, collateC, 10); err != nil {
		return tbl, err
	}
	return tbl, nil
}

func initPGTable(ctx context.Context, conn *pgxpool.Conn, rng *rand.Rand, tbl grammar.TableSchema, collateC bool, rowCount int) error {
	_ = execPGNonQuery(ctx, conn, fmt.Sprintf("DROP TABLE IF EXISTS %s", tbl.Name))
	if msg := execPGNonQuery(ctx, conn, generatePGCreateTableDDL(tbl, collateC)); msg != "" {
		return fmt.Errorf("create %s: %s", tbl.Name, msg)
	}
	for id := 1; id <= rowCount; id++ {
		var vals []string
		for _, c := range tbl.Columns {
			if c.IsPK {
				vals = append(vals, strconv.Itoa(id))
			} else if c.Name == "t1_id" {
				if rng.Float64() < 0.2 {
					vals = append(vals, "NULL")
				} else {
					vals = append(vals, strconv.Itoa(rng.Intn(rowCount)+1))
				}
			} else {
				vals = append(vals, samplePGVal(c.Type, rng, c.Nullable))
			}
		}
		ins := fmt.Sprintf("INSERT INTO %s VALUES (%s)", tbl.Name, strings.Join(vals, ", "))
		if msg := execPGNonQuery(ctx, conn, ins); msg != "" {
			return fmt.Errorf("insert %s: %s", ins, msg)
		}
	}
	return nil
}

func genPGQuery(rng *rand.Rand, multi grammar.MultiTableSchema) (kind, sql string, sortRows bool) {
	tbl := multi.Primary
	if rng.Intn(2) == 1 {
		tbl = multi.Secondary
	}
	switch rng.Intn(22) {
	case 0:
		q := grammar.GenerateSelectQuery(rng, tbl, 3)
		return "SelectQuery", q.SQL, false
	case 1:
		q := grammar.GenerateJoinQuery(rng, multi, 2)
		return "JoinQuery", q.SQL, !strings.Contains(strings.ToUpper(q.SQL), "ORDER BY")
	case 2:
		q := grammar.GenerateAggregateQuery(rng, tbl)
		return "AggregateQuery", q.SQL, !strings.Contains(strings.ToUpper(q.SQL), "ORDER BY")
	case 3:
		q := grammar.GenerateSubquery(rng, multi)
		return "Subquery", q.SQL, !strings.Contains(strings.ToUpper(q.SQL), "ORDER BY")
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
	default:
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
		q := strings.Replace(p.QueryA, "WITH cte AS", "WITH RECURSIVE cte AS", 1)
		q = strings.ReplaceAll(q, " OPTION (MAXRECURSION 100)", "")
		return "RecursiveCTE", q, true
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
	}
}

func runPG16(ctx context.Context, cfg gateConfig) (*diffStats, error) {
	pgPool, err := pgxpool.New(ctx, cfg.pgDSN)
	if err != nil {
		return nil, fmt.Errorf("pg16 connect: %w", err)
	}
	defer pgPool.Close()

	lionPool, err := pgxpool.New(ctx, cfg.lionPGDSN)
	if err != nil {
		return nil, fmt.Errorf("lionsql pgwire connect: %w", err)
	}
	defer lionPool.Close()

	pingCtx, cancelPing := context.WithTimeout(ctx, 5*time.Second)
	defer cancelPing()
	if err := pgPool.Ping(pingCtx); err != nil {
		return nil, fmt.Errorf("pg16 ping: %w", err)
	}
	if err := lionPool.Ping(pingCtx); err != nil {
		return nil, fmt.Errorf("lionsql pgwire ping: %w", err)
	}

	start := time.Now()
	deadline := start.Add(cfg.dur)
	stats := newDiffStats()
	doneCh := startProgressReporter("PG16-SpecKit", start, stats)

	var firstErr error
	var errOnce sync.Once
	var wg sync.WaitGroup
	for w := 0; w < cfg.workers; w++ {
		wg.Add(1)
		go func(wid int) {
			defer wg.Done()
			pgConn, err := pgPool.Acquire(ctx)
			if err != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("pg16 acquire: %w", err) })
				return
			}
			defer pgConn.Release()
			lionConn, err := lionPool.Acquire(ctx)
			if err != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("lionsql acquire: %w", err) })
				return
			}
			defer lionConn.Release()

			rngSetup := rand.New(rand.NewSource(cfg.seed + int64(wid)*1009))
			multi, err := setupPGMultiTable(ctx, pgConn, rngSetup, wid, true)
			if err != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("pg16 setup: %w", err) })
				return
			}
			rngMirror := rand.New(rand.NewSource(cfg.seed + int64(wid)*1009))
			if _, err := setupPGMultiTable(ctx, lionConn, rngMirror, wid, false); err != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("lionsql setup: %w", err) })
				return
			}

			mutName := fmt.Sprintf("sp_pg_%d_mut", wid)
			rngMutPG := rand.New(rand.NewSource(cfg.seed + int64(wid)*3001))
			mutTbl, err := setupPGSingleTable(ctx, pgConn, rngMutPG, mutName, true)
			if err != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("pg16 mut setup: %w", err) })
				return
			}
			rngMutLion := rand.New(rand.NewSource(cfg.seed + int64(wid)*3001))
			if _, err := setupPGSingleTable(ctx, lionConn, rngMutLion, mutName, false); err != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("lionsql mut setup: %w", err) })
				return
			}

			rng := rand.New(rand.NewSource(cfg.seed + int64(wid)*7919))
			var nextMutID int64 = 100
			for iter := 0; time.Now().Before(deadline); iter++ {
				if iter > 0 && iter%50 == 0 {
					scen := genDDLSchemaEvolutionScenario(wid, true)
					ok := true
					for _, stmt := range scen.Stmts {
						pgErr := execPGNonQuery(ctx, pgConn, stmt)
						lionErr := execPGNonQuery(ctx, lionConn, stmt)
						if !recordDDLStepResult(stats, scen.Kind, stmt, pgErr, lionErr) {
							ok = false
							break
						}
					}
					if ok && scen.ReturnSQL != "" {
						pgRet := execPGConn(ctx, pgConn, scen.ReturnSQL, false)
						lionRet := execPGConn(ctx, lionConn, scen.ReturnSQL, false)
						stats.record(scen.Kind+"_NonLeadingIdx", scen.ReturnSQL, pgRet, lionRet)
					}
					if ok {
						for _, chk := range scen.ExtraChecks {
							pgChk := execPGConn(ctx, pgConn, chk.SQL, false)
							lionChk := execPGConn(ctx, lionConn, chk.SQL, false)
							stats.record(scen.Kind+"_"+chk.Name, chk.SQL, pgChk, lionChk)
						}
					}
					pgSnap := execPGConn(ctx, pgConn, scen.SnapSQL, false)
					lionSnap := execPGConn(ctx, lionConn, scen.SnapSQL, false)
					stats.record(scen.Kind, strings.Join(scen.Stmts, " "), pgSnap, lionSnap)
					if ok {
						txScen := genDDLTransactionalRollbackScenario(wid, true)
						for _, stmt := range txScen.Stmts {
							pgErr := execPGNonQuery(ctx, pgConn, stmt)
							lionErr := execPGNonQuery(ctx, lionConn, stmt)
							if !recordDDLStepResult(stats, txScen.Kind, stmt, pgErr, lionErr) {
								_ = execPGNonQuery(ctx, pgConn, "ROLLBACK;")
								_ = execPGNonQuery(ctx, lionConn, "ROLLBACK;")
								break
							}
						}
						pgTxSnap := execPGConn(ctx, pgConn, txScen.SnapSQL, false)
						lionTxSnap := execPGConn(ctx, lionConn, txScen.SnapSQL, false)
						stats.record(txScen.Kind, strings.Join(txScen.Stmts, " "), pgTxSnap, lionTxSnap)
					}
					continue
				}
				if iter > 0 && iter%60 == 0 {
					scen := genRandomizedDDLScenario(rng, wid, true)
					ok := true
					for _, stmt := range scen.Stmts {
						pgErr := execPGNonQuery(ctx, pgConn, stmt)
						lionErr := execPGNonQuery(ctx, lionConn, stmt)
						if !recordDDLStepResult(stats, scen.Kind, stmt, pgErr, lionErr) {
							ok = false
							break
						}
					}
					if ok && scen.SnapSQL != "" {
						pgSnap := execPGConn(ctx, pgConn, scen.SnapSQL, false)
						lionSnap := execPGConn(ctx, lionConn, scen.SnapSQL, false)
						stats.record(scen.Kind, scen.SnapSQL, pgSnap, lionSnap)
					}
					continue
				}
				if iter > 0 && iter%80 == 0 {
					scen := genProgrammabilityScenario(rng, wid, true)
					ok := true
					for _, stmt := range scen.Stmts {
						pgErr := execPGNonQuery(ctx, pgConn, stmt)
						lionErr := execPGNonQuery(ctx, lionConn, stmt)
						if !recordDDLStepResult(stats, scen.Kind, stmt, pgErr, lionErr) {
							ok = false
							break
						}
					}
					if ok && scen.SnapSQL != "" {
						pgSnap := execPGConn(ctx, pgConn, scen.SnapSQL, false)
						lionSnap := execPGConn(ctx, lionConn, scen.SnapSQL, false)
						stats.record(scen.Kind, scen.SnapSQL, pgSnap, lionSnap)
					}
					continue
				}
				if iter > 0 && iter%90 == 0 {
					scen := genNamespaceScenario(wid, true)
					ok := true
					for _, stmt := range scen.Stmts {
						pgErr := execPGNonQuery(ctx, pgConn, stmt)
						lionErr := execPGNonQuery(ctx, lionConn, stmt)
						if !recordDDLStepResult(stats, scen.Kind, stmt, pgErr, lionErr) {
							ok = false
							break
						}
					}
					if ok && scen.SnapSQL != "" {
						pgSnap := execPGConn(ctx, pgConn, scen.SnapSQL, false)
						lionSnap := execPGConn(ctx, lionConn, scen.SnapSQL, false)
						stats.record(scen.Kind, scen.SnapSQL, pgSnap, lionSnap)
					}
					continue
				}
				if iter > 0 && iter%20 == 0 {
					scen := genDMLScenario(rng, mutTbl, &nextMutID, true, samplePGVal)
					for _, stmt := range scen.Stmts {
						pgErr := execPGNonQuery(ctx, pgConn, stmt)
						lionErr := execPGNonQuery(ctx, lionConn, stmt)
						if !recordDDLStepResult(stats, scen.Kind, stmt, pgErr, lionErr) {
							_ = execPGNonQuery(ctx, pgConn, "ROLLBACK;")
							_ = execPGNonQuery(ctx, lionConn, "ROLLBACK;")
							break
						}
					}
					if scen.ReturnSQL != "" {
						pgRet := execPGConn(ctx, pgConn, scen.ReturnSQL, false)
						lionRet := execPGConn(ctx, lionConn, scen.ReturnSQL, false)
						stats.record(scen.Kind, scen.ReturnSQL, pgRet, lionRet)
					}
					pgSnap := execPGConn(ctx, pgConn, scen.SnapSQL, false)
					lionSnap := execPGConn(ctx, lionConn, scen.SnapSQL, false)
					stats.record(scen.Kind+"_Snap", strings.Join(append(scen.Stmts, scen.ReturnSQL), " "), pgSnap, lionSnap)
					continue
				}
				if iter > 0 && iter%10 == 0 {
					kind, q, args, sortRows := genParamQueryScenario(rng, multi.Primary, true)
					pgRes := execPGConnArgs(ctx, pgConn, q, sortRows, args...)
					lionRes := execPGConnArgs(ctx, lionConn, q, sortRows, args...)
					stats.record(kind, fmt.Sprintf("%s %v", q, args), pgRes, lionRes)
					continue
				}
				if iter > 0 && iter%15 == 0 {
					ps := genParamScenario(rng, true)
					pgR := execPGParams(ctx, pgConn, ps.SQL, ps.Args)
					lionR := execPGParams(ctx, lionConn, ps.SQL, ps.Args)
					stats.record(ps.Kind, ps.SQL, pgR, lionR)
					continue
				}
				var kind, sql string
				var sortRows bool
				if iter%5 == 0 {
					kind, sql, sortRows = genPGDialectBucket(rng, multi)
				} else {
					kind, sql, sortRows = genPGQuery(rng, multi)
				}
				if strings.Contains(strings.ToUpper(sql), "TOP ") {
					continue
				}
				pgR := execPGConn(ctx, pgConn, sql, sortRows)
				lionR := execPGConn(ctx, lionConn, sql, sortRows)
				stats.record(kind, sql, pgR, lionR)
			}
		}(w)
	}
	wg.Wait()
	close(doneCh)

	if firstErr != nil {
		return nil, firstErr
	}
	stats.report("PG16 (:5432) vs LionSQL PGWire (:15433)", time.Since(start), cfg.seed)
	return stats, nil
}
