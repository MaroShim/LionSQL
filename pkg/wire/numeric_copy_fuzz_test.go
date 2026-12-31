package wire

import "testing"

func FuzzPGWireNumericAndCopyLine(f *testing.F) {
	f.Add([]byte{}, "COPY t FROM STDIN")
	f.Add([]byte{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}, "COPY t (a, b) FROM STDIN WITH (FORMAT csv, DELIMITER ',')")
	f.Add([]byte{0xFF, 0xFF, 0x00, 0x00, 0x40, 0x00, 0x00, 0x00}, `a\tb\t"c"`)
	f.Add([]byte{0x00, 0x02, 0x00, 0x01, 0x00, 0x00, 0x00, 0x02, 0x00, 0x01, 0x00, 0x02}, "1,2,3")
	f.Add([]byte{0x00, 0x01, 0x00, 0x00, 0xC0, 0x00, 0x00, 0x00, 0x00, 0x01}, "unterminated\"quote")

	f.Fuzz(func(t *testing.T, data []byte, line string) {
		if len(data) > 2048 || len(line) > 2048 {
			return
		}
		_, _ = decodePgBinaryNumeric(data)
		_, _ = ParseCopyStmt(line)
		_ = splitCopyTextLine(line, '\t')
		_ = splitCopyTextLine(line, ',')
	})
}
