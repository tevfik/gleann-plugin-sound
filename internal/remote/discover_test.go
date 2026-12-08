package remote

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// modelsServer answers GET /v1/models with status and body and counts requests.
func modelsServer(t *testing.T, status int, body string, hits *atomic.Int32, auth *atomic.Value) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if auth != nil {
			auth.Store(r.Header.Get("Authorization"))
		}
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

const oneModel = `{"data":[{"id":"Qwen3-ASR-1.7B-Q8_0","object":"model"}],"object":"list"}`

func TestDiscoverSingleModel(t *testing.T) {
	var hits atomic.Int32
	var auth atomic.Value
	srv := modelsServer(t, 200, oneModel, &hits, &auth)
	for _, base := range []string{srv.URL, srv.URL + "/", srv.URL + "/v1", srv.URL + "/v1/"} {
		e, err := New(Options{URL: base, APIKey: "k1"})
		if err != nil {
			t.Fatalf("%s: %v", base, err)
		}
		if e.Model() != "Qwen3-ASR-1.7B-Q8_0" {
			t.Errorf("%s: model %q", base, e.Model())
		}
	}
	if hits.Load() != 4 {
		t.Errorf("hits %d", hits.Load())
	}
	if auth.Load() != "Bearer k1" {
		t.Errorf("auth %v", auth.Load())
	}
}

func TestDiscoverExplicitModelMakesNoRequest(t *testing.T) {
	var hits atomic.Int32
	srv := modelsServer(t, 200, oneModel, &hits, nil)
	e, err := New(Options{URL: srv.URL, Model: " mine "})
	if err != nil || e.Model() != "mine" {
		t.Fatalf("%v %v", e, err)
	}
	if hits.Load() != 0 {
		t.Errorf("made %d requests", hits.Load())
	}
}

func TestDiscoverErrors(t *testing.T) {
	many := make([]string, 13)
	for i := range many {
		many[i] = fmt.Sprintf(`{"id":"m%d"}`, i)
	}
	cases := []struct {
		name, body string
		status     int
		want       []string
	}{
		{"several", `{"data":[{"id":"a"},{"id":"b"}]}`, 200, []string{"a, b", "2 models", "--remote-model"}},
		{"truncated", `{"data":[` + strings.Join(many, ",") + `]}`, 200, []string{"m9", "and 3 more", "--remote-model"}},
		{"zero", `{"data":[],"object":"list"}`, 200, []string{"no models", EnvModel}},
		{"500", `boom`, 500, []string{"500", "remote_model"}},
		{"bad json", `<html>`, 200, []string{"model list", "remote_model"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := modelsServer(t, c.status, c.body, &hits, nil)
			_, err := New(Options{URL: srv.URL, APIKey: "secret-key"})
			if err == nil {
				t.Fatal("no error")
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("%q missing from %v", w, err)
				}
			}
			if strings.Contains(err.Error(), "m10") || strings.Contains(err.Error(), "secret-key") {
				t.Errorf("list not truncated or key leaked: %v", err)
			}
		})
	}
}

func TestDiscoverUnreachableServer(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := New(Options{URL: url})
	if err == nil || !strings.Contains(err.Error(), "--remote-model") {
		t.Fatalf("got %v", err)
	}
}

func TestModelsEndpoint(t *testing.T) {
	for _, base := range []string{"http://h:1", "http://h:1/v1", "http://h:1/p/v1/"} {
		ep, _ := Endpoint(base)
		want := strings.TrimSuffix(strings.TrimSuffix(strings.TrimRight(base, "/"), "/v1"), "/") + "/v1/models"
		if got := modelsEndpoint(ep); got != want {
			t.Errorf("%s: %s want %s", base, got, want)
		}
	}
}
