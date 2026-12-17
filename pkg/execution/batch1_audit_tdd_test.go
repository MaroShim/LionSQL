package execution

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"lionsql/pkg/storage"
)

func TestBatch1_SortSpill_MaterializesLazyTuple(t *testing.T) {
	sch := &storage.TableSchema{
		Name: "t_spill",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "payload", Type: storage.TypeVarChar},
		},
	}
	raw, err := storage.EncodeTuple(sch, storage.Record{
		"id":      storage.IntValue(1),
		"payload": storage.StringValue("hello-world"),
	})
	if err != nil {
		t.Fatalf("EncodeTuple: %v", err)
	}
	lazy, err := storage.NewLazyTuple(sch, raw)
	if err != nil {
		t.Fatalf("NewLazyTuple: %v", err)
	}
	colMap := NewColumnIndexMap(sch, "")
	tup := Tuple{
		Values: make([]any, len(sch.Columns)),
		Index:  colMap,
		Lazy:   lazy,
	}

	var buf bytes.Buffer
	bw := bufio.NewWriter(&buf)
	scratch := make([]byte, 64)
	if err := encodeSpillTuple(bw, tup, scratch); err != nil {
		t.Fatalf("encodeSpillTuple: %v", err)
	}
	_ = bw.Flush()

	dec := newSpillDecoder(&buf)
	out, err := dec.Decode(colMap)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Values) != 2 || out.Values[1] != "hello-world" {
		t.Fatalf("expected materialized payload 'hello-world', got %v", out.Values)
	}
}

func TestBatch1_WindowIterator_OpenResetsEvalErr(t *testing.T) {
	w := &WindowIterator{
		child:   &emptyTestIter{},
		evalErr: errors.New("stale error"),
	}
	if err := w.Open(context.Background()); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if w.evalErr != nil {
		t.Fatalf("expected evalErr to be reset on Open, got %v", w.evalErr)
	}
}

type failingOpenIter struct {
	emptyTestIter
	err error
}

func (f *failingOpenIter) Open(ctx context.Context) error { return f.err }

type emptyTestIter struct{}

func (e *emptyTestIter) Open(ctx context.Context) error   { return nil }
func (e *emptyTestIter) Next(ctx context.Context) (Tuple, error) { return Tuple{}, io.EOF }
func (e *emptyTestIter) Close() error                     { return nil }
func (e *emptyTestIter) ColIndexMap() *ColumnIndexMap     { return nil }
func (e *emptyTestIter) Schema() []string                 { return nil }

func TestBatch1_HashJoin_OpenResetsZoneMapAndFreesArenaOnProbeErr(t *testing.T) {
	hj := &HashJoinIterator{
		left:          &failingOpenIter{err: errors.New("probe open boom")},
		right:         &emptyTestIter{},
		leftKey:       "id",
		rightKey:      "id",
		hasIntZoneMap: true,
		minIntKey:     10,
		maxIntKey:     20,
	}
	err := hj.Open(context.Background())
	if err == nil {
		t.Fatalf("expected probe open error")
	}
	if hj.hasIntZoneMap {
		t.Fatalf("expected hasIntZoneMap reset on Open")
	}
	if hj.ownedArena != nil {
		t.Fatalf("expected ownedArena to be returned on probe Open failure")
	}
}
