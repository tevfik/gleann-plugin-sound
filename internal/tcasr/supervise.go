package tcasr

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// Supervision of the offline ASR helper (S2).
//
// The helper is a long-lived process holding a loaded model. When it dies -
// OOM-killed while transcribing, segfault, a bad state that only a restart
// clears - nothing else in the plugin notices, and every call after that
// fails against a dead pipe. This file owns one helper process and its
// restarts:
//
//   - The process is reaped by exactly one goroutine (helper.reap), which
//     fires a death hook back into the supervisor before any waiter can be
//     released, so "is it up?" never answers about a dead helper.
//   - Callers observe a down helper through ErrRefinerUnavailable (the
//     core-identical sentinel the HTTP layer maps to 503 + Retry-After)
//     rather than a dead-pipe error, and the supervisor's state feeds
//     /health.
//   - A call that actually ran into the death waits out a bounded window
//     for the automatic restart and retries the operation once on the
//     replacement; arrivals that find the replacement already failing - or
//     that cannot afford to wait, as the streaming batch pass does - get the
//     sentinel immediately, so one dying helper cannot stall the request
//     loop.
//   - A helper that dies while idle after a healthy period (up for
//     healthyFor, or one that has answered a call) did not fail any request:
//     it restarts with back-off and does not count toward "down". A crash
//     loop is still bounded: more than idleMax such deaths inside an hour
//     end in "down". Deaths during a call, or before the helper has proven
//     itself, count as failed starts as below.
//   - Repeatedly failing restarts back off exponentially and end in the
//     terminal "down" state: /health then reports the refiner down with a
//     long Retry-After, and the model is not loaded over and over on a
//     machine that cannot hold it.
//   - Optionally (idleExit > 0) a helper that has had no call for idleExit is
//     stopped on purpose, which gives its memory (the model mapping and what
//     inference allocated) back to the machine. That is not a death: nothing
//     is counted, no restart runs, the state is "idle", and the next call
//     starts a helper again and waits for it to load.
//
// The supervisor owns only helper processes: mode/model/language are fixed
// at construction, because spawning happens without the lock held and
// startHelper reads those fields.

// ErrRefinerUnavailable is core's sentinel, kept under this package's name so
// the supervision can report the same error the HTTP layer maps to
// 503 + Retry-After.
var ErrRefinerUnavailable = core.ErrRefinerUnavailable

// Observable states of a supervised helper.
const (
	stateOff       = "off"
	stateUp        = "up"
	stateRestart   = "restarting"
	stateDown      = "down"
	defaultRetry   = 2 * time.Second // how long one call waits for a restart
	defaultBackoff = time.Minute     // ceiling of the restart back-off
	defaultMaxDown = 3               // failed restarts before the terminal state
	// downRetryAfter is the Retry-After (seconds) sent in the terminal state.
	downRetryAfter = 3600
	// defaultHealthy is how long a helper must stay up, idle, before its
	// death no longer counts as a failed start.
	defaultHealthy = 30 * time.Second
	// defaultIdleMax idle deaths per idleWindow are restarted; one more
	// goes down, so a crash loop is bounded.
	defaultIdleMax = 6
	idleWindow     = time.Hour
)

// Idle exit (idleExit > 0).
const (
	// stateIdle: the helper was stopped because it had no call for idleExit;
	// the next call starts it again. It is healthy, not a failure.
	stateIdle = "idle"
	// stateIdleFailed is what Status reports while the helper is stopped and
	// the last attempt to start it again failed: the supervisor refuses
	// further starts until a back-off has run out, so a machine that cannot
	// hold the model is not asked to load it on every request. It is not the
	// terminal "down": a start that works ends it.
	stateIdleFailed = "idle-failed"
	// wakeWindow is how long a call waits for a helper that is being started
	// again after an idle stop: what it waits for is the model load
	// (helperLoadTimeout), and a little more.
	wakeWindow = helperLoadTimeout + 10*time.Second
	// A failed start from idle is refused for wakeBackoffBase, doubling with
	// every further failure up to wakeBackoffMax.
	wakeBackoffBase = 30 * time.Second
	wakeBackoffMax  = 10 * time.Minute
)

// How a caller that found no live helper should treat the automatic restart.
const (
	// waitAlways: this call ran into the death itself, so it waits its
	// window and retries on the replacement.
	waitAlways = iota
	// waitIfPromising: nothing has failed yet, so the replacement is worth
	// waiting for; once a restart attempt has failed the caller is turned
	// away instead, which keeps request loops from piling up behind a
	// dying helper.
	waitIfPromising
	// noWait: never wait. The batch pass of a streaming session runs
	// several operations per chunk on a latency budget; one of them
	// waiting would be felt as stutter.
	noWait
)

// supervisor keeps one helper process alive and accountable.
type supervisor struct {
	mu sync.Mutex

	mode  string // helper mode: "offline", "stream" or "assisted"
	model string
	lang  string
	// attRight is the attachment window asked of the helper (-1: offline).
	// Written before the first spawn; SetLanguage updates it only while a
	// language change is allowed, that is, with no helper running.
	attRight int

	retryWindow time.Duration             // how long a caller waits for a restart
	backoffMax  time.Duration             // ceiling of the restart back-off
	sleepFn     func(time.Duration) error // test seam for the back-off sleep

	state string
	h     *helper
	last  error // what the last failure was
	// fails counts consecutive failures: restart spawns that errored, and
	// helpers that died before answering a single call (a helper that prints
	// ready and then crashes is not a successful restart). It is reset only
	// when a helper has answered one call (proven), never by a spawn alone.
	fails    int
	proven   bool // the installed helper has answered a call
	upSince  time.Time
	inflight int     // calls running on the installed helper
	callDied *helper // helper whose pipe broke under a call
	// Idle deaths (no call running, helper up for healthyFor or proven) do
	// not count as failures; they are rate limited instead. idleDeaths holds
	// the times inside idleWindow, idleMax is how many are tolerated.
	idleDeaths []time.Time
	idleBack   int // extra back-off steps from recent idle deaths
	healthyFor time.Duration
	idleMax    int
	nowFn      func() time.Time // test seam for the clock
	maxDown    int              // fails at which the helper goes terminal
	starting   bool             // a cold start is spawning outside the lock
	loop       bool             // a restart pass is running
	closed     bool
	ready      chan struct{} // closed and replaced on every state/h change
	stop       chan struct{} // closed to interrupt the back-off sleep (lazily)
	stopClosed bool          // stop has been closed
	// idleExit stops a helper that had no call for this long (0: never).
	// idleTimer is the pending stop; activity counts calls, so a timer armed
	// before a call is recognised as stale. stopDone is open while an idle
	// stop is shutting the old process down: a new helper is not started,
	// and close() does not return, before it is gone. waking is set while a
	// start brings a helper back from idle.
	idleExit  time.Duration
	idleTimer *time.Timer
	idleGen   uint64 // bumped whenever the clock is re-armed or cancelled
	activity  uint64
	stopDone  chan struct{}
	waking    bool
	// wakeFails counts consecutive failed starts from idle; until
	// wakeRetryAt further starts are refused. wakeBase/wakeMax are the
	// back-off tunables (zero: the defaults).
	wakeFails   int
	wakeRetryAt time.Time
	wakeBase    time.Duration
	wakeMax     time.Duration
	// pending counts spawns whose child has not been adopted or closed yet;
	// close() waits for it to reach zero (pendingCh is closed then), and
	// cancels spawnCtx, which ends a model load in progress.
	pending     int
	pendingCh   chan struct{}
	spawnCtx    context.Context
	spawnCancel context.CancelFunc
	// acquireHook runs between ensure and the lock in acquire (test seam).
	acquireHook func()
	// failNext / failAll make the next (or every) restart fail: the tests
	// use them to keep a restart pending or to force the terminal state.
	failNext  bool
	failAll   bool
	spawnHook func(*supervisor) (*helper, error) // test seam for spawning
}

// window/maxDown/backoffOf read tunables that a zero-value supervisor leaves
// unset.
func (s *supervisor) window() time.Duration {
	if s.retryWindow > 0 {
		return s.retryWindow
	}
	return defaultRetry
}

func (s *supervisor) downLimit() int {
	if s.maxDown > 0 {
		return s.maxDown
	}
	return defaultMaxDown
}

func (s *supervisor) healthy() time.Duration {
	if s.healthyFor > 0 {
		return s.healthyFor
	}
	return defaultHealthy
}

func (s *supervisor) idleLimit() int {
	if s.idleMax > 0 {
		return s.idleMax
	}
	return defaultIdleMax
}

func (s *supervisor) now() time.Time {
	if s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

func (s *supervisor) backoffOf(fails int) time.Duration {
	ceiling := s.backoffMax
	if ceiling <= 0 {
		ceiling = defaultBackoff
	}
	return backoffDelay(fails, ceiling)
}

// fire releases anyone waiting on a state change. Callers must not hold the
// lock while watching the channel, and must re-check the state after it.
func (s *supervisor) fireLocked() {
	if s.ready == nil {
		s.ready = make(chan struct{})
	}
	close(s.ready)
	s.ready = make(chan struct{})
}

// backoffDelay is the restart schedule: 1s, 2s, 4s, ... capped at max. It is
// a free function so tests can check the sequence on a zero-value supervisor.
func backoffDelay(attempt int, max time.Duration) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	d := time.Second
	for i := 0; i < attempt && d < max; i++ {
		d *= 2
	}
	if d > max {
		return max
	}
	return d
}

func (s *supervisor) backoff(attempt int) time.Duration {
	return backoffDelay(attempt, defaultBackoff)
}

// status is what /health reports for this helper: "off", "up", "restarting",
// "down", "idle" or "idle-failed". A supervisor that was never started is off; one whose
// helper died and whose restarts keep failing is down until the process goes
// away; one whose helper was stopped for being unused (idleExit) is idle until
// the next call starts it again, and "idle-failed" is that state after the
// last start from idle failed (further starts are refused for a back-off).
func (s *supervisor) status() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch s.state {
	case "", stateOff:
		return stateOff
	case stateUp:
		if s.h == nil {
			return stateRestart
		}
		return stateUp
	case stateIdle:
		if s.wakeFails > 0 {
			return stateIdleFailed
		}
		return stateIdle
	default:
		return s.state
	}
}

// retryAfter is the Retry-After (seconds) that goes with the unavailability:
// 5 while a restart is pending, and the back-off itself once the helper is
// terminally down. Zero means "not unavailable".
func (s *supervisor) retryAfter() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch s.state {
	case stateRestart:
		return core.RetryAfter
	case stateDown:
		// Terminal: nothing in this process brings the helper back, only a
		// restart of the plugin does, so clients are not invited to retry
		// soon.
		return downRetryAfter
	case stateIdle:
		// A failed start from idle is refused until its back-off has run out.
		return int((s.wakeRemainingLocked() + time.Second - 1) / time.Second)
	default:
		return 0
	}
}

// unavailableLocked explains why there is no helper. The sentinel is what the
// HTTP layer maps to 503 + Retry-After, so callers never see a dead-pipe
// message they cannot act on.
func (s *supervisor) unavailableLocked() error {
	// The text is state-specific: a restart is under way, or it is not and
	// only a restart of the plugin helps.
	if s.state == stateDown {
		return fmt.Errorf("%w: the refiner failed repeatedly, restart the plugin", ErrRefinerUnavailable)
	}
	if s.state == stateIdle {
		if s.last != nil {
			if rem := s.wakeRemainingLocked(); rem > 0 {
				return fmt.Errorf("%w: starting it again after an idle stop failed (%v); not trying again for %s", ErrRefinerUnavailable, s.last, rem.Round(time.Second))
			}
			return fmt.Errorf("%w: starting it again after an idle stop failed (%v)", ErrRefinerUnavailable, s.last)
		}
		return fmt.Errorf("%w: it was stopped while idle and is starting again", ErrRefinerUnavailable)
	}
	if s.last != nil {
		return fmt.Errorf("%w: its process died and is being restarted (%v)", ErrRefinerUnavailable, s.last)
	}
	return fmt.Errorf("%w: its process died and is being restarted", ErrRefinerUnavailable)
}

// spawn starts a helper. The decision to fail it (test seams) and the hook
// are read under the lock; the process is started without it held, because
// loading a model takes seconds.
//
// Every spawn is counted as pending until its caller has adopted or closed the
// child (spawnDone), so close() can wait for a start in flight; the load also
// stops when close() cancels the spawn context.
func (s *supervisor) spawn() (*helper, error) {
	s.mu.Lock()
	s.pending++
	if s.closed {
		s.mu.Unlock()
		return nil, fmt.Errorf("%w: closed", ErrRefinerUnavailable)
	}
	if s.spawnCtx == nil {
		s.spawnCtx, s.spawnCancel = context.WithCancel(context.Background())
	}
	ctx := s.spawnCtx
	fail, hook := s.failAll || s.failNext, s.spawnHook
	if s.failNext {
		s.failNext = false
	}
	mode, model, lang, att := s.mode, s.model, s.lang, s.attRight
	s.mu.Unlock()
	if fail {
		return nil, fmt.Errorf("asr helper restart suppressed (GLEANN test seam)")
	}
	if hook != nil {
		return hook(s)
	}
	return startHelperCtx(ctx, mode, model, lang, att)
}

// spawnDone ends the pending count of one spawn, once its child has been
// adopted or closed (or there was none).
func (s *supervisor) spawnDone() {
	s.mu.Lock()
	s.pending--
	if s.pending <= 0 && s.pendingCh != nil {
		close(s.pendingCh)
		s.pendingCh = nil
	}
	s.mu.Unlock()
}

// wakeRemainingLocked is how much longer a start from idle is refused.
func (s *supervisor) wakeRemainingLocked() time.Duration {
	if s.wakeFails == 0 {
		return 0
	}
	if rem := s.wakeRetryAt.Sub(s.now()); rem > 0 {
		return rem
	}
	return 0
}

// wakeBackoff is the refusal after the n-th consecutive failed start from
// idle: 30 s, doubling, capped at 10 minutes.
func (s *supervisor) wakeBackoff(n int) time.Duration {
	d, ceiling := s.wakeBase, s.wakeMax
	if d <= 0 {
		d = wakeBackoffBase
	}
	if ceiling <= 0 {
		ceiling = wakeBackoffMax
	}
	for i := 1; i < n && d < ceiling; i++ {
		d *= 2
	}
	if d > ceiling {
		d = ceiling
	}
	return d
}

// adopt finishes a start: the "a start is in progress" flag is cleared and
// the helper installed, or the failure recorded, in one critical section, so
// nobody else decides to spawn while this one is still adopting.
func (s *supervisor) adopt(h *helper, spawnErr error) error {
	defer s.spawnDone()
	s.mu.Lock()
	s.starting = false
	waking := s.waking
	if spawnErr != nil {
		s.waking = false
		s.last = spawnErr
		if waking && !s.closed {
			s.wakeFails++
			back := s.wakeBackoff(s.wakeFails)
			s.wakeRetryAt = s.now().Add(back)
			log.Printf("[tc] %s helper: starting it again after an idle stop failed (%d in a row), not trying again for %s: %v", s.mode, s.wakeFails, back, spawnErr)
		}
		s.fireLocked()
		s.mu.Unlock()
		if waking {
			// The helper was stopped on purpose and could not be brought
			// back (the memory it gave back may be in use now). That is a
			// temporary refusal, answered 503 + Retry-After; the state stays
			// idle, and starts are refused for a back-off before the next
			// call tries again.
			return fmt.Errorf("%w: starting it again after an idle stop failed: %v", ErrRefinerUnavailable, spawnErr)
		}
		return spawnErr
	}
	// waking stays set while the helper is installed, so that it does not
	// start its idle clock before the call that woke it has taken it.
	armed, adopted := s.installLocked(h)
	s.waking = false
	live := s.h != nil && !s.closed
	s.mu.Unlock()
	if !adopted {
		// Closed down, or someone else's helper is in place. Collecting this
		// child happens outside the supervisor lock: the reaper's hook takes it.
		_ = h.close()
		if live {
			return nil
		}
		return s.statusErr()
	}
	if !armed {
		// The process was gone before its death hook could be armed.
		s.died(h)
	}
	return nil
}

// installLocked puts a fresh helper in place and arms its death hook.
// Arming happens under the supervisor lock, which is what closes the window
// where a process could exit between being started and being watched: the
// reaper records the exit under the helper lock before it reads the hook, and
// an armed hook therefore always runs.
func (s *supervisor) installLocked(h *helper) (armed, adopted bool) {
	if s.closed || s.h != nil || s.state == stateDown {
		return false, false
	}
	// fails is deliberately kept: it is reset by markProven, once the helper
	// has answered a call.
	s.h, s.state, s.last, s.proven = h, stateUp, nil, false
	s.wakeFails, s.wakeRetryAt = 0, time.Time{}
	s.upSince, s.inflight, s.callDied = s.now(), 0, nil
	armed = h.setOnExit(s.died)
	if !s.waking {
		s.armIdleLocked()
	}
	s.fireLocked()
	return armed, true
}

// statusErr explains the current state to a caller.
func (s *supervisor) statusErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.unavailableLocked()
}

// died is the reaper's exit hook. It runs on the reaper goroutine, with the
// helper's lock released, and returns before the helper's done channel
// closes: the detach and the state change are therefore visible to anyone
// waiting on that channel, while the slow part (starting a replacement) runs
// on its own goroutine.
func (s *supervisor) died(dead *helper) {
	s.mu.Lock()
	if s.h != dead {
		s.mu.Unlock()
		return // already detached by close() or replaced
	}
	s.h = nil
	duringCall := s.inflight > 0 || s.callDied == dead
	s.inflight, s.callDied = 0, nil
	now := s.now()
	idle := !duringCall && (s.proven || now.Sub(s.upSince) >= s.healthy())
	switch {
	case s.closed:
	case idle:
		// Nothing failed: the process was lost between requests after a
		// healthy period (an OOM kill, an operator). Restart with back-off,
		// but bound a crash loop by a per-hour budget instead.
		recent := s.idleDeaths[:0]
		for _, at := range s.idleDeaths {
			if now.Sub(at) < idleWindow {
				recent = append(recent, at)
			}
		}
		s.idleDeaths = append(recent, now)
		s.idleBack = len(s.idleDeaths) - 1
		if len(s.idleDeaths) > s.idleLimit() {
			s.state = stateDown
		}
	default:
		// It died during a call or before proving itself: a failed start,
		// however well it loaded, so the back-off escalates and the count
		// moves toward the terminal state.
		s.fails++
		if s.fails >= s.downLimit() {
			s.state = stateDown
		}
	}
	if s.closed {
		s.state = stateOff
		s.fireLocked()
		s.mu.Unlock()
		return
	}
	if s.state == stateDown {
		s.fireLocked()
		s.mu.Unlock()
		log.Printf("[tc] %s helper gone, not restarting (down after %d failed restarts)", s.mode, s.fails)
		return
	}
	s.state = stateRestart
	if s.last == nil {
		s.last = errors.New("helper process exited")
	}
	launch := !s.loop
	s.loop = true
	s.fireLocked()
	s.mu.Unlock()
	log.Printf("[tc] %s helper gone, restarting", s.mode)
	if launch {
		go s.restartLoop()
	}
}

// stopLocked hands the restart loop the channel that shutdown closes.
func (s *supervisor) stopLocked() chan struct{} {
	if s.stop == nil {
		s.stop = make(chan struct{})
	}
	return s.stop
}

// restartLoop is the single restart pass: exponential back-off, one spawn at
// a time, and an exit as soon as a helper is in place, the supervisor is
// closed, or maxDown spawns have failed.
func (s *supervisor) restartLoop() {
	s.mu.Lock()
	stop := s.stopLocked()
	s.mu.Unlock()
	for {
		s.mu.Lock()
		if s.closed || s.h != nil || s.state == stateDown {
			// Down is terminal: reloading a model this machine cannot hold,
			// over and over, is how a machine gets brought to its knees.
			s.loop = false
			s.mu.Unlock()
			return
		}
		d, sleep := s.backoffOf(s.fails+s.idleBack), s.sleepFn
		s.mu.Unlock()

		if sleep != nil {
			_ = sleep(d)
		} else if d > 0 {
			select {
			case <-time.After(d):
			case <-stop:
			}
		}

		s.mu.Lock()
		if s.closed || s.h != nil || s.state == stateDown {
			s.loop = false
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()

		h, err := s.spawn()
		s.mu.Lock()
		if s.closed || s.h != nil {
			s.loop = false
			s.mu.Unlock()
			if h != nil {
				_ = h.close()
			}
			s.spawnDone()
			return
		}
		if err != nil {
			s.fails++
			s.last = err
			if s.fails >= s.downLimit() {
				s.state = stateDown
				log.Printf("[tc] %s helper: %d restarts failed, giving up: %v", s.mode, s.fails, err)
			}
			s.fireLocked()
			s.mu.Unlock()
			s.spawnDone()
			continue
		}
		tried := s.fails
		armed, adopted := s.installLocked(h)
		s.loop = false
		live := s.h != nil && !s.closed
		s.mu.Unlock()
		if !adopted {
			_ = h.close()
			s.spawnDone()
			if !live {
				log.Printf("[tc] %s helper: not adopting a replacement (%s)", s.mode, s.status())
			}
			return
		}
		s.spawnDone()
		log.Printf("[tc] %s helper restarted after %d failed attempt(s)", s.mode, tried)
		if !armed {
			s.died(h)
		}
		return
	}
}

// start puts a helper in place and waits for it. Used at construction, where
// a model that cannot be loaded must be reported to whoever asked for it.
func (s *supervisor) start() error {
	s.mu.Lock()
	if s.closed {
		err := s.unavailableLocked()
		s.mu.Unlock()
		return err
	}
	if s.h != nil || s.starting || s.loop {
		s.mu.Unlock()
		return nil
	}
	s.starting = true
	s.mu.Unlock()

	h, err := s.spawn()
	return s.adopt(h, err)
}

// ensure makes sure a helper is usable, or says why it is not. policy tells
// it what the caller can afford: a call that ran into the death waits and
// gets retried, an arrival while nothing has failed yet may wait, and a
// latency-bound pass does not wait at all.
func (s *supervisor) ensure(ctx context.Context, policy int) error {
	for {
		s.mu.Lock()
		if s.closed {
			err := s.unavailableLocked()
			s.mu.Unlock()
			return err
		}
		if s.h != nil {
			s.mu.Unlock()
			return nil
		}
		if s.state == stateDown {
			// Terminal: the model does not fit or the helper cannot start.
			// Reloading it on every request would only repeat the failure.
			err := s.unavailableLocked()
			s.mu.Unlock()
			return err
		}
		if s.stopDone != nil {
			// An idle stop is still shutting the old process down. Starting
			// the new one only after it is gone keeps two copies of the
			// model from being in memory at once.
			done := s.stopDone
			s.mu.Unlock()
			select {
			case <-done:
			case <-ctx.Done():
				return ctx.Err()
			}
			continue
		}
		if s.state == stateIdle && !s.starting && s.wakeRemainingLocked() > 0 {
			// The last start from idle failed and its back-off has not run
			// out: refuse at once instead of loading the model again.
			err := s.unavailableLocked()
			s.mu.Unlock()
			return err
		}
		if !s.loop && !s.starting {
			// Nobody is starting one: do it here, outside the lock, so
			// health checks and other calls are not blocked by the load.
			s.starting = true
			if s.state == stateIdle {
				s.waking = true
				log.Printf("[tc] %s helper was stopped while idle, starting it again", s.mode)
			}
			s.mu.Unlock()
			h, err := s.spawn()
			if aerr := s.adopt(h, err); aerr != nil {
				return aerr
			}
			continue
		}
		if policy != waitAlways && !(policy == waitIfPromising && (s.fails == 0 || s.waking)) {
			err := s.unavailableLocked()
			s.mu.Unlock()
			return err
		}
		ready, win := s.ready, s.window()
		if s.waking {
			// Another call is bringing the helper back from idle: that is a
			// model load, not a restart after a death, and takes as long as
			// the load does.
			win = wakeWindow
		}
		if ready == nil {
			s.ready = make(chan struct{})
			ready = s.ready
		}
		s.mu.Unlock()
		return s.awaitHelper(ctx, ready, win)
	}
}

// awaitHelper watches for a replacement inside the retry window. The lock is
// not held while waiting.
func (s *supervisor) awaitHelper(ctx context.Context, ready chan struct{}, win time.Duration) error {
	deadline := time.NewTimer(win)
	defer deadline.Stop()
	for {
		select {
		case <-ready:
			s.mu.Lock()
			if s.h != nil {
				s.mu.Unlock()
				return nil
			}
			if s.closed || s.state == stateDown || (s.state == stateIdle && !s.starting) {
				// Closed, given up, or the start that was bringing the
				// helper back from idle failed: nothing is coming.
				err := s.unavailableLocked()
				s.mu.Unlock()
				return err
			}
			if s.ready == nil {
				s.ready = make(chan struct{})
			}
			ready = s.ready
			s.mu.Unlock()
		case <-deadline.C:
			s.mu.Lock()
			if s.h != nil { // woken between the timer and the lock
				s.mu.Unlock()
				return nil
			}
			err := s.unavailableLocked()
			s.mu.Unlock()
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// call runs one operation on the helper, starting or replacing it as needed.
// It is the policy for calls that can afford to wait out a restart (an
// utterance refinement at the end of a dictation).
func (s *supervisor) call(ctx context.Context, op byte, pcm []int16) (reply, error) {
	return s.run(ctx, waitIfPromising, op, "", pcm)
}

// callLang is call for one offline piece in lang ("": the model decides). A
// helper from before 'U' uses the language it was started with.
func (s *supervisor) callLang(ctx context.Context, lang string, pcm []int16) (reply, error) {
	return s.run(ctx, waitIfPromising, 'U', lang, pcm)
}

// callNow is call without waiting for a restart. The batch pass of a
// streaming session runs 'R', 'A' and 'F' back to back and cannot restart in
// the middle of itself, so it hands the whole pass back to the caller with
// the sentinel and lets the next one run on the replacement.
func (s *supervisor) callNow(ctx context.Context, op byte, pcm []int16) (reply, error) {
	return s.run(ctx, noWait, op, "", pcm)
}

func (s *supervisor) run(ctx context.Context, policy int, op byte, lang string, pcm []int16) (reply, error) {
	if err := ctx.Err(); err != nil {
		return reply{}, err
	}
	hp, err := s.acquire(ctx, policy)
	if err != nil {
		return reply{}, err
	}
	rep, err := hp.callLang(ctx, op, lang, pcm)
	if err == nil {
		s.endCall(hp, false)
		s.markProven(hp)
		return rep, nil
	}
	// Did the pipe die, or did the operation itself fail? A helper that
	// answers with an error field is still a helper: the caller's error is
	// the honest one and no restart is warranted.
	if hp.deadErr() == nil {
		if gone, _ := hp.died(); !gone {
			s.endCall(hp, false)
			return rep, err
		}
	}
	s.endCall(hp, true)
	// The pipe broke under this call, but the reaper may not have collected
	// the process yet: until it has, the supervisor still counts it as the
	// live helper. Wait for the reaper (killing a process that closed its
	// pipes yet lingers), so the death is accounted for before looking for a
	// replacement, and the old process is never left behind.
	if !hp.reaped(ctx, s.window()) {
		return reply{}, ctx.Err()
	}
	if policy == noWait {
		// A pass of several dependent operations ('R', 'A'..., 'F') cannot
		// continue on a fresh helper that never saw the earlier ones: the
		// whole pass fails, and a partial result is never a success.
		return reply{}, s.statusErr()
	}
	// This call - and only this call - now waits for the automatic restart
	// and retries once on the replacement.
	hp2, ferr := s.acquire(ctx, waitAlways)
	if ferr != nil {
		return reply{}, ferr
	}
	if hp2 == hp {
		s.endCall(hp2, false)
		return rep, err // no replacement: report the original failure
	}
	rep2, err2 := hp2.callLang(ctx, op, lang, pcm)
	s.endCall(hp2, err2 != nil && hp2.deadErr() != nil)
	if err2 == nil {
		s.markProven(hp2)
	}
	return rep2, err2
}

// acquire makes sure a helper is usable and hands it out for one call. The
// call is counted in the same critical section that found the helper, so an
// idle stop can never take the helper away between the two; one that took it
// just before is simply waited out and the helper started again.
func (s *supervisor) acquire(ctx context.Context, policy int) (*helper, error) {
	for {
		if err := s.ensure(ctx, policy); err != nil {
			return nil, err
		}
		if hook := s.acquireHook; hook != nil {
			s.mu.Lock()
			s.acquireHook = nil // once
			s.mu.Unlock()
			hook()
		}
		s.mu.Lock()
		if hp := s.h; hp != nil {
			s.inflight++
			s.activity++
			s.idleGen++
			if s.idleTimer != nil {
				s.idleTimer.Stop()
				s.idleTimer = nil
			}
			s.mu.Unlock()
			return hp, nil
		}
		again := s.state == stateIdle && !s.closed
		err := s.unavailableLocked()
		s.mu.Unlock()
		if !again {
			return nil, err
		}
	}
}

// endCall closes the in-flight accounting of one call; broke records that the
// helper's pipe died under it, which the reaper's hook may see only later.
func (s *supervisor) endCall(hp *helper, broke bool) {
	s.mu.Lock()
	if s.h == hp {
		if broke {
			s.callDied = hp
		}
		if s.inflight > 0 {
			s.inflight--
		}
		if s.inflight == 0 && !broke {
			s.armIdleLocked()
		}
	}
	s.mu.Unlock()
}

// markProven records that hp answered a call: from then on a death of it
// starts the failure count over.
func (s *supervisor) markProven(hp *helper) {
	s.mu.Lock()
	if s.h == hp && !s.proven {
		s.proven, s.fails = true, 0
	}
	s.mu.Unlock()
}

// setIdleExit sets how long a helper may go without a call before it is
// stopped (0 or less: never). A helper already running starts its idle clock
// now.
func (s *supervisor) setIdleExit(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d < 0 {
		d = 0
	}
	s.idleExit = d
	s.armIdleLocked()
}

// armIdleLocked (re)starts the idle clock of the installed helper: it is
// called when a helper is installed and when the last running call ends. A
// call in progress, or no idleExit, leaves no clock running.
func (s *supervisor) armIdleLocked() {
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
	// A timer that already fired and waits for the lock cannot be stopped;
	// the generation tells idleStop that it was replaced or cancelled.
	s.idleGen++
	if s.idleExit <= 0 || s.closed || s.h == nil || s.inflight > 0 {
		return
	}
	h, seen, gen := s.h, s.activity, s.idleGen
	s.idleTimer = time.AfterFunc(s.idleExit, func() { s.idleStop(h, seen, gen) })
}

// idleStop stops helper h if nothing has used it since its idle clock was
// armed (seen is the call count then). Like close(), it detaches the helper
// before shutting it down, so the reaper's death hook finds it already gone:
// no failure is counted and no restart loop starts. The next call starts a
// helper again through ensure().
func (s *supervisor) idleStop(h *helper, seen, gen uint64) {
	s.mu.Lock()
	if s.closed || s.idleExit <= 0 || s.idleGen != gen || s.h != h || s.inflight > 0 || s.activity != seen || s.state != stateUp {
		s.mu.Unlock()
		return // in use again, replaced, or closed since the clock was armed
	}
	done := make(chan struct{})
	s.h, s.state, s.last, s.callDied = nil, stateIdle, nil, nil
	s.idleTimer, s.stopDone = nil, done
	idle := s.idleExit
	s.fireLocked()
	s.mu.Unlock()
	log.Printf("[tc] %s helper unused for %s, stopping it to free its memory (it starts again on the next call)", s.mode, idle)
	_ = h.close()
	s.mu.Lock()
	if s.stopDone == done {
		s.stopDone = nil
	}
	s.fireLocked()
	s.mu.Unlock()
	close(done)
}

// close stops supervising: no more restarts, and the helper is asked to quit.
// It returns only after an idle stop in progress and a start in flight (a wake
// from idle, a restart) are over, so no helper process this supervisor started
// outlives it; a model load in progress is cancelled. Safe to call more than once and from any goroutine; it never returns an
// error worth acting on, because there is nothing left to do about it.
func (s *supervisor) close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.state = stateOff
	dead := s.h
	s.h = nil
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
	stopping := s.stopDone
	if s.spawnCancel != nil {
		s.spawnCancel() // a model load in progress ends
	}
	var pend chan struct{}
	if s.pending > 0 {
		if s.pendingCh == nil {
			s.pendingCh = make(chan struct{})
		}
		pend = s.pendingCh
	}
	if s.stop != nil && !s.stopClosed {
		close(s.stop)
		s.stopClosed = true
	}
	s.fireLocked()
	s.mu.Unlock()
	if dead != nil {
		_ = dead.close()
	}
	if stopping != nil {
		// An idle stop is shutting the previous helper down; it is bounded
		// by helper.close (a kill after 500 ms).
		<-stopping
	}
	if pend != nil {
		// A start was in flight (a wake from idle, a restart): its child is
		// closed by whoever spawned it, now that the supervisor is closed.
		<-pend
	}
	return nil
}
