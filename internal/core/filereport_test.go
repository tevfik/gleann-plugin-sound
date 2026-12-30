package core

import (
	"context"
	"testing"
	"time"
)

func TestFileReport(t *testing.T) {
	// Without a report it is a no-op.
	NoteDecode(context.Background(), time.Second)

	ctx, rep := WithFileReport(context.Background())
	if rep.Decode() != 0 {
		t.Errorf("a new report holds %v", rep.Decode())
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	NoteDecode(child, time.Second)
	NoteDecode(ctx, time.Second)
	if rep.Decode() != 2*time.Second {
		t.Errorf("report: %v", rep.Decode())
	}
}
