package main

import (
	"fmt"
	"math/rand"
	"strings"

	"lionsql/pkg/speckit/grammar"
)

type dmlScenario struct {
	Kind    string
	Stmts   []string
	SnapSQL string
}

// genDMLScenario generates a deterministic DML or transaction+savepoint sequence
// targeting a dedicated mutable table so Oracle and LionSQL states can be diffed
// via an ordered full-table snapshot without disturbing read-only DQL tables.
func genDMLScenario(
	rng *rand.Rand,
	tbl grammar.TableSchema,
	nextID *int64,
	isPG bool,
	sampleVal func(grammar.SQLType, *rand.Rand, bool) string,
) dmlScenario {
	pk := tbl.PKColumn()
	snapSQL := fmt.Sprintf("SELECT * FROM %s ORDER BY %s ASC;", tbl.Name, pk.Name)

	pickNonPKCol := func() grammar.ColumnDef {
		var cands []grammar.ColumnDef
		for _, c := range tbl.Columns {
			if !c.IsPK {
				cands = append(cands, c)
			}
		}
		if len(cands) == 0 {
			return tbl.Columns[0]
		}
		return cands[rng.Intn(len(cands))]
	}

	buildInsert := func() string {
		*nextID++
		id := *nextID
		vals := make([]string, 0, len(tbl.Columns))
		for _, c := range tbl.Columns {
			if c.IsPK {
				vals = append(vals, fmt.Sprintf("%d", id))
			} else {
				vals = append(vals, sampleVal(c.Type, rng, c.Nullable))
			}
		}
		return fmt.Sprintf("INSERT INTO %s VALUES (%s);", tbl.Name, strings.Join(vals, ", "))
	}

	buildUpdate := func(targetID int64) string {
		col := pickNonPKCol()
		val := sampleVal(col.Type, rng, col.Nullable)
		return fmt.Sprintf("UPDATE %s SET %s = %s WHERE %s = %d;", tbl.Name, col.Name, val, pk.Name, targetID)
	}

	buildDelete := func(targetID int64) string {
		return fmt.Sprintf("DELETE FROM %s WHERE %s = %d;", tbl.Name, pk.Name, targetID)
	}

	targetA := int64(rng.Intn(15) + 1)
	targetB := int64(rng.Intn(15) + 1)

	switch rng.Intn(6) {
	case 0:
		return dmlScenario{
			Kind:    "DML_Insert",
			Stmts:   []string{buildInsert()},
			SnapSQL: snapSQL,
		}
	case 1:
		return dmlScenario{
			Kind:    "DML_Update",
			Stmts:   []string{buildUpdate(targetA)},
			SnapSQL: snapSQL,
		}
	case 2:
		return dmlScenario{
			Kind:    "DML_Delete",
			Stmts:   []string{buildDelete(targetA)},
			SnapSQL: snapSQL,
		}
	case 3:
		beginStmt := "BEGIN TRANSACTION;"
		if isPG {
			beginStmt = "BEGIN;"
		}
		return dmlScenario{
			Kind:    "Tx_Commit",
			Stmts:   []string{beginStmt, buildUpdate(targetA), buildInsert(), "COMMIT;"},
			SnapSQL: snapSQL,
		}
	case 4:
		beginStmt := "BEGIN TRANSACTION;"
		if isPG {
			beginStmt = "BEGIN;"
		}
		return dmlScenario{
			Kind:    "Tx_Rollback",
			Stmts:   []string{beginStmt, buildUpdate(targetA), buildDelete(targetB), "ROLLBACK;"},
			SnapSQL: snapSQL,
		}
	default:
		if isPG {
			return dmlScenario{
				Kind:    "Tx_Savepoint",
				Stmts:   []string{"BEGIN;", buildUpdate(targetA), "SAVEPOINT sp1;", buildUpdate(targetB), "ROLLBACK TO SAVEPOINT sp1;", "COMMIT;"},
				SnapSQL: snapSQL,
			}
		}
		return dmlScenario{
			Kind:    "Tx_Savepoint",
			Stmts:   []string{"BEGIN TRANSACTION;", buildUpdate(targetA), "SAVE TRANSACTION sp1;", buildUpdate(targetB), "ROLLBACK TRANSACTION sp1;", "COMMIT;"},
			SnapSQL: snapSQL,
		}
	}
}
