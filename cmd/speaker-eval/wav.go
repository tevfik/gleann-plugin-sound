//go:build onnx

package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
)

// readWav reads the samples of a 16 kHz, 16-bit mono PCM wav file.
func readWav(path string) ([]int16, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) < 12 || string(b[:4]) != "RIFF" {
		return nil, fmt.Errorf("%s: not a wav file", path)
	}
	for p := 12; p+8 <= len(b); {
		id, n := string(b[p:p+4]), int(binary.LittleEndian.Uint32(b[p+4:]))
		p += 8
		if id == "data" {
			if p+n > len(b) {
				n = len(b) - p
			}
			out := make([]int16, n/2)
			for i := range out {
				out[i] = int16(binary.LittleEndian.Uint16(b[p+2*i:]))
			}
			return out, nil
		}
		p += n + n&1
	}
	return nil, fmt.Errorf("%s: no data chunk", path)
}

// nopRefiner stands in for the speech recogniser: the evaluation only needs
// the times and speakers of the segments, not their text.
type nopRefiner struct{}

func (nopRefiner) Refine(context.Context, []int16) (string, error) { return "x", nil }
func (nopRefiner) Close() error                                    { return nil }
