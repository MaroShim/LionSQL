package proc

import (
	"testing"
	"time"

	"lionsql/pkg/storage"
)

func TestCoverageBoost_Proc_HelpersAndMetadata(t *testing.T) {
	if got := FormatIdentPath("db.dbo.users"); got == "" {
		t.Fatalf("FormatIdentPath: got empty")
	}
	if got := FormatIdentPath(""); got != "" {
		t.Fatalf("FormatIdentPath(empty): got %q", got)
	}

	// Bytecode cache getters/setters & String() helpers.
	rq := &RelQueryData{SQL: "SELECT 1"}
	rq.SetCachedQueryInfo("qi")
	if rq.GetCachedQueryInfo() != "qi" {
		t.Fatalf("cached query info mismatch")
	}
	rq.SetCachedPlan("plan")
	if rq.GetCachedPlan() != "plan" {
		t.Fatalf("cached plan mismatch")
	}
	for _, op := range []OpCode{OpLoadConst, OpLoadVar, OpStoreVar, OpAdd, OpSub, OpMul, OpDiv, OpMod, OpJump, OpJumpIfFalse, OpReturn} {
		if op.String() == "" {
			t.Fatalf("empty opcode string for %d", op)
		}
	}

	prog, err := Compile("CREATE PROCEDURE sp_cov_expr AS BEGIN DECLARE @a INT = 1; IF @a = 1 SELECT @a + 1; END")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if dis := prog.Disassemble(); dis == "" {
		t.Fatalf("expected non-empty disassemble output")
	}

	// Builtin sys helpers.
	for _, v := range []storage.Value{
		storage.IntValue(1),
		storage.StringValue("hi"),
		storage.BoolValue(true),
		storage.FloatValue(1.5),
		storage.NullValue(storage.TypeInt),
	} {
		if pgTypeOfValue(v) == "" {
			t.Fatalf("empty pgTypeOfValue(%v)", v)
		}
	}
	if got := formatPgTypeOID(storage.IntValue(23), storage.IntValue(-1)); got == "" {
		t.Fatalf("empty formatPgTypeOID")
	}

	// Truthiness.
	for _, tc := range []struct {
		v    storage.Value
		want bool
	}{
		{storage.NullValue(storage.TypeInt), false},
		{storage.BoolValue(true), true},
		{storage.BoolValue(false), false},
		{storage.IntValue(0), false},
		{storage.IntValue(5), true},
		{storage.FloatValue(0), false},
		{storage.FloatValue(1.2), true},
		{storage.StringValue(""), false},
		{storage.StringValue("ok"), true},
	} {
		if got := isTruthyValue(tc.v); got != tc.want {
			t.Fatalf("isTruthyValue(%v): got %v want %v", tc.v, got, tc.want)
		}
	}

	// DateTime style formatting & parsing.
	ts := time.Date(2026, 3, 14, 9, 26, 53, 0, time.UTC)
	for _, style := range []int{101, 103, 112, 120, 121, 126} {
		s, err := formatDateTimeByStyleChecked(ts, style)
		if err != nil || s == "" {
			t.Fatalf("formatDateTimeByStyleChecked(%d): s=%q err=%v", style, s, err)
		}
		if _, pErr := parseDateTimeByStyle(s, style); pErr != nil {
			t.Fatalf("parseDateTimeByStyle(%q, %d) failed: %v", s, style, pErr)
		}
	}
}

func TestCoverageBoost_Proc_IntervalAndDateBuiltins(t *testing.T) {
	ts := time.Date(2026, 6, 15, 10, 30, 0, 0, time.UTC)
	for _, unit := range []string{"year", "month", "day", "hour", "minute", "second"} {
		_, _ = ApplyIntervalArithmetic(storage.DateTimeValue(ts), "1 "+unit, TokenPlus)
	}
	origin := time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
	if got := evalDateBucket("day", 1, ts, origin, false); got.IsZero() {
		t.Fatalf("evalDateBucket returned zero time")
	}
	for _, part := range []string{"year", "month", "day", "weekday", "hour", "minute", "second"} {
		if got := evalDateName(part, ts); got.IsNull {
			t.Fatalf("evalDateName(%s) returned NULL", part)
		}
	}
}
