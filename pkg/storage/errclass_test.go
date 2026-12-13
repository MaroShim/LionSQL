package storage

import (
	"errors"
	"fmt"
	"testing"
)

func TestClassErrorf_PreservesMessageAndClass(t *testing.T) {
	err := ClassErrorf(ErrArithmeticOverflow, "arithmetic overflow converting %d to data type tinyint", 300)
	if got, want := err.Error(), "arithmetic overflow converting 300 to data type tinyint"; got != want {
		t.Fatalf("message changed: got %q want %q", got, want)
	}
	if !errors.Is(err, ErrArithmeticOverflow) {
		t.Fatalf("expected errors.Is(err, ErrArithmeticOverflow)")
	}
	if !IsArithmeticError(err) {
		t.Fatalf("expected IsArithmeticError")
	}
	if errors.Is(err, ErrObjectAlreadyExists) {
		t.Fatalf("unexpected class match")
	}
}

func TestClassErrorf_KeepsWrappedCause(t *testing.T) {
	cause := errors.New("root cause")
	err := ClassErrorf(ErrDivisionByZero, "division by zero: divide by zero error encountered (%w)", cause)
	if !errors.Is(err, cause) || !errors.Is(err, ErrDivisionByZero) {
		t.Fatalf("expected both cause and class to match")
	}
}

func TestClassSentinel_SurvivesWrapping(t *testing.T) {
	sentinel := NewClassSentinel(ErrObjectAlreadyExists, "view already exists")
	wrapped := fmt.Errorf("create view v1: %w", sentinel)
	if !errors.Is(wrapped, sentinel) {
		t.Fatalf("pointer identity lost")
	}
	if !errors.Is(wrapped, ErrObjectAlreadyExists) {
		t.Fatalf("class lost through wrapping")
	}
}

func TestStorageSentinels_Classified(t *testing.T) {
	for _, e := range []error{ErrTableExists, ErrIndexExists, ErrKeyExists} {
		if !errors.Is(e, ErrObjectAlreadyExists) {
			t.Errorf("%v must be classified as ErrObjectAlreadyExists", e)
		}
	}
	if !IsArithmeticError(fmt.Errorf("wrap: %w", ErrDivisionByZero)) {
		t.Errorf("ErrDivisionByZero must be an arithmetic error")
	}
}
