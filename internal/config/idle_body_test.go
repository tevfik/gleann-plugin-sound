package config

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stallServer sends head (when not nil) and then nothing until the test ends.
func stallServer(t *testing.T, head []byte) *httptest.Server {
	t.Helper()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if head != nil {
			w.Header().Set("Content-Length", "1000")
			_, _ = w.Write(head)
			w.(http.Flusher).Flush()
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	return srv
}

func within(t *testing.T, d time.Duration, f func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-time.After(d):
		t.Fatal("the download still hangs")
		return nil
	}
}

func shortIdle(t *testing.T, d time.Duration) {
	t.Helper()
	old := downloadIdleTimeout
	downloadIdleTimeout = d
	t.Cleanup(func() { downloadIdleTimeout = old })
}

func TestDownloadGivesUpOnAStalledServer(t *testing.T) {
	shortIdle(t, 100*time.Millisecond)
	for name, head := range map[string][]byte{"no answer": nil, "stopped body": []byte("part")} {
		t.Run(name, func(t *testing.T) {
			url := stallServer(t, head).URL
			dir := t.TempDir()
			err := within(t, 10*time.Second, func() error {
				return HTTPDownloadVerified(url, filepath.Join(dir, "m.bin"), "", nil)
			})
			if err == nil || !strings.Contains(err.Error(), "sent nothing for") {
				t.Errorf("model: %v", err)
			}
			if es, _ := os.ReadDir(dir); len(es) != 0 {
				t.Errorf("left behind: %v", es)
			}
			err = within(t, 10*time.Second, func() error {
				return downloadVerified(context.Background(), url, "", &bytes.Buffer{})
			})
			if err == nil || !strings.Contains(err.Error(), "sent nothing for") {
				t.Errorf("runtime: %v", err)
			}
		})
	}
}

// The limit is on silence, not on the whole transfer.
func TestDownloadOfASlowServerFinishes(t *testing.T) {
	shortIdle(t, 500*time.Millisecond)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for range 10 {
			_, _ = w.Write([]byte("x"))
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond)
		}
	}))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "m.bin")
	if err := HTTPDownloadVerified(srv.URL, dest, "", nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dest); len(b) != 10 {
		t.Errorf("got %d bytes", len(b))
	}
}

func TestDownloadStopsWithItsContext(t *testing.T) {
	url := stallServer(t, []byte("part")).URL
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	t.Setenv("HOME", t.TempDir())
	err := within(t, 10*time.Second, func() error {
		return DownloadModelContext(ctx, WhisperModel{FileName: "c.bin", URL: url}, nil)
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}
