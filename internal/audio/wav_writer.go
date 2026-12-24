package audio

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"sync"
)

const (
	wavHeaderSize = 44
	// defaultWAVSyncBytes flushes header + fsync every ~2 seconds of 16 kHz mono PCM.
	defaultWAVSyncBytes = WhisperSampleRate * 2 * 2
)

// IncrementalWAVWriter writes 16-bit PCM audio incrementally to a WAV file and
// periodically patches the RIFF/data chunk sizes on disk so the recording stays
// valid and playable even if the process terminates unexpectedly.
type IncrementalWAVWriter struct {
	mu          sync.Mutex
	f           *os.File
	sampleRate  int
	channels    int
	dataBytes   int64
	unflushed   int
	syncEvery   int
	closed      bool
	scratchByte []byte
}

// NewIncrementalWAVWriter creates path and writes an initial valid 44-byte WAV header.
func NewIncrementalWAVWriter(path string, sampleRate, channels int) (*IncrementalWAVWriter, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, fmt.Errorf("wav writer: create %s: %w", path, err)
	}
	return newWAVWriter(f, sampleRate, channels)
}

// newWAVWriter writes to an empty file it takes over.
func newWAVWriter(f *os.File, sampleRate, channels int) (*IncrementalWAVWriter, error) {
	if sampleRate <= 0 {
		sampleRate = WhisperSampleRate
	}
	if channels <= 0 {
		channels = WhisperChannels
	}
	w := &IncrementalWAVWriter{
		f:          f,
		sampleRate: sampleRate,
		channels:   channels,
		syncEvery:  defaultWAVSyncBytes,
	}
	if err := w.writeHeaderLocked(); err != nil {
		_ = f.Close()
		return nil, err
	}
	return w, nil
}

// SetSyncBytes overrides how many PCM bytes are written before patching the WAV
// header and syncing to disk (useful for tests or tighter crash durability).
func (w *IncrementalWAVWriter) SetSyncBytes(n int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if n > 0 {
		w.syncEvery = n
	}
}

// WritePCM appends 16-bit signed little-endian PCM samples to the WAV file.
func (w *IncrementalWAVWriter) WritePCM(samples []int16) error {
	if len(samples) == 0 {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return os.ErrClosed
	}

	need := len(samples) * 2
	if cap(w.scratchByte) < need {
		w.scratchByte = make([]byte, need)
	}
	buf := w.scratchByte[:need]
	for i, s := range samples {
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(s))
	}

	if _, err := w.f.Write(buf); err != nil {
		return fmt.Errorf("wav writer: write pcm: %w", err)
	}
	w.dataBytes += int64(need)
	w.unflushed += need

	if w.unflushed >= w.syncEvery {
		if err := w.patchSizesLocked(); err != nil {
			return err
		}
		if err := w.f.Sync(); err != nil {
			return fmt.Errorf("wav writer: sync: %w", err)
		}
		w.unflushed = 0
	}
	return nil
}

// Flush updates the on-disk WAV header sizes and syncs the file without closing it.
func (w *IncrementalWAVWriter) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	if err := w.patchSizesLocked(); err != nil {
		return err
	}
	w.unflushed = 0
	return w.f.Sync()
}

// DataBytes returns the number of PCM payload bytes written so far.
func (w *IncrementalWAVWriter) DataBytes() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dataBytes
}

// Close patches the final WAV header sizes, syncs, and closes the underlying file.
func (w *IncrementalWAVWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	patchErr := w.patchSizesLocked()
	syncErr := w.f.Sync()
	closeErr := w.f.Close()
	if patchErr != nil {
		return patchErr
	}
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

// wavSize is n as a size field of the header. From 4 GiB on (37 hours of 16 kHz
// mono) it stays at the maximum, which players take for "until the file ends".
func wavSize(n int64) uint32 { return uint32(min(n, math.MaxUint32)) }

func (w *IncrementalWAVWriter) writeHeaderLocked() error {
	var hdr [wavHeaderSize]byte
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], wavSize(36+w.dataBytes))
	copy(hdr[8:12], "WAVE")
	copy(hdr[12:16], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16) // PCM fmt chunk size
	binary.LittleEndian.PutUint16(hdr[20:22], 1)  // PCM format
	binary.LittleEndian.PutUint16(hdr[22:24], uint16(w.channels))
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(w.sampleRate))
	byteRate := uint32(w.sampleRate * w.channels * 2)
	binary.LittleEndian.PutUint32(hdr[28:32], byteRate)
	binary.LittleEndian.PutUint16(hdr[32:34], uint16(w.channels*2))
	binary.LittleEndian.PutUint16(hdr[34:36], 16) // bits per sample
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], wavSize(w.dataBytes))
	_, err := w.f.WriteAt(hdr[:], 0)
	if err != nil {
		return fmt.Errorf("wav writer: write header: %w", err)
	}
	_, err = w.f.Seek(wavHeaderSize, 0)
	return err
}

func (w *IncrementalWAVWriter) patchSizesLocked() error {
	var sz [4]byte
	binary.LittleEndian.PutUint32(sz[:], wavSize(36+w.dataBytes))
	if _, err := w.f.WriteAt(sz[:], 4); err != nil {
		return fmt.Errorf("wav writer: patch riff size: %w", err)
	}
	binary.LittleEndian.PutUint32(sz[:], wavSize(w.dataBytes))
	if _, err := w.f.WriteAt(sz[:], 40); err != nil {
		return fmt.Errorf("wav writer: patch data size: %w", err)
	}
	return nil
}
