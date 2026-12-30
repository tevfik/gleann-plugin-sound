package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tevfik/gleann-plugin-sound/internal/httpserver"
	"github.com/tevfik/gleann-plugin-sound/internal/selfupdate"
	"github.com/tevfik/gleann-plugin-sound/internal/tcasr"
)

// helperScript stands in for gleann-asr-helper: it answers "version".
func helperScript(version string) string {
	if version == "" { // a helper that predates the question
		return "#!/bin/sh\necho usage >&2\nexit 2\n"
	}
	return "#!/bin/sh\necho " + version + "\n"
}

// helperWorld is a throw-away home, this program at version, and a release
// server that publishes a helper for each of tags (the first is the latest).
// requests counts what was asked of the server.
type helperWorld struct {
	home     string
	requests atomic.Int32
}

func newHelperWorld(t *testing.T, version string, tags ...string) *helperWorld {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in helper is a shell script")
	}
	w := &helperWorld{home: t.TempDir()}
	t.Setenv("HOME", w.home)
	t.Setenv("GLEANN_CONFIG_DIR", "")
	t.Setenv(tcasr.HelperEnv, "")
	t.Setenv("PATH", t.TempDir())
	prev := httpserver.PluginVersion
	httpserver.PluginVersion = version
	t.Cleanup(func() { httpserver.PluginVersion = prev })

	mux := http.NewServeMux()
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.requests.Add(1)
		mux.ServeHTTP(rw, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GLEANN_GITHUB_API", srv.URL)
	for i, tag := range tags {
		asset := selfupdate.AssetName(tcasr.HelperName, "", tag)
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		body := helperScript(strings.TrimPrefix(tag, "v"))
		_ = tw.WriteHeader(&tar.Header{Name: tcasr.HelperName, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(body))
		tw.Close()
		gz.Close()
		sum := sha256.Sum256(buf.Bytes())
		release := fmt.Sprintf(`{"tag_name":%q,"assets":[{"name":%q,"browser_download_url":%q},{"name":"checksums.txt","browser_download_url":%q}]}`,
			tag, asset, srv.URL+"/a/"+tag, srv.URL+"/c/"+tag)
		archive := buf.Bytes()
		mux.HandleFunc("/repos/tevfik/gleann-plugin-sound/releases/tags/"+tag, func(rw http.ResponseWriter, _ *http.Request) { fmt.Fprint(rw, release) })
		if i == 0 {
			mux.HandleFunc("/repos/tevfik/gleann-plugin-sound/releases/latest", func(rw http.ResponseWriter, _ *http.Request) { fmt.Fprint(rw, release) })
		}
		mux.HandleFunc("/a/"+tag, func(rw http.ResponseWriter, _ *http.Request) { _, _ = rw.Write(archive) })
		mux.HandleFunc("/c/"+tag, func(rw http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(rw, "%s  %s\n", hex.EncodeToString(sum[:]), asset)
		})
	}
	return w
}

// put writes a stand-in helper below the home and returns its path.
func (w *helperWorld) put(t *testing.T, dir, version string) string {
	t.Helper()
	p := filepath.Join(w.home, dir, tcasr.HelperName)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(helperScript(version)), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func helperSays(t *testing.T, path string) string {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		return "<missing>"
	}
	return tcasr.HelperVersion(context.Background(), path)
}

// A release build without a helper gets the one of its own release, not the
// latest, into ~/.gleann/bin, where it is found afterwards.
func TestHelperOfThisReleaseIsFetchedWhenMissing(t *testing.T) {
	w := newHelperWorld(t, "1.9.0", "v2.0.0", "v1.9.0")
	var out bytes.Buffer
	if err := ensureHelper(context.Background(), &out, false, false); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	managed := filepath.Join(w.home, ".gleann", "bin", tcasr.HelperName)
	if got := helperSays(t, managed); got != "1.9.0" {
		t.Errorf("%s says %q, want 1.9.0\n%s", managed, got, out.String())
	}
	if found, err := tcasr.FindHelper(); err != nil || found != managed {
		t.Errorf("FindHelper = %q, %v", found, err)
	}
	if !strings.Contains(out.String(), "installed gleann-asr-helper v1.9.0") {
		t.Errorf("output: %s", out.String())
	}
	// The second run has nothing to do and asks nobody.
	before := w.requests.Load()
	out.Reset()
	if err := ensureHelper(context.Background(), &out, false, false); err != nil || out.Len() != 0 || w.requests.Load() != before {
		t.Errorf("second run: %v, output %q, %d requests", err, out.String(), w.requests.Load()-before)
	}
}

// A helper of another release, or one too old to say its version, is replaced
// where it is; one built from the source tree is the user's and stays.
func TestHelperOfAnotherReleaseIsReplacedInPlace(t *testing.T) {
	for _, tc := range []struct {
		name, installed, want string
		force                 bool
	}{
		{"older release", "1.8.0", "1.9.0", false},
		{"newer release", "2.0.0", "1.9.0", false},
		{"no version", "", "1.9.0", false},
		{"built from source", "dev", "dev", false},
		{"built from source, forced", "dev", "1.9.0", true},
		{"this release", "1.9.0", "1.9.0", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newHelperWorld(t, "1.9.0", "v2.0.0", "v1.9.0")
			local := w.put(t, filepath.Join(".local", "bin"), tc.installed)
			var out bytes.Buffer
			if err := ensureHelper(context.Background(), &out, tc.force, tc.force); err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			if got := helperSays(t, local); got != tc.want {
				t.Errorf("%s says %q, want %q\n%s", local, got, tc.want, out.String())
			}
			if _, err := os.Stat(filepath.Join(w.home, ".gleann", "bin", tcasr.HelperName)); err == nil {
				t.Error("a second helper was installed beside the one in use")
			}
			if tc.installed == tc.want && w.requests.Load() != 0 {
				t.Errorf("%d requests for a helper that stays", w.requests.Load())
			}
		})
	}
}

// A build from the source tree comes with its own helper (make asr-helper):
// setting the plugin up fetches nothing. Asked for, the latest release is
// taken and the mismatch is named.
func TestHelperOfABuildFromSource(t *testing.T) {
	w := newHelperWorld(t, "dev", "v2.0.0", "v1.9.0")
	var out bytes.Buffer
	if err := ensureHelper(context.Background(), &out, false, false); err != nil || out.Len() != 0 || w.requests.Load() != 0 {
		t.Fatalf("setup: %v, output %q, %d requests", err, out.String(), w.requests.Load())
	}
	if _, err := tcasr.FindHelper(); err == nil || !strings.Contains(err.Error(), "helper install") {
		t.Errorf("FindHelper: %v, want the command that installs it", err)
	}
	if err := ensureHelper(context.Background(), &out, true, false); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got := helperSays(t, filepath.Join(w.home, ".gleann", "bin", tcasr.HelperName)); got != "2.0.0" {
		t.Errorf("installed %q, want the latest", got)
	}
	if !strings.Contains(out.String(), "may not match") {
		t.Errorf("output: %s", out.String())
	}
}

// GLEANN_ASR_HELPER is the user's choice of helper: it is never replaced.
func TestHelperSetByEnvironmentIsLeftAlone(t *testing.T) {
	w := newHelperWorld(t, "1.9.0", "v1.9.0")
	own := w.put(t, "own", "1.0.0")
	t.Setenv(tcasr.HelperEnv, own)
	var out bytes.Buffer
	if err := ensureHelper(context.Background(), &out, false, false); err != nil || out.Len() != 0 {
		t.Errorf("setup: %v, output %q", err, out.String())
	}
	if err := ensureHelper(context.Background(), &out, true, false); err == nil || !strings.Contains(err.Error(), tcasr.HelperEnv) {
		t.Errorf("asked: %v", err)
	}
	if helperSays(t, own) != "1.0.0" || w.requests.Load() != 0 {
		t.Errorf("helper %q, %d requests", helperSays(t, own), w.requests.Load())
	}
}

// What cannot be fetched does not fail the command that sets the plugin up,
// but the note names the command to run; asked for, it is an error. A release
// without a helper for this platform is no note at all during setup.
func TestHelperThatCannotBeFetched(t *testing.T) {
	w := newHelperWorld(t, "1.7.0", "v1.9.0") // no release v1.7.0 on the server
	var out bytes.Buffer
	ensureHelperQuietly(context.Background())
	_ = ensureHelper(context.Background(), &out, false, false)
	if !strings.Contains(out.String(), "gleann-plugin-sound helper install") {
		t.Errorf("setup note: %q", out.String())
	}
	if err := ensureHelper(context.Background(), &out, true, false); err == nil {
		t.Error("asked: no error for a release that does not exist")
	}
	if _, err := os.Stat(filepath.Join(w.home, ".gleann", "bin", tcasr.HelperName)); err == nil {
		t.Error("something was installed")
	}

	// A release that carries no helper for this platform.
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/tevfik/gleann-plugin-sound/releases/tags/v1.7.0", func(rw http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(rw, `{"tag_name":"v1.7.0","assets":[{"name":"gleann-asr-helper-v1.7.0-plan9-mips.tar.gz","browser_download_url":"http://127.0.0.1:1/x"}]}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	t.Setenv("GLEANN_GITHUB_API", srv.URL)
	out.Reset()
	if err := ensureHelper(context.Background(), &out, false, false); err != nil || out.Len() != 0 {
		t.Errorf("setup on a platform without a helper: %v, output %q", err, out.String())
	}
	if err := ensureHelper(context.Background(), &out, true, false); err == nil || !strings.Contains(err.Error(), "make asr-helper") {
		t.Errorf("asked on a platform without a helper: %v", err)
	}
}
