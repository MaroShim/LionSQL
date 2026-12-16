package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// ColumnIndexMap provides O(1) integer offset mapping for column names, aliases, and table prefixes.
type ColumnIndexMap struct {
	indices   map[string]int
	cols      []string
	types     map[string]storage.DataType
	tableCols map[string][]string
	pkCols    map[string][]string
}

// TableColumns returns the unqualified column names belonging to the specified table/alias.
func (m *ColumnIndexMap) TableColumns(table string) []string {
	if m == nil || m.tableCols == nil {
		return nil
	}
	clean := strings.ToLower(cleanIdentifierParts(table))
	return m.tableCols[clean]
}

// TablePrimaryKeys returns the primary key column names belonging to the specified table/alias.
func (m *ColumnIndexMap) TablePrimaryKeys(table string) []string {
	if m == nil || m.pkCols == nil {
		return nil
	}
	clean := strings.ToLower(cleanIdentifierParts(table))
	return m.pkCols[clean]
}

// IsTablePKCovered checks if all primary key columns of the given table/alias are present in groupKeySet.
func (m *ColumnIndexMap) IsTablePKCovered(table string, groupKeySet map[string]struct{}) bool {
	if m == nil || len(m.pkCols) == 0 {
		return false
	}
	clean := strings.ToLower(cleanIdentifierParts(table))
	_, bareTbl, hasBare := proc.ParseQualifiedIdent(clean)
	pks, ok := m.pkCols[clean]
	if (!ok || len(pks) == 0) && hasBare && bareTbl != clean {
		pks, ok = m.pkCols[bareTbl]
	}
	if !ok || len(pks) == 0 {
		return false
	}
	for _, pk := range pks {
		lowerPK := strings.ToLower(cleanIdentifierParts(pk))
		if _, ok := groupKeySet[clean+"."+lowerPK]; ok {
			continue
		}
		if _, ok := groupKeySet[lowerPK]; ok {
			continue
		}
		if hasBare && bareTbl != clean {
			if _, ok := groupKeySet[bareTbl+"."+lowerPK]; ok {
				continue
			}
		}
		return false
	}
	return true
}

// IsColumnCoveredByPK checks if the column belongs to a table whose primary key is covered in groupKeySet.
func (m *ColumnIndexMap) IsColumnCoveredByPK(colName string, groupKeySet map[string]struct{}) bool {
	if m == nil || len(m.pkCols) == 0 {
		return false
	}
	clean := strings.ToLower(cleanIdentifierParts(colName))
	if dotIdx := strings.Index(clean, "."); dotIdx != -1 {
		tbl := clean[:dotIdx]
		return m.IsTablePKCovered(tbl, groupKeySet)
	}
	// Unqualified column: find matching table
	for tbl, cols := range m.tableCols {
		for _, col := range cols {
			if strings.EqualFold(cleanIdentifierParts(col), clean) {
				if m.IsTablePKCovered(tbl, groupKeySet) {
					return true
				}
			}
		}
	}
	return false
}

type colIndexCacheKey struct {
	name    string
	gen     uint64
	numCols int
	alias   string
}

const maxExecGlobalCacheEntries = 4096

var (
	colIndexMapCache      sync.Map // colIndexCacheKey -> *ColumnIndexMap
	colIndexMapCacheCount atomic.Int64
)

// NewColumnIndexMap builds (or returns a cached immutable) ColumnIndexMap from a TableSchema and optional alias.
func NewColumnIndexMap(schema *storage.TableSchema, alias string) *ColumnIndexMap {
	if schema != nil {
		key := colIndexCacheKey{
			name:    schema.Name,
			gen:     schema.Generation,
			numCols: len(schema.Columns),
			alias:   alias,
		}
		if cached, ok := colIndexMapCache.Load(key); ok {
			cm := cached.(*ColumnIndexMap)
			if len(cm.cols) == len(schema.Columns) {
				match := true
				for i := range schema.Columns {
					if cm.cols[i] != schema.Columns[i].Name {
						match = false
						break
					}
				}
				if match {
					return cm
				}
			}
		}
	}
	colCount := 0
	if schema != nil {
		colCount = len(schema.Columns)
	}
	m := &ColumnIndexMap{
		indices:   make(map[string]int, colCount*4),
		types:     make(map[string]storage.DataType, colCount*4),
		tableCols: make(map[string][]string, 4),
		pkCols:    make(map[string][]string, 4),
	}
	if schema != nil {
		m.cols = make([]string, len(schema.Columns))
		cleanAlias := cleanIdentifierParts(alias)
		cleanSchema := cleanIdentifierParts(schema.Name)
		colNames := make([]string, len(schema.Columns))
		var pks []string
		for i, c := range schema.Columns {
			m.cols[i] = c.Name
			cleanCol := cleanIdentifierParts(c.Name)
			colNames[i] = cleanCol
			if c.PrimaryKey {
				pks = append(pks, cleanCol)
			}
			m.indices[c.Name] = i
			m.indices[strings.ToLower(c.Name)] = i
			m.indices[cleanCol] = i
			m.indices[strings.ToLower(cleanCol)] = i
			m.types[c.Name] = c.Type
			m.types[strings.ToLower(c.Name)] = c.Type
			m.types[cleanCol] = c.Type
			m.types[strings.ToLower(cleanCol)] = c.Type
			if alias != "" {
				m.indices[alias+"."+c.Name] = i
				m.indices[strings.ToLower(alias+"."+c.Name)] = i
				m.indices[cleanAlias+"."+cleanCol] = i
				m.indices[strings.ToLower(cleanAlias+"."+cleanCol)] = i
				m.types[alias+"."+c.Name] = c.Type
				m.types[strings.ToLower(alias+"."+c.Name)] = c.Type
				m.types[cleanAlias+"."+cleanCol] = c.Type
				m.types[strings.ToLower(cleanAlias+"."+cleanCol)] = c.Type
			} else if schema.Name != "" {
				m.indices[schema.Name+"."+c.Name] = i
				m.indices[strings.ToLower(schema.Name+"."+c.Name)] = i
				m.indices[cleanSchema+"."+cleanCol] = i
				m.indices[strings.ToLower(cleanSchema+"."+cleanCol)] = i
				m.types[schema.Name+"."+c.Name] = c.Type
				m.types[strings.ToLower(schema.Name+"."+c.Name)] = c.Type
				m.types[cleanSchema+"."+cleanCol] = c.Type
				m.types[strings.ToLower(cleanSchema+"."+cleanCol)] = c.Type
			}
		}
		registerTable := func(tbl string) {
			if tbl == "" {
				return
			}
			tblLower := strings.ToLower(cleanIdentifierParts(tbl))
			m.tableCols[tblLower] = colNames
			if len(pks) > 0 {
				m.pkCols[tblLower] = pks
			}
			if q, bare, ok := proc.ParseQualifiedIdent(tblLower); ok && q != "" {
				m.tableCols[bare] = colNames
				if len(pks) > 0 {
					m.pkCols[bare] = pks
				}
			}
		}
		if cleanAlias != "" {
			registerTable(cleanAlias)
		}
		if cleanSchema != "" {
			registerTable(cleanSchema)
		}
		key := colIndexCacheKey{
			name:    schema.Name,
			gen:     schema.Generation,
			numCols: len(schema.Columns),
			alias:   alias,
		}
		if colIndexMapCacheCount.Load() < maxExecGlobalCacheEntries {
			if _, loaded := colIndexMapCache.LoadOrStore(key, m); !loaded {
				colIndexMapCacheCount.Add(1)
			}
		}
	}
	return m
}

// NewColumnIndexMapFromCols builds a ColumnIndexMap from a simple list of column names.
func NewColumnIndexMapFromCols(cols []string) *ColumnIndexMap {
	m := &ColumnIndexMap{
		indices: make(map[string]int, len(cols)*2),
		cols:    cols,
	}
	for i, c := range cols {
		cleanCol := strings.Trim(c, "[]\"'`")
		m.indices[c] = i
		m.indices[strings.ToLower(c)] = i
		m.indices[cleanCol] = i
		m.indices[strings.ToLower(cleanCol)] = i
		if dotIdx := strings.Index(c, "."); dotIdx != -1 {
			bare := c[dotIdx+1:]
			cleanBare := strings.Trim(bare, "[]\"'`")
			if _, exists := m.indices[bare]; !exists {
				m.indices[bare] = i
				m.indices[strings.ToLower(bare)] = i
			}
			if _, exists := m.indices[cleanBare]; !exists {
				m.indices[cleanBare] = i
				m.indices[strings.ToLower(cleanBare)] = i
			}
		}
	}
	return m
}

func cleanIdentifierParts(name string) string {
	parts := sqlutil.SplitTopLevel(name, '.')
	for i, p := range parts {
		parts[i] = strings.Trim(strings.TrimSpace(p), "[]\"`")
	}
	return strings.Join(parts, ".")
}

// Index returns the slice offset for a given column name or prefix.
func (m *ColumnIndexMap) Index(name string) (int, bool) {
	if m == nil || m.indices == nil {
		return -1, false
	}
	idx, ok := m.indices[name]
	if !ok {
		idx, ok = m.indices[strings.ToLower(name)]
	}
	if !ok {
		cleaned := cleanIdentifierParts(name)
		if cleaned != name {
			idx, ok = m.indices[cleaned]
			if !ok {
				idx, ok = m.indices[strings.ToLower(cleaned)]
			}
		}
	}
	return idx, ok
}

// Columns returns the canonical column names in order.
func (m *ColumnIndexMap) Columns() []string {
	if m == nil {
		return nil
	}
	return m.cols
}

// Tuple represents a single row passing through the Volcano execution pipeline.
// Backed by a slice of values and a shared ColumnIndexMap for zero-allocation column resolution.
type Tuple struct {
	Values []any
	Index  *ColumnIndexMap
	Lazy   *storage.LazyTuple
	Raw    []byte
	Schema *storage.TableSchema
}

// IsNil returns true if the tuple is empty or uninitialized.
func (t Tuple) IsNil() bool {
	return t.Values == nil && t.Index == nil && t.Lazy == nil && len(t.Raw) == 0
}

// Get returns the value for the given column name or expression.
func (t Tuple) Get(col string) any {
	val, _ := t.GetOK(col)
	return val
}

// GetIdx returns the value for the given physical column index in O(1) time,
// bypassing any string hashing, lowercasing, or map lookups.
func (t Tuple) GetIdx(idx int) (any, bool) {
	if idx < 0 {
		return nil, false
	}
	if idx < len(t.Values) && t.Values[idx] != nil {
		return t.Values[idx], true
	}
	if len(t.Raw) > 0 && t.Schema != nil {
		val, err := storage.ExtractColumnFromTuple(t.Schema, t.Raw, idx)
		if err == nil {
			formatted := formatStorageVal(val)
			if idx < len(t.Values) {
				t.Values[idx] = formatted
			}
			return formatted, true
		}
	}
	if t.Lazy != nil {
		val, err := t.Lazy.Get(idx)
		if err == nil {
			formatted := formatStorageVal(val)
			if idx < len(t.Values) {
				t.Values[idx] = formatted
			}
			return formatted, true
		}
	}
	if idx >= len(t.Values) {
		if t.Index != nil && idx < len(t.Index.cols) {
			return nil, true
		}
		return nil, false
	}
	return t.Values[idx], true
}

// GetOK returns the value and whether the column exists in the tuple schema.
func (t Tuple) GetOK(col string) (any, bool) {
	if t.Index == nil {
		return nil, false
	}
	idx, ok := t.Index.Index(col)
	if !ok || idx < 0 {
		return nil, false
	}
	return t.GetIdx(idx)
}

// Set sets the value for a column name.
func (t Tuple) Set(col string, val any) {
	if t.Index == nil {
		return
	}
	idx, ok := t.Index.Index(col)
	if ok && idx >= 0 && idx < len(t.Values) {
		t.Values[idx] = val
	}
}

// PadToSchema defensibly ensures that t.Values has at least len(t.Index.cols) elements,
// padding missing trailing columns with nil (NULL) without modifying existing values ([RULE:DefensiveIndexing]).
func (t *Tuple) PadToSchema() {
	if t == nil || t.Index == nil {
		return
	}
	n := len(t.Index.cols)
	if len(t.Values) < n {
		padded := make([]any, n)
		copy(padded, t.Values)
		t.Values = padded
	}
}

// Materialize forces decoding of any underlying storage.LazyTuple or Raw tuple into the Values slice.
func (t *Tuple) Materialize() {
	if t == nil {
		return
	}
	if len(t.Raw) > 0 && t.Schema != nil && len(t.Values) < len(t.Schema.Columns) {
		row, err := storage.DecodeTupleToRow(t.Schema, t.Raw)
		if err != nil {
			log.Printf("[execution] tuple decode error: %v", err)
		} else {
			t.Values = make([]any, len(row.Values))
			for i, v := range row.Values {
				t.Values[i] = formatStorageVal(v)
			}
			t.Raw = nil
		}
	}
	if t.Lazy != nil {
		if _, err := t.Lazy.MaterializeRow(); err != nil {
			log.Printf("[execution] lazy tuple materialize error: %v", err)
		}
		dec := t.Lazy.DecodedValues()
		targetLen := len(t.Values)
		if len(dec) > targetLen {
			targetLen = len(dec)
		}
		if t.Index != nil && len(t.Index.cols) > targetLen {
			targetLen = len(t.Index.cols)
		}
		if targetLen > len(t.Values) {
			padded := make([]any, targetLen)
			copy(padded, t.Values)
			t.Values = padded
		}
		for i := 0; i < len(dec) && i < len(t.Values); i++ {
			if t.Values[i] == nil {
				t.Values[i] = formatStorageVal(dec[i])
			}
		}
		t.Lazy = nil
	}
	t.PadToSchema()
}

// ToMap converts the slice-backed Tuple to a map[string]any for final serialization.
func (t Tuple) ToMap() map[string]any {
	if t.Index == nil {
		return nil
	}
	t.Materialize()
	res := make(map[string]any, len(t.Index.cols))

	for i, col := range t.Index.cols {
		var v any
		if i < len(t.Values) {
			v = t.Values[i]
			if sv, ok := v.(storage.Value); ok {
				v = sv.Interface()
			}
			if dec, ok := v.(storage.Decimal); ok {
				v = dec.String()
			}
		}
		res[col] = v
	}
	return res
}

// ToRow converts the slice-backed Tuple to a storage.Row according to column order or schema.
func (t Tuple) ToRow(schema *storage.TableSchema) storage.Row {
	if t.Lazy != nil {
		if row, err := t.Lazy.MaterializeRow(); err == nil {
			return row
		}
	}
	if schema != nil {
		vals := make([]storage.Value, len(schema.Columns))
		for i, col := range schema.Columns {
			if v, ok := t.GetOK(col.Name); ok {
				vals[i] = anyToStorageValue(v, col.Type)
			} else {
				vals[i] = storage.NullValue(col.Type)
			}
		}
		return storage.Row{Values: vals}
	}
	vals := make([]storage.Value, len(t.Values))
	for i, v := range t.Values {
		vals[i] = anyToStorageValue(v, storage.TypeUnknown)
	}
	return storage.Row{Values: vals}
}

func anyToStorageValue(v any, defaultType storage.DataType) storage.Value {
	if v == nil {
		return storage.NullValue(defaultType)
	}
	switch val := v.(type) {
	case storage.Value:
		return val
	case int64:
		return storage.IntValue(val)
	case int:
		return storage.IntValue(int64(val))
	case float64:
		return storage.FloatValue(val)
	case string:
		return storage.StringValue(val)
	case bool:
		return storage.BoolValue(val)
	case time.Time:
		return storage.DateTimeValue(val)
	case storage.Decimal:
		return storage.DecimalValueFromDecimal(val)
	default:
		return storage.StringValue(fmt.Sprintf("%v", v))
	}
}

// ToEvalMap returns a map of all column names, aliases, table prefixes, and expressions for AST evaluation.
func (t Tuple) ToEvalMap() map[string]any {
	if t.Index == nil {
		return nil
	}
	t.Materialize()
	res := make(map[string]any, len(t.Index.indices))
	for k, idx := range t.Index.indices {
		if idx >= 0 {
			var v any
			if val, ok := t.GetIdx(idx); ok {
				v = val
			} else if idx < len(t.Values) {
				v = t.Values[idx]
			}
			res[k] = v
		}
	}
	if len(t.Index.types) > 0 {
		res["__col_types"] = t.Index.types
	}
	return res
}

// MarshalJSON serializes the tuple as JSON using its ToMap representation.
func (t Tuple) MarshalJSON() ([]byte, error) {
	return json.Marshal(t.ToMap())
}

// UnmarshalJSON deserializes a JSON object into a slice-backed Tuple.
func (t *Tuple) UnmarshalJSON(data []byte) error {
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	cols := make([]string, 0, len(m))
	for k := range m {
		cols = append(cols, k)
	}
	sort.Strings(cols)
	*t = NewTupleFromMap(m, cols)
	return nil
}

// CloneTuple creates a copy of the tuple with its own Values slice.
func CloneTuple(t Tuple) Tuple {
	if t.IsNil() {
		return Tuple{}
	}
	t.Materialize()
	clonedVals := make([]any, len(t.Values))
	copy(clonedVals, t.Values)
	return Tuple{
		Values: clonedVals,
		Index:  t.Index,
	}
}

// NewTupleFromMap constructs a Tuple from a map given a list of columns.
func NewTupleFromMap(m map[string]any, cols []string) Tuple {
	idxMap := NewColumnIndexMapFromCols(cols)
	vals := make([]any, len(cols))
	for i, c := range cols {
		if v, ok := m[c]; ok {
			vals[i] = v
		} else if v, ok := m[strings.ToLower(c)]; ok {
			vals[i] = v
		}
	}
	return Tuple{
		Values: vals,
		Index:  idxMap,
	}
}

var tupleValuesPool = sync.Pool{
	New: func() any {
		s := make([]any, 0, 16)
		return &s
	},
}

// AcquireValuesSlice fetches a reusable []any slice with at least length size.
func AcquireValuesSlice(size int) []any {
	ptr := tupleValuesPool.Get().(*[]any)
	s := *ptr
	if cap(s) < size {
		return make([]any, size)
	}
	s = s[:size]
	for i := 0; i < size; i++ {
		s[i] = nil
	}
	return s
}

// ReleaseValuesSlice returns the slice to the pool if it fits within defensive thresholds.
func ReleaseValuesSlice(s []any) {
	if cap(s) > 128 {
		return
	}
	// Zero out backing array up to capacity to eliminate GC retention of previous query objects ([RULE:ZeroAllocation])
	if cap(s) > 0 {
		clear(s[:cap(s)])
		s = s[:0]
	}
	tupleValuesPool.Put(&s)
}

// Iterator is the canonical Volcano-style (pull-based) relational execution operator.
type Iterator interface {
	// Open initializes the operator and its children.
	Open(ctx context.Context) error

	// Next pulls the next tuple from the operator pipeline.
	// Returns (Tuple, nil) when a tuple is available, or (Tuple{}, io.EOF) when iteration finishes.
	Next(ctx context.Context) (Tuple, error)

	// Close releases any allocated resources (cursors, buffers, file handles).
	Close() error

	// Schema returns the output column names for this operator.
	Schema() []string

	// ColIndexMap returns the column index map for O(1) resolution and join composition.
	ColIndexMap() *ColumnIndexMap
}

// EarlyAbortable is an optional interface implemented by execution iterators
// that can immediately terminate underlying scans and release resources upon short-circuit (e.g. LIMIT or EXISTS).
type EarlyAbortable interface {
	EarlyAbort()
}

// EmptyIterator represents an empty dataset producing 0 tuples (io.EOF immediately).
type EmptyIterator struct {
	schema []string
	colMap *ColumnIndexMap
}

// NewEmptyIterator creates a new EmptyIterator with the given schema and column index map.
func NewEmptyIterator(schema []string, colMap *ColumnIndexMap) *EmptyIterator {
	if colMap == nil {
		indices := make(map[string]int, len(schema))
		for i, c := range schema {
			indices[c] = i
			indices[strings.ToLower(c)] = i
		}
		colMap = &ColumnIndexMap{
			indices:   indices,
			cols:      schema,
			tableCols: make(map[string][]string),
		}
	}
	return &EmptyIterator{
		schema: schema,
		colMap: colMap,
	}
}

func (e *EmptyIterator) Open(ctx context.Context) error { return nil }
func (e *EmptyIterator) Next(ctx context.Context) (Tuple, error) { return Tuple{}, io.EOF }
func (e *EmptyIterator) Close() error { return nil }
func (e *EmptyIterator) Schema() []string { return e.schema }
func (e *EmptyIterator) ColIndexMap() *ColumnIndexMap { return e.colMap }

// MergeColumnIndexMaps merges two ColumnIndexMaps side-by-side for join operations.
func MergeColumnIndexMaps(left, right *ColumnIndexMap) *ColumnIndexMap {
	var leftCols, rightCols []string
	if left != nil {
		leftCols = left.cols
	}
	if right != nil {
		rightCols = right.cols
	}
	combinedCols := make([]string, 0, len(leftCols)+len(rightCols))
	combinedCols = append(combinedCols, leftCols...)
	combinedCols = append(combinedCols, rightCols...)

	m := &ColumnIndexMap{
		indices:   make(map[string]int),
		cols:      combinedCols,
		tableCols: make(map[string][]string),
		pkCols:    make(map[string][]string),
	}
	if left != nil {
		for k, idx := range left.indices {
			m.indices[k] = idx
		}
		for k, v := range left.tableCols {
			m.tableCols[k] = v
		}
		for k, v := range left.pkCols {
			m.pkCols[k] = v
		}
	}
	leftLen := len(leftCols)
	if left != nil && leftLen == 0 && len(left.indices) > 0 {
		maxIdx := -1
		for _, idx := range left.indices {
			if idx > maxIdx {
				maxIdx = idx
			}
		}
		leftLen = maxIdx + 1
	}
	if right != nil {
		for k, idx := range right.indices {
			if strings.Contains(k, ".") {
				m.indices[k] = leftLen + idx
			} else if _, exists := m.indices[k]; !exists {
				m.indices[k] = leftLen + idx
			}
		}
		for k, v := range right.tableCols {
			m.tableCols[k] = v
		}
		for k, v := range right.pkCols {
			m.pkCols[k] = v
		}
	}
	return m
}

// FormatRecord converts a storage.Record into a Tuple using a precomputed ColumnIndexMap.
func FormatRecord(rec storage.Record, schema *storage.TableSchema, alias string, colMap *ColumnIndexMap) Tuple {
	if rec == nil || schema == nil {
		return Tuple{}
	}
	if colMap == nil {
		colMap = NewColumnIndexMap(schema, alias)
	}

	n := len(schema.Columns)
	vals := make([]any, n)
	for i, c := range schema.Columns {
		if stVal, ok := rec[c.Name]; ok {
			if !stVal.IsNull && stVal.Type == storage.TypeInt && c.Precision > 0 {
				stVal.Precision = c.Precision
				vals[i] = stVal
			} else {
				vals[i] = formatStorageVal(stVal)
			}
		}
	}

	t := Tuple{
		Values: vals,
		Index:  colMap,
	}

	for i, c := range schema.Columns {
		if c.HasComputedExpr() && vals[i] == nil {
			if expr, err := getOrParseComputedExpr(c.ComputedExpr); err == nil && expr != nil {
				if compVal, ok := EvalTupleExpr(t, expr); ok {
					vals[i] = compVal
				}
			}
		}
	}

	return t
}

var (
	computedExprCache      sync.Map // map[string]proc.Expr
	computedExprCacheCount atomic.Int64
)

func getOrParseComputedExpr(exprStr string) (proc.Expr, error) {
	trimmed := strings.TrimSpace(exprStr)
	if trimmed == "" {
		return nil, nil
	}
	if v, ok := computedExprCache.Load(trimmed); ok {
		return v.(proc.Expr), nil
	}
	lex := proc.NewLexer(trimmed)
	defer proc.ReleaseLexer(lex)
	p := proc.NewParser(lex)
	defer proc.ReleaseParser(p)
	expr := p.ParseExpr()
	if expr == nil {
		return nil, fmt.Errorf("failed to parse computed expr %q", trimmed)
	}
	if computedExprCacheCount.Load() < maxExecGlobalCacheEntries {
		if _, loaded := computedExprCache.LoadOrStore(trimmed, expr); !loaded {
			computedExprCacheCount.Add(1)
		}
	}
	return expr, nil
}

// FormatRow converts a storage.Row into a Tuple using precomputed column offsets without map lookups.
func FormatRow(row storage.Row, schema *storage.TableSchema, alias string, colMap *ColumnIndexMap) Tuple {
	return FormatRowWithArena(row, schema, alias, colMap, nil)
}

// FormatRowWithArena converts a storage.Row into a Tuple using arena-allocated value slices if arena is non-nil.
func FormatRowWithArena(row storage.Row, schema *storage.TableSchema, alias string, colMap *ColumnIndexMap, arena *storage.Arena) Tuple {
	if schema == nil {
		return Tuple{}
	}
	if colMap == nil {
		colMap = NewColumnIndexMap(schema, alias)
	}

	n := len(schema.Columns)
	var vals []any
	if arena != nil {
		vals = arena.AllocAnySlice(n)
	} else {
		vals = make([]any, n)
	}
	numVals := len(row.Values)
	for i := 0; i < n && i < numVals; i++ {
		c := schema.Columns[i]
		stVal := row.Values[i]
		if !stVal.IsNull && stVal.Type == storage.TypeInt && c.Precision > 0 {
			stVal.Precision = c.Precision
			vals[i] = stVal
		} else {
			vals[i] = formatStorageVal(stVal)
		}
	}

	t := Tuple{
		Values: vals,
		Index:  colMap,
	}

	for i, c := range schema.Columns {
		if c.HasComputedExpr() && (i >= numVals || row.Values[i].IsNull || vals[i] == nil) {
			if expr, err := getOrParseComputedExpr(c.ComputedExpr); err == nil && expr != nil {
				if compVal, ok := EvalTupleExpr(t, expr); ok {
					vals[i] = compVal
				}
			}
		}
	}

	return t
}

func formatStorageVal(v storage.Value) any {
	if v.IsNull {
		return nil
	}
	switch v.Type {
	case storage.TypeInt:
		return v.IVal
	case storage.TypeVarChar:
		return v.SVal
	case storage.TypeFloat, storage.TypeReal:
		return v.FVal
	case storage.TypeDecimal:
		return v.Decimal()
	case storage.TypeBool:
		return v.BVal
	case storage.TypeDateTime:
		return v.TVal
	case storage.TypeBinary:
		return v
	default:
		return v.String()
	}
}

func toRawString(v any) (string, bool) {
	switch s := v.(type) {
	case string:
		return s, true
	case storage.Value:
		if s.Type == storage.TypeVarChar || s.Type == storage.TypeUUID || s.Type == storage.TypeJSON {
			return s.SVal, true
		}
	}
	return "", false
}

func toTimeVal(v any) (time.Time, bool) {
	switch t := v.(type) {
	case time.Time:
		return t, true
	case storage.Value:
		if t.Type == storage.TypeDateTime {
			return t.TVal, true
		}
	}
	return time.Time{}, false
}

// ValueComparator compares two generic values using the session's dialect/collation rules.
type ValueComparator func(a, b any) int

// NewValueComparator returns a dialect-aware comparator derived from sessionVars once at operator setup.
func NewValueComparator(sessionVars map[string]any) ValueComparator {
	return NewValueComparatorCS(isPostgresCompat(sessionVars))
}

// NewValueComparatorCS returns CompareValuesCS bound to cs without per-row allocations.
func NewValueComparatorCS(cs bool) ValueComparator {
	if cs {
		return compareValuesSensitive
	}
	return CompareValues
}

func compareValuesSensitive(a, b any) int {
	return CompareValuesCS(a, b, true)
}

// CompareValues compares two generic values (scalars, strings, floats, times).
// Returns -1 if a < b, 0 if a == b, 1 if a > b.
// NULL is ordered smaller than non-NULL.
func CompareValues(a, b any) int {
	return CompareValuesCS(a, b, false)
}

// CompareValuesCS compares two generic values, supporting case-sensitive string matching if cs=true.
func CompareValuesCS(a, b any, cs bool) int {
	if a == nil && b == nil {
		return 0
	}
	if a == nil {
		return -1
	}
	if b == nil {
		return 1
	}

	// 1. String vs String fast-path (Strict lexicographical comparison: NO float coercion!)
	sa, isStrA := toRawString(a)
	sb, isStrB := toRawString(b)
	if isStrA && isStrB {
		isUUID := false
		if sv, ok := a.(storage.Value); ok && sv.Type == storage.TypeUUID {
			isUUID = true
		} else if sv, ok := b.(storage.Value); ok && sv.Type == storage.TypeUUID {
			isUUID = true
		}
		if cs && !isUUID {
			return strings.Compare(sa, sb)
		}
		cA := strings.TrimRight(strings.ToLower(sa), " ")
		cB := strings.TrimRight(strings.ToLower(sb), " ")
		return strings.Compare(cA, cB)
	}

	// 1.5. Boolean comparison (including PostgreSQL text literals 't'/'f'/'true'/'false'/'1'/'0')
	if storage.IsStrictBoolAny(a) || storage.IsStrictBoolAny(b) {
		if bA, okA := storage.ToBoolAny(a); okA {
			if bB, okB := storage.ToBoolAny(b); okB {
				if bA == bB {
					return 0
				}
				if !bA && bB {
					return -1
				}
				return 1
			}
		}
	}

	// 2. Exact Integer comparison if both values are exact integers (prevents float64 53-bit mantissa precision loss on BIGINT!)
	if iA, okA := toExactInt64(a); okA {
		if iB, okB := toExactInt64(b); okB {
			if iA < iB {
				return -1
			} else if iA > iB {
				return 1
			}
			return 0
		}
	}

	// 3. Exact Decimal comparison if either value is storage.Decimal (unless either is Float)
	if (isDecValue(a) || isDecValue(b)) && !isFloatValue(a) && !isFloatValue(b) {
		if decA, okA := tryDecimal(a); okA {
			if decB, okB := tryDecimal(b); okB {
				return decA.Cmp(decB)
			}
		}
	}

	// 3. Universal numeric comparison if both values are native numbers
	if fA, okA := toFloat64(a); okA {
		if fB, okB := toFloat64(b); okB {
			if fA < fB {
				return -1
			} else if fA > fB {
				return 1
			}
			return 0
		}
	}

	// 4. DateTime comparison (Time vs Time, or Time vs ISO/SQL string)
	tA, isTimeA := toTimeVal(a)
	tB, isTimeB := toTimeVal(b)
	if isTimeA && isTimeB {
		if tA.Before(tB) {
			return -1
		} else if tA.After(tB) {
			return 1
		}
		return 0
	}
	if isTimeA && !isTimeB {
		if sB, ok := toRawString(b); ok {
			if parsedB, err := storage.ParseDateTime(sB); err == nil {
				if tA.Before(parsedB) {
					return -1
				} else if tA.After(parsedB) {
					return 1
				}
				return 0
			}
		}
	}
	if !isTimeA && isTimeB {
		if sA, ok := toRawString(a); ok {
			if parsedA, err := storage.ParseDateTime(sA); err == nil {
				if parsedA.Before(tB) {
					return -1
				} else if parsedA.After(tB) {
					return 1
				}
				return 0
			}
		}
	}

	switch va := a.(type) {
	case string:
		if vb, ok := b.(bool); ok {
			if strings.EqualFold(va, "true") || va == "1" {
				if vb {
					return 0
				}
				return 1
			}
			if strings.EqualFold(va, "false") || va == "0" {
				if !vb {
					return 0
				}
				return -1
			}
		}
		vb := fmt.Sprintf("%v", b)
		cA := strings.ToLower(strings.TrimRight(va, " "))
		cB := strings.ToLower(strings.TrimRight(vb, " "))
		return strings.Compare(cA, cB)
	case bool:
		if vb, ok := b.(bool); ok {
			if !va && vb {
				return -1
			} else if va && !vb {
				return 1
			}
			return 0
		}
		if s, ok := b.(string); ok {
			if strings.EqualFold(s, "true") || s == "1" {
				if va {
					return 0
				}
				return -1
			}
			if strings.EqualFold(s, "false") || s == "0" {
				if !va {
					return 0
				}
				return 1
			}
		}
		return strings.Compare(fmt.Sprintf("%v", a), fmt.Sprintf("%v", b))
	case time.Time:
		vb, ok := b.(time.Time)
		if !ok {
			return strings.Compare(fmt.Sprintf("%v", a), fmt.Sprintf("%v", b))
		}
		if va.Before(vb) {
			return -1
		} else if va.After(vb) {
			return 1
		}
		return 0
	default:
		return strings.Compare(fmt.Sprintf("%v", a), fmt.Sprintf("%v", b))
	}
}

func toExactInt64(v any) (int64, bool) {
	if v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case int16:
		return int64(n), true
	case int8:
		return int64(n), true
	case uint:
		if uint64(n) <= math.MaxInt64 {
			return int64(n), true
		}
	case uint64:
		if n <= math.MaxInt64 {
			return int64(n), true
		}
	case uint32:
		return int64(n), true
	case uint16:
		return int64(n), true
	case uint8:
		return int64(n), true
	case storage.Value:
		if n.Type == storage.TypeInt && !n.IsNull {
			return n.IVal, true
		}
	}
	return 0, false
}

func toInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case int16:
		return int64(n), true
	case int8:
		return int64(n), true
	case uint:
		return int64(n), true
	case uint64:
		return int64(n), true
	case uint32:
		return int64(n), true
	case uint16:
		return int64(n), true
	case uint8:
		return int64(n), true
	case float64:
		return int64(n), true
	case bool:
		if n {
			return 1, true
		}
		return 0, true
	case string:
		if iv, err := strconv.ParseInt(strings.TrimSpace(n), 0, 64); err == nil {
			return iv, true
		}
		return 0, false
	case storage.Value:
		if n.Type == storage.TypeBool {
			if n.BVal {
				return 1, true
			}
			return 0, true
		} else if n.Type == storage.TypeInt {
			return n.IVal, true
		}
		return 0, false
	default:
		if num, ok := v.(interface{ Int64() (int64, error) }); ok {
			if i, err := num.Int64(); err == nil {
				return i, true
			}
		}
		if num, ok := v.(interface{ Float64() (float64, error) }); ok {
			if f, err := num.Float64(); err == nil {
				return int64(f), true
			}
		}
		return 0, false
	}
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case json.Number:
		if f, err := n.Float64(); err == nil {
			return f, true
		}
		return 0, false
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	case int32:
		return float64(n), true
	case int16:
		return float64(n), true
	case int8:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint64:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint16:
		return float64(n), true
	case uint8:
		return float64(n), true
	case bool:
		if n {
			return 1.0, true
		}
		return 0.0, true
	case storage.Decimal:
		return n.Float64(), true
	case storage.Value:
		if n.Type == storage.TypeBool {
			if n.BVal {
				return 1.0, true
			}
			return 0.0, true
		} else if n.Type == storage.TypeInt {
			return float64(n.IVal), true
		} else if n.Type == storage.TypeFloat || n.Type == storage.TypeReal {
			return n.FVal, true
		} else if n.Type == storage.TypeDecimal {
			return n.Decimal().Float64(), true
		}
		return 0, false
	default:
		if num, ok := v.(interface{ Float64() (float64, error) }); ok {
			if f, err := num.Float64(); err == nil {
				return f, true
			}
		}
		return 0, false
	}
}

func isDecValue(v any) bool {
	if v == nil {
		return false
	}
	switch n := v.(type) {
	case storage.Decimal:
		return true
	case storage.Value:
		return n.Type == storage.TypeDecimal
	default:
		return false
	}
}

func isFloatValue(v any) bool {
	if v == nil {
		return false
	}
	switch n := v.(type) {
	case float64, float32:
		return true
	case storage.Value:
		return n.Type == storage.TypeFloat || n.Type == storage.TypeReal
	default:
		return false
	}
}

func tryDecimal(v any) (storage.Decimal, bool) {
	if v == nil {
		return storage.ZeroDecimal(0), false
	}
	switch n := v.(type) {
	case bool:
		if n {
			return storage.NewDecimalFromInt(1, 0), true
		}
		return storage.NewDecimalFromInt(0, 0), true
	case storage.Decimal:
		return n, true
	case storage.Value:
		return n.Decimal(), true
	case int64:
		return storage.NewDecimalFromInt(n, 0), true
	case int:
		return storage.NewDecimalFromInt(int64(n), 0), true
	case float64:
		return storage.NewDecimalFromFloat(n, 4), true
	case string:
		if d, err := storage.ParseDecimal(n); err == nil {
			return d, true
		}
	}
	return storage.ZeroDecimal(0), false
}

