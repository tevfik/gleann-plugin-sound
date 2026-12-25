package remote

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/audio"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/pipeline"
)

func tone(seconds int) []int16 {
	pcm := make([]int16, seconds*sampleRate)
	for i := range pcm {
		pcm[i] = int16(i % 200 * 50)
	}
	return pcm
}

type captured struct {
	method, path, auth, ctype string
	fields                    map[string]string
	file                      []byte
	fileName                  string
}

// capture serves a fixed answer and records what it received.
func capture(t *testing.T, status int, body string) (*httptest.Server, func() []captured) {
	t.Helper()
	var mu sync.Mutex
	var got []captured
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := captured{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization"),
			ctype: r.Header.Get("Content-Type"), fields: map[string]string{}}
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
		} else {
			for k, v := range r.MultipartForm.Value {
				c.fields[k] = strings.Join(v, ",")
			}
			for _, fh := range r.MultipartForm.File["file"] {
				f, _ := fh.Open()
				c.file, _ = io.ReadAll(f)
				f.Close()
				c.fileName = fh.Filename
			}
		}
		mu.Lock()
		got = append(got, c)
		mu.Unlock()
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []captured { mu.Lock(); defer mu.Unlock(); return append([]captured(nil), got...) }
}

func newEngine(t *testing.T, o Options) *Engine {
	t.Helper()
	e, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestRequestShape(t *testing.T) {
	srv, got := capture(t, 200, `{"text":"  hello world "}`)
	e := newEngine(t, Options{URL: srv.URL, Model: "m1", APIKey: "sekret", Language: "tr"})
	pcm := tone(1)
	text, err := e.Refine(context.Background(), pcm)
	if err != nil || text != "hello world" {
		t.Fatalf("got %q, %v", text, err)
	}
	r := got()[0]
	if r.method != "POST" || r.path != "/v1/audio/transcriptions" {
		t.Errorf("request %s %s", r.method, r.path)
	}
	if !strings.HasPrefix(r.ctype, "multipart/form-data") {
		t.Errorf("content type %q", r.ctype)
	}
	if r.auth != "Bearer sekret" {
		t.Errorf("auth %q", r.auth)
	}
	want := map[string]string{"model": "m1", "language": "tr", "response_format": "json"}
	if len(r.fields) != len(want) {
		t.Errorf("fields %v, want only %v", r.fields, want)
	}
	for k, v := range want {
		if r.fields[k] != v {
			t.Errorf("field %s = %q, want %q", k, r.fields[k], v)
		}
	}
	if r.fileName == "" || len(r.file) != 44+len(pcm)*2 || string(r.file[:4]) != "RIFF" || string(r.file[8:12]) != "WAVE" {
		t.Fatalf("file %q: %d bytes, header %q", r.fileName, len(r.file), r.file[:12])
	}
	if binary.LittleEndian.Uint32(r.file[24:]) != 16000 || binary.LittleEndian.Uint16(r.file[22:]) != 1 ||
		binary.LittleEndian.Uint16(r.file[34:]) != 16 || binary.LittleEndian.Uint32(r.file[40:]) != uint32(len(pcm)*2) {
		t.Error("WAV is not 16 kHz mono 16-bit PCM")
	}
}

func TestNoAuthHeaderWithoutKeyAndLanguageOmitted(t *testing.T) {
	for _, lang := range []string{"", "auto", "AUTO"} {
		srv, got := capture(t, 200, `{"text":"x"}`)
		e := newEngine(t, Options{URL: srv.URL, Model: "m"})
		e.SetLanguage(lang)
		if _, err := e.Refine(context.Background(), tone(1)); err != nil {
			t.Fatal(err)
		}
		r := got()[0]
		if _, ok := r.fields["language"]; ok {
			t.Errorf("lang %q: language field sent", lang)
		}
		if r.auth != "" {
			t.Errorf("auth header %q without a key", r.auth)
		}
	}
}

func TestErrorStatusIncludesExcerptNotKey(t *testing.T) {
	long := strings.Repeat("x", 5000)
	cases := []struct {
		name, body string
		want       []string
		not        []string
	}{
		{"auth", `{"error":"bad key sekret-123"}`, []string{"401", "bad key ***"}, []string{"sekret-123"}},
		{"long", long, []string{"401", "..."}, []string{strings.Repeat("x", 400)}},
		{"empty", "", []string{"401", "(empty body)"}, nil},
	}
	for _, c := range cases {
		srv, _ := capture(t, 401, c.body)
		e := newEngine(t, Options{URL: srv.URL, Model: "m", APIKey: "sekret-123"})
		_, err := e.Refine(context.Background(), tone(1))
		if err == nil {
			t.Fatalf("%s: no error", c.name)
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %q lacks %q", c.name, err, w)
			}
		}
		for _, n := range c.not {
			if strings.Contains(err.Error(), n) {
				t.Errorf("%s: %q contains %q", c.name, err, n)
			}
		}
		if len(err.Error()) > 600 {
			t.Errorf("%s: error is %d bytes", c.name, len(err.Error()))
		}
	}
}

func TestBadAnswers(t *testing.T) {
	for _, body := range []string{`not json`, `{}`, `{"text":null}`, `{"transcript":"the secret word is marzipan"}`} {
		srv, _ := capture(t, 200, body)
		e := newEngine(t, Options{URL: srv.URL, Model: "m"})
		if _, err := e.Refine(context.Background(), tone(1)); err == nil || !strings.Contains(err.Error(), "unexpected answer") {
			t.Errorf("body %q: %v", body, err)
		} else if strings.Contains(err.Error(), "marzipan") {
			t.Errorf("the error repeats what may have been said: %v", err)
		}
	}
	srv, _ := capture(t, 200, `{"text":""}`)
	e := newEngine(t, Options{URL: srv.URL, Model: "m"})
	if text, err := e.Refine(context.Background(), tone(1)); err != nil || text != "" {
		t.Errorf("empty transcript: %q, %v", text, err)
	}
}

func TestOversizeResponse(t *testing.T) {
	srv, _ := capture(t, 200, `{"text":"`+strings.Repeat("a", 2000)+`"}`)
	e := newEngine(t, Options{URL: srv.URL, Model: "m", MaxResponse: 1000})
	_, err := e.Refine(context.Background(), tone(1))
	if err == nil || !strings.Contains(err.Error(), "response larger than 1000") {
		t.Fatalf("got %v", err)
	}
}

func TestCancellationAbortsTheCall(t *testing.T) {
	started := make(chan struct{})
	aborted := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // the server notices a hang-up only after the body is read
		close(started)
		<-r.Context().Done() // the client hung up
		close(aborted)
	}))
	t.Cleanup(srv.Close)
	e := newEngine(t, Options{URL: srv.URL, Model: "m"})
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { _, err := e.Refine(ctx, tone(1)); errc <- err }()
	<-started
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	<-aborted // the server saw the connection close
}

func TestAlreadyCancelledSendsNothing(t *testing.T) {
	srv, got := capture(t, 200, `{"text":"x"}`)
	e := newEngine(t, Options{URL: srv.URL, Model: "m"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.Refine(ctx, tone(1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if n := len(got()); n != 0 {
		t.Errorf("%d requests", n)
	}
}

func TestPerRequestDeadline(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	e := newEngine(t, Options{URL: srv.URL, Model: "m", Timeout: time.Millisecond})
	if _, err := e.Refine(context.Background(), tone(1)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
}

func TestConnectionErrorHidesKeyAndURLUserinfo(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // nothing listens any more
	e := newEngine(t, Options{URL: url, Model: "m", APIKey: "sekret"})
	_, err := e.Refine(context.Background(), tone(1))
	if err == nil || strings.Contains(err.Error(), "sekret") {
		t.Fatalf("got %v", err)
	}
}

func TestEndpoint(t *testing.T) {
	ok := map[string]string{
		"http://h:8000":               "http://h:8000/v1/audio/transcriptions",
		"http://h:8000/":              "http://h:8000/v1/audio/transcriptions",
		"https://api.example.com/v1":  "https://api.example.com/v1/audio/transcriptions",
		"https://api.example.com/v1/": "https://api.example.com/v1/audio/transcriptions",
		"http://h/prefix?x=1#f":       "http://h/prefix/v1/audio/transcriptions",
		"  http://localhost:8000  ":   "http://localhost:8000/v1/audio/transcriptions",
	}
	for in, want := range ok {
		if got, err := Endpoint(in); err != nil || got != want {
			t.Errorf("%q -> %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "localhost:8000", "ftp://h", "http://", "http://user:pw@h"} {
		_, err := Endpoint(in)
		if err == nil {
			t.Errorf("%q accepted", in)
		} else if strings.Contains(err.Error(), "pw") {
			t.Errorf("%q: error shows the password: %v", in, err)
		}
	}
}

func TestNewRequiresURLAndModel(t *testing.T) {
	if _, err := New(Options{Model: "m"}); err == nil {
		t.Error("no URL accepted")
	}
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer failing.Close()
	if _, err := New(Options{URL: failing.URL}); err == nil {
		t.Error("no model accepted")
	}
}

func TestResolvePrecedence(t *testing.T) {
	cfg := &config.Config{RemoteURL: "http://cfg", RemoteModel: "cfg-model", RemoteAPIKey: "cfg-key"}
	t.Setenv(EnvURL, "")
	t.Setenv(EnvModel, "")
	t.Setenv(EnvAPIKey, "")
	if o := Resolve(cfg, "", ""); o.URL != "http://cfg" || o.Model != "cfg-model" || o.APIKey != "cfg-key" {
		t.Errorf("config: %+v", o)
	}
	t.Setenv(EnvURL, "http://env")
	t.Setenv(EnvModel, "env-model")
	t.Setenv(EnvAPIKey, "env-key")
	if o := Resolve(cfg, "", ""); o.URL != "http://env" || o.Model != "env-model" || o.APIKey != "env-key" {
		t.Errorf("env: %+v", o)
	}
	if o := Resolve(cfg, "http://flag", "flag-model"); o.URL != "http://flag" || o.Model != "flag-model" || o.APIKey != "env-key" {
		t.Errorf("flags: %+v", o)
	}
	if o := Resolve(nil, "", ""); o.URL != "http://env" {
		t.Errorf("nil config: %+v", o)
	}
}

func TestLiveStreamSendsOneRequestPerUtterance(t *testing.T) {
	srv, got := capture(t, 200, `{"text":"merhaba dünya"}`)
	e := newEngine(t, Options{URL: srv.URL, Model: "m", Language: "en"})
	var tr core.LanguageLiveTranscriber = e
	st, err := tr.NewLiveStreamLang("tr")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	pcm := tone(2)
	for i := 0; i < len(pcm); i += 8000 {
		u, err := st.Accept(context.Background(), pcm[i:i+8000])
		if err != nil || u.Delta != "" || u.Pending != "" {
			t.Fatalf("accept: %+v, %v", u, err)
		}
	}
	if len(got()) != 0 {
		t.Fatal("request before the utterance ended")
	}
	u, err := st.Flush(context.Background())
	if err != nil || u.Delta != "merhaba dünya" || u.Audio != 2*time.Second {
		t.Fatalf("flush: %+v, %v", u, err)
	}
	r := got()
	if len(r) != 1 || r[0].fields["language"] != "tr" || len(r[0].file) != 44+len(pcm)*2 {
		t.Fatalf("requests: %+v", r)
	}
	// Reset drops buffered audio; an empty flush sends nothing.
	_, _ = st.Accept(context.Background(), pcm[:8000])
	st.Reset()
	if u, err := st.Flush(context.Background()); err != nil || u.Delta != "" || len(got()) != 1 {
		t.Fatalf("after reset: %+v, %v, %d requests", u, err, len(got()))
	}
}

func TestLiveStreamBufferIsBounded(t *testing.T) {
	e := newEngine(t, Options{URL: "http://h", Model: "m"})
	st, _ := e.NewLiveStream()
	chunk := make([]int16, sampleRate*60)
	var err error
	for i := 0; i < 10 && err == nil; i++ {
		_, err = st.Accept(context.Background(), chunk)
	}
	if err == nil {
		t.Fatal("buffer grew without a limit")
	}
}

// Long audio is cut at pauses; no request carries more than the plugin's
// segment length of audio.
func TestLongAudioIsChunkedByThePlugin(t *testing.T) {
	srv, got := capture(t, 200, `{"text":"piece"}`)
	e := newEngine(t, Options{URL: srv.URL, Model: "m"})
	rng := rand.New(rand.NewSource(1))
	pcm := make([]int16, 90*sampleRate)
	burst := func(from, to int) {
		for i := from * sampleRate; i < to*sampleRate; i++ {
			pcm[i] = int16(rng.Intn(16000) - 8000)
		}
	}
	burst(1, 8)
	burst(40, 50)
	segs, err := e.TranscribeStreamSegments(context.Background(), pcm)
	if err != nil {
		t.Fatal(err)
	}
	reqs := got()
	if len(reqs) == 0 || len(reqs) != len(segs) {
		t.Fatalf("%d requests, %d segments", len(reqs), len(segs))
	}
	for _, r := range reqs {
		if n := (len(r.file) - 44) / 2; n > 30*sampleRate {
			t.Errorf("a request carried %d s", n/sampleRate)
		}
	}
	if len(reqs) >= 90 {
		t.Errorf("silence was sent too: %d requests", len(reqs))
	}
}

// The live pipeline (VAD endpointing) drives the stream: one request per
// utterance, with the audio of that utterance only.
func TestRunLiveMakesOneRequestPerUtterance(t *testing.T) {
	srv, got := capture(t, 200, `{"text":"hello"}`)
	e := newEngine(t, Options{URL: srv.URL, Model: "m"})
	st, _ := e.NewLiveStream()
	rng := rand.New(rand.NewSource(2))
	var pcm []int16
	silence := func(sec int) { pcm = append(pcm, make([]int16, sec*sampleRate)...) }
	speech := func(sec int) {
		for i := 0; i < sec*sampleRate; i++ {
			pcm = append(pcm, int16(rng.Intn(16000)-8000))
		}
	}
	silence(1)
	speech(2)
	silence(3)
	speech(2)
	silence(3)
	audioCh := make(chan []int16, 1024)
	for i := 0; i+480 <= len(pcm); i += 480 {
		audioCh <- pcm[i : i+480]
	}
	close(audioCh)
	var finals []string
	err := pipeline.RunLive(context.Background(), st, audio.DefaultVAD(), audioCh, pipeline.DefaultLiveConfig(),
		func(ev pipeline.LiveEvent) {
			if ev.Final {
				finals = append(finals, ev.Text)
			}
		})
	if err != nil {
		t.Fatal(err)
	}
	if len(finals) != 2 || finals[0] != "hello" || len(got()) != 2 {
		t.Fatalf("finals %q, %d requests", finals, len(got()))
	}
	for _, r := range got() {
		if n := (len(r.file) - 44) / 2; n > 4*sampleRate {
			t.Errorf("a request carried %d s of audio", n/sampleRate)
		}
	}
}

// A redirect must neither carry the key and audio elsewhere nor turn into a
// transcript from some other server.
func TestRedirectsAreNotFollowed(t *testing.T) {
	for _, code := range []int{301, 302, 303, 307, 308} {
		var other int
		var mu sync.Mutex
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			other++
			mu.Unlock()
			_, _ = io.WriteString(w, `{"text":"from elsewhere"}`)
		}))
		t.Cleanup(target.Close)
		first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/x", code)
		}))
		t.Cleanup(first.Close)
		e := newEngine(t, Options{URL: first.URL, Model: "m", APIKey: "sekret"})
		text, err := e.Refine(context.Background(), tone(1))
		if err == nil || text != "" {
			t.Fatalf("%d: got %q, %v", code, text, err)
		}
		if !strings.Contains(err.Error(), "redirected") || !strings.Contains(err.Error(), target.URL+"/x") ||
			!strings.Contains(err.Error(), "remote_url") {
			t.Errorf("%d: unclear error: %v", code, err)
		}
		mu.Lock()
		if other != 0 {
			t.Errorf("%d: the redirect target received %d requests", code, other)
		}
		mu.Unlock()
	}
}

func TestRedirectsAreNotFollowedWithACallerClient(t *testing.T) {
	var hit bool
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	t.Cleanup(target.Close)
	first := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	t.Cleanup(first.Close)
	e := newEngine(t, Options{URL: first.URL, Model: "m", HTTPClient: &http.Client{}})
	if _, err := e.Refine(context.Background(), tone(1)); err == nil || hit {
		t.Fatalf("err %v, target hit %v", err, hit)
	}
}

// One failed request ends an utterance, not the session.
func TestRunLiveSurvivesAFailedFlush(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{"text":"second"}`)
	}))
	t.Cleanup(srv.Close)
	e := newEngine(t, Options{URL: srv.URL, Model: "m"})
	st, _ := e.NewLiveStream()
	rng := rand.New(rand.NewSource(3))
	var pcm []int16
	silence := func(sec int) { pcm = append(pcm, make([]int16, sec*sampleRate)...) }
	speech := func(sec int) {
		for i := 0; i < sec*sampleRate; i++ {
			pcm = append(pcm, int16(rng.Intn(16000)-8000))
		}
	}
	silence(1)
	speech(2)
	silence(3)
	speech(2)
	silence(3)
	audioCh := make(chan []int16, 1024)
	for i := 0; i+480 <= len(pcm); i += 480 {
		audioCh <- pcm[i : i+480]
	}
	close(audioCh)
	var finals, errs []string
	err := pipeline.RunLive(context.Background(), st, audio.DefaultVAD(), audioCh, pipeline.DefaultLiveConfig(),
		func(ev pipeline.LiveEvent) {
			if ev.Err != "" {
				errs = append(errs, ev.Err)
			} else if ev.Final {
				finals = append(finals, ev.Text)
			}
		})
	if err != nil {
		t.Fatalf("the session ended: %v", err)
	}
	if len(errs) != 1 || !strings.Contains(errs[0], "503") {
		t.Errorf("errors %q", errs)
	}
	if len(finals) != 1 || finals[0] != "second" {
		t.Errorf("finals %q", finals)
	}
}

// The flush request has the engine's per-request limit, not a shorter one.
func TestFlushUsesThePerRequestLimit(t *testing.T) {
	var deadline time.Duration
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, `{"text":"x"}`)
	}))
	t.Cleanup(srv.Close)
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if d, ok := r.Context().Deadline(); ok {
			deadline = time.Until(d)
		}
		return http.DefaultTransport.RoundTrip(r)
	})
	e := newEngine(t, Options{URL: srv.URL, Model: "m", Timeout: 10 * time.Minute, HTTPClient: &http.Client{Transport: rt}})
	st, _ := e.NewLiveStream()
	_, _ = st.Accept(context.Background(), tone(1))
	if _, err := st.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if deadline < 5*time.Minute { // not the old 30 s cap; no timing of the call itself
		t.Errorf("flush deadline %v, want about the 10 minute request limit", deadline)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestErrorExcerptMasksEchoedKeyFragments(t *testing.T) {
	key := "sk-abcdef0123456789XYZ"
	for _, body := range []string{
		`Incorrect API key provided: sk-abcdef01*****XYZ`,
		strings.Repeat(" ", 1100) + key,
		"key=" + key,
	} {
		srv, _ := capture(t, 401, body)
		e := newEngine(t, Options{URL: srv.URL, Model: "m", APIKey: key})
		_, err := e.Refine(context.Background(), tone(1))
		if err == nil || strings.Contains(err.Error(), "sk-abcdef") {
			t.Errorf("body %.40q: %v", body, err)
		}
	}
}

func TestEndpointAcceptsAPastedFullEndpoint(t *testing.T) {
	got, err := Endpoint("http://h:8000/v1/audio/transcriptions")
	if err != nil || got != "http://h:8000/v1/audio/transcriptions" {
		t.Fatalf("%q, %v", got, err)
	}
}
