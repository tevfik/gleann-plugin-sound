//go:build !onnx

package buildinfo

// Flavor names the build; it selects the matching release asset. The plain
// build has no ONNX Runtime: it transcribes (the helper, a server) but cannot
// name speakers. Its asset is the one without a flavour in its name.
const Flavor = "plain"
