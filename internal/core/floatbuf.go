package core

// FloatBufferKeep is the longest audio, in samples (30 s), a FloatBuffer keeps
// its memory for.
const FloatBufferKeep = 30 * SampleRate

// FloatBuffer converts PCM to the float samples in [-1, 1] that Whisper takes,
// reusing its memory for the short clips and windows that follow each other in
// live use. Longer audio gets memory of its own that is freed with it: two
// hours are 460 MB, which would otherwise stay for the life of the process.
// The zero value is ready; it is not safe for concurrent use.
type FloatBuffer struct{ buf []float32 }

// Convert returns pcm as floats. The result is valid until the next call.
func (b *FloatBuffer) Convert(pcm []int16) []float32 {
	var out []float32
	switch n := len(pcm); {
	case n > FloatBufferKeep:
		out = make([]float32, n)
	case cap(b.buf) < n:
		b.buf = make([]float32, n)
		out = b.buf
	default:
		out = b.buf[:n]
	}
	for i, s := range pcm {
		out[i] = float32(s) / 32768.0
	}
	return out
}
