# gleann-plugin-sound

[![CI](https://github.com/tevfik/gleann-plugin-sound/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/tevfik/gleann-plugin-sound/actions/workflows/ci.yml)
[![Release](https://github.com/tevfik/gleann-plugin-sound/actions/workflows/release.yml/badge.svg?event=push)](https://github.com/tevfik/gleann-plugin-sound/actions/workflows/release.yml)

Audio processing companion daemon/plugin for the [gleann](https://github.com/tevfik/gleann) vector database. Captures audio, runs local speech recognition (GGUF models such as Nemotron 3.5 streaming, Whisper and Qwen3-ASR, run by [transcribe.cpp](https://github.com/handy-computer/transcribe.cpp) in a sidecar process), and delivers transcriptions — as CLI output, injected keystrokes for voice dictation, or over HTTP/WebSocket.

Audio is processed **locally** by default — no cloud APIs required. The optional `openai` backend sends audio to a server you choose (see [Remote server](#remote-server-openai-compatible-api)).

## Key Features

- **Two Backends** — `tc` runs a GGUF model on this machine in the `gleann-asr-helper` sidecar (TinyASR and Nemotron 3.5 streaming write while you speak; Whisper, Qwen3-ASR and the other models transcribe.cpp loads answer after each pause); `openai` sends VAD-cut speech to any server with `POST /v1/audio/transcriptions` (vLLM, Speaches, OpenVINO model server, OpenAI) and is the only backend that sends audio off the machine. Selectable via `--backend`, `sound.json` or the TUI
- **Two Builds** — a pure-Go server build for a machine without a desktop, and a desktop build with dictation and the live microphone (see [Two builds](#two-builds-server-and-desktop))
- **Execution Modes** — File transcription, live streaming, voice dictation, plugin server (HTTP + live WebSocket), speaker enrolment, interactive TUI, diagnostic test
- **Push-to-Talk Dictation** — Global hotkey captures speech and injects text as keystrokes
- **Refiner** — a second, more accurate model (Qwen3-ASR) re-checks each finished utterance
- **Silence stays silent** — speech is detected before a model sees the audio, so noise is not turned into invented sentences
- **Interactive TUI** — Setup wizard for model download, configuration, backend selection, daemon install, and diagnostics
- **Multilingual** — every catalog model is multilingual
- **Voice Activity Detection** — Silero VAD (in the sidecar or on ONNX Runtime), with an energy detector as the fallback
- **Cross-Platform Audio** — MiniAudio (malgo) with PulseAudio + ALSA fallback / WASAPI / CoreAudio
- **Cross-Platform Hotkeys** — evdev on Linux (X11 + Wayland), Carbon on macOS, Win32 on Windows
- **Daemon Mode** — systemd (Linux), launchd (macOS), schtasks (Windows) auto-start at login
- **Config System** — Persistent settings in `~/.gleann/sound.json`, CLI flags as override/fallback
- **Shell Completions** — bash, zsh, and fish autocompletion
- **File Output** — Transcribe and listen modes save JSONL output to file (default: `<input>.jsonl`)

## Architecture

```
┌──────────────────────────────────────────────────────────┐
│                CLI  (cobra)                               │
│  transcribe │ listen │ dictate │ tui │ test               │
├─────────────┴────────┴───────┴─────────┴─────┴───────────┤
│                Backend Registry                           │
│  core.NewTranscriber(backend, model)                      │
├──────────────────────────┬───────────────┬───────────────┤
│  tc: gleann-asr-helper   │  openai:      │ malgo │robotgo│
│  (transcribe.cpp, GGUF)  │  HTTP server  │ audio │ keys  │
├──────────────────────────┴───────────────┴───────────────┤
│  Audio Pipeline                                           │
│  Capture → VAD → pieces at pauses → [Backend] → Output   │
├──────────────────────────────────────────────────────────┤
│  Dictation Pipeline                                       │
│  Hotkey → Record → Transcribe → [Refine] → Inject        │
├──────────────────────────────────────────────────────────┤
│  Config (~/.gleann/sound.json)                            │
│  TUI (bubbletea) │ HTTP Plugin (gleann build)             │
│  Daemon (systemd / launchd / schtasks)                    │
└──────────────────────────────────────────────────────────┘
```

## Two builds: server and desktop

The plugin comes in two builds. `gleann-plugin-sound version` says which one is running.

| | Server build | Desktop build |
|---|---|---|
| For | a machine that transcribes for other programs: `gleann index build`, `plugin-serve` (`/convert`, the live WebSocket), `transcribe` | the machine you sit at: everything the server build has, plus `listen`, `dictate`, `daemon`, `devices`, `test`, `evaluate` and `speakers record` |
| Needs to run | nothing of the machine but its CPU: no sound system, no desktop | a sound system; on Linux the X11 libraries (`libx11-6 libxtst6`) |
| Needs to build | Go only, no C compiler (`CGO_ENABLED=0`) | cgo; on Linux the X11 headers |
| From source | `make build` (`go build ./cmd/gleann-plugin-sound`) | `make build-desktop` (`go build -tags desktop ./cmd/gleann-plugin-sound`) |
| Release archive | `gleann-sound-server-<tag>-<os>-<arch>` | `gleann-plugin-sound-<tag>-<os>-<arch>`; on Linux also `gleann-plugin-sound-onnx-…` with speaker names |

- `gleann-plugin-sound update --flavor desktop` turns a server build into the desktop build, `--flavor server` the
  other way (see [Updating](#updating)).
- In the server build the desktop commands are still listed; asking for one names the build that has it.
- [Speaker names](#who-is-speaking) need ONNX Runtime, the `onnx` tag, in either build (`make build-onnx`,
  `make build-server-onnx`). The Linux server archive of a release has it.
- `gleann plugin install sound` installs the server build, which is all gleann uses; add dictation afterwards with
  `gleann-plugin-sound update --flavor desktop`. `gleann plugin update` keeps the build that is installed. gleann
  1.30.2 and earlier know only the `gleann-plugin-sound-*` archives and install the desktop build.

## Quick Start

### 1. Install Prerequisites

```bash
# Ubuntu/Debian
sudo apt-get update
sudo apt-get install -y build-essential cmake git curl libopenblas-dev \
    libx11-dev libxtst-dev libxinerama-dev xdotool

# macOS
xcode-select --install
brew install cmake git curl
```

The X11 packages are for the desktop build; the server build needs Go alone (the sidecar needs cmake and OpenBLAS).

Requires **Go 1.27+** and **ffmpeg** (with ffprobe) to transcribe files; live dictation works without it. `gleann-plugin-sound deps` checks for it and prints the command that installs it on your system.

> **CPU Real-Time Factor (RTF) & Memory Pressure:** On CPU-only hosts, offline GGUF refiner models (`Qwen3-ASR-0.6B-Q8_0`) typically run around **0.4–1.0× RTF** on desktop x86_64 CPUs and **2.0–4.0× RTF** on low-power ARM64 cores when model weights stay resident in RAM. Under tight memory pressure alongside a large resident LLM, mmapped GGUF weights may be evicted from the page cache and trigger major page faults; set `GLEANN_SOUND_MLOCK=1` (with sufficient `RLIMIT_MEMLOCK`) to lock `gleann-asr-helper` weights in memory, and inspect `elapsed_ms` (`total`, `decode`, `transcribe`) in `/convert` responses to diagnose latency.

### 2. Clone & Build

```bash
git clone https://github.com/tevfik/gleann-plugin-sound.git
cd gleann-plugin-sound

# Build gleann-plugin-sound: the desktop build (dictation, live microphone)
make build-desktop

# Or with ONNX Runtime: adds speaker names (who is speaking)
make build-onnx

# Or the server build (build/gleann-plugin-sound-server): files and streams
# for other programs, no desktop needed
make build

# Build the sidecar that runs the models (transcribe.cpp, a few minutes);
# it is installed to ~/.local/bin. Releases carry it for Linux.
make asr-helper

# Download a model (GGUF; see `models list`)
./build/gleann-plugin-sound models download --default             # TinyASR for your language and English (30-40 MB each) + Silero VAD
./build/gleann-plugin-sound models download nemotron-3.5-asr-q8-gguf   # live words, 716 MB
```

`make install-user` builds the desktop build with speaker names and the sidecar, and installs both programs into
`~/.local/bin`.

Local transcription needs the sidecar, which is built and released for Linux (x86_64 and arm64). On macOS
and Windows the plugin runs with the `openai` backend (a server you run) until the sidecar is built there.

### 3. Interactive Setup (Recommended)

```bash
./build/gleann-plugin-sound tui
```

The TUI wizard guides you through:
1. **Preset** — *Recommended* ([TinyASR](#tinyasr-language-packs)), *Words while you speak* (Nemotron with a refiner, see
   [Meeting pipeline](#meeting-pipeline-live-refined-with-names)) or *Custom*.
   A preset only pre-fills the next steps; each one can still be changed.
2. **Language** — defaults to the system language; auto-detect is available. It decides which language packs are offered next
3. **Models** — choose and download models (TinyASR language packs, Nemotron, Whisper, the Qwen3-ASR refiner, Silero VAD);
   `esc` stops a download
4. **Backend** — only when a server (`openai`) is set up in Settings; otherwise the local backend is used. A server needs
   no model on this machine, so the next two steps are left out
5. **Model** — the model used when `--model` is not specified
6. **Refine model** — a second model checks each utterance (on, off, or your own GGUF)
7. **Dictation hotkey**, **Output directory**, **Audio source** — only in the desktop build
8. **Save** — written to `~/.gleann/sound.json`. Opened again, Setup shows the current values and saves only what you
   change in it

The *Recommended* preset selects the TinyASR language packs of the language you choose and of English, 30–40 MB each, and
no refiner; for a language TinyASR has no pack for it selects Whisper small. Live text follows the speaker and settles at
the end of each sentence (Whisper: it appears after each pause).

The *Words while you speak* preset selects Nemotron 3.5 streaming Q8 and Qwen3-ASR-1.7B Q8 as the refiner: about 3 GB of
downloads. Measured on conversational Turkish it makes 17 % word errors against 39 % for the live words alone. Dictation
then types the checked text after each pause instead of word by word.

Both run in the `gleann-asr-helper` sidecar (`gleann-plugin-sound helper install`, or `make asr-helper`).
An existing setup can switch it on from **Setup → Refine model**, or with
`gleann-plugin-sound models download qwen3-asr-1.7b-q8-gguf` and `refine_model` in `sound.json`.

### 4. Setup Input Device Access (Linux)

For dictation mode, gleann-plugin-sound reads keyboard events via evdev. You need to be in the `input` group:

```bash
# Option A: Use the TUI installer
./build/gleann-plugin-sound tui
# → Select "Install" → Enable "Setup input group"

# Option B: Use make
make setup-input

# Option C: Manual
sudo usermod -aG input $USER
# Log out and back in to activate
```

### 5. Diagnose with Test Mode

Run the built-in diagnostic to verify all components work:

```bash
gleann-plugin-sound test
```

Tests: microphone capture → hotkey detection → speech recognition → keyboard injection.

### 6. Start Dictating

```bash
# With config (uses saved defaults from ~/.gleann/sound.json)
gleann-plugin-sound dictate

# With explicit flags (overrides config)
gleann-plugin-sound dictate --key "ctrl+shift+space" --language tr

# With a specific model and backend
gleann-plugin-sound dictate --backend tc --model ~/.gleann/models/whisper-small-Q8_0.gguf --language tr

# As a background daemon (auto-starts at login)
gleann-plugin-sound daemon install
```

Hold the hotkey, speak, release. Run only one dictation process at a time (the
foreground command refuses to start while the daemon is running): stop the daemon
first with `gleann-plugin-sound daemon remove` or
`systemctl --user stop gleann-plugin-sound-dictate`.

## Linux arm64 (Raspberry Pi, AWS Graviton, Apple Silicon VMs)

The plugin runs natively on `linux/arm64`; releases ship `linux-arm64` archives for the server
build, the desktop build (with and without speaker names) and `gleann-asr-helper`. Nothing is
x86-specific: ONNX Runtime is fetched as `onnxruntime-linux-aarch64`, and ggml uses NEON.

What the target machine needs:

| Component | Package / source |
|---|---|
| Microphone capture (desktop build) | ALSA or PulseAudio runtime (`libasound2`, `libpulse0`) |
| Typing into other apps (dictation, desktop build) | X11 only: `libx11-6 libxtst6 libxinerama1` (Wayland: transcription and the HTTP server work, key injection does not) |
| Local models (`tc` backend) | `gleann-asr-helper`: fetched by `install`, `update` and `models download --default`, or with `gleann-plugin-sound helper install` (OpenBLAS is linked in, nothing else to install) |
| Speaker names (onnx builds) | nothing: ONNX Runtime is downloaded on first use |
| File decoding | `ffmpeg` |

To build on arm64 yourself, run the same commands as on x86 (`make build-onnx`,
`native/asr-helper/build.sh`); add `GGML_NATIVE=OFF` to the helper build if the binary must run
on other CPUs than the build machine.

## Execution Modes

| Mode | Command | Description |
|------|---------|-------------|
| **Transcribe** | `gleann-plugin-sound transcribe` | On-demand file transcription via ffmpeg → speech recognition |
| **Listen** | `gleann-plugin-sound listen` | Real-time transcription (mic / speaker), one JSON line per utterance; `--partials` for word-by-word |
| **Dictate** | `gleann-plugin-sound dictate` | Push-to-talk; words are typed as you speak (a streaming model), or phrase by phrase |
| **Daemon** | `gleann-plugin-sound daemon install\|remove\|status` | Run dictation in the background from login |
| **Plugin Serve** | `gleann-plugin-sound plugin-serve` | HTTP server for `gleann index build` (`/convert`), for programs that speak OpenAI's API (`/v1/audio/transcriptions`) and the live WebSocket (`/live`) |
| **Install** | `gleann-plugin-sound install\|uninstall` | Register as a gleann plugin, or take the entry out again |
| **Speakers** | `gleann-plugin-sound speakers record\|enroll\|list\|remove\|test` | Enrol voices (record from the mic or from files) so meetings are transcribed with names |
| **Update** | `gleann-plugin-sound update [--check] [--force] [--flavor server\|desktop]` | Replace this binary with the latest GitHub release of the same build, or switch builds |
| **Live client** | `gleann-plugin-sound live-client` | Stream a file to a `/live` endpoint (protocol test client) |
| **TUI** | `gleann-plugin-sound tui` | Interactive setup, install, daemon management, and diagnostics |
| **Test** | `gleann-plugin-sound test` | Diagnostic: mic, hotkey, speech recognition, keyboard |
| **Devices** | `gleann-plugin-sound devices` | List audio capture/playback devices |
| **Benchmark / Evaluate** | `gleann-plugin-sound benchmark`, `evaluate` | Real-time factor on a file; interactive WER/CER measurement |

Listen, Dictate, Daemon, Test, Devices, `evaluate` and `speakers record` are in the
[desktop build](#two-builds-server-and-desktop) only.

Run `gleann-plugin-sound <command> --help` for the flags of each command.

## Trying it live

Each of these can be run on its own; none needs gleann itself.

**1. Microphone to terminal** (simplest)

```bash
gleann-plugin-sound listen --language tr           # one JSON line per utterance
gleann-plugin-sound listen --partials              # provisional lines while you speak
gleann-plugin-sound listen --source speaker        # what the computer is playing (meetings, videos)
```

**2. Phone or another machine over WebSocket**

```bash
# Server: a token is mandatory when listening beyond loopback
gleann-plugin-sound plugin-serve --host 0.0.0.0 --token "$(openssl rand -hex 16)" --language tr

# Client: streams a file at microphone speed and prints the events
gleann-plugin-sound live-client --url ws://<host>:8767 --token <token> meeting.mp3
```

Protocol details are in [Live WebSocket endpoint](#live-websocket-endpoint-phone--remote-microphone).

**3. Name the speakers** (optional)

```bash
gleann-plugin-sound speakers enroll Ayşe ayse-15s.wav
gleann-plugin-sound speakers list
```

**4. Push-to-talk dictation**

```bash
gleann-plugin-sound daemon install                 # background service, or:
gleann-plugin-sound dictate --key "ctrl+shift+space" --language tr
```

**5. Health check**

```bash
gleann-plugin-sound test
```

Each `/live` session starts its own sidecar (about 0.8 GB of RAM); at most `--max-live` (default 4) sessions run at once.

## Meeting pipeline: live, refined, with names

The setup for words while somebody speaks, checked after each utterance (measured on 40 FLEURS Turkish clips, CPU only,
i9-13900H; WER = word error rate). [TinyASR](#tinyasr-language-packs) is faster and was more accurate, live and for
recordings; its live words can still change until the sentence ends:

| Stage | Model | WER | Speed |
|-------|-------|-----|-------|
| Live (words ~1 s after speech) | Nemotron 3.5 streaming, Q8 GGUF (`--backend tc`) | 16.5 % | RTF 0.29 |
| Refine (each finished utterance) | Qwen3-ASR-1.7B, Q8 GGUF (`--refine-model`) | **11.95 %** | RTF 0.41 |

Live text appears immediately and is never retracted; when an utterance ends, the
refiner re-transcribes it in the background and the better text arrives as a
`refined` event (WebSocket: `{"type":"refined"}`, `listen`: `"refined":true`).

```bash
# 1. Build the sidecar both models run in (transcribe.cpp; needs cmake, libopenblas-dev; OpenBLAS is linked statically)
make asr-helper                      # installs ~/.local/bin/gleann-asr-helper (TinyASR needs cargo and zlib1g-dev; WITH_TINYASR=0 leaves it out)

# 2. Models (pinned and verified; from Hugging Face handy-computer/*-gguf)
gleann-plugin-sound models download nemotron-3.5-asr-q8-gguf qwen3-asr-1.7b-q8-gguf silero-vad-gguf

# 3. Use them
gleann-plugin-sound listen --backend tc --model ~/.gleann/models/nemotron-3.5-asr-streaming-0.6b-Q8_0.gguf \
    --refine-model ~/.gleann/models/Qwen3-ASR-1.7B-Q8_0.gguf --language tr
```

**Any transcribe.cpp model.** The `tc` backend asks the helper what a GGUF model can do and drives it accordingly. A
model that streams (Nemotron) gives text while the speaker talks. Every other model (Whisper, Qwen3-ASR, the rest of
[transcribe.cpp's list](https://github.com/handy-computer/transcribe.cpp#readme)) gets the audio in pieces cut at
pauses, exactly as the `openai` backend sends them to a server: files with speaker names and corrections, live text
after each pause, and the language per request. The catalog has Whisper tiny, base, small, medium and
large-v3-turbo as GGUF:

```bash
gleann-plugin-sound models download whisper-base-q8-gguf
gleann-plugin-sound transcribe -f meeting.mp3 --backend tc --model ~/.gleann/models/whisper-base-Q8_0.gguf --language tr
```

The pieces are found by Silero VAD, which the helper runs too (`models download silero-vad-gguf`); without it a plain
energy detector is used, which misses quiet recordings.

`refine_model` (and `backend`/`default_model`) can live in `~/.gleann/sound.json`
instead of flags; `--refine-model=off` switches refinement off for one run. (`/live`'s
`lang` query parameter sets the live model's language per session; the refiner uses the
server's `--language`.) The sidecar is a separate process: the plugin itself then needs no model
runtime, a crash in a model does not take the plugin down, and stopping it gives all of a model's memory back.
Each `/live` session starts its own sidecar (~0.8 GB of RAM each).

On a machine short of memory, `plugin-serve --refine-idle-exit 10m` (or `"refine_idle_exit": "10m"` in `sound.json`)
stops the refiner's sidecar after 10 minutes without a refinement and gives back all of its memory: the model mapping
and what inference allocated, which a running sidecar keeps. The next utterance or `/convert` starts it again and waits
for the model to load, so that request is slower by the load time. A call in progress is never cut short, and the clock
starts again when the last call ends. While stopped, `/health` reports `"refiner": "idle"` and stays `"status": "ok"`;
the stop is not counted as a crash. If starting it again fails (for example, the memory is in use by then), that request
gets 503 with `Retry-After`, and further requests are refused at once (no new load) until a back-off has run out
(30 s, doubling to 10 minutes); `/health` then reports `"refiner": "idle-failed"`, still with `"status": "ok"`, and a
start that works clears it. The shortest accepted time is `1m`; a number in `sound.json` is read as seconds. The
default `0` keeps the sidecar loaded.

`/live` while the sidecar is being woken: the session's refine worker blocks for the load (up to 3 minutes); live
text keeps flowing, and utterances that arrive beyond the refine queue are not refined and keep their live text.
`/convert` waits for the load (its time limit is 30 minutes).

### Accuracy on real speech

The FLEURS numbers above are read speech. To check conversational speech, four
TEDx Istanbul/Izmir/Hisar/Hacettepe talks in Turkish (92-99 s excerpts each, about 6.5 min
of speech in total) were scored against their human-written YouTube subtitles
(WER %, CPU only, 2026-10-21):

| Clip | Live words (`tc`, `/live`) | Live + refined (`/live`, Qwen) | Qwen offline | Whisper large-v3-turbo | Whisper small | Nemotron int4 |
|------|------|------|------|------|------|------|
| Talk 1 (clear) | 35.7 | 7.0 | 6.4 | 1.8 | 12.3 | 51.5 |
| Talk 2 (fast, jokes) | 63.6 | 32.6 | 32.2 | 26.0 | 72.9 | 76.4 |
| Talk 3 | 38.1 | 17.3 | 13.2 | 5.6 | 41.6 | 68.0 |
| Talk 4 (slow) | 20.2 | 11.8 | 9.2 | 5.9 | 16.0 | 22.7 |
| **Mean** | **39.4** | **17.2** | **15.3** | **9.8** | 35.7 | 54.7 |

What this means:

- Live words are fast but often wrong on spontaneous speech (about 40 % WER here,
  against 16.5 % on read FLEURS sentences). Dictation therefore defaults to
  **accurate mode** (the refined text) whenever `refine_model` is configured.
- Refining recovers most of the gap: 39 % → 17 %, close to running Qwen on the whole file.
- Whisper large-v3-turbo is the most accurate but needs about 1.3-2.3 s of CPU per
  second of audio, so it only suits offline transcription, not live use.
- Changing the Nemotron look-ahead (`GLEANN_ASR_ATT_RIGHT` 0, 3, 6, 13) or the language
  setting did not help (all within noise or worse).
- Talk 2's reference is not verbatim (the subtitles drop words and reorder a sentence),
  so its absolute numbers are inflated for every system; compare columns, not values.
- Synthetic clips with rare words (for example a Turkish tongue-twister) can come out
  with odd spellings; this is the model's recognition, not a hard-coded string.

Reproduce: download audio and subtitles with `yt-dlp --write-subs --sub-langs tr`, cut an
excerpt aligned to whole subtitle cues, run `transcribe --file` or `live-client`, and
compute WER after lower-casing (Turkish `İ`/`I`) and removing punctuation.

### Who is speaking

Unsupervised diarization is unreliable when a TV or radio is on: every voice becomes a
"speaker" (4 labelled speakers, TV at 10 dB: 50-60 % diarization error with every
model tried). **Enrolled voices are robust to that**, so this plugin identifies people
it has been introduced to and leaves everyone else as `?` instead of inventing speakers:

```bash
gleann-plugin-sound speakers record Ayşe [--lang tr|en]    # shows a short text to read aloud, 25 s from the mic
gleann-plugin-sound speakers enroll Ayşe ayse-15s.wav      # or from a file: 15-30 s of that person only
gleann-plugin-sound speakers enroll Mehmet mehmet.wav
gleann-plugin-sound speakers list
gleann-plugin-sound speakers test meeting.wav              # who speaks when; --turns for change detection
```

Voice prints (TitaNet-small embeddings, `~/.gleann/models/nemo_en_titanet_small.onnx`)
are stored in `~/.gleann/speakers.json` (mode 0600). Once anyone is enrolled, `listen`,
`transcribe` and `plugin-serve` label every utterance (`"speaker":"Ayşe"`); `--speakers`
also numbers unenrolled voices ("Speaker 1…", in order of appearance) in live use when nobody is enrolled,
`--speakers=false` turns it off. Utterances in which people answer each other without a pause are split
at speaker changes before refining, so each person's words are transcribed and labelled
separately. Recordings (`transcribe`, `/convert`) are labelled differently: see
[Recordings: diarize, then name](#recordings-diarize-then-name).

This works with the `openai` backend (a transcription server on another machine) as well: the voice
prints and the speaker model stay on this machine, the server only gets the short audio pieces to
transcribe, and `transcribe` and the `/convert` route of `plugin-serve` return the same speaker
names and turn splits as with a local model.

#### Recordings: diarize, then name

For a file the plugin first decides **who spoke when** over the whole recording, and names the speakers last:

1. Silero VAD finds the speech; 1.5 s windows (0.75 s step) over it are embedded with the same TitaNet model.
2. The windows are clustered over the *whole file* (without looking at the enrolled voices): the two closest
   clusters merge while their centroids are at least `speaker_merge_threshold` (0.65) similar; a voice with less
   speech than `speaker_min_cluster_s` (60 s) is folded into the closest one. A file with less than ten times that
   much speech uses a tenth of its speech instead (never below 5 s), so a five-minute call still separates two
   people.
3. A Viterbi pass smooths the window labels (a speaker change costs more than a stray window; runs under 1 s are
   absorbed by their neighbour), so a "yes" or "mm-hm" inside someone's turn stays that person's.
4. Each cluster takes the name of the enrolled voice closest to it, **one-to-one** (highest cosine first, at least
   0.45): two clusters near the same voice never both get its name. The rest are `Speaker A`, `Speaker B`, … in
   order of speech time, so the person who talks most is `Speaker A`. (Live use numbers voices `Speaker 1`, `Speaker 2`
   in order of appearance, because it cannot know the total in advance.)
5. A stretch is split where the speaker changes for at least 1 s, and each piece goes to the recogniser. Diarization
   can find more changes than per-stretch labelling did, so it may make more, shorter recogniser calls; when it falls
   back to per-stretch labelling (one speaker found) the audio is embedded twice, once per method.

The score of a named segment is the cosine between the *cluster* and the enrolled voice (`Alice (0.82)`), i.e. measured
over everything that person said in the file, so it is much steadier than a per-stretch score. Unnamed speakers
(`Speaker A`) have no score. A diarized segment also carries `"speaker_fit"` in the JSON (not in the text
output; present only when at least two speakers were found and the segment holds a window centre): how clearly the segment belongs to its speaker, the mean cosine to its own cluster minus the cosine to the
closest other one. Near 0 means the segment could just as well be another speaker; it is omitted for per-stretch
labels. Diarized files name clusters with the fixed floor 0.45 and have no `?`; `speaker_threshold` (0.35) applies to
per-stretch labelling, the one-speaker fallback and live use.

Safeguards: when only one speaker is found while voices are enrolled, the file is labelled stretch by stretch as
before (one cluster says nothing about *whom* it is) and the log says so; when the two largest speakers are within 0.05
of the merge threshold the log warns that they may be one voice or two. With no voice enrolled, `--speakers`
still diarizes and names `Speaker A`, `Speaker B`, ….

Settings (Speakers group of the TUI settings and web form, `sound.json`, TUI Speakers menu):

| Setting | Default | Meaning |
|---|---|---|
| `speaker_method` | `diarize` | `diarize` or `per-stretch`; `--speaker-method` on `transcribe` and `plugin-serve`, per request `speaker_method=` on `/convert` (400 for other values). An explicit flag beats `sound.json`; a request beats the server default. |
| `speaker_merge_threshold` | 0.65 | 0.50-0.85 in 0.05 steps. Two voices come out as one speaker: raise it. One voice split into two: lower it. |
| `speaker_min_cluster_s` | 60 | 10-300 s in steps of 10. |

Switch to `per-stretch` when the file has a TV or other continuous background speech that would become extra
"speakers", when you only care whether one enrolled person spoke, or for very short clips; it matches every stretch of
speech on its own and leaves doubtful ones as `?`. Live dictation, `listen` and `/live` always label per utterance:
they cannot see the whole conversation. The measured method, numbers and limits are in
[docs/SPEAKER-ID-EXPERIMENTS-2026-12.md](docs/SPEAKER-ID-EXPERIMENTS-2026-12.md).

#### Match score

With enrolled voices every labelled segment carries the cosine similarity behind its name: `"speaker_score":0.82`
in the JSON of `transcribe`, `listen`, `/convert` and `/live` (two decimals, present even when it rounds to 0). It is a similarity between voice prints, not a
probability: higher means closer to that enrolled voice, and what counts as "close enough" depends on the microphone
and the room. For a stretch that matches nobody (`"speaker":"?"`) the score is the one to the closest enrolled voice,
named in `"speaker_best"` (`"speaker_best":"Bob","speaker_score":0.41`). Without enrolled voices ("Speaker 1…") there
is no score. In a diarized recording the score of a named segment is cluster-to-voice (see the previous section) and
there is no `?`: other voices are `Speaker A`, `Speaker B`, ….

In text meant for people the score is shown on request: `Alice (0.82)`, and `? (Bob 0.41)` for an unmatched
stretch. Without enrolled voices the names are "Speaker 1…", which have no score and stay unchanged. Turn it on with `"speaker_score": true` in `sound.json`, the Speakers
menu of the TUI ("Show match score", with a preview), the web settings, or per run with `--speaker-score` on
`transcribe`, `listen` and `plugin-serve` (`--speaker-score=false` turns it off; an explicit flag beats `sound.json`).
It applies to the markdown returned by `/convert`, the `.txt` output of `listen` and, as an extra `speaker_label`
field, to the JSON lines of `transcribe` and `listen` and the messages of `/convert` and `/live`. Per request,
`/convert` takes the form field or query `speaker_score=true|false` and `/live` the query `?speaker_score=`; `1` and
`0` mean the same as `true` and `false`, in any letter case. Both override the server's setting and answer 400 to
anything else. The `speaker` field itself always stays the bare name.

Tuning: `speaker_threshold` (default 0.35) is the score below which a stretch is labelled `?` in transcripts. Raise it
if wrong names appear, lower it if known voices come out as `?`; the scores shown (or `speaker_score` in the JSON) tell
where your voices and the strangers fall. Set it in the TUI (Speakers → "Transcription match threshold", ←/→ in 0.05
steps, enter resets), in the settings (TUI Setup or the web form) or in `sound.json`. Dictation judges its own,
stricter `dictate_speaker_threshold` (default 0.45), set in the Speakers menu ("Match threshold" under "Dictate: only my
voice") or `sound.json`; its log shows each score.

Measured by `speakers test --turns` on 4 real speakers spliced into a labelled 4-minute
meeting, with a Turkish news broadcast mixed in as the "TV" (share of speech time):

| Background | correct | unknown (`?`) | wrong name |
|------------|---------|---------------|------------|
| none | 95 % | 2 % | 3 % |
| TV 20 dB below the voices | 90 % | 8 % | 2 % |
| TV 10 dB below | 81 % | 16 % | 2 % |
| TV 3 dB below | 58 % | 37 % | 4 % |

Limits: an utterance that changes speaker without any pause is split on audio, not on
words, so a boundary can be off by a fraction of a second; overlapping speech is not
separated; the live (unrefined) line carries only the utterance's dominant speaker;
cosine threshold is `speaker_threshold` in `sound.json` (default 0.35; dictation uses the stricter `dictate_speaker_threshold`, see [Voice Dictation](#voice-dictation)).

### Transcribing recordings

```bash
# Silero VAD finds the speech, speaker turns are split, Qwen3-ASR transcribes each piece
gleann-plugin-sound transcribe --file meeting.mp3 --refine-model ~/.gleann/models/Qwen3-ASR-1.7B-Q8_0.gguf --language tr
```

`plugin-serve --refine-model ...` does the same for `gleann index build` (`/convert`),
with speaker names in the markdown (`[00:07 - 00:14] Ayşe: ...`). A one-hour recording
takes roughly 35 minutes on a laptop CPU.

### Remote server (OpenAI-compatible API)

The `openai` backend sends audio to a server that implements OpenAI's
`POST {url}/v1/audio/transcriptions` (vLLM, Speaches, an OpenVINO model server, OpenAI itself)
instead of running a model here. **Audio leaves this machine**, so point it only at a server you
trust. Silence detection, splitting at pauses, the duration cap, `/live` endpointing, corrections
and cancellation stay in the plugin: the server receives the same VAD-cut pieces a local engine
would decode, as 16 kHz mono WAV. A recording is cut into pieces of at most 25 s (see
[Piece length](#piece-length)); a live
utterance is one request (up to the 2 minute utterance limit).

| What | Flag | Environment | `sound.json` |
|------|------|-------------|--------------|
| Server URL | `--remote-url` | `GLEANN_SOUND_REMOTE_URL` | `remote_url` |
| Model name (optional when the server serves one model) | `--remote-model` | `GLEANN_SOUND_REMOTE_MODEL` | `remote_model` |
| API key (optional) | none, to keep it out of `ps` | `GLEANN_SOUND_REMOTE_API_KEY` | `remote_api_key` |
| Longest wait for a busy server (files: `2m`, live: none) | | `GLEANN_SOUND_REMOTE_BUSY_WAIT` | |
| Language | `--language` | | `language` (a code, a list such as `tr,en`; empty or `auto` sends none) |

Flags override the environment, which overrides `sound.json`. The URL is the server's base
(`http://localhost:8000`; a trailing `/v1` is fine) and must not contain credentials. The key is
sent as `Authorization: Bearer ...`; it is a secret in the settings form and TUI (only "set / not
set" is shown, and it is masked while typed), never logged. `sound.json` is written with mode 0600
on Linux and macOS (on Windows it relies on the profile directory's permissions). The key belongs to
one server: **changing `remote_url` to a different server clears the stored key** (a cosmetic edit
such as a trailing `/` or `/v1` keeps it) and says so; send a new key together with the new URL to
keep one. For the same reason the stored key is not sent to another server named by `--remote-url` or
`GLEANN_SOUND_REMOTE_URL`; pass that server's key in `GLEANN_SOUND_REMOTE_API_KEY`. Over HTTP (`PUT /settings`) `remote_url` and `remote_api_key` can be changed only when the
plugin runs with an access token; without one use the TUI or edit `sound.json`. Redirects are never
followed: a 3xx answer is an error naming the `Location`, so the key and audio go only to the
configured URL.

Example with a local [Speaches](https://github.com/speaches-ai/speaches) or vLLM server:

```bash
export GLEANN_SOUND_REMOTE_URL=http://localhost:8000
export GLEANN_SOUND_REMOTE_MODEL=Systran/faster-whisper-small

gleann-plugin-sound transcribe --backend openai --file meeting.mp3 --language en
gleann-plugin-sound plugin-serve --backend openai          # /convert and /live
gleann-plugin-sound dictate --backend openai               # needs no local --model
```

or in `sound.json`: `{"backend": "openai", "remote_url": "http://localhost:8000", "remote_model": "Systran/faster-whisper-small"}`.
A missing URL is reported with the
flag and variable to set. Without a model name the plugin asks the server's `GET /v1/models` once at load and uses the
model when there is exactly one (several or none: the error lists them and names the setting). The discovered model is fixed for the life of the process; restart the plugin if the server's model changes. With `--backend openai`
(or `backend: openai`) the `refine_model` setting is ignored; pass `--refine-model <path>` to use it anyway. A `--backend` stored in the service or
plugin entry beats the file (see [Which settings the server uses](#which-settings-the-server-uses)).

Behaviour to know:

- Only `file`, `model`, `language` and `response_format` are sent; the answer is read from
  `{"text": ...}`. Segment timestamps come from the plugin's own cuts, not from the server.
- **Language** works per request: a code (`tr`, `turkish`, `pt-br` is read as `pt`) is
  sent as is; `auto` or none leaves it to the server (its own default, which may itself detect). A candidate list
  such as `tr,en` (`--language`, `listen --language`, `/live?lang=`, `/convert` field `language`) is decided **once
  per file or live session**: one request without `language` and with `response_format=verbose_json` on the first
  30 s of sound (leading silence skipped) reads the `language` the server reports; a language in the list is then
  sent for every piece. Any other language, a reply without one, or a server that refuses `verbose_json` makes the
  first listed language the one (sent forced, and the deciding piece is transcribed again with it). Under about 3 s of
  sound nothing is detected and the first candidate is used; in a live session short utterances do not decide, the
  first one with enough speech does. Servers give no probabilities: list the majority language first. Ordinary requests stay `json`, so a server that only offers `json`
  (and does not return `language`) works; a list then always means its first language. Any failure of the detection request (an error status, a timeout) settles the file or session on the first
  language after one attempt, logged once; only a file whose server stays busy fails instead (see below). `dictate` opens a new live session per key press, so a list is decided again
  on each press (one extra request per press). A language the server
  rejects (`unsupported_language`) is an error naming it (`/convert`: HTTP 400 when the request named it, 500 when it is the plugin's own `--language`). The `language` of a
  `/convert` answer is the language forced or detected; with `auto` it is what the server reported, or empty when it
  named none (OpenAI returns `language` only in `verbose_json`).
- `/live` works, but words appear after each pause (one request per utterance), not while speaking.
  A failed request (busy server, timeout) loses only that utterance: `/live` sends
  `{"type":"warning",...}`, `listen` and `dictate` log it, and the session goes on. `dictate` keeps
  about two minutes of audio buffered while a request is in flight.
- **Busy server** (a 503 or 429 answer): `transcribe` and `/convert` send the piece again for up to 2 minutes, each
  time after the `Retry-After` the server names (at most 10 s, else 0.5 s). If the server is still busy then, `/convert`
  answers 503 with that `Retry-After` and `"code": "remote_busy"`, so gleann tries the file again later. A live utterance
  is not sent again. `GLEANN_SOUND_REMOTE_BUSY_WAIT` (a duration such as `30s`) sets the wait for files and live
  utterances alike; `0` switches it off.
- **Failures in a file**: after a dropped connection, a timeout or another 5xx answer, `transcribe` and `/convert` send
  the piece up to two more times. Live utterances are not sent again.
- A non-2xx answer becomes an error with the status and a short excerpt of the body; a response over
  1 MiB is refused. Each request has a 2 minute deadline and is aborted when the caller cancels.
- `--refine-model` (or `refine_model`) takes precedence over this backend for `transcribe` and
  `plugin-serve`. Speaker names work here too: voices are told apart on this machine and voice prints
  never reach the server.
  `evaluate` and `benchmark` accept the same flags; `test` skips this backend.

### Voice activity detection

`listen`, `dictate`, `/live` and the file pipeline use **Silero VAD** when its model is installed. There are two ways
to run it, tried in this order:

1. in the `gleann-asr-helper` sidecar, with `~/.gleann/models/silero-vad-v6.2-F32.gguf`
   (`models download silero-vad-gguf`): needs no ONNX Runtime, so it works in every build;
2. on ONNX Runtime, with `~/.gleann/models/silero_vad.onnx` (`make silero-model`), in builds that have it.

`GLEANN_SILERO_VAD` names another model file; a `.gguf` goes to the helper, anything else to ONNX Runtime. If the
helper stops answering, the detector that was using it carries on with the energy detector.

The energy detector Silero replaces adapts to the loudest speaker and
silently drops quieter ones: in a four-speaker test it lost every utterance between
the first loud voice and the next.

## Plugin Integration (gleann build)

gleann-plugin-sound can act as a **document-extraction plugin** for the main [gleann](https://github.com/tevfik/gleann) application. When registered, `gleann build` automatically transcribes audio/video files and indexes them alongside your text documents.

### How it works

```
gleann build my-vault --docs ~/Documents/
    │
    ├── notes.md      → read directly, chunk, embed
    ├── report.pdf    → gleann-docs plugin extracts text
    └── meeting.mp3   → gleann-plugin-sound plugin transcribes audio
            │
            ├─ 1. gleann POSTs the file to http://localhost:8767/convert
            ├─ 2. gleann-plugin-sound saves to temp, decodes via ffmpeg
            ├─ 3. Whisper inference → timestamped segments
            ├─ 4. Segments formatted as markdown:
            │     "# Transcription: meeting.mp3
            │      [00:00 - 00:15] First segment text.
            │      [00:15 - 00:32] Second segment text."
            ├─ 5. Returns {"markdown": "..."} as JSON
            └─ 6. gleann chunks the markdown and indexes it
```

No files are created on disk — all data flows in-memory over HTTP. The temp file for ffmpeg is deleted immediately after transcription.

### Registration and capabilities

The plugin advertises `audio-transcription`, which is how current gleann routes
audio (`GLEANN_AUDIO_PLUGIN_URL`, used together with `--multimodal-model`), and
`document-extraction` for older gleann versions. Files without speech get HTTP 422
so gleann skips them. Run the server (`plugin-serve`) before `gleann index build`;
current gleann does not start audio plugins by itself.

```bash
gleann-plugin-sound plugin-serve --language auto &      # language "auto" detects per recording
gleann index build my-media --docs ./recordings --multimodal-model <any-model>
```

gleann caches multimodal results by file content, model and language — not by
plugin. After switching ASR backend or model, set `GLEANN_MULTIMODAL_CACHE=off`
(or clear `~/.gleann/cache/multimodal`) to re-transcribe.

### Supported formats

`.mp3`, `.wav`, `.m4a`, `.flac`, `.ogg`, `.opus`, `.aac`, `.wma`, `.webm`, `.mp4`, `.mkv`, `.avi`

Requires **ffmpeg** on `$PATH` for audio decoding. `/convert` hands the file to ffmpeg whatever its extension, so any other container ffmpeg can read (for example `.mov`) works too, but only the extensions above are registered with gleann. Files ffmpeg cannot decode (empty, corrupt, not audio, a video without an audio track) get HTTP 422 with ffmpeg's message; a silent file gets 422 `no speech detected`.

`/convert` takes an optional form field `language` next to `file` (for example `-F language=tr`, a candidate list
`-F language=tr,en`, or `auto`). It overrides the server's `--language` for that request. A model's own detection can
pick the wrong language for short clips (Turkish heard as Hungarian), so set it when you know the language.

- A model that gets the audio in pieces honours the field: **tc** with a model that does not stream (Whisper,
  Qwen3-ASR) and **openai**. tc with a streaming model (Nemotron) and `--refine-model` fix the language when they
  start: they ignore the field and use the server's language.
  The answer's `language` is the language actually used, with `auto` the one the model named. It is empty when it was
  left to a model that does not tell.
- A list such as `tr,en` is decided once per file, from the first 30 seconds of sound, exactly as described for the
  [remote server](#remote-server-openai-compatible-api): a file gets **one language**. A recording that switches
  language gets the language it starts in.
- **List the corpus's majority language first.** The first listed language is the fallback whenever detection is not
  trustworthy: under about 3 seconds of sound, a language outside the list, or a model that names none.

### Quick setup

```bash
# 1. Build (if not already done): the server build is all gleann needs
make build

# 2. Register as a gleann plugin
./build/gleann-plugin-sound-server install

# 3. Done! gleann build now transcribes audio files automatically
gleann build my-vault --docs ~/Documents/
```

### What `install` does

The `install` command writes an entry to `~/.gleann/plugins.json` (with `GLEANN_CONFIG_DIR` set, to that directory, as gleann does):

```json
{
  "name": "gleann-plugin-sound",
  "url": "http://localhost:8767",
  "command": ["/path/to/gleann-plugin-sound", "plugin-serve", "--port", "8767"],
  "capabilities": ["audio-transcription", "document-extraction"],
  "extensions": [".mp3", ".wav", ".m4a", ".flac", ".ogg", ".webm", ".mp4", ".mkv", ".avi"]
}
```

- Binary path is resolved automatically via `os.Executable()`
- Model, backend and language are not in the entry; the server reads them from `~/.gleann/sound.json`
- If the plugin is offline when gleann needs it, the PluginManager auto-starts it using the stored command

### `plugin-serve` command

Runs the HTTP server that gleann communicates with:

```bash
# Uses defaults from config
gleann-plugin-sound plugin-serve

# Override port or language
gleann-plugin-sound plugin-serve --port 8767 --language tr
```

To run it in the background from login, use `gleann-plugin-sound plugin-serve enable` (`disable`, `status`) or **Serve** in the
TUI.

#### For programs that speak OpenAI's API

`plugin-serve` also answers `POST /v1/audio/transcriptions`, so a chat front end, a note taker, a subtitle tool or OpenAI's
own client library can transcribe on this machine: give it `http://localhost:8767/v1` as the base URL and the server's
token as the API key (any text when the server has none).

```bash
curl http://localhost:8767/v1/audio/transcriptions -H "Authorization: Bearer $TOKEN" \
  -F file=@talk.mp3 -F model=whisper-1 -F language=tr -F response_format=srt
```

It is the transcription of `/convert`, with the same model, limits, corrections and speaker names. What differs:

| | |
|---|---|
| `response_format` | `json` (default), `text`, `srt`, `vtt`, `verbose_json`; anything else is a 400 |
| `language` | as on `/convert`, also `tr,en` and `auto` |
| `model` | any name: the server has one model, and `GET /v1/models` names it |
| `timestamp_granularities[]` | `segment`; `word` is a 400, the engines have no word times |
| `prompt`, `temperature`, `stream` | ignored |
| `verbose_json` | without tokens and log probabilities, which the engines do not tell; a segment has a `speaker` when voices are enrolled. `srt` and `vtt` carry the names of enrolled speakers too |
| a recording without speech | 200 with an empty text (`/convert`: 422) |
| errors | `{"error":{"message":…,"type":…}}` |

The `openai` backend of a `gleann-plugin-sound` on another machine can use it: start the server with `--host 0.0.0.0 --token …`,
and there set `--backend openai --remote-url http://host:8767` and the token in `GLEANN_SOUND_REMOTE_API_KEY`.

#### Which settings the server uses

`plugin-serve` reads `~/.gleann/sound.json` when it starts, so a changed language, model or backend applies after a
restart (Linux service: `systemctl --user restart gleann-plugin-sound-serve`). A flag beats the file. `install` and
`plugin-serve enable` therefore store only the flags you give them: `plugin-serve enable --language tr` always runs in
Turkish, `plugin-serve enable` follows the file. With `GLEANN_CONFIG_DIR` set, `enable` also stores that directory in the
systemd unit or LaunchAgent; on Windows set it as a user environment variable.

**Coming from v1.5.0 or older**: `install` and `enable` stored the language, model and backend of that day, and those keep
beating `sound.json`. Nothing rewrites them by itself. To follow the file, run the command that made them once more:

```bash
gleann-plugin-sound install                # the entry in gleann's plugins.json
gleann-plugin-sound plugin-serve enable    # the service, if you use it (this restarts it)
```

`plugin-serve` logs at start-up which of its flags differ from the file.

The model is loaded **lazily** on the first `/convert` request, so the server starts instantly and health checks pass immediately.

#### Health

`GET /health` answers 200 whenever the server runs. `"ready"` is `false` while `/convert` would refuse every file: the
model could not be loaded, or the refiner is `"down"`. After a failed load `"model"` holds `failed_at` and, for callers
with the token (or on this machine when there is none), the `error`; the load is tried again after 30 seconds, by the next
request or the next `/health`. A model that was not needed yet counts as ready. A missing ffmpeg is reported under
`"deps"`, not in `"ready"`.

#### Access control

- **From gleann**: gleann stores one token per plugin (and reuses it across launches). When it launches the
  plugin it sets `GLEANN_PLUGIN_TOKEN` to that token and sends it as `Authorization: Bearer <token>` on every
  request. For a plugin you start yourself, put the same value in the plugin's `token` field in
  `~/.gleann/plugins.json`; `gleann-plugin-sound install` keeps that field.
- **Your own token**: `--token` / `GLEANN_SOUND_TOKEN` still works (and stays mandatory off loopback unless
  `GLEANN_PLUGIN_TOKEN` is set). When both are set, either is accepted.
- With a token configured, every route except `GET /health` answers `401` without it. The token goes in the
  `Authorization: Bearer` header (the scheme is case-insensitive); only `/live` also accepts `?token=`, for
  browsers that cannot set headers on a WebSocket. Comparison is constant-time.
- When bound to loopback (the default) and no valid token is presented, a request whose `Host` header is not
  a loopback name (`localhost`, any case, optional trailing dot, `127.0.0.0/8`, `::1`) gets `403` (DNS
  rebinding). A request with a valid token skips this check, so a TLS reverse proxy that forwards its public
  `Host` works. `/health` is exempt.
- Without a token, a request whose `Origin` header names another site than a loopback one gets `403` on every route
  except `/health`: a web page must not drive the local server. Requests without `Origin` (gleann, `curl`) are fine.
- With no token at all the server behaves as before and logs a warning at start-up, so older gleann
  versions (which send no token) keep working.

#### Media length limit

`/convert` probes the declared duration (ffprobe, or ffmpeg when ffprobe is missing) before decoding and
answers `413` with a JSON error when it exceeds `--max-duration` (default `2h`, env
`GLEANN_SOUND_MAX_DURATION`, `0` disables). Containers that declare no duration cannot be checked; that is
logged and the upload is processed (the 256 MB upload cap and the request timeout still apply).

The log never contains the words people say, only their number of characters. `GLEANN_SOUND_LOG_TEXT=1` writes them, for
debugging with your own voice; the log then starts with a warning.

The declared duration can be wrong, so decoding is capped too: ffmpeg is stopped as soon as the decoded
audio exceeds the limit (plus one second) and the request answers `413` ("decoded audio is longer than the
limit"). The decoded audio is never buffered past the cap.

The duration probe has its own 30 s timeout; a probe that hangs answers `422`.

**Limit versus request timeout**: the default limit (2 h) fits inside the 30 minute request deadline: at
roughly 0.2x real time, 2 h of audio takes about 24 minutes on a typical CPU. On slower hardware media near the
limit can still time out; lower `--max-duration` (for example `90m`) if you want a `413` instead of a timeout.

#### Piece length

With a refiner or the `openai` backend `/convert` transcribes a recording in pieces cut at pauses. Two `plugin-serve`
flags change the cuts, for recognizers that do better on longer pieces:

- `--piece-pause-ms` joins speech separated by shorter pauses than this into one piece (default 700).
- `--piece-max-s` splits longer pieces at a quiet moment (default 25).

### Notes

- **Timeout**: gleann's PluginManager uses a configurable HTTP timeout per file (default: 120 seconds). Plugins can specify their own timeout in `plugins.json`. For very long files, use `gleann-plugin-sound transcribe --file` separately.
- **Concurrency**: An engine handles one file at a time. Concurrent requests from gleann's parallel workers are serialised.

## Usage

### File Transcription

Transcribe any audio/video file to timestamped JSONL (requires ffmpeg):

```bash
gleann-plugin-sound transcribe --file recording.mp3
```

Output is written to both stdout and a file (default: `<input>.jsonl`):
```bash
# Custom output path
gleann-plugin-sound transcribe --file recording.mp3 -o result.jsonl

# On a server you run
gleann-plugin-sound transcribe --file recording.mp3 --backend openai --remote-url http://localhost:8000
```

Output:
```json
{"start":"0s","end":"3.5s","text":"Hello, this is a test recording."}
{"start":"3.5s","end":"7.2s","text":"It demonstrates file transcription."}
```

### Live Streaming

```bash
# Real time: one JSON line per utterance
gleann-plugin-sound listen --language tr

# Word-by-word: provisional lines ("partial":true) while you speak
gleann-plugin-sound listen --partials

# Transcribe what the computer is playing (meetings, videos)
gleann-plugin-sound listen --source speaker

# Save output to file (also prints to stdout)
gleann-plugin-sound listen -o transcription.jsonl

# Keep the audio too (16 kHz mono WAV, still playable after a crash)
gleann-plugin-sound listen --source both --save-audio meeting.wav
```

`--save-audio` never overwrites: when `meeting.wav` exists the recording goes to `meeting-1.wav` (the log names the
file). The file is readable by its owner only. If audio could not be written (full or slow disk) `listen` says how much
is missing and exits with an error.

**How real time works.** Nemotron is a cache-aware streaming model, so it is fed
audio continuously in 0.56 s chunks and keeps its state between them. There is
no re-decoding of overlapping windows. A word is released once it can no longer
change: expect it about one second after it is spoken (0.56 s chunk + one word of
hold-back), and an utterance closes after a 0.7 s pause. While it is quiet nothing
reaches the model. On a laptop CPU the real-time factor is ~0.15–0.25.

`dictate` uses the same engine: hold the hotkey and the words are typed as you
speak, and the last ones appear right after you release it.

TinyASR also writes along when it is told the language (`--language tr`), but goes over the sentence again while it hears
more of it: the words show at once as provisional text (`listen --partials`, `partial` events of `/live`) and are final
when the sentence ends. `dictate` types only final words, so sentence by sentence.

A model that does not stream (Whisper, Qwen3-ASR), TinyASR without one given language (`auto`, `tr,en`) and the `openai`
backend get each utterance when the pause that ends it is heard, so their text follows phrase by phrase.

### Live WebSocket endpoint (phone / remote microphone)

`plugin-serve` also exposes `GET /live`, a WebSocket for streaming audio from
another device (a phone app, a browser, a meeting recorder) and getting words back
in real time. Nemotron, and TinyASR with a language (`lang=tr`), return words as they are spoken; the other models and
the `openai` backend return them after each pause.

```bash
# Accept connections from the network; a token is mandatory when not on loopback
gleann-plugin-sound plugin-serve --host 0.0.0.0 --token "$(openssl rand -hex 16)" --language auto

# Test from any machine (streams a file at microphone speed, prints the events)
gleann-plugin-sound live-client --url ws://my-host:8767 --token <token> meeting.mp3
```

Protocol (`ws://host:8767/live?token=...&lang=tr`):

| Direction | Message |
|-----------|---------|
| client → server | binary frames: raw PCM, signed 16-bit little-endian, **mono, 16 000 Hz** |
| client → server | `{"type":"end"}` — no more audio; the last words are flushed |
| server → client | `{"type":"ready","sample_rate":16000,"format":"pcm_s16le"}` |
| server → client | `{"type":"partial","seq":0,"text":"...","start":1.2,"end":3.4}` — the utterance so far; replaces the previous partial |
| server → client | `{"type":"final","seq":0,"text":"...","start":1.2,"end":5.0}` — the utterance ended. With speaker recognition also `speaker` (`?`: nobody enrolled), `speaker_score`, `speaker_best` and, when scores are shown, `speaker_label` |
| server → client | `{"type":"refined","seq":0,"text":"...","refined":true}` — later, when the server has a refiner: the better transcript of utterance `seq`, in several messages with `part`/`parts` when speakers took turns. `"refined":false` carries the live text of an utterance that could not be refined |
| server → client | `{"type":"warning","seq":N,"message":"..."}` when one utterance could not be transcribed (remote engine failed) and the session goes on; `{"type":"done"}` then a normal close; `{"type":"error","message":"..."}` on failure |

Options: `lang` (default: the server's language, `auto` detects), `partials=0` to
drop partial events, `Authorization: Bearer <token>` instead of `token=`. Times
are seconds on the session's audio clock. Up to `--max-live` (default 4) sessions
run at once. With a streaming model each one loads its own copy of the model (about 0.8 GB).
When the server stops, a session ends as after `end`: last words, then `done`.
Capture at 16 kHz on the device (Android `AudioRecord`
and iOS `AVAudioEngine` can do this natively). The connection is plain `ws://`;
put a TLS proxy in front if it crosses an untrusted network.

### Voice Dictation

Push-to-talk dictation — hold the hotkey to speak, release to transcribe and inject as keystrokes:

```bash
gleann-plugin-sound dictate --key "ctrl+shift+space" --language tr
```

With a streaming model (Nemotron) there are two typing modes:

- **Accurate (default when `refine_model` is set in `sound.json`, or with `--refine-model <gguf>`)** —
  after each pause the utterance is re-transcribed by Qwen3-ASR and that text is typed.
  Text appears roughly `0.7 s + 0.4 × (length of the utterance)` after you stop speaking,
  in whole phrases. On real talks this is several times more accurate than live words
  (see [Accuracy on real speech](#accuracy-on-real-speech)).
- **Live (`--refine-model=off`)** — words are typed about a second after you say them and
  cannot be corrected afterwards.

TinyASR types each sentence when it ends. With any other model, or the `openai` backend, each phrase is typed after the
pause that ends it.
Only one dictation process may run at a time.

**Only my voice** (onnx build; TUI → Speakers → "Dictate: only my voice"): dictation types only
utterances that match an enrolled voice, after each pause. Each utterance needs a score of
at least `dictate_speaker_threshold` (default 0.45; the "Match threshold" row in the Speakers menu changes it with ←/→
in 0.05 steps, enter resets it, and the daemon restarts). Utterances too short to judge (under 1 s of audio
including the pause) are not typed. Against 30 FLEURS Turkish speakers, other voices
scored at most 0.38–0.42 on 1–3 s pieces, while an enrolled user on a laptop microphone
scored 0.45–0.54. The daemon log shows every decision with its score
(`[dictate] voice: … (score …)` / `ignored …`). Use it to tune the threshold for your
room.

A long dictation needs no release of the key: every pause ends an utterance, which is transcribed and typed while
you go on speaking.

Supported modifier keys: `ctrl`, `alt`, `shift`, `super`/`win`/`cmd`
Supported trigger keys: `space`, `a-z`, `0-9`, `f1-f12`

### Diagnostic Test

Run a quick check of all components:

```bash
gleann-plugin-sound test --key "ctrl+shift+space"
```

Tests:
1. **Microphone** — 3-second recording, shows peak audio level
2. **Hotkey** — Waits for press/release within 10 seconds
3. **Speech recognition** — Transcribes the microphone recording with the configured backend
4. **Keyboard** — Injects a test string as keystrokes

### Background dictation service

```bash
gleann-plugin-sound daemon install   # systemd user service / launchd / scheduled task
gleann-plugin-sound daemon status
gleann-plugin-sound daemon remove
```

Run `install` from the installed copy (e.g. `~/.local/bin`): the service is written
for the binary that is running. It starts at login and holds the hotkey from
`~/.gleann/sound.json`; logs: `journalctl --user -u gleann-plugin-sound-dictate -f`.

### Interactive TUI

```bash
gleann-plugin-sound tui
```

The TUI provides these screens, in this order:
- **Dictate**, **Listen**, **Daemon**, **Test** (desktop build) — run those commands with your saved settings; Daemon runs
  dictation in the background from login
- **Speakers** (desktop build) — the enrolled voices and how they are matched. *Add a voice* records 25 s from the
  microphone while you read a short text shown on screen (`tab` switches it between Türkçe and English); `enter` on a
  voice offers to record it again or to forget it
- **Serve** — run the plugin server in the background from login, or stop it
- **Models** — runs `gleann-plugin-sound models verify`
- **Setup** — the guided setup above; **Settings** — one setting at a time, the same ones as gleann's Web UI
- **Update** — runs `gleann-plugin-sound update`
- **Install** — copy the program to `~/.local/bin`, register it with gleann, shell completions; in the desktop build also
  the input group and the dictate daemon
- **Uninstall** — take the plugin out of gleann, stop the background server and the dictate daemon, remove the program,
  the completions, `sound.json` and the speech models, each as you choose. The models directory is shared with gleann's
  other plugins: only files of this plugin's catalog and the TinyASR packs are deleted

From gleann: `gleann tui` → **Plugins** → *gleann-plugin-sound* → `c` opens this TUI (it runs `gleann-plugin-sound tui`, found on `PATH`).

### Settings in the gleann Web UI

gleann's Web UI (**System → Plugins → Configure**) edits the same settings as the TUI's Settings:
language, backend, model, refine model, idle stop of the refine model, audio source, hotkey, output
directory, speaker threshold, the speaker labelling method of files and whether speaker names show their match score. `plugin-serve` describes the form itself (`GET /settings`) and saves it
(`PUT /settings`, all-or-nothing validation, written to `~/.gleann/sound.json`); gleann starts the
plugin if it is not running and proxies both calls as `/api/plugins/gleann-plugin-sound/settings`.
The server build leaves out the settings of dictation and `listen` (audio source, hotkey, output directory, "only my
voice"); values already in `sound.json` stay.
Changes apply after restarting `plugin-serve` and the dictate service. Off loopback the
`--token` is required for `/settings` too. Recording voices still needs the terminal or TUI (browsers
cannot reach the machine's microphone through this plugin).

### Updating

```bash
gleann-plugin-sound update --check    # is there a newer release?
gleann-plugin-sound update            # download, verify against checksums.txt, replace this binary
```

The update installs the archive of the *same build* as the running binary and never substitutes another
one: a server build stays a server build, a desktop build keeps dictation, and a build with speaker names
(`make build-onnx`) keeps them. `update --check` and `version` name the build. When a release has no
archive for your build the command stops and says so: rebuild from the source tree.

`--flavor` switches builds:

```bash
gleann-plugin-sound update --flavor desktop   # server build -> desktop build
gleann-plugin-sound update --flavor server    # desktop build -> server build
```

| Running build | Archive |
|---|---|
| server | `gleann-sound-server-<tag>-<os>-<arch>` (on Linux with speaker names) |
| desktop | `gleann-plugin-sound-<tag>-<os>-<arch>` |
| desktop with speaker names (Linux) | `gleann-plugin-sound-onnx-<tag>-linux-<arch>` |

The desktop build kept the archive names it had before there was a server build, so binaries of 1.5 and
earlier (flavours `stub`, `whisper`, `whisper-onnx`) still find a build with dictation: the desktop build is
published under the `stub` name too, and the one with speaker names under `whisper-onnx`.
The `gleann-asr-helper` sidecar follows the binary: a helper of another release, or a missing one, is
replaced by the helper of the new release (Linux; checked against `checksums.txt` like the binary). A helper
built from the source tree (`make asr-helper`) answers `dev` to `gleann-asr-helper version` and is left alone,
as is one named by `GLEANN_ASR_HELPER`. Models, `~/.gleann/sound.json` and enrolled voices are not touched;
restart `plugin-serve` and the dictate daemon afterwards.
`gleann plugin update` keeps the build that is installed: it reads it from `gleann-plugin-sound --version` and
replaces a server build with a server build, and anything else (a desktop build, a binary of 1.5 or earlier) with
a desktop build, preferring one with speaker names. gleann 1.30.2 and earlier always take a desktop build.

## Daemon Management

gleann-plugin-sound can run as a background daemon that starts automatically at login:

```bash
# Install via TUI
gleann-plugin-sound tui → Install → "Start dictate daemon at login"

# Check status (Linux)
systemctl --user status gleann-plugin-sound-dictate.service

# View logs
journalctl --user -u gleann-plugin-sound-dictate.service -f

# Manual control
systemctl --user stop gleann-plugin-sound-dictate.service
systemctl --user start gleann-plugin-sound-dictate.service
systemctl --user restart gleann-plugin-sound-dictate.service
```

| OS | Backend | Service Location |
|----|---------|-----------------|
| Linux | systemd user service | `~/.config/systemd/user/gleann-plugin-sound-dictate.service` |
| macOS | launchd agent | `~/Library/LaunchAgents/com.gleann.sound.dictate.plist` |
| Windows | Scheduled Task | `gleann-plugin-sound-dictate` task |

The daemon reads all settings from `~/.gleann/sound.json` — no command-line flags needed (except `--verbose` for debug logging).

## Configuration

Configuration is stored in `~/.gleann/sound.json` and created by the TUI setup wizard.

```json
{
  "default_model": "/home/user/.gleann/models/whisper-small-Q8_0.gguf",
  "language": "tr",
  "hotkey": "ctrl+shift+space",
  "backend": "tc",
  "audio_source": "mic",
  "refine_model": "",
  "output_dir": "~/transcriptions",
  "models": [
    {
      "name": "whisper-small-q8-gguf",
      "path": "/home/user/.gleann/models/whisper-small-Q8_0.gguf",
      "size": "270 MB",
      "language": "multilingual"
    }
  ],
  "daemon_enabled": true,
  "completed": true
}
```

`language` is a code (`tr`, `pt-br`), several (`tr,en`: heard from the recording), or empty for auto-detect. A model that
types while you speak (Nemotron) and the refine model take one language and hear it themselves when several are given.
Without `hotkey`, dictation uses `ctrl+shift+space`. `output_dir` is where Listen of the TUI saves its transcripts.

Optional `"corrections"` rewrites words the model gets systematically wrong
(names, jargon). Matching is case-insensitive and keeps capitalisation and
punctuation; a key with spaces matches a phrase. It applies to `listen`,
`dictate`, `transcribe` and `plugin-serve`:

```json
"corrections": { "gılan": "gleann", "kal isiyor": "çalışıyor" }
```

**Priority**: CLI flags override config values. If no config exists, hardcoded defaults are used. `"completed"` only tells
the TUI that the setup wizard ran; the settings apply without it.

```bash
# Uses config defaults
gleann-plugin-sound dictate

# Override model from config
gleann-plugin-sound dictate --model /path/to/other-model.gguf

# Override language
gleann-plugin-sound listen --language en
```

### Shell Completions

Install via the TUI installer (Install → Shell completions), or generate them yourself:

```bash
gleann-plugin-sound completion bash > ~/.local/share/bash-completion/completions/gleann-plugin-sound
gleann-plugin-sound completion zsh  > ~/.local/share/zsh/site-functions/_gleann-plugin-sound
gleann-plugin-sound completion fish > ~/.config/fish/completions/gleann-plugin-sound.fish
```

## ONNX Runtime (speaker names)

Speech recognition does not use ONNX Runtime. The onnx builds (`make build-onnx`, `make build-server-onnx`; release asset
`gleann-plugin-sound-onnx-…`) uses it for the voice prints behind [speaker names](#who-is-speaking) and for the
ONNX Silero VAD. No manual setup is needed: the CPU library is downloaded to `~/.gleann/lib/` on first use (or from
the model list in gleann's Web UI).

### Custom Library Path

If you installed ONNX Runtime to a non-standard location, point to it via environment variable or `LD_LIBRARY_PATH`:

```bash
# Direct path to the shared library
export ORT_LIB_PATH=/path/to/libonnxruntime.so

# Or add the directory to LD_LIBRARY_PATH
export LD_LIBRARY_PATH=/path/to/onnxruntime/lib:$LD_LIBRARY_PATH
```

The library discovery order is:
1. `ORT_LIB_PATH` / `ORT_SHARED_LIBRARY_PATH` environment variables
2. `~/.gleann/lib/` (downloaded by the wizard; a library an earlier version installed there with pip is still found)
3. System library paths (`/usr/lib/`, `/usr/local/lib/`)
4. `LD_LIBRARY_PATH` entries
5. Python site-packages

CUDA-capable builds (with `libonnxruntime_providers_cuda.so` alongside) are preferred over CPU-only builds.

## Available models

Every transcription model is run by the `gleann-asr-helper` sidecar: one GGUF file, or the TinyASR language packs.
`gleann-plugin-sound models list` shows what is installed; `models download <name>` fetches one.

| Model (`models download …`) | Size | Notes |
|-------|------|-------|
| `tinyasr-tr-az`, `tinyasr-en-ru-uk`, … (38 packs) | 30–40 MB each | [TinyASR](#tinyasr-language-packs): the default. A pack per group of languages; the fastest, and as accurate as Whisper turbo on Turkish |
| `whisper-tiny-q8-gguf` | 46 MB | Fastest, lowest accuracy |
| `whisper-base-q8-gguf` | 85 MB | Fast, weak on Turkish; the default for a language TinyASR has no pack for |
| `whisper-small-q8-gguf` | 270 MB | Good balance |
| `whisper-medium-q8-gguf` | 832 MB | High quality |
| `whisper-large-v3-turbo-q8-gguf` | 886 MB | Most accurate Whisper; offline use (slower than real time on a laptop CPU) |
| `nemotron-3.5-asr-q8-gguf` | 716 MB | Streaming: words about a second after they are spoken |
| `qwen3-asr-1.7b-q8-gguf` | 2.2 GB | Refiner: re-checks each finished utterance |
| `silero-vad-gguf` | 1.2 MB | Speech detection in the sidecar |
| `silero-vad` | 2 MB | Speech detection on ONNX Runtime (onnx build) |

All but the TinyASR packs know every language at once. Any other GGUF model that
[transcribe.cpp](https://github.com/handy-computer/transcribe.cpp#readme) loads works too: give its path with `--model`.

### TinyASR language packs

[TinyASR](https://github.com/dkaraush/tinyasr) (Telegram, Apache-2.0) comes as 38 packs of 30–40 MB for 75 languages.
Download the packs of the languages you need; together they are **one model**, the directory `~/.gleann/models/tinyasr`:

```bash
gleann-plugin-sound models list | grep tinyasr
gleann-plugin-sound models download tinyasr-tr-az tinyasr-en-ru-uk
gleann-plugin-sound transcribe -f meeting.mp3 --model ~/.gleann/models/tinyasr --language tr
```

- Nobody chooses a pack: the language of a recording picks the pack that has it, and with `--language auto` the
  language is heard first, among those of the installed packs. A language without an installed pack is an error that
  names the pack to download. A pack downloaded while the plugin runs is found by the next request.
- A recording without a given language that is in none of the installed languages ends with an error that names the pack
  to download; otherwise a French talk would come out as fluent nonsense in Turkish or English. The first 30 seconds of
  sound decide. In a very noisy recording the language may not be sure enough for that, and it is transcribed in the
  closest installed language: give `--language` when you know it.
- **It is the default.** `models download --default` fetches the packs of your language and of English. Your language is
  `language` in `sound.json`, else `audio_language` in gleann's configuration, else that of the system; for a language
  without a pack it fetches Whisper base. When no model is configured, the installed packs are used; an installation
  that has only Whisper base goes on using that.
- The first pack also brings the two small files all packs need (`silero_vad.onnx.gz`, `tinylid.bin.gz`).
- The Setup screen offers the packs of your language and English; `models list` and the model catalog in gleann's web
  UI have all of them.
- Turkish, on a laptop CPU, with speaker names (word errors on six 3-minute recordings / one of 14 minutes, both
  FLEURS; time for the 14 minutes):

  | Model | Word errors | Time |
  |---|---|---|
  | TinyASR `tr-az` | 11.9 % / 9.5 % | 38 s |
  | Qwen3-ASR 1.7B | 13.0 % / 12.6 % | 503 s |
  | Whisper small | 19.1 % / 17.9 % | 254 s |
  | Whisper base | 33.9 % / 31.9 % | 115 s |

- Live text comes while somebody speaks when the language is given (see [Live Streaming](#live-streaming)); without one
  it comes after each pause, as with Whisper. Measured on the six recordings above through `/live`:
  a word shows 0.2 s after it is spoken (typical), the final text has 11.6 % word errors, and one session takes about
  0.4 CPU cores. The provisional words are often rewritten before they settle.

### Coming from 1.5 or earlier

Versions up to 1.5 also had three engines of their own: whisper.cpp (`ggml-*.bin` files, backend `whisper`), Whisper
on ONNX Runtime (`whisper-*-onnx` directories, backend `onnx`) and Nemotron on ONNX Runtime
(`nemotron-3.5-asr-int4-onnx`, backend `nemotron`). They are gone; the same models run as GGUF in the sidecar.

- Nothing is deleted or rewritten: old model files stay in `~/.gleann/models` and `sound.json` keeps its content.
- Settings that name an old model or backend are mapped when they are read: `ggml-small-q5_1.bin` or
  `whisper-small-onnx` means `whisper-small-q8-gguf`, an English-only model its multilingual size, a `large` model
  `whisper-large-v3-turbo-q8-gguf`, and the int4 Nemotron `nemotron-3.5-asr-q8-gguf`; the backend becomes `tc`. One log
  line says so.
- The replacement is not downloaded for you. Until it is installed, a command that needs the model stops and names
  the download, for example `gleann-plugin-sound models download whisper-small-q8-gguf`. The old ids still work
  there: `models download small` fetches the same file.
- `models list` names the old files that are left; they only take space now and may be deleted.
- `--provider` and `execution_provider` (the ONNX execution provider) are accepted and ignored.
- The sidecar is needed for every local model. `update` to this version brings it along; otherwise
  `gleann-plugin-sound helper install` (Linux x86_64 and arm64, into `~/.gleann/bin`) or `make asr-helper`.

### Pinned and verified downloads

Every model the catalog downloads (`models download`, the Setup screen, `POST /models`) comes from an immutable
revision, not from `main`/`master`: Hugging Face files from a commit, Silero VAD from the `silero-vad` release `v6.3`.
The sha256 of each file is compiled in; the download is hashed while it streams, and a file that does not match is
discarded and reported (file, got, want) instead of being installed.

Files that are already in `~/.gleann/models` are never touched: they are not re-downloaded, deleted or rejected, and
`GLEANN_SILERO_VAD`, model paths in `sound.json` and your own model files work as before.

```bash
gleann-plugin-sound models verify              # every catalog model that is on disk
gleann-plugin-sound models verify whisper-base-q8-gguf silero-vad
```

`models verify` hashes the installed files and prints `ok`, `mismatch` (got and want), `missing` or `unpinned`, or
`older` for a file that is a version the catalog pinned or served before. It is read-only (never deletes or
downloads) and exits with 1 only if a file mismatches.

An `older` file is fine: it is a version that was current when you downloaded it (for example an earlier Silero VAD
release) and it keeps working; nothing needs to be done. Only a `mismatch` means the file is none of the versions the
catalog knows: damaged, edited, or your own model under a catalog name. Then compare it with what you expect; if it is
damaged, move it away and run `models download` again. Nothing ever removes a file for you.

A download goes to a temporary file (`<name>.<random>.tmp`) next to the target and is renamed once its sha256 matches. An
interrupted download leaves that temp file; the next successful download of the same model removes such files after a
day (younger ones are kept, another process may still be writing them).

Silero VAD is pinned to the `silero-vad` release `v6.3`. The catalog used to download `master`, so installs made
earlier hold the v6.2, v6.0/6.1 or v5 file; all three are known and show as `older`. v6.3 keeps the v5 interface the
code uses (512-sample chunks, 64 samples of context, state of 128).

## System Install

### Via TUI (Recommended)

```bash
./build/gleann-plugin-sound tui
# → Select "Install"
```

This will:
- Copy binary to `~/.local/bin/gleann-plugin-sound`
- Install shell completions for bash, zsh, fish
- Setup udev rules and input group for keyboard access
- Optionally install daemon for auto-start at login

### Via Makefile

```bash
# Full install (requires sudo for udev/input group)
make install

# Input group only
make setup-input
```

### Manual Install

```bash
# Copy binary
cp ./build/gleann-plugin-sound ~/.local/bin/

# Ensure ~/.local/bin is in PATH
echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.bashrc
```

## Project Structure

```
gleann-plugin-sound/
├── cmd/
│   ├── gleann-plugin-sound/   # The program: one file per command (transcribe, listen, dictate, serve, speakers …)
│   └── speaker-eval/          # Measures speaker recognition on recorded voices
├── internal/
│   ├── audio/                 # Voice activity detection (Silero, energy)
│   ├── buildinfo/             # How this binary was built
│   ├── capture/               # Microphone and loopback capture, mixing of two sources, WAV recording (desktop build)
│   ├── config/                # Settings, model catalog and downloads
│   ├── core/                  # Interfaces between the parts, backend registry, language choice
│   ├── datadir/               # The ~/.gleann directory
│   ├── evaluate/              # Word and character error rates
│   ├── fsutil/                # Atomic writes and locks for state files
│   ├── hotkey/                # Global hotkeys (evdev on Linux, Carbon on macOS, Win32) (desktop build)
│   ├── httpserver/            # Plugin server: /convert, /live, settings
│   ├── keyboard/              # Types the dictated text (desktop build)
│   ├── ortrt/                 # ONNX Runtime set-up (speaker names, ONNX Silero VAD)
│   ├── pipeline/              # Live and file transcription: utterances, pieces, speakers
│   ├── remote/                # Servers with the OpenAI transcription API
│   ├── selfupdate/            # `update` command
│   ├── speaker/               # Who is talking: voice profiles and diarization
│   ├── systools/              # External programs such as ffmpeg
│   ├── tcasr/                 # transcribe.cpp in a helper process (GGUF models)
│   └── tui/                   # Terminal UI: setup, settings, install
├── native/                    # gleann-asr-helper: the sidecar that runs the models (transcribe.cpp)
├── docs/                      # Benchmark guide and experiment reports
├── scripts/                   # Build and release helpers
└── test/                      # Benchmarks and sample audio
```

## Build Tags

| Tag | Effect |
|-----|--------|
| _(none)_ | The server build: both backends (`tc`, `openai`), files and streams for other programs. Pure Go |
| `desktop` | Adds the commands that use a microphone, hotkeys and the keyboard (`internal/capture`, `internal/hotkey`, `internal/keyboard`). Needs cgo |
| `onnx` | Links ONNX Runtime: speaker names and the ONNX Silero VAD. Needs cgo; combines with `desktop` |

```bash
make build              # go build ...                      -> build/gleann-plugin-sound-server
make build-desktop      # go build -tags desktop ...        -> build/gleann-plugin-sound
make build-onnx         # go build -tags desktop,onnx ...   -> build/gleann-plugin-sound-onnx
make build-server-onnx  # go build -tags onnx ...           -> build/gleann-plugin-sound-server-onnx
make asr-helper         # the sidecar that runs the models (native/asr-helper/build.sh)
```

Release archives: `gleann-sound-server-<tag>-<os>-<arch>` is the server build (Linux with speaker names; macOS
and Windows cross-compiled), `gleann-plugin-sound[-onnx]-<tag>-<os>-<arch>` the desktop build (the same two
archives are also published as `-stub-` and `-whisper-onnx-` for `update` of 1.5 and earlier), with
`gleann-asr-helper-<tag>-linux-<arch>.tar.gz` and a `checksums.txt`; `update` relies on both. A release appears only
when every build succeeded, complete with its checksums.

## Testing

```bash
# Run all tests of both builds (no model and no sidecar needed)
make test

# Tests with coverage report
make test-cover

# Specific packages
go test ./internal/config/ -v
go test ./internal/tui/ -v
go test ./internal/audio/ -v
go test -tags desktop ./internal/hotkey/ -v   # desktop packages need the tag
go test ./internal/pipeline/ -v

# Lint (requires golangci-lint)
make lint

# Hardware diagnostic
./build/gleann-plugin-sound test
```

## Tech Stack

| Component | Library | Purpose |
|-----------|---------|---------|
| Audio Capture | [malgo](https://github.com/gen2brain/malgo) (MiniAudio) | Cross-platform audio (PulseAudio + ALSA + WASAPI + CoreAudio) |
| Transcription | [transcribe.cpp](https://github.com/handy-computer/transcribe.cpp) in the `gleann-asr-helper` sidecar | Local speech-to-text inference (GGUF models, CPU) |
| Speaker names | [ONNX Runtime](https://onnxruntime.ai/) (onnx build) | Voice prints (TitaNet), ONNX Silero VAD |
| Hotkeys | Custom `internal/hotkey` | evdev (Linux), Carbon (macOS), Win32 (Windows) |
| Keystrokes | [robotgo](https://github.com/go-vgo/robotgo) | Simulated keyboard input (X11/WASAPI) |
| CLI | [cobra](https://github.com/spf13/cobra) | Command-line framework |
| TUI | [bubbletea](https://github.com/charmbracelet/bubbletea) + [lipgloss](https://github.com/charmbracelet/lipgloss) | Interactive terminal UI |

## Makefile Targets

| Target | Description |
|--------|-------------|
| `make build` | The server build (pure Go) |
| `make build-desktop` | The desktop build |
| `make build-onnx` | The desktop build with ONNX Runtime (speaker names) |
| `make build-server-onnx` | The server build with ONNX Runtime (speaker names) |
| `make asr-helper` | Build the sidecar that runs the models and install it to `~/.local/bin` |
| `make silero-model` | Download the ONNX Silero VAD into `models/` |
| `make test` | Run all tests, for the server and the desktop build |
| `make test-cover` | Tests with coverage report |
| `make lint` | Run golangci-lint, for the server and the desktop build |
| `make clean` | Remove build artifacts |
| `make install-user` | Build the desktop build with speaker names and the sidecar, install both to `~/.local/bin` |
| `make install` | Build + install to /usr/local/bin + udev + input group (sidecar to `~/.local/bin`) |
| `make setup-input` | Setup udev rules and input group only |
| `make run-dictate` | Build & run dictation mode |
| `make run-listen` | Build & run live streaming mode |
| `make run-transcribe FILE=x` | Build & run file transcription |

## Platform Support

| OS | Audio Backend | Hotkey Backend | Keystroke Backend |
|----|---------------|----------------|-------------------|
| Linux | PulseAudio / ALSA | evdev (X11 + Wayland) | X11 (robotgo) |
| macOS | CoreAudio | Carbon | CGo (Accessibility) |
| Windows | WASAPI | Win32 (RegisterHotKey) | Win32 (SendInput) |

## Troubleshooting

### Daemon crashes on keystroke injection

**Symptom**: `journalctl` shows `Could not open main display` followed by `SIGSEGV`.

**Cause**: The systemd service doesn't have the correct `DISPLAY` and `XAUTHORITY` environment variables.

**Fix**: Re-install the daemon via the TUI (it now captures your session's display variables):
```bash
gleann-plugin-sound tui → Install → "Start dictate daemon at login"
```

Or manually check:
```bash
echo "DISPLAY=$DISPLAY"
echo "XAUTHORITY=$XAUTHORITY"
# Compare with the service file:
cat ~/.config/systemd/user/gleann-plugin-sound-dictate.service
```

### Dictation types nothing, wrong words, or every word twice

Work through these in order:

1. **Is one process running, and is it the one you expect?** Two dictation
   processes (the daemon plus a foreground `dictate`) both hear the hotkey and type
   every word twice. Current versions refuse to start a second one; check with
   `gleann-plugin-sound daemon status` and `pgrep -af "gleann-plugin-sound dictate"`.
2. **Is the right microphone the default?** `gleann-plugin-sound devices` marks the
   default capture device with `[DEFAULT]`. A laptop's digital microphone is far
   noisier than a headset; change the default in the system sound settings.
3. **Does recognition work without the keyboard path?** Run
   `gleann-plugin-sound listen --partials --language tr` and speak. If the text is
   right there, the problem is injection or the hotkey, not recognition.
4. **Is the language set?** With `--language tr` (or `language` in `sound.json`) the
   model is told what to expect; `auto` is less accurate on short phrases.
5. **Watch the log.** `journalctl --user -u gleann-plugin-sound-dictate -f`
   (daemon) or `gleann-plugin-sound dictate --verbose` (foreground) shows each key
   press, each typed chunk and any injection error.
6. **Keystroke injection needs an X11 session** (`DISPLAY` set). Under a pure Wayland
   session, injection into native Wayland windows does not work.
7. **Systematic misrecognitions** (names, jargon) can be fixed with the
   `corrections` map in `sound.json`.

### Repeated/garbled dictation output

**Symptom**: Same text repeats many times (e.g. "bir amca yaparbir amca yapar...") or garbled characters.

**Cause**: a decoder loop: the model gets stuck repeating a token sequence.

**Fix**: This is handled automatically:
- speech is cut into pieces at pauses, so a loop cannot run on over a long recording;
- transcribe.cpp stops a decode that repeats itself, and the text up to there is kept (the log names the piece);
- silent audio is skipped before a model sees it.

If you still see this, set the language instead of auto-detect, or try a larger model
(e.g. `whisper-small-q8-gguf` instead of `whisper-base-q8-gguf`).

### Hallucinations on silence

**Symptom**: The output is "İzlediğiniz için teşekkür ederim" or "Thank you for watching" when no one is speaking.

**Cause**: Well-known hallucination of Whisper models on silence/noise, common across many languages.

**Fix**: Silero VAD decides what is speech before a model sees the audio. Install it
(`gleann-plugin-sound models download silero-vad-gguf`; `models download --default` includes it). Without it a plain
energy detector is used, which lets steady noise through: in a test, 20 s of pink noise gave an invented sentence
with the energy detector and nothing with Silero VAD.

### Hotkey not detected

**Symptom**: `gleann-plugin-sound test` works but daemon doesn't respond to hotkey.

**Fix**: Check if another application captures the same hotkey combo. On Ubuntu, IBus uses `Ctrl+Space` by default:
```bash
gsettings get org.freedesktop.ibus.general.hotkey trigger
# To disable: gsettings set org.freedesktop.ibus.general.hotkey trigger '[]'
```

Consider using a less common hotkey like `F9` or `Ctrl+F9`.

### No keyboard devices found

**Symptom**: `hotkey: cannot open any keyboard device`

**Fix**: Add yourself to the `input` group and re-login:
```bash
sudo usermod -aG input $USER
# Then log out and back in
```

### Audio level too low

**Symptom**: Transcription returns blank/silence.

**Fix**: Check your microphone with `gleann-plugin-sound test` and adjust PulseAudio volume:
```bash
pavucontrol  # GUI
# or
pactl set-source-volume @DEFAULT_SOURCE@ 150%
```

## License

MIT
