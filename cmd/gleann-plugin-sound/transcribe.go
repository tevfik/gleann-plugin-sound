package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/tevfik/gleann-plugin-sound/internal/audio"
	"github.com/tevfik/gleann-plugin-sound/internal/config"
	"github.com/tevfik/gleann-plugin-sound/internal/core"
	"github.com/tevfik/gleann-plugin-sound/internal/pipeline"
	"github.com/tevfik/gleann-plugin-sound/internal/tcasr"
)

// newTranscribeCmd creates the "transcribe" subcommand (Mode 1: On-Demand).
//
// Usage:
//
//	gleann-plugin-sound transcribe --file recording.mp3
//
// Reads an audio file, converts it to 16 kHz PCM (via ffmpeg), runs the recogniser,
// and outputs timestamped JSONL to stdout.
func newTranscribeCmd() *cobra.Command {
	var filePath string
	var outputFile string
	var refineModel string

	cmd := &cobra.Command{
		Use:   "transcribe",
		Short: "Transcribe an audio/video file to timestamped JSONL",
		Long: `On-demand file transcription.

Reads the given media file, decodes it to 16 kHz mono PCM via ffmpeg,
runs speech recognition (the --backend model, or the --refine-model path
below), and writes one JSON object per segment to stdout.
Optionally writes output to a file with --output (default: stdout only).

Requires ffmpeg to be installed and available on $PATH.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if filePath == "" {
				return fmt.Errorf("--file is required")
			}

			modelPath, _ := cmd.Flags().GetString("model")
			lang, _ := cmd.Flags().GetString("language")

			// Load language from config if flag not set.
			if lang == "" {
				if cfg := config.Load(); cfg != nil && cfg.Language != "" {
					lang = cfg.Language
				}
			}

			log.Println("[transcribe] initialising...")

			var segments []core.Segment
			pipelined := false // the offline pipeline applied the corrections already
			backendFlag, _ := cmd.Flags().GetString("backend")
			refineModel = resolveRefineModelFor(backendFlag, refineModel)
			if refineModel != "" {
				// Offline path with the accurate model (and speaker names).
				ref, rerr := tcasr.NewRefiner(config.ExpandPath(refineModel), lang)
				if rerr != nil {
					return fmt.Errorf("refiner: %w", rerr)
				}
				defer ref.Close()
				pipelined = true
				fc, closeFC, ferr := newFileConfig(cmd)
				if ferr != nil {
					return ferr
				}
				defer closeFC()
				log.Printf("[transcribe] decoding %s", filePath)
				pcm, derr := decodeMedia(cmd.Context(), filePath)
				if derr != nil {
					return derr
				}
				vad, closeVAD := audio.OpenVAD()
				var terr error
				segments, terr = pipeline.TranscribeFile(cmd.Context(), pcm, vad, ref, fc)
				closeVAD()
				if terr != nil {
					return fmt.Errorf("transcription failed: %w", terr)
				}
			} else {
				// ── Initialise transcription engine ──────────────────
				backend, _ := cmd.Flags().GetString("backend")
				if !isRemoteBackend(backend) {
					resolved, name, err := localEngine(modelPath, backend)
					if err != nil {
						return err
					}
					modelPath, backend = resolved, name
				}
				log.Printf("[transcribe] loading engine: %s (backend: %s)", engineDescription(cmd, backend, modelPath), backend)
				engine, err := newEngine(cmd, backend, modelPath)
				if err != nil {
					return fmt.Errorf("failed to load model: %w", err)
				}
				defer engine.Close()

				if lang != "" {
					engine.SetLanguage(lang)
				}

				// ── Run transcription ──────────────────────────────
				log.Printf("[transcribe] processing file: %s", filePath)
				var terr error
				if ft, ok := engine.(pipeline.PCMFileTranscriber); ok {
					// Remote server: same speakers, corrections and progress
					// as the refine path above, computed on this machine.
					fc, closeFC, ferr := newFileConfig(cmd)
					if ferr != nil {
						return ferr
					}
					defer closeFC()
					log.Printf("[transcribe] decoding %s", filePath)
					pcm, derr := decodeMedia(cmd.Context(), filePath)
					if derr != nil {
						return derr
					}
					pipelined = true
					if lt, ok := ft.(pipeline.LangFileTranscriber); ok {
						var used string
						segments, used, terr = lt.TranscribePCMLang(cmd.Context(), pcm, fc, lang)
						if terr == nil && used != "" {
							log.Printf("[transcribe] language: %s", used)
						}
					} else {
						segments, terr = ft.TranscribePCMWith(cmd.Context(), pcm, fc)
					}
				} else {
					segments, terr = engine.TranscribeFile(cmd.Context(), filePath)
				}
				if terr != nil {
					return fmt.Errorf("transcription failed: %w", terr)
				}
			}

			// ── Output as JSONL ────────────────────────────────────
			// Segments always go to stdout; a JSONL file is written only when
			// -o is given (never over the input's neighbours by default).
			stdoutEnc := json.NewEncoder(os.Stdout)
			var fileEnc *json.Encoder
			outPath := config.ExpandPath(outputFile)
			if outPath != "" {
				if info, statErr := os.Stat(outPath); (statErr == nil && info.IsDir()) || strings.HasSuffix(outPath, string(os.PathSeparator)) || filepath.Ext(outPath) == "" {
					if mkErr := os.MkdirAll(outPath, 0o755); mkErr != nil {
						return fmt.Errorf("failed to create output directory: %w", mkErr)
					}
					base := filepath.Base(filePath)
					outPath = filepath.Join(outPath, strings.TrimSuffix(base, filepath.Ext(base))+".jsonl")
				} else if mkErr := os.MkdirAll(filepath.Dir(outPath), 0o755); mkErr != nil {
					return fmt.Errorf("failed to create output directory: %w", mkErr)
				}
				f, err := os.Create(outPath)
				if err != nil {
					return fmt.Errorf("failed to create output file: %w", err)
				}
				defer f.Close()
				fileEnc = json.NewEncoder(f)
			}

			corr := core.NewCorrector(nil)
			if cfg := config.Load(); cfg != nil {
				corr = core.NewCorrector(cfg.Corrections)
			}
			showScore := speakerScoreFor(cmd)
			for _, seg := range segments {
				if !pipelined {
					seg.Text = corr.Apply(seg.Text)
				}
				js := newJSONSegment(seg)
				if showScore {
					js.SpeakerLabel = seg.SpeakerText(true)
				}
				if err := stdoutEnc.Encode(js); err != nil {
					return fmt.Errorf("failed to write JSON: %w", err)
				}
				if fileEnc != nil {
					if err := fileEnc.Encode(js); err != nil {
						return fmt.Errorf("failed to write to file: %w", err)
					}
				}
			}

			log.Printf("[transcribe] done — %d segments", len(segments))
			return nil
		},
	}

	cmd.Flags().StringVarP(&filePath, "file", "f", "", "Path to the audio/video file to transcribe")
	_ = cmd.MarkFlagRequired("file")
	cmd.Flags().StringVar(&refineModel, "refine-model", "",
		"Transcribe with this GGUF model (e.g. Qwen3-ASR-1.7B-Q8_0.gguf): speech is found with Silero VAD, split at speaker changes and transcribed piece by piece; far more accurate than --backend. Default: refine_model from sound.json, except with --backend openai (or backend openai in sound.json), which is used as is; --refine-model=off uses --backend instead")
	cmd.Flags().Bool("speakers", false,
		"Name the speakers (on by default once voices are enrolled with 'speakers enroll'; --speakers=false disables)")
	addSpeakerScoreFlag(cmd, "the speaker_label field")
	addSpeakerMethodFlag(cmd, "")
	cmd.Flags().StringVarP(&outputFile, "output", "o", "",
		"Also write the JSONL to this file or directory (default: stdout only)")
	cmd.Flags().String("language", "",
		"Language code for transcription (e.g. tr, en, de). Empty = auto-detect")

	return cmd
}

// decodeMedia decodes a media file to 16 kHz mono PCM; a variable so tests
// need no ffmpeg.
var decodeMedia = core.DecodeFile

// newFileConfig builds the options of an offline transcription: progress on
// the log, the corrections from sound.json and, with --speakers semantics
// (auto-on once voices are enrolled, --speakers=false off, --speakers numbers
// unenrolled voices), the speaker labeler and --speaker-method. The returned func releases it. It is
// shared by the refine path and the remote (openai) path.
func newFileConfig(cmd *cobra.Command) (pipeline.FileConfig, func(), error) {
	fc := pipeline.FileConfig{
		Progress: func(done, total time.Duration) {
			log.Printf("[transcribe] %s / %s", fmtClock(done), fmtClock(total))
		},
	}
	if cfg := config.Load(); cfg != nil {
		fc.Corrector = core.NewCorrector(cfg.Corrections)
	}
	closeFC := func() {}
	method, merr := speakerMethodFor(cmd)
	if merr != nil {
		return fc, closeFC, merr
	}
	fc.SpeakerMethod = method
	var err error
	if fc.Speakers, closeFC, err = speakersFor(cmd); err != nil {
		return fc, func() {}, err
	}
	return fc, closeFC, nil
}

// speakersFor opens the speaker names a command was asked for with --speakers,
// or gets by itself because voices are enrolled; nil without either and with
// --speakers=false. Names that nobody asked for must not cost the transcript:
// when they cannot be had (ONNX Runtime or the voice model is missing and there
// is no network, a damaged speakers.json), that is a warning. The returned func
// is never nil.
func speakersFor(cmd *cobra.Command) (core.SpeakerLabeler, func(), error) {
	none := func() {}
	asked, _ := cmd.Flags().GetBool("speakers")
	if !asked && cmd.Flags().Changed("speakers") {
		return nil, none, nil
	}
	labeler, closeSp, err := speakerLabelerFor(asked)
	switch {
	case err != nil && asked:
		return nil, none, fmt.Errorf("speakers: %w", err)
	case err != nil:
		log.Printf("[speakers] going on without speaker names, although voices are enrolled: %v", err)
		return nil, none, nil
	}
	return labeler, closeSp, nil
}

// speakerLabelerFor is newSpeakerLabeler; a variable so tests need no model.
var speakerLabelerFor = newSpeakerLabeler

// jsonSegment is the JSONL output format for a single transcription segment.
type jsonSegment struct {
	StartMs int64  `json:"start_ms"`
	EndMs   int64  `json:"end_ms"`
	Text    string `json:"text"`
	// Partial marks a provisional line from 'listen --partials'.
	Partial bool `json:"partial,omitempty"`
	// Refined marks the better transcript of utterance Seq, produced after the
	// live line for it ('listen --refine-model').
	Refined bool `json:"refined,omitempty"`
	Seq     int  `json:"seq,omitempty"`
	// Part/Parts number the speaker turns of a refined utterance (when more than one).
	Part  int `json:"part,omitempty"`
	Parts int `json:"parts,omitempty"`
	// Speaker is who spoke ('listen' with enrolled voices; "?" = unknown).
	Speaker string `json:"speaker,omitempty"`
	// SpeakerScore is the cosine similarity behind Speaker, two decimals (to
	// the closest enrolled voice for "?"); SpeakerBest names that voice for an
	// unmatched stretch. Omitted without enrolled voices.
	SpeakerScore *float64 `json:"speaker_score,omitempty"`
	SpeakerBest  string   `json:"speaker_best,omitempty"`
	// SpeakerFit is how clearly a diarized segment belongs to its speaker
	// (see core.Segment); omitted when not computed.
	SpeakerFit *float64 `json:"speaker_fit,omitempty"`
	// SpeakerLabel is the name as shown to people, e.g. "Tevfik (0.82)"; only
	// present with --speaker-score / speaker_score.
	SpeakerLabel string `json:"speaker_label,omitempty"`
}

// newJSONSegment converts a core.Segment to the JSON output type.
func newJSONSegment(s core.Segment) jsonSegment {
	return jsonSegment{
		StartMs: s.Start.Milliseconds(),
		EndMs:   s.End.Milliseconds(),
		Text:    s.Text,
		Speaker: s.Speaker, SpeakerScore: s.SpeakerScore, SpeakerBest: s.SpeakerBest, SpeakerFit: s.SpeakerFit,
	}
}
