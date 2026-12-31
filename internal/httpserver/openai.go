package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/tevfik/gleann-plugin-sound/internal/core"
)

// transcriptionsPath is OpenAI's transcription endpoint. Programs that can name
// a server for it (chat front ends, note takers, subtitle tools, the openai
// backend of another gleann-plugin-sound) transcribe here without knowing
// /convert. It is the same transcription with the same limits and settings.
const transcriptionsPath = "/v1/audio/transcriptions"

// SetModelName sets the name /v1/models lists.
func (s *Server) SetModelName(name string) { s.modelName = name }

// handleModelList is GET /v1/models: the one model this server runs. Clients
// fill their model menu from it; requests may name any model.
func (s *Server) handleModelList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeOpenAIError(w, http.StatusMethodNotAllowed, "only GET is supported", "")
		return
	}
	id := s.modelName
	if id == "" {
		id = PluginName
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object": "list",
		"data":   []map[string]any{{"id": id, "object": "model", "created": 0, "owned_by": PluginName}},
	})
}

// handleTranscriptions is POST /v1/audio/transcriptions.
//
// Of the form's fields it reads file, language, response_format (json, text,
// srt, vtt, verbose_json) and the speaker fields of /convert. model is ignored,
// as clients must send one and this server has one; so are prompt, temperature
// and stream. Word timestamps are refused: no engine has them, and a client that
// asked would miss them without a word.
func (s *Server) handleTranscriptions(rw http.ResponseWriter, r *http.Request) {
	w := &openAIErrors{ResponseWriter: rw}
	defer w.finish()

	var format string
	var length time.Duration
	t := s.transcribeUpload(w, r, func(ctx context.Context, up *stagedUpload) error {
		format = strings.ToLower(strings.TrimSpace(up.value("response_format")))
		switch format {
		case "":
			format = "json"
		case "json", "text", "srt", "vtt", "verbose_json":
		default:
			return fmt.Errorf("response_format %q is not supported (use json, text, srt, vtt or verbose_json)", format)
		}
		for _, name := range []string{"timestamp_granularities[]", "timestamp_granularities"} {
			for _, v := range up.values[name] {
				if v != "segment" {
					return fmt.Errorf("timestamp_granularities %q is not supported (only segment is)", v)
				}
			}
		}
		if format == "verbose_json" {
			pctx, cancel := context.WithTimeout(ctx, probeTimeout)
			defer cancel()
			if d, err := probeDuration(pctx, up.path); err == nil {
				length = d
			}
		}
		return nil
	})
	if t == nil {
		return
	}
	// A silent file is an empty transcript here, not an error: that is what a
	// client that sends whatever its microphone picked up expects.
	switch format {
	case "text":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = fmt.Fprintln(w, t.text())
	case "srt":
		w.Header().Set("Content-Type", "application/x-subrip; charset=utf-8")
		_, _ = w.Write(formatSRT(t.segments))
	case "vtt":
		w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
		_, _ = w.Write(formatVTT(t.segments))
	case "verbose_json":
		writeVerbose(w, t, length)
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"text": t.text()})
	}
}

// writeVerbose answers verbose_json. Values the engines do not have (tokens,
// log probabilities) are left out instead of made up, and so is a length the
// file does not declare.
func writeVerbose(w http.ResponseWriter, t *transcript, length time.Duration) {
	type segment struct {
		ID      int     `json:"id"`
		Start   float64 `json:"start"`
		End     float64 `json:"end"`
		Text    string  `json:"text"`
		Speaker string  `json:"speaker,omitempty"` // an addition to OpenAI's fields
	}
	segs := make([]segment, len(t.segments))
	for i, sg := range t.segments {
		segs[i] = segment{ID: i, Start: sg.Start.Seconds(), End: sg.End.Seconds(), Text: sg.Text, Speaker: sg.Speaker}
	}
	answer := map[string]any{
		"task":     "transcribe",
		"language": t.language,
		"text":     t.text(),
		"segments": segs,
	}
	if length > 0 {
		answer["duration"] = length.Seconds()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(answer)
}

// formatSRT writes the segments as SubRip subtitles, a known speaker's name in
// front of the words.
func formatSRT(segments []core.Segment) []byte {
	var b bytes.Buffer
	for i, sg := range segments {
		who := ""
		if known(sg.Speaker) {
			who = oneLine(sg.Speaker) + ": "
		}
		fmt.Fprintf(&b, "%d\n%s --> %s\n%s%s\n\n", i+1,
			cueTime(sg.Start, ','), cueTime(sg.End, ','), who, oneLine(sg.Text))
	}
	return b.Bytes()
}

// vttText escapes what WebVTT would read as markup.
var vttText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// formatVTT writes the segments as WebVTT subtitles, a known speaker as the
// cue's voice.
func formatVTT(segments []core.Segment) []byte {
	var b bytes.Buffer
	b.WriteString("WEBVTT\n\n")
	for _, sg := range segments {
		who := ""
		if known(sg.Speaker) {
			who = "<v " + vttText.Replace(oneLine(sg.Speaker)) + ">"
		}
		fmt.Fprintf(&b, "%s --> %s\n%s%s\n\n",
			cueTime(sg.Start, '.'), cueTime(sg.End, '.'), who, vttText.Replace(oneLine(sg.Text)))
	}
	return b.Bytes()
}

// known says whether a segment's speaker has a name ("?" is a voice nobody
// enrolled).
func known(speaker string) bool { return speaker != "" && speaker != "?" }

// oneLine joins the lines of a text: an empty line would end the cue.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// cueTime is hh:mm:ss and milliseconds after sep.
func cueTime(d time.Duration, sep byte) string {
	ms := d.Round(time.Millisecond).Milliseconds()
	return fmt.Sprintf("%02d:%02d:%02d%c%03d", ms/3600000, ms/60000%60, ms/1000%60, sep, ms%1000)
}

// openAIErrors gives the errors of the shared transcription code the shape
// OpenAI's clients read: {"error":{"message":...}} instead of
// {"error":"..."}. Status and headers (Retry-After) stay; other answers pass
// through.
type openAIErrors struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (w *openAIErrors) WriteHeader(status int) {
	if status >= http.StatusBadRequest {
		w.status = status
		return
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *openAIErrors) Write(p []byte) (int, error) {
	if w.status != 0 {
		return w.body.Write(p)
	}
	return w.ResponseWriter.Write(p)
}

// finish sends the error, if there was one.
func (w *openAIErrors) finish() {
	if w.status == 0 {
		return
	}
	var plain struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(w.body.Bytes(), &plain); err != nil || plain.Error == "" {
		log.Printf("[plugin-serve] %s: an error without a message (%d)", transcriptionsPath, w.status)
		plain.Error = http.StatusText(w.status)
	}
	writeOpenAIError(w.ResponseWriter, w.status, plain.Error, plain.Code)
}

// writeOpenAIError answers an error the way OpenAI does; code may be empty.
func writeOpenAIError(w http.ResponseWriter, status int, msg, code string) {
	kind := "invalid_request_error"
	if status >= http.StatusInternalServerError {
		kind = "server_error"
	}
	var anyCode any // null without one
	if code != "" {
		anyCode = code
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{"message": msg, "type": kind, "param": nil, "code": anyCode},
	})
}
