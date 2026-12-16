package execution

import (
	"context"
	"fmt"
	"io"
	"strings"

	"lionsql/pkg/proc"
)

// DistinctOnIterator emits only the first tuple encountered for each distinct combination
// of DistinctOn key expressions (PostgreSQL SELECT DISTINCT ON (...)).
type DistinctOnIterator struct {
	child       Iterator
	exprStrs    []string
	parsedExprs []proc.Expr
	sessionVars map[string]any
	seen        map[string]struct{}
	workMem     int64
	usedMem     int64
	inChunk     Chunk
	inIdx       int
}

// NewDistinctOnIterator wraps child to emit the first tuple per DistinctOn key combination.
func NewDistinctOnIterator(child Iterator, exprStrs []string, sessionVars map[string]any) *DistinctOnIterator {
	d := &DistinctOnIterator{
		child:       child,
		exprStrs:    exprStrs,
		parsedExprs: make([]proc.Expr, len(exprStrs)),
		sessionVars: sessionVars,
		workMem:     DefaultWorkMem,
	}
	for i, s := range exprStrs {
		d.parsedExprs[i] = proc.ParseExprLowest(strings.TrimSpace(s))
	}
	return d
}

func (d *DistinctOnIterator) Open(ctx context.Context) error {
	if d.child == nil {
		return fmt.Errorf("distinct_on: child iterator is nil")
	}
	d.seen = make(map[string]struct{}, 64)
	d.usedMem = 0
	d.inChunk.Reset()
	d.inIdx = 0
	return d.child.Open(ctx)
}

func (d *DistinctOnIterator) buildKey(t Tuple) string {
	t.Materialize()
	var sb strings.Builder
	for i, pe := range d.parsedExprs {
		if i > 0 {
			sb.WriteByte('\x00')
		}
		var val any
		if pe != nil {
			if v, ok := EvalTupleExprWithContext(t, pe, nil, d.sessionVars); ok {
				val = v
			}
		} else if i < len(d.exprStrs) {
			if v, ok := lookupVal(t, d.exprStrs[i]); ok {
				val = v
			}
		}
		if val == nil {
			sb.WriteString("\x01NULL")
		} else {
			fmt.Fprintf(&sb, "\x02%T:%v", val, val)
		}
	}
	return sb.String()
}

func (d *DistinctOnIterator) Next(ctx context.Context) (Tuple, error) {
	for {
		if d.inIdx >= len(d.inChunk.Tuples) {
			d.inChunk.Reset()
			d.inIdx = 0
			err := PullChunk(ctx, d.child, &d.inChunk, DefaultChunkSize)
			if err != nil && err != io.EOF {
				return Tuple{}, err
			}
			if len(d.inChunk.Tuples) == 0 {
				return Tuple{}, io.EOF
			}
		}
		t := d.inChunk.Tuples[d.inIdx]
		d.inIdx++

		key := d.buildKey(t)
		if _, exists := d.seen[key]; exists {
			continue
		}
		if err := trackHashSetMem(&d.usedMem, d.workMem, key, "DISTINCT ON"); err != nil {
			return Tuple{}, err
		}
		d.seen[key] = struct{}{}
		return t, nil
	}
}

func (d *DistinctOnIterator) NextChunk(ctx context.Context, dest *Chunk) error {
	dest.Reset()
	for dest.Len() < DefaultChunkSize {
		t, err := d.Next(ctx)
		if err != nil {
			if dest.Len() > 0 && err == io.EOF {
				return nil
			}
			return err
		}
		dest.Tuples = append(dest.Tuples, t)
	}
	return nil
}

func (d *DistinctOnIterator) Close() error {
	d.seen = nil
	d.inChunk.Reset()
	if d.child != nil {
		return d.child.Close()
	}
	return nil
}

func (d *DistinctOnIterator) Schema() []string {
	if d.child != nil {
		return d.child.Schema()
	}
	return nil
}

func (d *DistinctOnIterator) ColIndexMap() *ColumnIndexMap {
	if d.child != nil {
		return d.child.ColIndexMap()
	}
	return nil
}
