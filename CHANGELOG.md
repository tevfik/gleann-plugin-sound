# Changelog

## [Unreleased]

## [1.5.3] — 2026-12-31

### Added

- **A server build.** The plugin now comes in two builds. The server build transcribes files and streams for other
  programs (`plugin-serve`, `transcribe`, the live WebSocket) and uses nothing of the machine but its CPU: it is pure
  Go, needs no C compiler to build (`make build`, a plain `go build`) and no sound system or X11 library to run, so it
  starts on a machine without a desktop. The desktop build (`make build-desktop`, build tag `desktop`) is the server
  build plus `listen`, `dictate`, `daemon`, `devices`, `test`, `evaluate` and `speakers record`. In the server build
  these commands are still listed and name the build that has them; its terminal UI leaves out dictation, the hotkey,
  the audio source, the input group and the dictate daemon.
  - Releases: `gleann-sound-server-<tag>-<os>-<arch>` is the server build (Linux x86_64 and arm64 with speaker names;
    macOS arm64 and Windows cross-compiled, so they do not wait for a macOS runner). The desktop build keeps its
    archive names (`gleann-plugin-sound-<tag>-…`, `-onnx-` with speaker names), so every installation made so far,
    and gleann up to 1.30.2, keeps getting a build with dictation. A newer gleann installs the server build and, on
    `gleann plugin update`, keeps whichever build is installed; it reads that from `--version`, which now names
    the build too.
  - `gleann-plugin-sound update --flavor desktop` turns a server build into the desktop build, `--flavor server` the
    other way; without the flag `update` stays with the running build. `version` names the build
    (`… (server build, speaker names)`).
  - From source the default changed: `go build ./cmd/gleann-plugin-sound` and `make build` give the server build
    (`build/gleann-plugin-sound-server`); the build with dictation is `make build-desktop`. `make install` and
    `make install-user` install the desktop build with speaker names, as before.
  - The capture code moved from `internal/audio` to `internal/capture`; `internal/audio` keeps voice activity
    detection.
- **TinyASR.** Telegram's [TinyASR](https://github.com/dkaraush/tinyasr) runs in `gleann-asr-helper` as a model of the
  `tc` backend. It comes as 38 language packs of 30-40 MB for 75 languages, all in the catalog
  (`models download tinyasr-tr-az`, gleann's web UI, the Setup screen for your language). The installed packs are one
  model, the directory `~/.gleann/models/tinyasr`: the language of a recording, given or heard, picks the pack. On
  Turkish it made 9.5 % word errors on a 14 minute recording in 38 s on a laptop CPU, with speaker names; Whisper base
  made 31.9 % in 115 s.
- **A recording in a language without a pack is not made up.** Without a given language TinyASR chose the closest of the
  installed ones, so a Spanish talk came out as English that nobody said. Such a file now ends with an error that names
  the language and the pack to download (`models download tinyasr-en-es-it-pt`), and gleann sends it again with a later
  sync. Pieces of a live session are transcribed as before.
- **TinyASR writes while somebody speaks.** In a live session with one given language (`/live?lang=tr`, `listen`,
  `dictate`) the words show as provisional text while they are spoken and are final when the sentence ends; until now
  they came after the pause. On 17 minutes of read Turkish
  a word shows 0.2 s after it is spoken instead of 5 s, with the same accuracy (11.6 % word errors, 11.4 % before), for
  0.4 CPU cores a session instead of 0.05. Each session has a helper process of its own. Without a language, with several,
  or with an older helper the text comes after each pause as before. `/live` answers 400 for a `lang` the model does not
  have.
- **OpenAI's transcription endpoint.** `plugin-serve` answers `POST /v1/audio/transcriptions` and `GET /v1/models`, so
  programs that can name a server for OpenAI's API transcribe on this machine with the model, limits and speaker names of
  `/convert`: as `json`, `text`, `srt`, `vtt` or `verbose_json`. The `openai` backend of another gleann-plugin-sound can
  use it too.
- **`tc` runs any transcribe.cpp model.** The backend asks `gleann-asr-helper` what a GGUF model can do: one that
  streams (Nemotron) works as before, every other one (Whisper, Qwen3-ASR, ...) gets the audio in pieces cut at pauses,
  the way the `openai` backend sends them to a server: files with speaker names and corrections, live text after each
  pause, the language per request, a candidate list decided once. Whisper tiny, base, small, medium and
  large-v3-turbo are in the catalog as GGUF (`whisper-base-q8-gguf`, ...).
- **Silero VAD in the helper.** `gleann-asr-helper vad <model>` runs Silero VAD (GGUF, `models download
  silero-vad-gguf`, 1.2 MB), so voice activity detection no longer needs ONNX Runtime: a build without it used the
  energy detector, which found no speech at all in a quiet recording. When the model is installed it is used first;
  Silero on ONNX Runtime stays as the second choice.
- `gleann-asr-helper`: `caps <model>` reports what a model can do; `'U'` transcribes a piece in a language given with
  it; an offline answer names the language the model heard. The ready line carries `"proto":2`; the plugin sends `'U'`
  only to a helper that says so, so an older helper keeps working with the language it was started with.

- **The helper installs itself.** `gleann-plugin-sound helper install` downloads the `gleann-asr-helper` of this
  release into `~/.gleann/bin`, checked against the release's `checksums.txt`; `install`, `update` (through
  `install --refresh`, so also when a 1.5 binary updates) and `models download --default` do the same when the helper
  is missing or belongs to another release. The helper answers `gleann-asr-helper version`: a release build names its
  release, a build from the source tree says `dev` and is never replaced, nor is one named by `GLEANN_ASR_HELPER`.
  `gleann-plugin-sound helper` shows which helper is used. Linux x86_64 and arm64; a build from the source tree
  fetches nothing by itself.
- `gleann-plugin-sound uninstall` takes the plugin out of gleann's `plugins.json`; other plugins keep their entries. The
  Install screen has "Register with gleann", the Uninstall screen the entry in `plugins.json` and the background plugin
  server.
- The language setting takes several languages (`tr,en`), `auto` and any valid code (`yue`, `pt-br`), in the TUI and in
  gleann's Web UI. Nemotron and the refine model, which take one language, hear it themselves when several are given.

### Removed

- **Three engines: whisper.cpp (`whisper`), Whisper on ONNX Runtime (`onnx`) and Nemotron on ONNX Runtime
  (`nemotron`).** Two backends remain: `tc`, which runs a GGUF model on this machine in `gleann-asr-helper`, and
  `openai`, a server you run. The same models are there as GGUF; on 60 FLEURS Turkish clips Whisper base made 32.7 %
  word errors through the helper against 35.2 % through whisper.cpp, at the same speed. What this means for an
  installation of 1.5 or earlier:
  - **Local transcription needs `gleann-asr-helper`.** `update` brings it along, `gleann-plugin-sound helper install`
    fetches it, `make asr-helper` builds it (Linux x86_64 and arm64). On macOS and Windows there is no helper yet: only the `openai` backend works there.
  - Nothing is deleted or rewritten. Settings that name an old model or backend are mapped when they are read
    (`ggml-small-q5_1.bin` and `whisper-small-onnx` mean `whisper-small-q8-gguf`, an English-only model its
    multilingual size, a large model `whisper-large-v3-turbo-q8-gguf`, the int4 Nemotron `nemotron-3.5-asr-q8-gguf`;
    the backend becomes `tc`), with one log line. The replacement is not downloaded for you: until it is installed a
    command that needs the model stops and names the download (`models download whisper-small-q8-gguf`; the old ids
    such as `small` name the same file). `models list` shows the old files that are left and may be deleted.
  - `--provider` and `execution_provider` are accepted and ignored; the setup wizard no longer asks for an execution
    provider or offers to install a GPU ONNX Runtime with pip.
  - The phrase filter of the whisper.cpp engine (it dropped a segment that contained, for example, "teşekkür ederim")
    is gone with it. What keeps noise from becoming invented sentences is Silero VAD in front of the model
    (`models download silero-vad-gguf`, part of `--default`).
  - The sliding-window live pipeline and the batch mode of `dictate`, which only these engines used, are gone with
    them: `listen` and `dictate` run on the live path both backends have.
  - `update` of an older `whisper` or `stub` binary gets the desktop build, of a `whisper-onnx` binary the desktop
    build with speaker names: both are published under the old names too.
  - Makefile: `whisper-setup`, `whisper-model`, `whisper-build`, `test-whisper`, `onnx-model`, `build-all`,
    `build-stub`, `run-dictate-onnx` and `run-dictate-nemotron` are gone; `make install-user` builds and installs
    the desktop build with speaker names and the helper. `test/benchmark.sh` and
    `test/benchmark_asr.go`, which measured the ONNX Nemotron engine, are removed.

### Changed

- **TinyASR is the default.** On 18 minutes of read Turkish it made 10.6 % word errors against 33.9 % for Whisper base and
  10.7 % for Whisper large-v3-turbo, and it is the fastest of all. `models download --default`, which gleann runs when it
  installs the plugin, fetches the packs of your language and of English (30-40 MB each) and Silero VAD; Whisper base
  (`whisper-base-q8-gguf`, 85 MB, before `ggml-base.bin`) for a language without a pack. With no model configured, the
  installed packs are used. A configured model stays, and an installation that has only Whisper base keeps using it.
- The presets of the setup wizard: *Recommended* is TinyASR for the language you choose, without a refiner; *Words while
  you speak* is what was recommended before, Nemotron with Qwen3-ASR; *Lightweight* is gone. The wizard asks for a
  backend only when a server is set up in Settings.
- `models list` names files of the removed engines that are still in the models directory.
- The menu has the same order as in the other gleann plugins: Serve, Models (new: checks the downloaded files), Setup,
  Settings, Update, Install, Uninstall; dictation comes first in the desktop build. Settings have the same names in every
  screen, and `q` goes back wherever nothing is typed.
- The setup wizard asks for the language first and offers the language packs of it; the system language is no longer
  only Turkish or English. With a server as the backend it asks for no model.
- The server build does not offer settings of dictation and `listen`, in the TUI or over `GET /settings`: audio source,
  hotkey, output directory, "only my voice". Values already in `sound.json` stay.
- The default hotkey is `ctrl+shift+space` everywhere; `dictate` without one configured used `ctrl+alt+space` and `test`
  `f9`.

### Fixed

- **Whisper writes the same text for the same recording.** Where it is unsure Whisper draws words at random, so a file
  that was indexed again came out a little different each time. `gleann-asr-helper` fixes the seed now.
- Without a speech model on the machine the error says so and names the download, instead of a path nobody typed. A
  helper that ends while it loads a model, as one from an earlier release does with TinyASR, is named together with the
  command that gets the right one; the message was `EOF`.
- **Missing speaker names no longer cost the transcript.** With enrolled voices `transcribe` and `listen` ended with an
  error, and `plugin-serve` did not start at all, when ONNX Runtime or the voice model was missing and could not be
  downloaded, or when `speakers.json` was damaged. They now log a warning and go on without names; only `--speakers`,
  which asks for them, still ends with the error.
- **Uninstall no longer deletes what is not ours.** "Remove models" deleted the whole `~/.gleann/models` directory, which
  gleann and the document plugin use too. It now removes the files of the plugin's own catalogue and the TinyASR packs,
  and nothing else. The row says what it removes, and the uninstall lists what goes and asks before it begins.
- Install and Uninstall run after the screen has closed, so `sudo` can ask for its password; before, the prompt was lost
  behind the screen. ONNX Runtime is offered only by builds that use it.
- The dictation service keeps `GLEANN_CONFIG_DIR`, so it reads the same settings as the program that installed it.
- **One repeating piece no longer costs a whole recording.** When an offline model (Qwen3-ASR) began to repeat itself
  on a piece, transcribe.cpp stopped the decode and kept the text up to there, but `gleann-asr-helper` reported it as
  an error and the file pass gave up: a 15-minute recording ended as HTTP 500 after ten minutes of work. The helper now
  returns that text with `"cut":"repetition"` (or `"truncated"`), the plugin logs the length of the piece and goes on.
  Needs the helper of this version.
- **Setup writes only what was changed in it.** It wrote its own copy of every value, so a change made meanwhile in the
  Web UI was lost, and an output directory, hotkey or audio source was stored that nobody had chosen. A default model of
  an engine that no longer exists was replaced by any other model without a word; it now stays, and the home screen and
  Setup name its replacement.
- Setup shows failed downloads and stays on the model list; `esc` stops a download; a failed refine model download keeps
  the refine model there was; `esc` leaves a step without the choice the cursor had moved to; choosing another preset
  leaves nothing of the first. A `sound.json` that cannot be read is shown on the home screen, and Setup refuses to start.
- The screens scroll with the cursor and wrap to the width of the terminal. In a terminal of 24 lines the title and the
  first rows were cut off.

## [1.5.2] — 2026-12-25

### Security

- The log no longer contains what people say: recognised, filtered and repeated text and the prompt built from it appear as
  their length ("(23 characters)"), and so does an answer of a remote server or the ASR helper that cannot be read.
  `GLEANN_SOUND_LOG_TEXT=1` puts the words back for debugging; the log says so at the start.

## [1.5.1] — 2026-12-25

### Added

- `/health` has `ready`: `false` while the model does not load or the refiner has given up. After a failed load `model`
  holds the time and the reason (the reason only for callers with access), and the load is tried again by itself.
- `install` and `plugin-serve enable` take `--language`.

### Changed

- `install` and `plugin-serve enable` no longer copy language, model and backend from `sound.json` into the plugin entry
  and the service, where they kept beating the file after you changed it. Only flags you give are stored. **Existing
  entries and services are not changed**: run `gleann-plugin-sound install` and, if you use the service,
  `gleann-plugin-sound plugin-serve enable` once more. `plugin-serve` logs which of its flags differ from the file.
- `transcribe` and `/convert` wait up to 2 minutes for a busy remote server (503, 429) and follow its `Retry-After`; one
  such answer used to fail the whole file. `GLEANN_SOUND_REMOTE_BUSY_WAIT` changes the wait, `0` switches it off. If the
  server stays busy, `/convert` answers 503 with `Retry-After` instead of 500.
- A release no longer waits for the macOS builds. Their files are added to it when a macOS runner was available.

### Removed

- `test/install.sh` and `test/install.ps1`, which had stopped working. Install with `gleann plugin install sound`.

### Fixed

- `default_model`, `backend` and `execution_provider` in `sound.json` apply without `"completed": true`, for example when
  they were saved from gleann's web UI.
- `plugin-serve enable` keeps `GLEANN_CONFIG_DIR` in the systemd unit and the LaunchAgent.
- `/convert` answers with the language whisper detected instead of an empty one or `auto`, and `elapsed_ms.decode` is
  measured with every backend. `elapsed_ms.transcribe` no longer includes the decoding.
- The whisper backend gives back the sample buffer of a long recording (460 MB for two hours) instead of keeping it.
- A `/convert` whose client left ends while another file is transcribed with whisper; it used to wait for that file.
- `/health` no longer waits for `ffmpeg -version` once a minute, which could take longer than gleann waits for the answer.
- `gleann-plugin-sound update` works on Windows; it looked for a `.tar.gz`, but the Windows files are `.zip`.
- `update` refreshes the version and the file types in the `plugins.json` entry. Address, command and token stay as they
  are.
- The setup wizard keeps what it does not offer when you save: the remote (`openai`) backend, a language outside its
  list, and a default model that is your own file. "Save & Exit" used to replace them.
- The setup wizard's default model list marks the current model, and only Enter changes it.
- Paths typed or pasted in the setup wizard may contain spaces and letters such as `é`.
- A hotkey that `dictate` cannot use is refused when you save it, and `dictate --key` always beats `sound.json`.
- The Speakers menu names the problem in a damaged `sound.json` instead of asking for a setup.
- `/live` no longer drops audio after the recognizer has kept the client waiting for a minute.
- `/live` finds the pauses inside long messages; speech in them could be lost or run together.
- When the server stops, open `/live` sessions still get their last words and `done`.
- `/live` answers 503 with `Retry-After` when the remote server is busy, uses the server's language for an empty `lang`,
  and loads no model for a request that is not a WebSocket.
- Ctrl+C during speech no longer loses the last words of `listen` or ends it with an error.
- `listen` with whisper or onnx reports the right end time for each result; it was up to 2 seconds late.
- Times in `listen` stay correct after a week of listening, and `--save-audio` files after 37 hours.
- With a refine model, `dictate` types an utterance that could not be refined in its place, not after all the others.
- Files with a colon in a relative name, such as `10:30.wav`, can be transcribed.
- `evaluate` finds models by file name like the other commands, and counts wrong vowel signs (Hindi, Thai) as errors.
- `speakers test --window` and `speakers enroll --windows` refuse values that made them crash or run forever.
- Voices enrolled with another speaker model no longer give a match score of -2.

## [1.5.0] — 2026-12-23

### Security

- Without an access token every route except `/health` refuses a request whose `Origin` is not a loopback name (403), as
  `/live` already did: a web page could post recordings to `/convert`. Requests without `Origin` (gleann and other
  native clients) are not affected.
- The API key stored in `sound.json` is no longer sent to a different server named by `--remote-url` or
  `GLEANN_SOUND_REMOTE_URL`. Give that server's key in `GLEANN_SOUND_REMOTE_API_KEY`.
- `update` installs nothing when the release has no checksum for the archive; it used to warn and install.
- The HTTP server gives a client 10 s to send its request headers.
- `golang.org/x/image` 0.45.0 (GO-2026-4815); it comes in through the keyboard library.

### Added

- `gleann-plugin-sound deps` says whether ffmpeg is installed and prints the command that installs it on this system
  (`--json` for gleann). `install`, the setup screen and the 503 answer of `/convert` name the same command.

### Changed

- The default speech model is the multilingual `base` instead of the English-only `base.en` (same size). With `base.en`,
  Turkish and other languages came out as invented English sentences. Installations that only have `base.en` keep using
  it until `gleann-plugin-sound models download --default` fetches `base`; a model you chose is not changed.
- Releases are published by one final job, with all archives, `checksums.txt` and the notes of the matching
  `CHANGELOG.md` section, and only when every build succeeded. The names of the archives are unchanged.
- whisper.cpp is pinned to v1.9.6 (tag and commit, in `native/whisper.cpp.version`) for `make whisper-setup`, CI and
  releases, which used to take whatever its main branch held. CI also tests the binding (`make test-whisper`).
- Go toolchain 1.27.5. CI checks for known vulnerabilities with govulncheck and cancels superseded lane runs.
- `make run-dictate-nemotron` takes its model from `NEMOTRON_MODEL` (default: the downloaded one); `test/benchmark.sh`
  and `test/benchmark_asr.go` read `NEMOTRON_DIR` and `NEMOTRON_FP32_DIR`.

### Fixed

- The plugin follows `GLEANN_CONFIG_DIR` like gleann: `install` registers it in the `plugins.json` gleann reads, and
  settings, models and libraries are kept there. Before, it always used `~/.gleann`, so gleann with that variable set
  did not see the plugin. Files that exist only in `~/.gleann` are still found.
- A video without an audio track (a screen recording) and a file that cannot be decoded are answered with 422 instead of
  500. gleann took the 500 for a failing plugin and sent the file again with every sync.
- `/live` sessions start while a `/convert` is running. `/convert` requests waiting for their turn end when their
  client leaves, and the 30 minute limit counts from when a file's transcription starts.
- With a refiner, at most two `/convert` requests hold a decoded recording in memory; the others wait.
- `/convert` never answers 200 with the partial text of a transcription that was cut off.
- Uploads are written once, to the staging directory; the second copy in the temp directory, which could survive a hard
  stop, is gone.
- A `gleann-asr-helper` that hangs no longer blocks refinement and shutdown for good: callers are released when their
  request ends, and a helper that does not answer within 2 minutes plus ten times the audio's length is killed and
  replaced. A caller that gives up does not cost the others the loaded model.
- whisper.cpp inference stops when the request is cancelled or times out, and a request queued across a shutdown gets
  an error instead of a freed model.
- `sound.json` with a syntax error is no longer replaced by an almost empty file when a model is registered or a
  setting is saved: the save is refused with an error that names the problem (`/settings` answers 500 until the file is
  corrected).
- `speakers.json` is written atomically, always with mode 0600, and changed under a lock (`speakers.json.lock`), so
  concurrent enrolments keep every voice and no reader sees a partial file.
- Transcribing a file through a remote server survives a dropped connection, a timeout or a 5xx answer: the piece is
  sent up to two more times. A busy server (503, 429) still follows `GLEANN_SOUND_REMOTE_BUSY_WAIT`.
- Model and ONNX Runtime downloads fail when the server sends nothing for a minute, instead of hanging; downloads
  started through `/models` stop with the server.
- `listen --source both` no longer stretches the audio with inserted silence when the devices deliver in bursts, and
  frames cannot reach the recognizer out of order. A lone source is delayed by about a quarter of a second.
- `listen --save-audio` keeps an existing recording and writes `name-1.wav` next to it, creates the file readable by its
  owner only, and exits with an error when audio is missing from the recording.
- `--piece-max-s` of 6 or less no longer hangs or shreds `/convert` pieces, and cutting a long stretch of speech never
  drops its last moments.
- `install` refuses to replace a `plugins.json` that exists but cannot be read.

## [1.4.2] — 2026-12-13

### Added
- **`/convert` timing breakdown (`elapsed_ms`):** `/convert` JSON responses now include `elapsed_ms` (`total`, `decode`, `transcribe`) to make latency diagnosis straightforward.
- **Optional `mlockall` for `gleann-asr-helper` (`GLEANN_SOUND_MLOCK=1`):** Locks mmapped GGUF weights in RAM on Linux/macOS to prevent page-cache eviction and major page faults under memory pressure (documented alongside expected CPU RTF in `README.md`).

## [1.4.1] — 2026-12-13

### Added

- `listen --save-audio <path.wav>`: crash-safe incremental 16 kHz PCM WAV recording (`audio.IncrementalWAVWriter`) that periodically patches RIFF/data header sizes and syncs to disk without blocking the audio callback.

### Fixed

- `listen --source both`: replaced direct shared-callback capture with a synchronized 16 kHz dual-channel PCM mixer (`audio.DualMixer`) with per-channel RMS normalization and a soft-knee limiter, fixing 2× time-warped interleaved audio and preventing `int16` hard clipping on overlapping peaks.

## [1.4.0] — 2026-12-10

### Added

- `plugin serve` flags `--piece-pause-ms` and `--piece-max-s` (and `Server.SetPieces`) to configure `/convert` speech-piece pause splitting and maximum piece length on the refiner and remote (`openai`) paths (0 keeps the pipeline defaults: 700 ms / 25 s).
- Remote OpenAI-compatible ASR retry on busy responses (`GLEANN_SOUND_REMOTE_BUSY_WAIT`, e.g. `2m`): resends the same multipart body on HTTP `503` and `429` until the server answers or the budget expires, honouring `Retry-After` (capped at 10 s; 500 ms default). Unset or `0` keeps the existing no-retry behaviour.
- File transcription now diarizes before it names: `transcribe`, `/convert` (local refine path and the `openai`
  backend) cluster the voices of the whole recording over sliding 1.5 s windows (centroid-linkage clustering, Viterbi
  smoothing), name the clusters one-to-one after the enrolled voices and call the rest `Speaker A`, `Speaker B`, ….
  On seven AMI meetings (docs/SPEAKER-ID-EXPERIMENTS-2026-12.md) this cut the pooled diarization error from 20-34 %
  to 12 % and the share of non-enrolled speech given an enrolled name from 3-41 % to 1.5 %; short replies inside a
  turn keep the turn's speaker. The score of a named segment is now cluster-to-voice; a diarized segment also
  carries `speaker_fit` in the JSON (`transcribe`, `/convert`), present only with at least two speakers and a window
  centre inside the segment (so not for per-stretch labels or one-speaker files).
- Settings `speaker_method` (`diarize`, default, or `per-stretch`), `speaker_merge_threshold` (0.65) and
  `speaker_min_cluster_s` (60) in the shared settings (TUI, `GET`/`PUT /settings`, `sound.json`), `--speaker-method` on
  `transcribe` and `plugin-serve`, the `speaker_method` field of `/convert` (400 for other values), and a method row
  and a merge threshold row in the TUI Speakers menu.
- `cmd/speaker-eval` (build tag `onnx`), the development tool that scores both methods on AMI meetings.

### Changed

- With the default `speaker_method` a file with enrolled voices no longer gets `?` labels from per-stretch matching,
  and `speaker_threshold` does not apply to it; `--speaker-method per-stretch` (or `speaker_method` in `sound.json`)
  restores the previous behaviour exactly. A recording with one speaker found while voices are enrolled falls back to
  it automatically. Live dictation, `listen` and `/live` are unchanged.

## [v1.3.8] — 2026-12-08

### Added

- The speaker match score. Every labelled segment now carries `speaker_score` (the cosine similarity behind the name,
  two decimals, not a probability) in the JSON of `transcribe`, `listen`, `/convert` and `/live`; a segment labelled
  `?` also carries `speaker_best`, the closest enrolled name. Both are additive; the score is present with enrolled
  voices even when it rounds to 0 and omitted for the unnumbered "Speaker N" names. In a split utterance each
  turn's score is measured on that turn's own audio.
- `speaker_score` (default off) in `sound.json`, in the shared settings (TUI and `GET`/`PUT /settings`) and as
  `--speaker-score` on `transcribe`, `listen` and `plugin-serve` shows the score in text for people: `Alice (0.82)`,
  `? (Bob 0.41)`. It applies to the markdown of `/convert`, the `.txt` output of `listen`, and adds a
  `speaker_label` field to the JSON of `transcribe`, `listen`, `/convert` and `/live`. An explicit flag beats
  `sound.json`; `/convert` (form field or query) and `/live` (query) accept `speaker_score=true|false` per request and
  answer 400 to other values (`1`/`0` and any letter case of `true`/`false` are accepted).
- The TUI Speakers menu has a "Show match score" row with a live preview and a "Transcription match threshold" row
  (`speaker_threshold`, ←/→, enter resets); neither restarts the dictate daemon.

## [v1.3.7] — 2026-12-08

### Changed

- The `openai` backend no longer needs a model name when the server serves exactly one: with `remote_model`,
  `--remote-model` and `GLEANN_SOUND_REMOTE_MODEL` all empty it asks `GET /v1/models` once at load (with the API key,
  10 s limit) and uses that model, logging its name. With none or several models, or when the request fails, the error
  still says how to set the name and now lists the models offered or the cause. A name that is set is used as is and
  no request is made.
- `refine_model` in `sound.json` is no longer used with the `openai` backend (chosen by `--backend openai` or
  `backend` in `sound.json`) in `transcribe`, `listen`, `dictate` and `plugin-serve`, so `--refine-model=off` is not
  needed; an explicit `--refine-model <path>` still wins. Other backends are unchanged. `install` no longer writes
  `--refine-model` into the plugin entry when the backend is `openai`; existing plugin entries need
  `gleann-plugin-sound install` run again.
- A failed engine load in `plugin-serve` (for example a model lookup that times out) is reported for 30 s without
  trying again, so requests fail fast.

## [v1.3.6] — 2026-12-07

### Fixed

- The `openai` (remote server) backend now honours the language of the request. Before, `/convert`'s `language` field,
  `transcribe --language tr,en`, `listen --language` and `/live?lang=` did nothing for it (a single fixed code worked
  only through the server's own setting): a candidate list was dropped and the server's default language was used and
  reported. Now a code (or a name such as `turkish`) is sent per request; `auto` leaves it to the server; a list such
  as `tr,en` is decided once per file or live session by asking the server to detect on the first 30 s of sound
  (`response_format=verbose_json`, speech under 3 s does not decide), then the chosen code is sent for every piece. A
  detected language outside the list, a reply without a language, or a server that refuses `verbose_json` use the
  first candidate (forced, the deciding piece sent again). Plain `json` stays the format of ordinary requests, so
  `json`-only servers keep working. The server's `unsupported_language` (400) is an error naming the language
  (`/convert`: HTTP 400). The `language` of the `/convert` answer is the one used or detected. The whisper backend's
  probability guards cannot apply (servers report none). Any failure of the detection request settles on the first
  candidate after one attempt; the whole utterance (up to 30 s) is sent for a live session's detection; `auto` reports
  an empty language when the server names none; an unsupported language that comes from the plugin's own setting is a
  500, not a 400.
- Speaker naming, the split at speaker changes, corrections and progress now work with the `openai` (remote server)
  backend too. Before, only the `--refine-model` path built them: with `--backend openai` a file or a `/convert`
  upload came back with timed segments but no speakers. `transcribe` and `/convert` now run the same offline
  pipeline as the refine path, with the remote server as the recogniser of each piece; the voice prints stay on this
  machine (TitaNet runs on the client CPU) and the server still only receives short audio pieces. `--speakers` keeps its
  meaning (on once voices are enrolled, `--speakers=false` off, numbering when nobody is enrolled). `listen`,
  `dictate` and `/live` already labelled with any backend and are unchanged. The whisper build (no `onnx` tag) has no
  speaker model, as before.

## [v1.3.5] — 2026-12-07

### Added

- `/convert` accepts an optional multipart form field `language`: a code such as `tr`, a comma list of candidates such
  as `tr,en`, or `auto` for full detection. It beats the server's `--language` / `sound.json` language for that
  request. gleann sends it from its `audio_language` setting.
  - **Only the whisper backend honours it**, because whisper.cpp takes the language per call and nothing shared is
    changed. The tc, openai, nemotron and ONNX backends fix the language when their helper or session starts: they
    ignore the field and keep using the server's language, and so does the refine path (`--refine-model`). The answer's
    `language` is the language actually used (the server's, for those).
  - An English-only whisper model (`*.en.bin`) ignores the field too: it has nothing to choose from.
  - With whisper the codes are checked against whisper's own language list: an unknown one gets HTTP 400, a region form
    such as `pt-br` is read as `pt`. Without a field nothing changes for existing callers.
  - A list runs language detection once, on the 30 seconds that start at the first sound (leading silence is skipped
    by a cheap energy check; the transcription itself is unchanged), picks the most probable candidate and transcribes
    the whole file with it: a file gets one language. The first candidate is used when detection fails, when the
    sound in the clip spans under about 3 seconds from its first to its last loud moment, pauses included (detection
    is skipped), or when the best candidate is not trustworthy: under an absolute probability of 0.1 (over all
    languages, not a share among the candidates) or under half the probability of the most probable language
    overall, which a language outside the list can dominate. List the corpus's majority language first.
- `plugin-serve --refine-idle-exit <duration>` (and `refine_idle_exit` in `sound.json`, also in the settings form) stops
  the `--refine-model` helper after that long without a refinement, which frees all of its memory (the model mapping
  plus what inference allocated and a running helper keeps), and starts it again on the next request, which waits for
  the model to load. Default `0`: the helper stays loaded, as before.
  - A call in progress keeps the helper; the clock starts when the last call ends. Calls that arrive while it is being
    started again share that one start, and a new helper is started only after the stopped one has exited.
  - The stop is not a crash: no restart, no back-off, nothing counted toward `down`. `/health` reports
    `"refiner": "idle"` and stays healthy (`/health` `status` is `ok` in every refiner state; the `refiner` field
    says what refinement can do).
  - A start from idle that fails answers 503 with `Retry-After` and is counted. Further requests are refused at once,
    without loading the model again, until a back-off has run out: 30 s, doubling with every failure in a row, up to
    10 minutes. `/health` reports `"refiner": "idle-failed"` meanwhile (the helper is stopped and the last start
    failed); a start that works clears it. It never counts toward `down`.
  - `refine_idle_exit` / `--refine-idle-exit` must be at least `1m` (a shorter value is refused like any invalid one,
    with a message), or `0` to keep the helper loaded. In `sound.json` a plain number is read as seconds
    (`"refine_idle_exit": 600`); a value that cannot be read is logged instead of the file being silently ignored.
  - Shutdown waits for a start in flight: `Close` ends a model load in progress and returns only after the woken
    helper is gone. On Linux the helper processes also get `PDEATHSIG`, so they die with the plugin if it crashes.
  - While the helper is being woken, a `/live` session's refine worker blocks on the load; utterances beyond the
    refine queue keep their live text.
  - Only the refiner has it. The `tc` backend's batch helper (`/convert` without a refine model) and the per-session
    `/live` helpers are unchanged; `listen` and `dictate` keep their refiner loaded.

### Fixed

- Retry accounting after a helper death (the refiner, also with the idle exit off): the call
  that ran into the death is retried once on the replacement, and a successful retry now counts as a successful call,
  so the failure count starts over at once instead of at a later call; a replacement that dies under the retry counts
  as a failed start (before, it could count as an idle death when the retry ran 30 s or longer). Nothing else about
  restarts, back-off or `down` changed.

## [v1.3.4] — 2026-12-05

### Changed

- Model downloads are pinned and verified. Every catalog URL names an immutable revision (a Hugging Face commit, the
  `silero-vad` release `v6.3`) instead of `main`/`master`, and every file has a compiled-in sha256 that is checked while
  the download streams (each download goes to its own temporary file next to the target). A file that does not match is
  discarded and the error names the file, the sha256 it got and the one it wanted; a bundle stops at the failing file
  (files that verified earlier stay). The Hugging Face pins are the revisions `main` served on 2026-12-05, so those
  files are the bytes earlier downloads got, as far as they did not change upstream before. Silero VAD is the
  exception, see below.
- Files already in `~/.gleann/models` are not touched: nothing is deleted, re-downloaded or rejected, catalog ids,
  file names, directory layout and `GLEANN_SILERO_VAD` are unchanged.
- `models verify [model...]` now hashes installed files against the pins and reports `ok`, `mismatch` (got, want),
  `missing`, `unpinned` or `older` per file; it exits 1 on a mismatch only, and never deletes or downloads anything.
  It used to check only that files exist. `older` is a file the catalog served before (the Silero VAD files of
  `master` from v5.0.1b3 to v6.2.3); it works and needs no action.
- Silero VAD is pinned to `v6.3` (sha256 `f6f4407b...`), the file `master` has served since 2026-11-20 (the commit of the file; the `v6.3` tag and release
  are from 2026-11-23). Before that
  `master` served the v6.2.x file (`1a153a22...`), earlier v6.0/6.1 and v5.x files; installs made then keep their file
  and `models verify` shows it as `older`. v6.3 keeps the v5 interface the code uses; the speech/silence test passes
  with it and with `v5.1.2`. `make silero-model` uses the same pin and checks the hash.
- `onnx-medium` and `onnx-medium.en` are retired: their repositories (`onnx-community/whisper-medium`,
  `whisper-medium.en`) answer HTTP 401, so a download fails with that explanation, and the catalog marks them as
  blocked unless installed. Id, file name and layout are unchanged, an installed copy stays listed and usable
  (`models verify` reports its files as `unpinned`), `models download --all` skips them.

## [v1.3.3] — 2026-12-04

### Fixed

- Release: the AVX-512 check scans the whisper.cpp / ggml static libraries linked into the Linux amd64 whisper
  binaries instead of the stripped Go binary, whose Go 1.26+ runtime carries AVX-512 code that runs only on CPUs that
  have it and cannot be told apart without symbols. v1.3.1 and v1.3.2 have no `whisper` or `whisper-onnx` Linux amd64
  assets; v1.3.3 has them.

## [v1.3.2] — 2026-12-04

### Fixed

- Release: the AVX-512 check of the Linux amd64 whisper binaries skips the Go runtime, which since Go 1.26 contains
  AVX-512 code that runs only on CPUs that have it (`scripts/check-avx512.sh`). The check failed the v1.3.1 whisper
  builds, so v1.3.1 has no `whisper` or `whisper-onnx` Linux amd64 assets. (The v1.3.2 version of the check still
  scanned the stripped binary and failed the same builds; see v1.3.3.)

## [v1.3.1] — 2026-12-04

### Changed

- The minimum Go version is now 1.27 (`go 1.27.0`, `toolchain go1.27.4`). CI and release builds read the version
  from `go.mod`. `go install` needs Go 1.27; with `GOTOOLCHAIN=auto` (the default) an older Go downloads it.
- darwin binaries now need macOS 13 or later (the Go 1.27 minimum).

## [v1.3.0] — 2026-12-03

### Added

- `openai` backend: transcribe through any server that implements OpenAI's `POST /v1/audio/transcriptions`
  (vLLM, Speaches, OpenVINO, OpenAI). Settings `remote_url`, `remote_model` and `remote_api_key` (secret) in
  `sound.json` and the settings form/TUI, env `GLEANN_SOUND_REMOTE_URL`, `_MODEL`, `_API_KEY`, flags
  `--remote-url` and `--remote-model`. VAD, chunking, the duration cap and `/live` endpointing stay in the
  plugin; errors carry the status and a short body excerpt, responses are size-limited and the API key is never
  logged. Redirects are not followed; changing `remote_url` clears the stored key and, over HTTP, needs an access
  token; a failed request loses one utterance, not the `/live` session. See "Remote server" in the README.
- `/live` sends `{"type":"warning"}` when one utterance could not be transcribed.

### Changed

- `sound.json` is written with mode 0600 (it can hold the remote API key).

## [v1.2.3] — 2026-11-29

### Fixed

- the gleann-asr-helper release build works again (v1.2.2 shipped without it): the transcribe.cpp source is fetched
  straight from PyPI instead of through `pip download`, whose build-dependency step failed on Ubuntu 22.04.

## [v1.2.2] — 2026-11-29

### Fixed

- Linux release binaries run on glibc 2.35+ (Ubuntu 22.04/24.04) again; v1.2.1 needed glibc 2.43. The Linux release jobs
  now build on ubuntu-22.04 and fail when any binary or bundled library needs a newer glibc.

## [v1.2.1] — 2026-11-26

### Security

- `/convert` staging moved from the shared `/tmp/gleann-plugin-sound` to a per-user
  `<tmp>/gleann-plugin-sound-<uid>/port-<n>` (user name on Windows). The root and the port dir are
  Lstat-checked before use: a real directory, owned by the current user, no group/other write. If a check
  fails the startup sweep is skipped (logged) and uploads go to a fresh private temp dir. The sweep no longer
  follows symlinks: it deletes only regular files named `upload-*` and never recurses, so another local user
  can no longer plant a symlink that makes the plugin delete files elsewhere.

### Fixed

- `/live`: when the refiner fails for an utterance (sidecar killed or restarting, queue full) the slot is no
  longer silent. The `refined` message is sent with `"refined": false` and the utterance's unrefined live text
  (the full text of the utterance); for multi-speaker utterances the refined parts are sent only when every
  turn was refined, otherwise one whole-utterance `"refined": false` message replaces them. Successful
  refinements now carry `"refined": true`. `refined` messages leave in utterance order (a fallback never
  overtakes an earlier utterance still being refined), and a speaker turn under 0.5 s is merged into its
  neighbour instead of making the utterance unrefined. New `LiveConfig.RefineQueue` (default 16)
  and `LiveConfig.RefineTimeout` (default 10 s per utterance, from when it is queued): a stuck refine call
  releases that utterance with its unrefined live text, later utterances proceed in order, and a late result
  is dropped. Documented in the live protocol comment.
- A sidecar killed while idle no longer ends up permanently `down` without any request failing. Only deaths
  during a call, or before the helper has answered a call and stayed up 30 s, count toward the three-failure
  terminal budget. Idle deaths after a healthy period restart with back-off and are rate limited to 6 per
  hour, after which the refiner goes `down`, so a crash loop is still bounded.
- The ASR refiner's sidecar is now supervised (S2): the existing reaper triggers a background restart with
  exponential back-off (1 s doubling, capped at 60 s), a call that hit the death waits a short window and is
  retried once on the replacement, and after three failed restarts the refiner is `down` and stops spawning.
  Restarts never happen after Shutdown/Close, back-off goroutines exit on Close, and the replaced process is
  always reaped.
- `/health` reports `refiner: "restarting"` while the sidecar is being brought back (besides `up`, `down`, `off`).
- `/convert` answers `503` with `Retry-After` (`code: refiner_unavailable`) while the refiner is restarting or
  down, instead of a `500` or a dead-pipe error; a `down` refiner is refused before the upload is decoded.
- A refiner call whose helper died without a reply could return an empty transcript with no error; it now
  returns an error or the retried answer.
- `Refiner.Refine` no longer silently drops audio shorter than 0.1 s (the pipeline already skips turns under 0.5 s).
- Shutdown now finishes inside the host's stop grace: drain is grace minus 1 s (half of it for graces under 2 s),
  the hard exit fires at the grace instead of 2 s after the host's SIGKILL, and the refiner/engine close is
  bounded to 800 ms; a second release after an abandoned one no longer waits again.
- `GLEANN_PLUGIN_STOP_GRACE` is parsed like the host: a positive Go duration (a bare number or a value under
  1 s is no longer treated differently), default 10 s.
- A wedged refiner no longer blocks `plugin-serve` from returning: its deferred close is bounded like `release()`.
- `/health` reports `refiner: "down"` for a sidecar that died while idle (a reaper goroutine on the process
  clears the liveness flag).
- Lint: removed the unused `blockingEngine.err` test field (staticcheck U1000).

## [v1.2.0] — 2026-11-24

### Security

- Every route except `GET /health` now requires the access token when one is configured: the operator's
  `--token` / `GLEANN_SOUND_TOKEN`, or the token gleann hands over in `GLEANN_PLUGIN_TOKEN` (gleann v1.20.0 and
  later). Either is accepted; comparison is constant-time. A non-loopback `--host` is allowed with a gleann token.
- On a loopback listener a request whose `Host` header is not a loopback name is refused with `403` (DNS rebinding).
- `/convert` rejects media longer than `--max-duration` (default `2h`, env `GLEANN_SOUND_MAX_DURATION`, `0`
  disables) with `413`, checked from the container's declared duration before decoding.
- Decoded audio is capped as well, as a backstop for files that lie about their duration: all decode sites
  (shared `core.DecodeFile`, used by the whisper, ONNX, nemotron, tc engines and the refiner path) stop ffmpeg
  once the output crosses the limit and `/convert` answers `413`. Nothing past the cap is buffered.
- `?token=` is accepted on `/live` only; every other route needs the `Authorization` header.
- The duration probe has its own 30 s timeout (a hung probe answers `422`).

### Fixed

- The ONNX Runtime auto-download uses the official NuGet package (GitHub releases of microsoft/onnxruntime were removed), sha256-verified. Intel macOS has no package and now reports a clear error.
- `gleann-plugin-sound install` refuses to touch a `plugins.json` that is not valid JSON (clear error, non-zero
  exit, file untouched) and writes the registry atomically (temp file + rename, mode kept, symlink followed).
- Without a token, `/live` refuses a WebSocket `Origin` that is not a loopback name (cross-site pages); a
  missing Origin (native clients) is still allowed.
- A hung duration probe (ffprobe or the ffmpeg fallback) now reliably answers 422; a request that ended during
  the probe answers 408.

- A request that presents a valid token is no longer subject to the loopback Host check, so a TLS reverse
  proxy (Caddy, nginx, `tailscale serve`) that forwards its public Host works. The check stays when no token
  is presented. `localhost` is matched case-insensitively and with a trailing dot.
- `Authorization: bearer <token>` (any case of the scheme) is accepted.
- `gleann-plugin-sound install` no longer deletes the `token` field (or any other field it does not know) from
  `~/.gleann/plugins.json`, neither on its own entry nor on other plugins' entries.
- An invalid `GLEANN_SOUND_MAX_DURATION` is reported under that name instead of `--max-duration`.
- The fallback plugin version for builds without a stamped version is `dev` instead of the stale `1.0.0`.

### CI

- ONNX Runtime is fetched from the official NuGet package (GitHub releases of microsoft/onnxruntime are gone), sha256-pinned.

### Docs

- README: gleann keeps one token per plugin and reuses it; how the duration limit, the decode cap and the
  30 minute request deadline interact.

### Behaviour changes

- `/info`, `/settings` and `/models` need the token when one is configured (they were open before).
- A foreign `Host` on a loopback listener gets `403` when no valid token is presented.
- Without a token, `/live` refuses a non-loopback browser `Origin` (403).
- `?token=` works only on `/live`; on any other route it is ignored and the request gets `401`.
- Decoded audio is capped at `--max-duration` (plus one second): over-long input answers `413` even when its
  container declares a shorter duration.
- With a valid token the loopback Host check no longer applies.
- The default duration cap is 2 h (4 h -> 2 h), to fit the 30 minute request deadline.
- `gleann-plugin-sound update` now treats an unstamped build (`dev`) as unknown version rather than `1.0.0`.
