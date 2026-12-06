package oracle

import (
	"fmt"
	"lionsql/pkg/engine"
	"lionsql/pkg/speckit/grammar"
)

// CheckTLP executes Ternary Logic Partitioning (TLP) query partitions:
// Invariant: COUNT(Original) == COUNT(WHERE phi) + COUNT(WHERE NOT (phi)) + COUNT(WHERE (phi) IS NULL)
// Because `(phi) IS NULL` on boolean predicates is valid PostgreSQL syntax (and rejected as Msg 156 in T-SQL),
// CheckTLP temporarily sets the session dialect to DialectPostgres and restores it on return.
func CheckTLP(coord *engine.Coordinator, sessID string, pair grammar.TLPPair, tableDDL string, insertDMLs []string) (*Discrepancy, error) {
	if cs, err := coord.GetOrCreateSession(sessID); err == nil && cs != nil {
		prevDialect := cs.Dialect
		cs.Dialect = engine.DialectPostgres
		defer func() {
			cs.Dialect = prevDialect
		}()
	}

	runAndExtract := func(sql, label string) (int64, bool, *Discrepancy) {
		res, err := coord.ExecuteSessionSQL(sessID, sql)
		if err != nil {
			if IsDataDomainError(err) {
				return 0, false, nil // Data domain error (skip)
			}
			return 0, false, &Discrepancy{
				Type:       DiscrepancyTLP,
				Table:      pair.Table,
				TableDDL:   tableDDL,
				InsertDMLs: insertDMLs,
				Query:      sql,
				Expected:   "successful count query execution or data domain error",
				Actual:     fmt.Sprintf("unexpected system error on %s: %v", label, err),
				Details:    fmt.Sprintf("TLP Query Execution Error: %v", err),
			}
		}
		cnt, errCnt := ExtractCount(res)
		if errCnt != nil {
			return 0, false, &Discrepancy{
				Type:       DiscrepancyTLP,
				Table:      pair.Table,
				TableDDL:   tableDDL,
				InsertDMLs: insertDMLs,
				Query:      sql,
				Expected:   "valid scalar count result",
				Actual:     fmt.Sprintf("count extraction error on %s: %v", label, errCnt),
				Details:    fmt.Sprintf("TLP Count Extraction Error: %v", errCnt),
			}
		}
		return cnt, true, nil
	}

	// 1. Run Original Query
	countOrig, ok, disc := runAndExtract(pair.OriginalSQL, "Original")
	if disc != nil {
		return disc, nil
	}
	if !ok {
		return nil, nil
	}

	// 2. Run True Query
	countTrue, ok, disc := runAndExtract(pair.TrueSQL, "True")
	if disc != nil {
		return disc, nil
	}
	if !ok {
		return nil, nil
	}

	// 3. Run False Query
	countFalse, ok, disc := runAndExtract(pair.FalseSQL, "False")
	if disc != nil {
		return disc, nil
	}
	if !ok {
		return nil, nil
	}

	// 4. Run Null Query
	countNull, ok, disc := runAndExtract(pair.NullSQL, "Null")
	if disc != nil {
		return disc, nil
	}
	if !ok {
		return nil, nil
	}

	// 5. Invariant check: countOrig == countTrue + countFalse + countNull
	sumPartition := countTrue + countFalse + countNull
	if countOrig != sumPartition {
		return &Discrepancy{
			Type:            DiscrepancyTLP,
			Table:           pair.Table,
			TableDDL:        tableDDL,
			InsertDMLs:      insertDMLs,
			Query:           pair.OriginalSQL,
			EquivalentQuery: fmt.Sprintf("%s + %s + %s", pair.TrueSQL, pair.FalseSQL, pair.NullSQL),
			Partitions:      []string{pair.TrueSQL, pair.FalseSQL, pair.NullSQL},
			Expected:        fmt.Sprintf("Total %d rows", countOrig),
			Actual:          fmt.Sprintf("Partitions sum %d (True: %d, False: %d, Null: %d)", sumPartition, countTrue, countFalse, countNull),
			Details:         fmt.Sprintf("TLP 3VL Partitioning violation for predicate %s", pair.Predicate),
		}, nil
	}

	return nil, nil
}
