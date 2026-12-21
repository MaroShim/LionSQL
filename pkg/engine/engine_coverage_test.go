package engine

import (
	"path/filepath"
	"testing"
	"time"

	"lionsql/pkg/catalog"
	"lionsql/pkg/planner"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestEngine_CoordinatorHelpersAndGeneralLog_Coverage(t *testing.T) {
	eng := memengine.New()
	defer func() { _ = eng.Close() }()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer func() { _ = coord.Close() }()

	// 1. Boundary normalizers
	normSch := &storage.TableSchema{
		Name: "users",
		Columns: []storage.Column{
			{Name: "UserID", Type: storage.TypeInt},
			{Name: "Name", Type: storage.TypeVarChar},
		},
	}
	normMap := NormalizeMapKeys(normSch, map[string]any{"userid": 1, "NAME": "alice"})
	if normMap["UserID"] != 1 || normMap["Name"] != "alice" {
		t.Fatalf("NormalizeMapKeys mismatch: %+v", normMap)
	}
	if got := NormalizeIdentifier(normSch, "userid"); got != "UserID" {
		t.Fatalf("expected NormalizeIdentifier='UserID', got %q", got)
	}

	// 2. Coordinator getters/setters
	coord.SetMaxConflictSpinRetries(5)
	if got := coord.MaxConflictSpinRetries(); got != 5 {
		t.Fatalf("expected MaxConflictSpinRetries=5, got %d", got)
	}
	if coord.StorageEngine() != eng {
		t.Fatalf("expected StorageEngine() to match eng")
	}
	_ = coord.RowLockQueue()
	if coord.PlanCache() == nil {
		t.Fatalf("expected non-nil PlanCache()")
	}
	coord.SetPoolConfig(PoolConfig{MaxWorkers: 4})
	_ = coord.IsAuthEnabled()
	_ = coord.ReplicationManager()
	coord.SetDefaultWorkMem(32 * 1024 * 1024)
	_ = coord.AutoAnalyzer()
	coord.SetDialectPreference("postgresql")
	if got := coord.DialectPreference(); got != "postgresql" {
		t.Fatalf("expected DialectPreference=postgresql, got %q", got)
	}

	// 3. Session helpers
	if _, err := coord.ExecuteSessionSQL("s_cov", "CREATE TABLE t_eng_cov (id INT PRIMARY KEY);"); err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	if sch, err := coord.GetTableForSession("s_cov", "t_eng_cov"); err != nil || sch == nil {
		t.Fatalf("GetTableForSession failed: sch=%v err=%v", sch, err)
	}
	_ = coord.GetSessionTxStatus("s_cov")
	coord.CancelSessionQuery("s_cov")
	coord.CancelQueryBySPID(999999)
	coord.DiscardSessionTempTables("s_cov")

	// 4. GeneralLogger
	logPath := filepath.Join(t.TempDir(), "general.log")
	gl := NewGeneralLogger(false)
	if gl.IsEnabled() {
		t.Fatalf("expected general log disabled initially")
	}
	if err := gl.SetLogFile(logPath); err != nil {
		t.Fatalf("SetLogFile failed: %v", err)
	}
	gl.SetEnabled(true)
	if !gl.IsEnabled() || gl.LogFilePath() != logPath {
		t.Fatalf("expected enabled general log at %q, got enabled=%v path=%q", logPath, gl.IsEnabled(), gl.LogFilePath())
	}
	gl.Record("s_cov", "SELECT 1", 10, 1, nil)
	if entries := gl.GetEntries(10); len(entries) != 1 {
		t.Fatalf("expected 1 general log entry, got %d", len(entries))
	}
	gl.Clear()
	_ = gl.Close()

	// 5. DBCC commands + evaluator/TTL helpers
	if _, err := coord.ExecuteSQL("CREATE TABLE t_dbcc_cov (id INT IDENTITY(1,1) PRIMARY KEY, name VARCHAR(20));"); err != nil {
		t.Fatalf("CREATE TABLE t_dbcc_cov failed: %v", err)
	}
	if _, err := coord.ExecuteSQL("INSERT INTO t_dbcc_cov (name) VALUES ('a'), ('b');"); err != nil {
		t.Fatalf("INSERT t_dbcc_cov failed: %v", err)
	}
	for _, dbccSQL := range []string{
		"DBCC PERSISTENCE;",
		"DBCC ENGINE;",
		"DBCC USEROPTIONS;",
		"DBCC CHECKTABLE ('t_dbcc_cov');",
		"DBCC CHECKDB;",
		"DBCC SHRINKDATABASE ('master');",
		"DBCC SHRINKFILE ('master');",
	} {
		if _, err := coord.ExecuteSQL(dbccSQL); err != nil {
			t.Errorf("%q failed: %v", dbccSQL, err)
		}
	}
	if _, err := coord.ExecuteSQL("DBCC FREEPROCCACHE;"); err == nil {
		t.Errorf("expected unsupported DBCC command to return error")
	}

	if v, ok := resolveOperand("42", storage.Record{}); !ok || v.IVal != 42 {
		t.Fatalf("resolveOperand(42) failed: %+v/%v", v, ok)
	}
	if f, i, ok := toNumeric(storage.IntValue(7)); !ok || i != 7 || f != 7 {
		t.Fatalf("toNumeric(7) failed: %v/%d/%v", f, i, ok)
	}
	past := time.Now().UTC().Add(-time.Hour)
	if !isRecordExpired(storage.Record{"exp": storage.DateTimeValue(past)}, "exp", time.Now().UTC()) {
		t.Fatalf("expected past TTL record to be expired")
	}

	// 6. coerceAnyToDataType, ConvertValue, ToNumeric, ReturnStatusFromValue
	for _, dt := range []storage.DataType{
		storage.TypeInt, storage.TypeFloat, storage.TypeReal, storage.TypeBool,
		storage.TypeVarChar, storage.TypeDecimal, storage.TypeDate, storage.TypeDateTime,
		storage.TypeTime, storage.TypeUUID, storage.TypeJSON,
	} {
		_, _ = coerceAnyToDataType("1", dt)
	}
	_, _ = coerceAnyToDataType(int64(5), storage.TypeInt)
	_, _ = coerceAnyToDataType(float64(5.5), storage.TypeFloat)
	_, _ = coerceAnyToDataType(true, storage.TypeBool)
	_, _ = coerceAnyToDataType([]byte{1, 2}, storage.TypeBinary)

	_ = ConvertValue(storage.IntValue(42), storage.TypeInt)
	_ = ConvertValue(storage.StringValue("3.14"), storage.TypeFloat)
	_ = ConvertValue(storage.StringValue("true"), storage.TypeBool)
	_ = ConvertValue(storage.IntValue(1), storage.TypeVarChar)
	_ = ConvertValue(storage.StringValue("12.34"), storage.TypeDecimal)

	_, _, _ = ToNumeric(storage.FloatValue(1.5))
	_, _, _ = ToNumeric(storage.StringValue("99"))
	_, _, _ = ToNumeric(storage.DecimalValue("12.3"))

	_ = ReturnStatusFromValue(int64(7))
	_ = ReturnStatusFromValue(storage.IntValue(8))
	_ = ReturnStatusFromValue("9")
	_ = ReturnStatusFromValue(nil)

	// 7. Metrics, Session helpers, PreparedPlan helpers
	m := coord.Metrics()
	m.RecordConflict()
	_ = m.TransactionsTotal()
	_ = m.QueriesTotal()

	cs, _ := coord.GetOrCreateSession("s_cov")
	cs.SetIsolation(cs.Isolation())
	_ = cs.TempTablePhysicalNames()
	_ = cs.TranCountVal()
	_ = cs.ActiveTx()
	cs.SetArithAbort(false)

	for _, tier := range []PreparedPlanTier{PlanTierFallback, PlanTierPointLookup, PlanTierVDBE, PlanTierSelect, PlanTierDML, PlanTierLinearCTE} {
		if tier.String() == "" {
			t.Errorf("PreparedPlanTier.String() empty")
		}
	}
	_ = coord.PrepareQueryPlanForSession("s_cov", "SELECT id FROM t_dbcc_cov WHERE id = $1", DialectPostgres)
	pn := &planner.PlanNode{
		Type:     planner.NodeSort,
		Children: []*planner.PlanNode{{Type: planner.NodeGather}},
	}
	if !planHasNodeType(pn, planner.NodeGather) || !planUsesParallelGather(pn) {
		t.Fatalf("expected planHasNodeType and planUsesParallelGather to detect NodeGather")
	}

	// 8. UNPIVOT, PIVOT (AVG/MIN/MAX/COUNT), FOR JSON PATH/AUTO
	if _, err := coord.ExecuteSQL("CREATE TABLE t_piv_cov (id INT PRIMARY KEY, dept VARCHAR(20), q1 INT, q2 INT);"); err != nil {
		t.Fatalf("CREATE TABLE t_piv_cov failed: %v", err)
	}
	if _, err := coord.ExecuteSQL("INSERT INTO t_piv_cov VALUES (1, 'eng', 10, 20), (2, 'ops', 30, 40);"); err != nil {
		t.Fatalf("INSERT t_piv_cov failed: %v", err)
	}
	unpivRes, err := coord.ExecuteSQL("SELECT id, dept, quarter, sales FROM t_piv_cov UNPIVOT (sales FOR quarter IN (q1, q2)) AS u;")
	if err != nil || len(unpivRes.Rows) != 4 {
		t.Fatalf("UNPIVOT failed: rows=%v err=%v", unpivRes, err)
	}
	for _, fn := range []string{"SUM", "AVG", "MIN", "MAX", "COUNT"} {
		if _, err := coord.ExecuteSQL("SELECT dept, [eng], [ops] FROM (SELECT dept, q1 FROM t_piv_cov) src PIVOT (" + fn + "(q1) FOR dept IN ([eng], [ops])) p;"); err != nil {
			t.Errorf("PIVOT %s failed: %v", fn, err)
		}
	}
	if _, err := coord.ExecuteSQL("SELECT id, dept FROM t_piv_cov FOR JSON PATH, ROOT('items'), INCLUDE_NULL_VALUES;"); err != nil {
		t.Errorf("FOR JSON PATH failed: %v", err)
	}
	if _, err := coord.ExecuteSQL("SELECT id, dept FROM t_piv_cov FOR JSON AUTO;"); err != nil {
		t.Errorf("FOR JSON AUTO failed: %v", err)
	}

	// 9. Synonym DDL/Query + evalSimpleRowWhere/anyToFloat/compareAny
	if _, err := coord.ExecuteSQL("CREATE SYNONYM syn_eng_cov FOR t_piv_cov;"); err != nil {
		t.Errorf("CREATE SYNONYM failed: %v", err)
	}
	if _, err := coord.ExecuteSQL("SELECT id FROM syn_eng_cov;"); err != nil {
		t.Errorf("SELECT FROM synonym failed: %v", err)
	}
	if _, err := coord.ExecuteSQL("DROP SYNONYM syn_eng_cov;"); err != nil {
		t.Errorf("DROP SYNONYM failed: %v", err)
	}
	if _, err := coord.ExecuteSQL("SELECT id, dept, quarter, sales FROM t_piv_cov UNPIVOT (sales FOR quarter IN (q1, q2)) AS u WHERE sales >= 20 ORDER BY sales DESC;"); err != nil {
		t.Errorf("UNPIVOT WHERE/ORDER BY failed: %v", err)
	}
	if anyToFloat(int64(3)) != 3.0 || anyToFloat("4.5") != 4.5 {
		t.Errorf("anyToFloat mismatch")
	}
	if compareAny(int64(2), int64(1)) <= 0 || compareAny("a", "b") >= 0 {
		t.Errorf("compareAny mismatch")
	}

	// 10. Sequence & View DDL SQL paths
	for _, ddl := range []string{
		"CREATE SEQUENCE seq_eng_cov START WITH 10 INCREMENT BY 5;",
		"SELECT NEXT VALUE FOR seq_eng_cov;",
		"ALTER SEQUENCE seq_eng_cov RESTART WITH 100;",
		"DROP SEQUENCE seq_eng_cov;",
		"CREATE VIEW v_eng_cov AS SELECT id, dept FROM t_piv_cov;",
		"ALTER VIEW v_eng_cov AS SELECT id FROM t_piv_cov;",
		"SELECT * FROM v_eng_cov;",
		"DROP VIEW v_eng_cov;",
		"EXPLAIN SELECT id, dept FROM t_piv_cov WHERE id = 1;",
		"EXPLAIN ANALYZE SELECT id, dept FROM t_piv_cov ORDER BY id DESC;",
		"EXEC sp_add_job @job_name = 'job_cov';",
		"EXEC sp_delete_job @job_name = 'job_cov';",
	} {
		if _, err := coord.ExecuteSQL(ddl); err != nil {
			t.Errorf("%q failed: %v", ddl, err)
		}
	}
}
