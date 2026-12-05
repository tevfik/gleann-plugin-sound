# Guidelines for coding agents and contributors

## Build and test

- The default build needs no build tags: `go build ./cmd/gleann-plugin-sound`. It is not cgo-free: audio capture and
  keyboard input (malgo, robotgo) need cgo, so keep `CGO_ENABLED=1` and a C toolchain (on Linux the X11 headers; see
  `.github/workflows/ci.yml`). The speech engines are optional and sit behind build tags, each with a stub file for
  the build without it:
  - `-tags onnx` ONNX Runtime backends (Whisper ONNX, Nemotron, Silero VAD, speaker embeddings); needs cgo at build
    time and the ONNX Runtime library at run time (`ORT_LIB_PATH` points to it).
  - `-tags whisper` whisper.cpp backend (cgo, see the Makefile for the flags); `whisper,onnx` together is the full build.
  - Other `//go:build` lines are platform guards (`linux`, `darwin`, `windows`, `unix`).
- Before committing: `gofmt -w`, `go vet ./...` (also with `-tags onnx`), and the linter CI runs
  (`golangci-lint run ./...`). CI tests: `go test -race ./...` and `go test -tags onnx ./internal/onnx/... ./internal/audio/...`.
- Run tests with a throw-away HOME and a memory cap (a test once exhausted a machine; tests must never see the real
  `~/.gleann`):

  ```bash
  HOME=$(mktemp -d) GOMODCACHE=$(go env GOMODCACHE) GOCACHE=$(go env GOCACHE) \
    systemd-run --user --scope -q -p MemoryMax=8G -p MemorySwapMax=0 go test ./...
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
     64 samples of context, state of 128), the Whisper ONNX bundle (`onnx/encoder_model.onnx`, `onnx/decoder_model.onnx`
     without KV cache, `tokenizer.json`), the Nemotron file list, the GGUF names.
   - Run the model-backed tests against the new files and compare with the currently pinned file on the same audio
     (`test/testdata`). The tests read models from `$HOME/.gleann/models`, so build a scratch HOME that holds the
     file under test and run with that HOME:

     | Model | Test | Model location / variable |
     |---|---|---|
     | Silero VAD | `go test -tags onnx -run TestSileroV5 ./internal/audio` | `$HOME/.gleann/models/silero_vad.onnx` (`GLEANN_SILERO_VAD` overrides it for the program, not for the test) |
     | Whisper ggml | `go test -tags whisper -run TestEngine_TranscribeFile_JFK ./internal/whisper` | `WHISPER_MODEL` (default `models/ggml-base.en.bin`) |
     | Nemotron ONNX | `go test -tags onnx ./internal/nemotron` | `NEMOTRON_MODEL_DIR` (default `$HOME/.gleann/models/nemotron-3.5-asr-int4-onnx`) |
     | Nemotron / Qwen3-ASR GGUF | `go test ./internal/tcasr` | `$HOME/.gleann/models/*.gguf`; needs the `gleann-asr-helper` sidecar |
     | Speaker embeddings | `go test -tags onnx ./internal/speaker` | `$HOME/.gleann/models/nemo_en_titanet_small.onnx` |

     `ORT_LIB_PATH` points the onnx tests at an ONNX Runtime library. Write the comparison (transcript or speech
     fraction, old vs new) into the commit message or PR description.
4. Only if the tests pass and the results are equal or better, update the URL revision, `SHA256` and display size in
   one commit `feat(models): update <model> to <revision>`. Add the old sha256 to `previousSHA256` in
   `internal/config/verify.go` (key: the file name, or `bundle-dir/file`), so `models verify` shows installs that keep
   the old file as `older`, not as damaged. Add a CHANGELOG entry: what changed, and that existing installs keep the old
   file until the user deletes it and downloads again.
5. Never change a pin without that test evidence and never update pins automatically (not in CI either). A model whose
   format changed (for example a Silero release with another state layout) needs a code change with its own tests and
   is a separate task.
