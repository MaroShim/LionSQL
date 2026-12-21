package proc

import (
	"reflect"
	"testing"
)

func TestProgram_ResolveVarSlot_And_PositionalParamSlots(t *testing.T) {
	prog := &Program{
		SlotCount: 4,
		VarSlots: map[string]int32{
			"p1":    0,
			"p2":    1,
			"w_id":  2,
			"d_id":  3,
			"stale": 99, // out of bounds relative to SlotCount=4
		},
		Params: []ParamDef{
			{Name: "@w_id"},
			{Name: "@d_id"},
		},
	}

	if got := prog.ResolveVarSlot("p1"); got != 0 {
		t.Fatalf("ResolveVarSlot(p1) = %d, want 0", got)
	}
	if got := prog.ResolveVarSlot(" @W_ID "); got != 2 {
		t.Fatalf("ResolveVarSlot(' @W_ID ') = %d, want 2", got)
	}
	if got := prog.ResolveVarSlot("stale"); got != -1 {
		t.Fatalf("ResolveVarSlot(stale out-of-bounds) = %d, want -1", got)
	}
	if got := prog.ResolveVarSlot("missing"); got != -1 {
		t.Fatalf("ResolveVarSlot(missing) = %d, want -1", got)
	}

	// Infer from procParamNames
	gotNamed := prog.ResolvePositionalParamSlots(2, []string{"@w_id", "@missing"})
	wantNamed := []int32{2, 1} // @missing falls back to p2 -> slot 1
	if !reflect.DeepEqual(gotNamed, wantNamed) {
		t.Fatalf("ResolvePositionalParamSlots(named) = %v, want %v", gotNamed, wantNamed)
	}

	// Infer contiguous p1..pN when procParamNames is nil on ad-hoc query
	adhoc := &Program{
		SlotCount: 3,
		VarSlots: map[string]int32{
			"p1": 0,
			"p2": 2,
		},
	}
	gotAdhoc := adhoc.ResolvePositionalParamSlots(0, nil)
	wantAdhoc := []int32{0, 2}
	if !reflect.DeepEqual(gotAdhoc, wantAdhoc) {
		t.Fatalf("ResolvePositionalParamSlots(adhoc) = %v, want %v", gotAdhoc, wantAdhoc)
	}
}
