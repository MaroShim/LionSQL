package tds

import "testing"

func FuzzDecodeTDSStringForCol(f *testing.F) {
	f.Add("NVARCHAR(50)", []byte{0x41, 0x00, 0x42, 0x00})
	f.Add("NVARCHAR(MAX)", []byte{0x41}) // odd byte length
	f.Add("NCHAR(10)", []byte{})
	f.Add("NTEXT", []byte{0xFF, 0xFE, 0x00})
	f.Add("VARCHAR(50)", []byte("hello"))
	f.Add("VARCHAR", []byte{0x00, 0x00})
	f.Add("NVARCHAR2(20)", []byte{0x61, 0x00})
	f.Add("", []byte{})

	f.Fuzz(func(t *testing.T, rawType string, b []byte) {
		if len(rawType) > 128 || len(b) > 4096 {
			return
		}
		_ = decodeTDSStringForCol(rawType, b)
	})
}
