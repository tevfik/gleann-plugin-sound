// Package httpserver implements the HTTP plugin server for gleann integration.
//
// It implements the gleann plugin contract:
//
//	GET  /health  → {"status":"ok","ready":true,"plugin":"gleann-plugin-sound","capabilities":[...]}
//	GET  /info    → name, version, schema_version, capabilities, extensions
//	POST /convert → multipart "file"; returns {"markdown","text","segments","language"}
//
// Programs that know OpenAI's API get the same transcription from
// POST /v1/audio/transcriptions (openai.go).
//
// The plugin advertises "audio-transcription", which is how current gleann
// routes audio (GLEANN_AUDIO_PLUGIN_URL, used with --multimodal-model), and
// "document-extraction" for older gleann versions. Files with no speech get
// HTTP 422 so gleann skips them instead of indexing an empty transcript.
package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/audio"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/pipeline"
	"github.com/tevfik/gleann-plugin-sound/internal/remote"
	"github.com/tevfik/gleann-plugin-sound/internal/systools"
	"github.com/tevfik/gleann/modules/settings"
)

// PluginVersion is reported by /info and compared by `update`. main replaces
// it with the release tag stamped in by -ldflags "-X main.version=...".
// "dev" marks a build without a stamped version.
var PluginVersion = "dev"

const (
	// PluginName is the registry name.
	PluginName = "gleann-plugin-sound"
	// SchemaVersion is the gleann plugin protocol version this server speaks.
	SchemaVersion = 2

	// requestTimeout bounds a single transcription (RTF is ~0.2, so this
	// covers recordings of several hours).
	requestTimeout = 30 * time.Minute

	// DefaultMaxDuration is the longest recording /convert accepts unless
	// configured otherwise.
	DefaultMaxDuration = 2 * time.Hour
)

// maxRefineConverts is how many recordings the refiner path keeps decoded at
// once; further requests wait for their turn. There is one refiner process, so
// more would only cost memory.
const maxRefineConverts = 2

// readHeaderTimeout bounds how long a client may take to send its request
// headers; bodies are not timed, a large upload over a slow link is legitimate.
const readHeaderTimeout = 10 * time.Second

// probeTimeout bounds the duration probe on its own so a pathological file
// cannot spend the whole request deadline there; a variable so tests can
// shorten it.
var probeTimeout = 30 * time.Second

// Capabilities advertised to gleann.
var Capabilities = []string{"audio-transcription", "document-extraction"}

// SupportedExts lists the media types accepted by /convert (anything ffmpeg reads).
var SupportedExts = []string{
	".mp3", ".wav", ".m4a", ".flac", ".ogg", ".opus", ".aac", ".wma",
	".webm", ".mp4", ".mkv", ".avi",
}

// validateUpload is core.ValidateUpload; a variable so tests with a fake engine
// do not need ffmpeg.
var validateUpload = core.ValidateUpload

// probeDuration is core.ProbeDuration; a variable so tests with fake media do
// not need ffprobe.
var probeDuration = core.ProbeDuration

// checkDuration rejects media longer than the configured cap before anything
// is decoded. It returns the HTTP status and message to send, or 0.
func (s *Server) checkDuration(ctx context.Context, path string) (int, string) {
	if s.maxDuration <= 0 {
		return 0, ""
	}
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	d, err := probeDuration(pctx, path)
	// A killed ffprobe/ffmpeg reports "signal: killed", not a context error, so
	// decide from the contexts: the probe's own deadline (422) or a request that
	// is already over (client gone, request deadline).
	if err != nil {
		if ctx.Err() != nil {
			return http.StatusRequestTimeout, "request ended while reading the media duration"
		}
		if pctx.Err() != nil {
			return http.StatusUnprocessableEntity, "timed out reading the media duration"
		}
	}
	switch {
	case err == nil:
		if d > s.maxDuration {
			return http.StatusRequestEntityTooLarge,
				fmt.Sprintf("media is %s long; the limit is %s", d.Round(time.Second), s.maxDuration)
		}
	case errors.Is(err, core.ErrDurationUnknown):
		log.Printf("[plugin-serve] duration of the upload is not declared; the %s cap cannot be checked", s.maxDuration)
	case errors.Is(err, exec.ErrNotFound):
		log.Printf("[plugin-serve] ffprobe/ffmpeg not found; the %s duration cap is not enforced", s.maxDuration)
	default:
		log.Printf("[plugin-serve] cannot probe duration: %v", err)
	}
	return 0, ""
}

// writeTooLong answers 413 when decoding crossed the duration cap although the
// container declared a shorter (or no) duration.
func (s *Server) writeTooLong(w http.ResponseWriter) {
	writeError(w, http.StatusRequestEntityTooLarge,
		fmt.Sprintf("decoded audio is longer than the limit of %s (the file's declared duration was wrong)", s.maxDuration))
}

// maxUploadBytes bounds the request body of /convert.
const maxUploadBytes = 256 << 20

func extSupported(ext string) bool {
	for _, e := range SupportedExts {
		if e == ext {
			return true
		}
	}
	return false
}

// decodeStatus maps a decode failure to an HTTP status: a missing ffmpeg or
// ffprobe is a dependency problem of the plugin host (503 + install hint,
// contract code dependency_missing), anything else means the uploaded file
// is not usable audio (422).
func decodeStatus(err error) int {
	if errors.Is(err, exec.ErrNotFound) {
		return http.StatusServiceUnavailable
	}
	return http.StatusUnprocessableEntity
}

// ffmpegMissingHint is the operator-facing fix for a 503 dependency_missing.
func ffmpegMissingHint() string {
	return "ffmpeg is not installed on the plugin host: /convert needs ffmpeg and ffprobe. Install it (" +
		systools.FFmpeg().Hint() + ") and retry."
}

// writeDependencyMissing answers the 503 with the plan-12 contract code.
func writeDependencyMissing(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": ffmpegMissingHint(),
		"code":  "dependency_missing",
	})
}

// EngineFactory creates a Transcriber on demand. Used for lazy model loading.
type EngineFactory func() (core.Transcriber, error)

// Server is a lightweight HTTP plugin server for gleann document extraction.
type Server struct {
	factory  EngineFactory
	language string

	// A failed factory call is remembered for a while so requests fail fast (a
	// remote server that drops packets would otherwise stall each one while mu
	// is held). Written under mu; /health reads it without, as mu is held while
	// a model loads.
	loadFail  atomic.Pointer[loadFailure]
	reloading atomic.Bool      // a load started by /health is running
	now       func() time.Time // clock; nil: time.Now
	port      int

	corrector *core.Corrector
	refiner   core.Refiner        // optional second pass for /live utterances
	pieces    pipeline.FileConfig // /convert's speech pieces (EndpointSilence, MaxSegment); zero: the pipeline's defaults
	speakers  core.SpeakerLabeler
	// speakerScore is the default for showing match scores in text output
	// (a request's speaker_score overrides it).
	speakerScore bool
	// speakerMethod is the default way /convert labels speakers (core.SpeakerMethod*;
	// "" is diarize); a request's speaker_method overrides it.
	speakerMethod string
	openVAD       func() (core.VADProvider, func())              // per-session voice activity detector
	decode        func(context.Context, string) ([]int16, error) // upload decoder; nil: ffmpeg

	// modelName is what /v1/models lists; "" is PluginName.
	modelName string

	host  string // listen address; loopback unless set
	token string // access token (--token); required on every route except /health when non-empty
	// pluginToken is the token gleann generated for this process
	// (GLEANN_PLUGIN_TOKEN); accepted in addition to token.
	pluginToken string
	// maxDuration caps the media length /convert accepts; 0 disables the cap.
	maxDuration time.Duration
	liveSlot    chan struct{}
	// liveCtx ends when the server begins to shut down: the /live sessions
	// then finish. Their connections are not covered by http.Server.Shutdown.
	liveCtx    context.Context
	liveCancel context.CancelFunc

	// mu guards the lazily loaded engine (and is held while it loads), never
	// while it transcribes: a new /live session must not wait for a /convert.
	mu        sync.Mutex
	engine    core.Transcriber
	engClosed bool // no engine is loaded any more

	// inferSlot is held by the /convert that is using the engine: the engines
	// transcribe one file at a time. Waiting for it ends with the request.
	inferSlot chan struct{}
	// refineSlots bounds how many /convert requests on the refiner path hold a
	// decoded recording in memory (up to 230 MB each at the default cap).
	refineSlots chan struct{}

	srvMu    sync.Mutex
	srv      *http.Server
	stopped  bool
	closeEng sync.Once
	engErr   error
	// closeRef guarantees the refiner's sidecar helper is released exactly
	// once, on Shutdown or Close, before the process exits (S3).
	closeRef sync.Once
	refErr   error

	// S3 shutdown parity: rootCtx is the BaseContext of every request;
	// Shutdown cancels it when the drain deadline passes, which revokes the
	// contexts of parked handlers (and the ffmpeg children they started with
	// exec.CommandContext) even on hijacked connections.
	rootCtx    context.Context
	rootCancel context.CancelFunc

	// uploads tracks the in-flight /convert temp files so Shutdown can
	// remove those of handlers parked past the drain deadline.
	uploads uploadSet

	// fallbackDir is a private os.MkdirTemp staging dir, used only when the
	// per-user staging dir fails its safety checks.
	fallbackMu  sync.Mutex
	fallbackDir string

	// release bookkeeping: an abandoned (wedged) release is not waited for
	// again by the next caller.
	relMu        sync.Mutex
	relDone      chan error
	relAbandoned bool

	// S4 dependency advertising.
	deps        *depsCache
	modelLoaded atomic.Bool
}

// SetVADFactory overrides how /live sessions get their voice activity detector
// (default: audio.OpenVAD, i.e. Silero when its model is present).
func (s *Server) SetVADFactory(f func() (core.VADProvider, func())) { s.openVAD = f }

// SetSpeakers makes /live label each utterance with its speaker.
func (s *Server) SetSpeakers(l core.SpeakerLabeler) { s.speakers = l }

// SetSpeakerScore sets whether /convert transcripts and the speaker_label of
// /convert and /live show the match score ("Tevfik (0.82)") unless the request
// says otherwise.
func (s *Server) SetSpeakerScore(on bool) { s.speakerScore = on }

// SetSpeakerMethod sets how /convert labels speakers unless the request says
// otherwise: core.SpeakerMethodDiarize or core.SpeakerMethodPerStretch.
func (s *Server) SetSpeakerMethod(m string) { s.speakerMethod = m }

// requestSpeakerMethod reads a request's speaker_method; an empty value leaves
// def, anything but diarize or per-stretch is an error.
func requestSpeakerMethod(v, def string) (string, error) {
	if strings.TrimSpace(v) == "" {
		return core.ParseSpeakerMethod(def)
	}
	return core.ParseSpeakerMethod(v)
}

// requestSpeakerScore reads a request's speaker_score (true or false); an empty
// value leaves def.
func requestSpeakerScore(v string, def bool) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "":
		return def, nil
	case "true", "1":
		return true, nil
	case "false", "0":
		return false, nil
	}
	return def, fmt.Errorf("invalid speaker_score %q (use true or false)", v)
}

// SetRefiner enables background re-transcription of /live utterances.
func (s *Server) SetRefiner(r core.Refiner) { s.refiner = r }

// SetPieces sets how /convert cuts speech into pieces, on the refiner path and
// for a remote (openai) engine: stretches separated by pauses shorter than pause
// become one piece, pieces longer than maxLen are split. Zero keeps the
// pipeline's defaults (0.7 s, 25 s). A recognizer service such as Qwen3-ASR is
// more accurate on longer pieces than on 0.7 s cuts.
func (s *Server) SetPieces(pause, maxLen time.Duration) {
	s.pieces.EndpointSilence, s.pieces.MaxSegment = pause, maxLen
}

// fileConfig is the offline pipeline's configuration for one /convert.
func (s *Server) fileConfig(method string) pipeline.FileConfig {
	return pipeline.FileConfig{
		Corrector:       s.corrector,
		Speakers:        s.speakers,
		SpeakerMethod:   method,
		EndpointSilence: s.pieces.EndpointSilence,
		MaxSegment:      s.pieces.MaxSegment,
	}
}

// SetDecoder replaces how /convert decodes an upload to 16 kHz mono PCM
// (default: ffmpeg), so tests need no ffmpeg. The container check that runs
// ffmpeg before decoding and the ffmpeg dependency gate in front of /convert
// are skipped with it.
func (s *Server) SetDecoder(f func(context.Context, string) ([]int16, error)) { s.decode = f }

// decodeUpload decodes an upload with the configured decoder.
func (s *Server) decodeUpload(ctx context.Context, path string) ([]int16, error) {
	if s.decode != nil {
		start := time.Now()
		defer func() { core.NoteDecode(ctx, time.Since(start)) }()
		return s.decode(ctx, path)
	}
	return decodeFile(ctx, path)
}

// SetCorrector installs word corrections applied to every transcript.
func (s *Server) SetCorrector(c *core.Corrector) { s.corrector = c }

// New creates a new plugin HTTP server.
// The engine is loaded lazily on the first /convert request so that the
// health endpoint responds immediately (within the PluginManager's 10s timeout).
func New(factory EngineFactory, language string, port int) *Server {
	rootCtx, rootCancel := context.WithCancel(context.Background())
	liveCtx, liveCancel := context.WithCancel(rootCtx)
	return &Server{
		liveCtx:    liveCtx,
		liveCancel: liveCancel,
		factory:    factory,
		language:   language,
		port:       port,
		host:       "127.0.0.1",
		openVAD:    audio.OpenVAD,
		liveSlot:   make(chan struct{}, DefaultMaxLive),
		rootCtx:    rootCtx,
		rootCancel: rootCancel,
		deps:       &depsCache{},

		inferSlot:   make(chan struct{}, 1),
		refineSlots: make(chan struct{}, maxRefineConverts),
	}
}

// SetListen sets the bind address. Anything but loopback requires a token,
// because /live exposes the microphone path to the network.
func (s *Server) SetListen(host, token string, maxLive int) error {
	if host == "" {
		host = "127.0.0.1"
	}
	if token == "" && s.pluginToken == "" && !isLoopback(host) {
		return fmt.Errorf("refusing to listen on %q without an access token (--token)", host)
	}
	s.host, s.token = host, token
	if maxLive > 0 {
		s.liveSlot = make(chan struct{}, maxLive)
	}
	return nil
}

// Handler returns the HTTP handler (used by Serve and by tests).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/info", s.handleInfo)
	mux.HandleFunc("/convert", s.handleConvert)
	mux.HandleFunc(transcriptionsPath, s.handleTranscriptions)
	mux.HandleFunc("/v1/models", s.handleModelList)
	mux.HandleFunc("/live", s.handleLive)
	mux.HandleFunc("/settings", s.handleSettings)
	// Model downloads for the same clients; they outlive the request, not the
	// server.
	mux.Handle("/models", config.Catalog().Handler(s.rootCtx, s.authorizedConfig))
	return s.guard(mux)
}

// SetPluginToken sets the token gleann passes in GLEANN_PLUGIN_TOKEN. Call it
// before SetListen. It is accepted alongside the operator's --token.
func (s *Server) SetPluginToken(token string) { s.pluginToken = token }

// SetMaxDuration caps the duration of media accepted by /convert (0 = no cap).
func (s *Server) SetMaxDuration(d time.Duration) { s.maxDuration = d }

// Serve starts the HTTP server. Blocks until the server is shut down.
// A shutdown requested through Shutdown or Close is not an error.
func (s *Server) Serve() error {
	mux := http.NewServeMux()
	mux.Handle("/", s.Handler())

	addr := net.JoinHostPort(s.host, fmt.Sprint(s.port))
	// Listen explicitly (rather than ListenAndServe) so the stale-upload
	// sweep can run the instant the port is ours and before the first
	// connection is accepted.
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:    addr,
		Handler: mux,

		ReadHeaderTimeout: readHeaderTimeout,

		// BaseContext roots every request context in rootCtx: Shutdown
		// revokes rootCtx at the drain deadline, cancelling handlers that
		// outlived the drain — including hijacked /live connections, whose
		// request context would otherwise only die with the socket.
		BaseContext: func(net.Listener) context.Context { return s.rootCtx },
	}
	s.srvMu.Lock()
	if s.stopped {
		s.srvMu.Unlock()
		_ = ln.Close()
		return nil
	}
	s.srv = srv
	s.srvMu.Unlock()

	// S3 sweep: the listen succeeded, so any file in this port's staging
	// dir is a leftover of a killed instance of the same port.
	if _, err := s.ensureUploadDir(); err != nil {
		log.Printf("[plugin-serve] upload staging dir refused, not sweeping: %v", err)
	} else {
		s.sweepUploads()
	}

	// Probed now, so the first /health does not wait for it.
	probed := make(chan struct{})
	go func() {
		defer close(probed)
		s.dependencies(s.rootCtx)
	}()
	defer func() { <-probed }()

	log.Printf("[plugin-serve] gleann-plugin-sound HTTP plugin on %s", addr)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Shutdown stops accepting requests, lets in-flight ones finish (until ctx
// expires — then it cancels their contexts, closes the connections and
// removes their upload files), and releases the refiner helper and the
// engine before returning so a subsequent hard exit leaks no sidecar.
func (s *Server) Shutdown(ctx context.Context) error {
	s.srvMu.Lock()
	s.stopped = true
	srv := s.srv
	s.srvMu.Unlock()
	// At the drain deadline (the ctx's deadline) revoke the root context of
	// every in-flight request: handlers parked in a hung engine and the
	// ffmpeg children they started die here, not when the host SIGKILLs us.
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-ctx.Done():
			s.rootCancel()
		case <-stopWatch:
		}
	}()
	s.liveCancel()
	var errs []error
	if srv != nil {
		if err := srv.Shutdown(ctx); err != nil {
			_ = srv.Close()
			errs = append(errs, fmt.Errorf("drain: %w", err))
		}
	}
	s.waitLive(ctx)
	s.rootCancel()
	s.uploads.drop() // uploads of handlers that could not unwind in time
	defer s.removeFallback()
	errs = append(errs, s.release())
	return errors.Join(errs...)
}

// waitLive waits until every /live session has ended (all places are free) or
// ctx expires. liveCtx keeps new ones out.
func (s *Server) waitLive(ctx context.Context) {
	for range cap(s.liveSlot) {
		select {
		case s.liveSlot <- struct{}{}:
			defer func() { <-s.liveSlot }()
		case <-ctx.Done():
			log.Println("[plugin-serve] a /live session did not end in time")
			return
		}
	}
}

// closeGrace bounds how long Shutdown/Close wait for refiner and engine
// Close calls to unwind. A well-behaved engine returns the moment the root
// context is revoked (its ffmpeg children were started with
// exec.CommandContext and die with it). A wedged engine would otherwise
// deadlock the shutdown against the s.mu its parked handler still holds —
// and abandoning the wait leaks nothing that outlives the process: the
// native sidecar loops on stdin and exits when this process closes the
// pipe by exiting. A variable so tests can shorten it.
var closeGrace = 800 * time.Millisecond

// BoundedClose runs fn and waits at most closeGrace for it. A Close wedged on
// an unfinished transcription is abandoned (nil is returned and logged): it
// leaks nothing that outlives the process. Used by release and by callers that
// close a refiner themselves (plugin-serve's deferred Close).
func BoundedClose(name string, fn func() error) error {
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(closeGrace):
		log.Printf("[plugin-serve] %s Close still blocked by an unfinished transcription; abandoning the wait", name)
		return nil
	}
}

// release closes the refiner helper and the engine, waiting at most
// closeGrace for an unfinished transcription to unwind. Once a release was
// abandoned, later calls return at once instead of waiting again.
func (s *Server) release() error {
	s.relMu.Lock()
	if s.relAbandoned {
		s.relMu.Unlock()
		return nil
	}
	if s.relDone == nil {
		s.relDone = make(chan error, 1)
		done := s.relDone
		go func() { done <- errors.Join(s.closeRefiner(), s.closeEngine()) }()
	}
	done := s.relDone
	s.relMu.Unlock()
	select {
	case err := <-done:
		done <- err // let other waiters see the result too
		return err
	case <-time.After(closeGrace):
		s.relMu.Lock()
		s.relAbandoned = true
		s.relMu.Unlock()
		log.Println("[plugin-serve] refiner/engine Close still blocked by an unfinished transcription; abandoning the wait (the sidecar exits with this process)")
		return nil
	}
}

// Close stops the listener immediately and releases the refiner helper and
// the engine. Idempotent.
func (s *Server) Close() error {
	s.srvMu.Lock()
	s.stopped = true
	srv := s.srv
	s.srvMu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
	s.rootCancel()
	s.uploads.drop()
	defer s.removeFallback()
	return s.release()
}

func (s *Server) closeEngine() error {
	s.closeEng.Do(func() {
		s.inferSlot <- struct{}{} // a transcription in progress ends first
		defer func() { <-s.inferSlot }()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.engine != nil {
			s.engErr = s.engine.Close()
		}
		s.engine, s.engClosed = nil, true
		s.modelLoaded.Store(false)
	})
	return s.engErr
}

// closeRefiner releases the /live refinement sidecar (S3). plugin_serve.go's
// defer r.Close() is a backstop; this is what runs on the Shutdown path so a
// hard exit cannot leave a native helper behind.
func (s *Server) closeRefiner() error {
	s.closeRef.Do(func() {
		if s.refiner != nil {
			s.refErr = s.refiner.Close()
		}
	})
	return s.refErr
}

// loadFailure is the last engine load, when it failed.
type loadFailure struct {
	err   error
	at    time.Time
	retry time.Time // the factory is not called again before
}

// clock is time.Now, or the test's clock.
func (s *Server) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// engineRetryAfter is how long a failed engine load is reported again without
// calling the factory.
const engineRetryAfter = 30 * time.Second

var errShuttingDown = errors.New("the server is shutting down")

// acquire takes a place in slots, waiting for one until ctx ends (the client
// left or the server stops); it then answers 503 and returns false.
func acquire(ctx context.Context, w http.ResponseWriter, slots chan struct{}) bool {
	// An ended context never wins a free slot.
	if ctx.Err() == nil {
		select {
		case slots <- struct{}{}:
			return true
		case <-ctx.Done():
		}
	}
	w.Header().Set("Retry-After", fmt.Sprint(core.RetryAfter))
	writeError(w, http.StatusServiceUnavailable, "the request ended while it waited for its turn")
	return false
}

// getEngine returns the transcription engine, initialising it on first call.
func (s *Server) getEngine() (core.Transcriber, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.engClosed {
		return nil, errShuttingDown
	}
	if s.engine != nil {
		return s.engine, nil
	}
	if f := s.loadFail.Load(); f != nil && s.clock().Before(f.retry) {
		return nil, f.err
	}
	log.Println("[plugin-serve] loading transcription model (first request)...")
	engine, err := s.factory()
	if err != nil {
		f := &loadFailure{err: err, at: s.clock()}
		f.retry = f.at.Add(engineRetryAfter)
		var busy *remote.BusyError
		if errors.As(err, &busy) { // try again when that server said, if that is sooner
			f.retry = f.at.Add(min(engineRetryAfter, time.Duration(busy.RetryAfter)*time.Second))
		}
		s.loadFail.Store(f)
		return nil, err
	}
	s.loadFail.Store(nil)
	if s.language != "" {
		engine.SetLanguage(s.language)
	}
	s.engine = engine
	s.modelLoaded.Store(true)
	log.Println("[plugin-serve] model loaded successfully")
	return s.engine, nil
}

// modelState is the "model" object of /health and whether /convert can work: a
// failed engine load makes the plugin not ready until a load succeeds. A caller
// that holds its files back while the plugin is not ready would never cause
// that load, so once the retry is due /health starts it.
func (s *Server) modelState(r *http.Request) (map[string]any, bool) {
	model := map[string]any{"loaded": s.modelLoaded.Load()}
	f := s.loadFail.Load()
	if f != nil {
		model["failed_at"] = f.at.UTC().Format(time.RFC3339)
		// /health needs no token, and the text can name paths and servers.
		if s.authorizedConfig(r) {
			model["error"] = f.err.Error()
		}
		if !s.clock().Before(f.retry) && s.reloading.CompareAndSwap(false, true) {
			go func() {
				defer s.reloading.Store(false)
				if _, err := s.getEngine(); err != nil {
					log.Printf("[plugin-serve] the model still does not load: %v", err)
				}
			}()
		}
	}
	if s.refiner != nil { // /convert uses the refiner, not the engine
		return model, s.refinerState() != "down"
	}
	return model, f == nil
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	model, ready := s.modelState(r)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "ok",
		// false while the last engine load failed or the refiner is "down":
		// /convert would refuse every file. A model that was not needed yet
		// (it loads with the first request) is ready.
		"ready":          ready,
		"plugin":         PluginName,
		"version":        PluginVersion,
		"schema_version": SchemaVersion,
		"capabilities":   Capabilities,
		// S4: seconds a single /convert may take. gleann's PluginManager
		// keeps its 120 s ProcessStructured timeout unless the plugin
		// advertises a longer one, while this server allows 30 minutes.
		"timeout": int(requestTimeout / time.Second),
		// Honest dependencies: ffmpeg/ffprobe presence and version (probed
		// at most once per depProbeTTL so /health stays fast).
		"deps": s.dependencies(r.Context()),
		// "off" (none configured), "up" (helper alive), "restarting" (died,
		// the supervisor is bringing it back), "down" (given up) or "idle"
		// (stopped after --refine-idle-exit without use; the next request
		// starts it again) or "idle-failed" (that start failed; requests are
		// refused with 503 + Retry-After until a back-off has run out).
		// "status" above stays "ok" in all of them: the plugin itself is
		// healthy, and the refiner state says what refinement can do.
		"refiner": s.refinerState(),
		// loaded; after a failed load also failed_at and, for callers that may
		// see the settings, error.
		"model": model,
	})
}

// refinerState reports the refinement sidecar for /health without touching
// the helper's mutex, so a busy Refine call cannot stall /health.
func (s *Server) refinerState() string {
	if s.refiner == nil {
		return "off"
	}
	if h, ok := s.refiner.(core.RefinerHealth); ok {
		return h.Status()
	}
	if a, ok := s.refiner.(interface{ Alive() bool }); ok && !a.Alive() {
		return "down"
	}
	return "up"
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"name":           PluginName,
		"version":        PluginVersion,
		"schema_version": SchemaVersion,
		"capabilities":   Capabilities,
		"extensions":     SupportedExts,
		// Generic settings form for clients such as the gleann web UI.
		"settings": map[string]any{"path": "/settings", "schema_version": settings.SchemaVersion},
	})
}

// transcript is a transcribed upload.
type transcript struct {
	filename string         // the client's name for the file
	language string         // the language used; "" when the model did not say
	segments []core.Segment // corrected; none when nobody speaks
	// showScore: the request (or the server's default) wants match scores.
	showScore                 bool
	total, decode, transcribe time.Duration
}

// text is what was said, in one line.
func (t *transcript) text() string {
	texts := make([]string, len(t.segments))
	for i, sg := range t.segments {
		texts[i] = sg.Text
	}
	return strings.Join(texts, " ")
}

// transcribeUpload receives a media file and transcribes it. When that fails it
// has answered the request and returns nil. inspect, when set, sees the received
// upload before any work is spent on it; its error is a 400.
func (s *Server) transcribeUpload(w http.ResponseWriter, r *http.Request, inspect func(context.Context, *stagedUpload) error) *transcript {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "only POST is supported")
		return nil
	}
	if !s.authorized(r) {
		writeError(w, http.StatusUnauthorized, "invalid or missing token")
		return nil
	}

	// S4 honest fail-fast: if the (cached) dependency probe says ffmpeg is
	// absent, answer 503 with an install hint instead of accepting an
	// upload that every later step would fail on.
	// A replaced decoder (SetDecoder) needs no ffmpeg, so it skips the gate.
	if s.decode == nil && !s.dependencies(r.Context())["ffmpeg"].OK {
		writeDependencyMissing(w)
		return nil
	}

	up, status, err := s.receiveUpload(w, r)
	if err != nil {
		writeError(w, status, err.Error())
		return nil
	}
	defer up.remove()
	tmpPath := up.path

	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()
	// Backstop for the declared-duration check: decoders stop at the cap.
	ctx = core.WithMaxDecode(ctx, s.maxDuration)

	// A replaced decoder (SetDecoder, tests) stands in for ffmpeg here too.
	var verr error
	if s.decode == nil {
		verr = validateUpload(ctx, tmpPath)
	}
	if err := verr; err != nil {
		if st := decodeStatus(err); st == http.StatusServiceUnavailable {
			writeDependencyMissing(w)
		} else {
			writeError(w, st, err.Error())
		}
		return nil
	}
	if status, msg := s.checkDuration(ctx, tmpPath); status != 0 {
		writeError(w, status, msg)
		return nil
	}

	// Optional per-request language: a form field "language" (a code such as
	// "tr", a candidate list such as "tr,en", or "auto") overrides the
	// server's language for this request. An engine that gets the file in
	// pieces honours it (any model that hears an utterance at once, and a
	// server); a streaming model and the refiner path fix the language when
	// they start and ignore the field. The answer names the language
	// actually used.
	reqLang, langErr := requestLanguage(up.value("language"))
	if langErr != nil {
		writeError(w, http.StatusBadRequest, langErr.Error())
		return nil
	}
	showScore, scoreErr := requestSpeakerScore(up.value("speaker_score"), s.speakerScore)
	if scoreErr != nil {
		writeError(w, http.StatusBadRequest, scoreErr.Error())
		return nil
	}
	method, methodErr := requestSpeakerMethod(up.value("speaker_method"), s.speakerMethod)
	if methodErr != nil {
		writeError(w, http.StatusBadRequest, methodErr.Error())
		return nil
	}
	if inspect != nil {
		if err := inspect(ctx, up); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return nil
		}
	}
	usedLang := s.language

	// The transcription's own time limit starts when its turn comes, so a long
	// file ahead in the queue does not use it up.
	work := func() (context.Context, context.CancelFunc) {
		wctx, wcancel := context.WithTimeout(r.Context(), requestTimeout)
		return core.WithMaxDecode(wctx, s.maxDuration), wcancel
	}

	var convertStart time.Time
	var decodeTime, transcribeTime time.Duration
	var segments []core.Segment
	// pipelined: the offline pipeline already applied the corrections (once only).
	pipelined := s.refiner != nil
	if s.refiner != nil {
		// A refiner that has given up restarting would refuse every piece:
		// say so before spending CPU on the decode.
		if s.refinerDownNow(w) {
			return nil
		}
		if !acquire(r.Context(), w, s.refineSlots) {
			return nil
		}
		defer func() { <-s.refineSlots }()
		ctx, cancel := work()
		defer cancel()
		convertStart = time.Now()
		// Offline path: Silero finds the speech, speaker turns are split and
		// the accurate model transcribes each piece (no streaming model needed).
		tDec := time.Now()
		pcm, err := s.decodeUpload(ctx, tmpPath)
		decodeTime = time.Since(tDec)
		if err != nil {
			if errors.Is(err, core.ErrTooLong) {
				s.writeTooLong(w)
				return nil
			}
			if decodeStatus(err) == http.StatusServiceUnavailable {
				writeDependencyMissing(w)
				return nil
			}
			writeError(w, decodeStatus(err), fmt.Sprintf("decode: %v", err))
			return nil
		}
		vad, closeVAD := audio.OpenVAD()
		tTr := time.Now()
		segments, err = pipeline.TranscribeFile(ctx, pcm, vad, s.refiner,
			s.fileConfig(method))
		transcribeTime = time.Since(tTr)
		closeVAD()
		if err != nil {
			// The supervision refusing work is the plugin's state, not the
			// upload's fault: 503 + Retry-After, never a 500.
			if s.refinerRefused(w, err) {
				return nil
			}
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("transcription failed: %v", err))
			return nil
		}
	} else {
		// Get engine (lazy load on first request).
		engine, err := s.getEngine()
		if remoteBusy(w, err) {
			return nil
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("load model: %v", err))
			return nil
		}
		// One file at a time: an engine is not safe for concurrent use.
		if !acquire(r.Context(), w, s.inferSlot) {
			return nil
		}
		func() {
			defer func() { <-s.inferSlot }()
			ctx, cancel := work()
			defer cancel()
			_, pipelined = engine.(pipeline.PCMFileTranscriber)
			convertStart = time.Now()
			ctx, report := core.WithFileReport(ctx)
			segments, usedLang, err = s.transcribe(ctx, engine, tmpPath, reqLang, method)
			decodeTime = report.Decode()
			transcribeTime = time.Since(convertStart) - decodeTime
			if err == nil && ctx.Err() != nil {
				// Some engines answer a stopped run with what they had: half
				// a transcript is not a success.
				err = ctx.Err()
			}
		}()
		if err != nil {
			if errors.Is(err, core.ErrTooLong) {
				s.writeTooLong(w)
				return nil
			}
			// A video without sound, a damaged stream: a 500 would have gleann
			// send the file again with every sync.
			if errors.Is(err, core.ErrUndecodable) {
				writeError(w, http.StatusUnprocessableEntity, err.Error())
				return nil
			}
			// A supervised engine whose helper died: temporary, not a 500.
			if s.refinerRefused(w, err) || remoteBusy(w, err) {
				return nil
			}
			// A language the remote model does not know is the caller's input.
			var ule *remote.UnsupportedLanguageError
			if errors.As(err, &ule) {
				if ule.Heard {
					// Not the caller's input either, and gone once the language
					// pack is there: gleann then sends the file again.
					writeError(w, http.StatusInternalServerError, fmt.Sprintf("transcription failed: %v", ule))
				} else if reqLang.set {
					writeError(w, http.StatusBadRequest, ule.Error())
				} else {
					// The plugin's own language setting, not the caller's input.
					writeError(w, http.StatusInternalServerError, fmt.Sprintf("the configured language is not supported by the server (change --language or sound.json): %v", ule))
				}
				return nil
			}
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("transcription failed: %v", err))
			return nil
		}
	}

	said := make([]core.Segment, 0, len(segments))
	for _, sg := range segments {
		sg.Text = strings.TrimSpace(sg.Text)
		if !pipelined {
			sg.Text = strings.TrimSpace(s.corrector.Apply(sg.Text))
		}
		if sg.Text != "" {
			said = append(said, sg)
		}
	}
	if strings.EqualFold(usedLang, "auto") {
		usedLang = "" // left to the model, which did not say what it heard
	}
	return &transcript{
		filename:   up.filename,
		language:   usedLang,
		segments:   said,
		showScore:  showScore,
		total:      time.Since(convertStart),
		decode:     decodeTime,
		transcribe: transcribeTime,
	}
}

func (s *Server) handleConvert(w http.ResponseWriter, r *http.Request) {
	t := s.transcribeUpload(w, r, nil)
	if t == nil {
		return
	}
	if len(t.segments) == 0 {
		writeError(w, http.StatusUnprocessableEntity, "no speech detected")
		return
	}

	type jsonSeg struct {
		Start float64 `json:"start"`
		End   float64 `json:"end"`
		Text  string  `json:"text"`
		// Speaker is set when voices are enrolled ("?" = unknown).
		Speaker string `json:"speaker,omitempty"`
		// SpeakerScore is the cosine similarity behind Speaker (two decimals;
		// to the closest enrolled voice for "?", named by SpeakerBest). Not a
		// probability. Omitted without enrolled voices.
		SpeakerScore *float64 `json:"speaker_score,omitempty"`
		SpeakerBest  string   `json:"speaker_best,omitempty"`
		// SpeakerFit is how clearly the segment belongs to its speaker's
		// cluster (file diarization only; omitted otherwise).
		SpeakerFit *float64 `json:"speaker_fit,omitempty"`
		// SpeakerLabel is the name as shown in the markdown, only present
		// when scores are shown (speaker_score).
		SpeakerLabel string `json:"speaker_label,omitempty"`
	}
	segs := make([]jsonSeg, len(t.segments))
	for i, sg := range t.segments {
		segs[i] = jsonSeg{Start: sg.Start.Seconds(), End: sg.End.Seconds(), Text: sg.Text,
			Speaker: sg.Speaker, SpeakerScore: sg.SpeakerScore, SpeakerBest: sg.SpeakerBest, SpeakerFit: sg.SpeakerFit}
		if t.showScore {
			segs[i].SpeakerLabel = sg.SpeakerText(true)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"schema_version": SchemaVersion,
		"markdown":       formatMarkdown(t.filename, t.segments, t.showScore),
		"text":           t.text(),
		"language":       t.language,
		"segments":       segs,
		"elapsed_ms": map[string]int64{
			"total":      t.total.Milliseconds(),
			"decode":     t.decode.Milliseconds(),
			"transcribe": t.transcribe.Milliseconds(),
		},
	})
}

// convertProgress logs the progress of a long /convert about once a minute.
func convertProgress() func(done, total time.Duration) {
	var last time.Time
	return func(done, total time.Duration) {
		if now := time.Now(); done >= total || now.Sub(last) >= time.Minute {
			last = now
			log.Printf("[plugin-serve] transcribed %s of %s", done.Round(time.Second), total.Round(time.Second))
		}
	}
}

// decodeFile decodes an upload to 16 kHz mono PCM. A variable so tests need
// no ffmpeg.
var decodeFile = core.DecodeFile

// transcribe transcribes path and returns the segments and the language used.
// The caller holds inferSlot. An engine that gets a file in pieces (any model
// that hears an utterance at once, and a server) takes the language per
// request. A streaming model fixes its language when its helper starts: it
// transcribes in the server's language whatever the request said, and the
// answer reports s.language.
func (s *Server) transcribe(ctx context.Context, engine core.Transcriber, path string, rl reqLanguage, method string) ([]core.Segment, string, error) {
	ft, ok := engine.(pipeline.PCMFileTranscriber)
	if !ok {
		segs, err := engine.TranscribeFile(ctx, path)
		return segs, s.language, err
	}
	// The speaker labels, the split at speaker changes and the corrections
	// happen here, exactly as on the refiner path.
	pcm, err := s.decodeUpload(ctx, path)
	if err != nil {
		return nil, "", fmt.Errorf("decode: %w", err)
	}
	fc := s.fileConfig(method)
	fc.Progress = convertProgress()
	if lt, ok := ft.(pipeline.LangFileTranscriber); ok {
		// The request's language (or, without one, the server's) goes along
		// per call; a list is decided once for the file.
		spec := s.language
		if rl.set {
			spec = rl.spec()
		}
		segs, used, err := lt.TranscribePCMLang(ctx, pcm, fc, spec)
		return segs, used, err // "" when it was left to the engine and it named none
	}
	segs, err := ft.TranscribePCMWith(ctx, pcm, fc)
	return segs, s.language, err
}

// reqLanguage is a validated per-request language. set is false when the
// request named none. codes holds the candidate list when the request named
// several languages ("tr,en"); code is the single language (empty = detect).
type reqLanguage struct {
	code  string
	codes []string
	set   bool
}

// spec is the request's language as one setting string: "auto", a code, or
// the comma list of candidates.
func (rl reqLanguage) spec() string {
	switch {
	case rl.code != "":
		return rl.code
	case len(rl.codes) > 0:
		return strings.Join(rl.codes, ",")
	}
	return "auto"
}

// requestLanguage validates the "language" form field of /convert: empty is
// not set, "auto" means detection (empty code), a code such as "tr", "en",
// "pt-br" or "yue" is that language, and a comma list such as "tr,en" is a set
// of candidates the engine picks from by detection. Duplicates are dropped,
// the order is kept; "auto" anywhere in a list means plain detection.
func requestLanguage(v string) (reqLanguage, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" {
		return reqLanguage{}, nil
	}
	var codes []string
	seen := map[string]bool{}
	for _, c := range strings.Split(v, ",") {
		c = strings.TrimSpace(c)
		if c == "auto" {
			return reqLanguage{set: true}, nil
		}
		if c == "" || len(c) > 12 {
			return reqLanguage{}, fmt.Errorf("invalid language %q", v)
		}
		for _, r := range c {
			if (r < 'a' || r > 'z') && r != '-' {
				return reqLanguage{}, fmt.Errorf("invalid language %q (use a code such as tr or en, a list such as tr,en, or auto)", v)
			}
		}
		if !seen[c] {
			seen[c] = true
			codes = append(codes, c)
		}
	}
	if len(codes) == 1 {
		return reqLanguage{code: codes[0], set: true}, nil
	}
	return reqLanguage{codes: codes, set: true}, nil
}

// formatMarkdown converts transcription segments into a readable markdown
// document; showScore adds each speaker's match score to the name.
func formatMarkdown(filename string, segments []core.Segment, showScore bool) string {
	if len(segments) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("# Transcription: %s\n\n", filename))

	var fullText []string
	for _, seg := range segments {
		start := formatTimestamp(seg.Start)
		end := formatTimestamp(seg.End)
		text := strings.TrimSpace(seg.Text)
		if text == "" {
			continue
		}
		who := ""
		if seg.Speaker != "" {
			who = seg.SpeakerText(showScore) + ": "
		}
		b.WriteString(fmt.Sprintf("[%s - %s] %s%s\n\n", start, end, who, text))
		fullText = append(fullText, text)
	}

	// Append a full-text block for better semantic chunking.
	if len(fullText) > 0 {
		b.WriteString("---\n\n")
		b.WriteString(strings.Join(fullText, " "))
		b.WriteString("\n")
	}

	return b.String()
}

// formatTimestamp converts a duration to MM:SS format.
func formatTimestamp(d time.Duration) string {
	total := int(d.Seconds())
	m := total / 60
	s := total % 60
	return fmt.Sprintf("%02d:%02d", m, s)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
