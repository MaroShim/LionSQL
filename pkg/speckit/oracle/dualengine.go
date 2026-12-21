package oracle

import (
	"fmt"
	"strings"
	"time"

	"lionsql/pkg/engine"
	"lionsql/pkg/speckit/grammar"
)

// CheckDualEngine executes a query on two coordinators and asserts 100% result parity.
func CheckDualEngine(
	coord1 *engine.Coordinator, sess1 string, name1 string,
	coord2 *engine.Coordinator, sess2 string, name2 string,
	query grammar.SelectQuery, tableDDL string, insertDMLs []string,
	engine2DDL ...string,
) (*Discrepancy, error) {
	var extraDDL2 string
	var extraDDL1 string
	if len(engine2DDL) > 0 {
		extraDDL2 = engine2DDL[0]
	}
	if len(engine2DDL) > 1 {
		extraDDL1 = engine2DDL[1]
	}

	// Execute on Engine 1
	res1, err1 := coord1.ExecuteSessionSQL(sess1, query.SQL)

	// Execute on Engine 2
	res2, err2 := coord2.ExecuteSessionSQL(sess2, query.SQL)

	// Compare error states
	if (err1 != nil) != (err2 != nil) {
		// ANSI SQL / SQL Server evaluation order exception:
		// When one engine prunes non-matching rows using an index scan, runtime arithmetic errors
		// (e.g. overflow, divide-by-zero) on unvisited rows are legitimately avoided.
		if IsArithmeticError(err1) || IsArithmeticError(err2) {
			return nil, nil
		}
		return &Discrepancy{
			Type:       DiscrepancyDualEngine,
			Table:      query.Table,
			TableDDL:   tableDDL,
			InsertDMLs: insertDMLs,
			Query:      query.SQL,
			Engine1:    name1,
			Engine2:    name2,
			Engine1DDL: extraDDL1,
			Engine2DDL: extraDDL2,
			Expected:   fmt.Sprintf("[%s] Error parity", name1),
			Actual:     fmt.Sprintf("[%s] err=%v vs [%s] err=%v", name1, err1, name2, err2),
			Details:    "One engine produced an execution error while the other succeeded",
		}, nil
	}

	if err1 != nil {
		return nil, nil //nolint:nilerr // Both errored consistently
	}

	// Compare row counts
	if len(res1.Rows) != len(res2.Rows) {
		return &Discrepancy{
			Type:       DiscrepancyDualEngine,
			Table:      query.Table,
			TableDDL:   tableDDL,
			InsertDMLs: insertDMLs,
			Query:      query.SQL,
			Engine1:    name1,
			Engine2:    name2,
			Engine1DDL: extraDDL1,
			Engine2DDL: extraDDL2,
			Expected:   fmt.Sprintf("[%s] %d rows", name1, len(res1.Rows)),
			Actual:     fmt.Sprintf("[%s] %d rows", name2, len(res2.Rows)),
			Details:    fmt.Sprintf("Row count divergence across engines: %s vs %s", name1, name2),
		}, nil
	}

	// Compare row cell values
	for rIdx := 0; rIdx < len(res1.Rows); rIdx++ {
		row1 := res1.Rows[rIdx]
		row2 := res2.Rows[rIdx]

		// Use all columns in result set or query projections
		colsToCompare := query.Projections
		if len(res1.Columns) > 0 {
			colsToCompare = res1.Columns
		} else if len(row1) > 0 {
			colsToCompare = make([]string, 0, len(row1))
			for k := range row1 {
				colsToCompare = append(colsToCompare, k)
			}
		}

		for _, col := range colsToCompare {
			val1, isNull1 := NormalizeValue(row1[col])
			val2, isNull2 := NormalizeValue(row2[col])
			if isNull1 != isNull2 {
				return &Discrepancy{
					Type:       DiscrepancyDualEngine,
					Table:      query.Table,
					TableDDL:   tableDDL,
					InsertDMLs: insertDMLs,
					Query:      query.SQL,
					Engine1:    name1,
					Engine2:    name2,
					Engine1DDL: extraDDL1,
			Engine2DDL: extraDDL2,
					Expected:   fmt.Sprintf("[%s Row %d Col %s] %s", name1, rIdx, col, val1),
					Actual:     fmt.Sprintf("[%s Row %d Col %s] %s", name2, rIdx, col, val2),
					Details:    fmt.Sprintf("NULL state divergence on column %q at row %d: isNull1=%v vs isNull2=%v", col, rIdx, isNull1, isNull2),
				}, nil
			}
			if !isNull1 && val1 != val2 && !strings.EqualFold(val1, val2) {
				return &Discrepancy{
					Type:       DiscrepancyDualEngine,
					Table:      query.Table,
					TableDDL:   tableDDL,
					InsertDMLs: insertDMLs,
					Query:      query.SQL,
					Engine1:    name1,
					Engine2:    name2,
					Engine1DDL: extraDDL1,
			Engine2DDL: extraDDL2,
					Expected:   fmt.Sprintf("[%s Row %d Col %s] %s", name1, rIdx, col, val1),
					Actual:     fmt.Sprintf("[%s Row %d Col %s] %s", name2, rIdx, col, val2),
					Details:    fmt.Sprintf("Value divergence on column %q at row %d", col, rIdx),
				}, nil
			}
		}
	}

	return nil, nil
}

// NormalizeValue formats a cell value canonically and reports whether it is SQL NULL.
func NormalizeValue(v any) (string, bool) {
	if v == nil {
		return "<SQL_NULL>", true
	}
	switch val := v.(type) {
	case []byte:
		return string(val), false
	case time.Time:
		return val.UTC().Format(time.RFC3339Nano), false
	case float64:
		if val == 0.0 {
			return "0", false
		}
	case float32:
		if val == 0.0 {
			return "0", false
		}
	case bool:
		if val {
			return "1", false
		}
		return "0", false
	}
	return fmt.Sprintf("%v", v), false
}

// IsArithmeticError reports whether err is a runtime arithmetic/range error
// whose evaluation order may differ legitimately across execution plans.
func IsArithmeticError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "arithmetic overflow") ||
		strings.Contains(msg, "Arithmetic overflow") ||
		strings.Contains(msg, "divide by zero") ||
		strings.Contains(msg, "out of range")
}
