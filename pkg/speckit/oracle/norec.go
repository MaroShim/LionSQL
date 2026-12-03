package oracle

import (
	"fmt"
	"lionsql/pkg/engine"
	"lionsql/pkg/speckit/grammar"
)

// CheckNoREC executes a NoREC query pair and returns a Discrepancy if the counts do not match.
func CheckNoREC(coord *engine.Coordinator, sessID string, pair grammar.NoRECPair, tableDDL string, insertDMLs []string) (*Discrepancy, error) {
	// 1. Run Optimized Query
	resOpt, errOpt := coord.ExecuteSessionSQL(sessID, pair.OptimizedSQL)
	// 2. Run Unoptimized Query
	resUnopt, errUnopt := coord.ExecuteSessionSQL(sessID, pair.UnoptimizedSQL)

	// If both queries failed:
	if errOpt != nil && errUnopt != nil {
		if IsDataDomainError(errOpt) && IsDataDomainError(errUnopt) {
			return nil, nil // Both failed with expected data domain evaluation error (e.g. overflow)
		}
		return &Discrepancy{
			Type:            DiscrepancyErrorDiff,
			Table:           pair.Table,
			TableDDL:        tableDDL,
			InsertDMLs:      insertDMLs,
			Query:           pair.OptimizedSQL,
			EquivalentQuery: pair.UnoptimizedSQL,
			Expected:        "both queries should execute cleanly or fail with data domain error",
			Actual:          fmt.Sprintf("opt error: %v, unopt error: %v", errOpt, errUnopt),
			Details:         "Both queries failed with unexpected system error",
		}, nil
	}

	if errOpt != nil && errUnopt == nil {
		return &Discrepancy{
			Type:            DiscrepancyErrorDiff,
			Table:           pair.Table,
			TableDDL:        tableDDL,
			InsertDMLs:      insertDMLs,
			Query:           pair.OptimizedSQL,
			EquivalentQuery: pair.UnoptimizedSQL,
			Expected:        "successful execution matching unoptimized query",
			Actual:          fmt.Sprintf("error: %v", errOpt),
			Details:         "Optimized query failed during execution while unoptimized succeeded",
		}, nil
	}

	if errOpt == nil && errUnopt != nil {
		if IsDataDomainError(errUnopt) {
			return nil, nil // Unoptimized full-scan CASE evaluated a data-domain error on a row validly skipped by optimized WHERE/IndexScan
		}
		return &Discrepancy{
			Type:            DiscrepancyErrorDiff,
			Table:           pair.Table,
			TableDDL:        tableDDL,
			InsertDMLs:      insertDMLs,
			Query:           pair.UnoptimizedSQL,
			EquivalentQuery: pair.OptimizedSQL,
			Expected:        "successful execution matching optimized query",
			Actual:          fmt.Sprintf("error: %v", errUnopt),
			Details:         "Unoptimized reference query failed during execution while optimized succeeded",
		}, nil
	}

	// 3. Extract and compare counts
	countOpt, errCountOpt := ExtractCount(resOpt)
	if errCountOpt != nil {
		return &Discrepancy{
			Type:       DiscrepancyNoREC,
			Table:      pair.Table,
			TableDDL:   tableDDL,
			InsertDMLs: insertDMLs,
			Query:      pair.OptimizedSQL,
			Expected:   "valid count column",
			Actual:     fmt.Sprintf("extract error: %v", errCountOpt),
			Details:    "Could not extract count from optimized query result",
		}, nil
	}

	countUnopt, errCountUnopt := ExtractCount(resUnopt)
	if errCountUnopt != nil {
		return &Discrepancy{
			Type:       DiscrepancyNoREC,
			Table:      pair.Table,
			TableDDL:   tableDDL,
			InsertDMLs: insertDMLs,
			Query:      pair.UnoptimizedSQL,
			Expected:   "valid count column",
			Actual:     fmt.Sprintf("extract error: %v", errCountUnopt),
			Details:    "Could not extract count from unoptimized reference result",
		}, nil
	}

	// 4. Invariant check: countOpt must equal countUnopt
	if countOpt != countUnopt {
		return &Discrepancy{
			Type:            DiscrepancyNoREC,
			Table:           pair.Table,
			TableDDL:        tableDDL,
			InsertDMLs:      insertDMLs,
			Query:           pair.OptimizedSQL,
			EquivalentQuery: pair.UnoptimizedSQL,
			Expected:        fmt.Sprintf("Count = %d", countUnopt),
			Actual:          fmt.Sprintf("Count = %d", countOpt),
			Details: fmt.Sprintf("NoREC Invariant Violation: WHERE count (%d) != SUM(CASE WHEN ...) (%d) for predicate: %s",
				countOpt, countUnopt, pair.Predicate),
		}, nil
	}

	return nil, nil
}
