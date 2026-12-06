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
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rows, err := conn.QueryContext(qCtx, q)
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
	if v == nil {
		return "NULL"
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

func setupMSSQLMultiTable(ctx context.Context, conn *sql.Conn, rng *rand.Rand, wid int) (grammar.MultiTableSchema, error) {
	multi := grammar.GenerateMultiTableSchema(rng, fmt.Sprintf("sp_ms_%d", wid), 6)
	for _, tbl := range []grammar.TableSchema{multi.Primary, multi.Secondary} {
		_ = execMSNonQuery(ctx, conn, fmt.Sprintf("DROP TABLE IF EXISTS %s", tbl.Name))
		ddl := strings.ReplaceAll(tbl.GenerateCreateTableDDL(), "VARCHAR(", "NVARCHAR(")
		if msg := execMSNonQuery(ctx, conn, ddl); msg != "" {
			return multi, fmt.Errorf("create %s: %s", tbl.Name, msg)
		}
		for id := 1; id <= 25; id++ {
			var vals []string
			for _, c := range tbl.Columns {
				if c.IsPK {
					vals = append(vals, strconv.Itoa(id))
				} else if c.Name == "t1_id" {
					if c.Nullable && rng.Float64() < 0.2 {
						vals = append(vals, "NULL")
					} else {
						vals = append(vals, strconv.Itoa(rng.Intn(25)+1))
					}
				} else {
					v := grammar.SampleValues(c.Type, rng, c.Nullable)
					if strings.HasPrefix(v, "'") {
						v = "N" + v
					}
					vals = append(vals, v)
				}
			}
			ins := fmt.Sprintf("INSERT INTO %s VALUES (%s)", tbl.Name, strings.Join(vals, ", "))
			if msg := execMSNonQuery(ctx, conn, ins); msg != "" {
				return multi, fmt.Errorf("insert %s: %s", ins, msg)
			}
		}
	}
	return multi, nil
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
	switch rng.Intn(16) {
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
	default:
		p := grammar.GenerateMultiCTEDualityPair(rng, tbl)
		return "MultiCTE", p.QueryA, true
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

	pingCtx, cancelPing := context.WithTimeout(ctx, 5*time.Second)
	defer cancelPing()
	if err := msDB.PingContext(pingCtx); err != nil {
		return nil, fmt.Errorf("mssql ping: %w", err)
	}
	if err := lionDB.PingContext(pingCtx); err != nil {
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
			defer msConn.Close()
			lionConn, err := lionDB.Conn(ctx)
			if err != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("lionsql tds conn: %w", err) })
				return
			}
			defer lionConn.Close()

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

			rng := rand.New(rand.NewSource(cfg.seed + int64(wid)*7919))
			for time.Now().Before(deadline) {
				kind, q, sortRows := genMSSQLQuery(rng, multi)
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
