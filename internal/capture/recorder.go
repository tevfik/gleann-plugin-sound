//go:build desktop

package capture

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// recorderQueue is how many capture chunks (30 ms each) may wait for the disk.
const recorderQueue = 1024

// Recorder writes captured 16 kHz mono audio to a WAV file from its own
// goroutine, so a slow disk never blocks the capture callback.
type Recorder struct {
	path    string
	w       *IncrementalWAVWriter
	ch      chan []int16
	done    chan struct{}
	dropped atomic.Int64 // samples that did not reach the file
	err     error        // first write error; read after done
}

// NewRecorder creates the WAV file, readable by its owner only, and the
// directories above it. An existing recording is never overwritten: the file is
// then called name-1.wav, name-2.wav and so on (see Path).
func NewRecorder(path string) (*Recorder, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create the recording's directory: %w", err)
	}
	f, err := createNew(path)
	if err != nil {
		return nil, fmt.Errorf("create the recording: %w", err)
	}
	w, err := newWAVWriter(f, WhisperSampleRate, WhisperChannels)
	if err != nil {
		return nil, err
	}
	return startRecorder(f.Name(), w, recorderQueue), nil
}

func startRecorder(path string, w *IncrementalWAVWriter, queue int) *Recorder {
	r := &Recorder{path: path, w: w, ch: make(chan []int16, queue), done: make(chan struct{})}
	go r.run()
	return r
}

// createNew creates path, or path with the first free number before its
// extension.
func createNew(path string) (*os.File, error) {
	ext := filepath.Ext(path)
	name := path
	for i := 1; ; i++ {
		f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if err == nil || !errors.Is(err, fs.ErrExist) || i > 9999 {
			return f, err
		}
		name = fmt.Sprintf("%s-%d%s", strings.TrimSuffix(path, ext), i, ext)
	}
}

func (r *Recorder) run() {
	defer close(r.done)
	for chunk := range r.ch {
		if r.err != nil {
			r.dropped.Add(int64(len(chunk)))
			continue
		}
		if err := r.w.WritePCM(chunk); err != nil {
			log.Printf("[audio] WARNING: the recording stopped: %v", err)
			r.err = err
			r.dropped.Add(int64(len(chunk)))
		}
	}
	if err := r.w.Close(); r.err == nil {
		r.err = err
	}
}

// Path is the file being written.
func (r *Recorder) Path() string { return r.path }

// Push queues a chunk without blocking; the caller must not change it
// afterwards, nor push after Close.
func (r *Recorder) Push(chunk []int16) {
	select {
	case r.ch <- chunk:
	default:
		r.dropped.Add(int64(len(chunk)))
	}
}

// Close writes what is queued and closes the file. It returns an error when the
// recording is incomplete.
func (r *Recorder) Close() error {
	close(r.ch)
	<-r.done
	lost := float64(r.dropped.Load()) / WhisperSampleRate
	switch {
	case r.err != nil:
		return fmt.Errorf("recording %s is incomplete, %.1f s missing: %w", r.path, lost, r.err)
	case lost > 0:
		return fmt.Errorf("recording %s is incomplete: the disk was too slow, %.1f s missing", r.path, lost)
	}
	return nil
}
