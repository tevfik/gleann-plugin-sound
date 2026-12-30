#!/usr/bin/env bash
# Check that <dir> holds exactly the archives of a complete release and write
# <dir>/checksums.txt. `gleann-plugin-sound update` and gleann look the archives
# up by these names.
#
# Usage: release-checksums.sh core|full <dir> <tag>
#   core  the files built on Linux and Windows; the release is published with these
#   full  core plus the macOS files, which are added later
set -euo pipefail
export LC_ALL=C

if [ "$#" -ne 3 ] || { [ "$1" != core ] && [ "$1" != full ]; }; then
  echo "usage: $0 core|full <dir> <tag>" >&2
  exit 2
fi
set_name=$1
cd "$2"
tag=$3

# gleann-plugin-sound-* is the desktop build, without a flavour in the name and
# as -onnx- with speaker names; gleann-sound-server-* is the server build,
# cross-compiled for macOS and so part of the core set. The -stub and
# -whisper-onnx archives are copies of the two desktop builds: the names
# 'update' of 1.5 and earlier looks for (build-native.yml, release.yml).
expected() {
  local p=gleann-plugin-sound arch
  local unix="linux-amd64 linux-arm64"
  if [ "$set_name" = full ]; then unix="$unix darwin-arm64"; fi
  for arch in $unix; do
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
  for arch in linux-amd64 linux-arm64 darwin-arm64; do
    echo "gleann-sound-server-$tag-$arch.tar.gz"
  done
  echo "gleann-sound-server-$tag-windows-amd64.zip"
}

rm -f checksums.txt
if ! diff -u <(expected | sort) <(find . -type f | sed 's|^\./||' | sort) >&2; then
  echo "error: the release is not complete (- missing, + unexpected)" >&2
  exit 1
fi
find . -type f -size -1k | grep . >&2 && { echo "error: empty archive" >&2; exit 1; }
sha256sum -- *.tar.gz *.zip > checksums.txt
cat checksums.txt
