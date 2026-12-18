package engine

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

const (
	// MaxPerfFingerprints bounds the in-memory normalized query fingerprint map ([RULE:BoundedBuffers]).
	MaxPerfFingerprints = 512
	// MaxPerfSessionWindowsPerShard bounds tracked per-session N+1 windows per shard ([RULE:BoundedBuffers]).
	MaxPerfSessionWindowsPerShard = 16
	// DefaultNPlusOneThreshold is the minimum repeated calls in a window to flag N+1.
	DefaultNPlusOneThreshold = 10
	// DefaultNPlusOneWindow is the sliding time window for N+1 burst detection.
	DefaultNPlusOneWindow = 2 * time.Second
	// perfShardCount shards session burst tracking to avoid a global mutex on hot SELECTs.
	perfShardCount = 16
	// perfFingerprintMinDur skips global fingerprint map locking for sub-500us OLTP queries unless N+1 triggers.
	perfFingerprintMinDur = 500 * time.Microsecond
)

// NPlusOneWarning describes a detected repeated-query burst pattern on a session.
type NPlusOneWarning struct {
	Fingerprint     string    `json:"fingerprint"`
	SampleQuery     string    `json:"sample_query"`
	SessionID       string    `json:"session_id"`
	RepeatCount     int       `json:"repeat_count"`
	TotalDurationMS float64   `json:"total_duration_ms"`
	LastSeen        time.Time `json:"last_seen"`
	Suggestion      string    `json:"suggestion"`
}

// IndexRecommendation describes a missing index inferred from SeqScan predicates.
type IndexRecommendation struct {
	Table       string  `json:"table"`
	Column      string  `json:"column"`
	IndexName   string  `json:"index_name"`
	DDL         string  `json:"ddl"`
	Reason      string  `json:"reason"`
	SampleQuery string  `json:"sample_query"`
	ImpactScore float64 `json:"impact_score"`
}

// PerfWizardSummary provides top-level counts for the Studio Performance Wizard.
type PerfWizardSummary struct {
	SlowQueryCount           int `json:"slow_query_count"`
	NPlusOneCount            int `json:"n_plus_one_count"`
	IndexRecommendationCount int `json:"index_recommendation_count"`
	TrackedFingerprints      int `json:"tracked_fingerprints"`
}

// PerfWizardReport is the payload returned to Web Studio's Performance Wizard.
type PerfWizardReport struct {
	Summary              PerfWizardSummary     `json:"summary"`
	SlowQueries          []SlowQueryEntry      `json:"slow_queries"`
	NPlusOneWarnings     []NPlusOneWarning     `json:"n_plus_one_warnings"`
	IndexRecommendations []IndexRecommendation `json:"index_recommendations"`
}

type fingerprintStats struct {
	fingerprint string
	sampleQuery string
	count       int64
	totalDurUS  int64
	lastSeen    time.Time
}

type sessionBurstState struct {
	fingerprint string
	sampleQuery string
	windowStart time.Time
	count       int
	totalDurUS  int64
	lastSeen    time.Time
}

type perfSessionShard struct {
	mu       sync.Mutex
	sessions map[string]*sessionBurstState
	nPlusOne map[string]NPlusOneWarning // key: sessionID + "|" + fingerprint
}

// PerfProfiler tracks bounded SQL fingerprints and sharded per-session N+1 query bursts.
type PerfProfiler struct {
	enabled      atomic.Bool
	fpMu         sync.Mutex
	fingerprints map[string]*fingerprintStats
	shards       [perfShardCount]perfSessionShard
}

// NewPerfProfiler creates an enabled, bounded PerfProfiler.
func NewPerfProfiler() *PerfProfiler {
	p := &PerfProfiler{
		fingerprints: make(map[string]*fingerprintStats, 64),
	}
	p.enabled.Store(true)
	for i := range p.shards {
		p.shards[i].sessions = make(map[string]*sessionBurstState, 8)
		p.shards[i].nPlusOne = make(map[string]NPlusOneWarning, 4)
	}
	return p
}

// SetEnabled toggles query profiling on or off without removing the profiler instance.
func (p *PerfProfiler) SetEnabled(enabled bool) {
	if p != nil {
		p.enabled.Store(enabled)
	}
}

// IsEnabled reports whether query profiling is active.
func (p *PerfProfiler) IsEnabled() bool {
	return p != nil && p.enabled.Load()
}

func perfShardIndex(sessionID string) int {
	var h uint32 = 2166136261
	for i := 0; i < len(sessionID); i++ {
		h ^= uint32(sessionID[i])
		h *= 16777619
	}
	return int(h & (perfShardCount - 1))
}

// NormalizeSQLFingerprint tokenizes SQL via proc.NewLexer and replaces literals
// with '?' placeholders without using regular expressions (Invariant 7).
func NormalizeSQLFingerprint(sqlText string) string {
	trimmed := strings.TrimSpace(sqlText)
	if trimmed == "" {
		return ""
	}
	lex := proc.NewLexer(trimmed)
	var b strings.Builder
	b.Grow(len(trimmed))
	first := true
	for {
		tok := lex.NextToken()
		if tok.Type == proc.TokenEOF {
			break
		}
		if !first {
			b.WriteByte(' ')
		}
		first = false
		switch tok.Type {
		case proc.TokenInt, proc.TokenFloat, proc.TokenString:
			b.WriteByte('?')
		default:
			b.WriteString(strings.ToUpper(tok.Literal))
		}
	}
	return b.String()
}

// RecordQuery records a completed SELECT query for fingerprint and N+1 burst tracking.
func (p *PerfProfiler) RecordQuery(sessionID, rawQuery string, dur time.Duration) {
	if p == nil || !p.enabled.Load() {
		return
	}
	if !sqlutil.HasPrefixKeyword(strings.TrimSpace(rawQuery), "SELECT") {
		return
	}
	fp := NormalizeSQLFingerprint(rawQuery)
	if fp == "" {
		return
	}

	now := time.Now()
	durUS := dur.Microseconds()
	sample := truncateForLog(strings.TrimSpace(rawQuery), 300)
	isBurst := false

	if sessionID != "" {
		sh := &p.shards[perfShardIndex(sessionID)]
		sh.mu.Lock()
		sb, ok := sh.sessions[sessionID]
		if !ok {
			if len(sh.sessions) >= MaxPerfSessionWindowsPerShard {
				evictOldestSessionLocked(sh.sessions)
			}
			sh.sessions[sessionID] = &sessionBurstState{
				fingerprint: fp,
				sampleQuery: sample,
				windowStart: now,
				count:       1,
				totalDurUS:  durUS,
				lastSeen:    now,
			}
		} else if sb.fingerprint == fp && now.Sub(sb.windowStart) <= DefaultNPlusOneWindow {
			sb.count++
			sb.totalDurUS += durUS
			sb.lastSeen = now
			if sb.count >= DefaultNPlusOneThreshold {
				isBurst = true
				key := sessionID + "|" + fp
				sh.nPlusOne[key] = NPlusOneWarning{
					Fingerprint:     fp,
					SampleQuery:     sb.sampleQuery,
					SessionID:       sessionID,
					RepeatCount:     sb.count,
					TotalDurationMS: float64(sb.totalDurUS) / 1000.0,
					LastSeen:        now,
					Suggestion:      "Consider replacing repeated single-row lookups with a JOIN or WHERE ... IN (...) batch query.",
				}
			}
		} else {
			sb.fingerprint = fp
			sb.sampleQuery = sample
			sb.windowStart = now
			sb.count = 1
			sb.totalDurUS = durUS
			sb.lastSeen = now
		}
		sh.mu.Unlock()
	}

	// Only acquire the global fingerprint lock when query duration is non-trivial or an N+1 burst was flagged.
	if dur < perfFingerprintMinDur && !isBurst {
		return
	}

	p.fpMu.Lock()
	if st, ok := p.fingerprints[fp]; ok {
		st.count++
		st.totalDurUS += durUS
		st.lastSeen = now
	} else {
		if len(p.fingerprints) >= MaxPerfFingerprints {
			evictOldestFingerprintLocked(p.fingerprints)
		}
		p.fingerprints[fp] = &fingerprintStats{
			fingerprint: fp,
			sampleQuery: sample,
			count:       1,
			totalDurUS:  durUS,
			lastSeen:    now,
		}
	}
	p.fpMu.Unlock()
}

func evictOldestFingerprintLocked(m map[string]*fingerprintStats) {
	var oldestKey string
	var oldestTime time.Time
	for k, v := range m {
		if oldestKey == "" || v.lastSeen.Before(oldestTime) {
			oldestKey = k
			oldestTime = v.lastSeen
		}
	}
	if oldestKey != "" {
		delete(m, oldestKey)
	}
}

func evictOldestSessionLocked(m map[string]*sessionBurstState) {
	var oldestKey string
	var oldestTime time.Time
	for k, v := range m {
		if oldestKey == "" || v.lastSeen.Before(oldestTime) {
			oldestKey = k
			oldestTime = v.lastSeen
		}
	}
	if oldestKey != "" {
		delete(m, oldestKey)
	}
}

// FingerprintCount returns the current number of tracked fingerprints.
func (p *PerfProfiler) FingerprintCount() int {
	if p == nil {
		return 0
	}
	p.fpMu.Lock()
	defer p.fpMu.Unlock()
	return len(p.fingerprints)
}

// NPlusOneWarnings returns detected N+1 warnings sorted by repeat count descending.
func (p *PerfProfiler) NPlusOneWarnings() []NPlusOneWarning {
	if p == nil {
		return nil
	}
	var out []NPlusOneWarning
	for i := range p.shards {
		sh := &p.shards[i]
		sh.mu.Lock()
		for _, w := range sh.nPlusOne {
			out = append(out, w)
		}
		sh.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RepeatCount != out[j].RepeatCount {
			return out[i].RepeatCount > out[j].RepeatCount
		}
		return out[i].LastSeen.After(out[j].LastSeen)
	})
	return out
}

// Reset clears all tracked fingerprints, burst windows, and N+1 warnings.
func (p *PerfProfiler) Reset() {
	if p == nil {
		return
	}
	p.fpMu.Lock()
	clear(p.fingerprints)
	p.fpMu.Unlock()
	for i := range p.shards {
		sh := &p.shards[i]
		sh.mu.Lock()
		clear(sh.sessions)
		clear(sh.nPlusOne)
		sh.mu.Unlock()
	}
}

func (p *PerfProfiler) topSampleQueries(limit int) []fingerprintStats {
	if p == nil {
		return nil
	}
	p.fpMu.Lock()
	out := make([]fingerprintStats, 0, len(p.fingerprints))
	for _, st := range p.fingerprints {
		out = append(out, *st)
	}
	p.fpMu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].totalDurUS != out[j].totalDurUS {
			return out[i].totalDurUS > out[j].totalDurUS
		}
		return out[i].count > out[j].count
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// ResetPerfWizard clears both slow query history and profiler state.
func (s *Coordinator) ResetPerfWizard() {
	if s.slowQueries != nil {
		s.slowQueries.Clear()
	}
	if s.perfProfiler != nil {
		s.perfProfiler.Reset()
	}
}

// AnalyzePerfWizard builds a Performance Wizard diagnostic report for the default database.
func (s *Coordinator) AnalyzePerfWizard() PerfWizardReport {
	return s.AnalyzePerfWizardForDB("")
}

// AnalyzePerfWizardForDB builds a Performance Wizard diagnostic report scoped to dbName
// (or the default database when dbName is empty).
func (s *Coordinator) AnalyzePerfWizardForDB(dbName string) PerfWizardReport {
	var report PerfWizardReport

	if s.slowQueries != nil {
		slows := s.slowQueries.GetEntries(MaxSlowQueryCapacity)
		sort.Slice(slows, func(i, j int) bool {
			return slows[i].DurationUS > slows[j].DurationUS
		})
		if len(slows) > 20 {
			slows = slows[:20]
		}
		report.SlowQueries = slows
	}

	if s.perfProfiler != nil {
		report.NPlusOneWarnings = s.perfProfiler.NPlusOneWarnings()
		report.Summary.TrackedFingerprints = s.perfProfiler.FingerprintCount()
	}

	report.IndexRecommendations = s.recommendIndexes(report.SlowQueries, dbName)
	report.Summary.SlowQueryCount = len(report.SlowQueries)
	report.Summary.NPlusOneCount = len(report.NPlusOneWarnings)
	report.Summary.IndexRecommendationCount = len(report.IndexRecommendations)
	return report
}

func (s *Coordinator) recommendIndexes(slows []SlowQueryEntry, dbName string) []IndexRecommendation {
	type candidateQuery struct {
		sql   string
		score float64
	}
	var candidates []candidateQuery
	for _, sq := range slows {
		candidates = append(candidates, candidateQuery{sql: sq.Query, score: sq.DurationMS})
	}
	if s.perfProfiler != nil {
		for _, w := range s.perfProfiler.NPlusOneWarnings() {
			candidates = append(candidates, candidateQuery{sql: w.SampleQuery, score: float64(w.RepeatCount) + w.TotalDurationMS})
		}
		for _, st := range s.perfProfiler.topSampleQueries(20) {
			candidates = append(candidates, candidateQuery{sql: st.sampleQuery, score: float64(st.totalDurUS) / 1000.0})
		}
	}

	var lookupCS *ClientSession
	if strings.TrimSpace(dbName) != "" {
		lookupCS = &ClientSession{Database: strings.TrimSpace(dbName)}
	}

	p := planner.NewPlanner()
	seen := make(map[string]bool)
	var recs []IndexRecommendation

	for _, cand := range candidates {
		qInfo, err := p.ParseSelect(cand.sql)
		if err != nil || qInfo == nil || qInfo.TableName == "" || qInfo.WhereClause == "" {
			continue
		}
		tblName := cleanIdentifier(qInfo.TableName)
		schema, err := s.getTable(lookupCS, tblName)
		if err != nil || schema == nil {
			continue
		}
		rowEst := int64(1000)
		if st, ok := s.catalog.GetTableStats(schema.Name); ok && st != nil && st.RowCount > 0 {
			rowEst = int64(st.RowCount)
		}
		plan := p.BuildPlan(qInfo, schema, rowEst)
		if plan == nil || !planUsesSeqScan(plan) {
			continue
		}

		cols := extractFilterIndexCandidateCols(qInfo.WhereClause)
		for _, colName := range cols {
			colDef, _, ok := schema.FindColumn(colName)
			if !ok || colDef.PrimaryKey || hasLeadingIndexOnColumn(schema, colDef.Name) {
				continue
			}
			key := strings.ToLower(schema.Name) + "." + strings.ToLower(colDef.Name)
			if seen[key] {
				continue
			}
			seen[key] = true

			idxName := fmt.Sprintf("idx_%s_%s", strings.ToLower(schema.Name), strings.ToLower(colDef.Name))
			ddl := fmt.Sprintf("CREATE INDEX %s ON %s(%s);", idxName, schema.Name, colDef.Name)
			recs = append(recs, IndexRecommendation{
				Table:       schema.Name,
				Column:      colDef.Name,
				IndexName:   idxName,
				DDL:         ddl,
				Reason:      fmt.Sprintf("Query uses SeqScan with filter on unindexed column %q", colDef.Name),
				SampleQuery: cand.sql,
				ImpactScore: cand.score,
			})
		}
	}

	sort.Slice(recs, func(i, j int) bool {
		return recs[i].ImpactScore > recs[j].ImpactScore
	})
	return recs
}

func planUsesSeqScan(n *planner.PlanNode) bool {
	if n == nil {
		return false
	}
	if n.Type == planner.NodeTableScan {
		return true
	}
	for _, ch := range n.Children {
		if planUsesSeqScan(ch) {
			return true
		}
	}
	return false
}

func hasLeadingIndexOnColumn(schema *storage.TableSchema, colName string) bool {
	if schema == nil {
		return false
	}
	for _, idx := range schema.Indexes {
		if len(idx.Columns) > 0 && strings.EqualFold(idx.Columns[0], colName) {
			return true
		}
	}
	return false
}

func extractFilterIndexCandidateCols(whereClause string) []string {
	parser := proc.NewParser(proc.NewLexer(whereClause))
	expr := parser.ParseExpr()
	if expr == nil {
		return nil
	}
	var out []string
	appendCol := func(raw string) {
		colName := raw
		if _, ident, ok := proc.ParseQualifiedIdent(raw); ok {
			colName = ident
		}
		if cleaned := cleanIdentifier(colName); cleaned != "" {
			out = append(out, cleaned)
		}
	}
	var walk func(e proc.Expr, depth int)
	walk = func(e proc.Expr, depth int) {
		if e == nil || depth > 64 {
			return
		}
		switch node := e.(type) {
		case *proc.BinaryExpr:
			switch node.Op {
			case proc.TokenAnd, proc.TokenOr:
				walk(node.Left, depth+1)
				walk(node.Right, depth+1)
			case proc.TokenEq, proc.TokenGt, proc.TokenGte, proc.TokenLt, proc.TokenLte:
				if col, ok := node.Left.(*proc.ColumnRefExpr); ok {
					appendCol(col.Name)
				} else if col, ok := node.Right.(*proc.ColumnRefExpr); ok {
					appendCol(col.Name)
				}
			}
		case *proc.BetweenExpr:
			if col, ok := node.Expr.(*proc.ColumnRefExpr); ok {
				appendCol(col.Name)
			}
		case *proc.InExpr:
			if col, ok := node.Expr.(*proc.ColumnRefExpr); ok {
				appendCol(col.Name)
			}
		}
	}
	walk(expr, 0)
	return out
}
