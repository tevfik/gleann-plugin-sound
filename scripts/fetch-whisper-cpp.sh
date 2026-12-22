#!/usr/bin/env bash
# Clone the pinned whisper.cpp (native/whisper.cpp.version) into <dir>.
# An existing <dir> is left alone, with a warning when it is another commit.
#
# Usage: fetch-whisper-cpp.sh <dir>
set -euo pipefail

if [ "$#" -ne 1 ]; then
  echo "usage: $0 <dir>" >&2
  exit 2
fi
dir=$1
# shellcheck source=../native/whisper.cpp.version
. "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/native/whisper.cpp.version"

if [ -d "$dir" ]; then
  have=$(git -C "$dir" rev-parse HEAD 2>/dev/null || echo unknown)
  if [ "$have" != "$WHISPER_CPP_COMMIT" ]; then
    echo "warning: $dir is at $have, not at the pinned $WHISPER_CPP_TAG ($WHISPER_CPP_COMMIT)." >&2
    echo "         Remove it and run this again to build the version the releases use." >&2
  fi
  exit 0
fi

git -c advice.detachedHead=false clone --quiet --depth 1 --branch "$WHISPER_CPP_TAG" \
  https://github.com/ggml-org/whisper.cpp.git "$dir"
have=$(git -C "$dir" rev-parse HEAD)
if [ "$have" != "$WHISPER_CPP_COMMIT" ]; then
  echo "error: whisper.cpp $WHISPER_CPP_TAG is $have, expected $WHISPER_CPP_COMMIT" >&2
  rm -rf "$dir"
  exit 1
fi
echo "whisper.cpp $WHISPER_CPP_TAG ($have) in $dir"
