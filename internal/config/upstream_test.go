package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"text/tabwriter"
	"time"
)

// TestUpstreamModelPins is a report for maintainers, not a CI test. It asks
// Hugging Face, GitHub and NuGet whether anything upstream moved since the
// pins in pins.go were made:
//
//	GLEANN_SOUND_CHECK_UPSTREAM=1 go test ./internal/config -run TestUpstreamModelPins -v
//
// It passes whatever it finds and fails only when an API cannot be reached.
// GITHUB_TOKEN and HF_TOKEN are used when set (rate limits); they are never
// printed.

const upstreamStatusChanged = "FILE CHANGED"

var hfURL = regexp.MustCompile(`^https://huggingface\.co/(.+?)/resolve/([0-9a-f]{40})/(.+)$`)

type upstreamRow struct{ id, file, pinned, head, status string }

func upstreamGet(url string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	switch {
	case strings.Contains(url, "huggingface.co") && os.Getenv("HF_TOKEN") != "":
		req.Header.Set("Authorization", "Bearer "+os.Getenv("HF_TOKEN"))
	case strings.Contains(url, "github.com") && os.Getenv("GITHUB_TOKEN") != "":
		req.Header.Set("Authorization", "Bearer "+os.Getenv("GITHUB_TOKEN"))
	}
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("HTTP %d for %s", resp.StatusCode, url)
	}
	return resp, nil
}

func upstreamJSON(url string, v any) error {
	resp, err := upstreamGet(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(v)
}

func upstreamHash(url string) (string, error) {
	resp, err := upstreamGet(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	h := sha256.New()
	if _, err := io.Copy(h, resp.Body); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

type hfEntry struct {
	Type string `json:"type"`
	Path string `json:"path"`
	LFS  *struct {
		OID string `json:"oid"`
	} `json:"lfs"`
}

func TestUpstreamModelPins(t *testing.T) {
	if os.Getenv("GLEANN_SOUND_CHECK_UPSTREAM") == "" {
		t.Skip("set GLEANN_SOUND_CHECK_UPSTREAM=1 to query upstream (network)")
	}

	type pinned struct{ id, file, repo, rev, path, sha string }
	var pins []pinned
	var silero *WhisperModel
	for _, m := range AllAvailableModels() {
		m := m
		add := func(file, url, sha string) {
			if g := hfURL.FindStringSubmatch(url); g != nil {
				pins = append(pins, pinned{m.Name, file, g[1], g[2], g[3], sha})
			}
		}
		if m.IsBundle() {
			for _, bf := range m.BundleFiles {
				add(bf.Name, bf.URL, bf.SHA256)
			}
		} else if m.Name == "silero-vad" {
			silero = &m
		} else {
			add(m.FileName, m.URL, m.SHA256)
		}
	}

	var rows []upstreamRow
	heads := map[string]string{}
	trees := map[string]map[string]hfEntry{}
	hashed := map[string]string{}
	for _, p := range pins {
		if _, ok := heads[p.repo]; !ok {
			var rev struct {
				SHA string `json:"sha"`
			}
			if err := upstreamJSON("https://huggingface.co/api/models/"+p.repo+"/revision/main", &rev); err != nil {
				t.Errorf("%s: %v", p.repo, err)
				heads[p.repo] = ""
				continue
			}
			heads[p.repo] = rev.SHA
			var tree []hfEntry
			if err := upstreamJSON("https://huggingface.co/api/models/"+p.repo+"/tree/"+rev.SHA+"?recursive=1", &tree); err != nil {
				t.Errorf("%s tree: %v", p.repo, err)
			}
			trees[p.repo] = map[string]hfEntry{}
			for _, e := range tree {
				trees[p.repo][e.Path] = e
			}
		}
		head := heads[p.repo]
		if head == "" {
			continue
		}
		e, ok := trees[p.repo][p.path]
		var headSHA string
		switch {
		case !ok:
			headSHA = "(removed)"
		case e.LFS != nil:
			headSHA = e.LFS.OID
		default: // small file without an LFS oid: hash it at the head revision
			url := "https://huggingface.co/" + p.repo + "/resolve/" + head + "/" + p.path
			if h, done := hashed[url]; done {
				headSHA = h
			} else {
				h, err := upstreamHash(url)
				if err != nil {
					t.Errorf("%s: %v", url, err)
					continue
				}
				hashed[url], headSHA = h, h
			}
		}
		status := "same"
		switch {
		case headSHA != p.sha:
			status = upstreamStatusChanged
		case head != p.rev:
			status = "repo moved, file unchanged"
		}
		rows = append(rows, upstreamRow{p.id, p.file, short(p.rev) + " " + short(p.sha), short(head) + " " + short(headSHA), status})
	}

	if silero != nil {
		var rel struct {
			Tag string `json:"tag_name"`
		}
		if err := upstreamJSON("https://api.github.com/repos/snakers4/silero-vad/releases/latest", &rel); err != nil {
			t.Errorf("silero releases: %v", err)
		} else {
			fileAt := func(tag string) (string, error) {
				return upstreamHash("https://github.com/snakers4/silero-vad/raw/" + tag + "/src/silero_vad/data/silero_vad.onnx")
			}
			pinnedNow, err := fileAt(sileroTag)
			if err != nil {
				t.Errorf("silero %s: %v", sileroTag, err)
			} else {
				st := "same"
				if pinnedNow != silero.SHA256 {
					st = upstreamStatusChanged + " (tag was moved)"
				}
				rows = append(rows, upstreamRow{"silero-vad", "silero_vad.onnx", sileroTag + " " + short(silero.SHA256), sileroTag + " " + short(pinnedNow), st})
			}
			if rel.Tag != sileroTag {
				h, err := fileAt(rel.Tag)
				if err != nil {
					t.Errorf("silero %s: %v", rel.Tag, err)
				} else {
					rows = append(rows, upstreamRow{"silero-vad", "silero_vad.onnx", sileroTag + " " + short(silero.SHA256), rel.Tag + " " + short(h), "new release " + rel.Tag + " (sha256 " + h + ")"})
				}
			}
		}
	}

	// ONNX Runtime: report only; an upgrade is a separate decision.
	var idx struct {
		Versions []string `json:"versions"`
	}
	if err := upstreamJSON("https://api.nuget.org/v3-flatcontainer/microsoft.ml.onnxruntime/index.json", &idx); err != nil {
		t.Errorf("nuget: %v", err)
	} else {
		latest := ""
		for _, v := range idx.Versions {
			if !strings.ContainsAny(v, "-+") && versionLess(latest, v) {
				latest = v
			}
		}
		st := "same"
		if latest != ONNXRuntimeVersion {
			st = "newer version exists (report only)"
		}
		rows = append(rows, upstreamRow{"onnxruntime", "microsoft.ml.onnxruntime.nupkg", ONNXRuntimeVersion + " " + short(onnxRuntimeNupkgSHA256), latest, st})
	}

	sort.SliceStable(rows, func(i, j int) bool { return rows[i].id < rows[j].id })
	var sb strings.Builder
	w := tabwriter.NewWriter(&sb, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "MODEL\tFILE\tPINNED (rev sha)\tUPSTREAM HEAD (rev sha)\tSTATUS")
	changed := 0
	for _, r := range rows {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", r.id, r.file, r.pinned, r.head, r.status)
		if strings.HasPrefix(r.status, upstreamStatusChanged) || strings.HasPrefix(r.status, "new release") {
			changed++
		}
	}
	w.Flush()
	t.Logf("upstream model pins (TitaNet: see cmd/gleann-plugin-sound TestUpstreamSpeakerPin)\n%s\n%d row(s) need attention", sb.String(), changed)
}

// versionLess compares dotted numeric versions; "" is smaller than anything.
func versionLess(a, b string) bool {
	if a == "" {
		return true
	}
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}
