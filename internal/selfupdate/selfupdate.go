// Package selfupdate replaces the running plugin binary with the latest
// GitHub release of the same repository.
package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// APIBase is the GitHub REST root. GLEANN_GITHUB_API overrides it (mirror,
// GitHub Enterprise, tests).
func APIBase() string {
	if v := os.Getenv("GLEANN_GITHUB_API"); v != "" {
		return strings.TrimRight(v, "/")
	}
	return "https://api.github.com"
}

type Asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

type Release struct {
	Tag    string  `json:"tag_name"`
	Assets []Asset `json:"assets"`
}

var client = &http.Client{Timeout: 10 * time.Minute}

func get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("GET %s: HTTP %d", url, resp.StatusCode)
	}
	return resp, nil
}

// Latest returns the latest published release of owner/repo.
func Latest(ctx context.Context, owner, repo string) (*Release, error) {
	return fetchRelease(ctx, fmt.Sprintf("%s/repos/%s/%s/releases/latest", APIBase(), owner, repo), owner, repo)
}

// ByTag returns the release of owner/repo that carries tag.
func ByTag(ctx context.Context, owner, repo, tag string) (*Release, error) {
	return fetchRelease(ctx, fmt.Sprintf("%s/repos/%s/%s/releases/tags/%s", APIBase(), owner, repo, tag), owner, repo)
}

func fetchRelease(ctx context.Context, url, owner, repo string) (*Release, error) {
	resp, err := get(ctx, url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var rel Release
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, err
	}
	if rel.Tag == "" {
		return nil, fmt.Errorf("release of %s/%s has no tag", owner, repo)
	}
	return &rel, nil
}

var versionRe = regexp.MustCompile(`v?(\d+)\.(\d+)\.(\d+)`)

func parse(s string) (v [3]int, ok bool) {
	m := versionRe.FindStringSubmatch(s)
	if m == nil {
		return v, false
	}
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return v, true
}

// IsNewer reports whether latest is higher than current; ok is false when
// either has no MAJOR.MINOR.PATCH.
func IsNewer(current, latest string) (newer, ok bool) {
	c, okC := parse(current)
	l, okL := parse(latest)
	if !okC || !okL {
		return false, false
	}
	for i := range c {
		if c[i] != l[i] {
			return l[i] > c[i], true
		}
	}
	return false, true
}

// AssetName is the release asset for a build flavour on this platform, as
// release.yml names it: gleann-plugin-sound[-<flavor>]-<tag>-<os>-<arch>.tar.gz,
// or .zip for Windows. The plain build has no flavour infix.
func AssetName(binary, flavor, tag string) string {
	return assetName(binary, flavor, tag, runtime.GOOS, runtime.GOARCH)
}

func assetName(binary, flavor, tag, goos, goarch string) string {
	infix := ""
	if flavor != "" && flavor != "plain" {
		infix = "-" + flavor
	}
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("%s%s-%s-%s-%s%s", binary, infix, tag, goos, goarch, ext)
}

// pickAsset finds the asset of the same flavour as the running binary. It
// never substitutes another flavour: an onnx build swapped for a plain one
// would silently lose speaker names.
func pickAsset(rel *Release, binary, flavor string) (Asset, error) {
	want := AssetName(binary, flavor, rel.Tag)
	for _, a := range rel.Assets {
		if a.Name == want {
			return a, nil
		}
	}
	return Asset{}, fmt.Errorf("release %s has no %q build for %s/%s (expected %s)",
		rel.Tag, flavor, runtime.GOOS, runtime.GOARCH, want)
}

// HasAsset reports whether rel publishes binary in this flavour for this
// platform.
func HasAsset(rel *Release, binary, flavor string) bool {
	_, err := pickAsset(rel, binary, flavor)
	return err == nil
}

// expectedSum returns the published sha256 of asset. A release without a
// checksums file, or one that does not list the asset, is an error: the release
// is incomplete (still being published) or was tampered with.
func expectedSum(ctx context.Context, rel *Release, asset string) (string, error) {
	for _, a := range rel.Assets {
		n := strings.ToLower(a.Name)
		if n != "checksums.txt" && n != "sha256sums" && n != "sha256sums.txt" {
			continue
		}
		resp, err := get(ctx, a.URL)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			f := strings.Fields(sc.Text())
			if len(f) >= 2 && strings.TrimPrefix(f[1], "*") == asset {
				return strings.ToLower(f[0]), nil
			}
		}
		if err := sc.Err(); err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("release %s publishes no checksum for %s", rel.Tag, asset)
}

// Install downloads the release asset of this flavour and platform, verifies it against
// the published checksums and replaces dest with it, or creates dest when
// there is none yet. Without a matching checksum nothing is installed. The old
// file is restored on failure.
func Install(ctx context.Context, rel *Release, binary, flavor, dest string) error {
	asset, err := pickAsset(rel, binary, flavor)
	if err != nil {
		return err
	}
	want, err := expectedSum(ctx, rel, asset.Name)
	if err != nil {
		return fmt.Errorf("checksums: %w", err)
	}
	resp, err := get(ctx, asset.URL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	h := sha256.Sum256(data)
	if got := hex.EncodeToString(h[:]); got != want {
		return fmt.Errorf("checksum mismatch for %s: got %s, want %s", asset.Name, got, want)
	}

	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(dest), "."+filepath.Base(dest)+".new")
	defer os.Remove(tmp)
	if strings.HasSuffix(asset.Name, ".zip") {
		err = extractZip(data, binary, tmp)
	} else {
		err = extractTarGz(data, binary, tmp)
	}
	if err != nil {
		return err
	}
	// A running program cannot be overwritten on every system, so the old
	// file is moved aside first.
	old := dest + ".old"
	_ = os.Remove(old)
	existed := true
	if err := os.Rename(dest, old); err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("move old binary aside: %w", err)
		}
		existed = false
	}
	if err := os.Rename(tmp, dest); err != nil {
		if existed {
			_ = os.Rename(old, dest)
		}
		return fmt.Errorf("install new binary: %w", err)
	}
	if existed {
		_ = os.Remove(old)
	}
	return nil
}

func extractTarGz(archive []byte, binary, dest string) error {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return fmt.Errorf("no %s executable in the archive", binary)
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg || !strings.HasPrefix(filepath.Base(h.Name), binary) {
			continue
		}
		return writeExecutable(dest, tr)
	}
}

func extractZip(archive []byte, binary, dest string) error {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return err
	}
	for _, f := range zr.File {
		if !f.Mode().IsRegular() || !strings.HasPrefix(filepath.Base(f.Name), binary) {
			continue
		}
		in, err := f.Open()
		if err != nil {
			return err
		}
		defer in.Close()
		return writeExecutable(dest, in)
	}
	return fmt.Errorf("no %s executable in the archive", binary)
}

func writeExecutable(dest string, r io.Reader) error {
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, r); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
