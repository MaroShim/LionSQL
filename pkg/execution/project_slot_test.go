package execution

import (
	"context"
	"testing"

	"lionsql/pkg/planner"
)

func TestProjectionIterator_SlotPreCaching(t *testing.T) {
	ctx := context.Background()
	mock := newMockIterator([]string{"id", "first_name", "last_name", "amount"},
		[][]any{{int64(10), "Alice", "Smith", 100.5}},
	)

	proj := NewProjectionIterator(mock, []string{"id", "first_name AS name", "amount"})
	if err := proj.Open(ctx); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer proj.Close()

	// Verify that srcIdx was pre-resolved to physical offsets in mock schema
	if len(proj.fields) != 3 {
		t.Fatalf("expected 3 fields, got %d", len(proj.fields))
	}
	if proj.fields[0].srcIdx != 0 {
		t.Errorf("expected field 'id' srcIdx = 0, got %d", proj.fields[0].srcIdx)
	}
	if proj.fields[1].srcIdx != 1 {
		t.Errorf("expected field 'first_name' srcIdx = 1, got %d", proj.fields[1].srcIdx)
	}
	if proj.fields[2].srcIdx != 3 {
		t.Errorf("expected field 'amount' srcIdx = 3, got %d", proj.fields[2].srcIdx)
	}

	tuple, err := proj.Next(ctx)
	if err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	if tuple.Values[0] != int64(10) || tuple.Values[1] != "Alice" || tuple.Values[2] != 100.5 {
		t.Fatalf("unexpected tuple values: %v", tuple.Values)
	}
}

func TestWindowIterator_SlotPreCaching(t *testing.T) {
	ctx := context.Background()
	mock := newMockIterator([]string{"dept", "salary", "name"},
		[][]any{
			{"Engineering", int64(100), "Alice"},
			{"Sales", int64(80), "Bob"},
			{"Engineering", int64(120), "Charlie"},
		},
	)

	winDef := planner.WindowDef{
		Function:      "ROW_NUMBER",
		Alias:         "rn",
		PartitionKeys: []string{"dept"},
		OrderByKeys:   []planner.SortKeyDef{{Column: "salary", Direction: "DESC"}},
	}
	win := NewWindowIterator(mock, []planner.WindowDef{winDef})
	if err := win.Open(ctx); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer win.Close()

	// Verify all rows pass through cleanly with correct ranking
	row1, err := win.Next(ctx)
	if err != nil {
		t.Fatalf("Next 1 failed: %v", err)
	}
	row2, err := win.Next(ctx)
	if err != nil {
		t.Fatalf("Next 2 failed: %v", err)
	}
	row3, err := win.Next(ctx)
	if err != nil {
		t.Fatalf("Next 3 failed: %v", err)
	}

	if row1.Values[3] != int64(2) || row2.Values[3] != int64(1) || row3.Values[3] != int64(1) {
		t.Fatalf("unexpected window ranks: r1=%v, r2=%v, r3=%v", row1.Values, row2.Values, row3.Values)
	}
}
