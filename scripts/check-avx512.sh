#!/usr/bin/env bash
# check-avx512.sh BINARY
#
# Fails when BINARY contains AVX-512 (zmm) instructions: a build that uses
# them dies with SIGILL on most desktop CPUs.
#
# Go 1.26 and later link AVX-512 code into the runtime itself (garbage
# collector scan, preemption register save) that runs only on CPUs that have
# AVX-512, so functions of the Go runtime packages are skipped. Any other zmm
# use (whisper.cpp / ggml, other cgo code, other Go packages) fails the check.
set -euo pipefail

bin="${1:?usage: check-avx512.sh BINARY}"
runtime_re='^<(runtime|internal/runtime/[^.>]+)\.'

hits=$(objdump -d --no-show-raw-insn "$bin" \
	| awk '/^[0-9a-f]+ <.*>:$/ { f = $2 } /%zmm/ { print f }' \
	| sort | uniq -c | awk '{ print $2, $1 }')

skipped=$(printf '%s\n' "$hits" | grep -cE "$runtime_re" || true)
bad=$(printf '%s\n' "$hits" | grep -vE "$runtime_re" | grep -v '^$' || true)

echo "Go runtime functions with gated AVX-512 code (skipped): $skipped"
if [ -n "$bad" ]; then
	echo "functions with zmm instructions:"
	printf '%s\n' "$bad" | head -20
	echo "::error::$bin contains AVX-512 instructions"
	exit 1
fi
echo "no AVX-512 instructions outside the Go runtime"
