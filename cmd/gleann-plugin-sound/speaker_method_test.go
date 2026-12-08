package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// diarLevelLabeler labels stretch by stretch like levelLabeler and can also
// diarize a file: every span is one turn of "Carol" (score 0.77, fit 0.5).
type diarLevelLabeler struct {
	levelLabeler
	calls *int
}

func (d diarLevelLabeler) DiarizeFile(_ context.Context, _ []int16, spans [][2]int) ([][]core.SpeakerTurn, error) {
	*d.calls++
	f := 0.5
	out := make([][]core.SpeakerTurn, len(spans))
	for i, sp := range spans {
		out[i] = []core.SpeakerTurn{{End: time.Duration(sp[1]-sp[0]) * time.Second / 16000, Name: "Carol", Score: 0.77, Fit: &f}}
	}
	return out, nil
}

func TestTranscribeSpeakerMethodFlagAndSoundJSON(t *testing.T) {
	perStretch := func(c *config.Config) { c.SpeakerMethod = "per-stretch" }
	cases := []struct {
		name       string
		mod        func(*config.Config)
		extra      []string
		wantDiar   bool
		wantFirst  string
		wantFitSet bool
	}{
		{"default is diarize", nil, nil, true, "Carol", true},
		{"sound.json per-stretch", perStretch, nil, false, "Alice", false},
		{"flag per-stretch", nil, []string{"--speaker-method", "per-stretch"}, false, "Alice", false},
		{"flag diarize beats sound.json", perStretch, []string{"--speaker-method=diarize"}, true, "Carol", true},
		{"flag per-stretch beats sound.json diarize", func(c *config.Config) { c.SpeakerMethod = "diarize" }, []string{"--speaker-method=per-stretch"}, false, "Alice", false},
	}
	for _, c := range cases {
		srv, _ := fakeServer(t)
		calls := 0
		withLabeler(t, diarLevelLabeler{calls: &calls})
		segs := runTranscribeCfg(t, srv.URL, c.mod, c.extra...)
		if (calls == 1) != c.wantDiar || calls > 1 {
			t.Errorf("%s: DiarizeFile called %d times, want diarize=%v", c.name, calls, c.wantDiar)
		}
		if len(segs) == 0 || segs[0].Speaker != c.wantFirst || (segs[0].SpeakerFit != nil) != c.wantFitSet {
			t.Errorf("%s: segments = %+v", c.name, segs)
		}
	}
}

func TestSpeakerMethodForPrecedenceAndValidation(t *testing.T) {
	for _, c := range []struct {
		cfg  string
		args []string
		want string
		bad  string // expected error fragment
	}{
		{"", nil, "diarize", ""},
		{"per-stretch", nil, "per-stretch", ""},
		{"", []string{"--speaker-method=per-stretch"}, "per-stretch", ""},
		{"per-stretch", []string{"--speaker-method=diarize"}, "diarize", ""},
		{"", []string{"--speaker-method=Diarize"}, "diarize", ""},
		{"", []string{"--speaker-method=magic"}, "", "--speaker-method: invalid speaker method"},
		{"magic", nil, "diarize", ""}, // only a warning: it must not block a run
	} {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		if err := config.Save(&config.Config{SpeakerMethod: c.cfg}); err != nil {
			t.Fatal(err)
		}
		cmd := &cobra.Command{Use: "x"}
		addSpeakerMethodFlag(cmd, "")
		if err := cmd.ParseFlags(c.args); err != nil {
			t.Fatal(err)
		}
		got, err := speakerMethodFor(cmd)
		if c.bad != "" {
			if err == nil || !strings.Contains(err.Error(), c.bad) {
				t.Errorf("cfg %q args %v: error = %v, want %q", c.cfg, c.args, err, c.bad)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("cfg %q args %v: %q, %v; want %q", c.cfg, c.args, got, err, c.want)
		}
	}
}
