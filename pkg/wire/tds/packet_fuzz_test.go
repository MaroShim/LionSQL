package tds

import (
	"bytes"
	"testing"
)

func FuzzTDSPacketAndToken(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0x12, 0x01, 0x00, 0x08, 0x00, 0x00, 0x01, 0x00})
	f.Add([]byte{0x01, 0x01, 0xFF, 0xFF, 0x00, 0x00, 0x00, 0x00})
	f.Add([]byte{0x00, 0x00, 0x06, 0x00, 0x01, 0xFF, 0x01, 0x02, 0x03})
	f.Add([]byte("INSERT BULK [dbo].[t] ([a] INT, [b] NVARCHAR(50)) WITH (CHECK_CONSTRAINTS)"))
	f.Add([]byte{0x01, 0x00, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x0E, 0x0F})

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 4096 {
			return
		}
		_, _ = ReadPacket(bytes.NewReader(data))
		_ = ParsePrelogin(data)
		_, _ = ReadBVarChar(bytes.NewReader(data))
		_, _ = ReadUsVarChar(bytes.NewReader(data))
		_ = decodeGUID(data)
		_, _ = decodeHexBinaryString(string(data))
		_, _, _ = parseInsertBulkStmt(string(data))
		_ = skipColMetaDataToken(bytes.NewReader(data))
	})
}
