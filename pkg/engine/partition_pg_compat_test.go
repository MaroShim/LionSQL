package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestPGDeclarativePartitionCompat(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, Config{})
	defer coord.Close()

	// 1. CREATE TABLE ... PARTITION BY RANGE (created_at) -> auto-maps TIMESTAMP to TOYYYYMM(created_at)
	if _, err := coord.ExecuteSQL(`CREATE TABLE audit_logs (id BIGINT PRIMARY KEY, created_at TIMESTAMP, msg VARCHAR(64)) PARTITION BY RANGE (created_at)`); err != nil {
		t.Fatalf("CREATE TABLE PARTITION BY RANGE failed: %v", err)
	}
	sch, err := eng.GetTable("audit_logs")
	if err != nil {
		t.Fatalf("GetTable(audit_logs) failed: %v", err)
	}
	if !sch.IsPartitioned() || sch.Partition.Func != "TOYYYYMM" {
		t.Fatalf("expected TOYYYYMM partition mapping for TIMESTAMP RANGE, got %+v", sch.Partition)
	}

	// 2. CREATE TABLE ... PARTITION OF ... (Tolerant No-op)
	if _, err := coord.ExecuteSQL(`CREATE TABLE audit_logs_2026_12 PARTITION OF audit_logs FOR VALUES FROM ('2026-12-01') TO ('2027-01-01')`); err != nil {
		t.Fatalf("CREATE TABLE PARTITION OF FOR VALUES failed: %v", err)
	}
	if _, err := coord.ExecuteSQL(`CREATE TABLE IF NOT EXISTS audit_logs_default PARTITION OF audit_logs DEFAULT`); err != nil {
		t.Fatalf("CREATE TABLE PARTITION OF DEFAULT failed: %v", err)
	}

	// Missing parent must fail unless IF NOT EXISTS
	if _, err := coord.ExecuteSQL(`CREATE TABLE orphan_p PARTITION OF missing_parent DEFAULT`); err == nil {
		t.Fatalf("expected error for PARTITION OF missing parent")
	}

	// 3. Inserts land in auto-rolling partition '202612' and can be pruned/dropped
	if _, err := coord.ExecuteSQL(`INSERT INTO audit_logs (id, created_at, msg) VALUES (1, '2026-12-10 12:00:00', 'ok')`); err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}
	parts, err := eng.GetPartitions("audit_logs")
	if err != nil {
		t.Fatalf("GetPartitions failed: %v", err)
	}
	if len(parts) != 1 || parts[0].Name != "202612" || parts[0].RowCount != 1 {
		t.Fatalf("unexpected partitions: %+v", parts)
	}
	if _, err := coord.ExecuteSQL(`ALTER TABLE audit_logs DROP PARTITION '202612'`); err != nil {
		t.Fatalf("DROP PARTITION failed: %v", err)
	}

	// 4. PARTITION BY LIST (region) -> maps to COLUMN
	if _, err := coord.ExecuteSQL(`CREATE TABLE regional_sales (id BIGINT PRIMARY KEY, region VARCHAR(16)) PARTITION BY LIST (region)`); err != nil {
		t.Fatalf("CREATE TABLE PARTITION BY LIST failed: %v", err)
	}
	regSch, err := eng.GetTable("regional_sales")
	if err != nil {
		t.Fatalf("GetTable(regional_sales) failed: %v", err)
	}
	if !regSch.IsPartitioned() || regSch.Partition.Func != "COLUMN" || regSch.Partition.Column != "region" {
		t.Fatalf("expected COLUMN partition mapping for LIST, got %+v", regSch.Partition)
	}
	if _, err := coord.ExecuteSQL(`CREATE TABLE regional_sales_kr PARTITION OF regional_sales FOR VALUES IN ('KR')`); err != nil {
		t.Fatalf("CREATE TABLE PARTITION OF FOR VALUES IN failed: %v", err)
	}
}
