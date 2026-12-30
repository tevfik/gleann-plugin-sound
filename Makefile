# gleann-plugin-sound Makefile

BINARY     := gleann-plugin-sound
CMD_DIR    := ./cmd/gleann-plugin-sound
BUILD_DIR  := ./build
# The model the run-* helpers use: a GGUF file (see 'gleann-plugin-sound models list').
MODEL ?= $(HOME)/.gleann/models/whisper-base-Q8_0.gguf

# Go toolchain
GO      := go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
LDFLAGS := -s -w -X main.version=$(VERSION)
GOFLAGS := -trimpath -ldflags "$(LDFLAGS)"

.PHONY: asr-helper all build build-desktop build-onnx build-server-onnx clean test test-cover lint run-dictate run-listen run-transcribe silero-model install install-user uninstall setup-input release

# ─── Default ──────────────────────────────────────────────────────────
all: build

# ─── The plugin: server build ────────────────────────────────────────
# Transcribes files and streams for other programs (plugin-serve, transcribe).
# Pure Go: no C compiler, no sound system, no desktop. Speech recognition is
# not linked in: models run in the gleann-asr-helper sidecar (make asr-helper)
# or on a server (the openai backend).
build:
	@echo "==> Building $(BINARY) (server build)..."
	@mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 \
	$(GO) build $(GOFLAGS) -o $(BUILD_DIR)/$(BINARY)-server $(CMD_DIR)
	@echo "==> Done: $(BUILD_DIR)/$(BINARY)-server"

# ─── The plugin: desktop build ───────────────────────────────────────
# The server build plus listen, dictate, daemon, devices, test and evaluate.
# CGO is needed for malgo (audio) and robotgo (keyboard); on Linux also the
# X11 headers (libx11-dev libxtst-dev libxinerama-dev).
build-desktop:
	@echo "==> Building $(BINARY) (desktop build)..."
	@mkdir -p $(BUILD_DIR)
	CGO_ENABLED=1 \
	$(GO) build $(GOFLAGS) -tags desktop -o $(BUILD_DIR)/$(BINARY) $(CMD_DIR)
	@echo "==> Done: $(BUILD_DIR)/$(BINARY)"

# ─── With ONNX Runtime: speaker names ────────────────────────────────
# Requires the ONNX Runtime shared library. Set ORT_LIB_PATH to the directory
# containing libonnxruntime.so if it is not in the default library search path.
# build-onnx is the desktop build with speaker names, build-server-onnx the
# server build with them.
build-onnx:
	@echo "==> Building $(BINARY) (desktop build, speaker names)..."
	@mkdir -p $(BUILD_DIR)
	CGO_ENABLED=1 \
	$(GO) build $(GOFLAGS) -tags desktop,onnx -o $(BUILD_DIR)/$(BINARY)-onnx $(CMD_DIR)
	@echo "==> Done: $(BUILD_DIR)/$(BINARY)-onnx"

build-server-onnx:
	@echo "==> Building $(BINARY) (server build, speaker names)..."
	@mkdir -p $(BUILD_DIR)
	CGO_ENABLED=1 \
	$(GO) build $(GOFLAGS) -tags onnx -o $(BUILD_DIR)/$(BINARY)-server-onnx $(CMD_DIR)
	@echo "==> Done: $(BUILD_DIR)/$(BINARY)-server-onnx"

# ─── Sidecar that runs the models (the tc backend and the refiner) ────
# Builds transcribe.cpp and the helper; see native/asr-helper/build.sh.
asr-helper:
	native/asr-helper/build.sh $(HOME)/.local/bin

# ─── Download Silero VAD ONNX model ──────────────────────────────────
# Downloads the Silero VAD model (~2 MB) for neural speech detection.
# Used by the streaming pipeline to replace energy-based VAD.
SILERO_VAD_URL := https://github.com/snakers4/silero-vad/raw/v6.3/src/silero_vad/data/silero_vad.onnx
SILERO_VAD_SHA256 := f6f4407b41e05e277e7f5cfd9b9ae957b1dfe763c6076a934734c0b448e09b31
SILERO_VAD_PATH := models/silero_vad.onnx
silero-model:
	@mkdir -p models
	@if [ ! -f "$(SILERO_VAD_PATH)" ]; then \
		echo "==> Downloading Silero VAD model..."; \
		curl -L --progress-bar "$(SILERO_VAD_URL)" -o "$(SILERO_VAD_PATH).tmp"; \
		if command -v sha256sum >/dev/null 2>&1; then got=$$(sha256sum "$(SILERO_VAD_PATH).tmp" | cut -d' ' -f1); \
		else got=$$(shasum -a 256 "$(SILERO_VAD_PATH).tmp" | cut -d' ' -f1); fi; \
		if [ "$$got" != "$(SILERO_VAD_SHA256)" ]; then echo "sha256 mismatch for silero_vad.onnx: got $$got, want $(SILERO_VAD_SHA256)"; rm -f "$(SILERO_VAD_PATH).tmp"; exit 1; fi; \
		mv "$(SILERO_VAD_PATH).tmp" "$(SILERO_VAD_PATH)"; \
		echo "==> Silero VAD model saved to $(SILERO_VAD_PATH)"; \
	else \
		echo "    $(SILERO_VAD_PATH) already exists, skipping."; \
	fi

# ─── Tests ────────────────────────────────────────────────────────────
# Both builds: the server build without cgo, then the desktop build.
test:
	CGO_ENABLED=0 $(GO) test ./... -count=1 -timeout 300s
	CGO_ENABLED=1 $(GO) test -tags desktop ./... -count=1 -timeout 300s

# ─── Test with coverage report ────────────────────────────────────────
test-cover:
	$(GO) test -tags desktop ./... -count=1 -timeout 300s -coverprofile=coverage.out -covermode=atomic
	$(GO) tool cover -func=coverage.out
	@echo "==> HTML report: go tool cover -html=coverage.out"

# ─── Lint ─────────────────────────────────────────────────────────────
lint:
	golangci-lint run ./...
	golangci-lint run --build-tags desktop ./...

# ─── Clean ────────────────────────────────────────────────────────────
clean:
	rm -rf $(BUILD_DIR) coverage.out

# ─── Install ──────────────────────────────────────────────────────────
# Installs the desktop build with ONNX Runtime (speaker identification needs
# it) and the sidecar.
# The binary is written to a temp name and renamed so a running dictate
# daemon does not block the upgrade ("text file busy").
INSTALL_DIR  ?= /usr/local/bin
USER_BIN_DIR ?= $(HOME)/.local/bin

# install-user — build and install to ~/.local/bin (no sudo)
install-user: build-onnx asr-helper
	@mkdir -p $(USER_BIN_DIR)
	install -m 0755 $(BUILD_DIR)/$(BINARY)-onnx $(USER_BIN_DIR)/$(BINARY).new
	mv -f $(USER_BIN_DIR)/$(BINARY).new $(USER_BIN_DIR)/$(BINARY)
	@echo "✅ Installed $(BINARY) → $(USER_BIN_DIR)/$(BINARY)"
	@echo "   Make sure $(USER_BIN_DIR) is in your PATH; restart a running 'dictate' to use it."

# install — system-wide (needs sudo): binary to /usr/local/bin plus a udev rule
# so keyboard devices are accessible to logged-in users (via "uaccess" tag).
# The sidecar goes to ~/.local/bin, where the plugin looks for it.
install: build-onnx asr-helper
	@echo "==> Installing $(BINARY) to $(INSTALL_DIR)..."
	sudo install -m 0755 $(BUILD_DIR)/$(BINARY)-onnx $(INSTALL_DIR)/$(BINARY).new
	sudo mv -f $(INSTALL_DIR)/$(BINARY).new $(INSTALL_DIR)/$(BINARY)
	@echo "==> Creating udev rule for input device access..."
	@echo 'KERNEL=="event*", SUBSYSTEM=="input", MODE="0660", GROUP="input", TAG+="uaccess"' \
		| sudo tee /etc/udev/rules.d/99-gleann-plugin-sound-input.rules > /dev/null
	@sudo udevadm control --reload-rules
	@sudo udevadm trigger --subsystem-match=input
	@echo "==> Adding $(USER) to 'input' group..."
	@sudo usermod -aG input $(USER) 2>/dev/null || true
	@echo "✅ Installed $(BINARY) → $(INSTALL_DIR)/$(BINARY)"
	@echo "✅ udev rule created, user '$(USER)' added to 'input' group"
	@echo "NOTE: Log out and back in (or run: sg input -c \"gleann-plugin-sound ...\") to activate."

# uninstall — remove both the user and the system-wide binary
uninstall:
	rm -f $(USER_BIN_DIR)/$(BINARY)
	@if [ -f $(INSTALL_DIR)/$(BINARY) ]; then sudo rm -f $(INSTALL_DIR)/$(BINARY); fi
	@echo "✅ Removed $(BINARY)"

# ─── Setup input group only (no install) ──────────────────────────────
setup-input:
	@echo "==> Setting up input device access..."
	@echo 'KERNEL=="event*", SUBSYSTEM=="input", MODE="0660", GROUP="input", TAG+="uaccess"' \
		| sudo tee /etc/udev/rules.d/99-gleann-plugin-sound-input.rules > /dev/null
	@sudo udevadm control --reload-rules
	@sudo udevadm trigger --subsystem-match=input
	@sudo usermod -aG input $(USER)
	@echo "✓ Done. Log out and back in to activate."

# ─── Quick-run helpers ────────────────────────────────────────────────
run-dictate: build-desktop
	$(BUILD_DIR)/$(BINARY) dictate --key "ctrl+alt+space" --model $(MODEL)

run-listen: build-desktop
	$(BUILD_DIR)/$(BINARY) listen --model $(MODEL)

run-transcribe: build
	$(BUILD_DIR)/$(BINARY)-server transcribe --model $(MODEL) --file $(FILE)

# ─── Release ──────────────────────────────────────────────────────────
release: build-desktop
	@mkdir -p dist
	tar czf dist/$(BINARY)-$(VERSION)-linux-amd64.tar.gz -C $(BUILD_DIR) $(BINARY)
	@echo "📦 Release artifact in dist/"
