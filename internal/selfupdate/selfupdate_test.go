package selfupdate

import (
	"archive/tar"
	"archive/zip"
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
	"strings"
	"testing"
)

const bin = "gleann-plugin-sound"

func TestIsNewer(t *testing.T) {
	for _, c := range []struct {
		cur, latest string
		newer, ok   bool
	}{
		{"0.1.5", "v0.2.0", true, true},
		{"v0.1.5-dirty", "v0.1.5", false, true},
		{"1.10.0", "v1.9.0", false, true},
		{"dev", "v1.4.0", false, false},
	} {
		n, ok := IsNewer(c.cur, c.latest)
		if n != c.newer || ok != c.ok {
			t.Errorf("IsNewer(%q,%q)=%v,%v", c.cur, c.latest, n, ok)
		}
	}
}

func TestAssetName(t *testing.T) {
	for flavor, infix := range map[string]string{
		"plain": "", "": "", "onnx": "-onnx",
	} {
		for platform, ext := range map[string]string{"linux/amd64": ".tar.gz", "darwin/arm64": ".tar.gz", "windows/amd64": ".zip"} {
			goos, goarch, _ := strings.Cut(platform, "/")
			want := bin + infix + "-v1.0.0-" + goos + "-" + goarch + ext
			if got := assetName(bin, flavor, "v1.0.0", goos, goarch); got != want {
				t.Errorf("assetName(%q, %s) = %q, want %q", flavor, platform, got, want)
			}
		}
	}
}

// release serves a fake GitHub release carrying one asset for flavor.
func release(t *testing.T, flavor, content, sumOverride string) {
	t.Helper()
	asset := AssetName(bin, flavor, "v1.4.0")
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: strings.TrimSuffix(asset, ".tar.gz"), Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg})
	_, _ = tw.Write([]byte(content))
	tw.Close()
	gz.Close()
	sum := sha256.Sum256(buf.Bytes())
	hash := hex.EncodeToString(sum[:])
	if sumOverride != "" {
		hash = sumOverride
	}
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	mux.HandleFunc("/repos/tevfik/"+bin+"/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"tag_name":"v1.4.0","assets":[{"name":%q,"browser_download_url":%q},{"name":"checksums.txt","browser_download_url":%q}]}`,
			asset, srv.URL+"/a", srv.URL+"/c")
	})
	mux.HandleFunc("/a", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(buf.Bytes()) })
	mux.HandleFunc("/c", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintf(w, "%s  %s\n", hash, asset) })
	t.Setenv("GLEANN_GITHUB_API", srv.URL)
}

func TestInstallReplacesBinaryAfterChecksum(t *testing.T) {
	release(t, "onnx", "NEW", "")
	dest := filepath.Join(t.TempDir(), bin)
	_ = os.WriteFile(dest, []byte("OLD"), 0o755)
	rel, err := Latest(context.Background(), "tevfik", bin)
	if err != nil || rel.Tag != "v1.4.0" {
		t.Fatalf("latest: %v %v", rel, err)
	}
	if err := Install(context.Background(), rel, bin, "onnx", dest); err != nil {
		t.Fatalf("install: %v", err)
	}
	if b, _ := os.ReadFile(dest); string(b) != "NEW" {
		t.Fatalf("dest = %q", b)
	}
}

func TestInstallNeverSwapsFlavour(t *testing.T) {
	release(t, "plain", "NEW", "") // only the plain build is published
	dest := filepath.Join(t.TempDir(), bin)
	_ = os.WriteFile(dest, []byte("OLD"), 0o755)
	rel, _ := Latest(context.Background(), "tevfik", bin)
	if err := Install(context.Background(), rel, bin, "onnx", dest); err == nil || !strings.Contains(err.Error(), "-onnx-") {
		t.Fatalf("err = %v", err)
	}
	if b, _ := os.ReadFile(dest); string(b) != "OLD" {
		t.Fatalf("dest = %q", b)
	}
}

func TestInstallKeepsOldBinaryOnChecksumMismatch(t *testing.T) {
	release(t, "plain", "NEW", strings.Repeat("0", 64))
	dir := t.TempDir()
	dest := filepath.Join(dir, bin)
	_ = os.WriteFile(dest, []byte("OLD"), 0o755)
	rel, _ := Latest(context.Background(), "tevfik", bin)
	if err := Install(context.Background(), rel, bin, "plain", dest); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("err = %v", err)
	}
	if b, _ := os.ReadFile(dest); string(b) != "OLD" {
		t.Fatalf("dest = %q", b)
	}
	if es, _ := os.ReadDir(dir); len(es) != 1 {
		t.Errorf("leftover files: %v", es)
	}
}

// A release that is still being published (or was altered) has no usable
// checksum; its archive must not be installed unchecked.
func TestInstallRefusesAReleaseWithoutChecksum(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Release)
	}{
		{"no checksums.txt", func(r *Release) { r.Assets = r.Assets[:1] }},
		{"asset not listed", func(r *Release) { r.Assets[0].Name = AssetName(bin, "onnx", r.Tag) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			release(t, "plain", "NEW", "")
			dest := filepath.Join(t.TempDir(), bin)
			_ = os.WriteFile(dest, []byte("OLD"), 0o755)
			rel, err := Latest(context.Background(), "tevfik", bin)
			if err != nil {
				t.Fatal(err)
			}
			tc.edit(rel)
			flavor := "plain"
			if tc.name == "asset not listed" {
				flavor = "onnx"
			}
			if err := Install(context.Background(), rel, bin, flavor, dest); err == nil || !strings.Contains(err.Error(), "no checksum") {
				t.Fatalf("err = %v", err)
			}
			if b, _ := os.ReadFile(dest); string(b) != "OLD" {
				t.Fatalf("dest = %q", b)
			}
		})
	}
}

// The archives for Windows are zip files.
func TestExtractZip(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range map[string]string{"README.txt": "no", bin + "-v1.4.0-windows-amd64.exe": "NEW"} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(content))
	}
	zw.Close()
	dest := filepath.Join(t.TempDir(), "new.exe")
	if err := extractZip(buf.Bytes(), bin, dest); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dest); string(b) != "NEW" {
		t.Errorf("extracted %q", b)
	}
	if err := extractZip(buf.Bytes(), "other-program", dest); err == nil {
		t.Error("an archive without the program was accepted")
	}
}

// A program that is not installed yet (the helper on a first run) is created,
// with its directory.
func TestInstallCreatesAMissingDestination(t *testing.T) {
	release(t, "", "NEW", "")
	dest := filepath.Join(t.TempDir(), "bin", bin)
	rel, err := Latest(context.Background(), "tevfik", bin)
	if err != nil {
		t.Fatal(err)
	}
	if !HasAsset(rel, bin, "") || HasAsset(rel, bin, "onnx") {
		t.Errorf("HasAsset: plain %v, onnx %v", HasAsset(rel, bin, ""), HasAsset(rel, bin, "onnx"))
	}
	if err := Install(context.Background(), rel, bin, "", dest); err != nil {
		t.Fatalf("install: %v", err)
	}
	st, err := os.Stat(dest)
	if err != nil || st.Mode().Perm()&0o100 == 0 {
		t.Fatalf("dest: %v %v", st, err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(dest), "*")); len(left) != 1 {
		t.Errorf("left behind: %v", left)
	}
}

func TestByTagAsksForThatRelease(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/tevfik/"+bin+"/releases/tags/v1.2.3" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"tag_name":"v1.2.3","assets":[]}`)
	}))
	defer srv.Close()
	t.Setenv("GLEANN_GITHUB_API", srv.URL)
	if rel, err := ByTag(context.Background(), "tevfik", bin, "v1.2.3"); err != nil || rel.Tag != "v1.2.3" {
		t.Fatalf("%v %v", rel, err)
	}
	if _, err := ByTag(context.Background(), "tevfik", bin, "v9.9.9"); err == nil {
		t.Error("a release that does not exist was returned")
	}
}
