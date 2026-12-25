package core

import (
	"fmt"
	"log"
	"os"
	"unicode/utf8"
)

// EnvLogText is the debug switch: "1" puts the recognised words into the log.
const EnvLogText = "GLEANN_SOUND_LOG_TEXT"

var logText = os.Getenv(EnvLogText) == "1"

// LogText is what the log may say about text a person has spoken: its length. What people dictate is theirs; the log of a
// device is read by others. With the debug switch it is the text itself, shortened to max characters (0: all of it).
func LogText(text string, max int) string {
	if !logText {
		return fmt.Sprintf("(%d characters)", utf8.RuneCountInString(text))
	}
	if r := []rune(text); max > 0 && len(r) > max {
		text = string(r[:max]) + "…"
	}
	return fmt.Sprintf("%q", text)
}

// AnnounceLogText says at the start that the switch is on.
func AnnounceLogText() {
	if logText {
		log.Printf("WARNING: %s=1: the words people say are written to this log", EnvLogText)
	}
}
