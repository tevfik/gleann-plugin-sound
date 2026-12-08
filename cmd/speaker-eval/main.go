//go:build onnx

// speaker-eval is a development tool: it measures the speaker labelling of
// file transcription (per-stretch and diarization, the production code path)
// on meetings with reference speaker segments. docs/SPEAKER-ID-EXPERIMENTS-2026-12.md
// explains the method and how to fetch the AMI corpus it was run on.
//
//	go run -tags onnx ./cmd/speaker-eval ami -help
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 || os.Args[1] != "ami" {
		fmt.Fprintln(os.Stderr, "usage: speaker-eval ami [flags]   (speaker-eval ami -help lists them)")
		os.Exit(2)
	}
	if err := runAMI(os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "speaker-eval:", err)
		os.Exit(1)
	}
}
