package execution

import (
	"errors"
	"math"
	"testing"

	"lionsql/pkg/storage"
)

func TestSumAccumulator_OverflowAndFinalization(t *testing.T) {
	t.Run("EmptyReturnsNil", func(t *testing.T) {
		acc := sumAccumulator{}
		if got := acc.value(); got != nil {
			t.Fatalf("expected nil for empty accumulator, got %v", got)
		}
		if acc.err != nil {
			t.Fatalf("unexpected err: %v", acc.err)
		}
	})

	t.Run("IntermediateOverflow_ThenOffset_SucceedsInTSQL", func(t *testing.T) {
		acc := sumAccumulator{isPG: false, isInt32: false}
		acc.add(int64(math.MaxInt64))
		acc.add(int64(10))
		acc.add(int64(-15))
		got := acc.value()
		if acc.err != nil {
			t.Fatalf("expected scan-order-independent sum to succeed, got err: %v", acc.err)
		}
		iv, ok := got.(int64)
		if !ok || iv != math.MaxInt64-5 {
			t.Fatalf("expected %d, got %T(%v)", int64(math.MaxInt64-5), got, got)
		}
	})

	t.Run("FinalBigintOverflow_RaisesMsg8115_InTSQL", func(t *testing.T) {
		acc := sumAccumulator{isPG: false, isInt32: false}
		acc.add(int64(math.MaxInt64))
		acc.add(int64(1))
		_ = acc.value()
		if !errors.Is(acc.err, storage.ErrArithmeticOverflow) {
			t.Fatalf("expected ErrArithmeticOverflow (Msg 8115), got: %v", acc.err)
		}
	})

	t.Run("FinalInt32Overflow_RaisesMsg8115_InTSQL", func(t *testing.T) {
		acc := sumAccumulator{isPG: false, isInt32: true}
		acc.add(int32(math.MaxInt32))
		acc.add(int32(1))
		_ = acc.value()
		if !errors.Is(acc.err, storage.ErrArithmeticOverflow) {
			t.Fatalf("expected ErrArithmeticOverflow (Msg 8115) for int32, got: %v", acc.err)
		}
	})

	t.Run("NegativeIntermediateOverflow_ThenOffset_Succeeds", func(t *testing.T) {
		acc := sumAccumulator{isPG: false, isInt32: false}
		acc.add(int64(math.MinInt64))
		acc.add(int64(-10))
		acc.add(int64(12))
		got := acc.value()
		if acc.err != nil {
			t.Fatalf("unexpected err: %v", acc.err)
		}
		iv, ok := got.(int64)
		if !ok || iv != math.MinInt64+2 {
			t.Fatalf("expected %d, got %T(%v)", int64(math.MinInt64+2), got, got)
		}
	})

	t.Run("PostgresMode_PromotesToDecimalWithoutOverflow", func(t *testing.T) {
		acc := sumAccumulator{isPG: true, isInt32: false}
		acc.add(int64(math.MaxInt64))
		acc.add(int64(5))
		got := acc.value()
		if acc.err != nil {
			t.Fatalf("PG mode should promote to Decimal without error, got: %v", acc.err)
		}
		if _, ok := got.(storage.Decimal); !ok {
			t.Fatalf("expected storage.Decimal in PG mode, got %T(%v)", got, got)
		}
	})

	t.Run("MixedNumericTypes", func(t *testing.T) {
		acc := sumAccumulator{}
		acc.add(nil)
		acc.add(int8(1))
		acc.add(int16(2))
		acc.add(int32(3))
		acc.add(int(4))
		acc.add(uint8(5))
		acc.add(float32(1.5))
		acc.add(float64(2.5))
		got := acc.value()
		if acc.err != nil {
			t.Fatalf("unexpected err: %v", acc.err)
		}
		if fv, ok := got.(float64); !ok || fv != 19.0 {
			t.Fatalf("expected 19.0, got %T(%v)", got, got)
		}
	})

	t.Run("DecimalAndFloat", func(t *testing.T) {
		acc := sumAccumulator{}
		acc.add(storage.NewDecimalFromInt(10, 0))
		acc.add(float64(2.5))
		got := acc.value()
		if fv, ok := got.(float64); !ok || fv != 12.5 {
			t.Fatalf("expected 12.5, got %T(%v)", got, got)
		}
	})
}

func TestIsTruthyVal_Variants(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want bool
	}{
		{"nil", nil, false},
		{"error", errors.New("boom"), false},
		{"bool_true", true, true},
		{"bool_false", false, false},
		{"int64_nonzero", int64(42), true},
		{"int64_zero", int64(0), false},
		{"int_nonzero", 1, true},
		{"int_zero", 0, false},
		{"float64_nonzero", 0.5, true},
		{"float64_zero", 0.0, false},
		{"float32_nonzero", float32(1.0), true},
		{"float32_zero", float32(0.0), false},
		{"str_true", "true", true},
		{"str_false", "FALSE", false},
		{"str_zero", "0", false},
		{"str_empty", "", false},
		{"storage_null", storage.NullValue(storage.TypeBool), false},
		{"storage_bool_true", storage.BoolValue(true), true},
		{"storage_bool_false", storage.BoolValue(false), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isTruthyVal(tc.in); got != tc.want {
				t.Fatalf("isTruthyVal(%T(%v)) = %v, want %v", tc.in, tc.in, got, tc.want)
			}
		})
	}
}
