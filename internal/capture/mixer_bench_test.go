//go:build desktop

package capture

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func synthSine(freq float64, amp float64, n int) []int16 {
	out := make([]int16, n)
	for i := 0; i < n; i++ {
		v := amp * math.Sin(2*math.Pi*freq*float64(i)/float64(WhisperSampleRate))
		out[i] = int16(math.Round(v * 32767.0))
	}
	return out
}

// dftMag returns the normalized magnitude of freq in samples at 16 kHz.
func dftMag(samples []int16, freq float64) float64 {
	var re, im float64
	n := float64(len(samples))
	for i, s := range samples {
		ang := 2 * math.Pi * freq * float64(i) / float64(WhisperSampleRate)
		f := float64(s) / 32768.0
		re += f * math.Cos(ang)
		im -= f * math.Sin(ang)
	}
	return 2 * math.Hypot(re, im) / n
}

// TestDualMixerVsLegacyInterleaveMetrics independently quantifies the
// improvements of DualMixer over the previous direct-callback SourceBoth path:
//  1. Duration fidelity: 3.0 s mic + 3.0 s speaker -> 3.0 s mixed (legacy: 6.0 s = 2.0x time-warp).
//  2. Spectral fidelity: preserves clean 440 Hz + 880 Hz tones without 30 ms switching distortion.
//  3. Clipping prevention: soft-knee limiter prevents int16 hard clipping on hot dual peaks.
//  4. Channel attribution accuracy: correctly labels Mic-only vs Speaker-only frames.
func TestDualMixerVsLegacyInterleaveMetrics(t *testing.T) {
	const (
		totalSec  = 3
		totalSamp = totalSec * WhisperSampleRate
		chunkSize = captureFrameSize // 480 samples = 30 ms
	)
	micTone := synthSine(440, 0.35, totalSamp)
	spkTone := synthSine(880, 0.35, totalSamp)

	// ── Baseline (legacy SourceBoth: both callbacks append to one buffer) ──
	var legacy []int16
	for off := 0; off < totalSamp; off += chunkSize {
		legacy = append(legacy, micTone[off:off+chunkSize]...)
		legacy = append(legacy, spkTone[off:off+chunkSize]...)
	}
	legacyDurationRatio := float64(len(legacy)) / float64(totalSamp)
	legacy440 := dftMag(legacy[:WhisperSampleRate], 440)
	legacy880 := dftMag(legacy[:WhisperSampleRate], 880)

	// ── New DualMixer (normalization off for exact spectral comparison) ──
	var mixed []int16
	mixer := NewDualMixer(func(f []int16) {
		mixed = append(mixed, f...)
	}, WithNormalize(false))
	for off := 0; off < totalSamp; off += chunkSize {
		mixer.PushMic(micTone[off : off+chunkSize])
		mixer.PushSpeaker(spkTone[off : off+chunkSize])
	}
	mixer.Flush()

	mixedDurationRatio := float64(len(mixed)) / float64(totalSamp)
	mixed440 := dftMag(mixed[:WhisperSampleRate], 440)
	mixed880 := dftMag(mixed[:WhisperSampleRate], 880)

	t.Logf("DURATION RATIO | legacy=%.2fx (%d samples) | DualMixer=%.2fx (%d samples)",
		legacyDurationRatio, len(legacy), mixedDurationRatio, len(mixed))
	t.Logf("SPECTRAL AMP   | legacy: 440Hz=%.3f 880Hz=%.3f | DualMixer: 440Hz=%.3f 880Hz=%.3f (target 0.350)",
		legacy440, legacy880, mixed440, mixed880)

	if legacyDurationRatio < 1.99 {
		t.Fatalf("expected legacy baseline to exhibit 2x time-warp, got %.2fx", legacyDurationRatio)
	}
	if math.Abs(mixedDurationRatio-1.0) > 0.001 {
		t.Fatalf("DualMixer duration ratio = %.4f, want 1.000", mixedDurationRatio)
	}
	if mixed440 < 0.33 || mixed880 < 0.33 {
		t.Fatalf("DualMixer lost signal energy: 440Hz=%.3f 880Hz=%.3f", mixed440, mixed880)
	}
	if legacy440 > 0.10 || legacy880 > 0.10 {
		t.Fatalf("unexpectedly high tone energy in legacy interleaved audio: 440Hz=%.3f 880Hz=%.3f", legacy440, legacy880)
	}

	// ── Clipping metric on loud overlapping signals (0.85 FS + 0.85 FS = 1.70 FS) ──
	hotMic := synthSine(440, 0.85, WhisperSampleRate)
	hotSpk := synthSine(440, 0.85, WhisperSampleRate) // in-phase worst case
	naiveHardClips := 0
	for i := range hotMic {
		if s := int32(hotMic[i]) + int32(hotSpk[i]); s >= math.MaxInt16 || s <= math.MinInt16 {
			naiveHardClips++
		}
	}
	var softOut []int16
	softMixer := NewDualMixer(func(f []int16) { softOut = append(softOut, f...) }, WithNormalize(false))
	for off := 0; off < len(hotMic); off += chunkSize {
		end := min(off+chunkSize, len(hotMic))
		softMixer.PushMic(hotMic[off:end])
		softMixer.PushSpeaker(hotSpk[off:end])
	}
	softMixer.Flush()
	softHardClips := 0
	for _, s := range softOut {
		if s == math.MaxInt16 || s == math.MinInt16 {
			softHardClips++
		}
	}
	t.Logf("HARD CLIPS (1s hot sum) | naive_sum=%d | DualMixer_soft_limiter=%d", naiveHardClips, softHardClips)
	if naiveHardClips == 0 {
		t.Fatal("expected naive sum to hard-clip")
	}
	if softHardClips != 0 {
		t.Fatalf("soft limiter produced %d hard-clipped samples, want 0", softHardClips)
	}

	// ── Channel attribution accuracy (Mic-only vs Speaker-only segments) ──
	silence := make([]int16, chunkSize)
	speech := synthSine(300, 0.25, chunkSize)
	var acts []ChannelActivity
	attrMixer := NewDualMixer(func([]int16) {}, WithActivityCallback(func(a ChannelActivity) {
		acts = append(acts, a)
	}))
	const segFrames = 20
	for i := 0; i < segFrames; i++ {
		attrMixer.PushMic(speech)
		attrMixer.PushSpeaker(silence)
	}
	for i := 0; i < segFrames; i++ {
		attrMixer.PushMic(silence)
		attrMixer.PushSpeaker(speech)
	}
	correct := 0
	for i, a := range acts {
		want := SourceMic
		if i >= segFrames {
			want = SourceSpeaker
		}
		if a.Dominant == want {
			correct++
		}
	}
	acc := 100.0 * float64(correct) / float64(len(acts))
	t.Logf("CHANNEL ATTRIBUTION | %d/%d frames correct (%.1f%%)", correct, len(acts), acc)
	if acc < 100.0 {
		t.Fatalf("channel attribution accuracy = %.1f%%, want 100%%", acc)
	}
}

// TestDualMixerConcurrentTicker verifies race-free operation when mic and
// speaker push concurrently from separate goroutines while one channel drops out.
func TestDualMixerConcurrentTicker(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var totalSamples int
	m := NewDualMixer(func(f []int16) {
		mu.Lock()
		totalSamples += len(f)
		mu.Unlock()
	})
	m.StartTicker(ctx)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			m.PushMic(synthSine(440, 0.2, captureFrameSize))
			time.Sleep(5 * time.Millisecond)
		}
	}()
	go func() {
		defer wg.Done()
		// Speaker only sends 4 chunks then goes silent; ticker must drain mic.
		for i := 0; i < 4; i++ {
			m.PushSpeaker(synthSine(880, 0.2, captureFrameSize))
			time.Sleep(5 * time.Millisecond)
		}
	}()
	wg.Wait()
	time.Sleep(80 * time.Millisecond)
	m.StopAndWait()

	mu.Lock()
	got := totalSamples
	mu.Unlock()
	if got < 10*captureFrameSize {
		t.Fatalf("got %d samples, want at least %d (mic must not stall when speaker is silent)", got, 10*captureFrameSize)
	}
}

// TestIncrementalWAVWriterCrashSafetyAndLatency verifies that a WAV file remains
// valid on disk even if the writer is abandoned without Close() (simulating SIGKILL).
func TestIncrementalWAVWriterCrashSafetyAndLatency(t *testing.T) {
	wavPath := filepath.Join(t.TempDir(), "meeting.wav")
	w, err := NewIncrementalWAVWriter(wavPath, WhisperSampleRate, WhisperChannels)
	if err != nil {
		t.Fatal(err)
	}
	// Sync every ~0.5 s (16 KB) for crash test.
	w.SetSyncBytes(WhisperSampleRate) // 0.5 s = 16000 bytes

	chunk := synthSine(440, 0.3, captureFrameSize) // 960 bytes = 30 ms
	const numChunks = 100                          // 3.0 seconds
	t0 := time.Now()
	for i := 0; i < numChunks; i++ {
		if err := w.WritePCM(chunk); err != nil {
			t.Fatal(err)
		}
	}
	elapsed := time.Since(t0)
	// Intentionally DO NOT call w.Close() to simulate sudden process crash.
	// Flush happened at least up to the last sync boundary; read directly from disk.
	raw, err := os.ReadFile(wavPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < wavHeaderSize {
		t.Fatalf("file too short: %d bytes", len(raw))
	}
	if string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" || string(raw[36:40]) != "data" {
		t.Fatalf("corrupt WAV magic after simulated crash: %q %q %q", raw[0:4], raw[8:12], raw[36:40])
	}
	riffSize := binary.LittleEndian.Uint32(raw[4:8])
	dataSize := binary.LittleEndian.Uint32(raw[40:44])
	if riffSize != 36+dataSize {
		t.Fatalf("RIFF size %d != 36 + dataSize %d", riffSize, dataSize)
	}
	if dataSize == 0 {
		t.Fatal("dataSize in header is 0 after simulated crash (header was never patched incrementally)")
	}
	recoveredPct := 100.0 * float64(dataSize) / float64(numChunks*captureFrameSize*2)
	t.Logf("CRASH-SAFE WAV | wrote %d chunks (3.0s) in %v (%.1f us/chunk) | recovered without Close(): %d bytes (%.1f%%)",
		numChunks, elapsed, float64(elapsed.Microseconds())/numChunks, dataSize, recoveredPct)
	_ = w.Close()
}

func BenchmarkDualMixerFrame(b *testing.B) {
	mic := synthSine(440, 0.25, captureFrameSize)
	spk := synthSine(880, 0.25, captureFrameSize)
	m := NewDualMixer(func([]int16) {})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.PushMic(mic)
		m.PushSpeaker(spk)
	}
}
