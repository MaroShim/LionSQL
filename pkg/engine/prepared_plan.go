package engine

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/proc/runtime"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// PreparedPlanTier identifies the canonical execution tier selected for a prepared query.
// Both PGWire and TDS share this single classification and execution pipeline.
type PreparedPlanTier uint8

const (
	PlanTierFallback PreparedPlanTier = iota
	PlanTierPointLookup
	PlanTierVDBE
	PlanTierSelect
	PlanTierDML
	PlanTierLinearCTE
)

// String returns a human-readable tier name for diagnostics and parity tests.
func (t PreparedPlanTier) String() string {
	switch t {
	case PlanTierPointLookup:
		return "PointLookup"
	case PlanTierVDBE:
		return "VDBE"
	case PlanTierSelect:
		return "Select"
	case PlanTierDML:
		return "DML"
	case PlanTierLinearCTE:
		return "LinearCTE"
	default:
		return "Fallback"
	}
}

// PreparedPointLookupPlan holds pre-resolved metadata for O(1) primary key lookups.
type PreparedPointLookupPlan struct {
	TableName   string
	Schema      *storage.TableSchema
	PKColumn    string
	ParamIndex  int
	ParamName   string
	Projections []string
}

// PreparedPlan is the canonical, protocol-neutral prepared execution plan shared by
// PGWire and TDS.
type PreparedPlan struct {
	Query          string
	SchemaVersion  uint64
	Tier           PreparedPlanTier
	PointLookup    *PreparedPointLookupPlan
	Program        *proc.Program
	ProcParamNames []string
	ProcParamSlots []int32
	ProcParamTypes []storage.DataType
	ColumnTypes    []storage.DataType
	SelectPlan     *PreparedSelectPlan
	DMLPlan        *PreparedDMLPlan
	LinearCTEProg  *proc.Program
	LinearCTECols  []string
}

// MaxPreparedPlanCacheEntries bounds the in-memory PreparedPlan cache ([RULE:BoundedBuffers]).
const MaxPreparedPlanCacheEntries = 2048

// PreparedPlanCache caches PreparedPlan entries keyed by normalized SQL string and
// invalidated automatically on SchemaVersion changes.
type PreparedPlanCache struct {
	mu            sync.RWMutex
	capacity      int
	schemaVersion uint64
	items         map[string]*PreparedPlan
}

// NewPreparedPlanCache constructs a bounded PreparedPlanCache.
func NewPreparedPlanCache(capacity int) *PreparedPlanCache {
	if capacity <= 0 {
		capacity = MaxPreparedPlanCacheEntries
	}
	return &PreparedPlanCache{
		capacity: capacity,
		items:    make(map[string]*PreparedPlan, 128),
	}
}

// Get returns a cached PreparedPlan matching rawQuery and currentSchemaVersion.
func (c *PreparedPlanCache) Get(rawQuery string, currentSchemaVersion uint64) *PreparedPlan {
	if c == nil || rawQuery == "" {
		return nil
	}
	c.mu.RLock()
	if c.schemaVersion != currentSchemaVersion {
		c.mu.RUnlock()
		return nil
	}
	p := c.items[rawQuery]
	c.mu.RUnlock()
	return p
}

// Put stores a PreparedPlan in the cache, clearing stale entries on SchemaVersion bumps
// and evicting when at capacity.
func (c *PreparedPlanCache) Put(rawQuery string, plan *PreparedPlan) {
	if c == nil || rawQuery == "" || plan == nil {
		return
	}
	c.mu.Lock()
	if c.schemaVersion != plan.SchemaVersion {
		clear(c.items)
		c.schemaVersion = plan.SchemaVersion
	} else if len(c.items) >= c.capacity {
		// Evict an arbitrary entry to respect the bounded capacity invariant.
		for k := range c.items {
			delete(c.items, k)
			break
		}
	}
	c.items[rawQuery] = plan
	c.mu.Unlock()
}

// PrepareQueryPlan classifies and prepares rawQuery through the canonical 4-tier
// pipeline (PointLookup -> VDBE/StoredProc -> SelectPlan -> DMLPlan -> Fallback).
func (s *Coordinator) PrepareQueryPlan(rawQuery string) *PreparedPlan {
	return s.PrepareQueryPlanForDialect(rawQuery, DialectDefault)
}

// PrepareQueryPlanForDialect classifies and prepares rawQuery for a specific SQL dialect.
func (s *Coordinator) PrepareQueryPlanForDialect(rawQuery string, dialect Dialect) *PreparedPlan {
	if s == nil {
		return &PreparedPlan{Query: rawQuery, Tier: PlanTierFallback}
	}
	return s.prepareQueryPlanWithDB("", rawQuery, dialect)
}

// PrepareQueryPlanForSession classifies and prepares rawQuery scoped to sessID's active logical database.
func (s *Coordinator) PrepareQueryPlanForSession(sessID, rawQuery string, dialect Dialect) *PreparedPlan {
	if s == nil {
		return &PreparedPlan{Query: rawQuery, Tier: PlanTierFallback}
	}
	var db string
	if sessID != "" {
		db = s.activeLogicalDB(s.GetSession(sessID))
	}
	if db != "" {
		// Route isolated logical-database queries through session-aware execution
		// so all table references resolve against the active database namespace.
		return &PreparedPlan{
			Query:         rawQuery,
			SchemaVersion: s.SchemaVersion(),
			Tier:          PlanTierFallback,
		}
	}
	return s.prepareQueryPlanWithDB("", rawQuery, dialect)
}

func (s *Coordinator) prepareQueryPlanWithDB(_ string, rawQuery string, dialect Dialect) *PreparedPlan {
	cacheKey := rawQuery
	if dialect != DialectDefault {
		cacheKey = fmt.Sprintf("d%d:%s", dialect, rawQuery)
	}
	currVer := s.SchemaVersion()
	if s.preparedPlanCache != nil {
		if cached := s.preparedPlanCache.Get(cacheKey, currVer); cached != nil {
			return cached
		}
	}
	plan := &PreparedPlan{
		Query:         rawQuery,
		SchemaVersion: currVer,
		Tier:          PlanTierFallback,
	}

	// 1. PointLookup fast-path (single non-composite PK equality filter with parameter)
	if cand := ParsePointLookupCandidate(rawQuery); cand != nil && cand.ParamMarker != "" {
		if sch, err := s.engine.GetTable(cand.TableName); err == nil && sch != nil && sch.HasPrimaryKey() && !sch.IsCompositePK() {
			if pkCol, _ := sch.PrimaryKeyColumn(); pkCol != nil && strings.EqualFold(pkCol.Name, cand.PKColumn) {
				paramIdx := 0
				paramName := ""
				marker := cand.ParamMarker
				if strings.HasPrefix(marker, "@") {
					paramName = strings.ToLower(strings.TrimSpace(marker))
					lower := strings.TrimPrefix(paramName, "@")
					if strings.HasPrefix(lower, "p") {
						if pNum, err := strconv.Atoi(lower[1:]); err == nil && pNum >= 1 {
							paramIdx = pNum - 1
						}
					}
				} else if strings.HasPrefix(marker, "$") {
					if pNum, err := strconv.Atoi(marker[1:]); err == nil && pNum >= 1 {
						paramIdx = pNum - 1
					}
				}
				plan.PointLookup = &PreparedPointLookupPlan{
					TableName:   sch.Name,
					Schema:      sch,
					PKColumn:    pkCol.Name,
					ParamIndex:  paramIdx,
					ParamName:   paramName,
					Projections: cand.Projections,
				}
				plan.ColumnTypes = resolveTableProjectionTypes(sch, cand.Projections)
				plan.Tier = PlanTierPointLookup
			}
		}
	}

	// 2. Prefer PlanTierSelect over VDBE when the CBO plan uses parallel Gather (e.g. large-table scans/aggs).
	qc, tokens := proc.TokenizeWithCharacteristics(rawQuery)
	isUnnest := isUnnestSelect(rawQuery)
	canVDBE := !isUnnest && CanCompileToVDBE(rawQuery, qc, s.catalog)
	if plan.PointLookup == nil && !isUnnest && sqlutil.HasPrefixKeyword(strings.TrimSpace(rawQuery), "SELECT") {
		if selPlan, err := s.PrepareSelectPlanForDialect(rawQuery, dialect); err == nil && selPlan != nil {
			if !canVDBE || (planHasNodeType(selPlan.Plan, planner.NodeAggregate) && planUsesParallelGather(selPlan.Plan)) {
				plan.SelectPlan = selPlan
				plan.Tier = PlanTierSelect
				canVDBE = false
			}
		}
	}
	if canVDBE && sqlutil.HasPrefixKeyword(strings.TrimSpace(rawQuery), "SELECT") {
		if err := s.ValidatePreparedStatementSchemaForDialect(rawQuery, dialect); err != nil {
			canVDBE = false
		}
	}
	if canVDBE {
		var cache *runtime.PlanCache
		if s.executor != nil {
			cache = s.executor.Cache()
		}
		translated := sqlutil.TranslatePgParamsToAtParams(rawQuery)
		var prog *proc.Program
		var err error
		if cache != nil {
			if translated == rawQuery {
				prog, err = cache.GetOrCompileWithTokens(translated, tokens)
			} else {
				prog, err = cache.GetOrCompile(translated)
			}
		} else {
			if translated == rawQuery {
				prog, err = proc.CompileFromTokens(translated, tokens)
			} else {
				prog, err = proc.Compile(translated)
			}
		}
		if err == nil && prog != nil {
			plan.Program = prog
			if plan.Tier == PlanTierFallback {
				plan.Tier = PlanTierVDBE
			}
		}
	}
	proc.PutTokenBuffer(tokens)

	if plan.Program == nil && s.catalog != nil {
		var cache *runtime.PlanCache
		if s.executor != nil {
			cache = s.executor.Cache()
		}
		if procInfo := ResolvePreparedProcedure(rawQuery, s.catalog, cache); procInfo != nil && procInfo.Program != nil {
			plan.Program = procInfo.Program
			plan.ProcParamNames = procInfo.ParamNames
			plan.ProcParamTypes = procInfo.ParamTypes
			if plan.Tier == PlanTierFallback {
				plan.Tier = PlanTierVDBE
			}
		}
	}

	if plan.Program != nil {
		plan.ProcParamSlots = plan.Program.ResolvePositionalParamSlots(len(plan.ProcParamNames), plan.ProcParamNames)
	}

	// 3. LinearWritableCTE / SelectPlan / DMLPlan fast-paths
	if plan.PointLookup == nil && plan.Program == nil && plan.SelectPlan == nil && !isUnnest {
		if prog, cols, ok := tryPrepareLinearWritableCTE(rawQuery); ok {
			plan.LinearCTEProg = prog
			plan.LinearCTECols = cols
			plan.Tier = PlanTierLinearCTE
		} else if selPlan, err := s.PrepareSelectPlanForDialect(rawQuery, dialect); err == nil && selPlan != nil {
			plan.SelectPlan = selPlan
			plan.Tier = PlanTierSelect
		} else if dmlPlan, err := s.PrepareDMLPlan(rawQuery); err == nil && dmlPlan != nil {
			plan.DMLPlan = dmlPlan
			plan.Tier = PlanTierDML
		}
	}

	if s.preparedPlanCache != nil {
		s.preparedPlanCache.Put(cacheKey, plan)
	}
	return plan
}

// ExecutePreparedNonVDBEPlan executes PointLookup, SelectPlan, or DMLPlan tiers of a
// PreparedPlan. It returns (res, true, err) when handled, or (nil, false, nil) for VDBE
// or Fallback plans.
func (s *Coordinator) ExecutePreparedNonVDBEPlan(
	sessID string,
	plan *PreparedPlan,
	paramNames []string,
	paramVals []storage.Value,
	paramStrs []string,
) (*QueryResult, bool, error) {
	if s == nil || plan == nil {
		return nil, false, nil
	}

	switch plan.Tier {
	case PlanTierPointLookup:
		pl := plan.PointLookup
		if pl == nil || pl.Schema == nil || s.SchemaVersion() != plan.SchemaVersion {
			return nil, false, nil
		}
		idx := pl.ParamIndex
		if pl.ParamName != "" {
			for i, name := range paramNames {
				if strings.EqualFold(strings.TrimSpace(name), pl.ParamName) {
					idx = i
					break
				}
			}
		}
		pkCol, _ := pl.Schema.PrimaryKeyColumn()
		var pkVal storage.Value
		if idx >= 0 && idx < len(paramVals) && paramVals[idx].Type != storage.TypeUnknown {
			pkVal = paramVals[idx]
			if pkCol != nil && pkVal.Type != pkCol.Type {
				if pkCol.Type == storage.TypeInt {
					switch pkVal.Type {
					case storage.TypeVarChar:
						if iv, err := strconv.ParseInt(pkVal.SVal, 10, 64); err == nil {
							pkVal = storage.IntValue(iv)
						}
					}
				} else if pkCol.Type == storage.TypeVarChar && pkVal.Type != storage.TypeVarChar {
					pkVal = storage.StringValue(fmt.Sprintf("%v", formatStorageValue(pkVal)))
				}
			}
		} else if idx >= 0 && idx < len(paramStrs) {
			if pkCol != nil && pkCol.Type == storage.TypeInt {
				if iv, err := strconv.ParseInt(paramStrs[idx], 10, 64); err == nil {
					pkVal = storage.IntValue(iv)
				}
			}
			if pkVal.Type == storage.TypeUnknown && pkCol != nil {
				pkVal = planner.ParseValueToType(paramStrs[idx], pkCol.Type)
			}
			if pkVal.Type == storage.TypeUnknown {
				pkVal = storage.StringValue(paramStrs[idx])
			}
		} else {
			return nil, false, nil
		}
		res, err := s.ExecutePointLookupWithSchema(sessID, pl.TableName, pl.Schema, pkVal, pl.Projections)
		return res, true, err

	case PlanTierSelect:
		if plan.SelectPlan == nil || s.SchemaVersion() != plan.SelectPlan.SchemaVersion {
			return nil, false, nil
		}
		res, err := s.ExecutePreparedSelectPlan(sessID, plan.SelectPlan, paramNames, paramVals, paramStrs)
		return res, true, err

	case PlanTierDML:
		if plan.DMLPlan == nil || s.SchemaVersion() != plan.DMLPlan.SchemaVersion {
			return nil, false, nil
		}
		res, err := s.ExecutePreparedDMLPlan(sessID, plan.DMLPlan, paramVals, paramStrs)
		return res, true, err

	case PlanTierLinearCTE:
		if plan.LinearCTEProg == nil || s.SchemaVersion() != plan.SchemaVersion {
			return nil, false, nil
		}
		cs, err := s.GetOrCreateSession(sessID)
		if err != nil {
			return nil, true, err
		}
		numParams := max(len(paramVals), len(paramStrs))
		paramMap := make(map[string]any, numParams*3+1)
		if cs != nil && cs.IsPostgres() {
			paramMap["__postgres_compat__"] = true
		}
		for i := 0; i < numParams; i++ {
			var anyVal any
			if i < len(paramVals) && paramVals[i].Type != storage.TypeUnknown {
				if !paramVals[i].IsNull {
					anyVal = paramVals[i]
				}
			} else if i < len(paramStrs) {
				if !strings.EqualFold(paramStrs[i], "NULL") {
					anyVal = paramStrs[i]
				}
			}
			pName, atName, dollarName := positionalParamNames(i)
			paramMap[pName] = anyVal
			paramMap[atName] = anyVal
			paramMap[dollarName] = anyVal
			if i < len(paramNames) && paramNames[i] != "" {
				clean := strings.TrimPrefix(paramNames[i], "@")
				paramMap[clean] = anyVal
				paramMap["@"+clean] = anyVal
			}
		}
		res, err := s.executeLoweredLinearCTEProgram(context.Background(), plan.LinearCTEProg, plan.LinearCTECols, paramMap, cs, time.Now())
		if err != nil {
			return nil, true, err
		}
		if res == nil {
			return nil, false, nil
		}
		return res, true, nil

	default:
		return nil, false, nil
	}
}

func resolveTableProjectionTypes(schema *storage.TableSchema, projections []string) []storage.DataType {
	if schema == nil {
		return nil
	}
	isWildcardProj := func(p string) bool {
		pt := strings.TrimSpace(p)
		return pt == "*" || strings.HasSuffix(pt, ".*")
	}
	if len(projections) == 0 || (len(projections) == 1 && isWildcardProj(projections[0])) {
		out := make([]storage.DataType, len(schema.Columns))
		for i, col := range schema.Columns {
			out[i] = col.Type
		}
		return out
	}
	out := make([]storage.DataType, 0, len(projections))
	for _, proj := range projections {
		projTrim := strings.TrimSpace(proj)
		if isWildcardProj(projTrim) {
			for _, col := range schema.Columns {
				out = append(out, col.Type)
			}
			continue
		}
		expr, _, hasAs := sqlutil.SplitAsAlias(projTrim)
		colTarget := cleanIdentifier(projTrim)
		if hasAs {
			colTarget = cleanIdentifier(expr)
		}
		colDef, _, ok := schema.FindColumn(colTarget)
		if !ok {
			out = append(out, storage.TypeUnknown)
			continue
		}
		out = append(out, colDef.Type)
	}
	return out
}

func planHasNodeType(n *planner.PlanNode, target planner.NodeType) bool {
	if n == nil {
		return false
	}
	if n.Type == target {
		return true
	}
	for _, ch := range n.Children {
		if planHasNodeType(ch, target) {
			return true
		}
	}
	return false
}

func planUsesParallelGather(n *planner.PlanNode) bool {
	if n == nil {
		return false
	}
	if n.Type == planner.NodeGather || n.Workers > 1 {
		return true
	}
	for _, ch := range n.Children {
		if planUsesParallelGather(ch) {
			return true
		}
	}
	return false
}
