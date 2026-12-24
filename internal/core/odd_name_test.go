package core

import (
	"context"
	"os/exec"
	"testing"
	"time"
)

// ffmpeg takes "10:30.wav" for an address with the protocol "10".
func TestFileNameWithColon(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not installed")
		}
	}
	t.Chdir(t.TempDir())
	const name = "10:30.wav"
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=duration=1", "file:"+name).CombinedOutput(); err != nil {
		t.Skipf("cannot create the file here: %v %s", err, out)
	}
	ctx := context.Background()
	if pcm, err := DecodeFile(ctx, name); err != nil || len(pcm) != SampleRate {
		t.Errorf("DecodeFile: %d samples, %v", len(pcm), err)
	}
	if d, err := ProbeDuration(ctx, name); err != nil || d != time.Second {
		t.Errorf("ProbeDuration: %v, %v", d, err)
	}
}
