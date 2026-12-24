package speaker

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/tevfik/gleann-plugin-sound/internal/datadir"
	"github.com/tevfik/gleann-plugin-sound/internal/fsutil"
)

// Profile is an enrolled voice: the normalised mean of its sample embeddings.
type Profile struct {
	Name    string    `json:"name"`
	Vec     []float32 `json:"vec"`
	Samples int       `json:"samples"`
}

// Registry stores enrolled voices in ~/.gleann/speakers.json.
type Registry struct {
	mu       sync.RWMutex
	path     string
	Profiles []Profile `json:"profiles"`
}

// DefaultPath is ~/.gleann/speakers.json.
func DefaultPath() string {
	return datadir.Path("speakers.json")
}

// LoadRegistry reads the file; a missing file is an empty registry.
func LoadRegistry(path string) (*Registry, error) {
	r := &Registry{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, r); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return r, nil
}

// Save replaces the file atomically (0600, also when an older file was more
// open: voice prints are personal data). To change an existing registry use
// Update.
func (r *Registry) Save() error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if err := os.MkdirAll(filepath.Dir(r.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(r.path, data, 0o600)
}

// Update changes the registry at path as one step: under a lock shared with
// other processes it reads the file, applies change and saves. Every writer
// goes through it, so two of them (the TUI and an enrolment, say) cannot undo
// each other's work. Nothing is written when change returns an error.
func Update(path string, change func(*Registry) error) (*Registry, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	unlock, err := fsutil.Lock(path)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	defer unlock()
	r, err := LoadRegistry(path)
	if err != nil {
		return nil, err
	}
	if err := change(r); err != nil {
		return nil, err
	}
	return r, r.Save()
}

// Enroll adds or replaces a voice from sample embeddings (each unit length).
func (r *Registry) Enroll(name string, samples [][]float32) error {
	name = strings.TrimSpace(name)
	if name == "" || len(samples) == 0 {
		return errors.New("need a name and at least one sample")
	}
	acc := make([]float64, len(samples[0]))
	for _, s := range samples {
		if len(s) != len(acc) {
			return errors.New("samples have different dimensions")
		}
		for i, x := range s {
			acc[i] += float64(x)
		}
	}
	p := Profile{Name: name, Vec: normalizeVec(acc), Samples: len(samples)}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.Profiles {
		if strings.EqualFold(r.Profiles[i].Name, name) {
			r.Profiles[i] = p
			return nil
		}
	}
	r.Profiles = append(r.Profiles, p)
	sort.Slice(r.Profiles, func(i, j int) bool { return r.Profiles[i].Name < r.Profiles[j].Name })
	return nil
}

// Remove deletes a voice; it reports whether it existed.
func (r *Registry) Remove(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.Profiles {
		if strings.EqualFold(r.Profiles[i].Name, name) {
			r.Profiles = append(r.Profiles[:i], r.Profiles[i+1:]...)
			return true
		}
	}
	return false
}

// Match returns the enrolled voice closest to v (unit length) and the cosine,
// or "" and 0 when no voice was enrolled with the model v comes from.
func (r *Registry) Match(v []float32) (name string, score float64) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	score = -2
	for _, p := range r.Profiles {
		if len(p.Vec) != len(v) {
			continue
		}
		var dot float64
		for i := range v {
			dot += float64(v[i]) * float64(p.Vec[i])
		}
		if dot > score {
			name, score = p.Name, dot
		}
	}
	if name == "" {
		return "", 0
	}
	return name, score
}

// Cosine returns the cosine between v (unit length) and the enrolled voice
// called name (case-insensitive); false when there is no such voice.
func (r *Registry) Cosine(name string, v []float32) (float64, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, p := range r.Profiles {
		if strings.EqualFold(p.Name, name) && len(p.Vec) == len(v) {
			var dot float64
			for i := range v {
				dot += float64(v[i]) * float64(p.Vec[i])
			}
			return dot, true
		}
	}
	return 0, false
}

// Voices returns a copy of the enrolled voices (name and unit vector).
func (r *Registry) Voices() []Voice {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Voice, len(r.Profiles))
	for i, p := range r.Profiles {
		out[i] = Voice{Name: p.Name, Vec: p.Vec}
	}
	return out
}

// Len is the number of enrolled voices.
func (r *Registry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.Profiles)
}

func normalizeVec(v []float64) []float32 {
	var n float64
	for _, x := range v {
		n += x * x
	}
	n = math.Sqrt(n)
	out := make([]float32, len(v))
	if n == 0 {
		return out
	}
	for i, x := range v {
		out[i] = float32(x / n)
	}
	return out
}
