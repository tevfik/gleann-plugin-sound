package httpserver

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/tevfik/gleann-plugin-sound/internal/audio"
	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/remote"
)

// readLive collects the messages of a session until "done" or an error.
func readLive(t *testing.T, c *websocket.Conn, limit time.Duration) (msgs []liveMsg, err error) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(limit))
	for {
		var m liveMsg
		if err = c.ReadJSON(&m); err != nil {
			return msgs, err
		}
		msgs = append(msgs, m)
		if m.Type == "done" {
			return msgs, nil
		}
	}
}

func countType(msgs []liveMsg, typ string) (n int) {
	for _, m := range msgs {
		if m.Type == typ {
			n++
		}
	}
	return
}

// slowFlushEngine takes a while at the end of every utterance, like a busy
// remote server.
type slowFlushEngine struct {
	fakeEngine
	delay time.Duration
}

type slowFlushStream struct {
	wordStream
	delay time.Duration
}

func (s *slowFlushStream) Flush(ctx context.Context) (core.LiveUpdate, error) {
	time.Sleep(s.delay)
	return s.wordStream.Flush(ctx)
}

func (e *slowFlushEngine) NewLiveStream() (core.LiveStream, error) {
	return &slowFlushStream{delay: e.delay}, nil
}

// A recogniser that keeps the client waiting longer than the idle limit must
// not make the server take the client for silent and drop its audio.
func TestLiveSlowRecogniserIsNotAnIdleClient(t *testing.T) {
	old := liveIdle
	liveIdle = 300 * time.Millisecond
	defer func() { liveIdle = old }()

	s := New(func() (core.Transcriber, error) { return &slowFlushEngine{delay: 900 * time.Millisecond}, nil }, "", 0)
	s.SetVADFactory(func() (core.VADProvider, func()) { return loudVAD{}, func() {} })
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	c, _, err := dial(t, ts, "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// Enough buffers after the first pause to fill the queue while it is flushed.
	for u := 0; u < 4; u++ {
		for i := 0; i < 1000; i += 10 {
			_ = c.WriteMessage(websocket.BinaryMessage, tonePCM(10))
		}
		for i := 0; i < 1000; i += 10 {
			_ = c.WriteMessage(websocket.BinaryMessage, make([]byte, 10*32))
		}
	}
	_ = c.WriteJSON(liveMsg{Type: "end"})
	msgs, err := readLive(t, c, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if n := countType(msgs, "final"); n != 4 {
		t.Errorf("finals = %d, want 4: the audio sent while the server was busy was lost", n)
	}
}

// Shutting the server down lets a session finish: the client gets its last
// words and "done", and the engine is closed only afterwards.
func TestShutdownFinishesLiveSessions(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	eng := &closeTrackingEngine{liveEngine: liveEngine{langs: make(chan string, 1)}}
	s := New(func() (core.Transcriber, error) { return eng, nil }, "tr", port)
	s.SetVADFactory(func() (core.VADProvider, func()) { return loudVAD{}, func() {} })
	served := make(chan error, 1)
	go func() { served <- s.Serve() }()
	url := "ws://" + l.Addr().String() + "/live"
	var c *websocket.Conn
	for i := 0; i < 100; i++ {
		if c, _, err = websocket.DefaultDialer.Dial(url, nil); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for i := 0; i < 2000; i += 100 {
		_ = c.WriteMessage(websocket.BinaryMessage, tonePCM(100))
	}
	time.Sleep(200 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Error("the shutdown waited for its deadline")
	}
	if err := s.Shutdown(ctx); err != nil || ctx.Err() != nil {
		t.Errorf("a second shutdown waited or failed: %v", err)
	}
	msgs, err := readLive(t, c, 2*time.Second)
	if err != nil || countType(msgs, "final") != 1 {
		t.Errorf("session cut off by the shutdown: %+v (%v)", msgs, err)
	}
	if eng.usedAfterClose.Load() {
		t.Error("the engine was closed while a session was still using it")
	}
	if err := <-served; err != nil {
		t.Error(err)
	}
}

type closeTrackingEngine struct {
	liveEngine
	closed, usedAfterClose atomic.Bool
}

type closeTrackingStream struct {
	wordStream
	e *closeTrackingEngine
}

func (e *closeTrackingEngine) Close() error { e.closed.Store(true); return nil }
func (e *closeTrackingEngine) NewLiveStreamLang(string) (core.LiveStream, error) {
	return &closeTrackingStream{e: e}, nil
}
func (s *closeTrackingStream) Flush(ctx context.Context) (core.LiveUpdate, error) {
	time.Sleep(100 * time.Millisecond)
	if s.e.closed.Load() {
		s.e.usedAfterClose.Store(true)
	}
	return s.wordStream.Flush(ctx)
}

// Pauses inside one large message separate utterances just as they do in small
// ones, and with the energy detector its speech is not taken for background.
func TestLiveLargeFrames(t *testing.T) {
	eng := &liveEngine{langs: make(chan string, 1)}
	s := New(func() (core.Transcriber, error) { return eng, nil }, "tr", 0)
	s.SetVADFactory(func() (core.VADProvider, func()) { return audio.DefaultVAD(), func() {} })
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	c, _, err := dial(t, ts, "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var big []byte
	for u := 0; u < 3; u++ {
		big = append(big, make([]byte, 1200*32)...)
		big = append(big, tonePCM(2000)...)
	}
	_ = c.WriteMessage(websocket.BinaryMessage, big) // 9.6 s
	_ = c.WriteJSON(liveMsg{Type: "end"})
	msgs, err := readLive(t, c, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if n := countType(msgs, "final"); n != 3 {
		t.Errorf("finals = %d, want 3", n)
	}
}

func TestLiveLanguageParameter(t *testing.T) {
	ts, eng := liveServer(t, "", 2)
	c, _, err := dial(t, ts, "?lang=")
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if got := <-eng.langs; got != "tr" {
		t.Errorf("empty lang opened the stream with %q, want the server's language", got)
	}
}

// A plain GET (a browser, a probe) is refused before a model is loaded for it.
func TestLivePlainGetLoadsNothing(t *testing.T) {
	loads := 0
	s := New(func() (core.Transcriber, error) { loads++; return &liveEngine{langs: make(chan string, 1)}, nil }, "", 0)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1/live", nil))
	if rec.Code != http.StatusBadRequest || loads != 0 {
		t.Errorf("status %d after %d model loads, want 400 and none", rec.Code, loads)
	}
}

func TestLiveBusyRemoteServerIsTemporary(t *testing.T) {
	busy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer busy.Close()
	s := New(func() (core.Transcriber, error) { return remote.New(remote.Options{URL: busy.URL}) }, "", 0)
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	_, resp, err := dial(t, ts, "")
	if err == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") != "7" {
		t.Errorf("want 503 with Retry-After 7, got %+v %v", resp, err)
	}
}
