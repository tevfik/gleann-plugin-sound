package core

import (
	"fmt"
	"strings"
)

// How file transcription decides who spoke.
const (
	// SpeakerMethodDiarize clusters the voices of the whole file first and
	// names the clusters afterwards (the default).
	SpeakerMethodDiarize = "diarize"
	// SpeakerMethodPerStretch labels every stretch of speech on its own.
	SpeakerMethodPerStretch = "per-stretch"
)

// ParseSpeakerMethod validates a speaker method; an empty value is the default
// (diarize). The error names the accepted values.
func ParseSpeakerMethod(v string) (string, error) {
	switch s := strings.ToLower(strings.TrimSpace(v)); s {
	case "":
		return SpeakerMethodDiarize, nil
	case SpeakerMethodDiarize, SpeakerMethodPerStretch:
		return s, nil
	}
	return "", fmt.Errorf("invalid speaker method %q (use %s or %s)", v, SpeakerMethodDiarize, SpeakerMethodPerStretch)
}
