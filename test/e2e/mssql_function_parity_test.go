package e2e_test

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/microsoft/go-mssqldb"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/wire/tds"
)

type fnParityCase struct {
	Category string
	Name     string
	SQL      string
}

func mssqlFunctionParityCases() []fnParityCase {
	return []fnParityCase{
		// --- String Functions ---
		{"string", "LEN_normal", "SELECT LEN('hello')"},
		{"string", "LEN_trailing_spaces", "SELECT LEN('hello   ')"},
		{"string", "LEN_leading_spaces", "SELECT LEN('  hello')"},
		{"string", "LEN_empty", "SELECT LEN('')"},
		{"string", "LEN_null", "SELECT LEN(NULL)"},
		{"string", "LEN_unicode", "SELECT LEN(N'한글ABC')"},
		{"string", "DATALENGTH_ascii", "SELECT DATALENGTH('hello')"},
		{"string", "DATALENGTH_unicode", "SELECT DATALENGTH(N'한글')"},
		{"string", "DATALENGTH_null", "SELECT DATALENGTH(NULL)"},
		{"string", "LOWER_normal", "SELECT LOWER('HeLLo WoRLd')"},
		{"string", "LOWER_null", "SELECT LOWER(NULL)"},
		{"string", "UPPER_normal", "SELECT UPPER('HeLLo WoRLd')"},
		{"string", "UPPER_null", "SELECT UPPER(NULL)"},
		{"string", "LTRIM_normal", "SELECT LTRIM('   abc   ')"},
		{"string", "RTRIM_normal", "SELECT RTRIM('   abc   ')"},
		{"string", "TRIM_normal", "SELECT TRIM('   abc   ')"},
		{"string", "TRIM_chars", "SELECT TRIM('.,! ' FROM '...hello!.,')"},
		{"string", "TRIM_null", "SELECT TRIM(NULL)"},
		{"string", "LEFT_normal", "SELECT LEFT('abcdef', 3)"},
		{"string", "LEFT_zero", "SELECT LEFT('abcdef', 0)"},
		{"string", "LEFT_overflow", "SELECT LEFT('abc', 100)"},
		{"string", "LEFT_negative", "SELECT LEFT('abc', -1)"},
		{"string", "LEFT_null", "SELECT LEFT(NULL, 3)"},
		{"string", "RIGHT_normal", "SELECT RIGHT('abcdef', 3)"},
		{"string", "RIGHT_zero", "SELECT RIGHT('abcdef', 0)"},
		{"string", "RIGHT_overflow", "SELECT RIGHT('abc', 100)"},
		{"string", "RIGHT_negative", "SELECT RIGHT('abc', -1)"},
		{"string", "RIGHT_null", "SELECT RIGHT(NULL, 3)"},
		{"string", "SUBSTRING_normal", "SELECT SUBSTRING('abcdef', 2, 3)"},
		{"string", "SUBSTRING_zero_start", "SELECT SUBSTRING('abcdef', 0, 3)"},
		{"string", "SUBSTRING_negative_start", "SELECT SUBSTRING('abcdef', -1, 4)"},
		{"string", "SUBSTRING_zero_len", "SELECT SUBSTRING('abcdef', 2, 0)"},
		{"string", "SUBSTRING_negative_len", "SELECT SUBSTRING('abcdef', 2, -1)"},
		{"string", "SUBSTRING_unicode", "SELECT SUBSTRING(N'가나다라마', 2, 2)"},
		{"string", "CHARINDEX_found", "SELECT CHARINDEX('cd', 'abcdef')"},
		{"string", "CHARINDEX_not_found", "SELECT CHARINDEX('zz', 'abcdef')"},
		{"string", "CHARINDEX_with_start", "SELECT CHARINDEX('a', 'banana', 3)"},
		{"string", "CHARINDEX_empty_sub", "SELECT CHARINDEX('', 'abcdef')"},
		{"string", "CHARINDEX_null", "SELECT CHARINDEX(NULL, 'abcdef')"},
		{"string", "PATINDEX_found", "SELECT PATINDEX('%cd%', 'abcdef')"},
		{"string", "PATINDEX_not_found", "SELECT PATINDEX('%zz%', 'abcdef')"},
		{"string", "REPLACE_normal", "SELECT REPLACE('abcabc', 'b', 'X')"},
		{"string", "REPLACE_empty_old", "SELECT REPLACE('abc', '', 'X')"},
		{"string", "REPLACE_null", "SELECT REPLACE('abc', NULL, 'X')"},
		{"string", "REPLICATE_normal", "SELECT REPLICATE('ab', 3)"},
		{"string", "REPLICATE_zero", "SELECT REPLICATE('ab', 0)"},
		{"string", "REPLICATE_negative", "SELECT REPLICATE('ab', -1)"},
		{"string", "REPLICATE_null", "SELECT REPLICATE(NULL, 3)"},
		{"string", "REVERSE_normal", "SELECT REVERSE('abcdef')"},
		{"string", "REVERSE_unicode", "SELECT REVERSE(N'가나다')"},
		{"string", "REVERSE_null", "SELECT REVERSE(NULL)"},
		{"string", "STUFF_normal", "SELECT STUFF('abcdef', 2, 3, 'XYZ')"},
		{"string", "STUFF_zero_start", "SELECT STUFF('abcdef', 0, 2, 'X')"},
		{"string", "STUFF_beyond_end", "SELECT STUFF('abcdef', 20, 2, 'X')"},
		{"string", "STUFF_null_replace", "SELECT STUFF('abcdef', 2, 2, NULL)"},
		{"string", "SPACE_normal", "SELECT SPACE(4)"},
		{"string", "SPACE_zero", "SELECT SPACE(0)"},
		{"string", "SPACE_negative", "SELECT SPACE(-1)"},
		{"string", "CONCAT_normal", "SELECT CONCAT('a', NULL, 123, 'b')"},
		{"string", "CONCAT_WS_normal", "SELECT CONCAT_WS('-', 'a', NULL, '', 'b')"},
		{"string", "CHAR_65", "SELECT CHAR(65)"},
		{"string", "CHAR_out_of_range", "SELECT CHAR(256)"},
		{"string", "CHAR_negative", "SELECT CHAR(-1)"},
		{"string", "ASCII_normal", "SELECT ASCII('A')"},
		{"string", "ASCII_empty", "SELECT ASCII('')"},
		{"string", "ASCII_null", "SELECT ASCII(NULL)"},
		{"string", "UNICODE_normal", "SELECT UNICODE(N'가')"},
		{"string", "UNICODE_empty", "SELECT UNICODE(N'')"},
		{"string", "NCHAR_normal", "SELECT NCHAR(65)"},
		{"string", "QUOTENAME_default", "SELECT QUOTENAME('abc]def')"},
		{"string", "QUOTENAME_single_quote", "SELECT QUOTENAME('a''b', '''')"},
		{"string", "QUOTENAME_invalid_delim", "SELECT QUOTENAME('abc', 'x')"},
		{"string", "TRANSLATE_normal", "SELECT TRANSLATE('2*[3+4]/{7-2}', '[]{}', '()()')"},
		{"string", "TRANSLATE_len_mismatch", "SELECT TRANSLATE('abc', 'ab', 'x')"},
		{"string", "SOUNDEX_smith", "SELECT SOUNDEX('Smith')"},
		{"string", "DIFFERENCE_smith", "SELECT DIFFERENCE('Smith', 'Smythe')"},
		{"string", "STRING_ESCAPE_json", "SELECT STRING_ESCAPE('a\"b\\c', 'json')"},

		// --- Math Functions ---
		{"math", "ABS_neg", "SELECT ABS(-42)"},
		{"math", "ABS_pos", "SELECT ABS(42)"},
		{"math", "ABS_null", "SELECT ABS(NULL)"},
		{"math", "CEILING_pos", "SELECT CEILING(12.34)"},
		{"math", "CEILING_neg", "SELECT CEILING(-12.34)"},
		{"math", "FLOOR_pos", "SELECT FLOOR(12.34)"},
		{"math", "FLOOR_neg", "SELECT FLOOR(-12.34)"},
		{"math", "ROUND_pos_2", "SELECT ROUND(123.4567, 2)"},
		{"math", "ROUND_neg_scale", "SELECT ROUND(123.4567, -1)"},
		{"math", "ROUND_trunc", "SELECT ROUND(123.4567, 2, 1)"},
		{"math", "ROUND_half_away", "SELECT ROUND(2.5, 0)"},
		{"math", "SIGN_pos", "SELECT SIGN(10)"},
		{"math", "SIGN_zero", "SELECT SIGN(0)"},
		{"math", "SIGN_neg", "SELECT SIGN(-10)"},
		{"math", "POWER_2_10", "SELECT POWER(2, 10)"},
		{"math", "SQRT_16", "SELECT SQRT(16)"},
		// Note: Linux/container SQL Server may return NaN here; Windows SQL Server docs and
		// LionSQL intentionally raise Msg 3623 (fail-closed) for out-of-domain inputs.
		{"math", "SQRT_neg", "SELECT SQRT(-1)"},
		{"math", "SQUARE_5", "SELECT SQUARE(5)"},
		{"math", "LOG_e", "SELECT ROUND(LOG(10), 6)"},
		{"math", "LOG10_100", "SELECT LOG10(100)"},
		{"math", "LOG_zero", "SELECT LOG(0)"},
		{"math", "EXP_0", "SELECT EXP(0)"},
		{"math", "SIN_0", "SELECT SIN(0)"},
		{"math", "COS_0", "SELECT COS(0)"},
		{"math", "TAN_0", "SELECT TAN(0)"},
		{"math", "PI_round", "SELECT ROUND(PI(), 6)"},
		{"math", "DEGREES_pi", "SELECT ROUND(DEGREES(PI()), 4)"},
		{"math", "RADIANS_180", "SELECT ROUND(RADIANS(180.0), 6)"},
		// Intentionally raises Msg 3623 in LionSQL (see SQRT_neg note above).
		{"math", "ASIN_oob", "SELECT ASIN(2)"},
		{"math", "ACOS_oob", "SELECT ACOS(-2)"},
		{"math", "COT_zero", "SELECT COT(0)"},

		// --- Conditional & Null Functions ---
		{"cond", "COALESCE_nulls", "SELECT COALESCE(NULL, NULL, 'x', 'y')"},
		{"cond", "COALESCE_all_null", "SELECT COALESCE(NULL, NULL)"},
		{"cond", "ISNULL_null", "SELECT ISNULL(NULL, 'fallback')"},
		{"cond", "ISNULL_nonnull", "SELECT ISNULL('val', 'fallback')"},
		{"cond", "NULLIF_eq", "SELECT NULLIF(5, 5)"},
		{"cond", "NULLIF_neq", "SELECT NULLIF(5, 6)"},
		{"cond", "IIF_true", "SELECT IIF(1 = 1, 'yes', 'no')"},
		{"cond", "IIF_false", "SELECT IIF(1 = 2, 'yes', 'no')"},
		{"cond", "IIF_unknown", "SELECT IIF(NULL = 1, 'yes', 'no')"},
		{"cond", "CHOOSE_valid", "SELECT CHOOSE(2, 'a', 'b', 'c')"},
		{"cond", "CHOOSE_oob_zero", "SELECT CHOOSE(0, 'a', 'b')"},
		{"cond", "CHOOSE_oob_high", "SELECT CHOOSE(5, 'a', 'b')"},
		{"cond", "GREATEST_nums", "SELECT GREATEST(1, 5, 3)"},
		{"cond", "LEAST_nums", "SELECT LEAST(1, 5, 3)"},

		// --- Date / Time Functions ---
		{"date", "YEAR_iso", "SELECT YEAR('2026-12-27')"},
		{"date", "MONTH_iso", "SELECT MONTH('2026-12-27')"},
		{"date", "DAY_iso", "SELECT DAY('2026-12-27')"},
		{"date", "DATEPART_year", "SELECT DATEPART(year, '2026-12-27')"},
		{"date", "DATEPART_quarter", "SELECT DATEPART(quarter, '2026-12-27')"},
		{"date", "DATEPART_dayofyear", "SELECT DATEPART(dayofyear, '2026-02-01')"},
		{"date", "DATENAME_month", "SELECT DATENAME(month, '2026-12-27')"},
		{"date", "DATEADD_day", "SELECT CONVERT(VARCHAR(10), DATEADD(day, 5, CAST('2026-12-27' AS DATE)), 120)"},
		{"date", "DATEADD_month", "SELECT CONVERT(VARCHAR(10), DATEADD(month, 1, CAST('2026-01-31' AS DATE)), 120)"},
		{"date", "DATEDIFF_day", "SELECT DATEDIFF(day, '2026-01-01', '2026-01-11')"},
		{"date", "DATEDIFF_year_boundary", "SELECT DATEDIFF(year, '2025-12-31', '2026-01-01')"},
		{"date", "EOMONTH_feb_nonleap", "SELECT CONVERT(VARCHAR(10), EOMONTH('2026-02-10'), 120)"},
		{"date", "EOMONTH_feb_leap", "SELECT CONVERT(VARCHAR(10), EOMONTH('2024-02-10'), 120)"},
		{"date", "DATEFROMPARTS_normal", "SELECT CONVERT(VARCHAR(10), DATEFROMPARTS(2026, 12, 27), 120)"},
		{"date", "ISDATE_valid", "SELECT ISDATE('2026-12-27')"},
		{"date", "ISDATE_invalid", "SELECT ISDATE('not-a-date')"},
		{"date", "ISDATE_null", "SELECT ISDATE(NULL)"},

		// --- Conversion / Casting Functions ---
		{"cast", "CAST_int_to_varchar", "SELECT CAST(123 AS VARCHAR(10))"},
		{"cast", "CAST_float_to_int", "SELECT CAST(12.9 AS INT)"},
		{"cast", "CAST_str_to_int_invalid", "SELECT CAST('abc' AS INT)"},
		{"cast", "TRY_CAST_invalid", "SELECT TRY_CAST('abc' AS INT)"},
		{"cast", "TRY_CONVERT_invalid", "SELECT TRY_CONVERT(INT, 'abc')"},
		{"cast", "CONVERT_date_112", "SELECT CONVERT(VARCHAR(8), CAST('2026-12-27' AS DATE), 112)"},
		{"cast", "CONVERT_date_120", "SELECT CONVERT(VARCHAR(10), CAST('2026-12-27' AS DATE), 120)"},
		{"cast", "CONVERT_date_101", "SELECT CONVERT(VARCHAR(10), CAST('2026-12-27' AS DATE), 101)"},
		{"cast", "CONVERT_date_103", "SELECT CONVERT(VARCHAR(10), CAST('2026-12-27' AS DATE), 103)"},
		{"cast", "ISNUMERIC_int", "SELECT ISNUMERIC('123')"},
		{"cast", "ISNUMERIC_alpha", "SELECT ISNUMERIC('abc')"},
		{"cast", "ISNUMERIC_null", "SELECT ISNUMERIC(NULL)"},

		// --- JSON Functions ---
		{"json", "ISJSON_valid_obj", "SELECT ISJSON('{\"a\":1}')"},
		{"json", "ISJSON_invalid", "SELECT ISJSON('{bad}')"},
		{"json", "ISJSON_null", "SELECT ISJSON(NULL)"},
		{"json", "JSON_VALUE_simple", "SELECT JSON_VALUE('{\"a\":1,\"b\":\"hi\"}', '$.b')"},
		{"json", "JSON_VALUE_missing", "SELECT JSON_VALUE('{\"a\":1}', '$.missing')"},
		{"json", "JSON_QUERY_obj", "SELECT JSON_QUERY('{\"a\":{\"x\":1}}', '$.a')"},
		{"json", "JSON_MODIFY_set", "SELECT JSON_MODIFY('{\"a\":1}', '$.a', 2)"},
	}
}

func formatScalarForParity(v any) string {
	if v == nil {
		return "<NULL>"
	}
	switch x := v.(type) {
	case bool:
		if x {
			return "1"
		}
		return "0"
	case int64:
		return strconv.FormatInt(x, 10)
	case int32:
		return strconv.FormatInt(int64(x), 10)
	case int:
		return strconv.Itoa(x)
	case float64:
		if math.IsNaN(x) {
			return "NaN"
		}
		if math.IsInf(x, 1) {
			return "+Inf"
		}
		if math.IsInf(x, -1) {
			return "-Inf"
		}
		return strconv.FormatFloat(x, 'g', 10, 64)
	case float32:
		return strconv.FormatFloat(float64(x), 'g', 7, 32)
	case []byte:
		return string(x)
	case time.Time:
		return x.UTC().Format("2006-01-02 15:04:05")
	default:
		return fmt.Sprint(x)
	}
}

func querySingleScalar(ctx context.Context, db *sql.DB, q string) (string, error) {
	qCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var val any
	err := db.QueryRowContext(qCtx, q).Scan(&val)
	if err != nil {
		return "", err
	}
	return formatScalarForParity(val), nil
}

func TestE2E_MSSQL_BuiltinFunctionParityMatrix(t *testing.T) {
	conn, err := net.DialTimeout("tcp", "127.0.0.1:11434", 500*time.Millisecond)
	if err != nil {
		t.Skipf("SQL Server oracle not reachable on 127.0.0.1:11434: %v", err)
	}
	_ = conn.Close()

	// Start isolated in-process LionSQL TDS listener
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := engine.NewCoordinator(cat, eng, engine.Config{})
	defer coord.Close()
	tdsSrv := tds.NewServer("127.0.0.1:0", cat, eng)
	tdsSrv.SetCoordinator(coord)
	if err := tdsSrv.Start(); err != nil {
		t.Fatalf("start LionSQL TDS server: %v", err)
	}
	defer tdsSrv.Close()

	oracleDSN := "sqlserver://sa:YourStrong!Passw0rd@127.0.0.1:11434?database=master&encrypt=disable"
	lionDSN := fmt.Sprintf("sqlserver://sa:YourStrong!Passw0rd@%s?database=master&encrypt=disable", tdsSrv.Addr())

	oracleDB, err := sql.Open("sqlserver", oracleDSN)
	if err != nil {
		t.Fatalf("open oracle db: %v", err)
	}
	defer oracleDB.Close()
	lionDB, err := sql.Open("sqlserver", lionDSN)
	if err != nil {
		t.Fatalf("open lionsql db: %v", err)
	}
	defer lionDB.Close()

	ctx := context.Background()
	cases := mssqlFunctionParityCases()
	var passed, valDiff, errDiff int
	var diffs []string

	for _, tc := range cases {
		oVal, oErr := querySingleScalar(ctx, oracleDB, tc.SQL)
		lVal, lErr := querySingleScalar(ctx, lionDB, tc.SQL)
		switch {
		case oErr != nil && lErr != nil:
			passed++
		case oErr == nil && lErr == nil:
			// Compare numeric-equivalent strings safely too
			if oVal == lVal {
				passed++
			} else if strings.EqualFold(tc.Name, "JSON_MODIFY_set") && strings.ReplaceAll(oVal, " ", "") == strings.ReplaceAll(lVal, " ", "") {
				passed++
			} else {
				valDiff++
				diffs = append(diffs, fmt.Sprintf("[VAL] %-10s %-26s SQL=%s | MSSQL=%q | Lion=%q", tc.Category, tc.Name, tc.SQL, oVal, lVal))
			}
		default:
			errDiff++
			diffs = append(diffs, fmt.Sprintf("[ERR] %-10s %-26s SQL=%s | MSSQL=(%q,%v) | Lion=(%q,%v)", tc.Category, tc.Name, tc.SQL, oVal, oErr, lVal, lErr))
		}
	}

	pct := float64(passed) * 100 / float64(len(cases))
	t.Logf("MSSQL Builtin Function Parity: %d/%d passed (%.2f%%) | val_diff=%d | err_diff=%d", passed, len(cases), pct, valDiff, errDiff)
	for _, d := range diffs {
		t.Logf("  %s", d)
	}
	if valDiff > 0 || errDiff > 0 {
		t.Logf("NOTE: %d discrepancy case(s) logged above for TDD remediation.", valDiff+errDiff)
	}
}
