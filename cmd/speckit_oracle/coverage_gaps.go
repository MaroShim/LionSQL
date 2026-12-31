package main

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// concurrencyScenario describes a two-session interleaving against a shared
// table so multi-session OCC/MVCC conflict detection and isolation semantics
// can be tested without false-positive ordering nondeterminism.
type concurrencyScenario struct {
	Kind       string
	SetupStmts []string
	SessAStmts []string
	SessBStmts []string
	SnapSQL    string
}

func genConcurrencyScenario(wid int, isPG bool) concurrencyScenario {
	tbl := fmt.Sprintf("sp_conc_%d", wid)
	begin := "BEGIN;"
	if !isPG {
		tbl = fmt.Sprintf("sp_ms_conc_%d", wid)
		begin = "BEGIN TRANSACTION;"
	}
	return concurrencyScenario{
		Kind: "Conc_WriteConflict",
		SetupStmts: []string{
			fmt.Sprintf("DROP TABLE IF EXISTS %s;", tbl),
			fmt.Sprintf("CREATE TABLE %s (id INT PRIMARY KEY, bal INT NOT NULL);", tbl),
			fmt.Sprintf("INSERT INTO %s VALUES (1, 100), (2, 200);", tbl),
		},
		SessAStmts: []string{
			begin,
			fmt.Sprintf("UPDATE %s SET bal = bal + 10 WHERE id = 1;", tbl),
			"COMMIT;",
		},
		SessBStmts: []string{
			begin,
			fmt.Sprintf("UPDATE %s SET bal = bal + 20 WHERE id = 1;", tbl),
			"COMMIT;",
		},
		SnapSQL: fmt.Sprintf("SELECT id, bal FROM %s ORDER BY id ASC;", tbl),
	}
}

// genProgrammabilityScenario covers stored procedures, triggers, and cursor
// loops that were previously outside the DQL/DML-only oracle fuzzer.
func genProgrammabilityScenario(rng *rand.Rand, wid int, isPG bool) dmlScenario {
	if isPG {
		tbl := fmt.Sprintf("sp_prog_%d", wid)
		fn := fmt.Sprintf("fn_prog_inc_%d", wid)
		if rng.Intn(3) == 0 {
			return dmlScenario{
				Kind: "Prog_Function",
				Stmts: []string{
					fmt.Sprintf("DROP FUNCTION IF EXISTS %s(INT);", fn),
					fmt.Sprintf("CREATE OR REPLACE FUNCTION %s(x INT) RETURNS INT AS $$ BEGIN RETURN x + 10; END; $$ LANGUAGE plpgsql;", fn),
				},
				SnapSQL: fmt.Sprintf("SELECT %s(1), %s(42);", fn, fn),
			}
		}
		if rng.Intn(2) == 0 {
			return dmlScenario{
				Kind: "Prog_Trigger_AfterDeleteOld",
				Stmts: []string{
					fmt.Sprintf("DROP TABLE IF EXISTS %s_del;", tbl),
					fmt.Sprintf("DROP TABLE IF EXISTS %s;", tbl),
					fmt.Sprintf("CREATE TABLE %s (id INT PRIMARY KEY, v INT);", tbl),
					fmt.Sprintf("CREATE TABLE %s_del (aid INT PRIMARY KEY, old_v INT);", tbl),
					fmt.Sprintf("CREATE OR REPLACE FUNCTION %s_df() RETURNS TRIGGER AS $$ BEGIN INSERT INTO %s_del VALUES (OLD.id, OLD.v); RETURN OLD; END; $$ LANGUAGE plpgsql;", tbl, tbl),
					fmt.Sprintf("CREATE TRIGGER %s_dtr AFTER DELETE ON %s FOR EACH ROW EXECUTE FUNCTION %s_df();", tbl, tbl, tbl),
					fmt.Sprintf("INSERT INTO %s VALUES (1, 100), (2, 200);", tbl),
					fmt.Sprintf("DELETE FROM %s WHERE id = 1;", tbl),
				},
				SnapSQL: fmt.Sprintf("SELECT aid, old_v FROM %s_del ORDER BY aid ASC;", tbl),
			}
		}
		return dmlScenario{
			Kind: "Prog_Trigger",
			Stmts: []string{
				fmt.Sprintf("DROP TABLE IF EXISTS %s_audit;", tbl),
				fmt.Sprintf("DROP TABLE IF EXISTS %s;", tbl),
				fmt.Sprintf("CREATE TABLE %s (id INT PRIMARY KEY, v INT);", tbl),
				fmt.Sprintf("CREATE TABLE %s_audit (aid INT PRIMARY KEY, ref_id INT, new_v INT);", tbl),
				fmt.Sprintf("CREATE OR REPLACE FUNCTION %s_tf() RETURNS TRIGGER AS $$ BEGIN INSERT INTO %s_audit VALUES (NEW.id, NEW.id, NEW.v); RETURN NEW; END; $$ LANGUAGE plpgsql;", tbl, tbl),
				fmt.Sprintf("CREATE TRIGGER %s_tr AFTER INSERT ON %s FOR EACH ROW EXECUTE FUNCTION %s_tf();", tbl, tbl, tbl),
				fmt.Sprintf("INSERT INTO %s VALUES (1, 100), (2, 200);", tbl),
			},
			SnapSQL: fmt.Sprintf("SELECT aid, ref_id, new_v FROM %s_audit ORDER BY aid ASC;", tbl),
		}
	}

	tbl := fmt.Sprintf("sp_ms_prog_%d", wid)
	proc := fmt.Sprintf("dbo.sp_ms_proc_inc_%d", wid)
	switch rng.Intn(3) {
	case 0:
		return dmlScenario{
			Kind: "Prog_Procedure",
			Stmts: []string{
				fmt.Sprintf("IF OBJECT_ID('%s', 'P') IS NOT NULL DROP PROCEDURE %s;", proc, proc),
				fmt.Sprintf("CREATE PROCEDURE %s @x INT AS BEGIN SET NOCOUNT ON; SELECT @x + 10 AS res; END;", proc),
			},
			SnapSQL: fmt.Sprintf("EXEC %s @x = 32;", proc),
		}
	case 1:
		return dmlScenario{
			Kind: "Prog_Trigger",
			Stmts: []string{
				fmt.Sprintf("DROP TABLE IF EXISTS %s_audit;", tbl),
				fmt.Sprintf("DROP TABLE IF EXISTS %s;", tbl),
				fmt.Sprintf("CREATE TABLE %s (id INT PRIMARY KEY, v INT);", tbl),
				fmt.Sprintf("CREATE TABLE %s_audit (aid INT PRIMARY KEY, ref_id INT, new_v INT);", tbl),
				fmt.Sprintf("CREATE TRIGGER %s_tr ON %s AFTER INSERT AS BEGIN INSERT INTO %s_audit (aid, ref_id, new_v) SELECT id, id, v FROM inserted; END;", tbl, tbl, tbl),
				fmt.Sprintf("INSERT INTO %s VALUES (1, 100), (2, 200);", tbl),
			},
			SnapSQL: fmt.Sprintf("SELECT aid, ref_id, new_v FROM %s_audit ORDER BY aid ASC;", tbl),
		}
	default:
		return dmlScenario{
			Kind: "Prog_Cursor",
			Stmts: []string{
				fmt.Sprintf("DROP TABLE IF EXISTS %s;", tbl),
				fmt.Sprintf("CREATE TABLE %s (id INT PRIMARY KEY, v INT);", tbl),
				fmt.Sprintf("INSERT INTO %s VALUES (1, 10), (2, 20), (3, 30);", tbl),
			},
			SnapSQL: fmt.Sprintf("DECLARE @s INT = 0, @v INT; DECLARE cur CURSOR FOR SELECT v FROM %s ORDER BY id; OPEN cur; FETCH NEXT FROM cur INTO @v; WHILE @@FETCH_STATUS = 0 BEGIN SET @s = @s + @v; FETCH NEXT FROM cur INTO @v; END; CLOSE cur; DEALLOCATE cur; SELECT @s AS total;", tbl),
		}
	}
}

// genNamespaceScenario exercises tolerant USE <dbname> context switching and
// 3-tier qualified identifiers on SQL Server / TDS.
func genNamespaceScenario(wid int, isPG bool) dmlScenario {
	if isPG {
		tbl := fmt.Sprintf("sp_ns_%d", wid)
		return dmlScenario{
			Kind: "NS_SchemaQualified",
			Stmts: []string{
				fmt.Sprintf("DROP TABLE IF EXISTS public.%s;", tbl),
				fmt.Sprintf("CREATE TABLE public.%s (id INT PRIMARY KEY, name VARCHAR(20));", tbl),
				fmt.Sprintf("INSERT INTO public.%s VALUES (1, 'ns_ok');", tbl),
			},
			SnapSQL: fmt.Sprintf("SELECT id, name FROM public.%s ORDER BY id ASC;", tbl),
		}
	}
	tbl := fmt.Sprintf("sp_ms_ns_%d", wid)
	return dmlScenario{
		Kind: "NS_UseAnd3Tier",
		Stmts: []string{
			"USE master;",
			fmt.Sprintf("DROP TABLE IF EXISTS master.dbo.%s;", tbl),
			fmt.Sprintf("CREATE TABLE master.dbo.%s (id INT PRIMARY KEY, name NVARCHAR(20));", tbl),
			fmt.Sprintf("INSERT INTO master.dbo.%s VALUES (1, N'ns_ok');", tbl),
		},
		SnapSQL: fmt.Sprintf("SELECT id, name FROM master.dbo.%s ORDER BY id ASC;", tbl),
	}
}

// formatPGNumericExact renders pgtype.Numeric without converting through float64
// so fixed-point precision drift is caught under -strict-types.
func formatPGNumericExact(n pgtype.Numeric) string {
	if !n.Valid {
		return sqlNullSentinel
	}
	if n.NaN {
		return "NaN"
	}
	if n.InfinityModifier == pgtype.Infinity {
		return "Inf"
	}
	if n.InfinityModifier == pgtype.NegativeInfinity {
		return "-Inf"
	}
	if n.Int == nil {
		return "0"
	}
	neg := n.Int.Sign() < 0
	abs := new(big.Int).Abs(n.Int)
	digits := abs.String()
	exp := int(n.Exp)
	var out string
	switch {
	case exp >= 0:
		out = digits + strings.Repeat("0", exp)
	case len(digits)+exp <= 0:
		out = "0." + strings.Repeat("0", -(len(digits)+exp)) + digits
	default:
		split := len(digits) + exp
		out = digits[:split] + "." + digits[split:]
	}
	if ns, ok := normDecimalStr(out); ok {
		out = ns
	}
	if neg && out != "0" {
		return "-" + out
	}
	return out
}

// normPGValStrict preserves wire integer widths, exact NUMERIC precision, and
// microsecond timestamps with timezone offset instead of lossy flattening.
func normPGValStrict(v any) string {
	if v == nil {
		return sqlNullSentinel
	}
	switch x := v.(type) {
	case int16:
		return "i2:" + strconv.FormatInt(int64(x), 10)
	case int32:
		return "i4:" + strconv.FormatInt(int64(x), 10)
	case int64:
		return "i8:" + strconv.FormatInt(x, 10)
	case float32:
		return "f4:" + normFloat(float64(x))
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return fmt.Sprintf("f8:%v", x)
		}
		return "f8:" + normFloat(x)
	case pgtype.Numeric:
		return "num:" + formatPGNumericExact(x)
	case time.Time:
		return "ts:" + x.UTC().Format("2006-01-02T15:04:05.000000Z")
	default:
		return normPGValBase(v)
	}
}

// normMSValStrict preserves integer widths, exact decimal byte strings, and
// microsecond timestamps with UTC marker for strict oracle verification.
func normMSValStrict(v any) string {
	if v == nil {
		return sqlNullSentinel
	}
	switch x := v.(type) {
	case int16:
		return "i2:" + strconv.FormatInt(int64(x), 10)
	case int32:
		return "i4:" + strconv.FormatInt(int64(x), 10)
	case int64:
		return "i8:" + strconv.FormatInt(x, 10)
	case []byte:
		if len(x) > 0 {
			s := string(x)
			if ns, ok := normDecimalStr(s); ok {
				return "num:" + ns
			}
		}
		return fmt.Sprintf("0x%x", x)
	case time.Time:
		return "ts:" + x.UTC().Format("2006-01-02T15:04:05.000000Z")
	default:
		return normMSValBase(v)
	}
}

// buildReopenSnapshotSQLs returns deterministic ordered snapshots across all
// mutable worker tables so pre-restart and post-restart states can be compared.
func buildReopenSnapshotSQLs(workers int, isPG bool) []namedCheck {
	checks := make([]namedCheck, 0, workers)
	for w := 0; w < workers; w++ {
		if isPG {
			tbl := fmt.Sprintf("sp_pg_%d_mut", w)
			checks = append(checks, namedCheck{
				Name: tbl,
				SQL:  fmt.Sprintf("SELECT * FROM %s ORDER BY id ASC;", tbl),
			})
		} else {
			tbl := fmt.Sprintf("sp_ms_%d_mut", w)
			checks = append(checks, namedCheck{
				Name: tbl,
				SQL:  fmt.Sprintf("SELECT * FROM %s ORDER BY id ASC;", tbl),
			})
		}
	}
	return checks
}
