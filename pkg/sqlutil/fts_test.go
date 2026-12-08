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
