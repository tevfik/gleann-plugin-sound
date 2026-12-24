package core

import (
	"context"
	"sync"
	"time"
)

// FileReport collects what an engine finds out while it transcribes a file and
// its result has no room for: how long decoding took and which language was
// used. The caller puts it in the context (WithFileReport); engines that know
// neither leave it empty.
type FileReport struct {
	mu       sync.Mutex
	decode   time.Duration
	language string
}

type fileReportKey struct{}

// WithFileReport returns a context whose transcription fills the report.
func WithFileReport(ctx context.Context) (context.Context, *FileReport) {
	r := &FileReport{}
	return context.WithValue(ctx, fileReportKey{}, r), r
}

// NoteDecode adds time spent on decoding to the report in ctx, if there is one.
func NoteDecode(ctx context.Context, d time.Duration) {
	if r, ok := ctx.Value(fileReportKey{}).(*FileReport); ok {
		r.mu.Lock()
		r.decode += d
		r.mu.Unlock()
	}
}

// NoteLanguage tells the report in ctx, if there is one, the code of the
// language that was used: the forced one, or the one the model detected.
func NoteLanguage(ctx context.Context, code string) {
	if r, ok := ctx.Value(fileReportKey{}).(*FileReport); ok {
		r.mu.Lock()
		r.language = code
		r.mu.Unlock()
	}
}

// Decode is the time spent on decoding.
func (r *FileReport) Decode() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.decode
}

// Language is the code of the language used, "" when the engine named none.
func (r *FileReport) Language() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.language
}
