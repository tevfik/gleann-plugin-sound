// Package remote is the "openai" transcription backend: it sends audio to any
// server that implements OpenAI's POST {url}/v1/audio/transcriptions (vLLM,
// Speaches, OpenVINO model server, OpenAI itself).
//
// Only the basic form fields are used (file, model, language, response_format)
// so every compatible server accepts them. Voice activity detection, chunking,
// duration caps and /live endpointing stay in the plugin: the server receives
// the same utterance-sized pieces a local engine would transcribe.
package remote

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/tevfik/gleann-plugin-sound/internal/audio"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/pipeline"
)

// BackendName is the --backend value and sound.json "backend" for this engine.
const BackendName = "openai"

// Environment variables that configure the engine (they override sound.json;
// the --remote-url and --remote-model flags override both).
const (
	EnvURL    = "GLEANN_SOUND_REMOTE_URL"
	EnvModel  = "GLEANN_SOUND_REMOTE_MODEL"
	EnvAPIKey = "GLEANN_SOUND_REMOTE_API_KEY"
	// EnvBusyWait is how long, in total, a piece is sent again to a busy server
	// (503, 429), as a Go duration such as "2m"; "0": never. Unset, the pieces
	// of a file wait DefaultBusyWait and live utterances do not wait. A
	// single-slot ASR server shared by several plugin instances, or a proxy
	// while the model reloads, may answer 503 temporarily.
	EnvBusyWait = "GLEANN_SOUND_REMOTE_BUSY_WAIT"
)

const (
	// DefaultTimeout bounds one request (a piece is at most about 25 s of audio).
	DefaultTimeout = 2 * time.Minute
	// DefaultBusyWait is how long a piece of a file waits for a busy server
	// when EnvBusyWait does not say. Without a wait one short 503 would throw
	// away the hours of audio already transcribed.
	DefaultBusyWait = 2 * time.Minute
	// busyRetry is the pause between two attempts when the server sends no
	// Retry-After; maxRetryAfter caps the pause a Retry-After asks for.
	busyRetry     = 500 * time.Millisecond
	maxRetryAfter = 10 * time.Second
	// MaxResponseBytes bounds a successful answer; a transcript is far smaller.
	MaxResponseBytes = 1 << 20
	// errExcerptBytes bounds the part of an error body shown in an error.
	errExcerptBytes = 300

	sampleRate = 16000
	// directPiece is the longest PCM TranscribeStream sends in one request;
	// longer audio is split at pauses first, like a file.
	directPiece = 60 * time.Second
	// maxLiveBuffer bounds the audio a live stream buffers for one utterance.
	maxLiveBuffer = 5 * time.Minute
)

// Options configures an Engine.
type Options struct {
	URL      string // server base URL, e.g. http://localhost:8000
	Model    string // model name the server knows
	APIKey   string // optional bearer token; never logged
	Language string // a code, a name or a candidate list "tr,en"; empty or "auto" omits the field

	Timeout     time.Duration // per request; default DefaultTimeout
	BusyWait    time.Duration // total wait for a busy server (503, 429); 0: DefaultBusyWait for files, none for live; < 0: none
	MaxResponse int64         // default MaxResponseBytes
	HTTPClient  *http.Client  // default: a private client with no overall timeout
}

// Resolve merges the sources in order of precedence: flags, environment,
// sound.json. cfg may be nil.
//
// The key in sound.json belongs to the server named there: when a flag or the
// environment names another server, the stored key is not sent to it (Save
// follows the same rule). A key without a stored URL goes with any server.
func Resolve(cfg *config.Config, flagURL, flagModel string) Options {
	var o Options
	if cfg != nil {
		o.URL, o.Model, o.APIKey = cfg.RemoteURL, cfg.RemoteModel, cfg.RemoteAPIKey
	}
	if v := os.Getenv(EnvURL); v != "" {
		o.URL = v
	}
	if v := os.Getenv(EnvModel); v != "" {
		o.Model = v
	}
	if v := os.Getenv(EnvAPIKey); v != "" {
		o.APIKey = v
	}
	if v := strings.TrimSpace(os.Getenv(EnvBusyWait)); v != "" {
		if d, err := time.ParseDuration(v); err != nil {
			log.Printf("[remote] ignoring %s=%q: %v", EnvBusyWait, v, err)
		} else if d > 0 {
			o.BusyWait = d
		} else {
			o.BusyWait = -1 // switched off, unlike unset
		}
	}
	if flagURL != "" {
		o.URL = flagURL
	}
	if flagModel != "" {
		o.Model = flagModel
	}
	if cfg != nil && cfg.RemoteAPIKey != "" && cfg.RemoteURL != "" && os.Getenv(EnvAPIKey) == "" &&
		config.NormalizeRemoteURL(o.URL) != config.NormalizeRemoteURL(cfg.RemoteURL) {
		log.Printf("[remote] the API key in sound.json belongs to %s and is not sent to %s; set %s for that server",
			Redact(cfg.RemoteURL), Redact(o.URL), EnvAPIKey)
		o.APIKey = ""
	}
	return o
}

func init() {
	core.RegisterBackend(BackendName, func(string) (core.Transcriber, error) {
		return New(Resolve(config.Load(), "", ""))
	})
}

// Endpoint returns the transcription URL for a base URL, or an error when the
// base is not a plain http(s) URL. A trailing "/" or "/v1" on the base is
// accepted. URLs that carry credentials are refused: the key has its own setting
// and a password in the URL would end up in logs.
func Endpoint(base string) (string, error) {
	base = strings.TrimSpace(base)
	if base == "" {
		return "", errors.New("server URL is not set (remote_url, --remote-url or " + EnvURL + ")")
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("server URL %q must look like http://host:port", Redact(base))
	}
	if u.User != nil {
		return "", errors.New("server URL must not contain credentials; use the API key setting")
	}
	u.RawQuery, u.Fragment = "", ""
	p := strings.TrimRight(u.Path, "/")
	p = strings.TrimSuffix(p, "/audio/transcriptions") // a pasted full endpoint
	p = strings.TrimSuffix(p, "/v1")
	u.Path = p + "/v1/audio/transcriptions"
	return u.String(), nil
}

// Redact removes credentials from a URL for logging.
func Redact(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Redacted()
	}
	return "(unparsable URL)"
}

// Engine implements core.Transcriber (and core.LanguageLiveTranscriber) on top
// of a remote server. It holds no per-request state, so concurrent calls are safe
// apart from SetLanguage, which callers do before use.
type Engine struct {
	endpoint string
	model    string
	apiKey   string
	timeout  time.Duration
	busyWait time.Duration // see Options.BusyWait
	maxResp  int64
	client   *http.Client
	lang     string

	// piece, when set, takes the place of the server (see NewPieces); closer
	// then ends whatever piece talks to.
	piece  PieceFunc
	closer func() error
	check  func(ctx context.Context, pcm []int16) error // see SetRecordingCheck
	live   func(lang string) (core.LiveStream, error)   // see SetLive
}

// PieceFunc transcribes one piece of 16 kHz mono audio in lang ("": the model
// decides) and names the language it heard, when it knows.
type PieceFunc func(ctx context.Context, pcm []int16, lang string) (text, language string, err error)

// NewPieces returns an Engine that does everything the openai backend does on
// this machine - the VAD cuts recordings and live audio into pieces, a list of
// candidate languages is decided once, speakers are named - and hands every
// piece to piece where the openai backend asks a server. It is how a model
// that cannot stream runs behind the local helper. Close calls closer.
func NewPieces(piece PieceFunc, closer func() error) *Engine {
	return &Engine{piece: piece, closer: closer}
}

// SetRecordingCheck makes check look at the first 30 s of every file that comes
// without a language, before it is transcribed; its error ends the file. One
// decision for the whole file: a single odd piece must not end it.
func (e *Engine) SetRecordingCheck(check func(ctx context.Context, pcm []int16) error) {
	e.check = check
}

// SetLive makes open start the live sessions of one known language, for a model
// that also writes while the speaker talks. A session that has to find out its
// language first still works utterance by utterance.
func (e *Engine) SetLive(open func(lang string) (core.LiveStream, error)) { e.live = open }

var (
	_ core.Transcriber             = (*Engine)(nil)
	_ core.Refiner                 = (*Engine)(nil)
	_ pipeline.PCMFileTranscriber  = (*Engine)(nil)
	_ pipeline.LangFileTranscriber = (*Engine)(nil)
	_ core.LanguageLiveTranscriber = (*Engine)(nil)
)

// New validates the options. It contacts the server only when no model name
// is set: it then asks GET /v1/models once and uses the answer when the server
// offers exactly one model (see discoverModel).
func New(o Options) (*Engine, error) {
	return NewContext(context.Background(), o)
}

// NewContext is New with a context that bounds the model discovery request.
func NewContext(ctx context.Context, o Options) (*Engine, error) {
	ep, err := Endpoint(o.URL)
	if err != nil {
		return nil, fmt.Errorf("openai backend: %w", err)
	}
	e := &Engine{
		endpoint: ep, model: strings.TrimSpace(o.Model), apiKey: strings.TrimSpace(o.APIKey),
		timeout: o.Timeout, busyWait: o.BusyWait, maxResp: o.MaxResponse, client: o.HTTPClient,
	}

	e.SetLanguage(o.Language)
	if e.timeout <= 0 {
		e.timeout = DefaultTimeout
	}
	if e.maxResp <= 0 {
		e.maxResp = MaxResponseBytes
	}
	// Redirects are never followed: the key and the audio go to the configured
	// URL and nowhere else (Go would re-send both to a same-host redirect).
	if o.HTTPClient == nil {
		e.client = &http.Client{}
	} else {
		c := *o.HTTPClient
		e.client = &c
	}
	e.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if e.model == "" {
		id, err := e.discoverModel(ctx, o.URL)
		if err != nil {
			e.client.CloseIdleConnections()
			return nil, err
		}
		log.Printf("[remote] model not set; using %q from /v1/models", id)
		e.model = id
	}
	return e, nil
}

const (
	// discoverTimeout bounds the GET /v1/models request.
	discoverTimeout = 10 * time.Second
	// maxModelsBytes bounds the /v1/models answer.
	maxModelsBytes = 1 << 20
	// maxListedModels bounds how many ids an error lists.
	maxListedModels = 10
)

// modelsEndpoint returns the /v1/models URL that belongs to the transcription
// endpoint (same base handling: a trailing "/v1" on the base is not doubled).
func modelsEndpoint(transcriptions string) string {
	return strings.TrimSuffix(transcriptions, "/audio/transcriptions") + "/models"
}

// discoverModel asks the server which model it serves. It returns the id when
// there is exactly one; otherwise an error that says how to set the name.
func (e *Engine) discoverModel(ctx context.Context, rawURL string) (string, error) {
	hint := "model name is not set (remote_model, --remote-model or " + EnvModel + ")"
	fail := func(format string, a ...any) (string, error) {
		return "", fmt.Errorf("openai backend: %s; %s", hint, fmt.Sprintf(format, a...))
	}
	ctx, cancel := context.WithTimeout(ctx, discoverTimeout)
	defer cancel()
	url := modelsEndpoint(e.endpoint)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fail("could not ask the server for its models: %v", err)
	}
	req.Header.Set("Accept", "application/json")
	if e.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.apiKey)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return fail("could not ask %s for its models: %v", Redact(rawURL), redactErr(err, e.apiKey))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsBytes))
	if err != nil {
		return fail("reading the model list failed: %v", err)
	}
	if isBusy(resp.StatusCode) {
		_, err := fail("GET /v1/models answered %s", resp.Status)
		return "", &BusyError{RetryAfter: retryAfterSeconds(resp.Header), err: err}
	}
	if resp.StatusCode != http.StatusOK {
		return fail("GET /v1/models answered %s", resp.Status)
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return fail("GET /v1/models did not return a model list: %v", err)
	}
	var ids []string
	for _, m := range list.Data {
		if id := strings.TrimSpace(m.ID); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 1 {
		return ids[0], nil
	}
	if len(ids) == 0 {
		return fail("the server lists no models")
	}
	shown := ids
	more := ""
	if len(shown) > maxListedModels {
		shown, more = shown[:maxListedModels], fmt.Sprintf(" and %d more", len(ids)-maxListedModels)
	}
	return fail("the server offers %d models: %s%s", len(ids), strings.Join(shown, ", "), more)
}

// redactErr keeps the API key out of an error text.
func redactErr(err error, key string) string {
	msg := err.Error()
	if key != "" {
		msg = strings.ReplaceAll(msg, key, "***")
	}
	return msg
}

// Model returns the model name in use (the configured one, or the one found at /v1/models).
func (e *Engine) Model() string { return e.model }

// SetLanguage sets the engine's language: a code ("tr", a name such as
// "turkish" or a region form such as "pt-br" is read as "tr" / "pt"), a
// comma list of candidates ("tr,en") or ""/"auto" to leave it to the server.
// With candidates, transcribing a file or a live session detects the language
// once (see langSession).
func (e *Engine) SetLanguage(lang string) {
	e.lang = strings.Join(parseLanguages(lang), ",")
}

// Close is a no-op; the engine owns no process or model.
func (e *Engine) Close() error {
	if e.piece != nil {
		if e.closer != nil {
			return e.closer()
		}
		return nil
	}
	e.client.CloseIdleConnections()
	return nil
}

// Refine transcribes one piece of audio (core.Refiner).
//
// Refine keeps no state between calls, so with a candidate list it uses the
// first candidate; the file and live paths (TranscribePCMLang, NewLiveStreamLang)
// are the ones that detect.
func (e *Engine) Refine(ctx context.Context, pcm []int16) (string, error) {
	return e.transcribe(ctx, pcm)
}

// TranscribeStream returns the text of pcm (16 kHz mono).
func (e *Engine) TranscribeStream(ctx context.Context, pcm []int16) (string, error) {
	segs, err := e.TranscribeStreamSegments(ctx, pcm)
	if err != nil {
		return "", err
	}
	parts := make([]string, 0, len(segs))
	for _, s := range segs {
		parts = append(parts, s.Text)
	}
	return strings.Join(parts, " "), nil
}

// TranscribeStreamSegments sends short audio as one piece. Longer audio is cut
// at pauses by the plugin's VAD first, so the server never gets a whole file.
func (e *Engine) TranscribeStreamSegments(ctx context.Context, pcm []int16) ([]core.Segment, error) {
	if len(pcm) == 0 {
		return nil, nil
	}
	if len(pcm) <= int(directPiece/time.Second)*sampleRate {
		text, err := e.newSession(e.lang).Refine(ctx, pcm)
		if err != nil {
			return nil, err
		}
		if text == "" {
			return nil, nil
		}
		return []core.Segment{{End: time.Duration(len(pcm)) * time.Second / sampleRate, Text: text}}, nil
	}
	segs, _, err := e.TranscribePCMLang(ctx, pcm, pipeline.FileConfig{}, e.lang)
	return segs, err
}

// TranscribeFile decodes the file (honouring the duration cap carried by ctx),
// finds speech with the VAD and sends each stretch as its own request. It adds
// no speaker names or corrections; TranscribeFileWith does.
func (e *Engine) TranscribeFile(ctx context.Context, path string) ([]core.Segment, error) {
	return e.TranscribeFileWith(ctx, path, pipeline.FileConfig{})
}

// TranscribeFileWith is TranscribeFile with the offline pipeline's options:
// speaker names (and the split at speaker changes, done on this machine, so
// voice prints never reach the server), corrections and progress.
func (e *Engine) TranscribeFileWith(ctx context.Context, path string, fc pipeline.FileConfig) ([]core.Segment, error) {
	pcm, err := core.DecodeFile(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("openai backend: %w", err)
	}
	return e.TranscribePCMWith(ctx, pcm, fc)
}

// TranscribePCMWith runs the offline pipeline on decoded audio (16 kHz mono)
// with this engine as the refiner: the VAD finds the speech, the labeler in fc
// names and splits it, and every piece is one request. The language is the
// engine's own (SetLanguage).
func (e *Engine) TranscribePCMWith(ctx context.Context, pcm []int16, fc pipeline.FileConfig) ([]core.Segment, error) {
	segs, _, err := e.TranscribePCMLang(ctx, pcm, fc, e.lang)
	return segs, err
}

// TranscribePCMLang is TranscribePCMWith in lang for this call only (a code, a
// candidate list "tr,en", or ""/"auto" for the server's own choice). It returns
// the language actually used: the one forced, the one detected, or the one the
// server reported ("" when it named none). A candidate list is decided once for
// the whole file (see langSession.detectFile), as the whisper backend does.
func (e *Engine) TranscribePCMLang(ctx context.Context, pcm []int16, fc pipeline.FileConfig, lang string) ([]core.Segment, string, error) {
	sess := e.newSession(lang)
	// A live session does neither: its next utterance is due.
	sess.request = e.requestRetry
	if sess.busyWait == 0 {
		sess.busyWait = DefaultBusyWait
	}
	if err := sess.detectFile(ctx, pcm); err != nil {
		return nil, "", err
	}
	vad, closeVAD := audio.OpenVAD()
	defer closeVAD()
	segs, err := pipeline.TranscribeFile(ctx, pcm, vad, sess, fc)
	return segs, sess.Language(), err
}

// NewLiveStream starts a session in the engine's language.
func (e *Engine) NewLiveStream() (core.LiveStream, error) { return e.NewLiveStreamLang(e.lang) }

// NewLiveStreamLang starts a session with its own language: a buffering one
// (see liveStream) unless SetLive has a better one for the language.
func (e *Engine) NewLiveStreamLang(lang string) (core.LiveStream, error) {
	if langs := parseLanguages(lang); e.live != nil && len(langs) == 1 {
		return e.live(langs[0])
	}
	return &liveStream{sess: e.newSession(lang)}, nil
}

// liveStream suits a server that cannot stream: audio is buffered while the
// speaker talks (the plugin's VAD decides where an utterance ends) and one
// request is made when the utterance is flushed. Words therefore appear after
// each pause rather than while speaking, and Pending is always empty.
//
// The session's language is decided like a file's, lazily: the first utterance
// with enough speech settles a candidate list for the rest of the session.
type liveStream struct {
	sess *langSession
	pcm  []int16
}

func (s *liveStream) Accept(_ context.Context, pcm []int16) (core.LiveUpdate, error) {
	if len(s.pcm)+len(pcm) > int(maxLiveBuffer/time.Second)*sampleRate {
		return core.LiveUpdate{}, errors.New("openai backend: utterance exceeds the live buffer limit")
	}
	s.pcm = append(s.pcm, pcm...)
	return core.LiveUpdate{Audio: s.audio()}, nil
}

func (s *liveStream) Flush(ctx context.Context) (core.LiveUpdate, error) {
	pcm := s.pcm
	s.pcm = nil
	u := core.LiveUpdate{Audio: time.Duration(len(pcm)) * time.Second / sampleRate}
	if len(pcm) < sampleRate/4 {
		return u, nil
	}
	// The request has the same per-request limit as any other, so the longest
	// utterance the VAD can produce still fits.
	text, err := s.sess.Refine(ctx, pcm)
	if err != nil {
		if ctx.Err() != nil {
			return u, err
		}
		// A busy or restarting server must not end the session: report this
		// utterance as failed and take the next one.
		u.Err = err
		return u, nil
	}
	u.Delta = text
	return u, nil
}

func (s *liveStream) audio() time.Duration {
	return time.Duration(len(s.pcm)) * time.Second / sampleRate
}

func (s *liveStream) Reset()       { s.pcm = nil }
func (s *liveStream) Close() error { s.pcm = nil; return nil }

// transcribe performs one request for one piece in the engine's language (the
// first candidate when it has several).
func (e *Engine) transcribe(ctx context.Context, pcm []int16) (string, error) {
	r, err := e.request(ctx, pcm, first(parseLanguages(e.lang)), false, e.busyWait)
	return r.text, err
}

// reply is what one request returned: the text and the language the server
// named ("" when it did not).
type reply struct{ text, language string }

// request performs one request for one piece of audio. lang "" leaves the
// language to the server. verbose asks for response_format=verbose_json, which
// is the only form some servers (OpenAI) report the language in; a server that
// rejects it gives errVerboseRejected. A busy server (503, 429) is asked again
// for busyWait in total (<= 0: not at all); the error is then a *BusyError.
func (e *Engine) request(ctx context.Context, pcm []int16, lang string, verbose bool, busyWait time.Duration) (reply, error) {
	if err := ctx.Err(); err != nil {
		return reply{}, err
	}
	if e.piece != nil {
		text, heard, err := e.piece(ctx, pcm, lang)
		return reply{text: text, language: normalizeLanguage(heard)}, err
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "audio.wav")
	if err != nil {
		return reply{}, fmt.Errorf("openai backend: build request: %w", err)
	}
	if err := writeWAV(fw, pcm); err != nil {
		return reply{}, fmt.Errorf("openai backend: build request: %w", err)
	}
	_ = mw.WriteField("model", e.model)
	if lang != "" {
		_ = mw.WriteField("language", lang)
	}
	format := "json"
	if verbose {
		format = "verbose_json"
	}
	_ = mw.WriteField("response_format", format)
	if err := mw.Close(); err != nil {
		return reply{}, fmt.Errorf("openai backend: build request: %w", err)
	}

	// The same body is sent until the server answers or busyWait has passed;
	// every attempt has its own timeout.
	var deadline time.Time
	if busyWait > 0 {
		deadline = time.Now().Add(busyWait)
	}
	for logged := false; ; logged = true {
		r, retryAfter, err := e.attempt(ctx, body.Bytes(), mw.FormDataContentType(), lang, verbose)
		if retryAfter < 0 || deadline.IsZero() || time.Now().Add(retryAfter).After(deadline) {
			return r, err
		}
		if !logged {
			log.Printf("[remote] %v; sending the piece again for up to %s", err, busyWait)
		}
		t := time.NewTimer(retryAfter)
		select {
		case <-ctx.Done():
			t.Stop()
			return reply{}, fmt.Errorf("openai backend: request aborted: %w", ctx.Err())
		case <-t.C:
		}
	}
}

// BusyError reports a server that was still busy (503, 429) when the wait for
// it was over. The audio is fine: the same request may work later.
type BusyError struct {
	RetryAfter int // seconds the server asked for, or core.RetryAfter
	err        error
}

func (e *BusyError) Error() string { return e.err.Error() }
func (e *BusyError) Unwrap() error { return e.err }

// transientError marks a failure that may not repeat: a broken connection, a
// timeout, or a 5xx answer other than the busy 503.
type transientError struct{ error }

func (e *transientError) Unwrap() error { return e.error }

// fileRetryDelays are the pauses before a piece of a file is sent again after
// a transient failure. Without a retry one dropped connection would throw away
// the hours of audio already transcribed.
var fileRetryDelays = []time.Duration{time.Second, 4 * time.Second}

// requestRetry is request, repeated after transient failures.
func (e *Engine) requestRetry(ctx context.Context, pcm []int16, lang string, verbose bool, busyWait time.Duration) (reply, error) {
	for i := 0; ; i++ {
		r, err := e.request(ctx, pcm, lang, verbose, busyWait)
		var te *transientError
		if err == nil || i >= len(fileRetryDelays) || ctx.Err() != nil || !errors.As(err, &te) {
			return r, err
		}
		log.Printf("[remote] %v; sending the piece again in %s", err, fileRetryDelays[i])
		select {
		case <-ctx.Done():
			return r, err
		case <-time.After(fileRetryDelays[i]):
		}
	}
}

// isBusy reports whether an HTTP status means "try again later".
func isBusy(status int) bool {
	return status == http.StatusServiceUnavailable || status == http.StatusTooManyRequests
}

// retryAfterSeconds is the wait a busy server asks for (Retry-After, in seconds
// or as a date), core.RetryAfter when it names none.
func retryAfterSeconds(h http.Header) int {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return max(n, 1)
	}
	if t, err := http.ParseTime(v); err == nil {
		return max(int(time.Until(t).Round(time.Second)/time.Second), 1)
	}
	return core.RetryAfter
}

// busyDelay reports whether resp says the server is busy (503, 429) and how
// long to wait before the next attempt (Retry-After in seconds, capped; else
// busyRetry). It returns -1 for any other answer.
func busyDelay(resp *http.Response) time.Duration {
	if !isBusy(resp.StatusCode) {
		return -1
	}
	if v := strings.TrimSpace(resp.Header.Get("Retry-After")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return min(time.Duration(n)*time.Second, maxRetryAfter)
		}
	}
	return busyRetry
}

// attempt performs one round trip of request. retryAfter >= 0 means the server
// was busy and the attempt may be repeated after that pause (the error then
// describes the busy answer, for when no attempt is left).
func (e *Engine) attempt(ctx context.Context, payload []byte, contentType, lang string, verbose bool) (_ reply, retryAfter time.Duration, _ error) {
	retryAfter = -1
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.endpoint, bytes.NewReader(payload))
	if err != nil {
		return reply{}, retryAfter, fmt.Errorf("openai backend: build request: %w", err)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	if e.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.apiKey)
	}

	resp, err := e.client.Do(req)
	if err != nil {
		return reply{}, retryAfter, &transientError{e.requestError(ctx, err)}
	}
	defer resp.Body.Close()
	retryAfter = busyDelay(resp)
	r, err := e.answer(ctx, resp, lang, verbose)
	switch {
	case err == nil:
	case retryAfter >= 0:
		err = &BusyError{RetryAfter: retryAfterSeconds(resp.Header), err: err}
	case resp.StatusCode >= 500:
		err = &transientError{err}
	}
	return r, retryAfter, err
}

// answer reads the server's response to one attempt.
func (e *Engine) answer(ctx context.Context, resp *http.Response, lang string, verbose bool) (reply, error) {
	if resp.StatusCode >= 300 && resp.StatusCode <= 399 {
		to := resp.Header.Get("Location")
		if to == "" {
			to = "(no Location header)"
		}
		return reply{}, fmt.Errorf("openai backend: the server redirected (%s) to %s; set remote_url to the final address (redirects are not followed, so the key and audio are not sent elsewhere)",
			resp.Status, Redact(to))
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		excerpt, _ := io.ReadAll(io.LimitReader(resp.Body, errExcerptBytes*4))
		if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity {
			if unsupportedLanguage(excerpt) {
				return reply{}, &UnsupportedLanguageError{Language: lang, Detail: e.excerpt(excerpt)}
			}
			if verbose {
				return reply{}, &verboseRejectedError{detail: e.excerpt(excerpt)}
			}
		}
		return reply{}, fmt.Errorf("openai backend: server answered %s: %s", resp.Status, e.excerpt(excerpt))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, e.maxResp+1))
	if err != nil {
		return reply{}, &transientError{e.requestError(ctx, err)}
	}
	if int64(len(data)) > e.maxResp {
		return reply{}, fmt.Errorf("openai backend: response larger than %d bytes", e.maxResp)
	}
	var out struct {
		Text     *string `json:"text"`
		Language string  `json:"language"`
	}
	if err := json.Unmarshal(data, &out); err != nil || out.Text == nil {
		return reply{}, fmt.Errorf("openai backend: unexpected answer (want {\"text\": ...}): %s %s", resp.Header.Get("Content-Type"), core.LogText(e.excerpt(data), 0)) // may hold what was said
	}
	return reply{text: strings.TrimSpace(*out.Text), language: normalizeLanguage(out.Language)}, nil
}

// requestError names the cause of a failed round trip. The URL error text is
// dropped in favour of the context's: it would repeat the URL, which is fine,
// but for a cancelled call "context canceled" is the useful part.
func (e *Engine) requestError(ctx context.Context, err error) error {
	if cerr := ctx.Err(); cerr != nil {
		return fmt.Errorf("openai backend: request aborted: %w", cerr)
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("openai backend: request to %s failed: %w", Redact(e.endpoint), err)
}

// excerpt makes a short single-line, key-free piece of a response body.
func (e *Engine) excerpt(b []byte) string {
	s := string(b)
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	s = e.maskKey(s)
	if len(s) > errExcerptBytes {
		s = strings.ToValidUTF8(s[:errExcerptBytes], "") + "..."
	}
	if s == "" {
		return "(empty body)"
	}
	return s
}

// writeWAV writes pcm as a 16 kHz mono 16-bit PCM WAV file.
func writeWAV(w io.Writer, pcm []int16) error {
	dataLen := uint32(len(pcm) * 2)
	hdr := make([]byte, 44)
	copy(hdr[0:], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:], 36+dataLen)
	copy(hdr[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(hdr[16:], 16)
	binary.LittleEndian.PutUint16(hdr[20:], 1) // PCM
	binary.LittleEndian.PutUint16(hdr[22:], 1) // mono
	binary.LittleEndian.PutUint32(hdr[24:], sampleRate)
	binary.LittleEndian.PutUint32(hdr[28:], sampleRate*2)
	binary.LittleEndian.PutUint16(hdr[32:], 2)
	binary.LittleEndian.PutUint16(hdr[34:], 16)
	copy(hdr[36:], "data")
	binary.LittleEndian.PutUint32(hdr[40:], dataLen)
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	buf := make([]byte, len(pcm)*2)
	for i, v := range pcm {
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(v))
	}
	_, err := w.Write(buf)
	return err
}

// maskKey hides the key in s: the whole key, and any token that starts with the
// key's first characters (servers often echo a shortened key such as
// "sk-ab***cd").
func (e *Engine) maskKey(s string) string {
	if e.apiKey == "" {
		return s
	}
	s = strings.ReplaceAll(s, e.apiKey, "***")
	if len(e.apiKey) >= 12 {
		s = regexp.MustCompile(regexp.QuoteMeta(e.apiKey[:8])+`[A-Za-z0-9_*.\-]*`).ReplaceAllString(s, "***")
	}
	return s
}
