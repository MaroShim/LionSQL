package main

import (
	"fmt"
	"math/rand"
	"strings"

	"lionsql/pkg/speckit/grammar"
)

type namedCheck struct {
	Name string
	SQL  string
}

type dmlScenario struct {
	Kind        string
	Stmts       []string
	ReturnSQL   string
	SnapSQL     string
	ExtraChecks []namedCheck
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

	buildInsertValues := func(targetID int64) string {
		vals := make([]string, 0, len(tbl.Columns))
		for _, c := range tbl.Columns {
			if c.IsPK {
				vals = append(vals, fmt.Sprintf("%d", targetID))
			} else {
				vals = append(vals, sampleVal(c.Type, rng, c.Nullable))
			}
		}
		return strings.Join(vals, ", ")
	}

	buildInsert := func() string {
		*nextID++
		return fmt.Sprintf("INSERT INTO %s VALUES (%s);", tbl.Name, buildInsertValues(*nextID))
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

	switch rng.Intn(17) {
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
	case 5:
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
	case 6:
		*nextID++
		id := *nextID
		col := pickNonPKCol()
		if isPG {
			return dmlScenario{
				Kind:      "DML_Insert_Returning",
				ReturnSQL: fmt.Sprintf("INSERT INTO %s VALUES (%s) RETURNING %s, %s;", tbl.Name, buildInsertValues(id), pk.Name, col.Name),
				SnapSQL:   snapSQL,
			}
		}
		return dmlScenario{
			Kind:      "DML_Insert_Output",
			ReturnSQL: fmt.Sprintf("INSERT INTO %s OUTPUT INSERTED.%s, INSERTED.%s VALUES (%s);", tbl.Name, pk.Name, col.Name, buildInsertValues(id)),
			SnapSQL:   snapSQL,
		}
	case 7:
		col := pickNonPKCol()
		upsertID := targetA
		if rng.Intn(2) == 0 {
			*nextID++
			upsertID = *nextID
		}
		if isPG {
			return dmlScenario{
				Kind:      "DML_Upsert_OnConflict",
				ReturnSQL: fmt.Sprintf("INSERT INTO %s VALUES (%s) ON CONFLICT (%s) DO UPDATE SET %s = EXCLUDED.%s RETURNING %s, %s;", tbl.Name, buildInsertValues(upsertID), pk.Name, col.Name, col.Name, pk.Name, col.Name),
				SnapSQL:   snapSQL,
			}
		}
		val := sampleVal(col.Type, rng, col.Nullable)
		return dmlScenario{
			Kind:    "DML_Merge_Upsert",
			Stmts:   []string{fmt.Sprintf("MERGE INTO %s AS t USING (SELECT %d AS id, %s AS v) AS s ON t.%s = s.id WHEN MATCHED THEN UPDATE SET %s = s.v WHEN NOT MATCHED THEN INSERT (%s, %s) VALUES (s.id, s.v);", tbl.Name, upsertID, val, pk.Name, col.Name, pk.Name, col.Name)},
			SnapSQL: snapSQL,
		}
	case 8:
		col := pickNonPKCol()
		val := sampleVal(col.Type, rng, col.Nullable)
		if isPG {
			return dmlScenario{
				Kind:      "DML_Update_Returning",
				ReturnSQL: fmt.Sprintf("UPDATE %s SET %s = %s WHERE %s = %d RETURNING %s, %s;", tbl.Name, col.Name, val, pk.Name, targetA, pk.Name, col.Name),
				SnapSQL:   snapSQL,
			}
		}
		return dmlScenario{
			Kind:      "DML_Update_Output",
			ReturnSQL: fmt.Sprintf("UPDATE %s SET %s = %s OUTPUT INSERTED.%s, INSERTED.%s WHERE %s = %d;", tbl.Name, col.Name, val, pk.Name, col.Name, pk.Name, targetA),
			SnapSQL:   snapSQL,
		}
	case 9:
		if isPG {
			return dmlScenario{
				Kind:      "DML_Delete_Returning",
				ReturnSQL: fmt.Sprintf("DELETE FROM %s WHERE %s = %d RETURNING %s;", tbl.Name, pk.Name, targetA, pk.Name),
				SnapSQL:   snapSQL,
			}
		}
		return dmlScenario{
			Kind:      "DML_Delete_Output",
			ReturnSQL: fmt.Sprintf("DELETE FROM %s OUTPUT DELETED.%s WHERE %s = %d;", tbl.Name, pk.Name, pk.Name, targetA),
			SnapSQL:   snapSQL,
		}
	case 10:
		// Multi-row UPDATE with range predicate.
		col := pickNonPKCol()
		val := sampleVal(col.Type, rng, col.Nullable)
		lo := int64(rng.Intn(6) + 1)
		hi := lo + int64(rng.Intn(5)+2)
		return dmlScenario{
			Kind:    "DML_MultiRow_Update",
			Stmts:   []string{fmt.Sprintf("UPDATE %s SET %s = %s WHERE %s >= %d AND %s <= %d;", tbl.Name, col.Name, val, pk.Name, lo, pk.Name, hi)},
			SnapSQL: snapSQL,
		}
	case 11:
		// Nested savepoints with partial rollback to outer savepoint.
		if isPG {
			return dmlScenario{
				Kind: "Tx_NestedSavepoint",
				Stmts: []string{
					"BEGIN;",
					buildUpdate(targetA),
					"SAVEPOINT sp1;",
					buildUpdate(targetB),
					"SAVEPOINT sp2;",
					buildInsert(),
					"ROLLBACK TO SAVEPOINT sp1;",
					"COMMIT;",
				},
				SnapSQL: snapSQL,
			}
		}
		return dmlScenario{
			Kind: "Tx_NestedSavepoint",
			Stmts: []string{
				"BEGIN TRANSACTION;",
				buildUpdate(targetA),
				"SAVE TRANSACTION sp1;",
				buildUpdate(targetB),
				"SAVE TRANSACTION sp2;",
				buildInsert(),
				"ROLLBACK TRANSACTION sp1;",
				"COMMIT;",
			},
			SnapSQL: snapSQL,
		}
	case 12:
		// Savepoint combined with DDL (column add + rollback to savepoint).
		if isPG {
			return dmlScenario{
				Kind: "Tx_Savepoint_DDL",
				Stmts: []string{
					"BEGIN;",
					buildUpdate(targetA),
					"SAVEPOINT sp_ddl;",
					fmt.Sprintf("ALTER TABLE %s ADD COLUMN sp_tmp_col INT;", tbl.Name),
					"ROLLBACK TO SAVEPOINT sp_ddl;",
					"COMMIT;",
				},
				SnapSQL: snapSQL,
			}
		}
		return dmlScenario{
			Kind: "Tx_Savepoint_DDL",
			Stmts: []string{
				"BEGIN TRANSACTION;",
				buildUpdate(targetA),
				"SAVE TRANSACTION sp_ddl;",
				fmt.Sprintf("ALTER TABLE %s ADD sp_tmp_col INT;", tbl.Name),
				"ROLLBACK TRANSACTION sp_ddl;",
				"COMMIT;",
			},
			SnapSQL: snapSQL,
		}
	case 13:
		// INSERT ... SELECT cloning an existing row under a fresh PK.
		*nextID++
		newPK := *nextID
		colList := make([]string, 0, len(tbl.Columns))
		selList := make([]string, 0, len(tbl.Columns))
		for _, c := range tbl.Columns {
			colList = append(colList, c.Name)
			if c.IsPK {
				selList = append(selList, fmt.Sprintf("%d", newPK))
			} else {
				selList = append(selList, c.Name)
			}
		}
		return dmlScenario{
			Kind: "DML_Insert_Select",
			Stmts: []string{
				fmt.Sprintf("INSERT INTO %s (%s) SELECT %s FROM %s WHERE %s = %d;",
					tbl.Name, strings.Join(colList, ", "), strings.Join(selList, ", "), tbl.Name, pk.Name, targetA),
			},
			SnapSQL: snapSQL,
		}
	case 14:
		// Primary key column mutation (moves row key in primary & secondary indexes).
		*nextID++
		newPK := *nextID
		return dmlScenario{
			Kind:    "DML_Update_PK",
			Stmts:   []string{fmt.Sprintf("UPDATE %s SET %s = %d WHERE %s = %d;", tbl.Name, pk.Name, newPK, pk.Name, targetA)},
			SnapSQL: snapSQL,
		}
	case 15:
		// Join-based UPDATE ... FROM modifying a single matching row via derived table.
		col := pickNonPKCol()
		val := sampleVal(col.Type, rng, col.Nullable)
		if isPG {
			return dmlScenario{
				Kind:    "DML_Update_From",
				Stmts:   []string{fmt.Sprintf("UPDATE %s SET %s = %s FROM (SELECT %d AS k) s WHERE %s.%s = s.k;", tbl.Name, col.Name, val, targetA, tbl.Name, pk.Name)},
				SnapSQL: snapSQL,
			}
		}
		return dmlScenario{
			Kind:    "DML_Update_From",
			Stmts:   []string{fmt.Sprintf("UPDATE t SET %s = %s FROM %s t INNER JOIN (SELECT %d AS k) s ON t.%s = s.k;", col.Name, val, tbl.Name, targetA, pk.Name)},
			SnapSQL: snapSQL,
		}
	default:
		// Join-based DELETE ... USING (PG) / DELETE ... FROM (MSSQL).
		if isPG {
			return dmlScenario{
				Kind:    "DML_Delete_Using",
				Stmts:   []string{fmt.Sprintf("DELETE FROM %s USING (SELECT %d AS k) s WHERE %s.%s = s.k;", tbl.Name, targetA, tbl.Name, pk.Name)},
				SnapSQL: snapSQL,
			}
		}
		return dmlScenario{
			Kind:    "DML_Delete_From",
			Stmts:   []string{fmt.Sprintf("DELETE t FROM %s t INNER JOIN (SELECT %d AS k) s ON t.%s = s.k;", tbl.Name, targetA, pk.Name)},
			SnapSQL: snapSQL,
		}
	}
}

// genParamQueryScenario builds a parameterized query with typed Go bind arguments
// to exercise PGWire Extended Query ($1, $2) and SQL Server sp_executesql RPC (@p1, @p2).
func genParamQueryScenario(rng *rand.Rand, tbl grammar.TableSchema, isPG bool) (kind, query string, args []any, sortRows bool) {
	pk := tbl.PKColumn()
	ph := func(idx int) string {
		if isPG {
			return fmt.Sprintf("$%d", idx)
		}
		return fmt.Sprintf("@p%d", idx)
	}

	var targetCol grammar.ColumnDef
	foundCol := false
	for _, c := range tbl.Columns {
		if !c.IsPK && (c.Type == grammar.TypeInt || c.Type == grammar.TypeBigInt || c.Type == grammar.TypeSmallInt || c.Type == grammar.TypeVarChar || c.Type == grammar.TypeBit) {
			targetCol = c
			foundCol = true
			break
		}
	}
	if !foundCol {
		targetCol = pk
	}

	switch rng.Intn(4) {
	case 0:
		lo := int64(rng.Intn(8) + 1)
		hi := lo + int64(rng.Intn(8)+1)
		query = fmt.Sprintf("SELECT %s, %s FROM %s WHERE %s >= %s AND %s <= %s ORDER BY %s ASC;",
			pk.Name, targetCol.Name, tbl.Name, pk.Name, ph(1), pk.Name, ph(2), pk.Name)
		return "Param_Range", query, []any{lo, hi}, false
	case 1:
		var arg any
		switch targetCol.Type {
		case grammar.TypeBit:
			arg = rng.Intn(2) == 1
		case grammar.TypeVarChar:
			words := []string{"alpha", "beta", "gamma", "delta", ""}
			arg = words[rng.Intn(len(words))]
		default:
			arg = int64(rng.Intn(10) + 1)
		}
		query = fmt.Sprintf("SELECT %s, %s FROM %s WHERE %s = %s ORDER BY %s ASC;",
			pk.Name, targetCol.Name, tbl.Name, targetCol.Name, ph(1), pk.Name)
		return "Param_Eq", query, []any{arg}, false
	case 2:
		thresh := int64(rng.Intn(10))
		query = fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s > %s;", tbl.Name, pk.Name, ph(1))
		return "Param_Count", query, []any{thresh}, false
	default:
		// Boundary integer/null/empty-string probe to catch wire truncation & OID issues.
		if isPG {
			return "Param_Boundary", fmt.Sprintf("SELECT %s, %s FROM %s WHERE %s > %s OR %s IS NULL ORDER BY %s ASC;",
				pk.Name, targetCol.Name, tbl.Name, pk.Name, ph(1), pk.Name, pk.Name), []any{int64(2147483647)}, false
		}
		return "Param_Boundary", fmt.Sprintf("SELECT %s, %s FROM %s WHERE %s > %s OR %s IS NULL ORDER BY %s ASC;",
			pk.Name, targetCol.Name, tbl.Name, pk.Name, ph(1), pk.Name, pk.Name), []any{int64(2147483647)}, false
	}
}
