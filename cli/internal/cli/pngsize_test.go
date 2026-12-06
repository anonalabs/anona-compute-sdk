package cli

import (
	"encoding/binary"
	"testing"
)

func TestPNGSize(t *testing.T) {
	b := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	b = binary.BigEndian.AppendUint32(b, 1280)
	b = binary.BigEndian.AppendUint32(b, 720)
	if w, h, ok := pngSize(b); !ok || w != 1280 || h != 720 {
		t.Fatalf("pngSize = %d %d %v", w, h, ok)
	}
	for _, bad := range [][]byte{nil, []byte("GIF89a"), []byte("\x89PNG\r\n\x1a\nxxxxxxxxxxxxxxxx")} {
		if _, _, ok := pngSize(bad); ok {
			t.Errorf("pngSize accepted %q", bad)
		}
	}
}
