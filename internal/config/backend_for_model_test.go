package config

import "testing"

func TestBackendForModel(t *testing.T) {
	cases := []struct {
		e    ModelEntry
		want string
	}{
		// Files of the engines that no longer exist: nothing loads them.
		{ModelEntry{Name: "small-q5_1", Path: "/m/ggml-small-q5_1.bin"}, ""},
		{ModelEntry{Name: "onnx-base", Path: "/m/whisper-base-onnx"}, ""},
		{ModelEntry{Name: "nemotron-3.5-asr-int4", Path: "/m/nemotron-3.5-asr-int4-onnx"}, ""},
		{ModelEntry{Name: "nemotron-3.5-asr-q8-gguf", Path: "/m/nemotron-3.5-asr-streaming-0.6b-Q8_0.gguf"}, "tc"},
		{ModelEntry{Name: "qwen3-asr-1.7b-q8-gguf", Path: "/m/Qwen3-ASR-1.7B-Q8_0.gguf"}, ""},
		{ModelEntry{Name: "mine", Path: "/m/Qwen3-ASR-1.7B-Q8_0.gguf"}, ""}, // a refine model by its file
		{ModelEntry{Name: "whisper-base-q8-gguf", Path: "/m/whisper-base-Q8_0.gguf"}, "tc"},
		{ModelEntry{Name: "mine", Path: "/m/any-other-model.gguf"}, "tc"},
	}
	for _, c := range cases {
		if got := BackendForModel(c.e); got != c.want {
			t.Errorf("BackendForModel(%s) = %q, want %q", c.e.Name, got, c.want)
		}
	}
}
