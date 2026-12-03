package storage

import "testing"

func TestBoolUtil(t *testing.T) {
	if !IsStrictBoolAny(true) || !IsStrictBoolAny(BoolValue(false)) {
		t.Fatalf("expected native bool and TypeBool Value to be strict bools")
	}
	if IsStrictBoolAny("t") || IsStrictBoolAny(NullValue(TypeBool)) {
		t.Fatalf("expected string and NULL not to be strict bools")
	}

	cases := []struct {
		in   any
		want bool
		ok   bool
	}{
		{true, true, true},
		{false, false, true},
		{BoolValue(true), true, true},
		{StringValue("t"), true, true},
		{StringValue("F"), false, true},
		{IntValue(1), true, true},
		{IntValue(0), false, true},
		{"true", true, true},
		{"0", false, true},
		{"invalid", false, false},
		{NullValue(TypeBool), false, false},
	}
	for _, tc := range cases {
		got, ok := ToBoolAny(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ToBoolAny(%#v) = (%v, %v), want (%v, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}
