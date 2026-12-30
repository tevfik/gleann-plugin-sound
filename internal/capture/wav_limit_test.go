//go:build desktop

package capture

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// The sizes in a WAV header end at 4 GiB (37 hours of 16 kHz audio). Beyond
// that they stay at the maximum, which players read as "up to the end of the
// file"; wrapping around would hide all but the last minutes.
func TestWAVSizesDoNotWrapAround(t *testing.T) {
	path := filepath.Join(t.TempDir(), "long.wav")
	w, err := NewIncrementalWAVWriter(path, WhisperSampleRate, 1)
	if err != nil {
		t.Fatal(err)
	}
	w.dataBytes = 1<<32 - 100 // as if 37 hours had been written
	if err := w.WritePCM(make([]int16, 480)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if riff, data := binary.LittleEndian.Uint32(b[4:]), binary.LittleEndian.Uint32(b[40:]); riff != 0xFFFFFFFF || data != 0xFFFFFFFF {
		t.Errorf("sizes %#x and %#x, want the maximum", riff, data)
	}
}
