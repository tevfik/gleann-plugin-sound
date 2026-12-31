package httpserver

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/pipeline"
	"github.com/tevfik/gleann-plugin-sound/internal/remote"
)

// DefaultMaxLive is the number of concurrent /live sessions.
const DefaultMaxLive = 4

// Live protocol (WebSocket, GET /live):
//
//	query:   lang=tr        language code, default: server language, "auto" detects
//	         token=...      access token (or "Authorization: Bearer ...")
//	         partials=0     suppress partial events
//	client → server
//	         binary frames  raw PCM: signed 16-bit little-endian, mono, 16000 Hz
//	         {"type":"end"} no more audio; the last words are flushed
//	server → client (JSON text frames)
//	         {"type":"ready","sample_rate":16000,"format":"pcm_s16le"}
//	         {"type":"partial","seq":0,"text":"...","start":1.2,"end":3.4}
//	         {"type":"final","seq":0,"text":"...","start":1.2,"end":5.0,"speaker":"Ayşe"}
//	                "speaker" is present when the server identifies voices
//	                ("?" = matches nobody enrolled)
//	                "speaker_score" (cosine similarity, two decimals, not a probability) and,
//	                for "?", "speaker_best" (closest enrolled name) come with it; with
//	                ?speaker_score=true "speaker_label" is the display form, e.g. "Ayşe (0.82)"
//	         {"type":"refined","seq":0,"text":"..."}  later, if the server has a
//	                refiner model: a more accurate transcript of utterance seq
//	                (several messages with "part"/"parts" when speakers took turns)
//	                Every "refined" message carries "refined": true. Refined
//	                parts of a multi-speaker utterance are sent only if every
//	                turn was refined. When the refiner fails for any turn (it
//	                died, restarted, or its queue was full) one message is sent
//	                for the whole utterance instead, with "refined": false and
//	                "text" = the full unrefined live text, "part":0,"parts":1.
//	                A client therefore receives every word of an utterance
//	                exactly once: from the "refined" parts, or from that one
//	                fallback message. "refined" messages leave in utterance
//	                order ("seq" never goes backwards): a later utterance's
//	                message waits for the earlier ones, but never longer than
//	                10 s per utterance from when it ended: after that the
//	                utterance gets its "refined": false fallback and a late
//	                refiner result is dropped (one message per utterance). A speaker turn under
//	                0.5 s is merged into its neighbour, not treated as a
//	                failure; an utterance that is itself under 0.5 s gets the
//	                "refined": false fallback.
//	         {"type":"warning","seq":0,"message":"..."}  one utterance could
//	                not be transcribed (a remote engine failed); the session goes on
//	         {"type":"done"}  after "end" or a normal close
//	         {"type":"error","message":"..."}
//
// Times are seconds on the session's audio clock. A "partial" carries the
// utterance so far (finalised words plus the word still being formed) and
// supersedes the previous partial; a "final" ends the utterance.
const liveSampleRate = 16000

// liveChunk is the longest buffer handed to the recogniser at once (100 ms).
const liveChunk = liveSampleRate / 10

// liveIdle is how long a client may stay silent on the connection (no audio, no
// pong). A variable so tests can shorten it.
var liveIdle = 60 * time.Second

var upgrader = websocket.Upgrader{
	ReadBufferSize:  16 << 10,
	WriteBufferSize: 16 << 10,
	// Native apps send no Origin; browsers are covered by the token.
	CheckOrigin: func(*http.Request) bool { return true },
}

type liveMsg struct {
	Type    string  `json:"type"`
	Seq     int     `json:"seq"`
	Text    string  `json:"text,omitempty"`
	Start   float64 `json:"start,omitempty"`
	End     float64 `json:"end,omitempty"`
	Speaker string  `json:"speaker,omitempty"`
	// SpeakerScore is the cosine similarity behind Speaker (two decimals; to
	// the closest enrolled voice for "?", named by SpeakerBest), not a
	// probability. SpeakerLabel is the name as shown to people, e.g.
	// "Tevfik (0.82)", present only when scores are shown (?speaker_score=true
	// or the server default).
	SpeakerScore *float64 `json:"speaker_score,omitempty"`
	SpeakerBest  string   `json:"speaker_best,omitempty"`
	SpeakerLabel string   `json:"speaker_label,omitempty"`
	Part         int      `json:"part,omitempty"`
	Parts        int      `json:"parts,omitempty"`
	Message      string   `json:"message,omitempty"`
	SampleRate   int      `json:"sample_rate,omitempty"`
	Format       string   `json:"format,omitempty"`
	// Refined is set on "refined" messages only: true for the refiner's
	// transcript, false when the refiner could not supply one for that slot.
	Refined *bool `json:"refined,omitempty"`
}

func isLoopback(host string) bool {
	// DNS names are case-insensitive and may carry a trailing root dot.
	if strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// originAllowed is the cross-site check for a server without a token: a browser
// sends Origin on WebSocket upgrades and on posts, and a page from another site
// must not drive the local recogniser. A missing Origin (native clients, the
// gleann host) is allowed.
func originAllowed(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	if err != nil || u.Hostname() == "" {
		return false
	}
	return isLoopback(u.Hostname())
}

// hasToken reports whether any access token is configured: the operator's
// --token / GLEANN_SOUND_TOKEN, or the one gleann hands over in
// GLEANN_PLUGIN_TOKEN.
func (s *Server) hasToken() bool { return s.token != "" || s.pluginToken != "" }

// authorized accepts either configured token (constant-time compare). Both are
// always compared so timing does not reveal which one matched.
func (s *Server) authorized(r *http.Request) bool {
	if !s.hasToken() {
		return true
	}
	// The query token exists for browsers, which cannot set headers on a
	// WebSocket; no other route accepts it (URLs end up in logs).
	var got string
	if r.URL.Path == "/live" {
		got = r.URL.Query().Get("token")
	}
	if h := r.Header.Get("Authorization"); len(h) > len("Bearer ") && strings.EqualFold(h[:len("Bearer ")], "Bearer ") {
		got = h[len("Bearer "):]
	}
	ok := 0
	for _, want := range []string{s.token, s.pluginToken} {
		if want != "" {
			ok |= subtle.ConstantTimeCompare([]byte(got), []byte(want))
		}
	}
	return ok == 1
}

// hostIsLoopback reports whether the request was addressed to a loopback name.
func hostIsLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	return isLoopback(strings.Trim(host, "[]"))
}

// guard protects every route except /health: a server bound to loopback only
// serves requests addressed to a loopback Host (DNS rebinding), and when a
// token is configured it must be presented. A request that presents a valid
// token is exempt from the Host check: DNS rebinding cannot know the token,
// and a TLS reverse proxy forwards its public Host name. Without a token, a
// request a browser sends for a page of another site (its Origin says so) is
// refused: a plain form post needs no CORS permission to reach /convert.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			next.ServeHTTP(w, r)
			return
		}
		refuse := func(status int, msg string) { writeError(w, status, msg) }
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			refuse = func(status int, msg string) { writeOpenAIError(w, status, msg, "") }
		}
		if isLoopback(s.host) && !hostIsLoopback(r) && !(s.hasToken() && s.authorized(r)) {
			refuse(http.StatusForbidden, "Host header is not a loopback name")
			return
		}
		if !s.authorized(r) {
			refuse(http.StatusUnauthorized, "invalid or missing token")
			return
		}
		if !s.hasToken() && !originAllowed(r) {
			refuse(http.StatusForbidden, "Origin is not a loopback name")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// authorizedConfig guards /settings and /models. Without a token the server is
// loopback-only, so the request must also have been addressed to a loopback
// name: a DNS-rebound web page otherwise reaches it with a foreign Host (P-02).
func (s *Server) authorizedConfig(r *http.Request) bool {
	if s.hasToken() {
		return s.authorized(r)
	}
	return hostIsLoopback(r)
}

func (s *Server) handleLive(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		writeError(w, http.StatusUnauthorized, "invalid or missing token")
		return
	}
	if !websocket.IsWebSocketUpgrade(r) {
		writeError(w, http.StatusBadRequest, "/live is a WebSocket endpoint")
		return
	}
	if s.liveCtx.Err() != nil {
		writeError(w, http.StatusServiceUnavailable, errShuttingDown.Error())
		return
	}
	select {
	case s.liveSlot <- struct{}{}:
		defer func() { <-s.liveSlot }()
	default:
		writeError(w, http.StatusServiceUnavailable, "too many live sessions")
		return
	}

	showScore, scoreErr := requestSpeakerScore(r.URL.Query().Get("speaker_score"), s.speakerScore)
	if scoreErr != nil {
		writeError(w, http.StatusBadRequest, scoreErr.Error())
		return
	}
	engine, err := s.getEngine()
	if remoteBusy(w, err) {
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("load model: %v", err))
		return
	}
	lang := s.language
	if q := strings.TrimSpace(r.URL.Query().Get("lang")); q != "" {
		lang = q
	}
	var stream core.LiveStream
	switch e := engine.(type) {
	case core.LanguageLiveTranscriber:
		stream, err = e.NewLiveStreamLang(lang)
	case core.LiveTranscriber:
		stream, err = e.NewLiveStream()
	default:
		writeError(w, http.StatusNotImplemented, "the configured backend has no live transcription")
		return
	}
	if err != nil {
		status := http.StatusInternalServerError
		if ule := (*remote.UnsupportedLanguageError)(nil); errors.As(err, &ule) && r.URL.Query().Get("lang") != "" {
			status = http.StatusBadRequest // the caller's language, as in /convert
		}
		writeError(w, status, err.Error())
		return
	}
	defer stream.Close()

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade already replied
	}
	defer conn.Close()
	partials := r.URL.Query().Get("partials") != "0"
	s.serveLive(r.Context(), conn, stream, partials, showScore)
}

func (s *Server) serveLive(parent context.Context, conn *websocket.Conn, stream core.LiveStream, partials, showScore bool) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	// A shutdown ends the session like an "end": last words, then "done".
	defer context.AfterFunc(s.liveCtx, cancel)()

	var wmu sync.Mutex
	send := func(m liveMsg) error {
		wmu.Lock()
		defer wmu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteJSON(m)
	}

	idle := liveIdle
	conn.SetReadLimit(1 << 20)
	_ = conn.SetReadDeadline(time.Now().Add(idle))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(idle)) })

	// Keep-alive pings; mobile networks drop silent connections.
	go func() {
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				wmu.Lock()
				err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second))
				wmu.Unlock()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()

	if err := send(liveMsg{Type: "ready", SampleRate: liveSampleRate, Format: "pcm_s16le"}); err != nil {
		return
	}

	// Reader: socket → audio channel. A blocking send is the backpressure
	// that makes a client uploading faster than real time simply wait.
	audioCh := make(chan []int16, 64)
	go func() {
		defer close(audioCh)
		for {
			// Counted from here: handing the last message on may have waited
			// for the recogniser, which is not the client's silence.
			_ = conn.SetReadDeadline(time.Now().Add(idle))
			typ, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			switch typ {
			case websocket.BinaryMessage:
				if len(data) < 2 {
					continue
				}
				pcm := make([]int16, len(data)/2)
				for i := range pcm {
					pcm[i] = int16(uint16(data[2*i]) | uint16(data[2*i+1])<<8)
				}
				// Speech and pauses are told apart per buffer, so a long
				// message goes on in microphone-sized ones.
				for len(pcm) > 0 {
					n := min(len(pcm), liveChunk)
					select {
					case audioCh <- pcm[:n:n]:
					case <-ctx.Done():
						return
					}
					pcm = pcm[n:]
				}
			case websocket.TextMessage:
				var m liveMsg
				if json.Unmarshal(data, &m) == nil && m.Type == "end" {
					return
				}
			}
		}
	}()

	vad, closeVAD := s.openVAD()
	defer closeVAD()
	cfg := pipeline.DefaultLiveConfig()
	cfg.Corrector = s.corrector
	cfg.Refiner = s.refiner
	cfg.Speakers = s.speakers
	err := pipeline.RunLive(ctx, stream, vad, audioCh, cfg, func(ev pipeline.LiveEvent) {
		m := liveMsg{Seq: ev.Seq, Start: ev.Start.Seconds(), End: ev.End.Seconds(), Speaker: ev.Speaker}
		if ev.Speaker != "" {
			m.SpeakerScore, m.SpeakerBest = core.ScorePtr(ev.Speaker, ev.Score), ev.Best
			if showScore {
				m.SpeakerLabel = core.FormatSpeaker(ev.Speaker, m.SpeakerScore, ev.Best, true)
			}
		}
		if ev.Err != "" {
			log.Printf("[live] utterance %d failed: %s", ev.Seq, ev.Err)
			m.Type, m.Message = "warning", ev.Err
			if send(m) != nil {
				cancel()
			}
			return
		}
		if ev.Refined || ev.Unrefined {
			yes := ev.Refined
			m.Type, m.Text, m.Part, m.Parts, m.Refined = "refined", ev.Text, ev.Part, ev.Parts, &yes
		} else if ev.Final {
			m.Type, m.Text = "final", ev.Text
		} else {
			if !partials {
				return
			}
			m.Type, m.Text = "partial", strings.TrimSpace(ev.Text+" "+ev.Pending)
		}
		if send(m) != nil {
			cancel()
		}
	})
	if err != nil && ctx.Err() == nil {
		log.Printf("[live] session error: %v", err)
		_ = send(liveMsg{Type: "error", Message: err.Error()})
	}
	_ = send(liveMsg{Type: "done"})
	wmu.Lock()
	_ = conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(2*time.Second))
	wmu.Unlock()
}
