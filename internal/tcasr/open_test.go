//go:build !windows

package tcasr

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann-plugin-sound/internal/audio"
	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/pipeline"
	"github.com/tevfik/gleann-plugin-sound/internal/remote"
)

// protoHelper installs a stand-in sidecar that speaks the helper's protocol:
// this test binary, started through a shell script. kind is what its "caps"
// says ("stream", "offline") or "old" for a helper from before caps and 'U'; "cut" is an offline model
// whose every decode stops early; "packs" is TinyASR, hearing French without a pack for it; "live packs" also streams.
// It returns a model file.
func protoHelper(t *testing.T, kind string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "gleann-asr-helper")
	script := fmt.Sprintf("#!/bin/sh\nTC_FAKE_HELPER='%s' exec %q -test.run=TestFakeHelperProcess -- \"$@\"\n", kind, os.Args[0])
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(HelperEnv, p)
	model := filepath.Join(dir, "m.gguf")
	if err := os.WriteFile(model, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return model
}

// TestFakeHelperProcess is the stand-in sidecar, not a test.
func TestFakeHelperProcess(t *testing.T) {
	kind := os.Getenv("TC_FAKE_HELPER")
	if kind == "" {
		return
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	old := kind == "old"
	if len(args) == 2 && args[0] == "caps" && !old {
		arch := "fake"
		if kind == "packs" || kind == "live packs" {
			arch = archTinyASR
		}
		fmt.Printf("{\"caps\":true,\"proto\":2,\"arch\":%q,\"streaming\":%v,\"live\":%v,\"detect\":true,\"max_audio_ms\":0,\"languages\":[\"tr\",\"en\"]}\n", arch, kind == "stream", kind == "live packs")
		os.Exit(0)
	}
	if len(args) >= 2 && args[0] == "vad" && !old {
		fakeVAD()
	}
	if len(args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: helper stream|offline model.gguf language")
		os.Exit(2)
	}
	if old {
		fmt.Printf("{\"ready\":true,\"mode\":%q}\n", args[0])
	} else {
		fmt.Printf("{\"ready\":true,\"mode\":%q,\"proto\":2}\n", args[0])
	}
	in := bufio.NewReader(os.Stdin)
	for {
		op, err := in.ReadByte()
		if err != nil || op == 'Q' {
			os.Exit(0)
		}
		if args[0] == "stream" && kind == "live packs" {
			fakeSession(in, op)
			continue
		}
		lang := args[2] // the language the helper was started with
		if op == 'U' {
			if old {
				fmt.Println(`{"error":"unknown opcode"}`)
				continue
			}
			l, _ := in.ReadByte()
			b := make([]byte, l)
			_, _ = io.ReadFull(in, b)
			lang = string(b)
		}
		var n uint32
		_ = binary.Read(in, binary.LittleEndian, &n)
		_, _ = io.CopyN(io.Discard, in, int64(n)*2)
		// The text says which opcode and language arrived; the piece is "heard" as English.
		if kind == "cut" { // a decode that began to repeat itself: text up to there, and why it stopped
			fmt.Printf("{\"text\":\"%c %s %d\",\"language\":\"en\",\"cut\":\"repetition\"}\n", op, lang, n)
			continue
		}
		if kind == "packs" && lang == "" { // TinyASR hears a language none of its packs has
			fmt.Printf("{\"text\":\"garbled\",\"language\":\"en\",\"missing\":\"fr\"}\n")
			continue
		}
		fmt.Printf("{\"text\":\"%c %s %d\",\"language\":\"en\"}\n", op, lang, n)
	}
}

// fakeSession answers one request of a TinyASR session: a word that is still
// open for every 'A', the sentence for 'F'.
func fakeSession(in io.Reader, op byte) {
	switch op {
	case 'A':
		var n uint32
		_ = binary.Read(in, binary.LittleEndian, &n)
		_, _ = io.CopyN(io.Discard, in, int64(n)*2)
		fmt.Println(`{"events":[{"type":"partial","open":[{"text":"Good"}],"tail":[{"text":"mor"}]}]}`)
	case 'F':
		fmt.Println(`{"events":[{"type":"eou","at":1.0,"p":0.9},{"type":"commit","words":[{"text":"Good"},{"text":"morning."}]}],"final":true}`)
	default:
		fmt.Println(`{"ok":true}`)
	}
}

// A live session with one language streams when the helper can; without a
// language, or with a helper from before, it works piece by piece.
func TestTinyASRStreamsLiveAudio(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		kind, lang string
		streams    bool
	}{{"live packs", "tr", true}, {"live packs", "tr-TR", true}, {"live packs", "auto", false}, {"live packs", "tr,en", false}, {"packs", "tr", false}} {
		eng, err := Open(protoHelper(t, c.kind))
		if err != nil {
			t.Fatal(err)
		}
		s, err := eng.(core.LanguageLiveTranscriber).NewLiveStreamLang(c.lang)
		if err != nil {
			t.Fatalf("%s %q: %v", c.kind, c.lang, err)
		}
		if _, ok := s.(*tinyStream); ok != c.streams {
			t.Errorf("%s %q: %T, streaming wanted: %v", c.kind, c.lang, s, c.streams)
		}
		for range 2 { // an utterance leaves nothing behind for the next
			if !c.streams {
				break
			}
			if u, err := s.Accept(ctx, make([]int16, 1600)); err != nil || u.Delta != "" || u.Pending != "Good mor" {
				t.Errorf("while speaking: %+v, %v", u, err)
			}
			if u, err := s.Flush(ctx); err != nil || u.Delta != "Good morning." || u.Pending != "" {
				t.Errorf("at the end: %+v, %v", u, err)
			}
			s.Reset()
		}
		_ = s.Close()
		var ule *remote.UnsupportedLanguageError
		if _, err := eng.(core.LanguageLiveTranscriber).NewLiveStreamLang("de"); c.kind == "live packs" && !errors.As(err, &ule) {
			t.Errorf("de: %v, want an UnsupportedLanguageError", err)
		}
		_ = eng.Close()
	}
}

func TestProbe(t *testing.T) {
	model := protoHelper(t, "offline")
	c, known, err := Probe(context.Background(), model)
	if err != nil || !known {
		t.Fatalf("Probe: known=%v err=%v", known, err)
	}
	if c.Streaming || !c.Detect || c.Arch != "fake" || strings.Join(c.Languages, ",") != "tr,en" {
		t.Errorf("caps = %+v", c)
	}
	model = protoHelper(t, "old")
	if _, known, err := Probe(context.Background(), model); err != nil || known {
		t.Errorf("a helper without caps: known=%v err=%v, want unknown and no error", known, err)
	}
}

// The model decides the engine: one that streams gets the streaming engine,
// any other the piece engine; a helper that cannot say only ever ran
// streaming models.
func TestOpenPicksTheEngineTheModelNeeds(t *testing.T) {
	for kind, wantPieces := range map[string]bool{"stream": false, "offline": true, "old": false} {
		eng, err := Open(protoHelper(t, kind))
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		_, pieces := eng.(*remote.Engine)
		if pieces != wantPieces {
			t.Errorf("%s: engine %T, piece engine wanted: %v", kind, eng, wantPieces)
		}
		if err := eng.Close(); err != nil {
			t.Errorf("%s: close: %v", kind, err)
		}
	}
	if _, err := Open(filepath.Join(t.TempDir(), "missing.gguf")); err == nil {
		t.Error("a missing model wants an error")
	}
}

func TestPieceEngineSendsTheLanguageWithEveryPiece(t *testing.T) {
	eng, err := Open(protoHelper(t, "offline"))
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	pcm := make([]int16, core.SampleRate)
	ref := eng.(core.Refiner)
	eng.(interface{ SetLanguage(string) }).SetLanguage("tr")
	if text, err := ref.Refine(context.Background(), pcm); err != nil || text != "U tr 16000" {
		t.Errorf("tr: %q, %v", text, err)
	}
	// "auto" leaves the language to the model: the piece goes without one.
	eng.(interface{ SetLanguage(string) }).SetLanguage("auto")
	if text, err := ref.Refine(context.Background(), pcm); err != nil || text != "U  16000" {
		t.Errorf("auto: %q, %v", text, err)
	}
	// A language the model does not list is refused before the helper runs.
	eng.(interface{ SetLanguage(string) }).SetLanguage("de")
	var ule *remote.UnsupportedLanguageError
	if _, err := ref.Refine(context.Background(), pcm); !errors.As(err, &ule) || ule.Language != "de" {
		t.Errorf("de: %v, want an UnsupportedLanguageError", err)
	}
}

// A recording in a language no TinyASR pack has ends with the pack to get, not
// with a text in another language; a piece of a live session does not, and
// neither does a recording whose language was given.
func TestRecordingInALanguageWithoutAPack(t *testing.T) {
	eng, err := Open(protoHelper(t, "packs"))
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	pcm := append(tone(core.SampleRate, false), tone(5*core.SampleRate, true)...) // the energy VAD calibrates on the calm second
	for i := range pcm {
		pcm[i] *= int16(1 - i%2*2) // a constant level is no sound
	}
	file := func(lang string) (string, error) {
		segs, _, err := eng.(*remote.Engine).TranscribePCMLang(context.Background(), pcm, pipeline.FileConfig{}, lang)
		text := ""
		for _, s := range segs {
			text += s.Text
		}
		return text, err
	}
	var ule *remote.UnsupportedLanguageError
	if _, err := file(""); !errors.As(err, &ule) || !ule.Heard || !strings.Contains(err.Error(), `"fr"`) || !strings.Contains(err.Error(), "models download tinyasr-fr-de") {
		t.Errorf("auto: %v; want French and its pack named", err)
	}
	if text, err := file("tr"); err != nil || !strings.HasPrefix(text, "U tr ") {
		t.Errorf("tr given: %q, %v", text, err)
	}
	if text, err := eng.(core.Refiner).Refine(context.Background(), pcm); err != nil || text != "garbled" {
		t.Errorf("a piece: %q, %v; want what the closest pack made of it", text, err)
	}
}

// A helper from before 'U' must never see it: the bytes that follow would be
// read as opcodes. It gets 'T' and uses the language it was started with.
func TestOldHelperGetsNoPerPieceLanguage(t *testing.T) {
	model := protoHelper(t, "old")
	r, err := NewRefiner(model, "tr")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	text, heard, err := r.RefineLang(context.Background(), make([]int16, 8000), "en")
	if err != nil || text != "T tr 8000" || heard != "en" {
		t.Errorf("RefineLang = %q, %q, %v", text, heard, err)
	}
}

// A decode that stopped early (the model began to repeat itself) is a result:
// the piece keeps its text and the recording goes on. It was an error once,
// and one such piece cost a 15-minute recording after ten minutes of work.
func TestEarlyStoppedDecodeKeepsItsText(t *testing.T) {
	model := protoHelper(t, "cut")
	r, err := NewRefiner(model, "tr")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	text, heard, err := r.RefineLang(context.Background(), make([]int16, 16000), "tr")
	if err != nil || text != "U tr 16000" || heard != "en" {
		t.Fatalf("RefineLang = %q, %q, %v; want the text and no error", text, heard, err)
	}
	if plain, err := r.Refine(context.Background(), make([]int16, 16000)); err != nil || plain != "T tr 16000" {
		t.Fatalf("Refine = %q, %v; want the text and no error", plain, err)
	}
	if got := logged.String(); !strings.Contains(got, "repetition") || !strings.Contains(got, "1.0 s") || strings.Contains(got, text) {
		t.Errorf("log %q: want the reason and the length of the piece, and none of its text", got)
	}
}

// fakeVAD is the stand-in's "vad" mode: a frame of 512 samples is speech
// (0.9) when it holds a loud sample, silence (0.1) otherwise.
func fakeVAD() {
	fmt.Println(`{"ready":true,"mode":"vad","proto":2}`)
	in := bufio.NewReader(os.Stdin)
	var held []int16
	for {
		op, err := in.ReadByte()
		if err != nil || op == 'Q' {
			os.Exit(0)
		}
		if op == 'R' {
			held = nil
			fmt.Println(`{"ok":true}`)
			continue
		}
		var n uint32
		_ = binary.Read(in, binary.LittleEndian, &n)
		pcm := make([]int16, n)
		_ = binary.Read(in, binary.LittleEndian, pcm)
		held = append(held, pcm...)
		var probs []string
		for ; len(held) >= 512; held = held[512:] {
			p := "0.1000"
			for _, s := range held[:512] {
				if s > 1000 {
					p = "0.9000"
				}
			}
			probs = append(probs, p)
		}
		fmt.Printf("{\"probs\":[%s]}\n", strings.Join(probs, ","))
	}
}

func tone(n int, loud bool) []int16 {
	pcm := make([]int16, n)
	if loud {
		for i := range pcm {
			pcm[i] = 8000
		}
	}
	return pcm
}

func TestVADFollowsTheFramesOfTheHelper(t *testing.T) {
	v, err := NewVAD(protoHelper(t, "offline"))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	// Half a frame decides nothing; the second half completes it.
	if v.IsSpeech(tone(256, true)) {
		t.Error("speech before a frame was complete")
	}
	if !v.IsSpeech(tone(256, true)) {
		t.Error("a loud frame is speech")
	}
	if v.IsSpeech(tone(1024, false)) {
		t.Error("two silent frames end the speech")
	}
	// Reset drops what the helper holds: the half frame fed before it does
	// not complete with the half fed after it.
	v.IsSpeech(tone(256, true))
	v.Reset()
	if v.IsSpeech(tone(256, true)) {
		t.Error("Reset kept half a frame")
	}
}

// A detector must always answer: when the helper is gone the energy detector
// takes over, and nothing blocks or panics.
func TestVADOutlivesItsHelper(t *testing.T) {
	v, err := NewVAD(protoHelper(t, "offline"))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	_ = v.h.cmd.Process.Kill()
	<-v.h.done
	for i := 0; i < 3; i++ {
		v.IsSpeech(tone(512, true))
	}
	v.Reset()
	if v.h != nil {
		t.Error("the dead helper is still in use")
	}
}

// audio.OpenVAD prefers Silero in the helper when its model is there, and
// leaves an ONNX model to the ONNX detector.
func TestOpenVADUsesTheHelper(t *testing.T) {
	model := protoHelper(t, "offline")
	t.Setenv("GLEANN_SILERO_VAD", model)
	v, done := audio.OpenVAD()
	defer done()
	if _, ok := v.(*VAD); !ok {
		t.Errorf("OpenVAD gave %T, want the helper's Silero", v)
	}
	t.Setenv("GLEANN_SILERO_VAD", filepath.Join(t.TempDir(), "silero_vad.onnx"))
	if _, _, ok := openVAD(); ok {
		t.Error("an ONNX model is not for the helper")
	}
}
