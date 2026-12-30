//go:build !onnx

package buildinfo

// SpeakerNames reports whether ONNX Runtime is linked in: speaker names and
// the ONNX Silero VAD.
const SpeakerNames = false
