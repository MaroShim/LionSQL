package slt

import (
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/lib/pq"

	"lionsql/pkg/engine"
	"lionsql/pkg/storage"
)

// Executor represents any database execution engine capable of running SQL and returning tabular results.
type Executor interface {
	Execute(sqlStr string) (columns []string, rows []map[string]any, err error)
}

// CoordinatorExecutor wraps an in-process LionSQL Coordinator as an SLT Executor.
type CoordinatorExecutor struct {
	coord *engine.Coordinator
}

// NewCoordinatorExecutor creates an in-process Executor wrapping coord.
func NewCoordinatorExecutor(coord *engine.Coordinator) *CoordinatorExecutor {
	return &CoordinatorExecutor{coord: coord}
}

// Execute runs SQL via the in-process coordinator.
func (e *CoordinatorExecutor) Execute(sqlStr string) ([]string, []map[string]any, error) {
	// Synthesize default JDBC PreparedStatement parameter values for standalone test assertions
	if strings.Contains(sqlStr, "@P0") && !strings.Contains(strings.ToUpper(sqlStr), "DECLARE") && !strings.Contains(strings.ToUpper(sqlStr), "SP_") {
		sqlStr = strings.ReplaceAll(sqlStr, "@P0", "1")
		sqlStr = strings.ReplaceAll(sqlStr, "@P1", "2")
		sqlStr = strings.ReplaceAll(sqlStr, "@P2", "3")
	}
	res, err := e.coord.ExecuteSessionSQL("slt_default", sqlStr)
	if err != nil {
		return nil, nil, err
	}
	return DecodeQueryResult(res)
}

// DecodeQueryResult advances to the final result set in the chain and decodes columns/rows,
// safely disambiguating duplicate column names to protect against map key collisions.
func DecodeQueryResult(res *engine.QueryResult) ([]string, []map[string]any, error) {
	if res == nil {
		return nil, nil, nil
	}
	for res.Next != nil {
		res = res.Next
	}
	if !res.Success {
		errMsg := "query failed"
		if len(res.Messages) > 0 {
			errMsg = strings.Join(res.Messages, "; ")
		}
		return nil, nil, fmt.Errorf("%s", errMsg)
	}
	if len(res.Values) > 0 {
		// Disambiguate duplicate column names so row map does not overwrite earlier columns
		uniqueCols := make([]string, len(res.Columns))
		seen := make(map[string]int, len(res.Columns))
		for i, c := range res.Columns {
			if count, exists := seen[c]; exists {
				uniqueCols[i] = fmt.Sprintf("%s#%d", c, count)
			} else {
				uniqueCols[i] = c
			}
			seen[c]++
		}
		builtRows := make([]map[string]any, len(res.Values))
		for rIdx, rowVals := range res.Values {
			rowMap := make(map[string]any, len(uniqueCols))
			for cIdx, colName := range uniqueCols {
				if cIdx < len(rowVals) {
					rowMap[colName] = rowVals[cIdx]
				}
			}
			builtRows[rIdx] = rowMap
		}
		return uniqueCols, builtRows, nil
	}
	return res.Columns, res.Rows, nil
}

// PGWireExecutor executes SQL statements over a real PostgreSQL Wire Protocol v3 TCP connection.
type PGWireExecutor struct {
	db   *sql.DB
	conn *sql.Conn
}

// NewPGWireExecutor opens a persistent single TCP connection to the given PGWire address (e.g. "127.0.0.1:5433").
func NewPGWireExecutor(addr string) (*PGWireExecutor, error) {
	return NewPGWireExecutorWithMode(addr, false)
}

// NewPGWireExecutorWithMode opens a persistent TCP connection to PGWire with a specific driver mode
// (simpleProtocol=true for 'Q' simple query protocol, false for extended Parse-Bind-Execute protocol).
func NewPGWireExecutorWithMode(addr string, simpleProtocol bool) (*PGWireExecutor, error) {
	mode := "exec"
	if simpleProtocol {
		mode = "simple_protocol"
	}
	dsn := fmt.Sprintf("postgres://admin:admin@%s/lionsql?sslmode=disable&default_query_exec_mode=%s", addr, mode)
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	conn, err := db.Conn(context.Background())
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &PGWireExecutor{db: db, conn: conn}, nil
}

// Close releases the underlying TCP connection and database handle.
func (e *PGWireExecutor) Close() error {
	if e.conn != nil {
		_ = e.conn.Close()
	}
	if e.db != nil {
		return e.db.Close()
	}
	return nil
}

// Execute runs SQL over the PGWire TCP socket and decodes tabular rows.
func (e *PGWireExecutor) Execute(sqlStr string) ([]string, []map[string]any, error) {
	rows, err := e.conn.QueryContext(context.Background(), sqlStr)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return nil, nil, err
	}
	if len(cols) == 0 {
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
		return nil, nil, nil
	}

	// Disambiguate duplicate column names so row map does not overwrite earlier columns
	uniqueCols := make([]string, len(cols))
	seen := make(map[string]int, len(cols))
	for i, c := range cols {
		if count, exists := seen[c]; exists {
			uniqueCols[i] = fmt.Sprintf("%s#%d", c, count)
		} else {
			uniqueCols[i] = c
		}
		seen[c]++
	}

	var result []map[string]any
	for rows.Next() {
		rawVals := make([]any, len(cols))
		dest := make([]any, len(cols))
		for i := range rawVals {
			dest[i] = &rawVals[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, nil, err
		}
		rowMap := make(map[string]any, len(cols))
		for i, colName := range uniqueCols {
			val := rawVals[i]
			if b, ok := val.([]byte); ok {
				s := string(b)
				if f, ferr := strconv.ParseFloat(s, 64); ferr == nil && !strings.HasPrefix(s, "0x") {
					if iVal, ierr := strconv.ParseInt(s, 10, 64); ierr == nil {
						val = iVal
					} else {
						val = f
					}
				} else {
					val = s
				}
			}
			rowMap[colName] = val
		}
		result = append(result, rowMap)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return uniqueCols, result, nil
}

// FormatCell formats a raw database value into a standardized SLT text string.
func FormatCell(val any, colType byte) string {
	if val == nil {
		return "NULL"
	}
	if sv, ok := val.(storage.Value); ok {
		if sv.IsNull {
			return "NULL"
		}
		switch sv.Type {
		case storage.TypeInt:
			val = sv.IVal
		case storage.TypeFloat:
			val = sv.FVal
		case storage.TypeBool:
			val = sv.BVal
		case storage.TypeDate, storage.TypeDateTime:
			val = sv.TVal
		case storage.TypeBinary:
			val = sv.Interface()
		default:
			val = sv.SVal
		}
	}

	switch v := val.(type) {
	case bool:
		if colType == 'I' || colType == 'i' {
			if v {
				return "1"
			}
			return "0"
		}
		if v {
			return "true"
		}
		return "false"
	case int:
		if colType == 'R' || colType == 'r' {
			return fmt.Sprintf("%.3f", float64(v))
		}
		return strconv.Itoa(v)
	case int64:
		if colType == 'R' || colType == 'r' {
			return fmt.Sprintf("%.3f", float64(v))
		}
		return strconv.FormatInt(v, 10)
	case int32:
		if colType == 'R' || colType == 'r' {
			return fmt.Sprintf("%.3f", float64(v))
		}
		return strconv.FormatInt(int64(v), 10)
	case int16:
		if colType == 'R' || colType == 'r' {
			return fmt.Sprintf("%.3f", float64(v))
		}
		return strconv.FormatInt(int64(v), 10)
	case int8:
		if colType == 'R' || colType == 'r' {
			return fmt.Sprintf("%.3f", float64(v))
		}
		return strconv.FormatInt(int64(v), 10)
	case uint:
		if colType == 'R' || colType == 'r' {
			return fmt.Sprintf("%.3f", float64(v))
		}
		return strconv.FormatUint(uint64(v), 10)
	case uint64:
		if colType == 'R' || colType == 'r' {
			return fmt.Sprintf("%.3f", float64(v))
		}
		return strconv.FormatUint(v, 10)
	case uint32:
		if colType == 'R' || colType == 'r' {
			return fmt.Sprintf("%.3f", float64(v))
		}
		return strconv.FormatUint(uint64(v), 10)
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return "NULL"
		}
		// SLT rounds floats or displays standard representation
		if colType == 'R' || colType == 'r' {
			return fmt.Sprintf("%.3f", v)
		}
		if colType == 'I' || colType == 'i' {
			if v >= float64(math.MinInt64) && v < float64(math.MaxInt64) {
				return strconv.FormatInt(int64(v), 10)
			}
			return fmt.Sprintf("%.0f", v)
		}
		if v == math.Trunc(v) {
			return fmt.Sprintf("%.0f", v)
		}
		return fmt.Sprintf("%.3f", v)
	case float32:
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return "NULL"
		}
		if colType == 'R' || colType == 'r' {
			return fmt.Sprintf("%.3f", f)
		}
		if colType == 'I' || colType == 'i' {
			if f >= float64(math.MinInt64) && f < float64(math.MaxInt64) {
				return strconv.FormatInt(int64(f), 10)
			}
			return fmt.Sprintf("%.0f", f)
		}
		if f == math.Trunc(f) {
			return fmt.Sprintf("%.0f", f)
		}
		return fmt.Sprintf("%.3f", f)
	case string:
		if strings.EqualFold(v, "NULL") {
			return "NULL"
		}
		if colType == 'I' || colType == 'i' {
			if iv, err := strconv.ParseInt(v, 10, 64); err == nil {
				return strconv.FormatInt(iv, 10)
			}
			if fv, err := strconv.ParseFloat(v, 64); err == nil {
				if math.IsNaN(fv) || math.IsInf(fv, 0) {
					return "NULL"
				}
				if fv >= float64(math.MinInt64) && fv < float64(math.MaxInt64) {
					return strconv.FormatInt(int64(fv), 10)
				}
				return fmt.Sprintf("%.0f", fv)
			}
			return "0"
		}
		if colType == 'R' || colType == 'r' {
			if fv, err := strconv.ParseFloat(v, 64); err == nil {
				return fmt.Sprintf("%.3f", fv)
			}
			return "0.000"
		}
		return v
	case []byte:
		return "0x" + hex.EncodeToString(v)
	case time.Time:
		if v.Hour() == 0 && v.Minute() == 0 && v.Second() == 0 && v.Nanosecond() == 0 {
			return v.Format("2006-01-02")
		}
		return v.Format("2006-01-02 15:04:05")
	default:
		return fmt.Sprintf("%v", v)
	}
}

// RunRecord executes a single Record against executor and verifies the outcome.
// Returns an error if verification fails.
func RunRecord(exec Executor, rec Record) error {
	switch rec.Type {
	case CmdHalt:
		return nil

	case CmdStatementOk:
		_, _, err := exec.Execute(rec.SQL)
		if err != nil {
			return fmt.Errorf("[%s:%d] statement ok failed: %w\nSQL: %s", rec.FilePath, rec.LineNumber, err, rec.SQL)
		}
		return nil

	case CmdStatementError:
		_, _, err := exec.Execute(rec.SQL)
		if err == nil {
			return fmt.Errorf("[%s:%d] statement error expected failure, but succeeded\nSQL: %s", rec.FilePath, rec.LineNumber, rec.SQL)
		}
		if rec.ExpectedError != "" {
			errStr := strings.ToLower(err.Error())
			expected := strings.ToLower(rec.ExpectedError)
			if !strings.Contains(errStr, expected) {
				return fmt.Errorf("[%s:%d] statement error message mismatch: expected %q, got %q\nSQL: %s",
					rec.FilePath, rec.LineNumber, rec.ExpectedError, err.Error(), rec.SQL)
			}
		}
		return nil

	case CmdQuery:
		cols, rows, err := exec.Execute(rec.SQL)
		if err != nil {
			return fmt.Errorf("[%s:%d] query execution failed: %w\nSQL: %s", rec.FilePath, rec.LineNumber, err, rec.SQL)
		}

		numCols := len(cols)
		if numCols == 0 && len(rec.TypeSignature) > 0 {
			numCols = len(rec.TypeSignature)
		}

		// Flatten cells in row-major order
		var actualValues []string
		for _, row := range rows {
			for cIdx, colName := range cols {
				val := row[colName]
				var tSig byte = 'T'
				if cIdx < len(rec.TypeSignature) {
					tSig = rec.TypeSignature[cIdx]
				}
				actualValues = append(actualValues, FormatCell(val, tSig))
			}
		}

		// Sort results per directive
		sortedActual := SortResults(actualValues, numCols, rec.Sort)

		// Verification Branch 1: MD5 Hash Match
		if rec.ExpectedHash != "" {
			actualHash := ComputeHash(sortedActual)
			if actualHash != rec.ExpectedHash || len(sortedActual) != rec.ExpectedCount {
				return fmt.Errorf("[%s:%d] hash mismatch: got %d values hashing to %s, expected %d values hashing to %s\nSQL: %s",
					rec.FilePath, rec.LineNumber, len(sortedActual), actualHash, rec.ExpectedCount, rec.ExpectedHash, rec.SQL)
			}
			return nil
		}

		// Verification Branch 2: Value-by-Value Match
		sortedExpected := SortResults(rec.ExpectedValues, numCols, rec.Sort)
		if len(sortedActual) != len(sortedExpected) {
			return fmt.Errorf("[%s:%d] row count mismatch: got %d cells (%d rows), expected %d cells (%d rows)\nSQL: %s\nGot:      %v\nExpected: %v",
				rec.FilePath, rec.LineNumber, len(sortedActual), len(rows), len(sortedExpected), len(sortedExpected)/max(1, numCols), rec.SQL, sortedActual, sortedExpected)
		}

		for i := range sortedActual {
			if sortedActual[i] != sortedExpected[i] {
				return fmt.Errorf("[%s:%d] cell %d mismatch at SQL: %s\nGot:      %q\nExpected: %q\nAll Got:      %v\nAll Expected: %v",
					rec.FilePath, rec.LineNumber, i, rec.SQL, sortedActual[i], sortedExpected[i], sortedActual, sortedExpected)
			}
		}

		return nil

	default:
		return fmt.Errorf("[%s:%d] unknown command type: %v", rec.FilePath, rec.LineNumber, rec.Type)
	}
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
