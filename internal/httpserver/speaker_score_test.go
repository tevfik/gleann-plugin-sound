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

	"github.com/gorilla/websocket"
	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/remote"
)

// unmatchedLabeler hears nobody enrolled, its closest voice being Savaş at
// 0.414; matchedLabeler hears Tevfik at 0.8249.
type fixedLabeler struct{ m core.SpeakerMatch }

func (f fixedLabeler) Label([]int16) (string, float64)       { return f.m.Name, f.m.Score }
func (f fixedLabeler) LabelDetail([]int16) core.SpeakerMatch { return f.m }

var (
	unmatched = fixedLabeler{core.SpeakerMatch{Name: "?", Score: 0.414, Best: "Savaş"}}
	matched   = fixedLabeler{core.SpeakerMatch{Name: "Tevfik", Score: 0.8249}}
)

type convertScore struct {
	Markdown string
	Segments []struct {
		Speaker      string
		SpeakerScore *float64 `json:"speaker_score"`
		SpeakerBest  string   `json:"speaker_best"`
		SpeakerLabel string   `json:"speaker_label"`
	}
}

// convertWith posts a file to a server with the remote engine (one piece, one
// segment) and the given labeler; field and query are the per-request
// speaker_score values ("" = not sent).
func convertWith(t *testing.T, l core.SpeakerLabeler, serverDefault bool, field, query string) (int, convertScore) {
	t.Helper()
	isolateHome(t)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"text": "hello there"})
	}))
	defer fake.Close()
	s := New(func() (core.Transcriber, error) { return remote.New(remote.Options{URL: fake.URL, Model: "m"}) }, "tr", 0)
	defer s.Close()
	s.SetDecoder(func(context.Context, string) ([]int16, error) { return twoTestVoices(), nil })
	s.SetSpeakers(l)
	s.SetSpeakerScore(serverDefault)
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "talk.wav")
	_, _ = fw.Write([]byte("not audio, the decoder is replaced"))
	if field != "" {
		_ = mw.WriteField("speaker_score", field)
	}
	mw.Close()
	url := ts.URL + "/convert"
	if query != "" {
		url += "?speaker_score=" + query
	}
	req, _ := http.NewRequest("POST", url, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got convertScore
	_ = json.NewDecoder(resp.Body).Decode(&got)
	return resp.StatusCode, got
}

func TestConvertSpeakerScoreFieldsAreAlwaysInTheJSON(t *testing.T) {
	code, got := convertWith(t, unmatched, false, "", "")
	if code != 200 || len(got.Segments) != 1 {
		t.Fatalf("status %d, %+v", code, got)
	}
	sg := got.Segments[0]
	if sg.Speaker != "?" || sc(sg.SpeakerScore) != 0.41 || sg.SpeakerBest != "Savaş" || sg.SpeakerLabel != "" {
		t.Errorf("segment = %+v", sg)
	}
	if !strings.Contains(got.Markdown, "] ?: hello there") {
		t.Errorf("markdown must be unchanged with the option off:\n%s", got.Markdown)
	}
	_, got = convertWith(t, matched, false, "", "")
	if sg := got.Segments[0]; sc(sg.SpeakerScore) != 0.82 || sg.SpeakerBest != "" {
		t.Errorf("matched segment = %+v", sg)
	}
}

func TestConvertSpeakerScorePrecedence(t *testing.T) {
	cases := []struct {
		name                 string
		l                    fixedLabeler
		def                  bool
		field, query, wantMD string
		wantLabel            string
	}{
		{"server default on, matched", matched, true, "", "", "] Tevfik (0.82): hello", "Tevfik (0.82)"},
		{"server default on, unmatched", unmatched, true, "", "", "] ? (Savaş 0.41): hello", "? (Savaş 0.41)"},
		{"query off beats default on", matched, true, "", "false", "] Tevfik: hello", ""},
		{"field on beats default off", matched, false, "true", "", "] Tevfik (0.82): hello", "Tevfik (0.82)"},
		{"query on beats default off", unmatched, false, "", "true", "] ? (Savaş 0.41): hello", "? (Savaş 0.41)"},
		{"default off, nothing sent", matched, false, "", "", "] Tevfik: hello", ""},
	}
	for _, c := range cases {
		code, got := convertWith(t, c.l, c.def, c.field, c.query)
		if code != 200 || len(got.Segments) != 1 {
			t.Errorf("%s: status %d %+v", c.name, code, got)
			continue
		}
		if !strings.Contains(got.Markdown, c.wantMD) || got.Segments[0].SpeakerLabel != c.wantLabel {
			t.Errorf("%s: label %q, markdown:\n%s", c.name, got.Segments[0].SpeakerLabel, got.Markdown)
		}
	}
}

func TestConvertRejectsBadSpeakerScore(t *testing.T) {
	for _, bad := range []string{"maybe", "yes", "2"} {
		if code, _ := convertWith(t, matched, false, bad, ""); code != 400 {
			t.Errorf("field %q: status %d, want 400", bad, code)
		}
		if code, _ := convertWith(t, matched, false, "", bad); code != 400 {
			t.Errorf("query %q: status %d, want 400", bad, code)
		}
	}
}

func TestFormatMarkdownSpeakerScore(t *testing.T) {
	segs := []core.Segment{{Start: 0, End: time.Second, Text: "a", Speaker: "Ayşe", SpeakerScore: fp(0.7)},
		{Start: time.Second, End: 2 * time.Second, Text: "b", Speaker: "Speaker 2"}}
	on, off := formatMarkdown("f", segs, true), formatMarkdown("f", segs, false)
	if !strings.Contains(on, "Ayşe (0.70): a") || !strings.Contains(on, "Speaker 2: b") {
		t.Errorf("on:\n%s", on)
	}
	if !strings.Contains(off, "] Ayşe: a") {
		t.Errorf("off:\n%s", off)
	}
}

func liveWithLabeler(t *testing.T, l core.SpeakerLabeler, def bool) *httptest.Server {
	t.Helper()
	eng := &liveEngine{langs: make(chan string, 8)}
	s := New(func() (core.Transcriber, error) { return eng, nil }, "tr", 0)
	s.SetSpeakers(l)
	s.SetSpeakerScore(def)
	s.SetVADFactory(func() (core.VADProvider, func()) { return loudVAD{}, func() {} })
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func liveFinal(t *testing.T, ts *httptest.Server, query string) liveMsg {
	t.Helper()
	c, _, err := dial(t, ts, query)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for i := 0; i < 2000; i += 100 {
		_ = c.WriteMessage(websocket.BinaryMessage, tonePCM(100))
	}
	for i := 0; i < 1200; i += 100 {
		_ = c.WriteMessage(websocket.BinaryMessage, make([]byte, 100*16*2))
	}
	_ = c.WriteJSON(liveMsg{Type: "end"})
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		var m liveMsg
		if err := c.ReadJSON(&m); err != nil {
			t.Fatalf("read: %v", err)
		}
		if m.Type == "final" {
			return m
		}
	}
}

func TestLiveSpeakerScore(t *testing.T) {
	ts := liveWithLabeler(t, unmatched, false)
	m := liveFinal(t, ts, "")
	if m.Speaker != "?" || sc(m.SpeakerScore) != 0.41 || m.SpeakerBest != "Savaş" || m.SpeakerLabel != "" {
		t.Errorf("default off: %+v", m)
	}
	if m := liveFinal(t, ts, "?speaker_score=true"); m.SpeakerLabel != "? (Savaş 0.41)" {
		t.Errorf("query on: %+v", m)
	}
	ts = liveWithLabeler(t, matched, true)
	if m := liveFinal(t, ts, ""); m.SpeakerLabel != "Tevfik (0.82)" {
		t.Errorf("default on: %+v", m)
	}
	if m := liveFinal(t, ts, "?speaker_score=false"); m.SpeakerLabel != "" || sc(m.SpeakerScore) != 0.82 {
		t.Errorf("query off: %+v", m)
	}
}

func TestLiveRejectsBadSpeakerScore(t *testing.T) {
	ts := liveWithLabeler(t, matched, false)
	_, resp, err := dial(t, ts, "?speaker_score=maybe")
	if err == nil || resp == nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("want 400, got %v %v", resp, err)
	}
}

// sc reads an optional score; -1 when absent.
func sc(p *float64) float64 {
	if p == nil {
		return -1
	}
	return *p
}

func fp(f float64) *float64 { return &f }
