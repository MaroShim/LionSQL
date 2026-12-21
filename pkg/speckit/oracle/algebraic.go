package oracle

import (
	"fmt"

	"lionsql/pkg/engine"
	"lionsql/pkg/speckit/grammar"
)

// CheckAlgebraic asserts algebraic equivalence between two queries (e.g. IN subquery vs EXISTS subquery)
// executed on the same coordinator.
func CheckAlgebraic(
	coord *engine.Coordinator, sess string,
	pair grammar.AlgebraicDualityPair,
	tableDDL string, insertDMLs []string,
) (*Discrepancy, error) {
	// Execute Query A (e.g. IN subquery)
	resA, errA := coord.ExecuteSessionSQL(sess, pair.QueryA)

	// Execute Query B (e.g. EXISTS subquery)
	resB, errB := coord.ExecuteSessionSQL(sess, pair.QueryB)

	// Error parity check
	if (errA != nil) != (errB != nil) {
		if IsDataDomainError(errA) || IsDataDomainError(errB) {
			return nil, nil // Data-domain overflow/short-circuit difference (e.g. IndexScan vs SeqScan)
		}
		return &Discrepancy{
			Type:            DiscrepancyAlgebraic,
			Table:           pair.Table,
			TableDDL:        tableDDL,
			InsertDMLs:      insertDMLs,
			Query:           pair.QueryA,
			EquivalentQuery: pair.QueryB,
			Expected:        "Algebraic error parity",
			Actual:          fmt.Sprintf("QueryA err=%v vs QueryB err=%v", errA, errB),
			Details:         "Algebraically equivalent queries diverged in error status",
		}, nil
	}

	if errA != nil {
		return nil, nil //nolint:nilerr // Both errored consistently
	}

	// Row count check
	if len(resA.Rows) != len(resB.Rows) {
		return &Discrepancy{
			Type:            DiscrepancyAlgebraic,
			Table:           pair.Table,
			TableDDL:        tableDDL,
			InsertDMLs:      insertDMLs,
			Query:           pair.QueryA,
			EquivalentQuery: pair.QueryB,
			Expected:        fmt.Sprintf("%d rows", len(resA.Rows)),
			Actual:          fmt.Sprintf("%d rows", len(resB.Rows)),
			Details:         fmt.Sprintf("Row count divergence: %d (QueryA) vs %d (QueryB)", len(resA.Rows), len(resB.Rows)),
		}, nil
	}

	// Compare values
	for rIdx := 0; rIdx < len(resA.Rows); rIdx++ {
		rowA := resA.Rows[rIdx]
		rowB := resB.Rows[rIdx]

		colsToCompare := pair.Projections
		if len(resA.Columns) > 0 {
			colsToCompare = resA.Columns
		} else if len(rowA) > 0 {
			colsToCompare = make([]string, 0, len(rowA))
			for k := range rowA {
				colsToCompare = append(colsToCompare, k)
			}
		}

		for _, col := range colsToCompare {
			valA, isNullA := NormalizeValue(rowA[col])
			valB, isNullB := NormalizeValue(rowB[col])
			if isNullA != isNullB {
				return &Discrepancy{
					Type:            DiscrepancyAlgebraic,
					Table:           pair.Table,
					TableDDL:        tableDDL,
					InsertDMLs:      insertDMLs,
					Query:           pair.QueryA,
					EquivalentQuery: pair.QueryB,
					Expected:        fmt.Sprintf("row[%d][%s] nullity parity", rIdx, col),
					Actual:          fmt.Sprintf("rowA isNull=%v vs rowB isNull=%v", isNullA, isNullB),
					Details:         "Nullity divergence between algebraically equivalent queries",
				}, nil
			}
			if !isNullA && valA != valB {
				return &Discrepancy{
					Type:            DiscrepancyAlgebraic,
					Table:           pair.Table,
					TableDDL:        tableDDL,
					InsertDMLs:      insertDMLs,
					Query:           pair.QueryA,
					EquivalentQuery: pair.QueryB,
					Expected:        fmt.Sprintf("row[%d][%s] = %s", rIdx, col, valA),
					Actual:          fmt.Sprintf("row[%d][%s] = %s", rIdx, col, valB),
					Details:         "Value divergence between algebraically equivalent queries",
				}, nil
			}
		}
	}

	return nil, nil
}
