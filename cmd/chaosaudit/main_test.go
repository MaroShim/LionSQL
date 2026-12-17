package main

import (
	"context"
	"testing"
	"time"
)

func TestChaosAudit_MemEngine_Smoke(t *testing.T) {
	summaries, err := Run(context.Background(), Config{
		Engine:        "mem",
		Duration:      1500 * time.Millisecond,
		Workers:       4,
		AuditInterval: 400 * time.Millisecond,
		Seed:          12345,
		InitialRows:   50,
		Verbose:       false,
	})
	if err != nil {
		t.Fatalf("chaosaudit mem failed: %v", err)
	}
	if len(summaries) != 1 {
		t.Fatalf("expected 1 summary, got %d", len(summaries))
	}
	if summaries[0].OpsExecuted == 0 || summaries[0].AuditPasses == 0 {
		t.Fatalf("expected ops > 0 and audits > 0, got %+v", summaries[0])
	}
}

func TestChaosAudit_WiredTiger_Smoke(t *testing.T) {
	summaries, err := Run(context.Background(), Config{
		Engine:        "wiredtiger",
		Duration:      1500 * time.Millisecond,
		Workers:       4,
		AuditInterval: 400 * time.Millisecond,
		Seed:          12345,
		InitialRows:   50,
		Verbose:       false,
	})
	if err != nil {
		t.Fatalf("chaosaudit wiredtiger failed: %v", err)
	}
	if len(summaries) != 1 {
		t.Fatalf("expected 1 summary, got %d", len(summaries))
	}
	if summaries[0].OpsExecuted == 0 || summaries[0].AuditPasses == 0 {
		t.Fatalf("expected ops > 0 and audits > 0, got %+v", summaries[0])
	}
}
