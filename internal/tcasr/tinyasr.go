package tcasr

import (
	"context"
	"strings"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// word is one word of a TinyASR answer. Join marks a word written without a
// space before it (Chinese, Japanese). The answer also has the times of each
// word; nothing here needs them yet.
type word struct {
	Text string `json:"text"`
	Join bool   `json:"join"`
}

// event is what changed in a TinyASR session: "commit" has Words that are
// final, "partial" the words after them that may still change, Open and then
// Tail, in place of the previous partial. Other types say nothing about text.
type event struct {
	Type  string `json:"type"`
	Words []word `json:"words"`
	Open  []word `json:"open"`
	Tail  []word `json:"tail"`
}

// text is what the model wrote: Text, or the words of a TinyASR answer.
func (r reply) text() string {
	if len(r.Pieces) == 0 {
		return strings.TrimSpace(r.Text)
	}
	var b strings.Builder
	for _, p := range r.Pieces {
		appendWords(&b, p)
	}
	return strings.TrimSpace(b.String())
}

// appendWords adds a stretch of words to b, with a space before each but the
// very first and those that join the word before them. A new stretch starts
// with a space in every script.
func appendWords(b *strings.Builder, words []word) {
	for i, w := range words {
		if b.Len() > 0 && (!w.Join || i == 0) {
			b.WriteByte(' ')
		}
		b.WriteString(w.Text)
	}
}

// tinyStream is a live session of TinyASR in one language, in a helper process
// of its own (some 100 MB). The model writes along with the speaker and goes
// over the sentence again and again while more of it is heard, so its words are
// Pending until the sentence is over: only then are they released.
type tinyStream struct {
	h       *helper
	begun   bool   // the utterance has released text
	pending string // the words that may still change
	audio   time.Duration
}

func newTinyStream(model, lang string) (*tinyStream, error) {
	h, err := startHelper("stream", model, lang, -1)
	if err != nil {
		return nil, err
	}
	return &tinyStream{h: h}, nil
}

func (s *tinyStream) Accept(ctx context.Context, pcm []int16) (core.LiveUpdate, error) {
	if err := ctx.Err(); err != nil {
		return core.LiveUpdate{}, err
	}
	if len(pcm) == 0 {
		return core.LiveUpdate{Pending: s.pending, Audio: s.audio}, nil
	}
	// Not cancelled halfway, like liveStream: a session that is ending still
	// flushes the words it has heard.
	r, err := s.h.call(context.WithoutCancel(ctx), 'A', pcm)
	if err != nil {
		return core.LiveUpdate{}, err
	}
	s.audio += time.Duration(len(pcm)) * time.Second / core.SampleRate
	return s.update(r.Events), nil
}

func (s *tinyStream) Flush(ctx context.Context) (core.LiveUpdate, error) {
	r, err := s.h.call(context.WithoutCancel(ctx), 'F', nil)
	if err != nil {
		return core.LiveUpdate{}, err
	}
	u := s.update(r.Events)
	u.Pending = ""
	s.begun, s.pending = false, "" // 'F' ended the utterance in the helper too
	return u, nil
}

// update turns the events of one answer into newly final and pending text.
func (s *tinyStream) update(events []event) core.LiveUpdate {
	var delta strings.Builder
	for _, e := range events {
		switch e.Type {
		case "commit":
			var b strings.Builder
			appendWords(&b, e.Words)
			if s.begun && b.Len() > 0 {
				delta.WriteByte(' ')
			}
			delta.WriteString(b.String())
			s.begun = s.begun || b.Len() > 0
			s.pending = ""
		case "partial":
			var b strings.Builder
			appendWords(&b, e.Open)
			for _, w := range e.Tail { // goes on where Open ends
				if b.Len() > 0 && !w.Join {
					b.WriteByte(' ')
				}
				b.WriteString(w.Text)
			}
			s.pending = b.String()
		}
	}
	return core.LiveUpdate{Delta: delta.String(), Pending: s.pending, Audio: s.audio}
}

func (s *tinyStream) Reset() {
	_, _ = s.h.call(context.Background(), 'R', nil)
	s.begun, s.pending = false, ""
}

func (s *tinyStream) Close() error { return s.h.close() }
