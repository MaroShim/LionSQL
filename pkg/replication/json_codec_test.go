package replication

import (
	"bytes"
	"encoding/json"
	"testing"

	"lionsql/pkg/storage/memengine"
)

func sampleWALRecordForBench() memengine.WALRecord {
	return memengine.WALRecord{
		LSN:       1024,
		TxID:      512,
		Timestamp: 1700000000,
		Ops: []memengine.WALOp{
			{
				Type:    memengine.OpInsert,
				Table:   "accounts",
				Key:     "10001",
				BaseVer: 1,
				Data:    []byte("v2_binary_tuple_payload_0123456789abcdef"),
			},
			{
				Type:    memengine.OpUpdate,
				Table:   "branches",
				Key:     "10",
				BaseVer: 42,
				Data:    []byte("v2_binary_tuple_branch_balance_update"),
			},
		},
	}
}

func TestWALRecordJSONCodec_StdlibParity(t *testing.T) {
	in := sampleWALRecordForBench()

	// 1. Sonic Marshal -> Stdlib Unmarshal
	sonicBytes, err := marshalWALRecordJSON(in)
	if err != nil {
		t.Fatalf("marshalWALRecordJSON failed: %v", err)
	}
	var fromStd memengine.WALRecord
	if err := json.Unmarshal(sonicBytes, &fromStd); err != nil {
		t.Fatalf("stdlib json.Unmarshal on sonic output failed: %v", err)
	}
	if fromStd.LSN != in.LSN || fromStd.TxID != in.TxID || len(fromStd.Ops) != len(in.Ops) || !bytes.Equal(fromStd.Ops[0].Data, in.Ops[0].Data) {
		t.Fatalf("sonic->stdlib parity mismatch: got %+v", fromStd)
	}

	// 2. Stdlib Marshal -> Sonic Unmarshal
	stdBytes, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("stdlib json.Marshal failed: %v", err)
	}
	var fromSonic memengine.WALRecord
	if err := unmarshalWALRecordJSON(stdBytes, &fromSonic); err != nil {
		t.Fatalf("unmarshalWALRecordJSON on stdlib output failed: %v", err)
	}
	if fromSonic.LSN != in.LSN || fromSonic.TxID != in.TxID || len(fromSonic.Ops) != len(in.Ops) || !bytes.Equal(fromSonic.Ops[1].Data, in.Ops[1].Data) {
		t.Fatalf("stdlib->sonic parity mismatch: got %+v", fromSonic)
	}
}

func BenchmarkWALRecordJSON_StdMarshal(b *testing.B) {
	rec := sampleWALRecordForBench()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := json.Marshal(rec); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWALRecordJSON_SonicMarshal(b *testing.B) {
	rec := sampleWALRecordForBench()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := marshalWALRecordJSON(rec); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWALRecordJSON_StdUnmarshal(b *testing.B) {
	raw, _ := json.Marshal(sampleWALRecordForBench())
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		var rec memengine.WALRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWALRecordJSON_SonicUnmarshal(b *testing.B) {
	raw, _ := marshalWALRecordJSON(sampleWALRecordForBench())
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		var rec memengine.WALRecord
		if err := unmarshalWALRecordJSON(raw, &rec); err != nil {
			b.Fatal(err)
		}
	}
}
