package execution_test

import (
	"context"
	"io"
	"testing"

	"lionsql/pkg/execution"
	"lionsql/pkg/planner"
)

type mockSliceIterator struct {
	rows    []execution.Tuple
	currIdx int
	schema  []string
	idxMap  *execution.ColumnIndexMap
}

func newMockSliceIterator(schema []string, rows [][]any) *mockSliceIterator {
	idxMap := execution.NewColumnIndexMapFromCols(schema)
	tuples := make([]execution.Tuple, len(rows))
	for i, r := range rows {
		tuples[i] = execution.Tuple{
			Values: r,
			Index:  idxMap,
		}
	}
	return &mockSliceIterator{
		rows:   tuples,
		schema: schema,
		idxMap: idxMap,
	}
}

func (m *mockSliceIterator) Open(ctx context.Context) error {
	m.currIdx = 0
	return nil
}

func (m *mockSliceIterator) Next(ctx context.Context) (execution.Tuple, error) {
	if m.currIdx >= len(m.rows) {
		return execution.Tuple{}, io.EOF
	}
	t := m.rows[m.currIdx]
	m.currIdx++
	return t, nil
}

func (m *mockSliceIterator) Close() error {
	return nil
}

func (m *mockSliceIterator) Schema() []string {
	return m.schema
}

func (m *mockSliceIterator) ColIndexMap() *execution.ColumnIndexMap {
	return m.idxMap
}

func TestWindow_NegativeFrameOffset_FailsClosed(t *testing.T) {
	schema := []string{"id", "val"}
	data := [][]any{
		{int64(1), float64(100)},
		{int64(2), float64(200)},
	}
	child := newMockSliceIterator(schema, data)

	// Window with negative start offset: ROWS BETWEEN -1 PRECEDING AND 1 FOLLOWING
	// Should safely evaluate as empty frame and yield nil without panicking ([RULE:DefensiveIndexing])
	winDef := planner.WindowDef{
		Function: "SUM",
		Args:     []string{"val"},
		Alias:    "running_sum",
		OrderByKeys: []planner.SortKeyDef{
			{Column: "id", Direction: "ASC"},
		},
		Frame: &planner.WindowFrame{
			Unit:  planner.FrameRows,
			Start: planner.FrameBound{Type: planner.FramePreceding, Offset: -1},
			End:   planner.FrameBound{Type: planner.FrameFollowing, Offset: 1},
		},
	}

	winIter := execution.NewWindowIterator(child, []planner.WindowDef{winDef})
	err := winIter.Open(context.Background())
	if err != nil {
		t.Fatalf("winIter.Open failed: %v", err)
	}
	defer winIter.Close()

	row, err := winIter.Next(context.Background())
	if err != nil {
		t.Fatalf("winIter.Next failed: %v", err)
	}
	if row.Get("running_sum") != nil {
		t.Fatalf("expected nil for negative offset frame, got: %v", row.Get("running_sum"))
	}
}

func TestWindow_PartitionBy_NullVsStringCollision_Isolated(t *testing.T) {
	schema := []string{"grp", "val"}
	// Row 0 has grp = nil (SQL NULL)
	// Row 1 has grp = "<nil>" (literal string "<nil>")
	data := [][]any{
		{nil, float64(10)},
		{"<nil>", float64(20)},
	}
	child := newMockSliceIterator(schema, data)

	// COUNT(*) OVER (PARTITION BY grp)
	// If grp=nil and grp="<nil>" collide into the same partition, COUNT(*) would return 2 for both rows!
	// In correct isolated partitions, each partition has 1 row, so COUNT(*) must return 1 for each row!
	winDef := planner.WindowDef{
		Function:      "COUNT",
		Args:          []string{"*"},
		Alias:         "grp_count",
		PartitionKeys: []string{"grp"},
	}

	winIter := execution.NewWindowIterator(child, []planner.WindowDef{winDef})
	if err := winIter.Open(context.Background()); err != nil {
		t.Fatalf("winIter.Open failed: %v", err)
	}
	defer winIter.Close()

	t1, err := winIter.Next(context.Background())
	if err != nil {
		t.Fatalf("Next row 1 failed: %v", err)
	}
	t2, err := winIter.Next(context.Background())
	if err != nil {
		t.Fatalf("Next row 2 failed: %v", err)
	}

	cnt1 := t1.Get("grp_count")
	cnt2 := t2.Get("grp_count")

	if cnt1 != int64(1) || cnt2 != int64(1) {
		t.Fatalf("Partition collision detected: SQL NULL and string '<nil>' merged! cnt1=%v, cnt2=%v, expected 1 and 1", cnt1, cnt2)
	}
}
