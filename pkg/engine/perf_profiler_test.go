package engine

import (
	"fmt"
	"testing"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestPerfProfiler_NormalizeSQL_ZeroRegex(t *testing.T) {
	q1 := "SELECT id, name FROM users WHERE org_id = 42 AND status = 'active' AND score > 99.5;"
	q2 := "SELECT id, name FROM users WHERE org_id = 777 AND status = 'pending' AND score > 10.0;"

	fp1 := NormalizeSQLFingerprint(q1)
	fp2 := NormalizeSQLFingerprint(q2)
	if fp1 != fp2 {
		t.Fatalf("expected identical fingerprints:\nfp1=%q\nfp2=%q", fp1, fp2)
	}
	if fp1 == "" || fp1 == q1 {
		t.Fatalf("expected normalized fingerprint with placeholders, got %q", fp1)
	}
}

func TestPerfProfiler_BoundedCapacityAndNPlusOneDetection(t *testing.T) {
	p := NewPerfProfiler()

	// Exceed maxFingerprints (512) to verify [RULE:BoundedBuffers]
	for i := 0; i < 650; i++ {
		p.RecordQuery("sess_cap", fmt.Sprintf("SELECT * FROM tbl_%d WHERE id = %d", i, i), time.Millisecond)
	}
	if got := p.FingerprintCount(); got > MaxPerfFingerprints {
		t.Fatalf("fingerprint count %d exceeded bound %d", got, MaxPerfFingerprints)
	}

	// Simulate N+1: 12 repeated identical-shape queries on one session within 2s
	for i := 0; i < 12; i++ {
		p.RecordQuery("sess_n1", fmt.Sprintf("SELECT id, title FROM posts WHERE author_id = %d", i+1), 2*time.Millisecond)
	}

	warnings := p.NPlusOneWarnings()
	if len(warnings) == 0 {
		t.Fatalf("expected at least 1 N+1 warning, got 0")
	}
	if warnings[0].SessionID != "sess_n1" || warnings[0].RepeatCount < 12 {
		t.Fatalf("unexpected N+1 warning: %+v", warnings[0])
	}
}

func TestCoordinator_AnalyzePerfWizard_RecommendsMissingIndex(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	if _, err := coord.ExecuteSQL("CREATE TABLE wizard_orders (id INT PRIMARY KEY, customer_id INT NOT NULL, total INT NOT NULL);"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	for i := 1; i <= 30; i++ {
		if _, err := coord.ExecuteSQL(fmt.Sprintf("INSERT INTO wizard_orders VALUES (%d, %d, %d);", i, i%5, i*10)); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}

	// Force slow threshold low or record N+1 queries filtering on non-indexed customer_id
	for i := 0; i < 12; i++ {
		if _, err := coord.ExecuteSessionSQL("wiz_sess", fmt.Sprintf("SELECT id, total FROM wizard_orders WHERE customer_id = %d;", i%5)); err != nil {
			t.Fatalf("select: %v", err)
		}
	}

	report := coord.AnalyzePerfWizard()
	if len(report.NPlusOneWarnings) == 0 {
		t.Fatalf("expected N+1 warning in wizard report, got 0")
	}
	if len(report.IndexRecommendations) == 0 {
		t.Fatalf("expected index recommendation for wizard_orders(customer_id), got 0")
	}
	rec := report.IndexRecommendations[0]
	if rec.Table != "wizard_orders" || rec.Column != "customer_id" {
		t.Fatalf("unexpected recommendation: %+v", rec)
	}

	// Apply recommended index and verify duplicate recommendation disappears
	if _, err := coord.ExecuteSQL(rec.DDL); err != nil {
		t.Fatalf("apply recommended DDL %q failed: %v", rec.DDL, err)
	}
	reportAfter := coord.AnalyzePerfWizard()
	for _, r := range reportAfter.IndexRecommendations {
		if r.Table == "wizard_orders" && r.Column == "customer_id" {
			t.Fatalf("expected recommendation for already-indexed column to disappear, still got %+v", r)
		}
	}
}

func TestCoordinator_AnalyzePerfWizard_AliasedColumnAndSetEnabled(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	if _, err := coord.ExecuteSQL("CREATE TABLE aliased_orders (id INT PRIMARY KEY, customer_id INT NOT NULL, total INT NOT NULL);"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	for i := 1; i <= 15; i++ {
		if _, err := coord.ExecuteSQL(fmt.Sprintf("INSERT INTO aliased_orders VALUES (%d, %d, %d);", i, i%4, i*10)); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}

	// Aliased WHERE column (o.customer_id) should still produce a recommendation
	for i := 0; i < 12; i++ {
		if _, err := coord.ExecuteSessionSQL("alias_sess", fmt.Sprintf("SELECT o.id, o.total FROM aliased_orders o WHERE o.customer_id = %d;", i%4)); err != nil {
			t.Fatalf("select: %v", err)
		}
	}

	report := coord.AnalyzePerfWizard()
	if len(report.IndexRecommendations) == 0 {
		t.Fatalf("expected index recommendation for aliased_orders(customer_id), got 0")
	}
	if report.IndexRecommendations[0].Column != "customer_id" {
		t.Fatalf("expected column customer_id, got %+v", report.IndexRecommendations[0])
	}

	// Verify SetEnabled(false) suppresses recording
	coord.ResetPerfWizard()
	coord.perfProfiler.SetEnabled(false)
	for i := 0; i < 12; i++ {
		_, _ = coord.ExecuteSessionSQL("alias_sess", fmt.Sprintf("SELECT o.id FROM aliased_orders o WHERE o.customer_id = %d;", i%4))
	}
	if got := coord.perfProfiler.FingerprintCount(); got != 0 {
		t.Fatalf("expected 0 fingerprints when profiler disabled, got %d", got)
	}
}
