package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// loudLevel is the mean absolute level above which the fake labeler hears Alice.
const loudLevel = 2500

// levelLabeler is a stand-in for the voice-print model: it tells two "voices"
// apart by loudness, and finds the change between them.
type levelLabeler struct{}

func levelName(block []int16) string {
	var sum int
	for _, v := range block {
		if v < 0 {
			v = -v
		}
		sum += int(v)
	}
	if len(block) > 0 && sum/len(block) > loudLevel {
		return "Alice"
	}
	return "Bob"
}

func (levelLabeler) Label(pcm []int16) (string, float64) {
	return levelName(pcm[:min(len(pcm), 8000)]), 0.9
}

func (levelLabeler) Turns(pcm []int16) []core.SpeakerTurn {
	const block = 8000 // 0.5 s
	var turns []core.SpeakerTurn
	for i := 0; i+block <= len(pcm); i += block {
		name := levelName(pcm[i : i+block])
		at := time.Duration(i) * time.Second / 16000
		if n := len(turns); n > 0 && turns[n-1].Name == name {
			continue
		} else if n > 0 {
			turns[n-1].End = at
		}
		turns = append(turns, core.SpeakerTurn{Start: at, Name: name, Score: 0.9})
	}
	if n := len(turns); n > 0 {
		turns[n-1].End = time.Duration(len(pcm)) * time.Second / 16000
	}
	return turns
}

// twoVoices is a second of silence, 4 s of a loud voice and, without a pause,
// 4 s of a quiet one.
func twoVoices() []int16 {
	pcm := make([]int16, 9*16000)
	for i := 16000; i < len(pcm); i++ {
		a := int16(8000)
		if i >= 5*16000 {
			a = 2000
		}
		if i%2 == 0 {
			a = -a
		}
		pcm[i] = a
	}
	return pcm
}

// fakeServer answers with a text that depends on how loud the piece it got is.
func fakeServer(t *testing.T) (*httptest.Server, *int) {
	t.Helper()
	n := new(int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			t.Errorf("multipart: %v", err)
		}
		*n++
		fh := r.MultipartForm.File["file"][0]
		f, _ := fh.Open()
		defer f.Close()
		data, _ := io.ReadAll(f)
		first := int16(binary.LittleEndian.Uint16(data[44+2*8000:]))
		text := "quiet words gılan"
		if first > loudLevel || first < -loudLevel {
			text = "loud words"
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"text": text})
	}))
	t.Cleanup(srv.Close)
	return srv, n
}

func runTranscribe(t *testing.T, srvURL string, extra ...string) []jsonSegment {
	t.Helper()
	return runTranscribeCfg(t, srvURL, nil, extra...)
}

// runTranscribeCfg is runTranscribe with a change to sound.json first.
func runTranscribeCfg(t *testing.T, srvURL string, mod func(*config.Config), extra ...string) []jsonSegment {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_SILERO_VAD", "")
	cfg := &config.Config{Corrections: map[string]string{"gılan": "gleann", "words": "words words"}}
	if mod != nil {
		mod(cfg)
	}
	if err := config.Save(cfg); err != nil {
		t.Fatal(err)
	}
	oldDecode := decodeMedia
	decodeMedia = func(context.Context, string) ([]int16, error) { return twoVoices(), nil }
	t.Cleanup(func() { decodeMedia = oldDecode })

	root := &cobra.Command{Use: "x", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().String("model", "", "")
	root.PersistentFlags().String("backend", "", "")
	root.PersistentFlags().String("remote-url", "", "")
	root.PersistentFlags().String("remote-model", "", "")
	root.AddCommand(newTranscribeCmd())

	out := filepath.Join(t.TempDir(), "out.jsonl")
	args := append([]string{"transcribe", "--backend", "openai", "--remote-url", srvURL, "--remote-model", "m",
		"--refine-model", "off", "-f", "talk.wav", "-o", out}, extra...)
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var segs []jsonSegment
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var s jsonSegment
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		segs = append(segs, s)
	}
	return segs
}

func withLabeler(t *testing.T, l core.SpeakerLabeler) {
	t.Helper()
	old := speakerLabelerFor
	speakerLabelerFor = func(force bool) (core.SpeakerLabeler, func(), error) {
		if l == nil && !force {
			return nil, func() {}, nil
		}
		return l, func() {}, nil
	}
	t.Cleanup(func() { speakerLabelerFor = old })
}

func TestTranscribeRemoteNamesSpeakersAndSplitsAtTheChange(t *testing.T) {
	srv, requests := fakeServer(t)
	withLabeler(t, levelLabeler{})
	segs := runTranscribe(t, srv.URL)
	if len(segs) != 2 {
		t.Fatalf("segments = %+v", segs)
	}
	if segs[0].Speaker != "Alice" || segs[0].Text != "loud words words" || segs[1].Speaker != "Bob" {
		t.Errorf("segments = %+v", segs)
	}
	if segs[1].Text != "quiet words words gleann" {
		t.Errorf("correction not applied: %q", segs[1].Text)
	}
	if segs[0].EndMs > segs[1].StartMs+1 || segs[1].StartMs < 4000 || segs[1].StartMs > 6000 {
		t.Errorf("split time: %+v", segs)
	}
	if *requests != 2 {
		t.Errorf("%d requests, want one per turn", *requests)
	}
}

func TestTranscribeRemoteSpeakersFalseGivesNoNames(t *testing.T) {
	srv, _ := fakeServer(t)
	withLabeler(t, levelLabeler{}) // would label if asked
	segs := runTranscribe(t, srv.URL, "--speakers=false")
	if len(segs) != 1 {
		t.Fatalf("segments = %+v", segs)
	}
	if segs[0].Speaker != "" {
		t.Errorf("speaker = %q", segs[0].Speaker)
	}
}

// Nobody enrolled and no --speakers: no labeler, one piece, no names.
func TestTranscribeRemoteWithoutEnrolledVoicesIsUnlabelled(t *testing.T) {
	srv, _ := fakeServer(t)
	withLabeler(t, nil)
	segs := runTranscribe(t, srv.URL)
	if len(segs) != 1 || segs[0].Speaker != "" {
		t.Fatalf("segments = %+v", segs)
	}
}

// Names that cannot be had end the run only when --speakers asked for them.
func TestSpeakersThatCannotBeNamed(t *testing.T) {
	broken := errors.New("no ONNX Runtime")
	old := speakerLabelerFor
	speakerLabelerFor = func(bool) (core.SpeakerLabeler, func(), error) { return nil, nil, broken }
	t.Cleanup(func() { speakerLabelerFor = old })
	for args, want := range map[string]error{"": nil, "--speakers=false": nil, "--speakers": broken} {
		cmd := &cobra.Command{}
		cmd.Flags().Bool("speakers", false, "")
		if err := cmd.ParseFlags(strings.Fields(args)); err != nil {
			t.Fatal(err)
		}
		labeler, closeSp, err := speakersFor(cmd)
		if labeler != nil || !errors.Is(err, want) || closeSp == nil {
			t.Errorf("%q: labeler %v, err %v, want %v and a close func", args, labeler, err, want)
		}
	}
	srv, _ := fakeServer(t)
	if segs := runTranscribe(t, srv.URL); len(segs) != 1 || segs[0].Speaker != "" {
		t.Errorf("segments = %+v, want the transcript without names", segs)
	}
}

// --speakers forces a labeler even when nobody is enrolled.
func TestTranscribeRemoteSpeakersFlagForcesNaming(t *testing.T) {
	srv, _ := fakeServer(t)
	withLabeler(t, nil)
	asked := false
	old := speakerLabelerFor
	speakerLabelerFor = func(force bool) (core.SpeakerLabeler, func(), error) {
		asked = force
		return levelLabeler{}, func() {}, nil
	}
	t.Cleanup(func() { speakerLabelerFor = old })
	segs := runTranscribe(t, srv.URL, "--speakers")
	if !asked || len(segs) != 2 || segs[0].Speaker == "" {
		t.Fatalf("force=%v segments = %+v", asked, segs)
	}
}
