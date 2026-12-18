package storage

import (
	"bytes"
	"testing"

	"github.com/vmihailenco/msgpack/v5"
)

func TestBatch2_TypeTime_DecodeTupleAndMsgpack_PreservesIValAndEqual(t *testing.T) {
	t1 := TimeValueFromString("12:34:56")
	t2 := TimeValueFromString("01:02:03")

	// 1. V2 Tuple codec roundtrip
	schema := &TableSchema{
		Name: "time_test",
		Columns: []Column{
			{Name: "t1", Type: TypeTime},
			{Name: "t2", Type: TypeTime},
		},
	}
	buf, err := EncodeRowToBuffer(schema, Row{Values: []Value{t1, t2}}, nil)
	if err != nil {
		t.Fatalf("EncodeRowToBuffer failed: %v", err)
	}
	row, err := DecodeTupleToRow(schema, buf)
	if err != nil {
		t.Fatalf("DecodeTupleToRow failed: %v", err)
	}
	dec1, dec2 := row.Values[0], row.Values[1]

	if dec1.IVal == 0 || dec2.IVal == 0 {
		t.Fatalf("expected non-zero IVal after tuple decode, got %d and %d", dec1.IVal, dec2.IVal)
	}
	if dec1.Equal(dec2) {
		t.Fatalf("expected distinct TypeTime values not to compare Equal after tuple decode")
	}
	if dec1.Compare(dec2) <= 0 {
		t.Fatalf("expected 12:34:56 > 01:02:03 after tuple decode, got Compare=%d", dec1.Compare(dec2))
	}

	// 2. Msgpack codec roundtrip
	var mpBuf bytes.Buffer
	enc := msgpack.NewEncoder(&mpBuf)
	if err := t1.EncodeMsgpack(enc); err != nil {
		t.Fatalf("EncodeMsgpack(t1) failed: %v", err)
	}
	if err := t2.EncodeMsgpack(enc); err != nil {
		t.Fatalf("EncodeMsgpack(t2) failed: %v", err)
	}

	dec := msgpack.NewDecoder(&mpBuf)
	var mp1, mp2 Value
	if err := mp1.DecodeMsgpack(dec); err != nil {
		t.Fatalf("DecodeMsgpack(t1) failed: %v", err)
	}
	if err := mp2.DecodeMsgpack(dec); err != nil {
		t.Fatalf("DecodeMsgpack(t2) failed: %v", err)
	}
	if mp1.IVal == 0 || mp2.IVal == 0 {
		t.Fatalf("expected non-zero IVal after msgpack decode, got %d and %d", mp1.IVal, mp2.IVal)
	}
	if mp1.Equal(mp2) {
		t.Fatalf("expected distinct TypeTime values not to compare Equal after msgpack decode")
	}
}

func TestBatch2_TxReadCache_PutOverwritesStalePairedFieldAndNormalizesTable(t *testing.T) {
	c := AcquireTxReadCache()
	defer ReleaseTxReadCache(c)

	oldRow := Row{Values: []Value{IntValue(1), StringValue("old")}}
	c.PutRow("Users", "1", oldRow, 1)

	newRec := Record{"id": IntValue(1), "name": StringValue("new")}
	c.Put("users", "1", CachedRowEntry{Record: newRec})

	entry, ok := c.Get("USERS", "1")
	if !ok {
		t.Fatalf("expected case-insensitive TxReadCache hit")
	}
	if entry.Row.Values != nil {
		t.Fatalf("expected Put to clear stale entry.Row, got %v", entry.Row.Values)
	}
	if entry.Record == nil || entry.Record["name"].SVal != "new" {
		t.Fatalf("expected updated Record in cache, got %v", entry.Record)
	}
}
