package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"lionsql/pkg/planner"
	"lionsql/pkg/storage"
)

var (
	ErrProcExists      = storage.NewClassSentinel(storage.ErrObjectAlreadyExists, "stored procedure already exists")
	ErrProcNotFound    = errors.New("stored procedure not found")
	ErrFuncExists      = storage.NewClassSentinel(storage.ErrObjectAlreadyExists, "user defined function already exists")
	ErrFuncNotFound    = errors.New("user defined function not found")
	ErrTriggerExists   = storage.NewClassSentinel(storage.ErrObjectAlreadyExists, "trigger already exists")
	ErrTriggerNotFound = errors.New("trigger not found")
	ErrViewExists      = storage.NewClassSentinel(storage.ErrObjectAlreadyExists, "view already exists")
	ErrViewNotFound    = errors.New("view not found")
)

// ParamDef defines a parameter for a stored procedure or function.
type ParamDef struct {
	Name string           `json:"name"` // e.g. "@FromAcc"
	Type storage.DataType `json:"type"`
}

// Procedure represents a registered stored procedure.
type Procedure struct {
	Name           string     `json:"name"`
	Params         []ParamDef `json:"params"`
	Body           string     `json:"body"`
	BytecodeDisasm string     `json:"bytecode_disasm,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// Function represents a registered User-Defined Function (UDF) or Table-Valued Function (TVF).
type Function struct {
	Name           string           `json:"name"`
	Params         []ParamDef       `json:"params"`
	ReturnType     storage.DataType `json:"return_type"`
	IsTableValued  bool             `json:"is_table_valued"`
	TableColumns   []storage.Column `json:"table_columns,omitempty"`
	Body           string           `json:"body"`
	BytecodeDisasm string           `json:"bytecode_disasm,omitempty"`
	CreatedAt      time.Time        `json:"created_at"`
	UpdatedAt      time.Time        `json:"updated_at"`
}

// Trigger represents an event-driven table trigger.
type Trigger struct {
	Name           string    `json:"name"`
	Table          string    `json:"table"`
	Timing         string    `json:"timing"` // e.g. "AFTER", "INSTEAD OF"
	Events         []string  `json:"events"` // e.g. ["INSERT", "UPDATE", "DELETE"]
	Body           string    `json:"body"`
	BytecodeDisasm string    `json:"bytecode_disasm,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// View represents a named SQL view backed by a SELECT query.
type View struct {
	Name        string    `json:"name"`
	Database    string    `json:"database,omitempty"`
	Schema      string    `json:"schema,omitempty"`
	DisplayName string    `json:"display_name,omitempty"`
	Query       string    `json:"query"` // the SELECT body of the view
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// LogicalName returns DisplayName when set (for views in logical databases), otherwise Name.
func (v *View) LogicalName() string {
	if v != nil && v.DisplayName != "" {
		return v.DisplayName
	}
	if v != nil {
		return v.Name
	}
	return ""
}

// StatisticDef defines an extended multi-column statistics object (C-5).
type StatisticDef struct {
	Name      string    `json:"name"`
	TableName string    `json:"table_name"`
	Columns   []string  `json:"columns"`
	CreatedAt time.Time `json:"created_at"`
}

// Catalog manages database schemas, stored procedures, functions, triggers, and CBO statistics.
type Catalog struct {
	mu             sync.RWMutex
	engine         storage.Engine
	persistenceDir string
	procedures     map[string]*Procedure
	functions      map[string]*Function
	triggers       map[string]*Trigger
	views          map[string]*View
	sequences      map[string]*SequenceDef
	synonyms       map[string]*SynonymDef
	tableStats     map[string]*planner.TableStats
	statistics     map[string]*StatisticDef
}

// New creates a Catalog instance attached to a storage engine.
func New(eng storage.Engine) *Catalog {
	return &Catalog{
		engine:     eng,
		procedures: make(map[string]*Procedure),
		functions:  make(map[string]*Function),
		triggers:   make(map[string]*Trigger),
		views:      make(map[string]*View),
		sequences:  make(map[string]*SequenceDef),
		synonyms:   make(map[string]*SynonymDef),
		tableStats: make(map[string]*planner.TableStats),
		statistics: make(map[string]*StatisticDef),
	}
}

// Engine returns the underlying storage engine.
func (c *Catalog) Engine() storage.Engine {
	return c.engine
}

func cleanCatalogIdent(name string) string {
	s := strings.TrimSpace(name)
	if idx := strings.LastIndex(s, "."); idx != -1 {
		s = s[idx+1:]
	}
	return strings.Trim(strings.TrimSpace(s), "[]\"'`")
}

// RegisterProcedure saves or updates a stored procedure in the catalog (upsert semantics).
func (c *Catalog) RegisterProcedure(proc *Procedure) error {
	if err := storage.ValidateIdentifier(cleanCatalogIdent(proc.Name)); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	key := strings.ToLower(cleanCatalogIdent(proc.Name))
	now := time.Now()
	if existing, exists := c.procedures[key]; exists {
		proc.CreatedAt = existing.CreatedAt
		proc.UpdatedAt = now
	} else {
		proc.CreatedAt = now
		proc.UpdatedAt = now
	}
	prevProc, hadPrevProc := c.procedures[key]
	c.procedures[key] = proc
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			if hadPrevProc {
				c.procedures[key] = prevProc
			} else {
				delete(c.procedures, key)
			}
			return err
		}
	}
	return nil
}

// CreateProcedure registers a new stored procedure in the catalog.
// If a procedure with the same name (case-insensitive) already exists, it returns ErrProcExists.
func (c *Catalog) CreateProcedure(proc *Procedure) error {
	if err := storage.ValidateIdentifier(cleanCatalogIdent(proc.Name)); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	key := strings.ToLower(cleanCatalogIdent(proc.Name))
	if _, exists := c.procedures[key]; exists {
		return fmt.Errorf("%w: %s", ErrProcExists, proc.Name)
	}

	now := time.Now()
	proc.CreatedAt = now
	proc.UpdatedAt = now
	c.procedures[key] = proc
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			delete(c.procedures, key)
			return err
		}
	}
	return nil
}

// AlterProcedure updates an existing stored procedure in the catalog.
// If the procedure does not exist, it returns ErrProcNotFound.
func (c *Catalog) AlterProcedure(proc *Procedure) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	key := strings.ToLower(cleanCatalogIdent(proc.Name))
	existing, exists := c.procedures[key]
	if !exists {
		return fmt.Errorf("%w: %s", ErrProcNotFound, proc.Name)
	}

	proc.CreatedAt = existing.CreatedAt
	proc.UpdatedAt = time.Now()
	c.procedures[key] = proc
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			c.procedures[key] = existing
			return err
		}
	}
	return nil
}

// GetProcedure retrieves a stored procedure by name (case-insensitive).
func (c *Catalog) GetProcedure(name string) (*Procedure, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	key := strings.ToLower(cleanCatalogIdent(name))
	proc, exists := c.procedures[key]
	if !exists {
		return nil, fmt.Errorf("%w: %s", ErrProcNotFound, name)
	}
	cp := *proc
	if len(proc.Params) > 0 {
		cp.Params = append([]ParamDef(nil), proc.Params...)
	}
	return &cp, nil
}

// ListProcedures lists all registered stored procedures.
func (c *Catalog) ListProcedures() []*Procedure {
	c.mu.RLock()
	defer c.mu.RUnlock()

	result := make([]*Procedure, 0, len(c.procedures))
	for _, p := range c.procedures {
		cp := *p
		result = append(result, &cp)
	}
	return result
}

// DropProcedure removes a procedure (case-insensitive).
func (c *Catalog) DropProcedure(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	key := strings.ToLower(cleanCatalogIdent(name))
	existing, exists := c.procedures[key]
	if !exists {
		return fmt.Errorf("%w: %s", ErrProcNotFound, name)
	}
	delete(c.procedures, key)
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			c.procedures[key] = existing
			return err
		}
	}
	return nil
}

// RegisterFunction saves or updates a UDF in the catalog.
func (c *Catalog) RegisterFunction(fn *Function) error {
	if err := storage.ValidateIdentifier(cleanCatalogIdent(fn.Name)); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	key := strings.ToLower(cleanCatalogIdent(fn.Name))
	now := time.Now()
	if existing, exists := c.functions[key]; exists {
		fn.CreatedAt = existing.CreatedAt
		fn.UpdatedAt = now
	} else {
		fn.CreatedAt = now
		fn.UpdatedAt = now
	}
	prevFn, hadPrevFn := c.functions[key]
	c.functions[key] = fn
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			if hadPrevFn {
				c.functions[key] = prevFn
			} else {
				delete(c.functions, key)
			}
			return err
		}
	}
	return nil
}

// CreateFunction registers a new UDF in the catalog, returning ErrFuncExists if duplicate.
func (c *Catalog) CreateFunction(fn *Function) error {
	if err := storage.ValidateIdentifier(cleanCatalogIdent(fn.Name)); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	key := strings.ToLower(cleanCatalogIdent(fn.Name))
	if _, exists := c.functions[key]; exists {
		return fmt.Errorf("%w: %s", ErrFuncExists, fn.Name)
	}

	now := time.Now()
	fn.CreatedAt = now
	fn.UpdatedAt = now
	c.functions[key] = fn
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			delete(c.functions, key)
			return err
		}
	}
	return nil
}

// AlterFunction updates an existing UDF in the catalog.
func (c *Catalog) AlterFunction(fn *Function) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	key := strings.ToLower(cleanCatalogIdent(fn.Name))
	existing, exists := c.functions[key]
	if !exists {
		return fmt.Errorf("%w: %s", ErrFuncNotFound, fn.Name)
	}

	fn.CreatedAt = existing.CreatedAt
	fn.UpdatedAt = time.Now()
	c.functions[key] = fn
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			c.functions[key] = existing
			return err
		}
	}
	return nil
}

// GetFunction retrieves a UDF by name.
func (c *Catalog) GetFunction(name string) (*Function, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	key := strings.ToLower(cleanCatalogIdent(name))
	fn, exists := c.functions[key]
	if !exists {
		return nil, fmt.Errorf("%w: %s", ErrFuncNotFound, name)
	}
	cp := *fn
	if len(fn.Params) > 0 {
		cp.Params = append([]ParamDef(nil), fn.Params...)
	}
	if len(fn.TableColumns) > 0 {
		cp.TableColumns = append([]storage.Column(nil), fn.TableColumns...)
	}
	return &cp, nil
}

// ListFunctions lists all registered UDFs.
func (c *Catalog) ListFunctions() []*Function {
	c.mu.RLock()
	defer c.mu.RUnlock()

	result := make([]*Function, 0, len(c.functions))
	for _, f := range c.functions {
		cp := *f
		result = append(result, &cp)
	}
	return result
}

// DropFunction removes a UDF.
func (c *Catalog) DropFunction(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	key := strings.ToLower(cleanCatalogIdent(name))
	existing, exists := c.functions[key]
	if !exists {
		return fmt.Errorf("%w: %s", ErrFuncNotFound, name)
	}
	delete(c.functions, key)
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			c.functions[key] = existing
			return err
		}
	}
	return nil
}

// RegisterTrigger saves or updates a trigger in the catalog.
func (c *Catalog) RegisterTrigger(trg *Trigger) error {
	if err := storage.ValidateIdentifier(cleanCatalogIdent(trg.Name)); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	key := strings.ToLower(cleanCatalogIdent(trg.Name))
	now := time.Now()
	if existing, exists := c.triggers[key]; exists {
		trg.CreatedAt = existing.CreatedAt
		trg.UpdatedAt = now
	} else {
		trg.CreatedAt = now
		trg.UpdatedAt = now
	}
	prevTrg, hadPrevTrg := c.triggers[key]
	c.triggers[key] = trg
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			if hadPrevTrg {
				c.triggers[key] = prevTrg
			} else {
				delete(c.triggers, key)
			}
			return err
		}
	}
	return nil
}

// CreateTrigger registers a new trigger in the catalog, returning ErrTriggerExists if duplicate.
func (c *Catalog) CreateTrigger(trg *Trigger) error {
	if err := storage.ValidateIdentifier(cleanCatalogIdent(trg.Name)); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	key := strings.ToLower(cleanCatalogIdent(trg.Name))
	if _, exists := c.triggers[key]; exists {
		return fmt.Errorf("%w: %s", ErrTriggerExists, trg.Name)
	}

	now := time.Now()
	trg.CreatedAt = now
	trg.UpdatedAt = now
	c.triggers[key] = trg
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			delete(c.triggers, key)
			return err
		}
	}
	return nil
}

// AlterTrigger updates an existing trigger in the catalog.
func (c *Catalog) AlterTrigger(trg *Trigger) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	key := strings.ToLower(cleanCatalogIdent(trg.Name))
	existing, exists := c.triggers[key]
	if !exists {
		return fmt.Errorf("%w: %s", ErrTriggerNotFound, trg.Name)
	}

	trg.CreatedAt = existing.CreatedAt
	trg.UpdatedAt = time.Now()
	c.triggers[key] = trg
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			c.triggers[key] = existing
			return err
		}
	}
	return nil
}

// GetTrigger retrieves a trigger by name.
func (c *Catalog) GetTrigger(name string) (*Trigger, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	key := strings.ToLower(cleanCatalogIdent(name))
	trg, exists := c.triggers[key]
	if !exists {
		return nil, fmt.Errorf("%w: %s", ErrTriggerNotFound, name)
	}
	cp := *trg
	if len(trg.Events) > 0 {
		cp.Events = append([]string(nil), trg.Events...)
	}
	return &cp, nil
}

// ListTriggers lists all registered triggers.
func (c *Catalog) ListTriggers() []*Trigger {
	c.mu.RLock()
	defer c.mu.RUnlock()

	result := make([]*Trigger, 0, len(c.triggers))
	for _, t := range c.triggers {
		cp := *t
		result = append(result, &cp)
	}
	return result
}

// GetTableTriggers retrieves all triggers attached to a given table.
func (c *Catalog) GetTableTriggers(tableName string) []*Trigger {
	c.mu.RLock()
	defer c.mu.RUnlock()

	result := make([]*Trigger, 0)
	cleanTbl := strings.ToLower(cleanCatalogIdent(tableName))
	for _, t := range c.triggers {
		if strings.ToLower(cleanCatalogIdent(t.Table)) == cleanTbl {
			cp := *t
			result = append(result, &cp)
		}
	}
	return result
}

// DropTrigger removes a trigger.
func (c *Catalog) DropTrigger(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	key := strings.ToLower(cleanCatalogIdent(name))
	existing, exists := c.triggers[key]
	if !exists {
		return fmt.Errorf("%w: %s", ErrTriggerNotFound, name)
	}
	delete(c.triggers, key)
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			c.triggers[key] = existing
			return err
		}
	}
	return nil
}

// SetTableStats stores or updates CBO statistics for a table.
func (c *Catalog) SetTableStats(tableName string, stats *planner.TableStats) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := strings.ToLower(tableName)
	c.tableStats[key] = stats
	if c.persistenceDir != "" {
		if err := c.persistTableStatsLocked(); err != nil {
			log.Printf("[catalog] failed to persist table stats for %q: %v", tableName, err)
		}
	}
}

// GetTableStats retrieves CBO statistics for a table, falling back to dynamic live count if unanalyzed.
func (c *Catalog) GetTableStats(tableName string) (*planner.TableStats, bool) {
	key := strings.ToLower(tableName)
	c.mu.RLock()
	stats, found := c.tableStats[key]
	c.mu.RUnlock()
	if found && stats != nil {
		return stats, true
	}

	// Dynamic baseline fallback using engine live row count
	type rowCounter interface {
		TableRowCount(tableName string) (int64, error)
	}
	if c.engine != nil {
		if rc, ok := c.engine.(rowCounter); ok {
			if cnt, err := rc.TableRowCount(tableName); err == nil {
				return planner.NewTableStats(tableName, cnt), true
			}
		}
	}

	return nil, false
}

// ListTableStats returns all cached table statistics.
func (c *Catalog) ListTableStats() map[string]*planner.TableStats {
	c.mu.RLock()
	defer c.mu.RUnlock()
	res := make(map[string]*planner.TableStats, len(c.tableStats))
	for k, v := range c.tableStats {
		res[k] = v
	}
	return res
}

// InvalidateTableStats clears cached statistics for a table upon DDL mutations.
func (c *Catalog) InvalidateTableStats(tableName string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.tableStats, tableName)
	if c.persistenceDir != "" {
		if err := c.persistTableStatsLocked(); err != nil {
			log.Printf("[catalog] failed to persist table stats for %q: %v", tableName, err)
		}
	}
}

// CatalogObjects encapsulates serializable catalog metadata objects for persistence.
type CatalogObjects struct {
	Procedures []*Procedure    `json:"procedures,omitempty"`
	Functions  []*Function     `json:"functions,omitempty"`
	Triggers   []*Trigger      `json:"triggers,omitempty"`
	Views      []*View         `json:"views,omitempty"`
	Sequences  []*SequenceDef  `json:"sequences,omitempty"`
	Synonyms   []*SynonymDef   `json:"synonyms,omitempty"`
	Statistics []*StatisticDef `json:"statistics,omitempty"`
}

// SetPersistenceDir sets the directory where catalog statistics and metadata objects are persisted.
// If the directory contains existing statistics (cbo_stats.json) or catalog objects (catalog_objects.json),
// they are automatically loaded into memory.
func (c *Catalog) SetPersistenceDir(dir string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cleanDir := filepath.Clean(dir)
	c.persistenceDir = cleanDir

	// 1. Load CBO table statistics if present
	statsFile := filepath.Join(cleanDir, "cbo_stats.json")
	if _, err := os.Stat(statsFile); err == nil {
		if err := c.loadTableStatsFileLocked(statsFile); err != nil {
			return err
		}
	}

	// 2. Load catalog objects (procedures, functions, triggers, views) if present
	objsFile := filepath.Join(cleanDir, "catalog_objects.json")
	if _, err := os.Stat(objsFile); err == nil {
		if err := c.loadObjectsFileLocked(objsFile); err != nil {
			return err
		}
	}
	return nil
}

func (c *Catalog) listProceduresLocked() []*Procedure {
	res := make([]*Procedure, 0, len(c.procedures))
	for _, p := range c.procedures {
		res = append(res, p)
	}
	return res
}

func (c *Catalog) listFunctionsLocked() []*Function {
	res := make([]*Function, 0, len(c.functions))
	for _, f := range c.functions {
		res = append(res, f)
	}
	return res
}

func (c *Catalog) listTriggersLocked() []*Trigger {
	res := make([]*Trigger, 0, len(c.triggers))
	for _, t := range c.triggers {
		res = append(res, t)
	}
	return res
}

func (c *Catalog) listViewsLocked() []*View {
	res := make([]*View, 0, len(c.views))
	for _, v := range c.views {
		res = append(res, v)
	}
	return res
}

func (c *Catalog) listStatisticsLocked() []*StatisticDef {
	res := make([]*StatisticDef, 0, len(c.statistics))
	for _, s := range c.statistics {
		res = append(res, s)
	}
	return res
}

func (c *Catalog) listSynonymsLocked() []*SynonymDef {
	res := make([]*SynonymDef, 0, len(c.synonyms))
	for _, syn := range c.synonyms {
		cp := *syn
		res = append(res, &cp)
	}
	return res
}

func (c *Catalog) listSequencesLocked() []*SequenceDef {
	res := make([]*SequenceDef, 0, len(c.sequences))
	for _, s := range c.sequences {
		res = append(res, s.Snapshot())
	}
	return res
}

func (c *Catalog) persistObjectsLocked() error {
	if c.persistenceDir == "" {
		return nil
	}
	cleanDir := filepath.Clean(c.persistenceDir)
	targetPath := filepath.Join(cleanDir, "catalog_objects.json")
	if err := os.MkdirAll(cleanDir, 0755); err != nil {
		return fmt.Errorf("failed to create catalog directory: %w", err)
	}

	objs := CatalogObjects{
		Procedures: c.listProceduresLocked(),
		Functions:  c.listFunctionsLocked(),
		Triggers:   c.listTriggersLocked(),
		Views:      c.listViewsLocked(),
		Sequences:  c.listSequencesLocked(),
		Synonyms:   c.listSynonymsLocked(),
		Statistics: c.listStatisticsLocked(),
	}

	data, err := json.MarshalIndent(objs, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to serialize catalog objects: %w", err)
	}
	data = append(data, '\n')

	if err := atomicWriteFile(targetPath, data); err != nil {
		return fmt.Errorf("failed to persist catalog objects file: %w", err)
	}
	return nil
}

// atomicWriteFile writes data to a unique sibling temp file, fsyncs it, and atomically
// renames it into place ([RULE:AtomicSaves], [RULE:PathSecurity]).
func atomicWriteFile(targetPath string, data []byte) error {
	cleanPath := filepath.Clean(targetPath)
	tmpPath := fmt.Sprintf("%s.tmp.%d", cleanPath, time.Now().UnixNano())
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return fmt.Errorf("open temp file: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, cleanPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("atomic rename: %w", err)
	}
	return nil
}

func (c *Catalog) loadObjectsFileLocked(targetPath string) error {
	cleanPath := filepath.Clean(targetPath)
	data, err := os.ReadFile(cleanPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read catalog objects file: %w", err)
	}

	var objs CatalogObjects
	if err := json.Unmarshal(data, &objs); err != nil {
		return fmt.Errorf("failed to parse catalog objects JSON: %w", err)
	}

	for _, p := range objs.Procedures {
		if p == nil {
			continue
		}
		key := strings.ToLower(cleanCatalogIdent(p.Name))
		c.procedures[key] = p
	}
	for _, f := range objs.Functions {
		if f == nil {
			continue
		}
		key := strings.ToLower(cleanCatalogIdent(f.Name))
		c.functions[key] = f
	}
	for _, t := range objs.Triggers {
		if t == nil {
			continue
		}
		key := strings.ToLower(cleanCatalogIdent(t.Name))
		c.triggers[key] = t
	}
	for _, v := range objs.Views {
		if v == nil {
			continue
		}
		key := strings.ToLower(cleanCatalogIdent(v.Name))
		c.views[key] = v
	}
	for _, s := range objs.Sequences {
		if s == nil {
			continue
		}
		key := strings.ToLower(s.Name)
		c.sequences[key] = s
	}
	for _, syn := range objs.Synonyms {
		if syn == nil {
			continue
		}
		key := normalizeSynonymKey(syn.Name)
		c.synonyms[key] = syn
	}
	for _, s := range objs.Statistics {
		if s == nil {
			continue
		}
		key := strings.ToLower(cleanCatalogIdent(s.TableName) + "." + cleanCatalogIdent(s.Name))
		c.statistics[key] = s
	}
	return nil
}

// PersistenceDir returns the currently configured persistence directory.
func (c *Catalog) PersistenceDir() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.persistenceDir
}

// SaveTableStatsToFile saves current table statistics atomically to targetPath.
func (c *Catalog) SaveTableStatsToFile(targetPath string) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.saveStatsToPathLocked(targetPath)
}

// LoadTableStatsFromFile loads table statistics from targetPath.
func (c *Catalog) LoadTableStatsFromFile(targetPath string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loadTableStatsFileLocked(targetPath)
}

func (c *Catalog) saveStatsToPathLocked(targetPath string) error {
	cleanPath := filepath.Clean(targetPath)
	dir := filepath.Dir(cleanPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("failed to create directory %q: %w", dir, err)
	}

	data, err := json.MarshalIndent(c.tableStats, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to serialize CBO table stats: %w", err)
	}
	data = append(data, '\n')

	if err := atomicWriteFile(cleanPath, data); err != nil {
		return fmt.Errorf("failed to persist stats file: %w", err)
	}
	return nil
}

func (c *Catalog) loadTableStatsFileLocked(targetPath string) error {
	cleanPath := filepath.Clean(targetPath)
	data, err := os.ReadFile(cleanPath)
	if err != nil {
		return fmt.Errorf("failed to read CBO stats file: %w", err)
	}

	var statsMap map[string]*planner.TableStats
	if err := json.Unmarshal(data, &statsMap); err != nil {
		return fmt.Errorf("failed to parse CBO stats JSON: %w", err)
	}

	if c.tableStats == nil {
		c.tableStats = make(map[string]*planner.TableStats)
	}
	for k, v := range statsMap {
		c.tableStats[k] = v
	}
	return nil
}

func (c *Catalog) persistTableStatsLocked() error {
	if c.persistenceDir == "" {
		return nil
	}
	statsFile := filepath.Join(c.persistenceDir, "cbo_stats.json")
	return c.saveStatsToPathLocked(statsFile)
}

// CreateView registers a new view. Returns ErrViewExists if a view with that name already exists.
func (c *Catalog) CreateView(v *View) error {
	if err := storage.ValidateIdentifier(cleanCatalogIdent(v.Name)); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	key := strings.ToLower(cleanCatalogIdent(v.Name))
	if _, exists := c.views[key]; exists {
		return fmt.Errorf("%w: %s", ErrViewExists, v.Name)
	}
	now := time.Now()
	v.CreatedAt = now
	v.UpdatedAt = now
	c.views[key] = v
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			delete(c.views, key)
			return err
		}
	}
	return nil
}

// CreateOrReplaceView registers a new view or replaces an existing one.
func (c *Catalog) CreateOrReplaceView(v *View) error {
	if err := storage.ValidateIdentifier(cleanCatalogIdent(v.Name)); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	key := strings.ToLower(cleanCatalogIdent(v.Name))
	now := time.Now()
	existing, exists := c.views[key]
	if exists {
		v.CreatedAt = existing.CreatedAt
	} else {
		v.CreatedAt = now
	}
	v.UpdatedAt = now
	c.views[key] = v
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			if exists {
				c.views[key] = existing
			} else {
				delete(c.views, key)
			}
			return err
		}
	}
	return nil
}

// AlterView updates an existing view and persists the catalog to disk.
func (c *Catalog) AlterView(v *View) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := strings.ToLower(cleanCatalogIdent(v.Name))
	existing, exists := c.views[key]
	if !exists {
		return fmt.Errorf("%w: %s", ErrViewNotFound, v.Name)
	}
	v.CreatedAt = existing.CreatedAt
	v.UpdatedAt = time.Now()
	c.views[key] = v
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			c.views[key] = existing
			return err
		}
	}
	return nil
}

// GetView retrieves a view by name.
// Returns a defensive copy to prevent data races and unauthorized internal mutations ([RULE:ConcurrencySafety]).
func (c *Catalog) GetView(name string) (*View, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	key := strings.ToLower(cleanCatalogIdent(name))
	v, exists := c.views[key]
	if !exists {
		return nil, fmt.Errorf("%w: %s", ErrViewNotFound, name)
	}
	cp := *v
	return &cp, nil
}

// DropView removes a view by name. Returns ErrViewNotFound if not registered.
func (c *Catalog) DropView(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := strings.ToLower(cleanCatalogIdent(name))
	existing, exists := c.views[key]
	if !exists {
		return fmt.Errorf("%w: %s", ErrViewNotFound, name)
	}
	delete(c.views, key)
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			c.views[key] = existing
			return err
		}
	}
	return nil
}

// ListViews returns all registered views.
// Returns defensive copies to ensure safe concurrent access.
func (c *Catalog) ListViews() []*View {
	c.mu.RLock()
	defer c.mu.RUnlock()
	result := make([]*View, 0, len(c.views))
	for _, v := range c.views {
		cp := *v
		result = append(result, &cp)
	}
	return result
}

// CreateStatistics registers an extended statistics definition in the catalog (C-5).
func (c *Catalog) CreateStatistics(stat *StatisticDef) error {
	if err := storage.ValidateIdentifier(cleanCatalogIdent(stat.Name)); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	key := strings.ToLower(cleanCatalogIdent(stat.TableName) + "." + cleanCatalogIdent(stat.Name))
	existing, exists := c.statistics[key]
	c.statistics[key] = stat
	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			if exists {
				c.statistics[key] = existing
			} else {
				delete(c.statistics, key)
			}
			return err
		}
	}
	return nil
}

// DropStatistics removes an extended statistics definition from the catalog and cached table stats (C-5).
func (c *Catalog) DropStatistics(tableName, statName string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cleanTbl := cleanCatalogIdent(tableName)
	cleanStat := cleanCatalogIdent(statName)

	var deletedKey string
	var deletedStat *StatisticDef
	if cleanTbl == "" {
		foundKey := ""
		for k, s := range c.statistics {
			if strings.EqualFold(s.Name, cleanStat) {
				foundKey = k
				cleanTbl = s.TableName
				break
			}
		}
		if foundKey != "" {
			deletedKey = foundKey
			deletedStat = c.statistics[foundKey]
			delete(c.statistics, foundKey)
		}
	} else {
		key := strings.ToLower(cleanTbl + "." + cleanStat)
		deletedKey = key
		deletedStat = c.statistics[key]
		delete(c.statistics, key)
	}

	if c.persistenceDir != "" {
		if err := c.persistObjectsLocked(); err != nil {
			if deletedKey != "" && deletedStat != nil {
				c.statistics[deletedKey] = deletedStat
			}
			return err
		}
	}

	if ts, ok := c.tableStats[strings.ToLower(cleanTbl)]; ok && ts != nil {
		prevMulti := ts.MultiColumns
		var remaining []*planner.MultiColumnStats
		for _, ms := range ts.MultiColumns {
			if !strings.EqualFold(ms.Name, cleanStat) {
				remaining = append(remaining, ms)
			}
		}
		ts.MultiColumns = remaining
		if c.persistenceDir != "" {
			if err := c.persistTableStatsLocked(); err != nil {
				ts.MultiColumns = prevMulti
				if deletedKey != "" && deletedStat != nil {
					c.statistics[deletedKey] = deletedStat
				}
				return err
			}
		}
	}
	return nil
}

// GetStatistics retrieves an extended statistics definition by table and stat name (C-5).
func (c *Catalog) GetStatistics(tableName, statName string) (*StatisticDef, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	key := strings.ToLower(cleanCatalogIdent(tableName) + "." + cleanCatalogIdent(statName))
	stat, ok := c.statistics[key]
	if !ok || stat == nil {
		return nil, false
	}
	cp := *stat
	if len(stat.Columns) > 0 {
		cp.Columns = make([]string, len(stat.Columns))
		copy(cp.Columns, stat.Columns)
	}
	return &cp, true
}

// ListStatistics lists all extended statistics definitions for a given table (C-5).
func (c *Catalog) ListStatistics(tableName string) []*StatisticDef {
	c.mu.RLock()
	defer c.mu.RUnlock()
	cleanTbl := strings.ToLower(cleanCatalogIdent(tableName))
	var res []*StatisticDef
	for _, s := range c.statistics {
		if strings.ToLower(cleanCatalogIdent(s.TableName)) == cleanTbl {
			cp := *s
			if len(s.Columns) > 0 {
				cp.Columns = make([]string, len(s.Columns))
				copy(cp.Columns, s.Columns)
			}
			res = append(res, &cp)
		}
	}
	return res
}

// DumpSchemaDDL exports the entire database schema (sequences, tables, indexes, views,
// functions, procedures, and triggers) as a deterministic SQL DDL script.
func (c *Catalog) DumpSchemaDDL() (string, error) {
	if c == nil || c.engine == nil {
		return "", fmt.Errorf("catalog or storage engine is nil")
	}

	var sb strings.Builder
	sb.WriteString("-- LionSQL Schema Dump\n\n")

	// 1. Sequences
	seqs := c.ListSequences()
	sort.Slice(seqs, func(i, j int) bool { return seqs[i].Name < seqs[j].Name })
	for _, seq := range seqs {
		snap := seq.Snapshot()
		fmt.Fprintf(&sb, "CREATE SEQUENCE %s START WITH %d INCREMENT BY %d", snap.Name, snap.StartWith, snap.Increment)
		if snap.MinValue != 0 {
			fmt.Fprintf(&sb, " MINVALUE %d", snap.MinValue)
		}
		if snap.MaxValue != 0 {
			fmt.Fprintf(&sb, " MAXVALUE %d", snap.MaxValue)
		}
		if snap.Cycle {
			sb.WriteString(" CYCLE")
		}
		sb.WriteString(";\n")
	}
	if len(seqs) > 0 {
		sb.WriteString("\n")
	}

	// 2. Tables (topologically ordered so FK parents precede children)
	rawTables, err := c.engine.ListTables()
	if err != nil {
		return "", fmt.Errorf("failed to list tables: %w", err)
	}
	var userTables []*storage.TableSchema
	for _, tbl := range rawTables {
		if tbl == nil {
			continue
		}
		lower := strings.ToLower(tbl.Name)
		if strings.HasPrefix(lower, "__temp_") || strings.HasPrefix(lower, "__tv_") || strings.HasPrefix(lower, "__var_") {
			continue
		}
		userTables = append(userTables, tbl)
	}
	sortTablesForDDL(userTables)

	for _, tbl := range userTables {
		writeTableDDL(&sb, tbl)
		sb.WriteString("\n")
	}

	// 3. Views
	views := c.ListViews()
	sort.Slice(views, func(i, j int) bool { return views[i].Name < views[j].Name })
	for _, v := range views {
		q := strings.TrimSpace(v.Query)
		if len(q) >= 6 && strings.EqualFold(q[:6], "CREATE") {
			sb.WriteString(ensureTrailingSemicolon(q))
		} else {
			fmt.Fprintf(&sb, "CREATE VIEW %s AS %s;", v.Name, strings.TrimSuffix(q, ";"))
		}
		sb.WriteString("\n\n")
	}

	// 4. Functions, Procedures, Triggers
	funcs := c.ListFunctions()
	sort.Slice(funcs, func(i, j int) bool { return funcs[i].Name < funcs[j].Name })
	for _, fn := range funcs {
		if body := strings.TrimSpace(fn.Body); body != "" {
			sb.WriteString(ensureTrailingSemicolon(body))
			sb.WriteString("\n\n")
		}
	}

	procs := c.ListProcedures()
	sort.Slice(procs, func(i, j int) bool { return procs[i].Name < procs[j].Name })
	for _, pr := range procs {
		if body := strings.TrimSpace(pr.Body); body != "" {
			sb.WriteString(ensureTrailingSemicolon(body))
			sb.WriteString("\n\n")
		}
	}

	trigs := c.ListTriggers()
	sort.Slice(trigs, func(i, j int) bool { return trigs[i].Name < trigs[j].Name })
	for _, tr := range trigs {
		if body := strings.TrimSpace(tr.Body); body != "" {
			sb.WriteString(ensureTrailingSemicolon(body))
			sb.WriteString("\n\n")
		}
	}

	syns := c.ListSynonyms()
	for _, syn := range syns {
		fmt.Fprintf(&sb, "CREATE SYNONYM %s FOR %s;\n", syn.Name, syn.BaseObjectName)
	}
	if len(syns) > 0 {
		sb.WriteString("\n")
	}

	return sb.String(), nil
}

func sortTablesForDDL(tables []*storage.TableSchema) {
	sort.Slice(tables, func(i, j int) bool {
		return strings.ToLower(tables[i].Name) < strings.ToLower(tables[j].Name)
	})
	byName := make(map[string]*storage.TableSchema, len(tables))
	for _, t := range tables {
		byName[strings.ToLower(t.Name)] = t
	}
	visited := make(map[string]int, len(tables)) // 0=unvisited, 1=visiting, 2=done
	ordered := make([]*storage.TableSchema, 0, len(tables))
	var visit func(t *storage.TableSchema)
	visit = func(t *storage.TableSchema) {
		key := strings.ToLower(t.Name)
		if visited[key] != 0 {
			return
		}
		visited[key] = 1
		for _, fk := range t.ForeignKeys {
			if parent, ok := byName[strings.ToLower(fk.ParentTable)]; ok {
				visit(parent)
			}
		}
		visited[key] = 2
		ordered = append(ordered, t)
	}
	for _, t := range tables {
		visit(t)
	}
	copy(tables, ordered)
}

func writeTableDDL(sb *strings.Builder, tbl *storage.TableSchema) {
	fmt.Fprintf(sb, "CREATE TABLE %s (\n", tbl.Name)
	var defs []string
	var pkCols []string

	for _, col := range tbl.Columns {
		if col.Hidden {
			continue
		}
		if col.PrimaryKey {
			pkCols = append(pkCols, col.Name)
		}
		var colDef strings.Builder
		colDef.WriteString("  ")
		colDef.WriteString(col.Name)
		if col.HasComputedExpr() {
			fmt.Fprintf(&colDef, " AS (%s)", col.ComputedExpr)
		} else {
			colDef.WriteByte(' ')
			colDef.WriteString(formatSchemaColType(col))
			if col.Identity {
				fmt.Fprintf(&colDef, " IDENTITY(%d,%d)", col.GetIdentitySeed(), col.GetIdentityIncrement())
			}
			if !col.Nullable || col.PrimaryKey {
				colDef.WriteString(" NOT NULL")
			}
			if col.Default != "" {
				fmt.Fprintf(&colDef, " DEFAULT %s", col.Default)
			}
			if col.CheckExpr != "" {
				fmt.Fprintf(&colDef, " CHECK (%s)", col.CheckExpr)
			}
		}
		defs = append(defs, colDef.String())
	}

	if len(pkCols) > 0 {
		defs = append(defs, fmt.Sprintf("  PRIMARY KEY (%s)", strings.Join(pkCols, ", ")))
	}
	for _, chk := range tbl.CheckConstraints {
		if strings.TrimSpace(chk) != "" {
			defs = append(defs, fmt.Sprintf("  CHECK (%s)", chk))
		}
	}
	for _, fk := range tbl.ForeignKeys {
		var fkDef strings.Builder
		if fk.Name != "" {
			fmt.Fprintf(&fkDef, "  CONSTRAINT %s ", fk.Name)
		} else {
			fkDef.WriteString("  ")
		}
		fmt.Fprintf(&fkDef, "FOREIGN KEY (%s) REFERENCES %s (%s)",
			strings.Join(fk.ChildColumns, ", "),
			fk.ParentTable,
			strings.Join(fk.ParentColumns, ", "))
		if fk.OnDelete != storage.ActionNoAction {
			fmt.Fprintf(&fkDef, " ON DELETE %s", fk.OnDelete.String())
		}
		if fk.OnUpdate != storage.ActionNoAction {
			fmt.Fprintf(&fkDef, " ON UPDATE %s", fk.OnUpdate.String())
		}
		defs = append(defs, fkDef.String())
	}

	sb.WriteString(strings.Join(defs, ",\n"))
	sb.WriteString("\n)")
	if tbl.Partition != nil && tbl.Partition.Expr != "" {
		fmt.Fprintf(sb, " PARTITION BY %s", tbl.Partition.Expr)
	}
	var withOpts []string
	if tbl.Durability != "" && tbl.Durability != storage.DurabilitySchemaAndData {
		withOpts = append(withOpts, fmt.Sprintf("DURABILITY = %s", tbl.Durability))
	}
	if tbl.TTLColumn != "" {
		withOpts = append(withOpts, fmt.Sprintf("TTL_COLUMN = '%s'", tbl.TTLColumn))
	}
	if len(withOpts) > 0 {
		fmt.Fprintf(sb, " WITH (%s)", strings.Join(withOpts, ", "))
	}
	sb.WriteString(";\n")

	for _, idx := range tbl.Indexes {
		uniqueKw := ""
		if idx.Unique {
			uniqueKw = "UNIQUE "
		}
		target := strings.Join(idx.Columns, ", ")
		if idx.Expression != "" {
			target = fmt.Sprintf("(%s)", idx.Expression)
		}
		fmt.Fprintf(sb, "CREATE %sINDEX %s ON %s (%s)", uniqueKw, idx.Name, tbl.Name, target)
		if len(idx.IncludeCols) > 0 {
			fmt.Fprintf(sb, " INCLUDE (%s)", strings.Join(idx.IncludeCols, ", "))
		}
		if idx.WhereClause != "" {
			fmt.Fprintf(sb, " WHERE %s", idx.WhereClause)
		}
		sb.WriteString(";\n")
	}
}

func formatSchemaColType(col storage.Column) string {
	if col.RawType != "" {
		return col.RawType
	}
	switch col.Type {
	case storage.TypeVarChar:
		if col.Precision > 0 {
			return fmt.Sprintf("VARCHAR(%d)", col.Precision)
		}
		return "VARCHAR"
	case storage.TypeDecimal:
		if col.Precision > 0 {
			return fmt.Sprintf("DECIMAL(%d,%d)", col.Precision, col.Scale)
		}
		return "DECIMAL"
	default:
		return col.Type.String()
	}
}

func ensureTrailingSemicolon(s string) string {
	if strings.HasSuffix(s, ";") {
		return s
	}
	return s + ";"
}
