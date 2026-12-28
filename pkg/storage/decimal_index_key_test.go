package storage

import "testing"

func TestEncodeIndexKeyPart_DecimalExactOrder(t *testing.T) {
	ordered := []string{
		"-1000000000000000002",
		"-1000000000000000001",
		"-1.59",
		"-1.509",
		"-1.501",
		"-1.5",
		"-0.0001",
		"0",
		"0.0001",
		"1.5",
		"1.501",
		"1.51",
		"1000000000000000001",
		"1000000000000000002",
	}
	keys := make([]string, len(ordered))
	for i, s := range ordered {
		keys[i] = EncodeIndexKeyPart(DecimalValue(s))
	}
	for i := 0; i < len(keys)-1; i++ {
		if keys[i] >= keys[i+1] {
			t.Fatalf("expected key(%s)=%q < key(%s)=%q", ordered[i], keys[i], ordered[i+1], keys[i+1])
		}
	}

	// Trailing zeros must normalize to identical key.
	if EncodeIndexKeyPart(DecimalValue("1.5")) != EncodeIndexKeyPart(DecimalValue("1.500")) {
		t.Fatalf("expected equal keys for 1.5 and 1.500")
	}
	if EncodeIndexKeyPart(DecimalValue("-1.5")) != EncodeIndexKeyPart(DecimalValue("-1.500")) {
		t.Fatalf("expected equal keys for -1.5 and -1.500")
	}
}
