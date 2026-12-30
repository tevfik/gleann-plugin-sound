package audio

import "github.com/tevfik/gleann-plugin-sound/internal/core"

// helperVAD opens Silero VAD in the helper process; see RegisterHelperVAD.
var helperVAD func() (core.VADProvider, func(), bool)

// RegisterHelperVAD names the function that opens Silero VAD in the helper
// process (transcribe.cpp), which needs no ONNX Runtime. The package that runs
// the helper calls it from init; open reports false when its model or the
// helper is missing.
func RegisterHelperVAD(open func() (core.VADProvider, func(), bool)) { helperVAD = open }

// OpenVAD returns the best available voice activity detector: Silero in the
// helper process, else Silero on ONNX Runtime (builds with it), each when its
// model is present; the energy detector otherwise. Silero copes with quiet
// speakers and background noise, the energy detector does not. The returned
// func releases the detector.
func OpenVAD() (core.VADProvider, func()) {
	if helperVAD != nil {
		if v, done, ok := helperVAD(); ok {
			return v, done
		}
	}
	if v, done, ok := openSilero(); ok {
		return v, done
	}
	return DefaultVAD(), func() {}
}
