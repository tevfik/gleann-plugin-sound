package core

import "testing"

func TestFloatBufferKeepsOnlyShortAudio(t *testing.T) {
	var b FloatBuffer
	long := b.Convert(make([]int16, 5*FloatBufferKeep))
	if len(long) != 5*FloatBufferKeep || cap(b.buf) > FloatBufferKeep {
		t.Errorf("%d floats for a long file, %d kept", len(long), cap(b.buf))
	}
	clip := b.Convert([]int16{0, 16384, -32768})
	if len(clip) != 3 || clip[0] != 0 || clip[1] != 0.5 || clip[2] != -1 {
		t.Errorf("clip = %v", clip)
	}
	if again := b.Convert([]int16{8192, 0}); &again[0] != &clip[0] || again[0] != 0.25 || len(again) != 2 {
		t.Error("the memory of a short clip is not reused")
	}
}
