package storage

import "testing"

func TestPutTupleBuffer_DropsOversizedBuffers(t *testing.T) {
	// Put a 1MB oversized buffer into PutTupleBuffer; it must NOT be retained in tupleBufferPool.
	big := make([]byte, 0, 1024*1024)
	PutTupleBuffer(&big)

	// Drain pool a few times and verify no 1MB buffer is handed back.
	for i := 0; i < 8; i++ {
		got := GetTupleBuffer()
		if cap(*got) > maxPooledTupleBufferCap {
			t.Fatalf("tupleBufferPool retained oversized buffer: cap=%d > max=%d", cap(*got), maxPooledTupleBufferCap)
		}
		PutTupleBuffer(got)
	}
}
