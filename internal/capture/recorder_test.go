//go:build desktop

package capture

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRecorderNeverOverwritesAndIsPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	path := filepath.Join(dir, "meeting.wav")
	for _, want := range []string{"meeting.wav", "meeting-1.wav", "meeting-2.wav"} {
		r, err := NewRecorder(path)
		if err != nil {
			t.Fatal(err)
		}
		r.Push(make([]int16, 480))
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
		if got := filepath.Base(r.Path()); got != want {
			t.Errorf("wrote %s, want %s", got, want)
		}
		fi, err := os.Stat(r.Path())
		if err != nil || fi.Size() != wavHeaderSize+960 {
			t.Fatalf("%v, %v", fi, err)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
			t.Errorf("mode %v", fi.Mode())
		}
	}
}

func TestRecorderReportsAWriteError(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "a.wav"))
	if err != nil {
		t.Fatal(err)
	}
	w, err := newWAVWriter(f, WhisperSampleRate, WhisperChannels)
	if err != nil {
		t.Fatal(err)
	}
	f.Close() // every later write fails, like a full or vanished disk
	r := startRecorder(f.Name(), w, 100)
	for range 50 {
		r.Push(make([]int16, 1600))
	}
	if err := r.Close(); err == nil || !strings.Contains(err.Error(), "5.0 s missing") {
		t.Fatalf("got %v", err)
	}
}

func TestRecorderReportsDroppedAudio(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.wav")
	w, err := NewIncrementalWAVWriter(path, WhisperSampleRate, WhisperChannels)
	if err != nil {
		t.Fatal(err)
	}
	r := &Recorder{path: path, w: w, ch: make(chan []int16, 1), done: make(chan struct{})}
	r.Push(make([]int16, 1600)) // queued; the disk goroutine does not run yet
	r.Push(make([]int16, 1600)) // no room
	go r.run()
	if err := r.Close(); err == nil || !strings.Contains(err.Error(), "0.1 s missing") {
		t.Fatalf("got %v", err)
	}
}
