package httpserver

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/remote"
)

const testLoud = 2500

func testLevelName(block []int16) string {
	var sum int
	for _, v := range block {
		if v < 0 {
			v = -v
		}
		sum += int(v)
	}
	if len(block) > 0 && sum/len(block) > testLoud {
		return "Alice"
	}
	return "Bob"
}

// testLabeler tells two "voices" apart by loudness and finds the change.
type testLabeler struct{}

func (testLabeler) Label(pcm []int16) (string, float64) {
	return testLevelName(pcm[:min(len(pcm), 8000)]), 0.9
}

func (testLabeler) Turns(pcm []int16) []core.SpeakerTurn {
	const block = 8000
	var turns []core.SpeakerTurn
	for i := 0; i+block <= len(pcm); i += block {
		name := testLevelName(pcm[i : i+block])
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

func twoTestVoices() []int16 {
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

// /convert with the openai backend labels speakers like the refiner path: the
// plugin's labeler names and splits, the server only sees the pieces.
func TestConvertWithTheRemoteEngineNamesSpeakers(t *testing.T) {
	isolateHome(t)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(32 << 20)
		f, _ := r.MultipartForm.File["file"][0].Open()
		defer f.Close()
		data, _ := io.ReadAll(f)
		first := int16(binary.LittleEndian.Uint16(data[44+2*8000:]))
		text := "quiet words gılan"
		if first > testLoud || first < -testLoud {
			text = "loud words"
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"text": text})
	}))
	defer fake.Close()
	factory := func() (core.Transcriber, error) {
		return remote.New(remote.Options{URL: fake.URL, Model: "m"})
	}
	for _, withSpeakers := range []bool{true, false} {
		s := New(factory, "tr", 0)
		s.SetDecoder(func(context.Context, string) ([]int16, error) { return twoTestVoices(), nil })
		s.SetCorrector(core.NewCorrector(map[string]string{"gılan": "gleann", "words": "words words"}))
		if withSpeakers {
			s.SetSpeakers(testLabeler{})
		}
		ts := httptest.NewServer(s.Handler())
		resp := uploadNamed(t, ts.URL, "talk.wav", []byte("not audio, the decoder is replaced"), "")
		var got struct {
			Markdown string
			Segments []struct {
				Start, End float64
				Text       string
				Speaker    string
			}
		}
		err := json.NewDecoder(resp.Body).Decode(&got)
		resp.Body.Close()
		ts.Close()
		s.Close()
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("status %d, %v", resp.StatusCode, err)
		}
		if !withSpeakers {
			if len(got.Segments) != 1 || got.Segments[0].Speaker != "" {
				t.Fatalf("without a labeler: %+v", got.Segments)
			}
			continue
		}
		if len(got.Segments) != 2 {
			t.Fatalf("segments = %+v", got.Segments)
		}
		a, b := got.Segments[0], got.Segments[1]
		if a.Speaker != "Alice" || b.Speaker != "Bob" || a.Text != "loud words words" || b.Text != "quiet words words gleann" {
			t.Errorf("segments = %+v", got.Segments)
		}
		if b.Start < 4 || b.Start > 6 {
			t.Errorf("split at %.2f s", b.Start)
		}
	}
}

// A remote server that stays busy is a temporary state, not a failure of the
// plugin: 503 with the wait that server asked for, whether it is busy when the
// model is looked up or when a piece is sent.
func TestConvertPassesOnABusyRemoteServer(t *testing.T) {
	isolateHome(t)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "17")
		http.Error(w, "busy", http.StatusServiceUnavailable)
	}))
	defer fake.Close()
	for _, model := range []string{"m", ""} {
		s := New(func() (core.Transcriber, error) {
			return remote.New(remote.Options{URL: fake.URL, Model: model, BusyWait: -1})
		}, "tr", 0)
		s.SetDecoder(func(context.Context, string) ([]int16, error) { return twoTestVoices(), nil })
		ts := httptest.NewServer(s.Handler())
		resp := uploadNamed(t, ts.URL, "talk.wav", []byte("x"), "")
		var got struct {
			Error, Code string
			RetryAfter  int `json:"retry_after"`
		}
		err := json.NewDecoder(resp.Body).Decode(&got)
		resp.Body.Close()
		ts.Close()
		s.Close()
		if err != nil || resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") != "17" ||
			got.Code != "remote_busy" || got.RetryAfter != 17 {
			t.Errorf("model %q: status %d, Retry-After %q, body %+v, %v", model, resp.StatusCode, resp.Header.Get("Retry-After"), got, err)
		}
	}
}

// isolateHome keeps a test away from the real ~/.gleann (the VAD loads a
// Silero model from there when it exists).
func isolateHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_SILERO_VAD", "")
}
