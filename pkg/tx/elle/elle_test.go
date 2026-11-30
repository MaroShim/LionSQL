package elle

import (
	"testing"
	"time"
)

// TestElle_G1a_AbortedRead verifies detection of dirty reads from aborted transactions.
func TestElle_G1a_AbortedRead(t *testing.T) {
	h := NewHistory()
	now := time.Now()

	// T1: writes k1=100, then ABORTS
	h.Record(&TxRecord{
		TxID:      1,
		StartTime: now,
		EndTime:   now.Add(10 * time.Millisecond),
		Status:    TxAborted,
		Ops: []Operation{
			{Type: OpWrite, Key: "k1", Value: 100},
		},
	})

	// T2: reads k1=100, COMMITS
	h.Record(&TxRecord{
		TxID:      2,
		StartTime: now.Add(5 * time.Millisecond),
		EndTime:   now.Add(15 * time.Millisecond),
		Status:    TxCommitted,
		Ops: []Operation{
			{Type: OpRead, Key: "k1", Value: 100},
		},
	})

	rep := h.Analyze()
	if !rep.HasAnomalies() {
		t.Fatalf("Expected G1a (Aborted Read) anomaly, but got 0 anomalies")
	}

	foundG1a := false
	for _, a := range rep.Anomalies {
		if a.Code == "G1a" {
			foundG1a = true
			t.Logf("Correctly caught G1a: %s", a.Description)
		}
	}
	if !foundG1a {
		t.Fatalf("Expected G1a anomaly code, got: %v", rep.Anomalies)
	}
}

// TestElle_G1b_IntermediateRead verifies detection of reading uncommitted intermediate versions.
func TestElle_G1b_IntermediateRead(t *testing.T) {
	h := NewHistory()
	now := time.Now()

	// T1: writes k1=100, then overwrites k1=200 within same tx, COMMITS
	h.Record(&TxRecord{
		TxID:      1,
		StartTime: now,
		EndTime:   now.Add(20 * time.Millisecond),
		Status:    TxCommitted,
		Ops: []Operation{
			{Type: OpWrite, Key: "k1", Value: 100}, // intermediate
			{Type: OpWrite, Key: "k1", Value: 200}, // final
		},
	})

	// T2: reads intermediate k1=100, COMMITS
	h.Record(&TxRecord{
		TxID:      2,
		StartTime: now.Add(5 * time.Millisecond),
		EndTime:   now.Add(15 * time.Millisecond),
		Status:    TxCommitted,
		Ops: []Operation{
			{Type: OpRead, Key: "k1", Value: 100},
		},
	})

	rep := h.Analyze()
	if !rep.HasAnomalies() {
		t.Fatalf("Expected G1b (Intermediate Read) anomaly, but got 0 anomalies")
	}

	foundG1b := false
	for _, a := range rep.Anomalies {
		if a.Code == "G1b" {
			foundG1b = true
			t.Logf("Correctly caught G1b: %s", a.Description)
		}
	}
	if !foundG1b {
		t.Fatalf("Expected G1b anomaly code, got: %v", rep.Anomalies)
	}
}

// TestElle_G0_DirtyWriteCycle verifies detection of cyclic write-write dependencies.
func TestElle_G0_DirtyWriteCycle(t *testing.T) {
	h := NewHistory()
	now := time.Now()

	// T1: writes k1=10 (at t+0), writes k2=20 (at t+6)
	// T2: writes k2=21 (at t+1), writes k1=11 (at t+5)
	// Order on k1: 10 -> 11 (T1 -> T2)
	// Order on k2: 21 -> 20 (T2 -> T1)
	// Cycle: T1 --ww--> T2 --ww--> T1
	h.Record(&TxRecord{
		TxID:      1,
		StartTime: now,
		EndTime:   now.Add(20 * time.Millisecond),
		Status:    TxCommitted,
		Ops: []Operation{
			{Type: OpWrite, Key: "k1", Value: 10, Time: now},
			{Type: OpWrite, Key: "k2", Value: 20, Time: now.Add(6 * time.Millisecond)},
		},
	})

	h.Record(&TxRecord{
		TxID:      2,
		StartTime: now.Add(1 * time.Millisecond),
		EndTime:   now.Add(15 * time.Millisecond),
		Status:    TxCommitted,
		Ops: []Operation{
			{Type: OpWrite, Key: "k2", Value: 21, Time: now.Add(1 * time.Millisecond)},
			{Type: OpWrite, Key: "k1", Value: 11, Time: now.Add(5 * time.Millisecond)},
		},
	})

	rep := h.Analyze()
	if !rep.HasAnomalies() {
		t.Fatalf("Expected G0 (Dirty Write Cycle) anomaly, but got 0 anomalies")
	}

	foundG0 := false
	for _, a := range rep.Anomalies {
		if a.Code == "G0" {
			foundG0 = true
			t.Logf("Correctly caught G0: %s", a.Description)
		}
	}
	if !foundG0 {
		t.Fatalf("Expected G0 anomaly code, got: %v", rep.Anomalies)
	}
}

// TestElle_G1c_CircularInformationFlow verifies detection of cyclic read-from dependencies.
func TestElle_G1c_CircularInformationFlow(t *testing.T) {
	h := NewHistory()
	now := time.Now()

	// T1: writes k1=1, reads k2=2 (T2 -> T1)
	// T2: writes k2=2, reads k1=1 (T1 -> T2)
	// Cycle: T1 --wr--> T2 --wr--> T1
	h.Record(&TxRecord{
		TxID:      1,
		StartTime: now,
		EndTime:   now.Add(10 * time.Millisecond),
		Status:    TxCommitted,
		Ops: []Operation{
			{Type: OpWrite, Key: "k1", Value: 1},
			{Type: OpRead, Key: "k2", Value: 2},
		},
	})

	h.Record(&TxRecord{
		TxID:      2,
		StartTime: now,
		EndTime:   now.Add(10 * time.Millisecond),
		Status:    TxCommitted,
		Ops: []Operation{
			{Type: OpWrite, Key: "k2", Value: 2},
			{Type: OpRead, Key: "k1", Value: 1},
		},
	})

	rep := h.Analyze()
	if !rep.HasAnomalies() {
		t.Fatalf("Expected G1c (Circular Information Flow) anomaly, but got 0 anomalies")
	}

	foundG1c := false
	for _, a := range rep.Anomalies {
		if a.Code == "G1c" {
			foundG1c = true
			t.Logf("Correctly caught G1c: %s", a.Description)
		}
	}
	if !foundG1c {
		t.Fatalf("Expected G1c anomaly code, got: %v", rep.Anomalies)
	}
}

// TestElle_G2_WriteSkewAntiDependency verifies detection of anti-dependency cycles (Write Skew).
func TestElle_G2_WriteSkewAntiDependency(t *testing.T) {
	h := NewHistory()
	now := time.Now()

	// Classic Write Skew:
	// T1 reads initial k1=0, writes k2=21
	// T2 reads initial k2=0, writes k1=11
	// T1 read k1 before T2 wrote it -> T1 --rw--> T2
	// T2 read k2 before T1 wrote it -> T2 --rw--> T1
	// Cycle: T1 --rw--> T2 --rw--> T1
	h.Record(&TxRecord{
		TxID:      1,
		StartTime: now,
		EndTime:   now.Add(10 * time.Millisecond),
		Status:    TxCommitted,
		Ops: []Operation{
			{Type: OpRead, Key: "k1", Value: 0},
			{Type: OpWrite, Key: "k2", Value: 21},
		},
	})

	h.Record(&TxRecord{
		TxID:      2,
		StartTime: now,
		EndTime:   now.Add(15 * time.Millisecond),
		Status:    TxCommitted,
		Ops: []Operation{
			{Type: OpRead, Key: "k2", Value: 0},
			{Type: OpWrite, Key: "k1", Value: 11},
		},
	})

	rep := h.Analyze()
	if !rep.HasAnomalies() {
		t.Fatalf("Expected G2 (Write Skew) anomaly, but got 0 anomalies")
	}

	foundG2 := false
	for _, a := range rep.Anomalies {
		if a.Code == "G2" {
			foundG2 = true
			t.Logf("Correctly caught G2: %s", a.Description)
		}
	}
	if !foundG2 {
		t.Fatalf("Expected G2 anomaly code, got: %v", rep.Anomalies)
	}
}

// TestElle_StrictSerializable_Pass verifies clean histories pass with 0 anomalies.
func TestElle_StrictSerializable_Pass(t *testing.T) {
	h := NewHistory()
	now := time.Now()

	// Perfectly serial schedule: T1 -> T2 -> T3
	// T1 writes k1=1
	h.Record(&TxRecord{
		TxID:      1,
		StartTime: now,
		EndTime:   now.Add(5 * time.Millisecond),
		Status:    TxCommitted,
		Ops: []Operation{
			{Type: OpWrite, Key: "k1", Value: 1},
		},
	})

	// T2 reads k1=1, writes k2=2
	h.Record(&TxRecord{
		TxID:      2,
		StartTime: now.Add(6 * time.Millisecond),
		EndTime:   now.Add(10 * time.Millisecond),
		Status:    TxCommitted,
		Ops: []Operation{
			{Type: OpRead, Key: "k1", Value: 1},
			{Type: OpWrite, Key: "k2", Value: 2},
		},
	})

	// T3 reads k2=2
	h.Record(&TxRecord{
		TxID:      3,
		StartTime: now.Add(11 * time.Millisecond),
		EndTime:   now.Add(15 * time.Millisecond),
		Status:    TxCommitted,
		Ops: []Operation{
			{Type: OpRead, Key: "k2", Value: 2},
		},
	})

	rep := h.Analyze()
	if rep.HasAnomalies() {
		t.Fatalf("Expected 0 anomalies on serial execution, got: %s", rep.Summary())
	}
	t.Logf("Pass verified: %s", rep.Summary())
}
