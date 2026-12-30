//go:build onnx

package buildinfo

// Flavor names the build; it selects the matching release asset. The onnx
// build links ONNX Runtime: speaker names and Silero VAD on ONNX Runtime.
const Flavor = "onnx"
