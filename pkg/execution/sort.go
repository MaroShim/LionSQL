package execution

import (
	"bufio"
	"container/heap"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

type sortType uint8

const (
	sortTypeUnknown sortType = iota
	sortTypeInt
	sortTypeFloat
	sortTypeString
)

type sortItem struct {
	key        string
	descending bool
	nullsFirst *bool
	parsed     proc.Expr
	colIdx     int      // Pre-bound 0-based column slot (-1 if parsed expr or position)
	isPos      bool     // True if 1-based position (e.g. ORDER BY 1)
	posIdx     int      // 0-based position index (pos - 1)
	fastInt    bool     // True if single int64 column fast-path
	sType      sortType // Pre-bound primitive type classification
}

// tupleMergeHeap implements container/heap.Interface for N-way merge of sorted run files.
type heapItem struct {
	tuple  Tuple
	runIdx int
}

type tupleMergeHeap struct {
	items []heapItem
	cmp   func(tA, tB Tuple) int
}

func (h tupleMergeHeap) Len() int           { return len(h.items) }
func (h tupleMergeHeap) Less(i, j int) bool { return h.cmp(h.items[i].tuple, h.items[j].tuple) < 0 }
func (h tupleMergeHeap) Swap(i, j int)      { h.items[i], h.items[j] = h.items[j], h.items[i] }
func (h *tupleMergeHeap) Push(x any)        { h.items = append(h.items, x.(heapItem)) }
func (h *tupleMergeHeap) Pop() any {
	old := h.items
	n := len(old)
	item := old[n-1]
	h.items = old[0 : n-1]
	return item
}

// sortEntry pairs a Tuple with its pre-evaluated sort keys for O(N) evaluation and error fail-closed propagation.
type sortEntry struct {
	tuple Tuple
	keys  []any
}

// topNEntryHeap implements container/heap.Interface for bounded Top-N sort with pre-evaluated keys.
type topNEntryHeap struct {
	items []sortEntry
	cmp   func(kA, kB []any) int
}

func (h topNEntryHeap) Len() int           { return len(h.items) }
func (h topNEntryHeap) Less(i, j int) bool { return h.cmp(h.items[i].keys, h.items[j].keys) > 0 } // root is worst
func (h topNEntryHeap) Swap(i, j int)      { h.items[i], h.items[j] = h.items[j], h.items[i] }
func (h *topNEntryHeap) Push(x any)        { h.items = append(h.items, x.(sortEntry)) }
func (h *topNEntryHeap) Pop() any {
	old := h.items
	n := len(old)
	item := old[n-1]
	h.items = old[0 : n-1]
	return item
}

// topNHeap implements container/heap.Interface for bounded Top-N sort.
// It maintains a max-heap where the root element items[0] is the "worst" tuple
// according to the user-specified sort order, allowing O(1) worst-rejection
// and O(log k) replacement.
type topNHeap struct {
	items []Tuple
	cmp   func(tA, tB Tuple) int
}

func (h topNHeap) Len() int           { return len(h.items) }
func (h topNHeap) Less(i, j int) bool { return h.cmp(h.items[i], h.items[j]) > 0 } // root is worst
func (h topNHeap) Swap(i, j int)      { h.items[i], h.items[j] = h.items[j], h.items[i] }
func (h *topNHeap) Push(x any)        { h.items = append(h.items, x.(Tuple)) }
func (h *topNHeap) Pop() any {
	old := h.items
	n := len(old)
	item := old[n-1]
	h.items = old[0 : n-1]
	return item
}

// SortIterator buffers incoming tuples, sorts them by one or more order keys, and streams them out.
// When memory exceeds workMem, it automatically spills sorted runs to temporary disk files
// and merges them on-demand via an N-way Min-Heap (External Merge Sort).
type SortIterator struct {
	child      Iterator
	items      []sortItem
	tuples     []Tuple
	hasExpr    bool
	entries    []sortEntry
	idx        int
	workMem    int64
	tempDir    string
	limit      int64 // Maximum number of sorted rows needed (Top-N heapsort)
	runFiles   []string
	openFiles  []*os.File
	decoders   []*spillDecoder
	mHeap      *tupleMergeHeap
	spillCount int
	spillBytes int64
	sortMethod     string // "quicksort" or "external merge"
	passthrough    bool
	peakMemory     int64
	outChunk       Chunk
	outIdx         int
	arena          *storage.Arena
	singleIntKey     bool // True if sorting by exactly 1 key which is int64
	singleIntIdx     int  // Physical column index for single int64 column
	singleIntDesc    bool
	singleIntNulls   *bool
	singleFloatKey   bool // True if sorting by exactly 1 key which is float64/float32
	singleFloatIdx   int  // Physical column index for single float column
	singleFloatDesc  bool
	singleFloatNulls *bool
	childIndexMap  *ColumnIndexMap
	subqueryExec   proc.SubqueryExecutor
	sessionVars    map[string]any
	caseSensitive  bool
	cmp            ValueComparator
	closeOnce      sync.Once
	closeErr       error
}

// SetSessionVars configures dialect/session context (e.g. PostgreSQL CS collation & NULLS LAST).
func (s *SortIterator) SetSessionVars(vars map[string]any) {
	s.sessionVars = vars
	s.caseSensitive = isPostgresCompat(vars)
	s.cmp = NewValueComparatorCS(s.caseSensitive)
}

func (s *SortIterator) valueComparator() ValueComparator {
	if s.cmp != nil {
		return s.cmp
	}
	return NewValueComparatorCS(s.caseSensitive)
}

// SetArena configures an optional memory arena for sort buffer and tuple allocations.
func (s *SortIterator) SetArena(a *storage.Arena) {
	s.arena = a
}

// NewSortIterator creates a new sort operator from an ORDER BY clause string (e.g. "age DESC, name ASC").
func NewSortIterator(child Iterator, orderByClause string) *SortIterator {
	s := &SortIterator{
		child:      child,
		workMem:    DefaultWorkMem,
		tempDir:    os.TempDir(),
		sortMethod: "quicksort",
	}

	for _, item := range sqlutil.ParseOrderBy(orderByClause) {
		cleanKey := sqlutil.CleanIdentifier(item.Column)
		var parsed proc.Expr
		colIdx := -1
		isPos := false
		posIdx := -1
		if pos, err := strconv.Atoi(cleanKey); err == nil && pos >= 1 {
			parsed = nil
			isPos = true
			posIdx = pos - 1
		} else if _, _, ok := proc.ParseQualifiedIdent(cleanKey); !ok {
			p := proc.NewParser(proc.NewLexer(cleanKey))
			e := p.ParseExpr()
			if e != nil && len(p.Errors()) == 0 {
				parsed = e
			}
		}
		s.items = append(s.items, sortItem{
			key:        cleanKey,
			descending: item.Desc,
			nullsFirst: item.NullsFirst,
			parsed:     parsed,
			colIdx:     colIdx,
			isPos:      isPos,
			posIdx:     posIdx,
		})
		if parsed != nil {
			s.hasExpr = true
		}
	}

	return s
}

// SetWorkMem sets the maximum in-memory budget in bytes before spilling to disk.
func (s *SortIterator) SetWorkMem(bytes int64) {
	if bytes > 0 {
		s.workMem = bytes
	}
}

// SetTempDir sets the scratch directory where temporary run files are created.
func (s *SortIterator) SetTempDir(dir string) {
	if dir != "" {
		s.tempDir = dir
	}
}

// SetSubqueryExecutor sets an optional subquery executor for evaluating scalar subqueries in ORDER BY.
func (s *SortIterator) SetSubqueryExecutor(exec func(sql string) ([]map[string]any, []string, error)) {
	s.subqueryExec = exec
}

// SetLimit configures the maximum number of sorted tuples required (enabling Top-N heapsort).
func (s *SortIterator) SetLimit(limit int64) {
	if limit > 0 {
		s.limit = limit
	}
}

// SortMethod returns the execution method used ("quicksort" or "external merge").
func (s *SortIterator) SortMethod() string {
	return s.sortMethod
}

// SpillCount returns the number of temporary run files spilled to disk.
func (s *SortIterator) SpillCount() int {
	return s.spillCount
}

// SpillBytes returns the total bytes of data spilled to disk runs.
func (s *SortIterator) SpillBytes() int64 {
	return s.spillBytes
}

// PeakMemory returns the peak in-memory bytes used during sorting.
func (s *SortIterator) PeakMemory() int64 {
	return s.peakMemory
}

func toInt64Fast(val any) (int64, bool) {
	switch v := val.(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case storage.Value:
		if v.Type == storage.TypeInt && !v.IsNull {
			return v.IVal, true
		}
	case int32:
		return int64(v), true
	case int16:
		return int64(v), true
	case int8:
		return int64(v), true
	case uint64:
		return int64(v), true
	case uint32:
		return int64(v), true
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i, true
		}
	}
	return 0, false
}

// [PERF-ORDER-BY-PREBOUND-MULTI-SLOT-1] bindSortSlots dynamically inspects the first tuple
// to bind single int64 fast path and multi-column primitive types (Int, Float, String) for reflection-free comparison.
func (s *SortIterator) bindSortSlots(firstTuple Tuple) {
	if len(s.items) == 1 {
		item := &s.items[0]
		targetIdx := -1
		if item.colIdx >= 0 {
			targetIdx = item.colIdx
		} else if item.isPos {
			targetIdx = item.posIdx
		}
		if targetIdx >= 0 {
			val, ok := firstTuple.GetIdx(targetIdx)
			if ok && val != nil {
				if _, isInt := toInt64Fast(val); isInt {
					s.singleIntKey = true
					s.singleIntIdx = targetIdx
					s.singleIntDesc = item.descending
					s.singleIntNulls = item.nullsFirst
					item.sType = sortTypeInt
					return
				}
				if _, isFloat := toFloat64Fast(val); isFloat {
					s.singleFloatKey = true
					s.singleFloatIdx = targetIdx
					s.singleFloatDesc = item.descending
					s.singleFloatNulls = item.nullsFirst
					item.sType = sortTypeFloat
					return
				}
			}
		}
	}

	for i := range s.items {
		item := &s.items[i]
		targetIdx := -1
		if item.colIdx >= 0 {
			targetIdx = item.colIdx
		} else if item.isPos {
			targetIdx = item.posIdx
		}
		if targetIdx >= 0 {
			val, ok := firstTuple.GetIdx(targetIdx)
			if ok && val != nil {
				switch val.(type) {
				case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
					item.sType = sortTypeInt
				case float32, float64:
					item.sType = sortTypeFloat
				case string:
					item.sType = sortTypeString
				}
			}
		}
	}
}

func isSortNull(v any) bool {
	if v == nil {
		return true
	}
	if sv, ok := v.(storage.Value); ok {
		return sv.IsNull
	}
	if sv, ok := v.(*storage.Value); ok {
		return sv == nil || sv.IsNull
	}
	return false
}

func compareSortNulls(nullA, nullB, desc bool, nullsFirst *bool) (int, bool) {
	if !nullA && !nullB {
		return 0, false
	}
	if nullA && nullB {
		return 0, true
	}
	if nullsFirst != nil {
		if *nullsFirst {
			if nullA {
				return -1, true
			}
			return 1, true
		}
		if nullA {
			return 1, true
		}
		return -1, true
	}
	if nullA {
		if desc {
			return 1, true
		}
		return -1, true
	}
	if desc {
		return -1, true
	}
	return 1, true
}

func toFloat64Fast(v any) (float64, bool) {
	switch val := v.(type) {
	case float64:
		return val, true
	case float32:
		return float64(val), true
	case storage.Value:
		if !val.IsNull && (val.Type == storage.TypeFloat || val.Type == storage.TypeReal) {
			return val.FVal, true
		}
	case *storage.Value:
		if val != nil && !val.IsNull && (val.Type == storage.TypeFloat || val.Type == storage.TypeReal) {
			return val.FVal, true
		}
	}
	return 0, false
}

func (s *SortIterator) compareTuples(tA, tB Tuple) int {
	// [PERF-SORT-PREBOUND-COMPARATOR-1] Fast-path single int64 column comparison:
	// Completely bypasses strconv.Atoi, lookupVal string searching, and dynamic CompareValues reflection.
	if s.singleIntKey {
		idx := s.singleIntIdx
		vA, _ := tA.GetIdx(idx)
		vB, _ := tB.GetIdx(idx)
		if cmp, handled := compareSortNulls(isSortNull(vA), isSortNull(vB), s.singleIntDesc, s.singleIntNulls); handled {
			return cmp
		}
		iA, isIntA := toInt64Fast(vA)
		iB, isIntB := toInt64Fast(vB)
		if isIntA && isIntB {
			if iA < iB {
				if s.singleIntDesc {
					return 1
				}
				return -1
			}
			if iA > iB {
				if s.singleIntDesc {
					return -1
				}
				return 1
			}
			return 0
		}
	} else if s.singleFloatKey {
		idx := s.singleFloatIdx
		vA, _ := tA.GetIdx(idx)
		vB, _ := tB.GetIdx(idx)
		if cmp, handled := compareSortNulls(isSortNull(vA), isSortNull(vB), s.singleFloatDesc, s.singleFloatNulls); handled {
			return cmp
		}
		fA, isFloatA := toFloat64Fast(vA)
		fB, isFloatB := toFloat64Fast(vB)
		if isFloatA && isFloatB && !math.IsNaN(fA) && !math.IsNaN(fB) {
			if fA < fB {
				if s.singleFloatDesc {
					return 1
				}
				return -1
			}
			if fA > fB {
				if s.singleFloatDesc {
					return -1
				}
				return 1
			}
			return 0
		}
	}

	for i := range s.items {
		item := &s.items[i]
		var vA, vB any
		if item.colIdx >= 0 {
			vA, _ = tA.GetIdx(item.colIdx)
			vB, _ = tB.GetIdx(item.colIdx)
		} else if item.isPos {
			if item.posIdx < len(tA.Values) {
				vA = tA.Values[item.posIdx]
			}
			if item.posIdx < len(tB.Values) {
				vB = tB.Values[item.posIdx]
			}
		} else if item.parsed != nil {
			vA, _ = EvalTupleExprWithSubquery(tA, item.parsed, s.subExecForTuple(tA))
			vB, _ = EvalTupleExprWithSubquery(tB, item.parsed, s.subExecForTuple(tB))
		} else {
			vA, _ = lookupVal(tA, item.key)
			vB, _ = lookupVal(tB, item.key)
		}
		nullA := isSortNull(vA)
		nullB := isSortNull(vB)
		if nullA && nullB {
			continue
		}
		if nullA || nullB {
			if item.nullsFirst != nil {
				if *item.nullsFirst {
					if nullA {
						return -1
					}
					return 1
				}
				if nullA {
					return 1
				}
				return -1
			}
			if s.caseSensitive {
				// PostgreSQL default: ASC NULLS LAST, DESC NULLS FIRST.
				if !item.descending {
					if nullA {
						return 1
					}
					return -1
				}
				if nullA {
					return -1
				}
				return 1
			}
		}

		var cmp int
		switch item.sType {
		case sortTypeInt:
			iA, isA := toInt64Fast(vA)
			iB, isB := toInt64Fast(vB)
			if isA && isB {
				if iA < iB {
					cmp = -1
				} else if iA > iB {
					cmp = 1
				}
			} else {
				cmp = CompareValues(vA, vB)
			}
		case sortTypeFloat:
			fA, isA := toFloat64(vA)
			fB, isB := toFloat64(vB)
			if isA && isB {
				if fA < fB {
					cmp = -1
				} else if fA > fB {
					cmp = 1
				}
			} else {
				cmp = CompareValues(vA, vB)
			}
		case sortTypeString:
			if s.caseSensitive {
				if sA, isA := vA.(string); isA {
					if sB, isB := vB.(string); isB {
						cmp = strings.Compare(sA, sB)
						break
					}
				}
			}
			cmp = s.valueComparator()(vA, vB)
		default:
			cmp = s.valueComparator()(vA, vB)
		}

		if cmp != 0 {
			if item.descending {
				return -cmp
			}
			return cmp
		}
	}
	return 0
}

func (s *SortIterator) sortSlice(tuples []Tuple) {
	if len(s.items) == 0 || len(tuples) <= 1 {
		return
	}
	sort.SliceStable(tuples, func(i, j int) bool {
		return s.compareTuples(tuples[i], tuples[j]) < 0
	})
}

func (s *SortIterator) subExecForTuple(t Tuple) proc.SubqueryExecutor {
	if s.subqueryExec == nil {
		return nil
	}
	var evalMap map[string]any
	return func(rawSubSQL string) ([]map[string]any, []string, error) {
		if evalMap == nil {
			evalMap = t.ToEvalMap()
		}
		return s.subqueryExec(sqlutil.ParameterizeSubquery(rawSubSQL, evalMap))
	}
}

func (s *SortIterator) evalSortKeys(t Tuple) ([]any, error) {
	keys := make([]any, len(s.items))
	subExec := s.subExecForTuple(t)
	for i := range s.items {
		item := &s.items[i]
		if item.parsed != nil {
			val, ok := EvalTupleExprWithSubquery(t, item.parsed, subExec)
			if !ok {
				keys[i] = nil
				continue
			}
			if err, isErr := val.(error); isErr {
				return nil, fmt.Errorf("ORDER BY expression error: %w", err)
			}
			keys[i] = val
		} else if item.colIdx >= 0 {
			val, ok := t.GetIdx(item.colIdx)
			if ok {
				keys[i] = val
			} else {
				keys[i] = nil
			}
		} else if item.isPos {
			if item.posIdx >= 0 && item.posIdx < len(t.Values) {
				keys[i] = t.Values[item.posIdx]
			}
		} else {
			val, ok := lookupVal(t, item.key)
			if ok {
				keys[i] = val
			} else {
				keys[i] = nil
			}
		}
	}
	return keys, nil
}

func (s *SortIterator) compareKeys(kA, kB []any) int {
	for i := range s.items {
		item := &s.items[i]
		vA := kA[i]
		vB := kB[i]
		nullA := isSortNull(vA)
		nullB := isSortNull(vB)
		if nullA && nullB {
			continue
		}
		if nullA || nullB {
			if item.nullsFirst != nil {
				if *item.nullsFirst {
					if nullA {
						return -1
					}
					return 1
				}
				if nullA {
					return 1
				}
				return -1
			}
			if s.caseSensitive {
				// PostgreSQL default: ASC NULLS LAST, DESC NULLS FIRST.
				if !item.descending {
					if nullA {
						return 1
					}
					return -1
				}
				if nullA {
					return -1
				}
				return 1
			}
		}

		var cmp int
		switch item.sType {
		case sortTypeInt:
			iA, isA := toInt64Fast(vA)
			iB, isB := toInt64Fast(vB)
			if isA && isB {
				if iA < iB {
					cmp = -1
				} else if iA > iB {
					cmp = 1
				}
			} else {
				cmp = CompareValues(vA, vB)
			}
		case sortTypeFloat:
			fA, isA := toFloat64(vA)
			fB, isB := toFloat64(vB)
			if isA && isB {
				if fA < fB {
					cmp = -1
				} else if fA > fB {
					cmp = 1
				}
			} else {
				cmp = CompareValues(vA, vB)
			}
		case sortTypeString:
			if s.caseSensitive {
				if sA, isA := vA.(string); isA {
					if sB, isB := vB.(string); isB {
						cmp = strings.Compare(sA, sB)
						break
					}
				}
			}
			cmp = s.valueComparator()(vA, vB)
		default:
			cmp = s.valueComparator()(vA, vB)
		}

		if cmp != 0 {
			if item.descending {
				return -cmp
			}
			return cmp
		}
	}
	return 0
}

func (s *SortIterator) sortEntries(entries []sortEntry) {
	if len(s.items) == 0 || len(entries) <= 1 {
		return
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return s.compareKeys(entries[i].keys, entries[j].keys) < 0
	})
}

func (s *SortIterator) spillRunEntries() error {
	s.sortEntries(s.entries)
	s.tuples = make([]Tuple, len(s.entries))
	for i := range s.entries {
		s.tuples[i] = s.entries[i].tuple
	}
	s.entries = nil
	return s.spillRun()
}


type spillDecoder struct {
	r *bufio.Reader
}

func newSpillDecoder(r io.Reader) *spillDecoder {
	if br, ok := r.(*bufio.Reader); ok {
		return &spillDecoder{r: br}
	}
	return &spillDecoder{r: bufio.NewReaderSize(r, 64*1024)}
}

func encodeSpillTuple(w *bufio.Writer, t Tuple, buf []byte) error {
	t.Materialize()
	colCount := len(t.Values)
	binary.LittleEndian.PutUint32(buf[:4], uint32(colCount))
	if _, err := w.Write(buf[:4]); err != nil {
		return err
	}

	for _, v := range t.Values {
		if v == nil {
			if err := w.WriteByte(0x00); err != nil {
				return err
			}
			continue
		}
		switch val := v.(type) {
		case int64:
			buf[0] = 0x01
			binary.LittleEndian.PutUint64(buf[1:9], uint64(val))
			if _, err := w.Write(buf[:9]); err != nil {
				return err
			}
		case int:
			buf[0] = 0x01
			binary.LittleEndian.PutUint64(buf[1:9], uint64(val))
			if _, err := w.Write(buf[:9]); err != nil {
				return err
			}
		case int32:
			buf[0] = 0x01
			binary.LittleEndian.PutUint64(buf[1:9], uint64(int64(val)))
			if _, err := w.Write(buf[:9]); err != nil {
				return err
			}
		case int16:
			buf[0] = 0x01
			binary.LittleEndian.PutUint64(buf[1:9], uint64(int64(val)))
			if _, err := w.Write(buf[:9]); err != nil {
				return err
			}
		case int8:
			buf[0] = 0x01
			binary.LittleEndian.PutUint64(buf[1:9], uint64(int64(val)))
			if _, err := w.Write(buf[:9]); err != nil {
				return err
			}
		case uint:
			buf[0] = 0x01
			binary.LittleEndian.PutUint64(buf[1:9], uint64(val))
			if _, err := w.Write(buf[:9]); err != nil {
				return err
			}
		case uint64:
			buf[0] = 0x01
			binary.LittleEndian.PutUint64(buf[1:9], val)
			if _, err := w.Write(buf[:9]); err != nil {
				return err
			}
		case uint32:
			buf[0] = 0x01
			binary.LittleEndian.PutUint64(buf[1:9], uint64(val))
			if _, err := w.Write(buf[:9]); err != nil {
				return err
			}
		case uint16:
			buf[0] = 0x01
			binary.LittleEndian.PutUint64(buf[1:9], uint64(val))
			if _, err := w.Write(buf[:9]); err != nil {
				return err
			}
		case uint8:
			buf[0] = 0x01
			binary.LittleEndian.PutUint64(buf[1:9], uint64(val))
			if _, err := w.Write(buf[:9]); err != nil {
				return err
			}
		case storage.Value:
			if val.IsNull {
				if err := w.WriteByte(0x00); err != nil {
					return err
				}
				continue
			}
			switch val.Type {
			case storage.TypeInt:
				buf[0] = 0x01
				binary.LittleEndian.PutUint64(buf[1:9], uint64(val.IVal))
				if _, err := w.Write(buf[:9]); err != nil {
					return err
				}
			case storage.TypeFloat:
				buf[0] = 0x02
				binary.LittleEndian.PutUint64(buf[1:9], math.Float64bits(val.FVal))
				if _, err := w.Write(buf[:9]); err != nil {
					return err
				}
			case storage.TypeVarChar:
				buf[0] = 0x03
				binary.LittleEndian.PutUint32(buf[1:5], uint32(len(val.SVal)))
				if _, err := w.Write(buf[:5]); err != nil {
					return err
				}
				if len(val.SVal) > 0 {
					if _, err := w.WriteString(val.SVal); err != nil {
						return err
					}
				}
			case storage.TypeBool:
				buf[0] = 0x04
				if val.BVal {
					buf[1] = 1
				} else {
					buf[1] = 0
				}
				if _, err := w.Write(buf[:2]); err != nil {
					return err
				}
			case storage.TypeBinary:
				buf[0] = 0x05
				binary.LittleEndian.PutUint32(buf[1:5], uint32(len(val.BinVal)))
				if _, err := w.Write(buf[:5]); err != nil {
					return err
				}
				if len(val.BinVal) > 0 {
					if _, err := w.WriteString(val.BinVal); err != nil {
						return err
					}
				}
			case storage.TypeDateTime, storage.TypeDate:
				tVal := val.TVal
				if tVal.IsZero() && val.IVal != 0 {
					tVal = time.Unix(val.IVal, 0).UTC()
				}
				buf[0] = 0x06
				binary.LittleEndian.PutUint64(buf[1:9], uint64(tVal.UnixMicro()))
				if _, err := w.Write(buf[:9]); err != nil {
					return err
				}
			case storage.TypeDecimal:
				d := val.Decimal()
				buf[0] = 0x07
				binary.LittleEndian.PutUint32(buf[1:5], uint32(d.Scale()))
				unscaledBytes := []byte(d.UnscaledValue().String())
				binary.LittleEndian.PutUint32(buf[5:9], uint32(len(unscaledBytes)))
				if _, err := w.Write(buf[:9]); err != nil {
					return err
				}
				if len(unscaledBytes) > 0 {
					if _, err := w.Write(unscaledBytes); err != nil {
						return err
					}
				}
			default:
				s := fmt.Sprintf("%v", val.String())
				buf[0] = 0x03
				binary.LittleEndian.PutUint32(buf[1:5], uint32(len(s)))
				if _, err := w.Write(buf[:5]); err != nil {
					return err
				}
				if len(s) > 0 {
					if _, err := w.WriteString(s); err != nil {
						return err
					}
				}
			}
		case float64:
			buf[0] = 0x02
			binary.LittleEndian.PutUint64(buf[1:9], math.Float64bits(val))
			if _, err := w.Write(buf[:9]); err != nil {
				return err
			}
		case float32:
			buf[0] = 0x02
			binary.LittleEndian.PutUint64(buf[1:9], math.Float64bits(float64(val)))
			if _, err := w.Write(buf[:9]); err != nil {
				return err
			}
		case string:
			buf[0] = 0x03
			binary.LittleEndian.PutUint32(buf[1:5], uint32(len(val)))
			if _, err := w.Write(buf[:5]); err != nil {
				return err
			}
			if len(val) > 0 {
				if _, err := w.WriteString(val); err != nil {
					return err
				}
			}
		case bool:
			buf[0] = 0x04
			if val {
				buf[1] = 1
			} else {
				buf[1] = 0
			}
			if _, err := w.Write(buf[:2]); err != nil {
				return err
			}
		case []byte:
			buf[0] = 0x05
			binary.LittleEndian.PutUint32(buf[1:5], uint32(len(val)))
			if _, err := w.Write(buf[:5]); err != nil {
				return err
			}
			if len(val) > 0 {
				if _, err := w.Write(val); err != nil {
					return err
				}
			}
		case time.Time:
			buf[0] = 0x06
			binary.LittleEndian.PutUint64(buf[1:9], uint64(val.UnixMicro()))
			if _, err := w.Write(buf[:9]); err != nil {
				return err
			}
		case storage.Decimal:
			// Tag 0x07: Decimal codec (scale int32 + length uint32 + raw unscaled string bytes)
			// Preserves exact scale and unscaled mathematical value across external sort spill cycles.
			buf[0] = 0x07
			binary.LittleEndian.PutUint32(buf[1:5], uint32(val.Scale()))
			unscaled := val.UnscaledValue()
			unscaledBytes := []byte(unscaled.String())
			binary.LittleEndian.PutUint32(buf[5:9], uint32(len(unscaledBytes)))
			if _, err := w.Write(buf[:9]); err != nil {
				return err
			}
			if len(unscaledBytes) > 0 {
				if _, err := w.Write(unscaledBytes); err != nil {
					return err
				}
			}
		case json.Number:
			if i64, err := val.Int64(); err == nil {
				buf[0] = 0x01
				binary.LittleEndian.PutUint64(buf[1:9], uint64(i64))
				if _, err := w.Write(buf[:9]); err != nil {
					return err
				}
			} else if f64, err := val.Float64(); err == nil {
				buf[0] = 0x02
				binary.LittleEndian.PutUint64(buf[1:9], math.Float64bits(f64))
				if _, err := w.Write(buf[:9]); err != nil {
					return err
				}
			} else {
				s := string(val)
				buf[0] = 0x03
				binary.LittleEndian.PutUint32(buf[1:5], uint32(len(s)))
				if _, err := w.Write(buf[:5]); err != nil {
					return err
				}
				if len(s) > 0 {
					if _, err := w.WriteString(s); err != nil {
						return err
					}
				}
			}
		default:
			s := fmt.Sprintf("%v", val)
			buf[0] = 0x03
			binary.LittleEndian.PutUint32(buf[1:5], uint32(len(s)))
			if _, err := w.Write(buf[:5]); err != nil {
				return err
			}
			if len(s) > 0 {
				if _, err := w.WriteString(s); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (d *spillDecoder) Decode(indexMap *ColumnIndexMap) (Tuple, error) {
	var header [4]byte
	if _, err := io.ReadFull(d.r, header[:]); err != nil {
		return Tuple{}, err
	}
	colCount := int(binary.LittleEndian.Uint32(header[:]))
	vals := make([]any, colCount)

	var numBuf [8]byte
	for i := 0; i < colCount; i++ {
		tag, err := d.r.ReadByte()
		if err != nil {
			return Tuple{}, err
		}
		switch tag {
		case 0x00:
			vals[i] = nil
		case 0x01:
			if _, err := io.ReadFull(d.r, numBuf[:]); err != nil {
				return Tuple{}, err
			}
			vals[i] = int64(binary.LittleEndian.Uint64(numBuf[:]))
		case 0x02:
			if _, err := io.ReadFull(d.r, numBuf[:]); err != nil {
				return Tuple{}, err
			}
			vals[i] = math.Float64frombits(binary.LittleEndian.Uint64(numBuf[:]))
		case 0x03:
			var lenBuf [4]byte
			if _, err := io.ReadFull(d.r, lenBuf[:]); err != nil {
				return Tuple{}, err
			}
			strLen := int(binary.LittleEndian.Uint32(lenBuf[:]))
			if strLen == 0 {
				vals[i] = ""
			} else {
				strBytes := make([]byte, strLen)
				if _, err := io.ReadFull(d.r, strBytes); err != nil {
					return Tuple{}, err
				}
				vals[i] = string(strBytes)
			}
		case 0x04:
			b, err := d.r.ReadByte()
			if err != nil {
				return Tuple{}, err
			}
			vals[i] = b != 0
		case 0x05:
			var lenBuf [4]byte
			if _, err := io.ReadFull(d.r, lenBuf[:]); err != nil {
				return Tuple{}, err
			}
			byteLen := int(binary.LittleEndian.Uint32(lenBuf[:]))
			rawBytes := make([]byte, byteLen)
			if byteLen > 0 {
				if _, err := io.ReadFull(d.r, rawBytes); err != nil {
					return Tuple{}, err
				}
			}
			vals[i] = rawBytes
		case 0x06:
			if _, err := io.ReadFull(d.r, numBuf[:]); err != nil {
				return Tuple{}, err
			}
			vals[i] = time.UnixMicro(int64(binary.LittleEndian.Uint64(numBuf[:]))).UTC()
		case 0x07:
			// Decimal codec
			var decHeader [8]byte
			if _, err := io.ReadFull(d.r, decHeader[:]); err != nil {
				return Tuple{}, err
			}
			scale := int32(binary.LittleEndian.Uint32(decHeader[:4]))
			rawLen := int(binary.LittleEndian.Uint32(decHeader[4:8]))
			rawBytes := make([]byte, rawLen)
			if rawLen > 0 {
				if _, err := io.ReadFull(d.r, rawBytes); err != nil {
					return Tuple{}, err
				}
			}
			unscaled := new(big.Int)
			if _, ok := unscaled.SetString(string(rawBytes), 10); !ok {
				return Tuple{}, fmt.Errorf("corrupt spill decimal unscaled string: %s", string(rawBytes))
			}
			vals[i] = storage.NewDecimal(unscaled, scale)
		default:
			return Tuple{}, fmt.Errorf("unknown spill codec tag: 0x%02x", tag)
		}
	}

	return Tuple{
		Values: vals,
		Index:  indexMap,
	}, nil
}

func (s *SortIterator) spillRun() error {
	s.sortSlice(s.tuples)

	f, err := os.CreateTemp(s.tempDir, "lionsql-sort-run-*.tmp")
	if err != nil {
		return fmt.Errorf("failed to create sort spill file: %w", err)
	}

	w := bufio.NewWriterSize(f, 64*1024)
	var scratch [16]byte
	for _, t := range s.tuples {
		if err := encodeSpillTuple(w, t, scratch[:]); err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
			return fmt.Errorf("failed to encode tuple in sort spill: %w", err)
		}
	}
	if err := w.Flush(); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return fmt.Errorf("failed to flush sort spill: %w", err)
	}
	stat, sErr := f.Stat()
	if sErr == nil && stat.Size() > 0 {
		s.spillBytes += stat.Size()
	} else {
		s.spillBytes += s.peakMemory
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(f.Name())
		return fmt.Errorf("failed to close sort spill file: %w", err)
	}

	s.runFiles = append(s.runFiles, f.Name())
	s.spillCount++
	s.tuples = s.tuples[:0]
	return nil
}

func (s *SortIterator) Open(ctx context.Context) (retErr error) {
	if s.child == nil {
		return fmt.Errorf("sort: child iterator is nil")
	}
	if err := s.child.Open(ctx); err != nil {
		return err
	}

	// [RULE:HandleHygiene] Any failure after spilling must release run files and handles
	// immediately, because callers do not Close() an iterator whose Open() failed.
	defer func() {
		if retErr != nil {
			s.releaseSpillResources()
			if s.child != nil {
				_ = s.child.Close()
			}
		}
	}()

	childCols := s.child.Schema()
	childIndexMap := s.child.ColIndexMap()
	if childIndexMap == nil && len(childCols) > 0 {
		childIndexMap = NewColumnIndexMapFromCols(childCols)
	}
	s.childIndexMap = childIndexMap

	if len(s.items) == 1 && !s.hasExpr && s.items[0].parsed == nil && s.items[0].nullsFirst == nil {
		if _, posErr := strconv.Atoi(s.items[0].key); posErr != nil {
			if idxScan := findIndexScanIterator(s.child); idxScan != nil && idxScan.IsPKRangeSorted(s.items[0].key, s.items[0].descending) {
				s.passthrough = true
				s.sortMethod = "index-order passthrough"
				return nil
			}
		}
	}

	if childIndexMap != nil {
		for _, item := range s.items {
			if pos, err := strconv.Atoi(item.key); err == nil {
				if pos < 1 || pos > len(childCols) {
					return fmt.Errorf("ORDER BY position %d is not in select list", pos)
				}
				continue
			}
			cleanKey := strings.TrimSpace(cleanIdentifierParts(item.key))
			if cleanKey == "" {
				continue
			}
			if item.parsed != nil {
				if sqlutil.ContainsKeyword(item.key, "SELECT", true) {
					continue
				}
				refs := planner.ExtractColumnRefs(item.key)
				for _, ref := range refs {
					col := ref.Column
					if _, ok := childIndexMap.Index(col); !ok {
						qualified := col
						if ref.TableOrAlias != "" {
							qualified = ref.TableOrAlias + "." + col
						}
						if _, ok2 := childIndexMap.Index(qualified); !ok2 {
							if sqlutil.IsSQLTypeName(col) {
								continue
							}
							return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist", col)
						}
					}
				}
				continue
			}
			if _, ok := childIndexMap.Index(cleanKey); !ok {
				bare := cleanKey
				if _, b, okP := proc.ParseQualifiedIdent(cleanKey); okP {
					bare = b
				}
				if _, ok2 := childIndexMap.Index(bare); !ok2 {
					return storage.ClassErrorf(storage.ErrObjectNotFound, "column %q does not exist", item.key)
				}
			}
		}

		// [PERF-SORT-PREBOUND-COMPARATOR-1] Pre-bind column index for O(1) direct slot comparison:
		// Avoids repetitive strconv.Atoi and lookupVal string searches during O(N log N) sort comparisons.
		for i := range s.items {
			item := &s.items[i]
			if item.isPos || item.parsed != nil {
				continue
			}
			cleanKey := strings.TrimSpace(cleanIdentifierParts(item.key))
			if idx, ok := childIndexMap.Index(cleanKey); ok && idx >= 0 {
				item.colIdx = idx
			} else if q, bare, okP := proc.ParseQualifiedIdent(cleanKey); okP && q != "" {
				if idx, ok2 := childIndexMap.Index(bare); ok2 && idx >= 0 {
					item.colIdx = idx
				}
			}
		}
	}

	if s.workMem <= 0 {
		s.workMem = DefaultWorkMem
	}
	if s.tempDir == "" {
		s.tempDir = os.TempDir()
	}

	s.tuples = nil
	s.idx = 0
	s.spillCount = 0
	s.spillBytes = 0
	s.runFiles = nil
	s.openFiles = nil
	s.decoders = nil
	s.mHeap = nil
	s.sortMethod = "quicksort"
	s.peakMemory = 0
	s.outChunk.Reset()
	s.outIdx = 0

	var curMem int64 = 0
	inChunk := GetChunk()
	defer PutChunk(inChunk)

	// Top-N Heapsort Optimization:
	// When a limit k is specified, maintain a bounded max-heap of size at most k.
	// Non-qualifying incoming tuples are rejected in O(1) without expanding memory or spilling to disk.
	if s.limit > 0 {
		if s.hasExpr {
			h := &topNEntryHeap{cmp: s.compareKeys}
			heap.Init(h)

			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				default:
				}

				err := PullChunk(ctx, s.child, inChunk, DefaultChunkSize)
				if err != nil && err != io.EOF {
					return err
				}
				if inChunk.Len() == 0 && err == io.EOF {
					break
				}

				for _, tuple := range inChunk.Tuples {
					keys, err := s.evalSortKeys(tuple)
					if err != nil {
						return err
					}
					entry := sortEntry{tuple: tuple, keys: keys}
					if int64(h.Len()) < s.limit {
						tSize := EstimateTupleSize(tuple)
						heap.Push(h, entry)
						curMem += tSize
					} else if s.compareKeys(entry.keys, h.items[0].keys) < 0 {
						tSize := EstimateTupleSize(tuple)
						oldSize := EstimateTupleSize(h.items[0].tuple)
						h.items[0] = entry
						heap.Fix(h, 0)
						curMem = curMem - oldSize + tSize
					}
					if curMem > s.peakMemory {
						s.peakMemory = curMem
					}
					if s.workMem > 0 && curMem > s.workMem {
						return fmt.Errorf("sort top-N memory (%d bytes) exceeded work_mem (%d bytes)", curMem, s.workMem)
					}
				}

				if err == io.EOF {
					break
				}
			}

			s.sortEntries(h.items)
			s.tuples = make([]Tuple, len(h.items))
			for i := range h.items {
				s.tuples[i] = h.items[i].tuple
			}
			s.sortMethod = "top-N heapsort"
			return nil
		}

		h := &topNHeap{cmp: s.compareTuples}
		heap.Init(h)
		firstBound := false

		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}

			err := PullChunk(ctx, s.child, inChunk, DefaultChunkSize)
			if err != nil && err != io.EOF {
				return err
			}
			if inChunk.Len() == 0 && err == io.EOF {
				break
			}

			for _, tuple := range inChunk.Tuples {
				if !firstBound {
					s.bindSortSlots(tuple)
					firstBound = true
				}
				if int64(h.Len()) < s.limit {
					tSize := EstimateTupleSize(tuple)
					heap.Push(h, tuple)
					curMem += tSize
				} else if s.compareTuples(tuple, h.items[0]) < 0 {
					tSize := EstimateTupleSize(tuple)
					oldSize := EstimateTupleSize(h.items[0])
					h.items[0] = tuple
					heap.Fix(h, 0)
					curMem = curMem - oldSize + tSize
				}
				if curMem > s.peakMemory {
					s.peakMemory = curMem
				}
				if s.workMem > 0 && curMem > s.workMem {
					return fmt.Errorf("sort top-N memory (%d bytes) exceeded work_mem (%d bytes)", curMem, s.workMem)
				}
			}

			if err == io.EOF {
				break
			}
		}

		s.tuples = h.items
		s.sortSlice(s.tuples)
		s.sortMethod = "top-N heapsort"
		return nil
	}

	// Materialize incoming child tuples in chunks
	if s.hasExpr {
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}

			err := PullChunk(ctx, s.child, inChunk, DefaultChunkSize)
			if err != nil && err != io.EOF {
				return err
			}
			if inChunk.Len() == 0 && err == io.EOF {
				break
			}

			for _, tuple := range inChunk.Tuples {
				keys, err := s.evalSortKeys(tuple)
				if err != nil {
					return err
				}
				entry := sortEntry{tuple: tuple, keys: keys}
				tSize := EstimateTupleSize(tuple)
				if curMem+tSize > s.workMem && len(s.entries) > 0 {
					if err := s.spillRunEntries(); err != nil {
						return err
					}
					curMem = 0
				}

				s.entries = append(s.entries, entry)
				curMem += tSize
				if curMem > s.peakMemory {
					s.peakMemory = curMem
				}
				if s.workMem > 0 && curMem > s.workMem {
					return fmt.Errorf("sort top-N memory (%d bytes) exceeded work_mem (%d bytes)", curMem, s.workMem)
				}
			}

			if err == io.EOF {
				break
			}
		}

		// Case 1: In-Memory Fast Path (all data fits in workMem)
		if len(s.runFiles) == 0 {
			s.sortEntries(s.entries)
			s.tuples = make([]Tuple, len(s.entries))
			for i := range s.entries {
				s.tuples[i] = s.entries[i].tuple
			}
			s.entries = nil
			s.sortMethod = "quicksort"
			return nil
		}

		// Case 2: Spill to Disk Path (External Merge Sort)
		if len(s.entries) > 0 {
			if err := s.spillRunEntries(); err != nil {
				return err
			}
			s.entries = nil
		}

		s.sortMethod = "external merge"
		s.mHeap = &tupleMergeHeap{
			cmp: s.compareTuples,
		}
		heap.Init(s.mHeap)
		for i, runPath := range s.runFiles {
			f, err := os.Open(runPath)
			if err != nil {
				return fmt.Errorf("failed to open sort run %q: %w", runPath, err)
			}
			s.openFiles = append(s.openFiles, f)
			dec := newSpillDecoder(f)
			s.decoders = append(s.decoders, dec)

			firstTuple, err := dec.Decode(s.childIndexMap)
			if err != nil {
				if err != io.EOF {
					return fmt.Errorf("sort merge decode run file %q failed: %w", runPath, err)
				}
			} else {
				heap.Push(s.mHeap, heapItem{tuple: firstTuple, runIdx: i})
			}
		}
		return nil
	}

	firstBound := false
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		err := PullChunk(ctx, s.child, inChunk, DefaultChunkSize)
		if err != nil && err != io.EOF {
			return err
		}
		if inChunk.Len() == 0 && err == io.EOF {
			break
		}

		for _, tuple := range inChunk.Tuples {
			if !firstBound {
				s.bindSortSlots(tuple)
				firstBound = true
			}
			tSize := EstimateTupleSize(tuple)
			if curMem+tSize > s.workMem && len(s.tuples) > 0 {
				if err := s.spillRun(); err != nil {
					return err
				}
				curMem = 0
			}

			s.tuples = append(s.tuples, tuple)
			curMem += tSize
			if curMem > s.peakMemory {
				s.peakMemory = curMem
			}
		}

		if err == io.EOF {
			break
		}
	}

	// Case 1: In-Memory Fast Path (all data fits in workMem)
	if len(s.runFiles) == 0 {
		if len(s.tuples) > 0 {
			s.bindSortSlots(s.tuples[0])
		}
		s.sortSlice(s.tuples)
		s.sortMethod = "quicksort"
		return nil
	}

	// Case 2: Spill to Disk Path (External Merge Sort)
	if len(s.tuples) > 0 {
		if err := s.spillRun(); err != nil {
			return err
		}
		s.tuples = nil
	}

	const maxMergeFanIn = 64
	if err := s.compactSpillRuns(maxMergeFanIn); err != nil {
		return err
	}

	s.sortMethod = "external merge"

	s.mHeap = &tupleMergeHeap{
		cmp: s.compareTuples,
	}
	heap.Init(s.mHeap)

	for i, runPath := range s.runFiles {
		f, err := os.Open(runPath)
		if err != nil {
			return fmt.Errorf("failed to open sort run %q: %w", runPath, err)
		}
		s.openFiles = append(s.openFiles, f)
		dec := newSpillDecoder(f)
		s.decoders = append(s.decoders, dec)

		firstTuple, err := dec.Decode(s.childIndexMap)
		if err != nil {
			if err != io.EOF {
				return fmt.Errorf("sort merge decode run file %q failed: %w", runPath, err)
			}
		} else {
			heap.Push(s.mHeap, heapItem{tuple: firstTuple, runIdx: i})
		}
	}

	return nil
}

func (s *SortIterator) NextChunk(ctx context.Context, dest *Chunk) error {
	if s.passthrough {
		return PullChunk(ctx, s.child, dest, DefaultChunkSize)
	}
	dest.Reset()
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	// In-memory reading
	if len(s.runFiles) == 0 {
		if s.idx >= len(s.tuples) {
			return io.EOF
		}
		for dest.Len() < DefaultChunkSize && s.idx < len(s.tuples) {
			dest.Tuples = append(dest.Tuples, s.tuples[s.idx])
			s.idx++
		}
		return nil
	}

	// External merge reading via Min-Heap
	if s.mHeap == nil || s.mHeap.Len() == 0 {
		return io.EOF
	}

	for dest.Len() < DefaultChunkSize && s.mHeap.Len() > 0 {
		top := heap.Pop(s.mHeap).(heapItem)
		dest.Tuples = append(dest.Tuples, top.tuple)

		// Advance reader of the stream that just emitted top
		nextTuple, err := s.decoders[top.runIdx].Decode(s.childIndexMap)
		if err != nil {
			if err != io.EOF {
				return fmt.Errorf("sort merge decode run file failed: %w", err)
			}
		} else {
			heap.Push(s.mHeap, heapItem{tuple: nextTuple, runIdx: top.runIdx})
		}
	}

	if dest.Len() == 0 {
		return io.EOF
	}
	return nil
}

func findIndexScanIterator(it Iterator) *IndexScanIterator {
	curr := it
	for curr != nil {
		switch v := curr.(type) {
		case *IndexScanIterator:
			return v
		case *InstrumentedIterator:
			curr = v.child
		case *FilterIterator:
			curr = v.child
		default:
			return nil
		}
	}
	return nil
}

func (s *SortIterator) Next(ctx context.Context) (Tuple, error) {
	if s.outIdx < len(s.outChunk.Tuples) {
		t := s.outChunk.Tuples[s.outIdx]
		s.outIdx++
		return t, nil
	}
	s.outChunk.Reset()
	s.outIdx = 0
	if err := s.NextChunk(ctx, &s.outChunk); err != nil {
		return Tuple{}, err
	}
	if len(s.outChunk.Tuples) == 0 {
		return Tuple{}, io.EOF
	}
	t := s.outChunk.Tuples[0]
	s.outIdx = 1
	return t, nil
}

// EarlyAbort immediately releases any disk spill runs and propagates the early termination to its child.
func (s *SortIterator) EarlyAbort() {
	s.releaseSpillResources()
	if a, ok := s.child.(EarlyAbortable); ok {
		a.EarlyAbort()
	}
}

func (s *SortIterator) Close() error {
	s.closeOnce.Do(func() {
		s.tuples = nil
		s.idx = 0
		s.outChunk.Reset()
		s.outIdx = 0

		s.releaseSpillResources()

		if s.child != nil {
			s.closeErr = s.child.Close()
		}
	})
	return s.closeErr
}

// releaseSpillResources closes open run-file handles and removes all temporary run files.
func (s *SortIterator) releaseSpillResources() {
	for _, f := range s.openFiles {
		_ = f.Close()
	}
	s.openFiles = nil
	s.decoders = nil

	for _, path := range s.runFiles {
		_ = os.Remove(path)
	}
	s.runFiles = nil
	s.mHeap = nil
}

func (s *SortIterator) Schema() []string {
	if s.child != nil {
		return s.child.Schema()
	}
	return nil
}

func (s *SortIterator) ColIndexMap() *ColumnIndexMap {
	if s.child != nil {
		return s.child.ColIndexMap()
	}
	return nil
}

func (s *SortIterator) ColumnRawType(colName string) string {
	return resolveColumnRawType(s.child, colName)
}

// compactSpillRuns performs multi-pass N-way merges whenever runFiles exceeds fanIn,
// bounding concurrent open file descriptors during external sort ([RULE:HandleHygiene]).
func (s *SortIterator) compactSpillRuns(fanIn int) error {
	for len(s.runFiles) > fanIn {
		var nextRuns []string
		for i := 0; i < len(s.runFiles); i += fanIn {
			end := i + fanIn
			if end > len(s.runFiles) {
				end = len(s.runFiles)
			}
			batch := s.runFiles[i:end]
			if len(batch) == 1 {
				nextRuns = append(nextRuns, batch[0])
				continue
			}
			mergedPath, err := s.mergeSpillBatch(batch)
			if err != nil {
				for _, p := range nextRuns {
					_ = os.Remove(p)
				}
				return err
			}
			for _, oldPath := range batch {
				_ = os.Remove(oldPath)
			}
			nextRuns = append(nextRuns, mergedPath)
		}
		s.runFiles = nextRuns
	}
	return nil
}

func (s *SortIterator) mergeSpillBatch(batch []string) (string, error) {
	files := make([]*os.File, 0, len(batch))
	decs := make([]*spillDecoder, 0, len(batch))
	defer func() {
		for _, f := range files {
			_ = f.Close()
		}
	}()

	mHeap := &tupleMergeHeap{cmp: s.compareTuples}
	heap.Init(mHeap)

	for i, runPath := range batch {
		f, err := os.Open(runPath)
		if err != nil {
			return "", fmt.Errorf("failed to open sort run %q: %w", runPath, err)
		}
		files = append(files, f)
		dec := newSpillDecoder(f)
		decs = append(decs, dec)
		tup, err := dec.Decode(s.childIndexMap)
		if err != nil {
			if err != io.EOF {
				return "", fmt.Errorf("sort merge decode run file %q failed: %w", runPath, err)
			}
			continue
		}
		heap.Push(mHeap, heapItem{tuple: tup, runIdx: i})
	}

	out, err := os.CreateTemp(s.tempDir, "lionsql-sort-run-*.tmp")
	if err != nil {
		return "", fmt.Errorf("failed to create merged sort spill file: %w", err)
	}
	w := bufio.NewWriterSize(out, 64*1024)
	var scratch [16]byte
	for mHeap.Len() > 0 {
		top := heap.Pop(mHeap).(heapItem)
		if err := encodeSpillTuple(w, top.tuple, scratch[:]); err != nil {
			_ = out.Close()
			_ = os.Remove(out.Name())
			return "", fmt.Errorf("failed to encode merged sort tuple: %w", err)
		}
		nextTup, err := decs[top.runIdx].Decode(s.childIndexMap)
		if err == nil {
			heap.Push(mHeap, heapItem{tuple: nextTup, runIdx: top.runIdx})
		} else if err != io.EOF {
			_ = out.Close()
			_ = os.Remove(out.Name())
			return "", fmt.Errorf("sort merge decode failed: %w", err)
		}
	}
	if err := w.Flush(); err != nil {
		_ = out.Close()
		_ = os.Remove(out.Name())
		return "", err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(out.Name())
		return "", err
	}
	return out.Name(), nil
}
