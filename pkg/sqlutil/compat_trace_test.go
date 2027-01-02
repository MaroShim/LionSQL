package sqlutil

import (
	"strings"
	"sync"
	"testing"
)

func TestCompatTrace_DisabledIsNoOp(t *testing.T) {
	prev := CompatTraceEnabled()
	defer func() {
		SetCompatTraceEnabled(prev)
		SetCompatTraceLogger(nil)
		ResetCompatTrace()
	}()

	SetCompatTraceEnabled(false)
	ResetCompatTrace()
	called := false
	SetCompatTraceLogger(func(kind, dialect, detail string) {
		called = true
	})

	RecordCompatTrace(TraceAntlrFallback, "tsql", "CREATE PROC p AS ...")
	RecordCompatTrace(TracePlpgsqlStub, "postgres", "CREATE FUNCTION f() ...")
	RecordCompatTrace(TracePGTriggerRewrite, "postgres", "CREATE TRIGGER t ...")
	RecordCompatTrace(TraceDMLSlowFallback, "postgres", "UPDATE t SET x=1")

	if called {
		t.Fatal("expected logger not to be called when compat trace is disabled")
	}
	snap := CompatTraceSnapshot()
	for k, v := range snap {
		if v != 0 {
			t.Fatalf("expected counter %s=0 when disabled, got %d", k, v)
		}
	}
}

func TestCompatTrace_RecordsCountsAndTruncatesDetail(t *testing.T) {
	prev := CompatTraceEnabled()
	defer func() {
		SetCompatTraceEnabled(prev)
		SetCompatTraceLogger(nil)
		ResetCompatTrace()
	}()

	SetCompatTraceEnabled(true)
	ResetCompatTrace()

	var mu sync.Mutex
	var events []string
	SetCompatTraceLogger(func(kind, dialect, detail string) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, kind+"|"+dialect+"|"+detail)
	})

	longDetail := strings.Repeat("A", 300)
	RecordCompatTrace(TraceAntlrFallback, "tsql", longDetail)
	RecordCompatTrace(TracePlpgsqlStub, "postgres", "fn_docmost")
	RecordCompatTrace(TracePGTriggerRewrite, "postgres", "trg_audit")
	RecordCompatTrace(TraceDMLSlowFallback, "postgres", "UPDATE t FROM u")
	RecordCompatTrace("unknown_kind", "tsql", "ignored")

	snap := CompatTraceSnapshot()
	for _, k := range []string{TraceAntlrFallback, TracePlpgsqlStub, TracePGTriggerRewrite, TraceDMLSlowFallback} {
		if snap[k] != 1 {
			t.Fatalf("expected %s=1, got %d", k, snap[k])
		}
	}
	if len(events) != 4 {
		t.Fatalf("expected 4 trace events, got %d: %v", len(events), events)
	}
	if !strings.HasSuffix(events[0], "...") || len(events[0]) > maxCompatTraceDetailLen+32 {
		t.Fatalf("expected truncated detail for long input, got len=%d", len(events[0]))
	}

	ResetCompatTrace()
	for k, v := range CompatTraceSnapshot() {
		if v != 0 {
			t.Fatalf("expected %s=0 after reset, got %d", k, v)
		}
	}
}
