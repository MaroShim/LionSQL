package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"lionsql/pkg/backup"
	"lionsql/pkg/config"
	"lionsql/pkg/engine"
	"lionsql/pkg/execution"
)

type execSQLReq struct {
	Query     string `json:"query"`
	SQL       string `json:"sql"`
	SessionID string `json:"session_id"`
	TimeoutMS int64  `json:"timeout_ms"`
	Format    string `json:"format"` // "envelope" (default), "array", "raw", "records"
}

func (s *Server) handleExecuteSQL(w http.ResponseWriter, r *http.Request) {
	var req execSQLReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	sqlStr := req.Query
	if strings.TrimSpace(sqlStr) == "" {
		sqlStr = req.SQL
	}

	sessID := strings.TrimSpace(req.SessionID)
	if sessID == "" {
		sessID = "default"
	} else if sessID != "default" && !strings.HasPrefix(sessID, "api-") {
		// Isolate REST API session IDs so HTTP callers cannot hijack active PGWire/TDS wire sessions.
		sessID = "api-" + sessID
	}

	reqCtx := r.Context()
	timeoutDur := time.Duration(0)
	if req.TimeoutMS > 0 {
		timeoutDur = time.Duration(req.TimeoutMS) * time.Millisecond
	} else if h := r.Header.Get("X-Query-Timeout"); h != "" {
		if d, err := parseTimeoutDuration(h); err == nil && d > 0 {
			timeoutDur = d
		}
	} else if q := r.URL.Query().Get("timeout_ms"); q != "" {
		if ms, err := strconv.ParseInt(q, 10, 64); err == nil && ms > 0 {
			timeoutDur = time.Duration(ms) * time.Millisecond
		}
	}

	if timeoutDur > 0 {
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithTimeout(reqCtx, timeoutDur)
		defer cancel()
	}

	result, err := s.ExecuteSessionSQLContext(reqCtx, sessID, sqlStr)
	if err != nil {
		if result != nil {
			writeJSON(w, http.StatusOK, result)
			return
		}
		writeJSON(w, http.StatusOK, &QueryResult{
			Success: false,
			Error:   err.Error(),
		})
		return
	}

	// Format resolution: query parameter takes precedence over request body
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = strings.ToLower(strings.TrimSpace(req.Format))
	}

	// If client requested pure array format, return only the rows array: [ { ... }, { ... } ]
	if format == "array" || format == "raw" || format == "records" {
		rows := result.Rows
		if rows == nil {
			rows = []map[string]any{}
		}
		writeJSON(w, http.StatusOK, rows)
		return
	}

	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleQueryCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		SessionID string `json:"session_id"`
		SPID      int    `json:"spid"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	canceled := false
	if req.SessionID != "" {
		canceled = s.CancelSessionQuery(req.SessionID)
	} else if req.SPID > 0 {
		canceled = s.CancelQueryBySPID(req.SPID)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success":  true,
		"canceled": canceled,
	})
}

func (s *Server) handleSessionReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		SessionID string `json:"session_id"`
		ResetTx   *bool  `json:"reset_tx"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if req.SessionID == "" {
		writeError(w, http.StatusBadRequest, errors.New("session_id is required"))
		return
	}
	resetTx := true
	if req.ResetTx != nil {
		resetTx = *req.ResetTx
	}
	if err := s.coordinator.ResetSession(req.SessionID, resetTx); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": fmt.Sprintf("session %s successfully reset", req.SessionID),
	})
}

func (s *Server) handleListActiveQueries(w http.ResponseWriter, r *http.Request) {
	active := s.GetActiveQueries()
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"queries": active,
		"total":   len(active),
	})
}

func formatUptime(sec float64) string {
	d := time.Duration(sec) * time.Second
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	s := int(d.Seconds()) % 60
	if h > 0 {
		return fmt.Sprintf("%dh %dm %ds", h, m, s)
	}
	if m > 0 {
		return fmt.Sprintf("%dm %ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}

func (s *Server) getCachedMemStats() (uint64, int) {
	s.memCache.mu.RLock()
	if time.Since(s.memCache.lastUpdate) < time.Second {
		alloc := s.memCache.allocBytes
		goroutines := s.memCache.goroutines
		s.memCache.mu.RUnlock()
		return alloc, goroutines
	}
	s.memCache.mu.RUnlock()

	s.memCache.mu.Lock()
	defer s.memCache.mu.Unlock()
	if time.Since(s.memCache.lastUpdate) < time.Second {
		return s.memCache.allocBytes, s.memCache.goroutines
	}

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	s.memCache.allocBytes = mem.Alloc
	s.memCache.goroutines = runtime.NumGoroutine()
	s.memCache.lastUpdate = time.Now()
	return s.memCache.allocBytes, s.memCache.goroutines
}

func (s *Server) handleOverviewStats(w http.ResponseWriter, r *http.Request) {
	uptimeSec := time.Since(s.startTime).Seconds()
	if uptimeSec < 1.0 {
		uptimeSec = 1.0
	}

	var totalTx int64
	var totalQueries int64
	if m := s.Metrics(); m != nil {
		totalTx = m.TransactionsTotal()
		totalQueries = m.QueriesTotal()
	}
	tps := float64(totalTx) / uptimeSec
	qps := float64(totalQueries) / uptimeSec

	tableCount := 0
	engineType := "In-Memory OCC"
	if s.engine != nil {
		engineType = s.engine.Type()
		if tbls, err := s.engine.ListTables(); err == nil {
			tableCount = len(tbls)
		}
	}

	activeSessions := 0
	if s.coordinator != nil {
		activeSessions = s.coordinator.SessionCount()
	}

	allocBytes, goroutines := s.getCachedMemStats()

	repRole := "standalone"
	if s.replication != nil {
		repRole = string(s.replication.Status().Role)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success":            true,
		"engine":             engineType,
		"version":            config.Version,
		"build_date":         config.BuildDate,
		"git_commit":         config.GitCommit,
		"uptime_seconds":     int64(uptimeSec),
		"uptime_formatted":   formatUptime(uptimeSec),
		"active_sessions":    activeSessions,
		"table_count":        tableCount,
		"total_transactions": totalTx,
		"total_queries":      totalQueries,
		"tps":                math.Round(tps*100) / 100,
		"qps":                math.Round(qps*100) / 100,
		"memory_alloc_bytes": allocBytes,
		"goroutines":         goroutines,
		"replication_role":   repRole,
		"client_connections": map[string]string{
			"pgwire": "localhost:5433",
			"tds":    "localhost:1433",
			"http":   "localhost:8090",
		},
	})
}

func (s *Server) buildPrometheusServerState() engine.PrometheusServerState {
	st := engine.PrometheusServerState{StartTime: s.startTime}
	st.ActiveConnections = s.coordinator.SessionCount()
	if s.engine != nil {
		engType := strings.ToLower(s.engine.Type())
		if strings.Contains(engType, "memory") {
			st.StorageEngine = "memengine"
		} else if strings.Contains(engType, "wiredtiger") {
			st.StorageEngine = "wiredtiger"
		} else {
			st.StorageEngine = engType
		}
		if tbls, err := s.engine.ListTables(); err == nil {
			st.TableCount = len(tbls)
		}
		st.ReplicationCurrentLSN = s.engine.CurrentLSN()
	}
	if s.planCache != nil {
		st.PlanCacheHits, st.PlanCacheMisses = s.planCache.Stats()
	}

	if memLimit := execution.GetGlobalMemoryLimit(); memLimit > 0 && memLimit < math.MaxInt64 {
		st.MemoryLimitBytes = memLimit
	}

	if s.coordinator != nil && s.coordinator.RowLockQueue() != nil {
		st.RowLockStats = s.coordinator.RowLockQueue().Stats()
	}

	if s.replication != nil {
		repStatus := s.replication.Status()
		st.ReplicationRole = string(repStatus.Role)
		if repStatus.CurrentLSN > 0 {
			st.ReplicationCurrentLSN = repStatus.CurrentLSN
		}
		var maxLag int64
		var maxLagMs int64
		for _, rep := range repStatus.Replicas {
			if rep.ReplicationLag > maxLag {
				maxLag = rep.ReplicationLag
			}
			if rep.LagMs > maxLagMs {
				maxLagMs = rep.LagMs
			}
		}
		st.ReplicationLagBytes = maxLag
		st.ReplicationLagMs = maxLagMs
	} else {
		st.ReplicationRole = "standalone"
	}

	return st
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if s.Metrics() == nil {
		http.Error(w, "metrics collector not initialized", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	st := s.buildPrometheusServerState()
	_, _ = w.Write([]byte(s.Metrics().FormatPrometheus(st)))
}

func (s *Server) handleOpenTelemetryMetrics(w http.ResponseWriter, r *http.Request) {
	if s.Metrics() == nil {
		http.Error(w, "metrics collector not initialized", http.StatusInternalServerError)
		return
	}
	st := s.buildPrometheusServerState()
	data, err := s.Metrics().FormatOpenTelemetry(st)
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to format opentelemetry metrics: %v", err), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleGetSlowQueries(w http.ResponseWriter, r *http.Request) {
	if s.SlowQueries() == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"threshold_ms": 0.0,
			"count":        0,
			"entries":      []SlowQueryEntry{},
		})
		return
	}
	limit := 50
	if lStr := r.URL.Query().Get("limit"); lStr != "" {
		if n, err := strconv.Atoi(lStr); err == nil && n > 0 {
			limit = n
		}
	}
	entries := s.SlowQueries().GetEntries(limit)
	writeJSON(w, http.StatusOK, map[string]any{
		"threshold_ms": float64(s.SlowQueries().Threshold().Microseconds()) / 1000.0,
		"count":        len(entries),
		"log_file":     s.SlowQueries().LogFilePath(),
		"entries":      entries,
	})
}

func (s *Server) handleSetSlowQueryThreshold(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ThresholdMS float64 `json:"threshold_ms"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if req.ThresholdMS <= 0 {
		writeError(w, http.StatusBadRequest, fmt.Errorf("threshold_ms must be greater than 0"))
		return
	}
	d := time.Duration(req.ThresholdMS * float64(time.Millisecond))
	s.SetSlowQueryThreshold(d)
	writeJSON(w, http.StatusOK, map[string]any{
		"success":      true,
		"threshold_ms": req.ThresholdMS,
	})
}

func (s *Server) handleGetPerfWizard(w http.ResponseWriter, r *http.Request) {
	dbName := strings.TrimSpace(r.URL.Query().Get("db"))
	writeJSON(w, http.StatusOK, s.coordinator.AnalyzePerfWizardForDB(dbName))
}

func (s *Server) handleResetPerfWizard(w http.ResponseWriter, r *http.Request) {
	s.coordinator.ResetPerfWizard()
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func isSafeWizardIdent(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

func (s *Server) handleApplyPerfWizardIndex(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Database  string `json:"database"`
		Table     string `json:"table"`
		Column    string `json:"column"`
		IndexName string `json:"index_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	tbl := strings.TrimSpace(req.Table)
	col := strings.TrimSpace(req.Column)
	idx := strings.TrimSpace(req.IndexName)
	if idx == "" {
		idx = fmt.Sprintf("idx_%s_%s", strings.ToLower(tbl), strings.ToLower(col))
	}
	if !isSafeWizardIdent(tbl) || !isSafeWizardIdent(col) || !isSafeWizardIdent(idx) {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid table, column, or index_name identifier"))
		return
	}
	ddl := fmt.Sprintf("CREATE INDEX %s ON %s(%s);", idx, tbl, col)
	if dbName := strings.TrimSpace(req.Database); dbName != "" {
		if !isSafeWizardIdent(dbName) {
			writeError(w, http.StatusBadRequest, fmt.Errorf("invalid database identifier"))
			return
		}
		sessID := fmt.Sprintf("api_perfwiz_%s_%d", dbName, time.Now().UnixNano())
		_, _ = s.coordinator.GetOrCreateSession(sessID)
		defer s.coordinator.CloseSession(sessID)
		if _, err := s.coordinator.ExecuteSessionSQL(sessID, "USE "+dbName+";"); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		if _, err := s.coordinator.ExecuteSessionSQL(sessID, ddl); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
	} else if _, err := s.ExecuteSQL(ddl); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"ddl":     ddl,
	})
}

func validateAdminFilePath(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if strings.ContainsRune(trimmed, '\x00') {
		return fmt.Errorf("invalid file path: contains NUL byte")
	}
	for _, seg := range strings.FieldsFunc(trimmed, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return fmt.Errorf("invalid file path %q: directory traversal ('..') is prohibited", raw)
		}
	}
	cleaned := filepath.Clean(trimmed)
	if info, err := os.Lstat(cleaned); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("invalid file path %q: symlinks are prohibited", raw)
	}
	if dir := filepath.Dir(cleaned); dir != "." && dir != "/" {
		if info, err := os.Lstat(dir); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("invalid file path %q: symlinks are prohibited", raw)
		}
	}
	return nil
}

func (s *Server) handleSetSlowQueryLogFile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FilePath string `json:"file_path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := validateAdminFilePath(req.FilePath); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.SetSlowQueryLogFile(req.FilePath); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":   true,
		"file_path": s.SlowQueries().LogFilePath(),
	})
}

func (s *Server) handleClearSlowQueries(w http.ResponseWriter, r *http.Request) {
	if s.SlowQueries() != nil {
		s.SlowQueries().Clear()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "slow queries cleared",
	})
}

func (s *Server) handleGetGeneralQueries(w http.ResponseWriter, r *http.Request) {
	if s.GeneralLog() == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled":  false,
			"count":    0,
			"log_file": "",
			"entries":  []GeneralLogEntry{},
		})
		return
	}
	limit := 50
	if lStr := r.URL.Query().Get("limit"); lStr != "" {
		if n, err := strconv.Atoi(lStr); err == nil && n > 0 {
			limit = n
		}
	}
	entries := s.GeneralLog().GetEntries(limit)
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":  s.GeneralLog().IsEnabled(),
		"count":    len(entries),
		"log_file": s.GeneralLog().LogFilePath(),
		"entries":  entries,
	})
}

func (s *Server) handleToggleGeneralLog(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.SetGeneralLogEnabled(req.Enabled)
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"enabled": req.Enabled,
	})
}

func (s *Server) handleSetGeneralLogFile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FilePath string `json:"file_path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := validateAdminFilePath(req.FilePath); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.SetGeneralLogFile(req.FilePath); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":   true,
		"file_path": s.GeneralLog().LogFilePath(),
	})
}

func (s *Server) handleClearGeneralQueries(w http.ResponseWriter, r *http.Request) {
	if s.GeneralLog() != nil {
		s.GeneralLog().Clear()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "general query log cleared",
	})
}

func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request) {
	// If GET, or download parameter requested, stream backup directly
	if r.Method == http.MethodGet || r.URL.Query().Get("download") == "true" || r.URL.Query().Get("download") == "1" {
		filename := fmt.Sprintf("lionsql-backup-%s.tar.gz", time.Now().Format("20060102-150405"))
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
		if _, err := backup.CreateBackup(w, s.engine, s.catalog); err != nil {
			log.Printf("[backup] stream backup error: %v", err)
		}
		return
	}

	// For POST, parse JSON body to see if a specific server target path is provided
	var req struct {
		Target string `json:"target"`
	}
	if strings.Contains(r.Header.Get("Content-Type"), "application/json") && r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}

	if strings.TrimSpace(req.Target) == "" {
		filename := fmt.Sprintf("lionsql-backup-%s.tar.gz", time.Now().Format("20060102-150405"))
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
		if _, err := backup.CreateBackup(w, s.engine, s.catalog); err != nil {
			log.Printf("[backup] stream backup error: %v", err)
		}
		return
	}

	if err := validateAdminFilePath(req.Target); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	manifest, err := backup.CreateBackupFile(req.Target, s.engine, s.catalog)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Errorf("backup failed: %w", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "success",
		"target":   req.Target,
		"manifest": manifest,
	})
}

func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	opts := backup.DefaultRestoreOptions()

	// 1. Multipart form file upload
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(256 * 1024 * 1024); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Errorf("failed to parse multipart form: %w", err))
			return
		}
		file, _, err := r.FormFile("backup")
		if err != nil {
			file, _, err = r.FormFile("file")
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Errorf("missing backup archive file (field 'backup' or 'file')"))
			return
		}
		defer func() { _ = file.Close() }()

		res, err := backup.RestoreBackup(file, s.engine, s.catalog, opts)
		if err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Errorf("restore failed: %w", err))
			return
		}

		if s.broker != nil {
			s.broker.Broadcast(RealtimeEvent{
				Action: ActionCreate,
				Table:  "*",
			})
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"status": "success",
			"result": res,
		})
		return
	}

	// 2. JSON request referencing server file path
	var req struct {
		Source       string `json:"source"`
		DropExisting *bool  `json:"drop_existing"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid json request: %w", err))
		return
	}
	if strings.TrimSpace(req.Source) == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("source file path is required"))
		return
	}
	if req.DropExisting != nil {
		opts.DropExisting = *req.DropExisting
	}

	if err := validateAdminFilePath(req.Source); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	res, err := backup.RestoreBackupFile(req.Source, s.engine, s.catalog, opts)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Errorf("restore failed: %w", err))
		return
	}

	if s.broker != nil {
		s.broker.Broadcast(RealtimeEvent{
			Action: ActionCreate,
			Table:  "*",
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status": "success",
		"result": res,
	})
}

// ConfigItem represents a runtime controllable configuration entry.
type ConfigItem struct {
	Key         string `json:"key"`
	Value       any    `json:"value"`
	Type        string `json:"type"`
	Description string `json:"description"`
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.URL.Query().Get("key"))

	items := []ConfigItem{
		{
			Key:         "tolerant_ddl",
			Value:       s.TolerantDDL(),
			Type:        "bool",
			Description: "EMERGENCY USE ONLY: Volatile bootstrap hatch for irregular third-party DDLs (auto-resets to strict on reboot)",
		},
	}

	if key != "" {
		for _, it := range items {
			if strings.EqualFold(it.Key, key) {
				writeJSON(w, http.StatusOK, it)
				return
			}
		}
		writeError(w, http.StatusNotFound, fmt.Errorf("unknown config key: %q", key))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"configs": items,
	})
}

func (s *Server) handleSetConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key   string `json:"key"`
		Value any    `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid json payload: %w", err))
		return
	}

	key := strings.ToLower(strings.TrimSpace(req.Key))
	switch key {
	case "tolerant_ddl":
		valStr := fmt.Sprintf("%v", req.Value)
		valLower := strings.ToLower(strings.TrimSpace(valStr))
		var enabled bool
		switch valLower {
		case "1", "true", "yes", "on":
			enabled = true
		case "0", "false", "no", "off":
			enabled = false
		default:
			writeError(w, http.StatusBadRequest, fmt.Errorf("invalid boolean value %q for tolerant_ddl (use on/off or true/false)", valStr))
			return
		}
		s.SetTolerantDDL(enabled)
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"key":     "tolerant_ddl",
			"value":   enabled,
		})
	default:
		writeError(w, http.StatusNotFound, fmt.Errorf("unknown or read-only config key: %q", req.Key))
	}
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
