package config

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// DownloadProgress reports granular download progress.
type DownloadProgress struct {
	ModelName  string
	FileName   string
	BytesRead  int64 // Current bytes downloaded for this file
	TotalBytes int64 // Total expected bytes for this file (-1 if unknown)
	Percent    float64
	SpeedBPS   float64 // Estimated bytes/second
	Done       bool
	Error      error
	Message    string
}

// AllAvailableModels returns every model supported for transcription or VAD.
func AllAvailableModels() []WhisperModel {
	var all []WhisperModel
	all = append(all, SileroVADModel(), SileroVADGGUFModel())
	all = append(all, AvailableGGUFModels()...)
	all = append(all, AvailableNemotronModels()...)
	all = append(all, AvailableRefineModels()...)
	all = append(all, AvailableTinyASRModels()...)
	return all
}

// FindModel looks up an available model by name or filename
// (case-insensitive). An id of the catalog of the engines that no longer exist
// ("base", "small-q5_1", "onnx-base", "nemotron-3.5-asr-int4") names its
// successor, so that "models download base" keeps working.
func FindModel(name string) *WhisperModel {
	name = strings.TrimSpace(strings.ToLower(name))
	for _, m := range AllAvailableModels() {
		if strings.ToLower(m.Name) == name || strings.ToLower(m.FileName) == name {
			return &m
		}
	}
	for _, file := range []string{name, "ggml-" + name + ".bin", "whisper-" + strings.TrimPrefix(name, "onnx-") + "-onnx", name + "-onnx"} {
		if m, ok := Successor(file); ok {
			return &m
		}
	}
	return nil
}

// RemoveDownloadedModels deletes the installed files of the catalog and the
// directory of the TinyASR language packs, and takes them out of the model
// list of sound.json. Everything else in ModelsDir stays: other gleann plugins
// keep their models there too, and users their own files. It returns the
// number of files deleted.
func RemoveDownloadedModels() (int, error) {
	n := 0
	remove := func(path string) error {
		err := os.Remove(path)
		if err == nil {
			n++
		} else if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		return err
	}
	for _, m := range AllAvailableModels() {
		if err := remove(ModelPath(m.FileName)); err != nil {
			return n, err
		}
	}
	if ents, err := os.ReadDir(TinyASRPath()); err == nil {
		n += len(ents)
	}
	if err := os.RemoveAll(TinyASRPath()); err != nil {
		return n, err
	}
	cfg := loadFile()
	if cfg == nil {
		return n, nil
	}
	kept := slices.DeleteFunc(slices.Clone(cfg.Models), func(e ModelEntry) bool {
		_, err := os.Stat(ExpandPath(e.Path))
		return errors.Is(err, os.ErrNotExist)
	})
	if len(kept) == len(cfg.Models) {
		return n, nil
	}
	cfg.Models = kept
	return n, Save(cfg)
}

// DownloadModelWithProgress downloads a WhisperModel with detailed progress updates.
func DownloadModelWithProgress(model WhisperModel, cb func(DownloadProgress)) error {
	return DownloadModelContext(context.Background(), model, cb)
}

// DownloadModelContext is DownloadModelWithProgress that stops when ctx ends.
func DownloadModelContext(ctx context.Context, model WhisperModel, cb func(DownloadProgress)) error {
	// The files it needs come first: a model whose own file is there is complete.
	for _, f := range supportFiles(model) {
		if err := DownloadModelContext(ctx, f, cb); err != nil {
			return err
		}
	}
	dest := ModelPath(model.FileName)
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Errorf("create models dir: %w", err)
	}
	if _, err := os.Stat(dest); err == nil {
		if cb != nil {
			cb(DownloadProgress{
				ModelName: model.DisplayName,
				FileName:  model.FileName,
				Done:      true,
				Message:   fmt.Sprintf("%s already exists, skipping", model.FileName),
			})
		}
		return nil
	}

	if cb != nil {
		cb(DownloadProgress{
			ModelName: model.DisplayName,
			FileName:  model.FileName,
			Message:   fmt.Sprintf("Downloading %s (%s)...", model.DisplayName, model.Size),
		})
	}

	return httpDownload(ctx, model.URL, dest, model.SHA256, func(read, total int64, speed float64) {
		if cb != nil {
			pct := 0.0
			if total > 0 {
				pct = float64(read) / float64(total) * 100
			}
			cb(DownloadProgress{
				ModelName:  model.DisplayName,
				FileName:   model.FileName,
				BytesRead:  read,
				TotalBytes: total,
				Percent:    pct,
				SpeedBPS:   speed,
			})
		}
	})
}

// HTTPDownloadWithProgress fetches a URL with progress reporting and writes atomically to dest.
// It does not check the content; catalog downloads use HTTPDownloadVerified.
func HTTPDownloadWithProgress(url, dest string, progress func(read, total int64, speed float64)) error {
	return HTTPDownloadVerified(url, dest, "", progress)
}

// HTTPDownloadVerified is HTTPDownloadWithProgress plus a sha256 check: the
// body is hashed while it streams into dest+".tmp", and unless the digest
// equals wantSHA256 (hex, case-insensitive) the .tmp is removed, dest is not
// created and the error names the file, got and want. An empty wantSHA256
// downloads without a check. A server that sends nothing for
// downloadIdleTimeout ends the download with an error.
func HTTPDownloadVerified(url, dest, wantSHA256 string, progress func(read, total int64, speed float64)) error {
	return httpDownload(context.Background(), url, dest, wantSHA256, progress)
}

func httpDownload(ctx context.Context, url, dest, wantSHA256 string, progress func(read, total int64, speed float64)) error {
	body, err := getIdle(ctx, url)
	if err != nil {
		return err
	}
	defer body.Close()
	resp := body.resp

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d for %s", resp.StatusCode, url)
	}

	// A temp file of its own in the destination directory: two downloads of
	// the same model (CLI and server) must not write into one file, and the
	// final rename stays atomic. Stale "<dest>.tmp" files of older versions
	// are left alone.
	f, err := os.CreateTemp(filepath.Dir(dest), filepath.Base(dest)+".*.tmp")
	if err != nil {
		return err
	}
	tmpFile := f.Name()

	h := sha256.New()
	total := resp.ContentLength
	var read int64
	buf := make([]byte, 64*1024) // 64 KB chunks
	start := time.Now()
	lastReport := time.Now()

	for {
		n, rErr := body.Read(buf)
		if n > 0 {
			if _, wErr := f.Write(buf[:n]); wErr != nil {
				f.Close()
				os.Remove(tmpFile)
				return wErr
			}
			h.Write(buf[:n])
			read += int64(n)

			now := time.Now()
			if progress != nil && (now.Sub(lastReport) >= 150*time.Millisecond || rErr != nil) {
				elapsed := now.Sub(start).Seconds()
				speed := 0.0
				if elapsed > 0 {
					speed = float64(read) / elapsed
				}
				progress(read, total, speed)
				lastReport = now
			}
		}
		if rErr != nil {
			if rErr == io.EOF {
				break
			}
			f.Close()
			os.Remove(tmpFile)
			return rErr
		}
	}

	if err := f.Close(); err != nil {
		os.Remove(tmpFile)
		return err
	}

	if wantSHA256 != "" {
		if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, wantSHA256) {
			os.Remove(tmpFile)
			return fmt.Errorf("sha256 mismatch for %s: got %s, want %s", filepath.Base(dest), got, strings.ToLower(wantSHA256))
		}
	}

	// CreateTemp makes the file 0600; a model is a normal readable file.
	_ = os.Chmod(tmpFile, 0o644)
	if err := os.Rename(tmpFile, dest); err != nil {
		os.Remove(tmpFile)
		return err
	}
	cleanStaleTemps(dest, 24*time.Hour)
	return nil
}

// cleanStaleTemps removes temp files that interrupted downloads of dest left
// behind ("<base>.<random>.tmp" and the "<base>.tmp" of older versions), but
// only those not modified for maxAge: a younger one may belong to a download
// running in another process.
func cleanStaleTemps(dest string, maxAge time.Duration) {
	base := filepath.Base(dest)
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(dest), globEscape(base)+".*.tmp"))
	matches = append(matches, dest+".tmp")
	for _, m := range matches {
		if fi, err := os.Stat(m); err == nil && fi.Mode().IsRegular() && time.Since(fi.ModTime()) > maxAge {
			os.Remove(m)
		}
	}
}

// globEscape quotes the glob metacharacters of a file name.
func globEscape(s string) string {
	return strings.NewReplacer("*", "[*]", "?", "[?]", "[", "[[]").Replace(s)
}
