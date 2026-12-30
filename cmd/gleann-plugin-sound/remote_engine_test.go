package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tevfik/gleann-plugin-sound/internal/remote"
)

func TestRemoteEngineNamesTheMissingModelSetting(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer srv.Close()
	t.Setenv(remote.EnvURL, srv.URL)
	t.Setenv(remote.EnvModel, "")
	_, err := remote.New(remote.Resolve(nil, "", ""))
	if err == nil || !strings.Contains(err.Error(), "--remote-model") || !strings.Contains(err.Error(), remote.EnvModel) {
		t.Fatalf("got %v", err)
	}
}
