package sqlutil

import "testing"

func TestFTS_CoreOperations(t *testing.T) {
	titleVec := SetWeight(ToTSVector("Outline Search"), "A")
	bodyVec := SetWeight(ToTSVector("this is a test document for searching"), "D")
	combined := ConcatTSVector(titleVec, bodyVec)

	if !IsTSVectorString(combined) {
		t.Fatalf("expected valid tsvector string, got %q", combined)
	}
	if !TSMatch(combined, ToTSQuery("test:*")) {
		t.Fatalf("expected prefix match for 'test:*' in %q", combined)
	}
	if !TSMatch(combined, ToTSQuery("out:* & doc:*")) {
		t.Fatalf("expected AND prefix match for 'out:* & doc:*' in %q", combined)
	}
	if TSMatch(combined, ToTSQuery("missing:*")) {
		t.Fatalf("did not expect match for 'missing:*' in %q", combined)
	}
	if TSMatch(combined, ToTSQuery("test:* & !search:*")) {
		t.Fatalf("did not expect match for negated term in %q", combined)
	}

	rankTitle := TSRank(combined, ToTSQuery("outline"))
	rankBody := TSRank(combined, ToTSQuery("document"))
	if rankTitle <= rankBody {
		t.Fatalf("expected weight A title rank (%v) > weight D body rank (%v)", rankTitle, rankBody)
	}

	if got := PlainToTSQuery("hello world"); got != "'hello' & 'world'" {
		t.Fatalf("unexpected PlainToTSQuery: %q", got)
	}
	if got := ArrayToString("{alpha,beta}", " , "); got != "alpha , beta" {
		t.Fatalf("unexpected ArrayToString: %q", got)
	}
	if n := TSQueryNumNode(ToTSQuery("'hel':* & 'wor':*")); n != 3 {
		t.Fatalf("expected numnode 3, got %d", n)
	}
}

func TestFTS_StreamingEdgeCasesAndZeroAlloc(t *testing.T) {
	tsv := "'don''t':1A 'stop':2B 'believin':3C 'world':4"
	if !TSMatch(tsv, "'don''t' & ('stop' | 'missing') & !'absent'") {
		t.Fatalf("expected escaped quote and boolean expression to match")
	}
	if TSMatch(tsv, "'don''t' & !'stop'") {
		t.Fatalf("expected negated existing term to fail")
	}
	if TSMatch("invalid tsvector", "'stop'") {
		t.Fatalf("expected malformed tsvector to fail closed")
	}
	if TSMatch("'abc':notanumber", "'abc'") {
		t.Fatalf("expected malformed position spec to fail closed")
	}
	if rank := TSRank(tsv, "'don''t' & 'stop'"); rank != 1.4 {
		t.Fatalf("expected rank 1.4 (1.0 + 0.4), got %v", rank)
	}

	// Verify >16 query terms fallback path works identically.
	var qParts []string
	for i := 0; i < 20; i++ {
		qParts = append(qParts, "'missing'")
	}
	longQ := "(" + qParts[0]
	for _, p := range qParts[1:] {
		longQ += " | " + p
	}
	longQ += ") | 'world'"
	if !TSMatch(tsv, longQ) {
		t.Fatalf("expected >16 term query fallback to match")
	}

	// Warm cache and verify zero heap allocations on TSMatch/TSRank.
	warmTSV := ToTSVector("LionSQL high concurrency embedded database engine full text search")
	warmTSQ := "'lionsql' & 'database' & 'search'"
	_ = TSMatch(warmTSV, warmTSQ)
	allocs := testing.AllocsPerRun(100, func() {
		if !TSMatch(warmTSV, warmTSQ) {
			t.Fatal("expected match")
		}
		if TSRank(warmTSV, warmTSQ) <= 0 {
			t.Fatal("expected positive rank")
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 heap allocations on warm TSMatch+TSRank, got %v", allocs)
	}
}
