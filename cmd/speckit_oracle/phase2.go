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
	if !isPG {
		pTbl = fmt.Sprintf("sp_ms_ddl_p_%d", wid)
		cTbl = fmt.Sprintf("sp_ms_ddl_c_%d", wid)
	}
	stmts := []string{
		fmt.Sprintf("DROP TABLE IF EXISTS %s;", cTbl),
		fmt.Sprintf("DROP TABLE IF EXISTS %s;", pTbl),
		fmt.Sprintf("CREATE TABLE %s (id INT PRIMARY KEY, code VARCHAR(20) UNIQUE);", pTbl),
		fmt.Sprintf("CREATE TABLE %s (id INT PRIMARY KEY, pid INT NOT NULL, qty INT CHECK (qty >= 0), CONSTRAINT fk_%d FOREIGN KEY (pid) REFERENCES %s(id) ON DELETE CASCADE);", cTbl, wid, pTbl),
		fmt.Sprintf("CREATE INDEX idx_%s_pid_qty ON %s (pid, qty);", cTbl, cTbl),
		fmt.Sprintf("INSERT INTO %s VALUES (1, 'A'), (2, 'B');", pTbl),
		fmt.Sprintf("INSERT INTO %s VALUES (10, 1, 5), (11, 1, 8), (12, 2, 3);", cTbl),
		fmt.Sprintf("ALTER TABLE %s ADD COLUMN tag VARCHAR(40);", cTbl),
		fmt.Sprintf("UPDATE %s SET tag = 'ok' WHERE pid = 1;", cTbl),
		fmt.Sprintf("DELETE FROM %s WHERE id = 2;", pTbl),
	}
	if !isPG {
		stmts[7] = fmt.Sprintf("ALTER TABLE %s ADD tag VARCHAR(40);", cTbl)
	}
	return dmlScenario{
		Kind:    "DDL_SchemaEvo",
		Stmts:   stmts,
		SnapSQL: fmt.Sprintf("SELECT id, pid, qty, COALESCE(tag, '') FROM %s ORDER BY id ASC;", cTbl),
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

	switch rng.Intn(6) {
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

	switch rng.Intn(6) {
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
	default:
		return "MS_TryCatch", "BEGIN TRY SELECT 1 / 0 AS v; END TRY BEGIN CATCH SELECT ERROR_NUMBER() AS err_num; END CATCH;", false
	}
}
