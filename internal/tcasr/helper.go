// Package tcasr runs transcribe.cpp (ggml GGUF models) as a sidecar process.
//
// It provides the "tc" backend, which runs every local model (Nemotron 3.5
// streaming, Whisper, ...), and a Refiner that re-transcribes finished
// utterances with Qwen3-ASR. The sidecar is native/asr-helper; it is a
// separate process so that the plugin links no model runtime, a crash in a
// model does not take the plugin down, and stopping it frees a model's memory.
package tcasr

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/datadir"
)

// HelperEnv overrides the helper location.
const HelperEnv = "GLEANN_ASR_HELPER"

// HelperName is the file name of the sidecar.
const HelperName = "gleann-asr-helper"

// ManagedHelperPath is where gleann-plugin-sound puts a helper it downloads
// itself ('helper install'): ~/.gleann/bin.
func ManagedHelperPath() string { return datadir.Path("bin", HelperName) }

// FindHelper locates gleann-asr-helper: $GLEANN_ASR_HELPER, next to this
// executable, ~/.gleann/bin, ~/.local/bin, then $PATH.
func FindHelper() (string, error) {
	if p := os.Getenv(HelperEnv); p != "" {
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("%s=%s: %w", HelperEnv, p, err)
		}
		return p, nil
	}
	var cands []string
	if exe, err := os.Executable(); err == nil {
		cands = append(cands, filepath.Join(filepath.Dir(exe), HelperName))
	}
	cands = append(cands, ManagedHelperPath())
	if home, err := os.UserHomeDir(); err == nil {
		cands = append(cands, filepath.Join(home, ".local", "bin", HelperName))
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, nil
		}
	}
	if p, err := exec.LookPath(HelperName); err == nil {
		return p, nil
	}
	return "", errors.New(HelperName + " not found: local models run in it. Get it with 'gleann-plugin-sound helper install' (Linux), " +
		"build it from the source tree with 'make asr-helper', or set " + HelperEnv)
}

// HelperVersion asks the helper at path which release it was built for:
// "1.2.3" for a release build, "dev" for one built from the source tree, ""
// for a helper that predates the question or does not run.
func HelperVersion(ctx context.Context, path string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version").Output()
	if err != nil {
		return ""
	}
	v := strings.TrimSpace(string(out))
	if v == "" || len(v) > 64 || strings.ContainsAny(v, "\r\n") {
		return ""
	}
	return v
}

type reply struct {
	Text      string `json:"text"`
	Committed string `json:"committed"`
	Tentative string `json:"tentative"`
	MS        int64  `json:"ms"`
	Final     bool   `json:"final"`
	Ready     bool   `json:"ready"`
	OK        bool   `json:"ok"`
	Error     string `json:"error"`
	// Proto is the helper's protocol version, on its ready line; 0 is a helper
	// from before 'U' and caps. Language is the language an offline model
	// heard in the piece, when it says.
	Proto    int    `json:"proto"`
	Language string `json:"language"`
	// Missing is the language TinyASR heard when no installed pack has it; the
	// text is then what the closest pack made of it.
	Missing string `json:"missing"`
	// Cut is set when an offline decode stopped early and Text is what it had
	// until then: "truncated" (out of room) or "repetition" (the model began
	// to repeat itself; the repeats are dropped).
	Cut string `json:"cut"`
	// Pieces are the timed words of a TinyASR answer, one list per stretch of
	// speech; Text is empty then (see words).
	Pieces [][]word `json:"pieces"`
	// Events answer 'A' and 'F' of a TinyASR session (see tinyStream).
	Events []event `json:"events"`
	// Probs answers 'V': the speech probability of every frame that became
	// complete with the audio just fed.
	Probs []float32 `json:"probs"`
}

// helper is one running sidecar.
type helper struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
	// slot is held by the operation that is talking to the process (in, out):
	// one at a time. It is never needed to stop the process.
	slot chan struct{}
	// mu guards the fields below and is only ever held for a moment, never
	// while waiting for the process.
	mu    sync.Mutex
	dead  error
	label string
	// proto is what the ready line said (see reply.Proto); set before the
	// helper is handed out and never changed.
	proto int
	// alive mirrors dead for lock-free readers (/health).
	alive  atomic.Bool
	stdout io.Closer

	// done closes after the reaper goroutine has collected the process, so a
	// crashed child is never a zombie: it is reaped as soon as it exits.
	// waitErr is the exit error and may be read only after done closes.
	done    chan struct{}
	waitErr error
	// onExit is guarded by mu: a supervisor installs it while the reaper
	// may already be on its way out.
	onExit func(*helper)
	// exited mirrors done from the reaper's side (guarded by mu): once the
	// process has been collected, arming a hook is too late and must be
	// reported.
	exited bool
}

// markDead records the sidecar's death. Callers hold h.mu.
func (h *helper) markDead(err error) error {
	h.alive.Store(false)
	h.dead = err
	return err
}

// reap is the one and only cmd.Wait for this child: startHelper starts it as
// soon as the process exists. Wait also closes the helper's pipes, so a
// helper that died on its own and is replaced never leaks descriptors, and
// it sets cmd.ProcessState, so a crashed child is visibly collected. It flips alive the moment the sidecar dies, even idle, so /health never
// reports a dead helper as up. The exit hook installed by a supervisor runs
// before done closes, so anyone waiting on done sees a supervision state that
// already accounts for the death.
func (h *helper) reap() {
	h.waitErr = h.cmd.Wait()
	h.alive.Store(false)
	h.mu.Lock()
	h.exited = true
	fn := h.onExit
	h.mu.Unlock()
	if fn != nil {
		fn(h)
	}
	close(h.done)
}

// setOnExit arms the exit hook. Either the hook is installed and will run
// when the process goes away (true), or the process is already gone and the
// supervisor must handle the death itself (false). The answer is decided
// under the lock the reaper takes on its way out, so a death is never missed.
func (h *helper) setOnExit(fn func(*helper)) bool {
	if fn == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.exited || h.onExit != nil {
		return false
	}
	h.onExit = fn
	return true
}

// deadErr is the pipe error a call ran into, if any: the helper that answers
// "asr helper died" is on its way out even before the reaper has collected
// it, and a supervisor must not send that operation to a replacement without
// knowing which of the two it is looking at.
func (h *helper) deadErr() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.dead
}

// reaped waits until the reaper has collected the process. A helper whose
// pipe broke but whose process lingers past grace is killed. It is false only
// when ctx ends first.
func (h *helper) reaped(ctx context.Context, grace time.Duration) bool {
	t := time.NewTimer(grace)
	defer t.Stop()
	select {
	case <-h.done:
		return true
	case <-t.C:
		_ = h.cmd.Process.Kill()
	case <-ctx.Done():
		return false
	}
	select {
	case <-h.done:
		return true
	case <-ctx.Done():
		return false
	}
}

// died reports whether the process is gone, and why. Safe from any goroutine:
// waitErr is only read once done is closed.
func (h *helper) died() (bool, error) {
	select {
	case <-h.done:
		return true, h.waitErr
	default:
		return false, nil
	}
}

// helperLoadTimeout is how long a helper may take to print its ready line,
// that is, to load the model.
const helperLoadTimeout = 3 * time.Minute

func startHelper(mode, model, lang string, attRight int) (*helper, error) {
	return startHelperCtx(context.Background(), mode, model, lang, attRight)
}

// startHelperCtx is startHelper, except that ending ctx during the model load
// kills the helper and fails the start.
func startHelperCtx(ctx context.Context, mode, model, lang string, attRight int) (*helper, error) {
	bin, err := FindHelper()
	if err != nil {
		return nil, err
	}
	args := []string{mode, model, lang}
	if mode == "stream" && attRight >= 0 {
		args = append(args, strconv.Itoa(attRight))
	}
	cmd := exec.Command(bin, args...)
	dieWithParent(cmd)
	if os.Getenv("GLEANN_ASR_DEBUG") != "" {
		cmd.Stderr = os.Stderr
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", bin, err)
	}
	h := &helper{cmd: cmd, in: in, out: bufio.NewReaderSize(stdout, 1<<16), slot: make(chan struct{}, 1), done: make(chan struct{}), label: filepath.Base(model), stdout: stdout}
	h.alive.Store(true)
	go h.reap()

	// Loading a 2 GB model can take a while; the first line says it is ready.
	type res struct {
		r   reply
		err error
	}
	ch := make(chan res, 1)
	go func() {
		var r reply
		line, err := h.out.ReadBytes('\n')
		if err == nil {
			err = json.Unmarshal(line, &r)
		}
		ch <- res{r, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil || !r.r.Ready {
			_ = cmd.Process.Kill()
			<-h.done // the reaper collects it; nobody else may call Wait
			if r.err == nil {
				r.err = errors.New("unexpected first message")
			}
			if errors.Is(r.err, io.EOF) || errors.Is(r.err, os.ErrClosed) { // it ended without a word on stdout
				r.err = fmt.Errorf("%s ended while loading it (a helper older than the model's kind does that: "+
					"'gleann-plugin-sound helper install' gets the one of this release; GLEANN_ASR_DEBUG=1 shows its messages): %w", bin, r.err)
			}
			return nil, fmt.Errorf("asr helper (%s) failed to load %s: %w", mode, model, r.err)
		}
		h.proto = r.r.Proto
	case <-time.After(helperLoadTimeout):
		_ = cmd.Process.Kill()
		<-h.done
		return nil, fmt.Errorf("asr helper timed out loading %s", model)
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		<-h.done
		return nil, fmt.Errorf("asr helper (%s) load of %s cancelled: %w", mode, model, ctx.Err())
	}
	log.Printf("[tc] %s helper ready: %s", mode, h.label)
	return h, nil
}

// How long a helper may take to answer one operation before it counts as hung
// and is killed: helperCallBase plus helperCallPerAudio times the length of the
// audio sent. That is far beyond the slowest useful machine, so only a helper
// that will never answer is hit. A variable so tests can shorten it.
var helperCallBase = 2 * time.Minute

const helperCallPerAudio = 10

func helperCallLimit(samples int) time.Duration {
	return helperCallBase + helperCallPerAudio*time.Duration(samples)*time.Second/core.SampleRate
}

// call sends one operation and waits for its reply. Calls take turns.
//
// When ctx ends first the caller is released at once, but the helper goes on
// (loading its model again would cost far more than one utterance): its late
// reply is read and dropped before the next call starts. A helper that does not
// answer within helperCallLimit is killed, whatever the callers' contexts say,
// so a hung one is replaced instead of blocking everybody for good.
func (h *helper) call(ctx context.Context, op byte, pcm []int16) (reply, error) {
	return h.callLang(ctx, op, "", pcm)
}

// maxLangLen bounds the language sent with 'U'; the helper's buffer is larger.
const maxLangLen = 32

// callLang is call with the language of this piece, which only 'U' carries. A
// helper from before 'U' gets 'T' and uses the language it was started with.
func (h *helper) callLang(ctx context.Context, op byte, lang string, pcm []int16) (reply, error) {
	if op == 'U' && h.proto < 2 {
		op = 'T'
	}
	select {
	case h.slot <- struct{}{}:
	case <-ctx.Done():
		return reply{}, ctx.Err()
	}
	if err := h.deadErr(); err != nil {
		<-h.slot
		return reply{}, err
	}
	var buf bytes.Buffer
	buf.WriteByte(op)
	if op == 'U' {
		if len(lang) > maxLangLen {
			lang = ""
		}
		buf.WriteByte(byte(len(lang)))
		buf.WriteString(lang)
	}
	if op == 'A' || op == 'T' || op == 'U' || op == 'V' {
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(pcm)))
		_ = binary.Write(&buf, binary.LittleEndian, pcm)
	}
	limit := helperCallLimit(len(pcm))
	type result struct {
		rep reply
		err error
	}
	ch := make(chan result, 1)
	go func() {
		rep, err := h.exchange(buf.Bytes(), limit)
		<-h.slot
		ch <- result{rep, err}
	}()
	select {
	case r := <-ch:
		return r.rep, r.err
	case <-ctx.Done():
		return reply{}, ctx.Err()
	}
}

// exchange writes one request and reads its reply line. The caller holds the
// slot.
func (h *helper) exchange(req []byte, limit time.Duration) (reply, error) {
	var hung atomic.Bool
	watchdog := time.AfterFunc(limit, func() {
		hung.Store(true)
		log.Printf("[tc] helper %s did not answer within %s, killing it", h.label, limit)
		_ = h.cmd.Process.Kill() // ends the pipes, and with them the wait below
	})
	defer watchdog.Stop()
	_, err := h.in.Write(req)
	var line []byte
	if err == nil {
		line, err = h.out.ReadBytes('\n')
	}
	if err != nil {
		if hung.Load() {
			err = fmt.Errorf("no answer within %s", limit)
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		return reply{}, h.markDead(fmt.Errorf("asr helper died: %w", err))
	}
	var r reply
	if err := json.Unmarshal(line, &r); err != nil {
		return reply{}, fmt.Errorf("bad helper reply %s: %w", core.LogText(string(bytes.TrimSpace(line)), 0), err)
	}
	if r.Error != "" {
		return r, errors.New(r.Error)
	}
	return r, nil
}

// close asks the sidecar to quit and waits for the reaper to collect it; one
// that is busy (or hung) and does not go within the grace is killed. It never
// waits for a call in progress, which fails when the process goes. The helper
// lock is released before waiting, because a supervisor's exit hook (run by the
// reaper) takes that same lock.
func (h *helper) close() error {
	h.mu.Lock()
	h.alive.Store(false)
	wasDead := h.dead != nil
	if !wasDead {
		h.dead = errors.New("closed")
	}
	h.mu.Unlock()
	select {
	case h.slot <- struct{}{}:
		// Nobody is talking to it: say goodbye. The pipe is empty, so this
		// cannot block.
		if !wasDead {
			_, _ = h.in.Write([]byte{'Q'})
		}
		<-h.slot
	default:
	}
	_ = h.in.Close()
	select {
	case <-h.done:
	case <-time.After(500 * time.Millisecond): // main's S3 bound, inside the host grace
		_ = h.cmd.Process.Kill()
		<-h.done
	}
	_ = h.stdout.Close()
	return nil
}
