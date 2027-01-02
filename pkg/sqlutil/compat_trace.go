package sqlutil

import (
	"log"
	"strings"
	"sync"
	"sync/atomic"
)

// Canonical opt-in compatibility/translation fallback trace kinds (OBS-COMPAT-TRACE-1).
const (
	TraceAntlrFallback    = "antlr_fallback"
	TracePlpgsqlStub      = "plpgsql_stub"
	TracePGTriggerRewrite = "pg_trigger_rewrite"
	TraceDMLSlowFallback  = "dml_slow_fallback"
)

const maxCompatTraceDetailLen = 160

var (
	compatTraceEnabled atomic.Bool

	compatTraceAntlr     atomic.Int64
	compatTracePlpgsql   atomic.Int64
	compatTracePGTrigger atomic.Int64
	compatTraceDMLSlow   atomic.Int64

	compatTraceLoggerMu sync.RWMutex
	compatTraceLogger   func(kind, dialect, detail string)
)

// SetCompatTraceEnabled toggles opt-in compatibility/translation fallback tracing.
// When disabled (the default), RecordCompatTrace is a single atomic load no-op.
func SetCompatTraceEnabled(enabled bool) {
	compatTraceEnabled.Store(enabled)
}

// CompatTraceEnabled reports whether opt-in compatibility tracing is currently enabled.
func CompatTraceEnabled() bool {
	return compatTraceEnabled.Load()
}

// SetCompatTraceLogger overrides the log sink invoked when tracing is enabled.
// Passing nil restores the default standard log.Printf sink.
func SetCompatTraceLogger(fn func(kind, dialect, detail string)) {
	compatTraceLoggerMu.Lock()
	defer compatTraceLoggerMu.Unlock()
	compatTraceLogger = fn
}

// RecordCompatTrace increments the atomic counter for kind and emits a bounded diagnostic line
// when compat tracing is enabled.
func RecordCompatTrace(kind, dialect, detail string) {
	if !compatTraceEnabled.Load() {
		return
	}
	switch kind {
	case TraceAntlrFallback:
		compatTraceAntlr.Add(1)
	case TracePlpgsqlStub:
		compatTracePlpgsql.Add(1)
	case TracePGTriggerRewrite:
		compatTracePGTrigger.Add(1)
	case TraceDMLSlowFallback:
		compatTraceDMLSlow.Add(1)
	default:
		return
	}

	d := strings.Join(strings.Fields(detail), " ")
	if len(d) > maxCompatTraceDetailLen {
		d = d[:maxCompatTraceDetailLen] + "..."
	}

	compatTraceLoggerMu.RLock()
	fn := compatTraceLogger
	compatTraceLoggerMu.RUnlock()
	if fn != nil {
		fn(kind, dialect, d)
		return
	}
	log.Printf("[COMPAT-TRACE] kind=%s dialect=%s detail=%q", kind, dialect, d)
}

// CompatTraceSnapshot returns a point-in-time copy of all compatibility fallback counters.
func CompatTraceSnapshot() map[string]int64 {
	return map[string]int64{
		TraceAntlrFallback:    compatTraceAntlr.Load(),
		TracePlpgsqlStub:      compatTracePlpgsql.Load(),
		TracePGTriggerRewrite: compatTracePGTrigger.Load(),
		TraceDMLSlowFallback:  compatTraceDMLSlow.Load(),
	}
}

// ResetCompatTrace zeroes all compatibility fallback counters.
func ResetCompatTrace() {
	compatTraceAntlr.Store(0)
	compatTracePlpgsql.Store(0)
	compatTracePGTrigger.Store(0)
	compatTraceDMLSlow.Store(0)
}
