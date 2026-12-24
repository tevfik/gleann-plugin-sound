package remote

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/pipeline"
)

func fastRetries(t *testing.T) {
	t.Helper()
	old := fileRetryDelays
	fileRetryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { fileRetryDelays = old })
}

// flaky fails the first n requests with fail and answers the others.
func flaky(t *testing.T, n int32, fail http.HandlerFunc) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if calls.Add(1) <= n {
			fail(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"text":"ok"}`)
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func dropConnection(w http.ResponseWriter, _ *http.Request) {
	c, _, err := w.(http.Hijacker).Hijack()
	if err == nil {
		c.Close()
	}
}

func status(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", code) }
}

func TestFilePieceIsRetriedAfterATransientFailure(t *testing.T) {
	isolate(t)
	fastRetries(t)
	speech := append(append(make([]int16, sampleRate), loud(3)...), make([]int16, sampleRate)...)
	for _, tc := range []struct {
		name  string
		fails int32
		fail  http.HandlerFunc
		calls int32
		ok    bool
	}{
		{"dropped connection", 1, dropConnection, 2, true},
		{"502 twice", 2, status(502), 3, true},
		{"500 for good", 99, status(500), 3, false},
		{"400 is final", 99, status(400), 1, false},
		{"503 with the busy wait switched off", 99, status(503), 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, calls := flaky(t, tc.fails, tc.fail)
			e := newEngine(t, Options{URL: srv.URL, Model: "m", BusyWait: -1})
			segs, _, err := e.TranscribePCMLang(context.Background(), speech, pipeline.FileConfig{}, "en")
			if (err == nil) != tc.ok || (tc.ok && len(segs) != 1) {
				t.Errorf("segments %v, err %v", segs, err)
			}
			if n := calls.Load(); n != tc.calls {
				t.Errorf("%d requests, want %d", n, tc.calls)
			}
		})
	}
}

func TestLiveUtteranceIsNotRetried(t *testing.T) {
	fastRetries(t)
	srv, calls := flaky(t, 99, status(500))
	st, _ := newEngine(t, Options{URL: srv.URL, Model: "m"}).NewLiveStream()
	_, _ = st.Accept(context.Background(), tone(1))
	if u, err := st.Flush(context.Background()); err != nil || u.Err == nil {
		t.Errorf("update %+v, err %v", u, err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("%d requests", n)
	}
}

func TestStoredKeyStaysWithItsServer(t *testing.T) {
	for _, tc := range []struct{ cfgURL, envURL, flagURL, envKey, want string }{
		{"http://a:1", "", "", "", "cfg"},
		{"http://a:1", "", "http://A:1/v1/", "", "cfg"}, // the same server
		{"http://a:1", "", "http://b:1", "", ""},
		{"http://a:1", "http://b:1", "", "", ""},
		{"http://a:1", "", "http://b:1", "env", "env"},
		{"", "", "http://b:1", "", "cfg"}, // a key that names no server
	} {
		t.Setenv(EnvURL, tc.envURL)
		t.Setenv(EnvModel, "")
		t.Setenv(EnvAPIKey, tc.envKey)
		o := Resolve(&config.Config{RemoteURL: tc.cfgURL, RemoteAPIKey: "cfg"}, tc.flagURL, "")
		if o.APIKey != tc.want {
			t.Errorf("%+v: key %q", tc, o.APIKey)
		}
	}
}
