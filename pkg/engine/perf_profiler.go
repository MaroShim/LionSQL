package engine

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

const (
	// MaxPerfFingerprints bounds the in-memory normalized query fingerprint map ([RULE:BoundedBuffers]).
	MaxPerfFingerprints = 512
	// MaxPerfSessionWindows bounds tracked per-session N+1 windows ([RULE:BoundedBuffers]).
	MaxPerfSessionWindows = 256
	// DefaultNPlusOneThreshold is the minimum repeated calls in a window to flag N+1.
	DefaultNPlusOneThreshold = 10
	// DefaultNPlusOneWindow is the sliding time window for N+1 burst detection.
	DefaultNPlusOneWindow = 2 * time.Second
)

// NPlusOneWarning describes a detected repeated-query burst pattern on a session.
type NPlusOneWarning struct {
	Fingerprint    string    `json:"fingerprint"`
	SampleQuery    string    `json:"sample_query"`
	SessionID      string    `json:"session_id"`
	RepeatCount    int       `json:"repeat_count"`
	TotalDurationMS float64  `json:"total_duration_ms"`
	LastSeen       time.Time `json:"last_seen"`
	Suggestion     string    `json:"suggestion"`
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
	fingerprint   string
	sampleQuery   string
	count         int64
	totalDurUS    int64
	lastSeen      time.Time
}

type sessionBurstState struct {
	fingerprint string
	sampleQuery string
	windowStart time.Time
	count       int
	totalDurUS  int64
	lastSeen    time.Time
}

// PerfProfiler tracks bounded SQL fingerprints and per-session N+1 query bursts.
type PerfProfiler struct {
	mu           sync.Mutex
	fingerprints map[string]*fingerprintStats
	sessions     map[string]*sessionBurstState
	nPlusOne     map[string]NPlusOneWarning // key: sessionID + "|" + fingerprint
}

// NewPerfProfiler creates a bounded PerfProfiler.
func NewPerfProfiler() *PerfProfiler {
	return &PerfProfiler{
		fingerprints: make(map[string]*fingerprintStats, 64),
		sessions:     make(map[string]*sessionBurstState, 32),
		nPlusOne:     make(map[string]NPlusOneWarning, 16),
	}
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

// RecordQuery records a completed query for fingerprint and N+1 burst tracking.
func (p *PerfProfiler) RecordQuery(sessionID, rawQuery string, dur time.Duration) {
	if p == nil {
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

	p.mu.Lock()
	defer p.mu.Unlock()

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
			sampleQuery: truncateForLog(strings.TrimSpace(rawQuery), 300),
			count:       1,
			totalDurUS:  durUS,
			lastSeen:    now,
		}
	}

	if sessionID == "" {
		return
	}
	sb, ok := p.sessions[sessionID]
	if !ok {
		if len(p.sessions) >= MaxPerfSessionWindows {
			evictOldestSessionLocked(p.sessions)
		}
		p.sessions[sessionID] = &sessionBurstState{
			fingerprint: fp,
			sampleQuery: truncateForLog(strings.TrimSpace(rawQuery), 300),
			windowStart: now,
			count:       1,
			totalDurUS:  durUS,
			lastSeen:    now,
		}
		return
	}

	if sb.fingerprint == fp && now.Sub(sb.windowStart) <= DefaultNPlusOneWindow {
		sb.count++
		sb.totalDurUS += durUS
		sb.lastSeen = now
		if sb.count >= DefaultNPlusOneThreshold {
			key := sessionID + "|" + fp
			p.nPlusOne[key] = NPlusOneWarning{
				Fingerprint:     fp,
				SampleQuery:     sb.sampleQuery,
				SessionID:       sessionID,
				RepeatCount:     sb.count,
				TotalDurationMS: float64(sb.totalDurUS) / 1000.0,
				LastSeen:        now,
				Suggestion:      "Consider replacing repeated single-row lookups with a JOIN or WHERE ... IN (...) batch query.",
			}
		}
		return
	}

	sb.fingerprint = fp
	sb.sampleQuery = truncateForLog(strings.TrimSpace(rawQuery), 300)
	sb.windowStart = now
	sb.count = 1
	sb.totalDurUS = durUS
	sb.lastSeen = now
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
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.fingerprints)
}

// NPlusOneWarnings returns detected N+1 warnings sorted by repeat count descending.
func (p *PerfProfiler) NPlusOneWarnings() []NPlusOneWarning {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	out := make([]NPlusOneWarning, 0, len(p.nPlusOne))
	for _, w := range p.nPlusOne {
		out = append(out, w)
	}
	p.mu.Unlock()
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
	p.mu.Lock()
	defer p.mu.Unlock()
	clear(p.fingerprints)
	clear(p.sessions)
	clear(p.nPlusOne)
}

func (p *PerfProfiler) topSampleQueries(limit int) []fingerprintStats {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	out := make([]fingerprintStats, 0, len(p.fingerprints))
	for _, st := range p.fingerprints {
		out = append(out, *st)
	}
	p.mu.Unlock()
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

// AnalyzePerfWizard builds a Performance Wizard diagnostic report combining slow
// queries, N+1 burst warnings, and missing index recommendations.
func (s *Coordinator) AnalyzePerfWizard() PerfWizardReport {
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

	report.IndexRecommendations = s.recommendIndexes(report.SlowQueries)
	report.Summary.SlowQueryCount = len(report.SlowQueries)
	report.Summary.NPlusOneCount = len(report.NPlusOneWarnings)
	report.Summary.IndexRecommendationCount = len(report.IndexRecommendations)
	return report
}

func (s *Coordinator) recommendIndexes(slows []SlowQueryEntry) []IndexRecommendation {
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

	p := planner.NewPlanner()
	seen := make(map[string]bool)
	var recs []IndexRecommendation

	for _, cand := range candidates {
		qInfo, err := p.ParseSelect(cand.sql)
		if err != nil || qInfo == nil || qInfo.TableName == "" || qInfo.WhereClause == "" {
			continue
		}
		tblName := cleanIdentifier(qInfo.TableName)
		schema, err := s.getTable(nil, tblName)
		if err != nil || schema == nil {
			continue
		}
		plan := p.BuildPlan(qInfo, schema, 1000)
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
					out = append(out, cleanIdentifier(col.Name))
				} else if col, ok := node.Right.(*proc.ColumnRefExpr); ok {
					out = append(out, cleanIdentifier(col.Name))
				}
			}
		case *proc.BetweenExpr:
			if col, ok := node.Expr.(*proc.ColumnRefExpr); ok {
				out = append(out, cleanIdentifier(col.Name))
			}
		case *proc.InExpr:
			if col, ok := node.Expr.(*proc.ColumnRefExpr); ok {
				out = append(out, cleanIdentifier(col.Name))
			}
		}
	}
	walk(expr, 0)
	return out
}
