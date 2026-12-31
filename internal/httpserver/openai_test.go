package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/remote"
)

// openAIServer serves e without ffmpeg; every file is two seconds long.
func openAIServer(t *testing.T, e core.Transcriber, token string) *httptest.Server {
	t.Helper()
	probe := probeDuration
	probeDuration = func(context.Context, string) (time.Duration, error) { return 2 * time.Second, nil }
	t.Cleanup(func() { probeDuration = probe })
	s := New(func() (core.Transcriber, error) { return e, nil }, "tr", 0)
	s.SetDecoder(func(context.Context, string) ([]int16, error) { return make([]int16, 32000), nil })
	s.SetCorrector(core.NewCorrector(map[string]string{"gılan": "gleann"}))
	s.SetModelName("tinyasr")
	s.token = token
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts
}

// ask posts a file with the given fields (name, value, ...) and returns the
// status, the content type and the body.
func ask(t *testing.T, ts *httptest.Server, token string, fields ...string) (int, string, string) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "note.wav")
	_, _ = fw.Write(tinyWAV())
	_ = mw.WriteField("model", "whisper-1")
	for i := 0; i+1 < len(fields); i += 2 {
		_ = mw.WriteField(fields[i], fields[i+1])
	}
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+transcriptionsPath, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Content-Type"), string(b)
}

func spoken() *fakeEngine {
	return &fakeEngine{segs: []core.Segment{
		{Start: 0, End: 1500 * time.Millisecond, Text: " gılan çalışıyor ", Speaker: "Ada"},
		{Start: 1500 * time.Millisecond, End: 3723*time.Second + 45*time.Millisecond, Text: "a < b\n\n& c", Speaker: "?"},
		{Start: 3724 * time.Second, End: 3725 * time.Second, Text: "  "},
	}}
}

func TestTranscriptionsFormats(t *testing.T) {
	ts := openAIServer(t, spoken(), "")
	for _, c := range []struct{ format, contentType, want string }{
		{"", "application/json", `{"text":"gleann çalışıyor a \u003c b\n\n\u0026 c"}` + "\n"},
		{"json", "application/json", `{"text":"gleann çalışıyor a \u003c b\n\n\u0026 c"}` + "\n"},
		{"text", "text/plain; charset=utf-8", "gleann çalışıyor a < b\n\n& c\n"},
		{"srt", "application/x-subrip; charset=utf-8",
			"1\n00:00:00,000 --> 00:00:01,500\nAda: gleann çalışıyor\n\n" +
				"2\n00:00:01,500 --> 01:02:03,045\na < b & c\n\n"},
		{"vtt", "text/vtt; charset=utf-8",
			"WEBVTT\n\n00:00:00.000 --> 00:00:01.500\n<v Ada>gleann çalışıyor\n\n" +
				"00:00:01.500 --> 01:02:03.045\na &lt; b &amp; c\n\n"},
	} {
		status, ct, body := ask(t, ts, "", "response_format", c.format)
		if status != http.StatusOK || ct != c.contentType || body != c.want {
			t.Errorf("%q: %d %s\n%q\nwant\n%q", c.format, status, ct, body, c.want)
		}
	}

	status, _, body := ask(t, ts, "", "response_format", "verbose_json", "timestamp_granularities[]", "segment")
	var got struct {
		Task, Language, Text string
		Duration             float64
		Segments             []struct {
			ID         int
			Start, End float64
			Text       string
			Speaker    string
		}
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil || status != http.StatusOK {
		t.Fatalf("%d %s: %v", status, body, err)
	}
	if got.Task != "transcribe" || got.Language != "tr" || got.Duration != 2 || len(got.Segments) != 2 ||
		got.Segments[1].ID != 1 || got.Segments[1].Start != 1.5 || got.Segments[0].Speaker != "Ada" {
		t.Errorf("verbose_json: %s", body)
	}
}

// A silent file is an empty transcript here; /convert keeps answering 422.
func TestTranscriptionsOfSilence(t *testing.T) {
	ts := openAIServer(t, &fakeEngine{}, "")
	for format, want := range map[string]string{"json": `{"text":""}` + "\n", "text": "\n", "srt": "", "vtt": "WEBVTT\n\n"} {
		if status, _, body := ask(t, ts, "", "response_format", format); status != http.StatusOK || body != want {
			t.Errorf("%s: %d %q, want 200 %q", format, status, body, want)
		}
	}
	if _, _, body := ask(t, ts, "", "response_format", "verbose_json"); !strings.Contains(body, `"segments":[]`) {
		t.Errorf("verbose_json without speech: %s", body)
	}
	resp := upload(t, ts.URL)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("/convert of a silent file: %d, want 422", resp.StatusCode)
	}
}

type brokenEngine struct {
	fakeEngine
	calls int
	err   error
}

func (f *brokenEngine) TranscribeFile(context.Context, string) ([]core.Segment, error) {
	f.calls++
	return nil, f.err
}

// Errors have the shape OpenAI's clients read, and a request that cannot be
// answered costs no transcription.
func TestTranscriptionsErrors(t *testing.T) {
	message := func(body string) (msg, kind string) {
		var e struct {
			Error struct{ Message, Type string }
		}
		if err := json.Unmarshal([]byte(body), &e); err != nil {
			t.Errorf("not an OpenAI error: %s", body)
		}
		return e.Error.Message, e.Error.Type
	}
	e := &brokenEngine{err: errors.New("the model fell over")}
	ts := openAIServer(t, e, "secret")
	for _, c := range []struct {
		token    string
		fields   []string
		status   int
		in, kind string
	}{
		{"", nil, 401, "token", "invalid_request_error"},
		{"secret", []string{"response_format", "diarized_json"}, 400, "diarized_json", "invalid_request_error"},
		{"secret", []string{"response_format", "verbose_json", "timestamp_granularities[]", "word"}, 400, "word", "invalid_request_error"},
		{"secret", []string{"language", "t r"}, 400, "language", "invalid_request_error"},
		{"secret", nil, 500, "fell over", "server_error"},
	} {
		status, ct, body := ask(t, ts, c.token, c.fields...)
		msg, kind := message(body)
		if status != c.status || ct != "application/json" || !strings.Contains(msg, c.in) || kind != c.kind {
			t.Errorf("%v: %d %s %s, want %d with %q (%s)", c.fields, status, ct, body, c.status, c.in, c.kind)
		}
	}
	if e.calls != 1 {
		t.Errorf("the engine ran %d times, want once", e.calls)
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+transcriptionsPath, nil)
	req.Header.Set("Authorization", "Bearer secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if msg, _ := message(string(b)); resp.StatusCode != http.StatusMethodNotAllowed || msg == "" {
		t.Errorf("GET: %d %s", resp.StatusCode, b)
	}
}

// The openai backend of another gleann-plugin-sound finds the model by itself
// and transcribes through this server.
func TestTranscriptionsServeTheOpenAIBackend(t *testing.T) {
	ts := openAIServer(t, spoken(), "secret")
	e, err := remote.New(remote.Options{URL: ts.URL, APIKey: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if e.Model() != "tinyasr" {
		t.Errorf("model %q, want tinyasr", e.Model())
	}
	got, err := e.TranscribeStream(context.Background(), make([]int16, 32000))
	if err != nil || !strings.HasPrefix(got, "gleann çalışıyor") {
		t.Errorf("%q, %v", got, err)
	}
}
