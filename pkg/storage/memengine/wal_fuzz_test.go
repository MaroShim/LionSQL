package memengine

import (
	"os"
	"path/filepath"
	"testing"
)

func FuzzReplayWAL(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("LWAL"))
	f.Add([]byte{0xFF, 0xFF, 0xFF, 0xFF, 0x00, 0x00, 0x00, 0x00})
	f.Add([]byte{0x01, 0x00, 0x00, 0x00, 0x10, 0x00, 0x00, 0x00, 0xDE, 0xAD, 0xBE, 0xEF})

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 4096 {
			return
		}
		walPath := filepath.Join(t.TempDir(), "fuzz.wal")
		if err := os.WriteFile(walPath, data, 0644); err != nil {
			t.Fatalf("write temp wal: %v", err)
		}
		_, _ = ReplayWAL(walPath, func(rec WALRecord) error {
			return nil
		})
	})
}
