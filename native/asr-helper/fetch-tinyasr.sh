#!/usr/bin/env bash
# Fetch the TinyASR source pinned in native/asr-helper/tinyasr.version into <dir> (build.sh does).
# Only the source is fetched: upstream also carries every language pack (1.3 GB), which a build does not need.
# An existing <dir> at the pinned commit is left alone; at another commit it is an error.
#
# Usage: native/asr-helper/fetch-tinyasr.sh <dir>
set -euo pipefail

if [ "$#" -ne 1 ]; then
  echo "usage: $0 <dir>" >&2
  exit 2
fi
dir=$1
# shellcheck source=tinyasr.version
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/tinyasr.version"

if [ -d "$dir" ]; then
  have=$(git -C "$dir" rev-parse HEAD 2>/dev/null || echo unknown)
  if [ "$have" != "$TINYASR_COMMIT" ]; then
    echo "error: $dir is at $have, not at the pinned $TINYASR_COMMIT; remove it and build again" >&2
    exit 1
  fi
  exit 0
fi

mkdir -p "$(dirname "$dir")"
git -c advice.detachedHead=false init --quiet "$dir"
git -C "$dir" remote add origin https://github.com/dkaraush/tinyasr.git
git -C "$dir" sparse-checkout set --no-cone '/*' '!/models/' '!/web/'
if ! git -C "$dir" fetch --quiet --depth 1 --filter=blob:none origin "$TINYASR_COMMIT"; then
  echo "error: could not fetch tinyasr $TINYASR_COMMIT" >&2
  rm -rf "$dir"
  exit 1
fi
git -C "$dir" -c advice.detachedHead=false checkout --quiet FETCH_HEAD
have=$(git -C "$dir" rev-parse HEAD)
if [ "$have" != "$TINYASR_COMMIT" ]; then
  echo "error: tinyasr is $have, expected $TINYASR_COMMIT" >&2
  rm -rf "$dir"
  exit 1
fi
echo "tinyasr $have in $dir"
