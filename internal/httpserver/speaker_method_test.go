package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/remote"
)

// diarLabeler names stretches "Stretch" one by one and, when asked to diarize
// the file, turns every span into one turn of "Carol" with a fit.
type diarLabeler struct{ diarized *int }

func (diarLabeler) Label([]int16) (string, float64) { return "Stretch", 0.5 }

func (d diarLabeler) DiarizeFile(_ context.Context, _ []int16, spans [][2]int) ([][]core.SpeakerTurn, error) {
	*d.diarized++
	f := 0.42
	out := make([][]core.SpeakerTurn, len(spans))
	for i, sp := range spans {
		out[i] = []core.SpeakerTurn{{End: time.Duration(sp[1]-sp[0]) * time.Second / 16000, Name: "Carol", Score: 0.77, Fit: &f}}
	}
	return out, nil
}

// convertMethod posts a file with the per-request speaker_method field ("" =
// not sent) to a server whose default method is def.
func convertMethod(t *testing.T, def, field string) (code int, body string, diarized int) {
	t.Helper()
	isolateHome(t)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"text": "hello there"})
	}))
	defer fake.Close()
	s := New(func() (core.Transcriber, error) { return remote.New(remote.Options{URL: fake.URL, Model: "m"}) }, "tr", 0)
	defer s.Close()
	s.SetDecoder(func(context.Context, string) ([]int16, error) { return twoTestVoices(), nil })
	s.SetSpeakers(diarLabeler{&diarized})
	if def != "" {
		s.SetSpeakerMethod(def)
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "talk.wav")
	_, _ = fw.Write([]byte("not audio, the decoder is replaced"))
	if field != "" {
		_ = mw.WriteField("speaker_method", field)
	}
	mw.Close()
	req, _ := http.NewRequest("POST", ts.URL+"/convert", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out bytes.Buffer
	_, _ = out.ReadFrom(resp.Body)
	return resp.StatusCode, out.String(), diarized
}

func TestConvertSpeakerMethodPrecedence(t *testing.T) {
	cases := []struct {
		name, def, field string
		wantDiarize      bool
	}{
		{"nothing set: diarize", "", "", true},
		{"server default per-stretch", core.SpeakerMethodPerStretch, "", false},
		{"request per-stretch beats default diarize", core.SpeakerMethodDiarize, "per-stretch", false},
		{"request diarize beats default per-stretch", core.SpeakerMethodPerStretch, "diarize", true},
		{"request is case-insensitive", "", "Per-Stretch", false},
	}
	for _, c := range cases {
		code, body, diarized := convertMethod(t, c.def, c.field)
		if code != 200 {
			t.Errorf("%s: status %d: %s", c.name, code, body)
			continue
		}
		if (diarized == 1) != c.wantDiarize {
			t.Errorf("%s: DiarizeFile called %d times, want diarize=%v", c.name, diarized, c.wantDiarize)
		}
		var got struct {
			Segments []struct {
				Speaker    string
				SpeakerFit *float64 `json:"speaker_fit"`
			}
		}
		if err := json.Unmarshal([]byte(body), &got); err != nil || len(got.Segments) == 0 {
			t.Errorf("%s: body %s (%v)", c.name, body, err)
			continue
		}
		sg := got.Segments[0]
		if c.wantDiarize && (sg.Speaker != "Carol" || sg.SpeakerFit == nil || *sg.SpeakerFit != 0.42) {
			t.Errorf("%s: diarized segment %+v, want Carol with speaker_fit 0.42", c.name, sg)
		}
		if !c.wantDiarize && (sg.Speaker != "Stretch" || sg.SpeakerFit != nil) {
			t.Errorf("%s: per-stretch segment %+v, want no speaker_fit", c.name, sg)
		}
	}
}

func TestConvertRejectsAnInvalidSpeakerMethod(t *testing.T) {
	code, body, diarized := convertMethod(t, "", "magic")
	if code != http.StatusBadRequest || !strings.Contains(body, "invalid speaker method") || diarized != 0 {
		t.Errorf("status %d, diarized %d: %s", code, diarized, body)
	}
}
