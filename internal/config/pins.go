package config

// Pinned upstream revisions and sha256 of every catalog download. Values come
// from the Hugging Face tree API (lfs.oid is the sha256 of a file); small
// non-LFS files were hashed after download. Updating a pin is described in
// AGENTS.md ("Model pins and upstream updates").

const (
	whisperCppRev   = "5359861c739e955e79d9a303bcbc70fb988958b1" // ggerganov/whisper.cpp
	nemotronONNXRev = "8364d9e2dd9da23789b480bdbba9e423717e42ee" // onnx-community/nemotron-3.5-asr-streaming-0.6b-onnx-int4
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
	{"whisper-base", "85 MB", "42fcd2077de47c36d779309e0e91b76ec620f56d", "81c069428bc8a24551a8169cf31cf09bcfd9d4cf50389ae281323c9aa9648c81"},
	{"whisper-small", "270 MB", "4afdc7942ecf1997f359deae48a63506b062eac4", "9b9c8811bbcc82a7766f0fb0925614bdacb0923b2cc630daeac17108b655b860"},
	{"whisper-large-v3-turbo", "886 MB", "18ada752005f5fddef499256f9a458d0b37a203a", "257aa7ec9121c22c167d5e2c49e3e76b4ba0e6e27ebc13074eba0a80f8190220"},
}

// ggmlSHA256 maps a whisper.cpp file name to its sha256 at whisperCppRev.
var ggmlSHA256 = map[string]string{
	"ggml-base.bin":                "60ed5bc3dd14eea856493d334349b405782ddcaf0028d4b5df4088345fba2efe",
	"ggml-base.en.bin":             "a03779c86df3323075f5e796cb2ce5029f00ec8869eee3fdfb897afe36c6d002",
	"ggml-base.en-q5_1.bin":        "4baf70dd0d7c4247ba2b81fafd9c01005ac77c2f9ef064e00dcf195d0e2fdd2f",
	"ggml-base-q5_1.bin":           "422f1ae452ade6f30a004d7e5c6a43195e4433bc370bf23fac9cc591f01a8898",
	"ggml-large-v3-turbo.bin":      "1fc70f774d38eb169993ac391eea357ef47c88757ef72ee5943879b7e8e2bc69",
	"ggml-large-v3-turbo-q5_0.bin": "394221709cd5ad1f40c46e6031ca61bce88931e6e088c188294c6d5a55ffa7e2",
	"ggml-large-v3-turbo-q8_0.bin": "317eb69c11673c9de1e1f0d459b253999804ec71ac4c23c17ecf5fbe24e259a1",
	"ggml-medium.bin":              "6c14d5adee5f86394037b4e4e8b59f1673b6cee10e3cf0b11bbdbee79c156208",
	"ggml-medium.en.bin":           "cc37e93478338ec7700281a7ac30a10128929eb8f427dda2e865faa8f6da4356",
	"ggml-medium.en-q5_0.bin":      "76733e26ad8fe1c7a5bf7531a9d41917b2adc0f20f2e4f5531688a8c6cd88eb0",
	"ggml-medium-q5_0.bin":         "19fea4b380c3a618ec4723c3eef2eb785ffba0d0538cf43f8f235e7b3b34220f",
	"ggml-small.bin":               "1be3a9b2063867b937e64e2ec7483364a79917e157fa98c5d94b5c1fffea987b",
	"ggml-small.en.bin":            "c6138d6d58ecc8322097e0f987c32f1be8bb0a18532a3f88f734d1bbf9c41e5d",
	"ggml-small.en-q5_1.bin":       "bfdff4894dcb76bbf647d56263ea2a96645423f1669176f4844a1bf8e478ad30",
	"ggml-small-q5_1.bin":          "ae85e4a935d7a567bd102fe55afc16bb595bdb618e11b2fc7591bc08120411bb",
	"ggml-tiny.bin":                "be07e048e1e599ad46341c8d2a135645097a538221678b7acdd1b1919c6e1b21",
	"ggml-tiny.en.bin":             "921e4cf8686fdd993dcd081a5da5b6c365bfde1162e72b08d75ac75289920b1f",
	"ggml-tiny.en-q5_1.bin":        "c77c5766f1cef09b6b7d47f21b546cbddd4157886b3b5d6d4f709e91e66c7c2b",
	"ggml-tiny-q5_1.bin":           "818710568da3ca15689e31a743197b520007872ff9576237bda97bd1b469c3d7",
}

// onnxPin pins one onnx-community/whisper-<slug> bundle.
type onnxPin struct{ rev, encoder, decoder, tokenizer string }

var onnxPins = map[string]onnxPin{
	"tiny.en":  {rev: "794207fec2761281fe63a23a94b7e9f53a4efbc1", encoder: "8c361b9430a5ef6619ee64b7fe06c725df19f36d508cc8b847064b34a888a3fe", decoder: "14f1d425a4821feeba77cf93eeeaf812ca816f2e3fec382b4f0fa93d29de710e", tokenizer: "5eb60cec1e77aeeb6869a2bb5a8e01a84c3fe5d072d75369343021fe6f5310d0"},
	"tiny":     {rev: "ff4177021cc41f7db950912b73ea4fdf7d01d8e7", encoder: "6642befb640f950d4a8cbbd17834d59e7e75f575b81ccf213e06b050623ab1dd", decoder: "ab79e3f2a9a3d98f159f853a3172120a38af7eb5f7863d706aa7d39c228f009e", tokenizer: "27fc476bfe7f17299480be2273fc0608e4d5a99aba2ab5dec5374b4482d1a566"},
	"base.en":  {rev: "51eefc0af78b103839eda9e7e4f4186acc6517fe", encoder: "1cc86302d480b061452d348638064383ab41b6f3333ddd0e423532d14edaf535", decoder: "381195952316e01d2cd5f3e51611e56959e660909a1f636de151af13166d23cc", tokenizer: "5eb60cec1e77aeeb6869a2bb5a8e01a84c3fe5d072d75369343021fe6f5310d0"},
	"base":     {rev: "27a07b4b52b3a4c5886134bb4320e93e1a4bbc7c", encoder: "a9f3b752833b49e880dec91ee5b6d936112be7c3ea07c221024ba493439f46fe", decoder: "70d26763610c0d6bb407373b7f30d415252ee470e62a0f816c8a46b2caca7326", tokenizer: "27fc476bfe7f17299480be2273fc0608e4d5a99aba2ab5dec5374b4482d1a566"},
	"small.en": {rev: "482fb8ba081b6e906f92efe103622316b2a0cc69", encoder: "695836adae236d456605813b548bdab33df8924587e2252d7eba01cdfeb015b3", decoder: "bed700d3e64f9bbc7852b2ddf7d83c3a0faa1baf6e760c8cf387379a75c7048a", tokenizer: "5eb60cec1e77aeeb6869a2bb5a8e01a84c3fe5d072d75369343021fe6f5310d0"},
	"small":    {rev: "36050c46d777d46dc4b5f43f6d90574fc38f8732", encoder: "b37cd6625dc36f9178ec7539a1876b9680ea26a910097e092be39dc766320c7b", decoder: "12130ce1e82372a8e54e753d3fb4339f289470cbbe2eceb9c8bf89cb2cc6fe63", tokenizer: "27fc476bfe7f17299480be2273fc0608e4d5a99aba2ab5dec5374b4482d1a566"},
}

// nemotronONNXSHA256 maps the bundle file names to their sha256 at nemotronONNXRev.
var nemotronONNXSHA256 = map[string]string{
	"decoder.onnx":      "6a9f608dcbab71ebd81ffa4c198e82a5b6bb10f1c1830a94c752c5f543454df3",
	"decoder.onnx.data": "e5fd55cbeeb268f9d383e2ee72735b9fbbb13aea4bc7cd38cb73b8e16f1366c7",
	"encoder.onnx":      "0b05217594ec0bda442e43a90a298ac2471a3bdcea9b169de34214e61a730e17",
	"encoder.onnx.data": "2f27295855aeb99ab1f8cd2254418d9ad7a087ea8dbe85f5596b4d887ea7d630",
	"joint.onnx":        "e2c7d2fa40a243bf82eaca36c15698c52129de9361d2875d7f223f67fcd9482d",
	"joint.onnx.data":   "2e0fb1c060f3777a1a76e78d5589dd54f01505a06dffbd2588e315508b402c12",
	"tokenizer.json":    "24e1e8335c8396884a86f06880271376ae46a29381cfc35c82c6295d407acec7",
	"vocab.txt":         "ca88922ac5a92c911b79985b69634d7a4c2ef604d61b71bbe2982210dd77cd43",
}
