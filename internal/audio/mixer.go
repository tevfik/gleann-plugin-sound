package audio

import (
	"context"
	"math"
	"sync"
	"time"
)

const (
	// mixerFrameSamples is one 30 ms frame at 16 kHz (matches captureFrameSize).
	mixerFrameSamples = captureFrameSize
	// mixerMaxBufferSamples caps each channel's queue to 2 seconds so a stalled
	// device can never cause unbounded memory growth.
	mixerMaxBufferSamples = WhisperSampleRate * 2
	// mixerTickInterval is the real-time cadence for draining frames when one
	// channel is temporarily silent or lagging.
	mixerTickInterval = 30 * time.Millisecond

	// normalizerNoiseFloor is the RMS floor (in normalized [-1,1] units, ~ -45 dBFS)
	// below which the normalizer leaves silence untouched to avoid boosting hiss.
	normalizerNoiseFloor = 0.0056
	// normalizerTargetRMS is the target speech RMS (~ -16 dBFS).
	normalizerTargetRMS = 0.16
	// normalizerMaxGain caps boost so quiet rooms don't get over-amplified.
	normalizerMaxGain = 4.0
	// limiterKnee is the normalized threshold above which soft-knee tanh
	// compression engages smoothly instead of hard-clipping int16 samples.
	limiterKnee    = 0.85
	limiterCeiling = 0.99
)

// ChannelActivity reports per-frame RMS levels (in [0, 1]) for each input channel.
type ChannelActivity struct {
	MicRMS     float64
	SpeakerRMS float64
	Dominant   AudioSource // SourceMic, SourceSpeaker, or SourceBoth
}

// DualMixer synchronizes and mixes two 16 kHz mono PCM streams (microphone and
// system loopback) into a single real-time 16 kHz mono PCM stream without
// interleaving or doubling duration.
//
// Each channel is buffered independently, optionally level-normalized above the
// noise floor, summed sample-by-sample, and passed through a soft-knee limiter
// to prevent int16 hard clipping.
type DualMixer struct {
	mu         sync.Mutex
	micBuf     []int16
	spkBuf     []int16
	micGain    float64
	spkGain    float64
	frameSize  int
	normalize  bool
	onData     func([]int16)
	onActivity func(ChannelActivity)

	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}
}

// MixerOption configures a DualMixer.
type MixerOption func(*DualMixer)

// WithNormalize enables or disables gentle per-channel RMS normalization (default: true).
func WithNormalize(on bool) MixerOption {
	return func(m *DualMixer) { m.normalize = on }
}

// WithActivityCallback registers a callback invoked with each mixed frame's
// per-channel RMS levels and dominant source.
func WithActivityCallback(fn func(ChannelActivity)) MixerOption {
	return func(m *DualMixer) { m.onActivity = fn }
}

// NewDualMixer creates a DualMixer that delivers mixed 16 kHz mono frames to onData.
func NewDualMixer(onData func([]int16), opts ...MixerOption) *DualMixer {
	m := &DualMixer{
		micGain:   1.0,
		spkGain:   1.0,
		frameSize: mixerFrameSamples,
		normalize: true,
		onData:    onData,
		stopCh:    make(chan struct{}),
		doneCh:    make(chan struct{}),
	}
	for _, o := range opts {
		o(m)
	}
	return m
}

// StartTicker runs the background 30 ms drain loop until ctx is cancelled or Stop is called.
func (m *DualMixer) StartTicker(ctx context.Context) {
	go func() {
		defer close(m.doneCh)
		t := time.NewTicker(mixerTickInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				m.Flush()
				return
			case <-m.stopCh:
				m.Flush()
				return
			case <-t.C:
				m.DrainTick()
			}
		}
	}()
}

// Stop halts the background ticker (if started) and flushes any buffered samples.
func (m *DualMixer) Stop() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
	})
}

// StopAndWait stops the ticker and waits for its goroutine to exit.
func (m *DualMixer) StopAndWait() {
	m.Stop()
	<-m.doneCh
}

// PushMic enqueues microphone samples and immediately mixes any complete pairs
// of frames when both channels have data ready.
func (m *DualMixer) PushMic(samples []int16) {
	if len(samples) == 0 {
		return
	}
	var frames [][]int16
	var acts []ChannelActivity

	m.mu.Lock()
	m.micBuf = appendCapped(m.micBuf, samples, mixerMaxBufferSamples)
	frames, acts = m.drainPairedLocked()
	m.mu.Unlock()

	m.emit(frames, acts)
}

// PushSpeaker enqueues system/loopback samples and immediately mixes any
// complete pairs of frames when both channels have data ready.
func (m *DualMixer) PushSpeaker(samples []int16) {
	if len(samples) == 0 {
		return
	}
	var frames [][]int16
	var acts []ChannelActivity

	m.mu.Lock()
	m.spkBuf = appendCapped(m.spkBuf, samples, mixerMaxBufferSamples)
	frames, acts = m.drainPairedLocked()
	m.mu.Unlock()

	m.emit(frames, acts)
}

// DrainTick emits one frame if either channel has at least one frame buffered,
// zero-padding a silent/lagging partner channel so one quiet source never
// stalls the pipeline.
func (m *DualMixer) DrainTick() {
	m.mu.Lock()
	if len(m.micBuf) < m.frameSize && len(m.spkBuf) < m.frameSize {
		m.mu.Unlock()
		return
	}
	mic := popFrame(&m.micBuf, m.frameSize)
	spk := popFrame(&m.spkBuf, m.frameSize)
	mixed, act := m.mixFrameLocked(mic, spk)
	m.mu.Unlock()

	m.emit([][]int16{mixed}, []ChannelActivity{act})
}

// Flush drains any remaining partial samples from either channel.
func (m *DualMixer) Flush() {
	m.mu.Lock()
	n := max(len(m.micBuf), len(m.spkBuf))
	if n == 0 {
		m.mu.Unlock()
		return
	}
	mic := popFrame(&m.micBuf, n)
	spk := popFrame(&m.spkBuf, n)
	mixed, act := m.mixFrameLocked(mic, spk)
	m.mu.Unlock()

	m.emit([][]int16{mixed}, []ChannelActivity{act})
}

func (m *DualMixer) drainPairedLocked() ([][]int16, []ChannelActivity) {
	var frames [][]int16
	var acts []ChannelActivity
	for len(m.micBuf) >= m.frameSize && len(m.spkBuf) >= m.frameSize {
		mic := popFrame(&m.micBuf, m.frameSize)
		spk := popFrame(&m.spkBuf, m.frameSize)
		mixed, act := m.mixFrameLocked(mic, spk)
		frames = append(frames, mixed)
		acts = append(acts, act)
	}
	return frames, acts
}

func (m *DualMixer) mixFrameLocked(mic, spk []int16) ([]int16, ChannelActivity) {
	n := len(mic)
	micRMS := frameRMS(mic)
	spkRMS := frameRMS(spk)

	if m.normalize {
		m.micGain = updateChannelGain(m.micGain, micRMS)
		m.spkGain = updateChannelGain(m.spkGain, spkRMS)
	}

	out := make([]int16, n)
	for i := 0; i < n; i++ {
		mf := (float64(mic[i]) / 32768.0) * m.micGain
		sf := (float64(spk[i]) / 32768.0) * m.spkGain
		sum := softLimit(mf + sf)
		v := int32(math.Round(sum * 32767.0))
		if v > math.MaxInt16 {
			v = math.MaxInt16
		} else if v < math.MinInt16 {
			v = math.MinInt16
		}
		out[i] = int16(v)
	}

	act := ChannelActivity{
		MicRMS:     micRMS,
		SpeakerRMS: spkRMS,
		Dominant:   classifyDominant(micRMS, spkRMS),
	}
	return out, act
}

func (m *DualMixer) emit(frames [][]int16, acts []ChannelActivity) {
	for i, f := range frames {
		if m.onActivity != nil {
			m.onActivity(acts[i])
		}
		if m.onData != nil {
			m.onData(f)
		}
	}
}

func appendCapped(dst, src []int16, limit int) []int16 {
	dst = append(dst, src...)
	if len(dst) > limit {
		// Drop oldest samples to stay real-time.
		copy(dst, dst[len(dst)-limit:])
		dst = dst[:limit]
	}
	return dst
}

func popFrame(buf *[]int16, n int) []int16 {
	out := make([]int16, n)
	have := min(len(*buf), n)
	copy(out, (*buf)[:have])
	rem := len(*buf) - have
	if rem > 0 {
		copy(*buf, (*buf)[have:])
	}
	*buf = (*buf)[:rem]
	return out
}

func frameRMS(samples []int16) float64 {
	if len(samples) == 0 {
		return 0
	}
	var sumSq float64
	for _, s := range samples {
		f := float64(s) / 32768.0
		sumSq += f * f
	}
	return math.Sqrt(sumSq / float64(len(samples)))
}

// updateChannelGain smoothly adjusts gain toward normalizerTargetRMS when
// speech is present above normalizerNoiseFloor.
func updateChannelGain(cur, rms float64) float64 {
	if rms < normalizerNoiseFloor {
		return cur
	}
	desired := normalizerTargetRMS / rms
	if desired < 0.5 {
		desired = 0.5
	} else if desired > normalizerMaxGain {
		desired = normalizerMaxGain
	}
	// Smooth attack/release (20% per 30 ms frame) to avoid pumping.
	return cur*0.8 + desired*0.2
}

// softLimit applies unity gain below limiterKnee and smooth tanh saturation
// above limiterKnee so mixed peaks stay strictly within (-1, +1) without hard
// clipping.
func softLimit(x float64) float64 {
	ax := math.Abs(x)
	if ax <= limiterKnee {
		return x
	}
	headroom := limiterCeiling - limiterKnee
	excess := (ax - limiterKnee) / headroom
	limited := limiterKnee + headroom*math.Tanh(excess)
	if x < 0 {
		return -limited
	}
	return limited
}

func classifyDominant(micRMS, spkRMS float64) AudioSource {
	micActive := micRMS >= normalizerNoiseFloor
	spkActive := spkRMS >= normalizerNoiseFloor
	switch {
	case micActive && !spkActive:
		return SourceMic
	case spkActive && !micActive:
		return SourceSpeaker
	case micActive && spkActive:
		if micRMS > spkRMS*2.0 {
			return SourceMic
		}
		if spkRMS > micRMS*2.0 {
			return SourceSpeaker
		}
		return SourceBoth
	default:
		return SourceBoth
	}
}
