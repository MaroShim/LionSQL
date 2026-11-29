package proc_test

import (
	"errors"
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestValidateRecordChecks_NegativeEvaluationError(t *testing.T) {
	schema := &storage.TableSchema{
		Name: "test_check",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt},
			{Name: "divisor", Type: storage.TypeInt, CheckExpr: "100 / divisor > 0"},
		},
	}

	// Case 1: divisor = 10 -> Passes
	recValid := storage.Record{
		"id":      storage.IntValue(1),
		"divisor": storage.IntValue(10),
	}
	if err := proc.ValidateRecordChecks(schema, recValid); err != nil {
		t.Fatalf("expected valid check to pass, got: %v", err)
	}

	// Case 2: divisor = NULL -> Passes (SQL standard: UNKNOWN passes CHECK constraint)
	recNull := storage.Record{
		"id":      storage.IntValue(2),
		"divisor": storage.NullValue(storage.TypeInt),
	}
	if err := proc.ValidateRecordChecks(schema, recNull); err != nil {
		t.Fatalf("expected NULL check to pass, got: %v", err)
	}

	// Case 3: divisor = -10 -> Fails constraint violation (100 / -10 = -10 <= 0)
	recViolates := storage.Record{
		"id":      storage.IntValue(3),
		"divisor": storage.IntValue(-10),
	}
	if err := proc.ValidateRecordChecks(schema, recViolates); err == nil {
		t.Fatalf("expected constraint violation for divisor = -10, got nil")
	}

	// Case 4: divisor = 0 -> Division by zero runtime evaluation error MUST fail!
	recDivZero := storage.Record{
		"id":      storage.IntValue(4),
		"divisor": storage.IntValue(0),
	}
	err := proc.ValidateRecordChecks(schema, recDivZero)
	if err == nil {
		t.Fatalf("expected division by zero in CHECK constraint to return error, but got nil!")
	}
	if !errors.Is(err, storage.ErrCheckViolation) {
		t.Fatalf("expected error to wrap ErrCheckViolation, got: %v", err)
	}
}
