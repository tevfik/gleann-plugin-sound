package tcasr

import "strings"

// word is one word of a TinyASR answer. Join marks a word written without a
// space before it (Chinese, Japanese). The answer also has the times of each
// word; nothing here needs them yet.
type word struct {
	Text string `json:"text"`
	Join bool   `json:"join"`
}

// text is what the model wrote: Text, or the words of a TinyASR answer.
func (r reply) text() string {
	if len(r.Pieces) == 0 {
		return strings.TrimSpace(r.Text)
	}
	var b strings.Builder
	for _, p := range r.Pieces {
		for i, w := range p {
			// A new stretch of speech starts with a space in every script.
			if b.Len() > 0 && (!w.Join || i == 0) {
				b.WriteByte(' ')
			}
			b.WriteString(w.Text)
		}
	}
	return strings.TrimSpace(b.String())
}
