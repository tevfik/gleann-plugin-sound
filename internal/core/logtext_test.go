package core

import "testing"

func TestLogText(t *testing.T) {
	defer func(v bool) { logText = v }(logText)
	logText = false
	if got := LogText("Ağrı kesici", 0); got != "(11 characters)" {
		t.Errorf("normal: %s", got)
	}
	logText = true
	if got := LogText("Ağrı kesici", 4); got != `"Ağrı…"` {
		t.Errorf("shortened: %s", got)
	}
	if got := LogText("Ağrı kesici", 0); got != `"Ağrı kesici"` {
		t.Errorf("all: %s", got)
	}
}
