#!/usr/bin/env bash
# check-avx512.sh FILE...
#
# Fails when any FILE (a binary, a shared library or a static archive)
# contains AVX-512 (zmm) instructions: native code built with them dies with
# SIGILL on most desktop CPUs.
#
# The release job passes the whisper.cpp / ggml static libraries, the native
# code compiled with our CMake flags. The Go binary itself is not a usable
# signal any more: Go 1.26 and later link AVX-512 code into the runtime
# (garbage collector scan, preemption register save) that runs only on CPUs
# that have AVX-512, and the release binaries are stripped, so those
# functions cannot be told apart by name. Functions of the Go runtime
# packages are skipped when a symbol table is present.
set -euo pipefail

[ $# -gt 0 ] || { echo "usage: check-avx512.sh FILE..." >&2; exit 2; }
runtime_re='^<(runtime|internal/runtime/[^.>]+)\.'
status=0

for f in "$@"; do
	hits=$(objdump -d --no-show-raw-insn "$f" \
		| awk '/^[0-9a-f]+ <.*>:$/ { fn = $2 } /%zmm/ { print fn }' \
		| sort | uniq -c | awk '{ print $2, $1 }')
	bad=$(printf '%s\n' "$hits" | grep -vE "$runtime_re" | grep -v '^$' || true)
	if [ -n "$bad" ]; then
		echo "$f: functions with zmm instructions:"
		printf '%s\n' "$bad" | head -20
		echo "::error::$f contains AVX-512 instructions"
		status=1
	else
		echo "$f: no AVX-512 instructions"
	fi
done
exit "$status"
