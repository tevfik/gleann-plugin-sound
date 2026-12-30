package config

// Pinned upstream revisions and sha256 of every catalog download. Values come
// from the Hugging Face tree API (lfs.oid is the sha256 of a file); small
// non-LFS files were hashed after download. Updating a pin is described in
// AGENTS.md ("Model pins and upstream updates").

const (
	nemotronGGUFRev = "53ce288f69326b415aeef030cfcb02a08a8096dd" // handy-computer/nemotron-3.5-asr-streaming-0.6b-gguf
	qwen3ASRRev     = "0e0a596e3959c3f3f2ab7d443a5b6f0f4a4bba6f" // handy-computer/Qwen3-ASR-1.7B-gguf
	// sileroTag is the silero-vad release whose silero_vad.onnx is pinned.
	sileroTag       = "v6.3"
	sileroVADSHA256 = "f6f4407b41e05e277e7f5cfd9b9ae957b1dfe763c6076a934734c0b448e09b31"
	// sileroGGUFRev is handy-computer/silero-vad-v6.2-gguf, the model the helper runs.
	sileroGGUFRev      = "a9b2d61c20ae4ddf3644edb34969e8185a485448"
	sileroGGUFSHA256   = "0d871a800c420fdd5d1b17a3aea4296d1c39608f0ff4a9295eb76457eb1c88e6"
	nemotronGGUFSHA256 = "b94545b313b3223fda7b2857a52681da813935c2127643d1e9ff0c23d988089c"
	qwen3ASRQ8SHA256   = "9a0d81792dfea2d5f278b8a63deb3ea6e02139ce42c2301f32ea19c4f77526b7"
)

// whisperGGUF pins the Whisper models transcribe.cpp runs (the tc backend):
// repository handy-computer/<name>-gguf at rev, file <name>-Q8_0.gguf.
var whisperGGUF = []struct{ name, size, rev, sha256 string }{
	{"whisper-tiny", "46 MB", "1bd61cda36bbd22c88fc5a33842498a6e1d30f45", "325b9c7997cd1eff81ef709d55766565e71be696130cc3a3d444713798706834"},
	{"whisper-base", "85 MB", "42fcd2077de47c36d779309e0e91b76ec620f56d", "81c069428bc8a24551a8169cf31cf09bcfd9d4cf50389ae281323c9aa9648c81"},
	{"whisper-small", "270 MB", "4afdc7942ecf1997f359deae48a63506b062eac4", "9b9c8811bbcc82a7766f0fb0925614bdacb0923b2cc630daeac17108b655b860"},
	{"whisper-medium", "832 MB", "60cfb00405a9a5bb85ee347ef93b68df7a311dc5", "09e6a65e7de377aa5b10bae24608bc6f8ca2ed04b3993ef10d4a02bcd9a82adf"},
	{"whisper-large-v3-turbo", "886 MB", "18ada752005f5fddef499256f9a458d0b37a203a", "257aa7ec9121c22c167d5e2c49e3e76b4ba0e6e27ebc13074eba0a80f8190220"},
}
