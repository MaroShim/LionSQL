package execution

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// SeqScanIterator scans a table sequentially row-by-row or in vectorized chunks directly from a storage.Cursor.
type SeqScanIterator struct {
	tx           storage.Transaction
	tableName    string
	alias        string
	schema       *storage.TableSchema
	colIndexMap  *ColumnIndexMap
	cursor       storage.Cursor
	partitions   []string
	bufChunk     Chunk
	bufIdx       int
	eof          bool
	arena        *storage.Arena
	requiredCols []int
	filterCond   string
	filterExpr   proc.Expr
	sessionVars  map[string]any
	pkMode       bool
	pkHasRow     bool
	pkRow        storage.Row
	multiSeek    bool
	seekKeys     []storage.Value
	seekIdx      int
	seekBuf      []storage.Value
	rawSlab      []byte
	rawOffsets   []uint32
	pkColIdxs      []int
	seenPKs        map[string]struct{}
	runtimeFilters []RuntimeBloomFilter
}

// SetRuntimeBloomFilter attaches a join build-side bloom filter to reject non-matching rows during scan.
func (s *SeqScanIterator) SetRuntimeBloomFilter(colName string, bf *FastBloomFilter) {
	if bf == nil {
		return
	}
	if idx := resolveRuntimeFilterColIdx(s.schema, s.alias, colName); idx >= 0 {
		s.runtimeFilters = append(s.runtimeFilters, RuntimeBloomFilter{ColIdx: idx, Filter: bf})
	}
}

// SetArena configures an optional memory arena for zero-GC tuple allocation.
func (s *SeqScanIterator) SetArena(a *storage.Arena) {
	s.arena = a
}

// SetSessionVars sets session variables for evaluating variable expressions in filter predicates.
func (s *SeqScanIterator) SetSessionVars(vars map[string]any) {
	s.sessionVars = vars
}

// SetRequiredCols configures selective column decoding for projection pushdown.
func (s *SeqScanIterator) SetRequiredCols(cols []int) {
	s.requiredCols = cols
}

// SetFilterCond configures a pushdown filter predicate for early row rejection in storage scan.
func (s *SeqScanIterator) SetFilterCond(cond string) {
	s.filterCond = strings.TrimSpace(cond)
	if s.filterCond != "" {
		if sqlutil.ContainsKeyword(s.filterCond, "SELECT", true) || sqlutil.ContainsKeyword(s.filterCond, "EXISTS", true) {
			s.filterCond = ""
			s.filterExpr = nil
			return
		}
		p := proc.NewParser(proc.NewLexer(s.filterCond))
		if expr := p.ParseExpr(); expr != nil && len(p.Errors()) == 0 {
			folded := proc.FoldConstants(expr)
			if !predicateCanBeTrue(folded) {
				s.filterCond = "1=0"
				s.filterExpr = &proc.LiteralExpr{Val: storage.BoolValue(false)}
			} else {
				s.filterExpr = folded
			}
		}
	}
}

// NewSeqScanIterator creates a new sequential scan iterator.
func NewSeqScanIterator(tx storage.Transaction, tableName, alias string, schema *storage.TableSchema) *SeqScanIterator {
	return NewSeqScanIteratorWithPartitions(tx, tableName, alias, schema, nil)
}

// NewSeqScanIteratorWithPartitions creates a sequential scan iterator restricted to specific partitions.
func NewSeqScanIteratorWithPartitions(tx storage.Transaction, tableName, alias string, schema *storage.TableSchema, partitions []string) *SeqScanIterator {
	if alias == "" {
		alias = tableName
	}
	return &SeqScanIterator{
		tx:          tx,
		tableName:   tableName,
		alias:       alias,
		schema:      schema,
		colIndexMap: NewColumnIndexMap(schema, alias),
		partitions:  partitions,
	}
}

func (s *SeqScanIterator) Open(ctx context.Context) error {
	if s.tx == nil {
		return fmt.Errorf("seq scan: transaction is nil")
	}
	s.colIndexMap = NewColumnIndexMap(s.schema, s.alias)
	s.bufChunk.Reset()
	s.bufIdx = 0
	s.eof = false
	var cur storage.Cursor
	var err error
	if len(s.partitions) > 0 {
		cur, err = s.tx.ScanPartitions(s.tableName, s.partitions)
	} else {
		cur, err = s.tx.Scan(s.tableName)
	}
	if err != nil {
		return fmt.Errorf("seq scan on %q: %w", s.tableName, err)
	}
	s.cursor = cur
	return nil
}

// ForEachRawTuple streams raw V2 binary tuples directly from the underlying RawTupleCursor,
// applying any pushdown filterExpr in-place without allocating Chunks, Rows, or Tuple.Values.
// Returns (false, nil) if the cursor does not support raw binary tuple access.
func (s *SeqScanIterator) ForEachRawTuple(ctx context.Context, fn func(raw []byte) error) (bool, error) {
	if s.cursor == nil || s.schema == nil || s.pkMode {
		return false, nil
	}
	rawCur, hasRaw := s.cursor.(storage.RawTupleCursor)
	if !hasRaw {
		return false, nil
	}

	bufPtr := storage.GetTupleBuffer()
	defer storage.PutTupleBuffer(bufPtr)

	rowTick := 0
	for s.cursor.Next() {
		rowTick++
		if rowTick&255 == 0 {
			select {
			case <-ctx.Done():
				return true, ctx.Err()
			default:
			}
		}

		var raw []byte
		if rawCur.RawTupleBuffer(bufPtr) {
			raw = *bufPtr
		} else if rawData, ok := rawCur.RawTuple(); ok {
			raw = rawData
		} else {
			return false, nil
		}

		if len(s.runtimeFilters) > 0 && !matchRuntimeFiltersRaw(s.schema, raw, s.runtimeFilters) {
			continue
		}

		if s.filterExpr != nil {
			rawTuple := Tuple{
				Raw:    raw,
				Schema: s.schema,
				Index:  s.colIndexMap,
			}
			matched, evalErr := EvalTupleBoolExprWithContextErr(rawTuple, s.filterExpr, nil, s.sessionVars)
			if evalErr != nil {
				return true, evalErr
			}
			if !matched {
				continue
			}
		}

		if err := fn(raw); err != nil {
			return true, err
		}
	}

	s.eof = true
	if err := s.cursor.Err(); err != nil {
		return true, err
	}
	return true, nil
}

func isDuplicatePKRow(pkColIdxs []int, row storage.Row, seenPKs map[string]struct{}) bool {
	if seenPKs == nil || len(pkColIdxs) == 0 {
		return false
	}
	var key string
	if len(pkColIdxs) == 1 {
		idx := pkColIdxs[0]
		if idx < 0 || idx >= len(row.Values) {
			return false
		}
		key = row.Values[idx].String()
	} else {
		var sb strings.Builder
		for i, idx := range pkColIdxs {
			if i > 0 {
				sb.WriteByte(0)
			}
			if idx >= 0 && idx < len(row.Values) {
				sb.WriteString(row.Values[idx].String())
			}
		}
		key = sb.String()
	}
	if _, dup := seenPKs[key]; dup {
		return true
	}
	seenPKs[key] = struct{}{}
	return false
}

func isDuplicatePKRaw(schema *storage.TableSchema, pkColIdxs []int, raw []byte, arena *storage.Arena, seenPKs map[string]struct{}) bool {
	if seenPKs == nil || len(pkColIdxs) == 0 || schema == nil {
		return false
	}
	row, err := storage.DecodeTupleSelectedWithArena(schema, raw, pkColIdxs, arena)
	if err != nil {
		return false
	}
	return isDuplicatePKRow(pkColIdxs, row, seenPKs)
}

func fillScanChunk(ctx context.Context, cursor storage.Cursor, schema *storage.TableSchema, alias string, colMap *ColumnIndexMap, arena *storage.Arena, requiredCols []int, filterExpr proc.Expr, sessionVars map[string]any, pkColIdxs []int, seenPKs map[string]struct{}, runtimeFilters []RuntimeBloomFilter, eof *bool, dest *Chunk) error {
	if cursor == nil || *eof {
		return io.EOF
	}
	dest.Reset()
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	rawCur, hasRaw := cursor.(storage.RawTupleCursor)
	arenaCur, hasArena := cursor.(storage.ArenaRowCursor)
	hasSelection := len(requiredCols) > 0 && schema != nil && len(requiredCols) < len(schema.Columns)

	bufPtr := storage.GetTupleBuffer()
	defer storage.PutTupleBuffer(bufPtr)

	for dest.Len() < DefaultChunkSize {
		if !cursor.Next() {
			*eof = true
			if err := cursor.Err(); err != nil {
				return err
			}
			if dest.Len() > 0 {
				return nil
			}
			return io.EOF
		}

		if hasRaw {
			if rawCur.RawTupleBuffer(bufPtr) {
				if isDuplicatePKRaw(schema, pkColIdxs, *bufPtr, arena, seenPKs) {
					continue
				}
				if len(runtimeFilters) > 0 && !matchRuntimeFiltersRaw(schema, *bufPtr, runtimeFilters) {
					continue
				}
				// Scan-Filter Fusion: early predicate evaluation before heap allocations
				if filterExpr != nil {
					rawTuple := Tuple{
						Raw:    *bufPtr,
						Schema: schema,
						Index:  colMap,
					}
					matched, evalErr := EvalTupleBoolExprWithContextErr(rawTuple, filterExpr, nil, sessionVars)
					if evalErr != nil {
						return evalErr
					}
					if !matched {
						continue // Filter mismatch: 0 heap allocations, drop immediately
					}
				}

				if hasSelection {
					if row, err := storage.DecodeTupleSelectedWithArena(schema, *bufPtr, requiredCols, arena); err == nil {
						dest.Tuples = append(dest.Tuples, FormatRowWithSelectedCols(row, schema, alias, colMap, requiredCols, arena))
						continue
					}
				}
				var tupleBytes []byte
				if arena != nil {
					tupleBytes = arena.AllocBytes(*bufPtr)
				} else {
					tupleBytes = make([]byte, len(*bufPtr))
					copy(tupleBytes, *bufPtr)
				}
				if lazy, err := storage.NewLazyTuple(schema, tupleBytes); err == nil {
					var vals []any
					if arena != nil {
						vals = arena.AllocAnySlice(len(schema.Columns))
					} else {
						vals = make([]any, len(schema.Columns))
					}
					dest.Tuples = append(dest.Tuples, Tuple{
						Values: vals,
						Index:  colMap,
						Lazy:   lazy,
					})
					continue
				}
			} else if rawData, ok := rawCur.RawTuple(); ok {
				if isDuplicatePKRaw(schema, pkColIdxs, rawData, arena, seenPKs) {
					continue
				}
				if len(runtimeFilters) > 0 && !matchRuntimeFiltersRaw(schema, rawData, runtimeFilters) {
					continue
				}
				if filterExpr != nil {
					rawTuple := Tuple{
						Raw:    rawData,
						Schema: schema,
						Index:  colMap,
					}
					matched, evalErr := EvalTupleBoolExprWithContextErr(rawTuple, filterExpr, nil, sessionVars)
					if evalErr != nil {
						return evalErr
					}
					if !matched {
						continue
					}
				}
				if hasSelection {
					if row, err := storage.DecodeTupleSelectedWithArena(schema, rawData, requiredCols, arena); err == nil {
						dest.Tuples = append(dest.Tuples, FormatRowWithSelectedCols(row, schema, alias, colMap, requiredCols, arena))
						continue
					}
				}
				if lazy, err := storage.NewLazyTuple(schema, rawData); err == nil {
					var vals []any
					if arena != nil {
						vals = arena.AllocAnySlice(len(schema.Columns))
					} else {
						vals = make([]any, len(schema.Columns))
					}
					dest.Tuples = append(dest.Tuples, Tuple{
						Values: vals,
						Index:  colMap,
						Lazy:   lazy,
					})
					continue
				}
			}
		}

		if hasArena && arena != nil {
			if row, err := arenaCur.RowWithArena(arena); err == nil {
				if isDuplicatePKRow(pkColIdxs, row, seenPKs) {
					continue
				}
				if len(runtimeFilters) > 0 && !matchRuntimeFiltersRow(row, runtimeFilters) {
					continue
				}
				var t Tuple
				if hasSelection {
					t = FormatRowWithSelectedCols(row, schema, alias, colMap, requiredCols, arena)
				} else {
					t = FormatRowWithArena(row, schema, alias, colMap, arena)
				}
				if filterExpr != nil {
					matched, evalErr := EvalTupleBoolExprWithContextErr(t, filterExpr, nil, sessionVars)
					if evalErr != nil {
						return evalErr
					}
					if !matched {
						continue
					}
				}
				dest.Tuples = append(dest.Tuples, t)
				continue
			}
		}

		if row, err := cursor.Row(); err == nil {
			if isDuplicatePKRow(pkColIdxs, row, seenPKs) {
				continue
			}
			if len(runtimeFilters) > 0 && !matchRuntimeFiltersRow(row, runtimeFilters) {
				continue
			}
			var t Tuple
			if hasSelection {
				t = FormatRowWithSelectedCols(row, schema, alias, colMap, requiredCols, arena)
			} else {
				t = FormatRowWithArena(row, schema, alias, colMap, arena)
			}
			if filterExpr != nil {
				matched, evalErr := EvalTupleBoolExprWithContextErr(t, filterExpr, nil, sessionVars)
				if evalErr != nil {
					return evalErr
				}
				if !matched {
					continue
				}
			}
			dest.Tuples = append(dest.Tuples, t)
			continue
		}

		rec, err := cursor.Record()
		if err != nil {
			if dest.Len() > 0 {
				return nil
			}
			return err
		}
		t := FormatRecord(rec, schema, alias, colMap)
		if filterExpr != nil {
			matched, evalErr := EvalTupleBoolExprWithContextErr(t, filterExpr, nil, sessionVars)
			if evalErr != nil {
				return evalErr
			}
			if !matched {
				continue
			}
		}
		dest.Tuples = append(dest.Tuples, t)
	}
	return nil
}

// FormatRowWithSelectedCols converts a storage.Row into a Tuple, formatting only the columns in selectedCols.
// Unselected column slots in Tuple.Values remain nil.
func FormatRowWithSelectedCols(row storage.Row, schema *storage.TableSchema, alias string, colMap *ColumnIndexMap, selectedCols []int, arena *storage.Arena) Tuple {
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
	hasComputed := false
	for _, i := range selectedCols {
		if i < 0 || i >= n {
			continue
		}
		c := schema.Columns[i]
		if c.HasComputedExpr() {
			hasComputed = true
		}
		if i >= numVals {
			continue
		}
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

	if hasComputed {
		for _, i := range selectedCols {
			if i < 0 || i >= n {
				continue
			}
			c := schema.Columns[i]
			if c.HasComputedExpr() && (i >= numVals || row.Values[i].IsNull || vals[i] == nil) {
				if expr, err := getOrParseComputedExpr(c.ComputedExpr); err == nil && expr != nil {
					if compVal, ok := EvalTupleExpr(t, expr); ok {
						vals[i] = compVal
					}
				}
			}
		}
	}

	return t
}

func (s *SeqScanIterator) NextChunk(ctx context.Context, dest *Chunk) error {
	return fillScanChunk(ctx, s.cursor, s.schema, s.alias, s.colIndexMap, s.arena, s.requiredCols, s.filterExpr, s.sessionVars, nil, nil, s.runtimeFilters, &s.eof, dest)
}

func (s *SeqScanIterator) Next(ctx context.Context) (Tuple, error) {
	if s.bufIdx < len(s.bufChunk.Tuples) {
		t := s.bufChunk.Tuples[s.bufIdx]
		s.bufIdx++
		return t, nil
	}
	s.bufChunk.Reset()
	s.bufIdx = 0
	if err := s.NextChunk(ctx, &s.bufChunk); err != nil {
		return Tuple{}, err
	}
	if len(s.bufChunk.Tuples) == 0 {
		return Tuple{}, io.EOF
	}
	t := s.bufChunk.Tuples[0]
	s.bufIdx = 1
	return t, nil
}

func (s *SeqScanIterator) Close() error {
	s.runtimeFilters = nil
	if s.cursor != nil {
		err := s.cursor.Close()
		s.cursor = nil
		return err
	}
	return nil
}

// EarlyAbort halts the underlying storage cursor immediately on short-circuit (e.g. LIMIT or EXISTS).
func (s *SeqScanIterator) EarlyAbort() {
	s.eof = true
	if s.cursor != nil {
		_ = s.cursor.Close()
		s.cursor = nil
	}
}

func (s *SeqScanIterator) Schema() []string {
	if s.schema == nil {
		return nil
	}
	cols := make([]string, len(s.schema.Columns))
	for i, c := range s.schema.Columns {
		cols[i] = c.Name
	}
	return cols
}

func (s *SeqScanIterator) ColIndexMap() *ColumnIndexMap {
	if s.colIndexMap == nil {
		s.colIndexMap = NewColumnIndexMap(s.schema, s.alias)
	}
	return s.colIndexMap
}

// IndexScanIterator scans a table using a secondary index range in row-by-row or vectorized chunk mode.
type IndexScanIterator struct {
	tx           storage.Transaction
	tableName    string
	alias        string
	indexName    string
	low          *storage.Value
	high         *storage.Value
	schema       *storage.TableSchema
	colIndexMap  *ColumnIndexMap
	cursor       storage.Cursor
	IndexOnly    bool
	Desc         bool
	bufChunk     Chunk
	bufIdx       int
	eof          bool
	arena        *storage.Arena
	requiredCols []int
	filterCond   string
	filterExpr   proc.Expr
	sessionVars  map[string]any
	pkMode       bool
	pkHasRow     bool
	pkRow        storage.Row
	pkRangeMode  bool
	pkRangeCur   int64
	pkRangeEnd   int64
	multiSeek    bool
	seekKeys     []storage.Value
	seekIdx      int
	seekBuf      []storage.Value
	rawSlab      []byte
	rawOffsets   []uint32
	pkColIdxs      []int
	seenPKs        map[string]struct{}
	runtimeFilters []RuntimeBloomFilter
}

// SetRuntimeBloomFilter attaches a join build-side bloom filter to reject non-matching rows during index scan.
func (s *IndexScanIterator) SetRuntimeBloomFilter(colName string, bf *FastBloomFilter) {
	if bf == nil {
		return
	}
	if idx := resolveRuntimeFilterColIdx(s.schema, s.alias, colName); idx >= 0 {
		s.runtimeFilters = append(s.runtimeFilters, RuntimeBloomFilter{ColIdx: idx, Filter: bf})
	}
}

// SetArena configures an optional memory arena for zero-GC tuple allocation.
func (s *IndexScanIterator) SetArena(a *storage.Arena) {
	s.arena = a
}

// SetSessionVars sets session variables for evaluating variable expressions in filter predicates.
func (s *IndexScanIterator) SetSessionVars(vars map[string]any) {
	s.sessionVars = vars
}

// SetRequiredCols configures selective column decoding for projection pushdown.
func (s *IndexScanIterator) SetRequiredCols(cols []int) {
	s.requiredCols = cols
}

// SetFilterCond configures a pushdown filter predicate for early row rejection in storage index scan.
func (s *IndexScanIterator) SetFilterCond(cond string) {
	s.filterCond = strings.TrimSpace(cond)
	if s.filterCond != "" {
		if sqlutil.ContainsKeyword(s.filterCond, "SELECT", true) || sqlutil.ContainsKeyword(s.filterCond, "EXISTS", true) {
			s.filterCond = ""
			s.filterExpr = nil
			return
		}
		p := proc.NewParser(proc.NewLexer(s.filterCond))
		if expr := p.ParseExpr(); expr != nil && len(p.Errors()) == 0 {
			folded := proc.FoldConstants(expr)
			if !predicateCanBeTrue(folded) {
				s.filterCond = "1=0"
				s.filterExpr = &proc.LiteralExpr{Val: storage.BoolValue(false)}
			} else {
				s.filterExpr = folded
			}
		}
	}
}

// NewIndexScanIterator creates a new index scan iterator.
func NewIndexScanIterator(tx storage.Transaction, tableName, alias, indexName string, low, high *storage.Value, schema *storage.TableSchema) *IndexScanIterator {
	if alias == "" {
		alias = tableName
	}
	return &IndexScanIterator{
		tx:          tx,
		tableName:   tableName,
		alias:       alias,
		indexName:   indexName,
		low:         low,
		high:        high,
		schema:      schema,
		colIndexMap: NewColumnIndexMap(schema, alias),
	}
}

// NewIndexMultiSeekIterator creates an index scan iterator that seeks a list of discrete keys.
func NewIndexMultiSeekIterator(tx storage.Transaction, tableName, alias, indexName string, seekKeys []storage.Value, schema *storage.TableSchema) *IndexScanIterator {
	if alias == "" {
		alias = tableName
	}
	return &IndexScanIterator{
		tx:          tx,
		tableName:   tableName,
		alias:       alias,
		indexName:   indexName,
		schema:      schema,
		colIndexMap: NewColumnIndexMap(schema, alias),
		multiSeek:   true,
		seekKeys:    seekKeys,
	}
}

func (s *IndexScanIterator) Open(ctx context.Context) error {
	if s.tx == nil {
		return fmt.Errorf("index scan: transaction is nil")
	}
	s.colIndexMap = NewColumnIndexMap(s.schema, s.alias)
	s.bufChunk.Reset()
	s.bufIdx = 0
	s.eof = false
	s.pkMode = false
	s.pkHasRow = false
	s.pkRangeMode = false
	s.pkRangeCur = 0
	s.pkRangeEnd = 0
	s.seekIdx = 0
	s.pkColIdxs = nil
	s.seenPKs = nil
	if s.multiSeek {
		if len(s.seekKeys) == 0 {
			s.eof = true
			return nil
		}
		if s.indexName == "__pk__" {
			s.pkMode = true
			return nil
		}
		if len(s.seekKeys) > 1 && s.schema != nil {
			s.seenPKs = make(map[string]struct{}, len(s.seekKeys))
			for i, col := range s.schema.Columns {
				if col.PrimaryKey {
					s.pkColIdxs = append(s.pkColIdxs, i)
				}
			}
			if len(s.pkColIdxs) == 0 {
				if _, idx, ok := s.schema.FindColumn("_row_id"); ok {
					s.pkColIdxs = append(s.pkColIdxs, idx)
				}
			}
		}
		return s.openNextSecondarySeekCursor()
	}
	if s.indexName == "__pk__" {
		const maxPKRangeSeek = 4096
		if s.low != nil && s.high != nil {
			if s.low.Type == storage.TypeInt && s.high.Type == storage.TypeInt {
				lo := s.low.IVal
				hi := s.high.IVal
				if lo > hi {
					s.eof = true
					return nil
				}
				if hi > lo && uint64(hi)-uint64(lo) < maxPKRangeSeek {
					s.pkRangeMode = true
					if s.Desc {
						s.pkRangeCur = hi
						s.pkRangeEnd = lo
					} else {
						s.pkRangeCur = lo
						s.pkRangeEnd = hi
					}
					return nil
				}
				if hi > lo {
					// Large integer PK range falls back to full table scan (enforcing range in scan).
					if pkCol, ok := singlePrimaryKeyCol(s.schema); ok {
						rangeExpr := &proc.BetweenExpr{
							Expr: &proc.ColumnRefExpr{Name: pkCol},
							Low:  &proc.LiteralExpr{Val: *s.low},
							High: &proc.LiteralExpr{Val: *s.high},
						}
						if s.filterExpr == nil {
							s.filterExpr = rangeExpr
						} else {
							s.filterExpr = &proc.BinaryExpr{Op: proc.TokenAnd, Left: rangeExpr, Right: s.filterExpr}
						}
					}
					cur, err := s.tx.Scan(s.tableName)
					if err != nil {
						return fmt.Errorf("pk range fallback scan on %q: %w", s.tableName, err)
					}
					s.cursor = cur
					return nil
				}
			}
			if s.low.Type == s.high.Type && s.low.String() == s.high.String() {
				s.pkMode = true
				row, err := s.tx.GetRow(s.tableName, *s.low)
				if err != nil {
					if errors.Is(err, storage.ErrKeyNotFound) {
						s.eof = true
						return nil
					}
					return fmt.Errorf("pk seek on %q: %w", s.tableName, err)
				}
				s.pkRow = row
				s.pkHasRow = true
				return nil
			}
		}
		cur, err := s.tx.Scan(s.tableName)
		if err != nil {
			return fmt.Errorf("pk fallback scan on %q: %w", s.tableName, err)
		}
		s.cursor = cur
		return nil
	}
	var cur storage.Cursor
	var err error
	if s.Desc {
		cur, err = s.tx.IndexScanDesc(s.tableName, s.indexName, s.low, s.high)
	} else if s.IndexOnly {
		cur, err = s.tx.IndexOnlyScan(s.tableName, s.indexName, s.low, s.high)
	} else {
		cur, err = s.tx.IndexScan(s.tableName, s.indexName, s.low, s.high)
	}
	if err != nil {
		return fmt.Errorf("index scan %q on %q: %w", s.indexName, s.tableName, err)
	}
	s.cursor = cur
	return nil
}

func (s *IndexScanIterator) openNextSecondarySeekCursor() error {
	if s.cursor != nil {
		_ = s.cursor.Close()
		s.cursor = nil
	}
	if s.seekIdx >= len(s.seekKeys) {
		s.eof = true
		return nil
	}
	k := s.seekKeys[s.seekIdx]
	cur, err := s.tx.IndexScan(s.tableName, s.indexName, &k, &k)
	if err != nil {
		return fmt.Errorf("index multi-seek %q on %q: %w", s.indexName, s.tableName, err)
	}
	s.cursor = cur
	return nil
}

func (s *IndexScanIterator) formatAndFilterPKRow(row storage.Row) (Tuple, bool, error) {
	var tuple Tuple
	if len(s.requiredCols) > 0 {
		tuple = FormatRowWithSelectedCols(row, s.schema, s.alias, s.colIndexMap, s.requiredCols, s.arena)
	} else {
		tuple = FormatRow(row, s.schema, s.alias, s.colIndexMap)
	}
	if s.filterExpr != nil {
		matched, evalErr := EvalTupleBoolExprWithContextErr(tuple, s.filterExpr, nil, s.sessionVars)
		if evalErr != nil {
			return Tuple{}, false, evalErr
		}
		if !matched {
			return Tuple{}, false, nil
		}
	}
	return tuple, true, nil
}

func (s *IndexScanIterator) appendFilteredPKRows(dest *Chunk, rows []storage.Row) error {
	for i := range rows {
		tuple, ok, evalErr := s.formatAndFilterPKRow(rows[i])
		if evalErr != nil {
			return evalErr
		}
		if ok {
			dest.Tuples = append(dest.Tuples, tuple)
		}
	}
	return nil
}

func singlePrimaryKeyCol(schema *storage.TableSchema) (string, bool) {
	if schema == nil {
		return "", false
	}
	var pk string
	for _, col := range schema.Columns {
		if col.PrimaryKey {
			if pk != "" {
				return "", false
			}
			pk = col.Name
		}
	}
	return pk, pk != ""
}

// IsPKRangeSorted reports whether this IndexScanIterator is executing an integer PK range
// scan in exact sorted order matching the requested column and direction.
func (s *IndexScanIterator) IsPKRangeSorted(col string, desc bool) bool {
	if !s.pkRangeMode || s.Desc != desc {
		return false
	}
	pkCol, ok := singlePrimaryKeyCol(s.schema)
	if !ok {
		return false
	}
	cleanCol := strings.TrimSpace(sqlutil.CleanIdentifier(col))
	if dot := strings.Index(cleanCol, "."); dot != -1 {
		cleanCol = cleanCol[dot+1:]
	}
	return strings.EqualFold(pkCol, cleanCol)
}

func (s *IndexScanIterator) NextChunk(ctx context.Context, dest *Chunk) error {
	if s.pkRangeMode {
		dest.Reset()
		if s.eof {
			return io.EOF
		}
		step := int64(1)
		if s.Desc {
			step = -1
		}
		hasMore := func() bool {
			if s.eof {
				return false
			}
			if s.Desc {
				return s.pkRangeCur >= s.pkRangeEnd
			}
			return s.pkRangeCur <= s.pkRangeEnd
		}
		if batcher, ok := s.tx.(storage.RawPKRangeBatcher); ok && batcher.SupportsRawPKRangeBatch() && s.schema != nil && s.schema.TTLColumn == "" && !storage.IsTemporaryTable(s.tableName) {
			hasSelection := len(s.requiredCols) > 0 && len(s.requiredCols) < len(s.schema.Columns)
			for hasMore() && len(dest.Tuples) == 0 {
				var rem int64
				if s.Desc {
					rem = s.pkRangeCur - s.pkRangeEnd + 1
				} else {
					rem = s.pkRangeEnd - s.pkRangeCur + 1
				}
				if rem > 1024 {
					rem = 1024
				}
				cnt, doneKeys, err := batcher.GetIntPKRangeRawBatch(s.tableName, s.pkRangeCur, step, int(rem), &s.rawSlab, &s.rawOffsets)
				if err != nil {
					return fmt.Errorf("pk range raw batch on %q: %w", s.tableName, err)
				}
				if doneKeys == 0 {
					break
				}
				// Guard against int64 wraparound at math.MaxInt64 (ASC) or math.MinInt64 (DESC).
				if int64(doneKeys) >= rem {
					s.eof = true
				} else {
					s.pkRangeCur += step * int64(doneKeys)
				}
				for ri := 0; ri < cnt; ri++ {
					rawData := s.rawSlab[s.rawOffsets[ri]:s.rawOffsets[ri+1]]
					var row storage.Row
					var dErr error
					if hasSelection {
						row, dErr = storage.DecodeTupleSelectedWithArena(s.schema, rawData, s.requiredCols, s.arena)
					} else {
						row, dErr = storage.DecodeTupleToRowWithArena(s.schema, rawData, s.arena)
					}
					if dErr != nil {
						return dErr
					}
					tuple, matched, evalErr := s.formatAndFilterPKRow(row)
					if evalErr != nil {
						return evalErr
					}
					if matched {
						dest.Tuples = append(dest.Tuples, tuple)
					}
				}
				if s.eof {
					break
				}
			}
		} else {
			for hasMore() && len(dest.Tuples) == 0 {
				s.seekBuf = s.seekBuf[:0]
				for hasMore() && len(s.seekBuf) < 1024 {
					s.seekBuf = append(s.seekBuf, storage.IntValue(s.pkRangeCur))
					if s.pkRangeCur == s.pkRangeEnd {
						s.eof = true
						break
					}
					s.pkRangeCur += step
				}
				rows, err := s.tx.GetRows(s.tableName, s.seekBuf)
				if err != nil {
					return fmt.Errorf("pk range seek on %q: %w", s.tableName, err)
				}
				if err := s.appendFilteredPKRows(dest, rows); err != nil {
					return err
				}
			}
		}
		if !hasMore() {
			s.eof = true
		}
		if len(dest.Tuples) == 0 {
			return io.EOF
		}
		return nil
	}
	if s.multiSeek && s.pkMode {
		dest.Reset()
		if s.eof || s.seekIdx >= len(s.seekKeys) {
			s.eof = true
			return io.EOF
		}
		for s.seekIdx < len(s.seekKeys) && len(dest.Tuples) == 0 {
			end := s.seekIdx + 1024
			if end > len(s.seekKeys) {
				end = len(s.seekKeys)
			}
			batch := s.seekKeys[s.seekIdx:end]
			s.seekIdx = end
			rows, err := s.tx.GetRows(s.tableName, batch)
			if err != nil {
				return fmt.Errorf("pk multi-seek on %q: %w", s.tableName, err)
			}
			if err := s.appendFilteredPKRows(dest, rows); err != nil {
				return err
			}
		}
		if s.seekIdx >= len(s.seekKeys) {
			s.eof = true
		}
		if len(dest.Tuples) == 0 {
			return io.EOF
		}
		return nil
	}
	if s.multiSeek {
		dest.Reset()
		for !s.eof {
			if s.cursor == nil {
				if err := s.openNextSecondarySeekCursor(); err != nil {
					return err
				}
				if s.eof {
					break
				}
			}
			var subEOF bool
			err := fillScanChunk(ctx, s.cursor, s.schema, s.alias, s.colIndexMap, s.arena, s.requiredCols, s.filterExpr, s.sessionVars, s.pkColIdxs, s.seenPKs, s.runtimeFilters, &subEOF, dest)
			if err != nil && !errors.Is(err, io.EOF) {
				return err
			}
			if subEOF || errors.Is(err, io.EOF) {
				s.seekIdx++
				if err := s.openNextSecondarySeekCursor(); err != nil {
					return err
				}
			}
			if len(dest.Tuples) > 0 {
				return nil
			}
		}
		return io.EOF
	}
	if s.pkMode {
		dest.Reset()
		if s.eof || !s.pkHasRow {
			s.eof = true
			return io.EOF
		}
		s.eof = true
		tuple, ok, evalErr := s.formatAndFilterPKRow(s.pkRow)
		if evalErr != nil {
			return evalErr
		}
		if !ok {
			return io.EOF
		}
		dest.Tuples = append(dest.Tuples, tuple)
		return nil
	}
	return fillScanChunk(ctx, s.cursor, s.schema, s.alias, s.colIndexMap, s.arena, s.requiredCols, s.filterExpr, s.sessionVars, nil, nil, s.runtimeFilters, &s.eof, dest)
}

func (s *IndexScanIterator) Next(ctx context.Context) (Tuple, error) {
	if s.bufIdx < len(s.bufChunk.Tuples) {
		t := s.bufChunk.Tuples[s.bufIdx]
		s.bufIdx++
		return t, nil
	}
	s.bufChunk.Reset()
	s.bufIdx = 0
	if err := s.NextChunk(ctx, &s.bufChunk); err != nil {
		return Tuple{}, err
	}
	if len(s.bufChunk.Tuples) == 0 {
		return Tuple{}, io.EOF
	}
	t := s.bufChunk.Tuples[0]
	s.bufIdx = 1
	return t, nil
}

func (s *IndexScanIterator) Close() error {
	s.runtimeFilters = nil
	if s.cursor != nil {
		err := s.cursor.Close()
		s.cursor = nil
		return err
	}
	return nil
}

// EarlyAbort halts the underlying storage cursor immediately on short-circuit (e.g. LIMIT or EXISTS).
func (s *IndexScanIterator) EarlyAbort() {
	s.eof = true
	if s.cursor != nil {
		_ = s.cursor.Close()
		s.cursor = nil
	}
}

func (s *IndexScanIterator) Schema() []string {
	if s.schema == nil {
		return nil
	}
	cols := make([]string, len(s.schema.Columns))
	for i, c := range s.schema.Columns {
		cols[i] = c.Name
	}
	return cols
}

func (s *IndexScanIterator) ColIndexMap() *ColumnIndexMap {
	if s.colIndexMap == nil {
		s.colIndexMap = NewColumnIndexMap(s.schema, s.alias)
	}
	return s.colIndexMap
}

type columnRawTypeProvider interface {
	ColumnRawType(colName string) string
}

func lookupColumnRawType(schema *storage.TableSchema, colName string) string {
	if schema == nil || colName == "" {
		return ""
	}
	clean := strings.TrimSpace(colName)
	if _, bare, ok := proc.ParseQualifiedIdent(clean); ok {
		clean = bare
	}
	clean = strings.Trim(clean, "[]\"`")
	if col, _, ok := schema.FindColumn(clean); ok && col != nil {
		return col.RawType
	}
	return ""
}

func (s *SeqScanIterator) ColumnRawType(colName string) string {
	return lookupColumnRawType(s.schema, colName)
}

func (s *IndexScanIterator) ColumnRawType(colName string) string {
	return lookupColumnRawType(s.schema, colName)
}

func resolveColumnRawType(iter Iterator, colName string) string {
	if iter == nil || colName == "" {
		return ""
	}
	if p, ok := iter.(columnRawTypeProvider); ok {
		return p.ColumnRawType(colName)
	}
	return ""
}

func isTsqlInt32Column(iter Iterator, colName string, sessionVars map[string]any) bool {
	if isPostgresCompat(sessionVars) {
		return false
	}
	raw := resolveColumnRawType(iter, colName)
	if raw == "" {
		return false
	}
	upper := strings.ToUpper(strings.TrimSpace(raw))
	if idx := strings.IndexByte(upper, '('); idx != -1 {
		upper = strings.TrimSpace(upper[:idx])
	}
	switch upper {
	case "INT", "INTEGER", "INT4", "SMALLINT", "INT2", "TINYINT", "BIT":
		return true
	default:
		return false
	}
}
