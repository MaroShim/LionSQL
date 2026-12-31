package main

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"lionsql/pkg/speckit/grammar"
)

type paramScenario struct {
	Kind string
	SQL  string
	Args []any
}

func genParamScenario(rng *rand.Rand, isPG bool) paramScenario {
	utf8Val := "한글_LionSQL_αβγ"
	binVal := []byte{0x00, 0xde, 0xad, 0xbe, 0xef}
	tsVal := time.Date(2026, 12, 7, 12, 30, 0, 0, time.UTC)

	switch rng.Intn(5) {
	case 0:
		if isPG {
			return paramScenario{
				Kind: "PreparedParam_Null",
				SQL:  "SELECT $1::text IS NULL AS is_null, COALESCE($2::int, 42) AS fb;",
				Args: []any{nil, nil},
			}
		}
		return paramScenario{
			Kind: "PreparedParam_Null",
			SQL:  "SELECT CASE WHEN @p1 IS NULL THEN 1 ELSE 0 END AS is_null, COALESCE(CAST(@p2 AS INT), 42) AS fb;",
			Args: []any{sql.Named("p1", nil), sql.Named("p2", nil)},
		}
	case 1:
		if isPG {
			return paramScenario{
				Kind: "PreparedParam_Decimal",
				SQL:  "SELECT ($1::numeric + $2::numeric) AS dec_sum;",
				Args: []any{"12345.6789", "-0.0089"},
			}
		}
		return paramScenario{
			Kind: "PreparedParam_Decimal",
			SQL:  "SELECT (CAST(@p1 AS DECIMAL(18,4)) + CAST(@p2 AS DECIMAL(18,4))) AS dec_sum;",
			Args: []any{sql.Named("p1", "12345.6789"), sql.Named("p2", "-0.0089")},
		}
	case 2:
		if isPG {
			return paramScenario{
				Kind: "PreparedParam_Datetime",
				SQL:  "SELECT EXTRACT(YEAR FROM $1::timestamp)::int AS yr, EXTRACT(MONTH FROM $1::timestamp)::int AS mo;",
				Args: []any{tsVal},
			}
		}
		return paramScenario{
			Kind: "PreparedParam_Datetime",
			SQL:  "SELECT DATEPART(YEAR, CAST(@p1 AS DATETIME2)) AS yr, DATEPART(MONTH, CAST(@p1 AS DATETIME2)) AS mo;",
			Args: []any{sql.Named("p1", tsVal)},
		}
	case 3:
		if isPG {
			return paramScenario{
				Kind: "PreparedParam_Bytea",
				SQL:  "SELECT octet_length($1::bytea) AS blen;",
				Args: []any{binVal},
			}
		}
		return paramScenario{
			Kind: "PreparedParam_Bytea",
			SQL:  "SELECT DATALENGTH(CAST(@p1 AS VARBINARY(64))) AS blen;",
			Args: []any{sql.Named("p1", binVal)},
		}
	default:
		if isPG {
			return paramScenario{
				Kind: "PreparedParam_UTF8",
				SQL:  "SELECT $1::text AS s, char_length($1::text) AS clen;",
				Args: []any{utf8Val},
			}
		}
		return paramScenario{
			Kind: "PreparedParam_UTF8",
			SQL:  "SELECT CAST(@p1 AS NVARCHAR(100)) AS s, LEN(CAST(@p1 AS NVARCHAR(100))) AS clen;",
			Args: []any{sql.Named("p1", utf8Val)},
		}
	}
}

func execPGParams(ctx context.Context, conn *pgxpool.Conn, sqlText string, args []any) queryRes {
	rows, err := conn.Query(ctx, sqlText, args...)
	if err != nil {
		return queryRes{err: err.Error()}
	}
	defer rows.Close()
	fds := rows.FieldDescriptions()
	var out []string
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return queryRes{err: err.Error()}
		}
		parts := make([]string, len(fds))
		for i, v := range vals {
			parts[i] = normPGVal(v)
		}
		out = append(out, strings.Join(parts, "|"))
	}
	if rows.Err() != nil {
		return queryRes{err: rows.Err().Error()}
	}
	return queryRes{rows: out}
}

func execMSParams(ctx context.Context, conn *sql.Conn, sqlText string, args []any) queryRes {
	rows, err := conn.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return queryRes{err: err.Error()}
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return queryRes{err: err.Error()}
	}
	var out []string
	raw := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range raw {
		ptrs[i] = &raw[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return queryRes{err: err.Error()}
		}
		parts := make([]string, len(cols))
		for i, v := range raw {
			parts[i] = normMSVal(v)
		}
		out = append(out, strings.Join(parts, "|"))
	}
	if rows.Err() != nil {
		return queryRes{err: rows.Err().Error()}
	}
	return queryRes{rows: out}
}

func genDDLSchemaEvolutionScenario(wid int, isPG bool) dmlScenario {
	pTbl := fmt.Sprintf("sp_ddl_p_%d", wid)
	cTbl := fmt.Sprintf("sp_ddl_c_%d", wid)
	vCast := fmt.Sprintf("sp_ddl_vcast_%d", wid)
	addTagStmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN tag VARCHAR(40);", cTbl)
	addTmpStmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN tmp_drop INT;", cTbl)
	addReqStmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN req_note VARCHAR(40) NOT NULL DEFAULT 'def';", cTbl)
	renameTagStmt := fmt.Sprintf("ALTER TABLE %s RENAME COLUMN tag TO label;", cTbl)
	renameIdxColStmt := fmt.Sprintf("ALTER TABLE %s RENAME COLUMN qty TO amount;", cTbl)
	renameReqStmt := fmt.Sprintf("ALTER TABLE %s RENAME COLUMN req_note TO req_label;", cTbl)
	castViewStmt := fmt.Sprintf("CREATE VIEW %s AS SELECT (CAST(3000000000 AS BIGINT) + 1) AS big_v, CAST(32767 AS SMALLINT) AS sm_v, CAST(123.4567 AS DECIMAL(18, 4)) AS dec_v, CAST('abcdefgh' AS VARCHAR(5)) AS vc_v;", vCast)
	descLimitSQL := fmt.Sprintf("SELECT id, pid, amount, score FROM %s ORDER BY pid DESC, amount DESC, score DESC, id DESC LIMIT 2;", cTbl)
	if !isPG {
		pTbl = fmt.Sprintf("sp_ms_ddl_p_%d", wid)
		cTbl = fmt.Sprintf("sp_ms_ddl_c_%d", wid)
		vCast = fmt.Sprintf("sp_ms_ddl_vcast_%d", wid)
		addTagStmt = fmt.Sprintf("ALTER TABLE %s ADD tag VARCHAR(40);", cTbl)
		addTmpStmt = fmt.Sprintf("ALTER TABLE %s ADD tmp_drop INT;", cTbl)
		addReqStmt = fmt.Sprintf("ALTER TABLE %s ADD req_note VARCHAR(40) NOT NULL DEFAULT 'def';", cTbl)
		renameTagStmt = fmt.Sprintf("EXEC sp_rename '%s.tag', 'label', 'COLUMN';", cTbl)
		renameIdxColStmt = fmt.Sprintf("EXEC sp_rename '%s.qty', 'amount', 'COLUMN';", cTbl)
		renameReqStmt = fmt.Sprintf("EXEC sp_rename '%s.req_note', 'req_label', 'COLUMN';", cTbl)
		castViewStmt = fmt.Sprintf("CREATE VIEW %s AS SELECT (CAST(3000000000 AS BIGINT) + 1) AS big_v, CAST(32767 AS SMALLINT) AS sm_v, CAST(255 AS TINYINT) AS ty_v, CAST(123.4567 AS DECIMAL(18, 4)) AS dec_v, CAST('abcdefgh' AS VARCHAR(5)) AS vc_v;", vCast)
		descLimitSQL = fmt.Sprintf("SELECT TOP 2 id, pid, amount, score FROM %s ORDER BY pid DESC, amount DESC, score DESC, id DESC;", cTbl)
	}
	stmts := []string{
		fmt.Sprintf("DROP VIEW IF EXISTS %s;", vCast),
		fmt.Sprintf("DROP TABLE IF EXISTS %s;", cTbl),
		fmt.Sprintf("DROP TABLE IF EXISTS %s;", pTbl),
		fmt.Sprintf("CREATE TABLE %s (id INT PRIMARY KEY, code VARCHAR(20) UNIQUE);", pTbl),
		fmt.Sprintf("CREATE TABLE %s (id INT PRIMARY KEY, pid INT NOT NULL, qty INT CHECK (qty >= 0), score INT NOT NULL DEFAULT 0, CONSTRAINT fk_%d FOREIGN KEY (pid) REFERENCES %s(id) ON DELETE CASCADE);", cTbl, wid, pTbl),
		fmt.Sprintf("CREATE INDEX idx_%s_abc ON %s (pid, qty, score);", cTbl, cTbl),
		fmt.Sprintf("INSERT INTO %s VALUES (1, 'A'), (2, 'B');", pTbl),
		fmt.Sprintf("INSERT INTO %s VALUES (10, 1, 5, 10), (11, 1, 8, 20), (12, 2, 3, 30);", cTbl),
		addTagStmt,
		addTmpStmt,
		addReqStmt,
		fmt.Sprintf("UPDATE %s SET tag = 'ok', tmp_drop = id WHERE pid = 1;", cTbl),
		renameTagStmt,
		renameIdxColStmt,
		renameReqStmt,
		fmt.Sprintf("UPDATE %s SET label = 'renamed' WHERE id = 11;", cTbl),
		fmt.Sprintf("INSERT INTO %s (id, pid, amount, score) VALUES (13, 1, 8, 15);", cTbl),
		fmt.Sprintf("ALTER TABLE %s DROP COLUMN tmp_drop;", cTbl),
		fmt.Sprintf("DELETE FROM %s WHERE id = 2;", pTbl),
		castViewStmt,
	}
	return dmlScenario{
		Kind:      "DDL_SchemaEvo",
		Stmts:     stmts,
		ReturnSQL: fmt.Sprintf("SELECT id, pid, amount, COALESCE(label, '') FROM %s WHERE pid IS NOT NULL AND amount = 8 ORDER BY id ASC;", cTbl),
		SnapSQL:   fmt.Sprintf("SELECT id, pid, amount, score, COALESCE(label, ''), req_label FROM %s WHERE amount >= 0 ORDER BY id ASC;", cTbl),
		ExtraChecks: []namedCheck{
			{Name: "MiddleGapIdx", SQL: fmt.Sprintf("SELECT id, pid, amount, score FROM %s WHERE pid = 1 AND score >= 15 ORDER BY id ASC;", cTbl)},
			{Name: "LeadingRangeIdx", SQL: fmt.Sprintf("SELECT id, pid, amount, score FROM %s WHERE pid > 0 AND amount = 8 ORDER BY id ASC;", cTbl)},
			{Name: "NullLeadingIdx", SQL: fmt.Sprintf("SELECT id, pid, amount, score FROM %s WHERE pid IS NULL AND amount = 8 ORDER BY id ASC;", cTbl)},
			{Name: "DescLimitIdx", SQL: descLimitSQL},
			{Name: "CastView", SQL: fmt.Sprintf("SELECT * FROM %s;", vCast)},
		},
	}
}

func genDDLTransactionalRollbackScenario(wid int, isPG bool) dmlScenario {
	cTbl := fmt.Sprintf("sp_ddl_c_%d", wid)
	beginStmt := "BEGIN;"
	addColStmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN tx_col VARCHAR(20);", cTbl)
	renameStmt := fmt.Sprintf("ALTER TABLE %s RENAME COLUMN label TO label_tmp;", cTbl)
	rollbackStmt := "ROLLBACK;"
	if !isPG {
		cTbl = fmt.Sprintf("sp_ms_ddl_c_%d", wid)
		beginStmt = "BEGIN TRANSACTION;"
		addColStmt = fmt.Sprintf("ALTER TABLE %s ADD tx_col VARCHAR(20);", cTbl)
		renameStmt = fmt.Sprintf("EXEC sp_rename '%s.label', 'label_tmp', 'COLUMN';", cTbl)
		rollbackStmt = "ROLLBACK TRANSACTION;"
	}
	return dmlScenario{
		Kind:    "DDL_TxRollback",
		Stmts:   []string{beginStmt, addColStmt, renameStmt, rollbackStmt},
		SnapSQL: fmt.Sprintf("SELECT id, pid, amount, COALESCE(label, '') FROM %s ORDER BY id ASC;", cTbl),
	}
}

// buildDQLIndexDDLs generates 1-2 deterministic secondary index DDL statements
// for main DQL tables so planner index-selection paths are exercised during fuzzing.
func isIndexableOracleCol(c grammar.ColumnDef) bool {
	if c.IsPK {
		return false
	}
	u := strings.ToUpper(string(c.Type))
	if strings.Contains(u, "MAX") || u == "TEXT" || u == "NTEXT" || u == "IMAGE" || u == "JSON" || u == "JSONB" {
		return false
	}
	return true
}

func buildDQLIndexDDLs(rng *rand.Rand, tbl grammar.TableSchema) []string {
	var nonPK []grammar.ColumnDef
	for _, c := range tbl.Columns {
		if isIndexableOracleCol(c) {
			nonPK = append(nonPK, c)
		}
	}
	if len(nonPK) == 0 {
		return nil
	}
	c1 := nonPK[rng.Intn(len(nonPK))]
	ddls := []string{
		fmt.Sprintf("CREATE INDEX idx_%s_s1 ON %s (%s);", tbl.Name, tbl.Name, c1.Name),
	}
	if len(nonPK) >= 2 && rng.Intn(2) == 0 {
		c2 := nonPK[(rng.Intn(len(nonPK)-1)+1)%len(nonPK)]
		if c2.Name != c1.Name {
			ddls = append(ddls, fmt.Sprintf("CREATE INDEX idx_%s_s2 ON %s (%s, %s);", tbl.Name, tbl.Name, c1.Name, c2.Name))
		}
	}
	return ddls
}

// genRandomizedDDLScenario generates varied schema-evolution operations beyond
// the fixed DDL_SchemaEvo script: RENAME TABLE, ALTER COLUMN, DROP/UNIQUE INDEX,
// ADD/DROP CONSTRAINT, and TRUNCATE with IDENTITY/SERIAL.
func genRandomizedDDLScenario(rng *rand.Rand, wid int, isPG bool) dmlScenario {
	prefix := fmt.Sprintf("sp_rddl_%d", wid)
	if !isPG {
		prefix = fmt.Sprintf("sp_ms_rddl_%d", wid)
	}
	switch rng.Intn(5) {
	case 0:
		t1 := prefix + "_rt1"
		t2 := prefix + "_rt2"
		renameStmt := fmt.Sprintf("ALTER TABLE %s RENAME TO %s;", t1, t2)
		if !isPG {
			renameStmt = fmt.Sprintf("EXEC sp_rename '%s', '%s';", t1, t2)
		}
		return dmlScenario{
			Kind: "DDL_RenameTable",
			Stmts: []string{
				fmt.Sprintf("DROP TABLE IF EXISTS %s;", t2),
				fmt.Sprintf("DROP TABLE IF EXISTS %s;", t1),
				fmt.Sprintf("CREATE TABLE %s (id INT PRIMARY KEY, name VARCHAR(40));", t1),
				fmt.Sprintf("INSERT INTO %s VALUES (1, 'a'), (2, 'b');", t1),
				renameStmt,
				fmt.Sprintf("UPDATE %s SET name = 'b2' WHERE id = 2;", t2),
			},
			SnapSQL: fmt.Sprintf("SELECT id, name FROM %s ORDER BY id ASC;", t2),
		}
	case 1:
		tbl := prefix + "_ac"
		widenStmt := fmt.Sprintf("ALTER TABLE %s ALTER COLUMN val TYPE BIGINT;", tbl)
		setNotNull := fmt.Sprintf("ALTER TABLE %s ALTER COLUMN val SET NOT NULL;", tbl)
		dropNotNull := fmt.Sprintf("ALTER TABLE %s ALTER COLUMN val DROP NOT NULL;", tbl)
		setDefault := fmt.Sprintf("ALTER TABLE %s ALTER COLUMN val SET DEFAULT 7;", tbl)
		dropDefault := fmt.Sprintf("ALTER TABLE %s ALTER COLUMN val DROP DEFAULT;", tbl)
		if !isPG {
			widenStmt = fmt.Sprintf("ALTER TABLE %s ALTER COLUMN val BIGINT;", tbl)
			setNotNull = fmt.Sprintf("ALTER TABLE %s ALTER COLUMN val BIGINT NOT NULL;", tbl)
			dropNotNull = fmt.Sprintf("ALTER TABLE %s ALTER COLUMN val BIGINT NULL;", tbl)
			setDefault = fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT df_%s_val DEFAULT 7 FOR val;", tbl, prefix)
			dropDefault = fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT df_%s_val;", tbl, prefix)
		}
		return dmlScenario{
			Kind: "DDL_AlterColumn",
			Stmts: []string{
				fmt.Sprintf("DROP TABLE IF EXISTS %s;", tbl),
				fmt.Sprintf("CREATE TABLE %s (id INT PRIMARY KEY, val INT);", tbl),
				fmt.Sprintf("INSERT INTO %s VALUES (1, 100), (2, 200);", tbl),
				widenStmt,
				setNotNull,
				setDefault,
				fmt.Sprintf("INSERT INTO %s (id) VALUES (3);", tbl),
				dropDefault,
				dropNotNull,
				fmt.Sprintf("INSERT INTO %s (id, val) VALUES (4, NULL);", tbl),
			},
			SnapSQL: fmt.Sprintf("SELECT id, val FROM %s ORDER BY id ASC;", tbl),
		}
	case 2:
		tbl := prefix + "_idx"
		idxName := fmt.Sprintf("idx_%s_k", prefix)
		dropIdx := fmt.Sprintf("DROP INDEX %s;", idxName)
		if !isPG {
			dropIdx = fmt.Sprintf("DROP INDEX %s ON %s;", idxName, tbl)
		}
		uniqueIdx := fmt.Sprintf("CREATE UNIQUE INDEX idx_%s_u ON %s (code);", prefix, tbl)
		return dmlScenario{
			Kind: "DDL_DropCreateIndex",
			Stmts: []string{
				fmt.Sprintf("DROP TABLE IF EXISTS %s;", tbl),
				fmt.Sprintf("CREATE TABLE %s (id INT PRIMARY KEY, code VARCHAR(20));", tbl),
				fmt.Sprintf("INSERT INTO %s VALUES (1, 'x'), (2, 'y'), (3, NULL);", tbl),
				fmt.Sprintf("CREATE INDEX %s ON %s (code);", idxName, tbl),
				dropIdx,
				uniqueIdx,
				fmt.Sprintf("INSERT INTO %s VALUES (4, 'z');", tbl),
			},
			SnapSQL: fmt.Sprintf("SELECT id, code FROM %s ORDER BY id ASC;", tbl),
		}
	case 3:
		tbl := prefix + "_cst"
		cname := fmt.Sprintf("chk_%s_pos", prefix)
		return dmlScenario{
			Kind: "DDL_AddDropConstraint",
			Stmts: []string{
				fmt.Sprintf("DROP TABLE IF EXISTS %s;", tbl),
				fmt.Sprintf("CREATE TABLE %s (id INT PRIMARY KEY, amt INT);", tbl),
				fmt.Sprintf("INSERT INTO %s VALUES (1, 10), (2, 20);", tbl),
				fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s CHECK (amt > 0);", tbl, cname),
				fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT %s;", tbl, cname),
				fmt.Sprintf("INSERT INTO %s VALUES (3, -5);", tbl),
			},
			SnapSQL: fmt.Sprintf("SELECT id, amt FROM %s ORDER BY id ASC;", tbl),
		}
	default:
		tbl := prefix + "_tr"
		colDef := "id SERIAL PRIMARY KEY, tag VARCHAR(20)"
		if !isPG {
			colDef = "id INT IDENTITY(1,1) PRIMARY KEY, tag VARCHAR(20)"
		}
		return dmlScenario{
			Kind: "DDL_TruncateIdentity",
			Stmts: []string{
				fmt.Sprintf("DROP TABLE IF EXISTS %s;", tbl),
				fmt.Sprintf("CREATE TABLE %s (%s);", tbl, colDef),
				fmt.Sprintf("INSERT INTO %s (tag) VALUES ('a'), ('b');", tbl),
				fmt.Sprintf("TRUNCATE TABLE %s;", tbl),
				fmt.Sprintf("INSERT INTO %s (tag) VALUES ('c');", tbl),
			},
			SnapSQL: fmt.Sprintf("SELECT id, tag FROM %s ORDER BY id ASC;", tbl),
		}
	}
}

func genPGDialectBucket(rng *rand.Rand, multi grammar.MultiTableSchema) (kind, sqlText string, sortRows bool) {
	tbl := multi.Primary
	pk := tbl.PKColumn()

	var strCol grammar.ColumnDef
	hasStr := false
	for _, c := range tbl.Columns {
		if c.Type == grammar.TypeVarChar || c.Type == grammar.TypeVarCharMax {
			strCol = c
			hasStr = true
			break
		}
	}

	switch rng.Intn(8) {
	case 0:
		if hasStr {
			return "PG_DistinctOn", fmt.Sprintf("SELECT DISTINCT ON (%s) %s, %s FROM %s WHERE %s IS NOT NULL ORDER BY %s ASC, %s DESC;",
				strCol.Name, pk.Name, strCol.Name, tbl.Name, strCol.Name, strCol.Name, pk.Name), false
		}
		return "PG_DistinctOn", fmt.Sprintf("SELECT DISTINCT ON (%s) %s FROM %s ORDER BY %s ASC;", pk.Name, pk.Name, tbl.Name, pk.Name), false
	case 1:
		return "PG_FilterAgg", fmt.Sprintf("SELECT COUNT(*) FILTER (WHERE %s %% 2 = 0) AS even_cnt, COALESCE(SUM(%s) FILTER (WHERE %s > 3), 0) AS gt3_sum FROM %s;",
			pk.Name, pk.Name, pk.Name, tbl.Name), false
	case 2:
		if hasStr {
			return "PG_ILIKE", fmt.Sprintf("SELECT %s FROM %s WHERE %s ILIKE '%%a%%' ORDER BY %s ASC;",
				pk.Name, tbl.Name, strCol.Name, pk.Name), false
		}
		return "PG_ILIKE", fmt.Sprintf("SELECT %s FROM %s WHERE CAST(%s AS TEXT) ILIKE '%%1%%' ORDER BY %s ASC;",
			pk.Name, tbl.Name, pk.Name, pk.Name), false
	case 3:
		if hasStr {
			return "PG_Regex", fmt.Sprintf("SELECT %s FROM %s WHERE %s ~* '^[a-z]' ORDER BY %s ASC;",
				pk.Name, tbl.Name, strCol.Name, pk.Name), false
		}
		return "PG_Regex", fmt.Sprintf("SELECT %s FROM %s WHERE CAST(%s AS TEXT) ~ '^[0-9]+$' ORDER BY %s ASC;",
			pk.Name, tbl.Name, pk.Name, pk.Name), false
	case 4:
		return "PG_JSONB", "SELECT ('{\"k\": 42, \"arr\": [1, 2]}'::jsonb ->> 'k') AS kval, ('{\"a\": {\"b\": 1}}'::jsonb @> '{\"a\": {\"b\": 1}}'::jsonb) AS has_sub;", false
	case 5:
		return "PG_BigIntCast", "SELECT sub.big_v, sub.big_pg, sub.sm_v, sub.dec_v, sub.vc_v FROM (SELECT (CAST(3000000000 AS BIGINT) + 1) AS big_v, (3000000000::bigint) AS big_pg, CAST(32767 AS SMALLINT) AS sm_v, CAST(123.4567 AS DECIMAL(18, 4)) AS dec_v, CAST('abcdefgh' AS VARCHAR(5)) AS vc_v) sub;", false
	case 6:
		return "PG_ReservedAlias", "SELECT sub.\"group\", sub.\"order\" FROM (SELECT 1 AS \"group\", 2 AS \"order\") sub;", false
	default:
		return "PG_Lateral", fmt.Sprintf("SELECT t.%s, lat.v FROM %s t CROSS JOIN LATERAL (SELECT t.%s * 2 AS v) lat ORDER BY t.%s ASC;",
			pk.Name, tbl.Name, pk.Name, pk.Name), false
	}
}

func genMSSQLDialectBucket(rng *rand.Rand, multi grammar.MultiTableSchema) (kind, sqlText string, sortRows bool) {
	tbl := multi.Primary
	pk := tbl.PKColumn()

	var orderCol grammar.ColumnDef = pk
	for _, c := range tbl.Columns {
		if (c.Type == grammar.TypeInt || c.Type == grammar.TypeBit) && !c.IsPK {
			orderCol = c
			break
		}
	}

	switch rng.Intn(8) {
	case 0:
		return "MS_TopWithTies", fmt.Sprintf("SELECT TOP 3 WITH TIES %s, %s FROM %s ORDER BY %s ASC, %s ASC;",
			pk.Name, orderCol.Name, tbl.Name, orderCol.Name, pk.Name), false
	case 1:
		return "MS_OffsetFetch", fmt.Sprintf("SELECT %s FROM %s ORDER BY %s ASC OFFSET 2 ROWS FETCH NEXT 4 ROWS ONLY;",
			pk.Name, tbl.Name, pk.Name), false
	case 2:
		return "MS_CrossApply", fmt.Sprintf("SELECT t.%s, ca.v FROM %s t CROSS APPLY (SELECT t.%s * 2 AS v) ca ORDER BY t.%s ASC;",
			pk.Name, tbl.Name, pk.Name, pk.Name), false
	case 3:
		return "MS_OuterApply", fmt.Sprintf("SELECT t.%s, oa.v FROM %s t OUTER APPLY (SELECT t.%s + 1 AS v WHERE t.%s %% 2 = 0) oa ORDER BY t.%s ASC;",
			pk.Name, tbl.Name, pk.Name, pk.Name, pk.Name), false
	case 4:
		return "MS_Convert", fmt.Sprintf("SELECT %s, CONVERT(VARCHAR(32), %s) AS s FROM %s ORDER BY %s ASC;",
			pk.Name, pk.Name, tbl.Name, pk.Name), false
	case 5:
		return "MS_BigIntCast", "SELECT sub.big_v, sub.big_ms, sub.sm_v, sub.ty_v, sub.dec_v, sub.vc_v FROM (SELECT (CAST(3000000000 AS BIGINT) + 1) AS big_v, CAST(3000000000 AS BIGINT) AS big_ms, CAST(32767 AS SMALLINT) AS sm_v, CAST(255 AS TINYINT) AS ty_v, CAST(123.4567 AS DECIMAL(18, 4)) AS dec_v, CAST('abcdefgh' AS VARCHAR(5)) AS vc_v) sub;", false
	case 6:
		return "MS_ReservedAlias", "SELECT sub.[group], sub.[order] FROM (SELECT 1 AS [group], 2 AS [order]) sub;", false
	default:
		return "MS_TryCatch", "BEGIN TRY SELECT 1 / 0 AS v; END TRY BEGIN CATCH SELECT ERROR_NUMBER() AS err_num; END CATCH;", false
	}
}
