#!/usr/bin/env bash
# Builds gleann-asr-helper against transcribe.cpp and TinyASR and installs it.
#
#   native/asr-helper/build.sh [install-dir]       (default install dir: ~/.local/bin)
#
# TRANSCRIBE_SRC may point at a transcribe.cpp checkout or unpacked sdist;
# otherwise the sdist is fetched from PyPI (transcribe-cpp-native), which avoids
# cloning the large git history. Needs cmake, a C/C++ compiler and libopenblas-dev.
# TINYASR_SRC may point at a TinyASR checkout; otherwise the commit pinned in
# tinyasr.version is fetched. It is a Rust library: cargo is needed (and
# zlib1g-dev, for its gzipped language packs). WITH_TINYASR=0 leaves it out; such
# a helper does not run language packs.
# Works on x86_64 and aarch64 Linux. Set GGML_NATIVE=OFF for a build that runs on
# other CPUs than the one it was built on (what the release workflow does);
# CMAKE_EXTRA adds further cmake flags. HELPER_VERSION is what "gleann-asr-helper
# version" answers: the release workflow sets it to the release (1.2.3); without
# it the helper says "dev", which tells gleann-plugin-sound to leave it alone.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dest="${1:-$HOME/.local/bin}"
cache="${XDG_CACHE_HOME:-$HOME/.cache}/gleann-sound"
src="${TRANSCRIBE_SRC:-$cache/transcribe.cpp}"

if [ ! -f "$src/include/transcribe.h" ]; then
  echo "==> fetching transcribe.cpp source (PyPI sdist) into $src"
  tmp="$(mktemp -d)"
  # Not `pip download`: that builds the sdist's metadata, and the pyproject's
  # build requirements (hatchling) fail on the system pip of Ubuntu 22.04.
  # Only the tarball is needed, so fetch it from the PyPI JSON API, checking
  # the digest PyPI publishes.
  python3 -I - "$tmp/sdist.tar.gz" <<'PY'
import hashlib, json, sys, urllib.request
meta = json.load(urllib.request.urlopen("https://pypi.org/pypi/transcribe-cpp-native/json", timeout=60))
sd = next(u for u in meta["urls"] if u["packagetype"] == "sdist")
data = urllib.request.urlopen(sd["url"], timeout=300).read()
if hashlib.sha256(data).hexdigest() != sd["digests"]["sha256"]:
    sys.exit("transcribe-cpp-native sdist: sha256 mismatch")
open(sys.argv[1], "wb").write(data)
PY
  mkdir -p "$src"
  tar xzf "$tmp/sdist.tar.gz" -C "$src" --strip-components=1
  rm -rf "$tmp"
fi

tiny=()
if [ "${WITH_TINYASR:-1}" != 0 ]; then
  command -v cargo >/dev/null || { echo "error: cargo not found; install Rust, or set WITH_TINYASR=0 to build without TinyASR" >&2; exit 1; }
  ta="${TINYASR_SRC:-$cache/tinyasr}"
  [ -n "${TINYASR_SRC:-}" ] || "$here/fetch-tinyasr.sh" "$ta"
  echo "==> building TinyASR"
  cargo build --quiet --release --offline --features c-api --manifest-path "$ta/Cargo.toml" --target-dir "$ta/target"
  tiny=(-DWITH_TINYASR -I"$ta/include" "$here/tinyasr.c" "$ta/target/release/libtinyasr.a" -Wl,-Bstatic -lz -Wl,-Bdynamic)
else
  tiny=("$here/tinyasr.c")
fi

echo "==> building transcribe.cpp (CPU, native)"
cmake -S "$src" -B "$src/build" -DCMAKE_BUILD_TYPE=Release -DGGML_NATIVE="${GGML_NATIVE:-ON}" -DGGML_BF16=OFF ${CMAKE_EXTRA:-} >/dev/null
cmake --build "$src/build" -j"$(nproc)" --target transcribe >/dev/null

# OpenBLAS is linked statically: the helper only calls cblas_sgemm/sgemv, and a
# shared libopenblas.so.0 is missing on most machines that never installed it.
echo "==> linking gleann-asr-helper"
mkdir -p "$dest"
b="$src/build"
gcc -O2 -Wall -DHELPER_VERSION="\"${HELPER_VERSION:-dev}\"" -I"$src/include" "$here/main.c" -o "$dest/gleann-asr-helper" "${tiny[@]}" \
  "$b/src/libtranscribe.a" "$b/ggml/src/libggml.a" "$b/ggml/src/libggml-cpu.a" "$b/ggml/src/libggml-base.a" \
  -Wl,-Bstatic -lopenblas -Wl,-Bdynamic -lstdc++ -lm -lpthread -fopenmp -ldl
echo "==> installed $dest/gleann-asr-helper"
