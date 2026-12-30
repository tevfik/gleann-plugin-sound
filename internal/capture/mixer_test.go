//go:build desktop

package capture

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Devices often deliver several frames at once. The two channels then take
// turns being ahead, which must not be taken for silence of the other one.
func TestDualMixerKeepsTimeWithBurstyDevices(t *testing.T) {
	const (
		burst = 3 * captureFrameSize // 90 ms
		ticks = 1000                 // of 30 ms
	)
	total := 0
	m := NewDualMixer(func(f []int16) { total += len(f) })
	chunk := make([]int16, burst)
	pushed := 0
	for i := range ticks {
		if i%3 == 0 {
			m.PushMic(chunk)
			pushed += burst
		}
		if i%3 == 2 {
			m.PushSpeaker(chunk)
		}
		m.DrainTick()
	}
	m.Flush()
	if r := float64(total) / float64(pushed); r < 0.99 || r > 1.01 {
		t.Errorf("%.2f s of output for 1 s of audio", r)
	}
}

// A silent channel delays the other one by the tolerated lag, no more.
func TestDualMixerBoundsTheDelayOfALoneChannel(t *testing.T) {
	total := 0
	m := NewDualMixer(func(f []int16) { total += len(f) })
	const n = 100
	for range n {
		m.PushMic(make([]int16, captureFrameSize))
		m.DrainTick()
	}
	if behind := n*captureFrameSize - total; behind > mixerMaxLag {
		t.Errorf("%d samples behind, limit %d", behind, mixerMaxLag)
	}
	m.Flush()
	if total != n*captureFrameSize {
		t.Errorf("%d samples after Flush, want %d", total, n*captureFrameSize)
	}
}

// Both devices and the ticker produce frames; the consumer must see them one
// at a time and in order.
func TestDualMixerDeliversOneFrameAtATime(t *testing.T) {
	var inside, overlaps atomic.Int32
	m := NewDualMixer(func([]int16) {
		if inside.Add(1) > 1 {
			overlaps.Add(1)
		}
		time.Sleep(200 * time.Microsecond)
		inside.Add(-1)
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.StartTicker(ctx)
	var wg sync.WaitGroup
	for _, push := range []func([]int16){m.PushMic, m.PushSpeaker} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 200 {
				push(make([]int16, captureFrameSize))
			}
		}()
	}
	wg.Wait()
	m.StopAndWait()
	if n := overlaps.Load(); n > 0 {
		t.Errorf("%d overlapping callbacks", n)
	}
}
