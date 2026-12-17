package execution

import (
	"context"
	"fmt"
	"io"
	"math"
	"strings"
	"sync"
	"time"

	"lionsql/pkg/storage"
)

// SetOpType defines the relational set operation variant.
type SetOpType int

const (
	SetOpUnion SetOpType = iota + 1
	SetOpUnionAll
	SetOpIntersect
	SetOpExcept
)

func (s SetOpType) String() string {
	switch s {
	case SetOpUnion:
		return "UNION"
	case SetOpUnionAll:
		return "UNION ALL"
	case SetOpIntersect:
		return "INTERSECT"
	case SetOpExcept:
		return "EXCEPT"
	default:
		return "UNKNOWN"
	}
}

// ParseSetOpType converts a SQL string (e.g. "UNION", "UNION ALL", "INTERSECT", "EXCEPT", "MINUS") to SetOpType.
func ParseSetOpType(raw string) (SetOpType, error) {
	upper := strings.TrimSpace(strings.ToUpper(raw))
	switch upper {
	case "UNION":
		return SetOpUnion, nil
	case "UNION ALL":
		return SetOpUnionAll, nil
	case "INTERSECT":
		return SetOpIntersect, nil
	case "EXCEPT", "MINUS":
		return SetOpExcept, nil
	default:
		return 0, fmt.Errorf("unrecognized set operator %q", raw)
	}
}

// SetOpIterator executes relational set operations (UNION, UNION ALL, INTERSECT, EXCEPT)
// over two child Volcano iterators following ANSI SQL semantics.
type SetOpIterator struct {
	left        Iterator
	right       Iterator
	op          SetOpType
	schema      []string
	colIndexMap *ColumnIndexMap

	leftDone bool
	seen     map[string]struct{}
	rightSet map[string]struct{}
	workMem  int64
	usedMem  int64

	closeOnce sync.Once
	closeErr  error
}

func trackHashSetMem(usedMem *int64, workMem int64, key, opName string) error {
	budget := workMem
	if budget <= 0 {
		budget = DefaultWorkMem
	}
	cost := int64(len(key)) + 64
	if *usedMem+cost > budget {
		return fmt.Errorf("%s exceeded work_mem budget (%d bytes)", opName, budget)
	}
	*usedMem += cost
	return nil
}

// NewSetOpIterator creates a new SetOpIterator combining left and right iterators.
func NewSetOpIterator(left, right Iterator, op SetOpType) *SetOpIterator {
	var cols []string
	if left != nil {
		cols = left.Schema()
	}
	return &SetOpIterator{
		left:        left,
		right:       right,
		op:          op,
		schema:      cols,
		colIndexMap: NewColumnIndexMapFromCols(cols),
		workMem:     DefaultWorkMem,
		seen:        make(map[string]struct{}),
		rightSet:    make(map[string]struct{}),
	}
}

// SetWorkMem overrides the memory limit for SetOpIterator deduplication buffers.
func (s *SetOpIterator) SetWorkMem(bytes int64) {
	if bytes > 0 {
		s.workMem = bytes
	}
}

func (s *SetOpIterator) Open(ctx context.Context) error {
	if s.left == nil || s.right == nil {
		return fmt.Errorf("set operator requires both left and right iterators")
	}

	if err := s.left.Open(ctx); err != nil {
		return fmt.Errorf("set operator left child open error: %w", err)
	}
	if err := s.right.Open(ctx); err != nil {
		_ = s.left.Close()
		return fmt.Errorf("set operator right child open error: %w", err)
	}

	leftSchema := s.left.Schema()
	rightSchema := s.right.Schema()

	if len(leftSchema) != len(rightSchema) {
		_ = s.left.Close()
		_ = s.right.Close()
		return fmt.Errorf("all queries combined using %s must have an equal number of expressions (%d != %d)",
			s.op.String(), len(leftSchema), len(rightSchema))
	}

	s.schema = make([]string, len(leftSchema))
	copy(s.schema, leftSchema)
	s.colIndexMap = NewColumnIndexMapFromCols(s.schema)
	// Also register right-hand column names/qualifiers onto s.colIndexMap so trailing ORDER BY
	// referencing right-hand qualifiers (e.g. ORDER BY unionorder2.c2) resolves to the positional slot.
	for i, rc := range rightSchema {
		cleanRC := strings.Trim(rc, "[]\"'`")
		if _, exists := s.colIndexMap.indices[rc]; !exists {
			s.colIndexMap.indices[rc] = i
			s.colIndexMap.indices[strings.ToLower(rc)] = i
		}
		if _, exists := s.colIndexMap.indices[cleanRC]; !exists {
			s.colIndexMap.indices[cleanRC] = i
			s.colIndexMap.indices[strings.ToLower(cleanRC)] = i
		}
		if dotIdx := strings.Index(rc, "."); dotIdx != -1 {
			bare := rc[dotIdx+1:]
			cleanBare := strings.Trim(bare, "[]\"'`")
			if _, exists := s.colIndexMap.indices[bare]; !exists {
				s.colIndexMap.indices[bare] = i
				s.colIndexMap.indices[strings.ToLower(bare)] = i
			}
			if _, exists := s.colIndexMap.indices[cleanBare]; !exists {
				s.colIndexMap.indices[cleanBare] = i
				s.colIndexMap.indices[strings.ToLower(cleanBare)] = i
			}
		}
	}
	s.leftDone = false
	s.usedMem = 0
	s.seen = make(map[string]struct{})
	s.rightSet = make(map[string]struct{})

	// For INTERSECT and EXCEPT, materialize the right child into a hash set for membership testing
	if s.op == SetOpIntersect || s.op == SetOpExcept {
		for {
			select {
			case <-ctx.Done():
				_ = s.left.Close()
				_ = s.right.Close()
				return ctx.Err()
			default:
			}

			t, err := s.right.Next(ctx)
			if err == io.EOF {
				break
			}
			if err != nil {
				_ = s.left.Close()
				_ = s.right.Close()
				return fmt.Errorf("set operator right child materialization error: %w", err)
			}
			key := encodeTupleKey(&t)
			if _, exists := s.rightSet[key]; !exists {
				if err := trackHashSetMem(&s.usedMem, s.workMem, key, "set operator"); err != nil {
					_ = s.left.Close()
					_ = s.right.Close()
					return err
				}
				s.rightSet[key] = struct{}{}
			}
		}
	}

	return nil
}

func (s *SetOpIterator) Next(ctx context.Context) (Tuple, error) {
	select {
	case <-ctx.Done():
		return Tuple{}, ctx.Err()
	default:
	}

	switch s.op {
	case SetOpUnionAll:
		return s.nextUnionAll(ctx)
	case SetOpUnion:
		return s.nextUnion(ctx)
	case SetOpIntersect:
		return s.nextIntersect(ctx)
	case SetOpExcept:
		return s.nextExcept(ctx)
	default:
		return Tuple{}, fmt.Errorf("unsupported set operator type: %v", s.op)
	}
}

func (s *SetOpIterator) nextUnionAll(ctx context.Context) (Tuple, error) {
	if !s.leftDone {
		t, err := s.left.Next(ctx)
		if err == nil {
			t.Index = s.colIndexMap
			return t, nil
		}
		if err != io.EOF {
			return Tuple{}, err
		}
		s.leftDone = true
	}

	t, err := s.right.Next(ctx)
	if err != nil {
		return Tuple{}, err
	}
	t.Index = s.colIndexMap
	return t, nil
}

func (s *SetOpIterator) nextUnion(ctx context.Context) (Tuple, error) {
	for {
		if !s.leftDone {
			t, err := s.left.Next(ctx)
			if err == nil {
				key := encodeTupleKey(&t)
				if _, exists := s.seen[key]; !exists {
					if err := trackHashSetMem(&s.usedMem, s.workMem, key, "UNION"); err != nil {
						return Tuple{}, err
					}
					s.seen[key] = struct{}{}
					t.Index = s.colIndexMap
					return t, nil
				}
				continue
			}
			if err != io.EOF {
				return Tuple{}, err
			}
			s.leftDone = true
		}

		t, err := s.right.Next(ctx)
		if err != nil {
			return Tuple{}, err
		}
		key := encodeTupleKey(&t)
		if _, exists := s.seen[key]; !exists {
			if err := trackHashSetMem(&s.usedMem, s.workMem, key, "UNION"); err != nil {
				return Tuple{}, err
			}
			s.seen[key] = struct{}{}
			t.Index = s.colIndexMap
			return t, nil
		}
	}
}

func (s *SetOpIterator) nextIntersect(ctx context.Context) (Tuple, error) {
	for {
		t, err := s.left.Next(ctx)
		if err != nil {
			return Tuple{}, err
		}
		key := encodeTupleKey(&t)
		if _, inRight := s.rightSet[key]; inRight {
			if _, emitted := s.seen[key]; !emitted {
				if err := trackHashSetMem(&s.usedMem, s.workMem, key, "INTERSECT"); err != nil {
					return Tuple{}, err
				}
				s.seen[key] = struct{}{}
				t.Index = s.colIndexMap
				return t, nil
			}
		}
	}
}

func (s *SetOpIterator) nextExcept(ctx context.Context) (Tuple, error) {
	for {
		t, err := s.left.Next(ctx)
		if err != nil {
			return Tuple{}, err
		}
		key := encodeTupleKey(&t)
		if _, inRight := s.rightSet[key]; !inRight {
			if _, emitted := s.seen[key]; !emitted {
				if err := trackHashSetMem(&s.usedMem, s.workMem, key, "EXCEPT"); err != nil {
					return Tuple{}, err
				}
				s.seen[key] = struct{}{}
				t.Index = s.colIndexMap
				return t, nil
			}
		}
	}
}

func (s *SetOpIterator) Close() error {
	s.closeOnce.Do(func() {
		var firstErr error
		if s.left != nil {
			if err := s.left.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if s.right != nil {
			if err := s.right.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		s.closeErr = firstErr
	})
	return s.closeErr
}

func (s *SetOpIterator) Schema() []string {
	return s.schema
}

func (s *SetOpIterator) ColIndexMap() *ColumnIndexMap {
	return s.colIndexMap
}

func encodeTupleKey(t *Tuple) string {
	if t == nil {
		return ""
	}
	t.Materialize() // Regression P0-33: Decode underlying LazyTuple before computing hash key

	var sb strings.Builder
	for i, v := range t.Values {
		if i > 0 {
			sb.WriteByte('\x00')
		}
		if sv, ok := v.(storage.Value); ok {
			v = sv.Interface()
		}
		if v == nil {
			sb.WriteString("N:")
			continue
		}
		switch val := v.(type) {
		case storage.Decimal:
			sb.WriteString("D:")
			sb.WriteString(val.String())
		case int64:
			sb.WriteString(fmt.Sprintf("I:%d", val))
		case int:
			sb.WriteString(fmt.Sprintf("I:%d", val))
		case int32:
			sb.WriteString(fmt.Sprintf("I:%d", val))
		case int16:
			sb.WriteString(fmt.Sprintf("I:%d", val))
		case int8:
			sb.WriteString(fmt.Sprintf("I:%d", val))
		case uint64:
			sb.WriteString(fmt.Sprintf("I:%d", val))
		case uint32:
			sb.WriteString(fmt.Sprintf("I:%d", val))
		case uint16:
			sb.WriteString(fmt.Sprintf("I:%d", val))
		case uint8:
			sb.WriteString(fmt.Sprintf("I:%d", val))
		case uint:
			sb.WriteString(fmt.Sprintf("I:%d", val))
		case float64:
			if val == 0 {
				val = 0
			}
			if math.Trunc(val) == val && val >= float64(math.MinInt64) && val < float64(math.MaxInt64) {
				sb.WriteString(fmt.Sprintf("I:%d", int64(val)))
			} else {
				sb.WriteString(fmt.Sprintf("F:%v", val))
			}
		case float32:
			f := float64(val)
			if f == 0 {
				f = 0
			}
			if math.Trunc(f) == f && f >= float64(math.MinInt64) && f < float64(math.MaxInt64) {
				sb.WriteString(fmt.Sprintf("I:%d", int64(f)))
			} else {
				sb.WriteString(fmt.Sprintf("F:%v", f))
			}
		case string:
			sb.WriteString("S:")
			sb.WriteString(val)
		case bool:
			sb.WriteString(fmt.Sprintf("B:%t", val))
		case time.Time:
			sb.WriteString("T:")
			sb.WriteString(val.Format(time.RFC3339Nano))
		default:
			sb.WriteString("?:")
			sb.WriteString(fmt.Sprintf("%v", val))
		}
	}
	return sb.String()
}

// SliceIterator yields tuples from an in-memory slice of rows.
type SliceIterator struct {
	tuples      []Tuple
	schema      []string
	colIndexMap *ColumnIndexMap
	idx         int
}

// NewSliceIterator creates a new SliceIterator from rows and column schema.
func NewSliceIterator(rows []map[string]any, cols []string) *SliceIterator {
	tuples := make([]Tuple, len(rows))
	colMap := NewColumnIndexMapFromCols(cols)
	for i, r := range rows {
		vals := make([]any, len(cols))
		for cIdx, c := range cols {
			if v, ok := r[c]; ok {
				vals[cIdx] = v
			} else if v, ok := r[strings.ToLower(c)]; ok {
				vals[cIdx] = v
			}
		}
		tuples[i] = Tuple{Values: vals, Index: colMap}
	}
	return &SliceIterator{
		tuples:      tuples,
		schema:      cols,
		colIndexMap: colMap,
	}
}

func (s *SliceIterator) Open(ctx context.Context) error {
	s.idx = 0
	return nil
}

func (s *SliceIterator) Next(ctx context.Context) (Tuple, error) {
	select {
	case <-ctx.Done():
		return Tuple{}, ctx.Err()
	default:
	}
	if s.idx >= len(s.tuples) {
		return Tuple{}, io.EOF
	}
	t := s.tuples[s.idx]
	s.idx++
	return t, nil
}

func (s *SliceIterator) Close() error {
	return nil
}

func (s *SliceIterator) Schema() []string {
	return s.schema
}

func (s *SliceIterator) ColIndexMap() *ColumnIndexMap {
	return s.colIndexMap
}

