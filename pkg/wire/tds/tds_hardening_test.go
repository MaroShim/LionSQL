package tds

import (
	"bytes"
	"context"
	"encoding/binary"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/proc"
	"lionsql/pkg/proc/runtime"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestBatch5B_TDSHardening(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	srv := NewServer("127.0.0.1:0", cat, eng)
	defer srv.Close()

	// 1. SetDevMode <-> handleRPC -race
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			srv.SetDevMode(i%2 == 0)
		}
	}()
	go func() {
		defer wg.Done()
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()
		go func() {
			buf := make([]byte, 4096)
			for {
				if _, err := c2.Read(buf); err != nil {
					return
				}
			}
		}()
		sess := &ConnectionSession{PacketSize: 4096}
		// Empty/malformed RPC payload triggers parse error path in handleRPC
		pkt := &Packet{Type: PacketRPC, Payload: []byte{0x00, 0x00}}
		for i := 0; i < 20; i++ {
			srv.handleRPC(c1, pkt, sess, context.Background())
		}
	}()
	wg.Wait()

	// 2. WireColMeta invalidation across SchemaVersion change
	prog := &proc.Program{Name: "test_meta"}
	resInt := &runtime.ExecutionResult{
		Columns: []string{"v"},
		Values:  [][]any{{int64(42)}},
	}
	resStr := &runtime.ExecutionResult{
		Columns: []string{"v"},
		Values:  [][]any{{"hello"}},
	}

	pipe1a, pipe1b := net.Pipe()
	defer pipe1a.Close()
	defer pipe1b.Close()
	var read1 []byte
	done1 := make(chan struct{})
	go func() {
		buf := make([]byte, 4096)
		n, _ := pipe1b.Read(buf)
		read1 = append([]byte(nil), buf[:n]...)
		close(done1)
	}()
	sess1 := &ConnectionSession{PacketSize: 4096}
	srv.respondExecutionResult(pipe1a, resInt, sess1, nil, prog)
	<-done1

	// Bump schema via DDL
	if _, err := srv.coordinator.ExecuteSQL("CREATE TABLE tds_meta_t (id INT PRIMARY KEY)"); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := srv.coordinator.ExecuteSQL("DROP TABLE tds_meta_t"); err != nil {
		t.Fatalf("DROP TABLE: %v", err)
	}

	pipe2a, pipe2b := net.Pipe()
	defer pipe2a.Close()
	defer pipe2b.Close()
	var read2 []byte
	done2 := make(chan struct{})
	go func() {
		buf := make([]byte, 4096)
		n, _ := pipe2b.Read(buf)
		read2 = append([]byte(nil), buf[:n]...)
		close(done2)
	}()
	sess2 := &ConnectionSession{PacketSize: 4096}
	srv.respondExecutionResult(pipe2a, resStr, sess2, nil, prog)
	<-done2

	cached, ok := prog.WireColMeta.Load().(*tdsCachedMetadata)
	if !ok || cached == nil || len(cached.cols) != 1 || cached.cols[0].Type != TypeNVarChar {
		t.Fatalf("expected WireColMeta refreshed to TypeNVarChar after schema version change, got %+v (r1=%d r2=%d)", cached, len(read1), len(read2))
	}

	// 3. writeTdsTextColumn 70,000B & BuildError/BuildInfo 40,000 chars no uint16 wrap
	var colBuf bytes.Buffer
	longStr := strings.Repeat("A", 70000)
	writeTdsTextColumn(&colBuf, ColumnInfo{Type: TypeNVarChar, Size: 8000}, longStr, true)
	if colBuf.Len() < 2 {
		t.Fatalf("unexpected empty colBuf")
	}
	declaredLen := binary.LittleEndian.Uint16(colBuf.Bytes()[:2])
	if declaredLen != 65534 || colBuf.Len() != 2+65534 {
		t.Fatalf("expected clamped 65534 length without wrap, got declared=%d total=%d", declaredLen, colBuf.Len())
	}

	longMsg := strings.Repeat("E", 40000)
	errTok := BuildError(50000, 1, 16, longMsg, "LionSQL", "", 1)
	tokLen := binary.LittleEndian.Uint16(errTok[1:3])
	if int(tokLen) != len(errTok)-3 {
		t.Fatalf("BuildError length wrapped: declared=%d actualPayload=%d", tokLen, len(errTok)-3)
	}
	infoTok := BuildInfo(0, 1, 0, longMsg, "LionSQL", "", 1)
	infoLen := binary.LittleEndian.Uint16(infoTok[1:3])
	if int(infoLen) != len(infoTok)-3 {
		t.Fatalf("BuildInfo length wrapped: declared=%d actualPayload=%d", infoLen, len(infoTok)-3)
	}

	// 4. readRPCValue TypeTimeN(scale=7) & 128-bit TypeDecimalN
	// 12:34:56.1234567 -> ticks = (12*3600 + 34*60 + 56)*10^7 + 1234567 = 452961234567
	ticks := uint64(45296)*10000000 + 1234567
	var timeWire bytes.Buffer
	timeWire.WriteByte(7) // scale
	timeWire.WriteByte(5) // actualLen
	for i := 0; i < 5; i++ {
		timeWire.WriteByte(byte(ticks >> (8 * i)))
	}
	timeVal, err := readRPCValue(bytes.NewReader(timeWire.Bytes()), TypeTimeN)
	if err != nil || timeVal != "12:34:56.1234567" {
		t.Fatalf("TypeTimeN(scale=7) decode failed: val=%v err=%v", timeVal, err)
	}

	// 128-bit Decimal: 1234567890123456789012345678.90 (precision 30, scale 2, sign=1)
	bigUnscaled, _ := new(big.Int).SetString("123456789012345678901234567890", 10)
	be := bigUnscaled.Bytes()
	var decWire bytes.Buffer
	decWire.WriteByte(17) // maxLen
	decWire.WriteByte(30) // precision
	decWire.WriteByte(2)  // scale
	decWire.WriteByte(byte(1 + len(be)))
	decWire.WriteByte(1) // positive sign
	for i := len(be) - 1; i >= 0; i-- {
		decWire.WriteByte(be[i])
	}
	decVal, err := readRPCValue(bytes.NewReader(decWire.Bytes()), TypeDecimalN)
	if err != nil {
		t.Fatalf("TypeDecimalN 128-bit decode failed: %v", err)
	}
	d, ok := decVal.(storage.Decimal)
	if !ok || d.String() != "1234567890123456789012345678.90" {
		t.Fatalf("expected lossless 128-bit decimal 1234567890123456789012345678.90, got %T(%v)", decVal, decVal)
	}
}
