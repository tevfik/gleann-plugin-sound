#!/usr/bin/env bash
# Check that <dir> holds exactly the archives of a complete release and write
# <dir>/checksums.txt. `gleann-plugin-sound update` and gleann look the archives
# up by these names.
#
# Usage: release-checksums.sh <dir> <tag>
set -euo pipefail
export LC_ALL=C

if [ "$#" -ne 2 ]; then
  echo "usage: $0 <dir> <tag>" >&2
  exit 2
fi
cd "$1"
tag=$2

expected() {
  local p=gleann-plugin-sound arch
  for arch in linux-amd64 linux-arm64 darwin-arm64; do
    echo "$p-stub-$tag-$arch.tar.gz"
    echo "$p-$tag-$arch.tar.gz"
  done
  echo "$p-stub-$tag-windows-amd64.zip"
  echo "$p-$tag-windows-amd64.zip"
  for arch in linux-amd64 linux-arm64; do
    echo "$p-onnx-$tag-$arch.tar.gz"
    echo "$p-whisper-onnx-$tag-$arch.tar.gz"
    echo "gleann-asr-helper-$tag-$arch.tar.gz"
  done
}

rm -f checksums.txt
if ! diff -u <(expected | sort) <(find . -type f | sed 's|^\./||' | sort) >&2; then
  echo "error: the release is not complete (- missing, + unexpected)" >&2
  exit 1
fi
find . -type f -size -1k | grep . >&2 && { echo "error: empty archive" >&2; exit 1; }
sha256sum -- *.tar.gz *.zip > checksums.txt
cat checksums.txt
