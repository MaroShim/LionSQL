package execution_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"lionsql/pkg/execution"
)

// errAfterRowsIterator yields all buffered tuples and then fails with a non-EOF error.
type errAfterRowsIterator struct {
	*mockIterator
	err error
}

func (e *errAfterRowsIterator) Next(ctx context.Context) (execution.Tuple, error) {
	t, err := e.mockIterator.Next(ctx)
	if err == nil {
		return t, nil
	}
	return execution.Tuple{}, e.err
}

// TestP1_BatchM2_SortOpenErrorRemovesSpillFiles verifies Defect 4-2 / Scope-089: when
// SortIterator.Open fails after spilling runs to disk, the temp run files must be removed
// even if the caller never reaches Close().
func TestP1_BatchM2_SortOpenErrorRemovesSpillFiles(t *testing.T) {
	tempDir := t.TempDir()
	var rows []map[string]any
	// DefaultChunkSize is 1024 rows: the first chunk is consumed (and spilled) before the
	// child error surfaces on the second PullChunk.
	for i := 0; i < 1100; i++ {
		rows = append(rows, map[string]any{
			"id":      int64(2000 - i),
			"payload": strings.Repeat("x", 64),
		})
	}
	boom := errors.New("child failure after spill")
	child := &errAfterRowsIterator{
		mockIterator: newMockIterator([]string{"id", "payload"}, rows...),
		err:          boom,
	}
	sorter := execution.NewSortIterator(child, "id ASC")
	sorter.SetWorkMem(8192)
	sorter.SetTempDir(tempDir)

	err := sorter.Open(context.Background())
	if err == nil {
		t.Fatalf("expected Open to fail with child error")
	}

	entries, rerr := os.ReadDir(tempDir)
	if rerr != nil {
		t.Fatalf("ReadDir failed: %v", rerr)
	}
	if len(entries) != 0 {
		t.Fatalf("expected spill files to be removed after failed Open, found %d leftover file(s)", len(entries))
	}
}

type abortTrackingIterator struct {
	*mockIterator
	aborted    bool
	closeCount int
	closeErr   error
}

func (a *abortTrackingIterator) EarlyAbort() {
	a.aborted = true
}

func (a *abortTrackingIterator) Close() error {
	a.closeCount++
	if a.closeErr != nil {
		return a.closeErr
	}
	return a.mockIterator.Close()
}

func TestSortIterator_EarlyAbortReleasesSpillFilesAndAbortsChild(t *testing.T) {
	tempDir := t.TempDir()
	var rows []map[string]any
	for i := 0; i < 2000; i++ {
		rows = append(rows, map[string]any{
			"id":      int64(2000 - i),
			"payload": strings.Repeat("x", 128),
		})
	}
	child := &abortTrackingIterator{
		mockIterator: newMockIterator([]string{"id", "payload"}, rows...),
	}
	sorter := execution.NewSortIterator(child, "id ASC")
	sorter.SetWorkMem(8192)
	sorter.SetTempDir(tempDir)

	if err := sorter.Open(context.Background()); err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	if sorter.SpillCount() == 0 {
		t.Fatalf("expected sorter to spill to disk, got 0 spills")
	}

	entriesBefore, err := os.ReadDir(tempDir)
	if err != nil || len(entriesBefore) == 0 {
		t.Fatalf("expected spill files before EarlyAbort, found %d", len(entriesBefore))
	}

	// Verify SortIterator implements EarlyAbortable
	abortable, ok := any(sorter).(execution.EarlyAbortable)
	if !ok {
		t.Fatalf("expected SortIterator to implement execution.EarlyAbortable")
	}

	abortable.EarlyAbort()

	// Child must be aborted
	if !child.aborted {
		t.Fatalf("expected child iterator to be early-aborted")
	}

	// Spill files must be removed immediately
	entriesAfter, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entriesAfter) != 0 {
		t.Fatalf("expected all spill files removed after EarlyAbort, found %d leftover files", len(entriesAfter))
	}
}

func TestSortIterator_CloseIdempotent(t *testing.T) {
	child := &abortTrackingIterator{
		mockIterator: newMockIterator([]string{"id"}, map[string]any{"id": int64(1)}),
	}
	sorter := execution.NewSortIterator(child, "id ASC")
	if err := sorter.Open(context.Background()); err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	// First Close
	if err := sorter.Close(); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}
	// Second Close must be idempotent and not call child.Close again
	if err := sorter.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}

	if child.closeCount != 1 {
		t.Fatalf("expected child.Close to be called exactly once, called %d times", child.closeCount)
	}
}

func TestHashJoinIterator_CloseErrorsJoined(t *testing.T) {
	errLeft := errors.New("err left close")
	errRight := errors.New("err right close")

	childLeft := &abortTrackingIterator{
		mockIterator: newMockIterator([]string{"id"}, map[string]any{"id": int64(1)}),
		closeErr:     errLeft,
	}
	childRight := &abortTrackingIterator{
		mockIterator: newMockIterator([]string{"id"}, map[string]any{"id": int64(1)}),
		closeErr:     errRight,
	}

	hj := execution.NewHashJoinIterator(childLeft, childRight, "INNER", "id", "id")
	if err := hj.Open(context.Background()); err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	err := hj.Close()
	if err == nil {
		t.Fatalf("expected Close to return error")
	}

	if !errors.Is(err, errLeft) || !errors.Is(err, errRight) {
		t.Fatalf("expected errors.Join to contain both errLeft and errRight, got: %v", err)
	}
}

func TestMergeJoinIterator_CloseErrorsJoined(t *testing.T) {
	errLeft := errors.New("merge left close error")
	errRight := errors.New("merge right close error")

	childLeft := &abortTrackingIterator{
		mockIterator: newMockIterator([]string{"id"}, map[string]any{"id": int64(1)}),
		closeErr:     errLeft,
	}
	childRight := &abortTrackingIterator{
		mockIterator: newMockIterator([]string{"id"}, map[string]any{"id": int64(1)}),
		closeErr:     errRight,
	}

	mj := execution.NewMergeJoinIterator(childLeft, childRight, "INNER", "id", "id")
	if err := mj.Open(context.Background()); err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	err := mj.Close()
	if err == nil {
		t.Fatalf("expected Close to return error")
	}

	if !errors.Is(err, errLeft) || !errors.Is(err, errRight) {
		t.Fatalf("expected errors.Join to contain both errLeft and errRight, got: %v", err)
	}
}
