# Guidelines for coding agents and contributors

## Build and test

- Two builds. The default build needs no build tags and no cgo: `CGO_ENABLED=0 go build ./cmd/gleann-plugin-sound`
  is the **server build** (files and streams for other programs; `make build`). It must stay pure Go: nothing it
  compiles may import a cgo package, and CI builds, tests and cross-compiles it with `CGO_ENABLED=0` on a runner
  without the X11 headers. `-tags desktop` is the **desktop build** (`make build-desktop`): the server build plus the
  commands that use a sound device, hotkeys and the keyboard. What only the desktop build has carries
  `//go:build desktop`: the packages `internal/capture`, `internal/hotkey` and `internal/keyboard` (malgo, robotgo:
  cgo, on Linux the X11 headers; see `.github/workflows/ci.yml`) and the command files that use them
  (`cmd/gleann-plugin-sound/desktop_on.go` lists the commands, `desktop_off.go` their stand-ins in the server build).
  A test of desktop code needs the tag too. `internal/buildinfo` says which build is running.
  - No speech engine is linked in: a local model runs in the `gleann-asr-helper` sidecar (`native/asr-helper`, C on
    transcribe.cpp and TinyASR; `make asr-helper`), the `openai` backend asks a server. A release build fetches the helper of its
    own release (`cmd/gleann-plugin-sound/helper.go`); a build from the source tree (`gleann-asr-helper version` says
    `dev`) fetches nothing, so tests and development never reach the network for it.
  - `-tags onnx` adds ONNX Runtime for speaker embeddings and the ONNX Silero VAD (the files without it are the
    stubs) to either build; needs cgo at build time and the ONNX Runtime library at run time (`ORT_LIB_PATH` points
    to it).
  - Other `//go:build` lines are platform guards (`linux`, `darwin`, `windows`, `unix`).
  - Release archive names are a contract with installations in the field (`scripts/release-checksums.sh`):
    `gleann-plugin-sound-*` is the desktop build, because `update` of 1.5 and earlier and gleann up to 1.30.2 choose
    among those names; the server build is `gleann-sound-server-*`, which a newer gleann installs. gleann tells the
    builds apart by the words "server build" in the answer to `--version` (`buildName` in `version.go`).
- Before committing: `gofmt -w`, `go vet ./...` (also with `-tags desktop`, `-tags onnx` and `-tags desktop,onnx`),
  and the linter CI runs, for both builds (`golangci-lint run ./...` and
  `golangci-lint run --build-tags desktop ./...`). CI tests: `CGO_ENABLED=0 go test ./...`,
  `go test -race -tags desktop ./...` and
  `go test -tags desktop,onnx ./internal/audio/... ./internal/speaker/... ./cmd/...`.
- Run tests with a throw-away HOME and a memory cap (a test once exhausted a machine; tests must never see the real
  `~/.gleann`):

  ```bash
  HOME=$(mktemp -d) GOMODCACHE=$(go env GOMODCACHE) GOCACHE=$(go env GOCACHE) \
    systemd-run --user --scope -q -p MemoryMax=8G -p MemorySwapMax=0 go test -tags desktop ./...
  ```

  Evaluate `go env` before HOME is replaced, as above. `systemd-run` exists on Linux only; elsewhere drop it and keep
  the temporary HOME (set `USERPROFILE` too on Windows).
- Tests never use the network or the real `~/.gleann`: use `httptest` servers and `t.Setenv("HOME", t.TempDir())`.
- Commit messages are conventional (`feat:`, `fix:`, `test:`, `docs:`, `refactor:`, `ci:`). Never commit binaries,
  models or downloaded files.

## Model pins and upstream updates

Every download in the catalog (`internal/config`: `config.go`, `pins.go`) is pinned to an immutable revision (a
Hugging Face commit, a GitHub release tag) and has a compiled-in sha256 that `download.go` checks while streaming. Never
use `resolve/main` or `raw/master`; `TestCatalogIsPinned` fails on it. Files already in a user's `~/.gleann/models` are
never deleted, re-downloaded or rejected; `models verify` only reads.

### When asked to check for model updates (or before a release)

1. Run the report (network; passes whatever it finds, fails only if an API is unreachable):

   ```bash
   GLEANN_SOUND_CHECK_UPSTREAM=1 go test ./internal/config -run TestUpstreamModelPins -v
   GLEANN_SOUND_CHECK_UPSTREAM=1 go test -tags onnx ./cmd/gleann-plugin-sound -run TestUpstreamSpeakerPin -v
   ```

   `HF_TOKEN` and `GITHUB_TOKEN` are used if set. Per file the status is `same`, `repo moved, file unchanged`,
   `FILE CHANGED` or `new release`; ONNX Runtime is only reported.
2. `same` or `repo moved, file unchanged`: do nothing. Leave the pin; moving the revision of identical bytes gains
   nothing and only churns the catalog.
3. `FILE CHANGED` or a new release: do not edit the pin yet.
   - Download the new file(s) into a scratch directory outside the repo (never into `~/.gleann/models`) and compute
     the sha256.
   - Check the format is what the code expects: Silero v5 interface (inputs `input`, `state`, `sr`; 512-sample chunks,
     64 samples of context, state of 128), the GGUF names, and that the helper loads the file
     (`gleann-asr-helper caps <file>`).
   - TinyASR: the packs (`tinyASRRev`, `tinyASRPacks`) and the library (`native/asr-helper/tinyasr.version`) move
     together, because a library refuses packs of another format version.
   - Run the model-backed tests against the new files and compare with the currently pinned file on the same audio
     (`test/testdata`). The tests read models from `$HOME/.gleann/models`, so build a scratch HOME that holds the
     file under test and run with that HOME:

     | Model | Test | Model location / variable |
     |---|---|---|
     | Silero VAD | `go test -tags onnx -run TestSileroV5 ./internal/audio` | `$HOME/.gleann/models/silero_vad.onnx` (`GLEANN_SILERO_VAD` overrides it for the program, not for the test) |
     | Whisper / Nemotron / Qwen3-ASR GGUF | `go test ./internal/tcasr` | `$HOME/.gleann/models/*.gguf`; needs the `gleann-asr-helper` sidecar |
     | TinyASR packs | `GLEANN_TEST_TINYASR=<directory of packs> go test ./internal/tcasr` | needs a helper built with TinyASR |
     | Speaker embeddings | `go test -tags onnx ./internal/speaker` | `$HOME/.gleann/models/nemo_en_titanet_small.onnx` |

     `ORT_LIB_PATH` points the onnx tests at an ONNX Runtime library. Write the comparison (transcript or speech
     fraction, old vs new) into the commit message or PR description.
4. Only if the tests pass and the results are equal or better, update the URL revision, `SHA256` and display size in
   one commit `feat(models): update <model> to <revision>`. Add the old sha256 to `previousSHA256` in
   `internal/config/verify.go` (key: the file name), so `models verify` shows installs that keep
   the old file as `older`, not as damaged. Add a CHANGELOG entry: what changed, and that existing installs keep the old
   file until the user deletes it and downloads again.
5. Never change a pin without that test evidence and never update pins automatically (not in CI either). A model whose
   format changed (for example a Silero release with another state layout) needs a code change with its own tests and
   is a separate task.
