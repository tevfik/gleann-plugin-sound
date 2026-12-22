package speaker

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func unitVec() [][]float32 {
	v := make([]float32, 192)
	v[0] = 1
	return [][]float32{v}
}

// Several writers and a reader at once: no voice is lost, no read sees a
// partial file.
func TestRegistryConcurrentUpdates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "speakers.json")
	const writers = 20
	var wg sync.WaitGroup
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := Update(path, func(r *Registry) error { return r.Enroll(fmt.Sprint("voice", i), unitVec()) }); err != nil {
				t.Errorf("update: %v", err)
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	for running := true; running; {
		select {
		case <-done:
			running = false
		default:
			if _, err := LoadRegistry(path); err != nil {
				t.Fatalf("a reader saw a partial file: %v", err)
			}
		}
	}
	r, err := LoadRegistry(path)
	if err != nil || r.Len() != writers {
		t.Fatalf("%d voices, %v; want %d", r.Len(), err, writers)
	}
}

func TestRegistrySaveTightensMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix modes")
	}
	path := filepath.Join(t.TempDir(), "speakers.json")
	if err := os.WriteFile(path, []byte(`{"profiles":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Update(path, func(r *Registry) error { return r.Enroll("a", unitVec()) }); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", fi.Mode())
	}
}

func TestRegistryUpdateErrorWritesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "speakers.json")
	want := errors.New("no")
	if _, err := Update(path, func(*Registry) error { return want }); !errors.Is(err, want) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the file was written: %v", err)
	}
}
