package fkengine

import (
	"errors"
	"testing"

	"lionsql/pkg/storage"
)

func TestForeignKeyEngine_CascadeDepthLimit(t *testing.T) {
	fke := New(nil)
	if err := fke.HandleParentDelete("p", nil, nil, maxFKCascadeDepth); !errors.Is(err, storage.ErrForeignKeyViolation) {
		t.Fatalf("expected ErrForeignKeyViolation at max depth on delete, got: %v", err)
	}
	if err := fke.HandleParentUpdate("p", nil, nil, nil, maxFKCascadeDepth); !errors.Is(err, storage.ErrForeignKeyViolation) {
		t.Fatalf("expected ErrForeignKeyViolation at max depth on update, got: %v", err)
	}
}
