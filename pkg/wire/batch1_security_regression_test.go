package wire

import (
	"bytes"
	"encoding/binary"
	"net"
	"testing"
)

func TestBatch1_DecodeBinaryArray_OOMGuard(t *testing.T) {
	// Craft a minimal binary array header claiming 1 dimension of 50000 elements
	// with only 20 bytes in the buffer (far less than 50000 * 4 bytes).
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.BigEndian, int32(1))     // ndim
	_ = binary.Write(&buf, binary.BigEndian, int32(0))     // hasNull
	_ = binary.Write(&buf, binary.BigEndian, int32(23))    // elemType INT4
	_ = binary.Write(&buf, binary.BigEndian, int32(50000)) // dim1
	_ = binary.Write(&buf, binary.BigEndian, int32(1))     // lower bound

	got := decodeBinaryArray(buf.Bytes(), 1007)
	if got != "{}" {
		t.Fatalf("expected '{}' for truncated OOM-guard array payload, got %q", got)
	}
}

func TestBatch1_PGCopyReader_FatalFraming(t *testing.T) {
	t.Run("invalid_length", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		go func() {
			var hdr [5]byte
			hdr[0] = MsgCopyData
			binary.BigEndian.PutUint32(hdr[1:5], 2) // invalid < 4
			_, _ = c2.Write(hdr[:])
		}()

		r := &pgCopyReader{conn: c1}
		buf := make([]byte, 16)
		if _, err := r.Read(buf); err == nil {
			t.Fatalf("expected error on invalid COPY message length")
		}
		if !r.fatalFraming {
			t.Fatalf("expected fatalFraming=true on invalid COPY message length")
		}
	})

	t.Run("unexpected_message_type", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		go func() {
			var hdr [5]byte
			hdr[0] = 'X' // Terminate inside COPY
			binary.BigEndian.PutUint32(hdr[1:5], 4)
			_, _ = c2.Write(hdr[:])
		}()

		r := &pgCopyReader{conn: c1}
		buf := make([]byte, 16)
		if _, err := r.Read(buf); err == nil {
			t.Fatalf("expected error on unexpected COPY message type")
		}
		if !r.fatalFraming {
			t.Fatalf("expected fatalFraming=true on unexpected COPY message type")
		}
	})
}
