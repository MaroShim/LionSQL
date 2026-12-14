package engine

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"lionsql/pkg/storage"
)

func TestMetrics_PrometheusAndOTLP_ObservabilityFields(t *testing.T) {
	mc := NewMetricsCollector()
	st := PrometheusServerState{
		StartTime:           time.Now().Add(-10 * time.Second),
		StorageEngine:       "wiredtiger",
		ReplicationRole:     "primary",
		ReplicationLagBytes: 128,
		ReplicationLagMs:    42,
		RowLockStats: storage.RowLockQueueStats{
			ActiveLocks:     2,
			ActiveWaiters:   1,
			AcquireTotal:    15,
			WaitTotal:       5,
			WaitTimeouts:    1,
			WaitMicrosTotal: 1200,
			HotMarksTotal:   7,
		},
	}

	prom := mc.FormatPrometheus(st)
	for _, expected := range []string{
		"lionsql_replication_lag_ms 42",
		"lionsql_rowlock_active_locks 2",
		"lionsql_rowlock_active_waiters 1",
		"lionsql_rowlock_acquire_total 15",
		"lionsql_rowlock_wait_total 5",
		"lionsql_rowlock_wait_timeouts_total 1",
		"lionsql_rowlock_wait_microseconds_total 1200",
		"lionsql_rowlock_hot_marks_total 7",
	} {
		if !strings.Contains(prom, expected) {
			t.Errorf("Prometheus output missing %q", expected)
		}
	}

	otlpRaw, err := mc.FormatOpenTelemetry(st)
	if err != nil {
		t.Fatalf("FormatOpenTelemetry failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(otlpRaw, &parsed); err != nil {
		t.Fatalf("FormatOpenTelemetry returned invalid JSON: %v", err)
	}
	otlpStr := string(otlpRaw)
	for _, expected := range []string{
		"lionsql.replication_lag_ms",
		"lionsql.rowlock_active_locks",
		"lionsql.rowlock_wait_total",
		"lionsql.rowlock_wait_microseconds_total",
	} {
		if !strings.Contains(otlpStr, expected) {
			t.Errorf("OTLP output missing %q", expected)
		}
	}
}
