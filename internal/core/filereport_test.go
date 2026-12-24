package core

import (
	"context"
	"testing"
	"time"
)

func TestFileReport(t *testing.T) {
	// Without a report both are no-ops.
	NoteDecode(context.Background(), time.Second)
	NoteLanguage(context.Background(), "tr")

	ctx, rep := WithFileReport(context.Background())
	if rep.Decode() != 0 || rep.Language() != "" {
		t.Errorf("a new report holds %v %q", rep.Decode(), rep.Language())
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	NoteDecode(child, time.Second)
	NoteDecode(ctx, time.Second)
	NoteLanguage(child, "tr")
	if rep.Decode() != 2*time.Second || rep.Language() != "tr" {
		t.Errorf("report: %v %q", rep.Decode(), rep.Language())
	}
}
