package config

// Pinned upstream revisions and sha256 of every catalog download. Values come
// from the Hugging Face tree API (lfs.oid is the sha256 of a file); small
// non-LFS files were hashed after download. Updating a pin is described in
// AGENTS.md ("Model pins and upstream updates").

const (
	nemotronGGUFRev = "53ce288f69326b415aeef030cfcb02a08a8096dd" // handy-computer/nemotron-3.5-asr-streaming-0.6b-gguf
	qwen3ASRRev     = "0e0a596e3959c3f3f2ab7d443a5b6f0f4a4bba6f" // handy-computer/Qwen3-ASR-1.7B-gguf
	// tinyASRRev is the commit of TelegramMessenger/TinyASR the language packs
	// come from. The library that reads them is pinned in
	// native/asr-helper/tinyasr.version; move the two together (a library
	// refuses packs of another format version).
	tinyASRRev = "0b8ad96c026b90e3d47e20fa2b3d7b0c87a68239"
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

// tinyASRPacks pins the TinyASR language packs at tinyASRRev: the file is
// models/<langs>.tzf.gz, mb its size in MB. All of them are listed.
var tinyASRPacks = []struct {
	langs  string
	mb     int
	sha256 string
}{
	{"am", 37, "51a75b6df8bdc1b1d220015c5a9849499dfe63b8e1c59b7e9d4fa5777f6bb827"},
	{"ar", 31, "ab77dcb6a17fd2b4b0d0ecf1534f6b1147ab28dbabcd6e5a4c4340bdd5eeb4e3"},
	{"be", 37, "550c75a2e67f7d9a8f9a294a30d174ea3d4e6823035ce7905581f034c406f744"},
	{"bg-sr-hr-bs-sl-mk", 37, "5a0818f88129b4ca15a6e5684901329a056661d9b8b8025d69ac8bb242d9d189"},
	{"bn", 36, "acf676cdf33b97072f83224a5af7af105f1a4d86d7e448b6a4afc5d387cba791"},
	{"el", 36, "d3f8672c1908d2bcc34c92ee33b32ea89deea0c0e94559b923d5b4a7f3cc2361"},
	{"en-es-it-pt", 32, "7f2dcfcf16abd076769291aff538afa48ae08697c1ec69b90c7b9896f28b2e20"},
	{"en-fa", 30, "026ec5da9f9eede7619f2c18e1fe2766a389dd6368f998572d2edc7cb9e36411"},
	{"en-km", 30, "3c967ecf85208ef859f8610084df306b844f01a82f072aeda1413f960774d590"},
	{"en-ru-uk", 33, "5215d4e6c90b9c119f1267862d83833ba5b6ea9c28c5df4ebefe4265e26f2f53"},
	{"fa", 36, "88dce8f9af55e337f325834222808017fe5764a35e5a8ac52375b4779808e71f"},
	{"fr-de", 32, "bad824503ae2250abab9004e36e863746e540209e01200a2294314e185a6b226"},
	{"gu-bn-pa-si-or-as", 38, "5199fb8981ed019731d7baa1b078043607814b9c10ee76f0ef741a4583d9c83d"},
	{"he", 38, "dcda824d137c690816796803af6dfccaab82beb3a1d9387e446803b12aa2d365"},
	{"hi-mr-ur", 32, "e3e961db0dfb0fc7508b70015280a1e7aae97d5a458840ca08b7d475e59a94ed"},
	{"hu-fi-et", 38, "1a9748a89206e1dd0d34111d36e9c26e6ce81118da9258287601adcaaebca353"},
	{"id-ms", 31, "5f4dc3a9a59b4ffbac3dfcef3cbd487c1859cb3967f38c1400e7a85230ae7eac"},
	{"ja", 39, "a45ae9ceefd835f445129186d305162ee40a2c7603b2c8bd762e4a51cbb303d7"},
	{"ka-hy", 37, "28977ea8f4dae34968e1bc8f717dc8c34773fdbad97e5991c4fa369e22e5d73b"},
	{"kk-ky", 38, "9af0bc3bb49824d7c5e02a9f81118b19d5d8984af75479a8ab18e8e0ccc7bd12"},
	{"ko", 38, "90628502ceb88b0d06f7d47a0d01f2a2c5be7ff5df940050c8a58837396a24f0"},
	{"ku", 37, "142e1985f19571e75761fecd7d40d27d67f6c21090e4245cdebbb28205b08ae8"},
	{"lt-lv", 37, "908d833e27a77289c20ff114b9567e45836d33eb7b79af037df649906b7d6991"},
	{"mn", 37, "4ad0c074a4996f2e7de27a96504b5967fb53dc218b1c701c7c7b34d87f50f295"},
	{"my", 36, "d0deec7b8c745e5f66424c3b98e745d300b0c5f881372a040216dfcbdffda7ce"},
	{"nl-sv-no-da-is-af", 38, "f3953e13b986071c11fc333ae6d9ca973fc0a67e9364fb5203e4ac7082e8d234"},
	{"pl-cs-sk", 32, "66ecf9a7b787e9dc77e8b1eb56357e38f309101ea8c531825b34961f8da891fd"},
	{"ro-sq", 37, "3ded1e7a2330cf38ebabbf1521d90f91ab6f3c32fbf01be009910fc190546d91"},
	{"ta-te-kn-ml", 39, "650a602c38c3472f0edc7aed79419fa059dc1b8887dc2e49e2333503add04853"},
	{"tg", 37, "362f72d70df36b7c7dfeb78b440165d2c3035468dcb39eed0997aa371ebe2f69"},
	{"th-lo", 37, "0293cfe94a3a344c308365e348570427d6436f7bcc737da961d69eedc4c2b7d8"},
	{"tk", 37, "17c8a03f92f6a80f3d20536fea81b685b8fe801f7b2226c767cf0f27fb27c967"},
	{"tr-az", 31, "8c24de3262e4615cb0734a32be7ebf9e48eaddf60d9a9bfd4f95d16bb0691a78"},
	{"tt-ba", 38, "3417ec872ce7cd9fff0935534a01d788d05b66d5c3e1b6c84f2b46d020442052"},
	{"uz", 34, "28593eb4d94907077162a508c3953913e25ee1ae7e1c49888812e86e4a955546"},
	{"vi", 37, "57435cb0ccc03aabd571b15fe550dcb5474f7abc75d4e7f541aaa7d5cf6d25fe"},
	{"yue", 40, "8e7cce5aed5c546930259bb7f0eb5073b72194c2a403775b5b30e00c32fec29e"},
	{"zh", 37, "533cd1ccf30fc6f4e0308dfa81f80f0323bacc51a927c1850a24e7a8e176bb59"},
}

// tinyASRSupport are the files every pack needs next to it, at tinyASRRev.
var tinyASRSupport = []struct{ file, sha256 string }{
	{"silero_vad.onnx.gz", "4f4fd094f7d05a852d037c5c190c91fd2c0b87047f4f788da63ad7322e7fbc13"},
	{"tinylid.bin.gz", "40237963d6012b31ac8a62a3efe887f0a1a1a07ed6dd99bf0b3e48b739029876"},
}
