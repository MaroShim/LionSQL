package oracle

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	_ "github.com/lib/pq"
	_ "github.com/microsoft/go-mssqldb"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/speckit/grammar"
	"lionsql/pkg/storage"
	"lionsql/pkg/wire"
	"lionsql/pkg/wire/tds"
)

// ProtocolHarness hosts ephemeral PGWire and TDS servers backed by a shared Coordinator
// so queries can be cross-checked across in-process, PGWire, and TDS paths.
type ProtocolHarness struct {
	coord        *engine.Coordinator
	pgInProcSess string
	pgSrv        *wire.Server
	tdsSrv       *tds.Server
	pgDB         *sql.DB
	tdsDB        *sql.DB
	closeOnce    sync.Once
}

// NewProtocolHarness starts ephemeral PGWire and TDS listeners on 127.0.0.1:0
// attached to coord and verifies client connectivity.
func NewProtocolHarness(cat *catalog.Catalog, eng storage.Engine, coord *engine.Coordinator) (*ProtocolHarness, error) {
	pgSrv := wire.NewServerWithCoordinator("127.0.0.1:0", cat, eng, nil, coord)
	if err := pgSrv.Start(); err != nil {
		return nil, fmt.Errorf("start pgwire: %w", err)
	}
	tdsSrv := tds.NewServerWithCoordinator("127.0.0.1:0", cat, eng, nil, coord)
	if err := tdsSrv.Start(); err != nil {
		_ = pgSrv.Close()
		return nil, fmt.Errorf("start tds: %w", err)
	}

	pgPort := pgSrv.Addr().(*net.TCPAddr).Port
	tdsPort := tdsSrv.Addr().(*net.TCPAddr).Port

	pgDSN := fmt.Sprintf("postgres://admin:@127.0.0.1:%d/master?sslmode=disable", pgPort)
	pgDB, err := sql.Open("postgres", pgDSN)
	if err != nil {
		_ = tdsSrv.Close()
		_ = pgSrv.Close()
		return nil, fmt.Errorf("open pgwire db: %w", err)
	}
	pgDB.SetMaxOpenConns(2)

	tdsDSN := fmt.Sprintf("sqlserver://admin:@127.0.0.1:%d?database=master&encrypt=disable", tdsPort)
	tdsDB, err := sql.Open("sqlserver", tdsDSN)
	if err != nil {
		_ = pgDB.Close()
		_ = tdsSrv.Close()
		_ = pgSrv.Close()
		return nil, fmt.Errorf("open tds db: %w", err)
	}
	tdsDB.SetMaxOpenConns(2)

	pgInProcSess := fmt.Sprintf("proto_pg_%d", pgPort)
	if _, err := coord.GetOrCreateSession(pgInProcSess); err != nil {
		_ = tdsDB.Close()
		_ = pgDB.Close()
		_ = tdsSrv.Close()
		_ = pgSrv.Close()
		return nil, fmt.Errorf("create pg in-proc session: %w", err)
	}
	coord.SetSessionDialect(pgInProcSess, engine.DialectPostgres)

	h := &ProtocolHarness{
		coord:        coord,
		pgInProcSess: pgInProcSess,
		pgSrv:        pgSrv,
		tdsSrv:       tdsSrv,
		pgDB:         pgDB,
		tdsDB:        tdsDB,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := pgDB.PingContext(ctx); err != nil {
		h.Close()
		return nil, fmt.Errorf("ping pgwire: %w", err)
	}
	if err := tdsDB.PingContext(ctx); err != nil {
		h.Close()
		return nil, fmt.Errorf("ping tds: %w", err)
	}
	return h, nil
}

// Close shuts down the client pools and ephemeral wire servers idempotently.
func (h *ProtocolHarness) Close() {
	if h == nil {
		return
	}
	h.closeOnce.Do(func() {
		if h.coord != nil && h.pgInProcSess != "" {
			h.coord.CloseSession(h.pgInProcSess)
		}
		if h.pgDB != nil {
			_ = h.pgDB.Close()
		}
		if h.tdsDB != nil {
			_ = h.tdsDB.Close()
		}
		if h.pgSrv != nil {
			_ = h.pgSrv.Close()
		}
		if h.tdsSrv != nil {
			_ = h.tdsSrv.Close()
		}
	})
}

type wireQueryResult struct {
	cols []string
	rows [][]any
}

func queryWireDB(ctx context.Context, db *sql.DB, sqlText string) (*wireQueryResult, error) {
	rows, err := db.QueryContext(ctx, sqlText)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}

	out := &wireQueryResult{cols: cols}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		out.rows = append(out.rows, vals)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// CheckProtocolParity executes query across in-process Coordinator, PGWire, and TDS
// and reports any error, row-count, NULL-state, or value divergence.
func CheckProtocolParity(
	coord *engine.Coordinator, sessID string,
	h *ProtocolHarness,
	query grammar.SelectQuery, tableDDL string, insertDMLs []string,
) (*Discrepancy, error) {
	if h == nil {
		return nil, nil
	}

	baseTSQLRes, baseTSQLErr := coord.ExecuteSessionSQL(sessID, query.SQL)
	basePGRes, basePGErr := coord.ExecuteSessionSQL(h.pgInProcSess, query.SQL)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	pgRes, pgErr := queryWireDB(ctx, h.pgDB, query.SQL)
	tdsRes, tdsErr := queryWireDB(ctx, h.tdsDB, query.SQL)

	if disc := compareWirePath("InProcess(PG)", basePGRes, basePGErr, "PGWire", pgRes, pgErr, query, tableDDL, insertDMLs); disc != nil {
		return disc, nil
	}
	if disc := compareWirePath("InProcess(TSQL)", baseTSQLRes, baseTSQLErr, "TDS", tdsRes, tdsErr, query, tableDDL, insertDMLs); disc != nil {
		return disc, nil
	}
	return nil, nil
}

func compareWirePath(
	baseName string, baseRes *engine.QueryResult, baseErr error,
	wireName string, wireRes *wireQueryResult, wireErr error,
	query grammar.SelectQuery, tableDDL string, insertDMLs []string,
) *Discrepancy {
	if (baseErr != nil) != (wireErr != nil) {
		if IsDataDomainError(baseErr) || IsDataDomainError(wireErr) || IsArithmeticError(baseErr) || IsArithmeticError(wireErr) {
			return nil
		}
		return &Discrepancy{
			Type:       DiscrepancyProtocol,
			Table:      query.Table,
			TableDDL:   tableDDL,
			InsertDMLs: insertDMLs,
			Query:      query.SQL,
			Engine1:    baseName,
			Engine2:    wireName,
			Expected:   fmt.Sprintf("[%s] err=%v", baseName, baseErr),
			Actual:     fmt.Sprintf("[%s] err=%v", wireName, wireErr),
			Details:    fmt.Sprintf("Error parity divergence between %s and %s", baseName, wireName),
		}
	}
	if baseErr != nil {
		return nil
	}

	if len(baseRes.Rows) != len(wireRes.rows) {
		return &Discrepancy{
			Type:       DiscrepancyProtocol,
			Table:      query.Table,
			TableDDL:   tableDDL,
			InsertDMLs: insertDMLs,
			Query:      query.SQL,
			Engine1:    baseName,
			Engine2:    wireName,
			Expected:   fmt.Sprintf("[%s] %d rows", baseName, len(baseRes.Rows)),
			Actual:     fmt.Sprintf("[%s] %d rows", wireName, len(wireRes.rows)),
			Details:    fmt.Sprintf("Row count divergence between %s and %s", baseName, wireName),
		}
	}

	cols := baseRes.Columns
	if len(cols) == 0 {
		cols = wireRes.cols
	}

	for rIdx := 0; rIdx < len(baseRes.Rows); rIdx++ {
		baseRow := baseRes.Rows[rIdx]
		wireRow := wireRes.rows[rIdx]
		if len(cols) != len(wireRow) {
			return &Discrepancy{
				Type:       DiscrepancyProtocol,
				Table:      query.Table,
				TableDDL:   tableDDL,
				InsertDMLs: insertDMLs,
				Query:      query.SQL,
				Engine1:    baseName,
				Engine2:    wireName,
				Expected:   fmt.Sprintf("[%s] %d cols", baseName, len(cols)),
				Actual:     fmt.Sprintf("[%s] %d cols", wireName, len(wireRow)),
				Details:    fmt.Sprintf("Column count divergence at row %d between %s and %s", rIdx, baseName, wireName),
			}
		}

		for cIdx, col := range cols {
			val1, isNull1 := NormalizeValue(baseRow[col])
			val2, isNull2 := NormalizeValue(wireRow[cIdx])
			if isNull1 != isNull2 {
				return &Discrepancy{
					Type:       DiscrepancyProtocol,
					Table:      query.Table,
					TableDDL:   tableDDL,
					InsertDMLs: insertDMLs,
					Query:      query.SQL,
					Engine1:    baseName,
					Engine2:    wireName,
					Expected:   fmt.Sprintf("[%s Row %d Col %s] %s", baseName, rIdx, col, val1),
					Actual:     fmt.Sprintf("[%s Row %d Col %s] %s", wireName, rIdx, col, val2),
					Details:    fmt.Sprintf("NULL state divergence on column %q at row %d between %s and %s", col, rIdx, baseName, wireName),
				}
			}
			if !isNull1 && val1 != val2 && !strings.EqualFold(val1, val2) {
				return &Discrepancy{
					Type:       DiscrepancyProtocol,
					Table:      query.Table,
					TableDDL:   tableDDL,
					InsertDMLs: insertDMLs,
					Query:      query.SQL,
					Engine1:    baseName,
					Engine2:    wireName,
					Expected:   fmt.Sprintf("[%s Row %d Col %s] %s", baseName, rIdx, col, val1),
					Actual:     fmt.Sprintf("[%s Row %d Col %s] %s", wireName, rIdx, col, val2),
					Details:    fmt.Sprintf("Value divergence on column %q at row %d between %s and %s", col, rIdx, baseName, wireName),
				}
			}
		}
	}

	return nil
}
