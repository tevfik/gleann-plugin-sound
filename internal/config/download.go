package config

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DownloadProgress reports granular download progress.
type DownloadProgress struct {
	ModelName  string
	FileName   string
	FileIndex  int   // 1-based, e.g. 2 for 2nd file of 8
	TotalFiles int   // Total files in bundle (1 for single file)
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
	all = append(all, SileroVADModel())
	all = append(all, AvailableModels()...)
	all = append(all, AvailableONNXModels()...)
	all = append(all, AvailableNemotronModels()...)
	all = append(all, AvailableRefineModels()...)
	return all
}

// FindModel looks up an available model by name or filename (case-insensitive).
func FindModel(name string) *WhisperModel {
	name = strings.TrimSpace(strings.ToLower(name))
	for _, m := range AllAvailableModels() {
		if strings.ToLower(m.Name) == name ||
			strings.ToLower(m.FileName) == name ||
			strings.ToLower(strings.TrimSuffix(m.FileName, ".bin")) == name ||
			strings.ToLower(strings.TrimPrefix(m.FileName, "ggml-")) == name {
			return &m
		}
	}
	return nil
}

// DownloadModel downloads a WhisperModel into ~/.gleann/models with optional text callback.
func DownloadModel(model WhisperModel, onProgress func(string)) error {
	return DownloadModelWithProgress(model, func(p DownloadProgress) {
		if onProgress != nil && p.Message != "" {
			onProgress(p.Message)
		}
	})
}

// DownloadModelWithProgress downloads a WhisperModel with detailed progress updates.
func DownloadModelWithProgress(model WhisperModel, cb func(DownloadProgress)) error {
	return DownloadModelContext(context.Background(), model, cb)
}

// DownloadModelContext is DownloadModelWithProgress that stops when ctx ends.
func DownloadModelContext(ctx context.Context, model WhisperModel, cb func(DownloadProgress)) error {
	dir := ModelsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create models dir: %w", err)
	}

	if model.Retired != "" {
		if missing := retiredMissing(model); len(missing) > 0 {
			return fmt.Errorf("%s: upstream repository is no longer available (HTTP 401); missing %s",
				model.Name, strings.Join(missing, ", "))
		}
	}

	if model.IsBundle() {
		bundleDir := ModelPath(model.FileName)
		if err := os.MkdirAll(bundleDir, 0o755); err != nil {
			return fmt.Errorf("create bundle dir: %w", err)
		}

		totalFiles := len(model.BundleFiles)
		for idx, bf := range model.BundleFiles {
			fileIndex := idx + 1
			dest := filepath.Join(bundleDir, bf.Name)
			if _, err := os.Stat(dest); err == nil {
				if cb != nil {
					cb(DownloadProgress{
						ModelName:  model.DisplayName,
						FileName:   bf.Name,
						FileIndex:  fileIndex,
						TotalFiles: totalFiles,
						Done:       true,
						Message:    fmt.Sprintf("[%d/%d] %s already exists, skipping", fileIndex, totalFiles, bf.Name),
					})
				}
				continue
			}

			if cb != nil {
				cb(DownloadProgress{
					ModelName:  model.DisplayName,
					FileName:   bf.Name,
					FileIndex:  fileIndex,
					TotalFiles: totalFiles,
					Message:    fmt.Sprintf("[%d/%d] Downloading %s...", fileIndex, totalFiles, bf.Name),
				})
			}

			err := httpDownload(ctx, bf.URL, dest, bf.SHA256, func(read, total int64, speed float64) {
				if cb != nil {
					pct := 0.0
					if total > 0 {
						pct = float64(read) / float64(total) * 100
					}
					cb(DownloadProgress{
						ModelName:  model.DisplayName,
						FileName:   bf.Name,
						FileIndex:  fileIndex,
						TotalFiles: totalFiles,
						BytesRead:  read,
						TotalBytes: total,
						Percent:    pct,
						SpeedBPS:   speed,
					})
				}
			})
			if err != nil {
				return fmt.Errorf("%s: %w", bf.Name, err)
			}
		}
		return nil
	}

	dest := ModelPath(model.FileName)
	if _, err := os.Stat(dest); err == nil {
		if cb != nil {
			cb(DownloadProgress{
				ModelName:  model.DisplayName,
				FileName:   model.FileName,
				FileIndex:  1,
				TotalFiles: 1,
				Done:       true,
				Message:    fmt.Sprintf("%s already exists, skipping", model.FileName),
			})
		}
		return nil
	}

	if cb != nil {
		cb(DownloadProgress{
			ModelName:  model.DisplayName,
			FileName:   model.FileName,
			FileIndex:  1,
			TotalFiles: 1,
			Message:    fmt.Sprintf("Downloading %s (%s)...", model.DisplayName, model.Size),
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
				FileIndex:  1,
				TotalFiles: 1,
				BytesRead:  read,
				TotalBytes: total,
				Percent:    pct,
				SpeedBPS:   speed,
			})
		}
	})
}

// HTTPDownload fetches a URL and writes it to dest atomically via a .tmp file.
func HTTPDownload(url, dest string) error {
	return HTTPDownloadWithProgress(url, dest, nil)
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

// retiredMissing lists the files of a retired model that are not on disk (the
// model is not downloadable, so a complete copy is a no-op and anything less
// is an error).
func retiredMissing(m WhisperModel) []string {
	if !m.IsBundle() {
		if _, err := os.Stat(ModelPath(m.FileName)); err != nil {
			return []string{m.FileName}
		}
		return nil
	}
	var missing []string
	for _, bf := range m.BundleFiles {
		if _, err := os.Stat(filepath.Join(ModelPath(m.FileName), bf.Name)); err != nil {
			missing = append(missing, bf.Name)
		}
	}
	return missing
}
