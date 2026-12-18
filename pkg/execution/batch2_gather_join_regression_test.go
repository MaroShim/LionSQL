package execution

import (
	"context"
	"errors"
	"testing"
)

type errOpenIter struct {
	err error
}

func (e *errOpenIter) Open(context.Context) error       { return e.err }
func (e *errOpenIter) Next(context.Context) (Tuple, error) { return Tuple{}, nil }
func (e *errOpenIter) Close() error                     { return nil }
func (e *errOpenIter) Schema() []string                 { return nil }
func (e *errOpenIter) ColIndexMap() *ColumnIndexMap     { return nil }

func TestBatch2_HashJoinIterator_OpenFailureReleasesArena(t *testing.T) {
	hj := &HashJoinIterator{
		left:  &errOpenIter{},
		right: &errOpenIter{err: errors.New("boom")},
	}
	if err := hj.Open(t.Context()); err == nil {
		t.Fatalf("expected Open to return build error")
	}
	if hj.ownedArena != nil || hj.arena != nil {
		t.Fatalf("expected ownedArena and arena to be released on build Open failure")
	}
}
