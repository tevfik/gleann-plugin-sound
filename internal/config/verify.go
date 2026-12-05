package config

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Verification states of an installed catalog file.
const (
	VerifyOK       = "ok"       // sha256 equals the pin
	VerifyMismatch = "mismatch" // sha256 differs from the pin and from every older pin
	VerifyOlder    = "older"    // sha256 equals a pin the catalog used before
	VerifyMissing  = "missing"  // the file is not installed
	VerifyUnpinned = "unpinned" // the catalog entry has no sha256
)

// previousSHA256 lists the hashes a file had in earlier catalog pins, keyed by
// the path below the models directory ("name.bin" or "bundle-dir/file"). When
// a pin is updated, the old hash is added here, so installs that still hold
// the old file are reported as "older", not as damaged.
//
// silero_vad.onnx: before the pin the catalog downloaded raw/master, which
// served the file of the silero-vad release current at the time. These are the
// files of the tags that carry the model at src/silero_vad/data (hashed from
// the tags): v6.2 to v6.2.3, v6.0 and v6.1, v5.0.1b3 to v5.1.2.
var previousSHA256 = map[string][]string{
	"silero_vad.onnx": {
		"1a153a22f4509e292a94e67d6f9b85e8deb25b4988682b7e174c65279d8788e3", // v6.2 - v6.2.3
		"597d30b3ec076608d059477bb14cfeffdf951bf5cae370d38f65d33bbfe82004", // v6.0, v6.1
		"2623a2953f6ff3d2c1e61740c6cdb7168133479b267dfef114a4a3cc5bdd788f", // v5.0.1b3 - v5.1.2
	},
}

// FileCheck is the result of verifying one installed file.
type FileCheck struct {
	Model  string // catalog id
	File   string // path below the models directory, slash separated
	Path   string // absolute path
	Status string // Verify* constant
	Got    string // sha256 of the file on disk ("" when missing)
	Want   string // pinned sha256 ("" when unpinned)
}

// HashFile returns the hex sha256 of a file.
func HashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// VerifyModel hashes the installed files of m under ModelsDir and compares
// them with the catalog pins. It only reads: nothing is deleted, repaired or
// downloaded.
func VerifyModel(m WhisperModel) []FileCheck {
	type item struct{ rel, want string }
	var items []item
	if m.IsBundle() {
		for _, bf := range m.BundleFiles {
			items = append(items, item{m.FileName + "/" + bf.Name, bf.SHA256})
		}
	} else {
		items = append(items, item{m.FileName, m.SHA256})
	}
	out := make([]FileCheck, 0, len(items))
	for _, it := range items {
		c := FileCheck{Model: m.Name, File: it.rel, Path: ModelPath(filepath.FromSlash(it.rel)), Want: strings.ToLower(it.want)}
		got, err := HashFile(c.Path)
		switch {
		case err != nil && os.IsNotExist(err):
			c.Status = VerifyMissing
		case err != nil:
			c.Status = VerifyMismatch
			c.Got = "unreadable: " + err.Error()
		default:
			c.Got = got
			c.Status = classify(it.rel, got, c.Want)
		}
		out = append(out, c)
	}
	return out
}

func classify(rel, got, want string) string {
	switch {
	case want == "":
		return VerifyUnpinned
	case strings.EqualFold(got, want):
		return VerifyOK
	}
	for _, old := range previousSHA256[rel] {
		if strings.EqualFold(got, old) {
			return VerifyOlder
		}
	}
	return VerifyMismatch
}

// String formats a check as one report line.
func (c FileCheck) String() string {
	switch c.Status {
	case VerifyMismatch:
		return fmt.Sprintf("mismatch  %s  got %s  want %s", c.File, c.Got, c.Want)
	case VerifyOlder:
		return fmt.Sprintf("older     %s  older pinned version (sha256 %s); the catalog now pins %s", c.File, c.Got, c.Want)
	case VerifyUnpinned:
		return fmt.Sprintf("unpinned  %s  sha256 %s (the catalog has no pin for it)", c.File, c.Got)
	case VerifyMissing:
		return fmt.Sprintf("missing   %s", c.File)
	}
	return fmt.Sprintf("ok        %s", c.File)
}
