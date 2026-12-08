# Speaker identification experiments — December 2026

**Status: implemented in the next release** (file transcription: `transcribe`, `/convert`; setting `speaker_method`,
default `diarize`, `per-stretch` keeps the old behaviour). The recommendation at the end is what the plugin does. The
tool that produced the per-stretch and diarization numbers is `cmd/speaker-eval` (build tag `onnx`, see the end).

## Question

File transcription (`transcribe`, `/convert`, the `openai` remote path) names speakers stretch by stretch: Silero VAD
finds a stretch of speech, TitaNet-small embeds it, and the stretch takes the enrolled voice with the highest cosine
if it reaches `speaker_threshold` (default 0.35), otherwise `?`. Stretches are split where the closest voice changes.

On real two-person recordings a large share of speech stays `?` (around a fifth in one long meeting), and the `?`
stretches are about half as long as the named ones. Correct matches also score low (0.40–0.55) when enrolment was
recorded with a different microphone or room. Three causes:

1. **Short stretches.** TitaNet needs roughly 2–3 s of speech for a stable embedding. Back-channels ("yes", "mm-hm") and
   the tail of a sentence carry little speaker information.
2. **Lost context.** A short stretch is usually the continuation of the surrounding turn; classifying it on its own
   throws that away.
3. **Channel mismatch.** Every stretch is compared with enrolment audio from a different recording setup.

Per-stretch identification is a verification use of the model. The usual answer for recordings is diarization:
decide *who spoke when* over the whole file first, name the speakers last.

## Methods compared

| Id | Method |
|---|---|
| A | Today's per-stretch identification (baseline). |
| B+C+D | Per-stretch, then re-score `?` stretches against in-file centroids built from confidently named stretches (blended 50/50 with the enrolled vector), assign when best ≥ 0.45 or best ≥ 0.30 with a margin ≥ 0.10 over the second voice (≥ 0.15 under 3 s), and give a short `?` stretch between two stretches of the same speaker to that speaker. |
| Diarization | Sliding-window TitaNet embeddings over all speech, centroid-linkage agglomerative clustering on cosine over the whole file **without** the enrolled voices, small clusters folded into the nearest one, Viterbi smoothing with a speaker-change penalty, then **one-to-one** naming of clusters against the enrolled voices. Clusters without a match become `Speaker A`, `Speaker B`, … by speech time. |

## Data and scoring

- **AMI meeting corpus** (CC-BY 4.0), headset mix, reference segments from the `diarizers-community/ami` copy on
  Hugging Face. Seven four-person test meetings in three groups: ES2004 c, d; TS3003 b, c, d; IS1009 c, d.
- In each group two of the four speakers are **enrolled from a different meeting** of the same group (4 clean samples
  of 3–8 s each). The other two speakers are not enrolled.
- Two conditions: `clean` (the headset mix as is) and `mm`, a synthetic degraded copy of the test audio only
  (ffmpeg `highpass=f=300,lowpass=f=3400,aecho=0.8:0.7:60:0.25,volume=0.5`: telephone band, one 60 ms echo, half
  level); enrolment stays clean.
- DER with a 0.25 s collar, optimal one-to-one speaker mapping, overlap scored. Silero VAD misses 8–27 % of the
  reference speech; that is included in every DER, so the floor is high and the methods differ in speaker confusion.
- Identification: share of speech with the correct name / unresolved / a wrong name, and how much of the
  non-enrolled speakers' speech is **absorbed** into an enrolled name (a stranger's words attributed to someone you
  know — the failure that matters most).

## Results

### Per-stretch methods (DER %, correct / unresolved / wrong %, absorbed)

| Group / condition | A DER | A identification | B+C+D DER | B+C+D identification |
|---|---|---|---|---|
| ES clean | 33.8 | 80.3 / 2.8 / 16.9, absorbed 40.8 % | 33.4 | 71.7 / 1.8 / 26.4, absorbed 65.1 % |
| ES mm | 39.9 | 84.6 / 5.9 / 9.5, absorbed 21.4 % | 37.4 | 67.6 / 4.1 / 28.3, absorbed 65.7 % |
| TS clean | 33.1 | 77.4 / 10.0 / 12.6, absorbed 31.0 % | 36.8 | 73.5 / 9.0 / 17.6, absorbed 44.9 % |
| TS mm | 42.2 | 73.7 / 14.4 / 11.9, absorbed 24.7 % | 42.2 | same as A (did not activate: fewer than two voices with an in-file centroid) |
| IS clean | 20.7 | 96.6 / 2.0 / 1.5, absorbed 3.0 % | 21.1 | 94.5 / 1.4 / 4.0, absorbed 9.2 % |
| IS mm | 20.6 | 95.7 / 3.5 / 0.8, absorbed 1.3 % | 22.1 | 92.2 / 1.8 / 6.0, absorbed 13.3 % |

### Diarization, pooled over the seven meetings

Window 1.5 s, hop 0.75 s, change penalty 3, naming floor 0.45 (a 2.0 s / 1.0 s window gives equivalent results).

| Merge threshold / min cluster | Clean DER | Clean identification | mm DER | mm identification | Speakers found (clean, per meeting; reference 4) |
|---|---|---|---|---|---|
| 0.60 / 60 s | 11.6 | 98.3 / 0.5 / 1.2, absorbed 1.9 % | 23.5 | 84.0 / 7.5 / 8.5, absorbed 19.9 % | 4,4,4,4,4,4,4 |
| **0.65 / 60 s** | **12.0** | **98.0 / 1.0 / 1.0, absorbed 1.5 %** | 21.2 | 86.9 / 8.0 / 5.2, absorbed 11.8 % | 4,5,4,4,4,4,5 |
| 0.70 / 60 s | 12.4 | 95.6 / 3.2 / 1.3, absorbed 1.6 % | 21.4 | 87.1 / 7.7 / 5.2, absorbed 11.7 % | 4,6,4,4,5,4,5 |
| 0.70 / 20 s | 13.3 | 94.4 / 4.8 / 0.8, absorbed 1.3 % | 19.8 | 89.1 / 9.8 / 1.1, absorbed 1.7 % | 5,8,5,4,6,6,8 |

For comparison, per-stretch A ranges from 20.6 to 42.2 % DER, 77–97 % correct and 1–41 % absorbed depending on group
and condition.

By duration (ES, earlier run at merge 0.50), correct share for diarization vs A: under 2 s 79–80 % vs 33–36 %;
2–3 s 92 % vs 76 %; 3–5 s 96 % vs 79 %; 5 s and over 100 % vs 84 %.

Variants that did **not** work:
- Merge threshold 0.40–0.50 collapses two similar voices into one.
- An automatic speaker count from the largest drop in merge similarity is unstable (clean DER 14.6–15.3 %, absorbed
  about 11 %). Average linkage is no more stable than centroid linkage.
- Letting leftover clusters inherit an enrolled name (many-to-one naming) raises absorption to 6.6–35 %.

Cost: for two hours of audio the window embeddings take about two minutes of CPU wall time (2 threads) plus a VAD
pass; clustering, Viterbi and naming take seconds — less than the per-stretch pass.

## Findings

1. **Fewer `?` is not more accuracy.** B+C+D reduces unresolved speech by giving non-enrolled speakers' words to
   enrolled names (9–66 % of their speech). It is dropped.
2. **Short stretches are a limit of per-stretch identification**, not of one recording: below 2 s about two thirds
   stay unresolved or wrong.
3. **Diarize first, name last** removes most speaker confusion on clean audio (pooled DER 12 % vs 20–34 %, absorbed
   non-enrolled speech about 1.5 %), separates the non-enrolled speakers as `Speaker A/B`, and labels short turns
   from their context (about 80 % correct under 2 s vs about a third).
4. **The merge threshold is the weak point.** It is not fully portable: too low merges similar voices, and in the
   degraded `mm` condition three of seven meetings still merge two speakers at ≤ 0.65. Naming must stay one-to-one.

## Recommendation (to port into file transcription)

- Window 1.5 s, hop 0.75 s; centroid-linkage agglomeration stopping at centroid cosine 0.65 (0.60–0.70 acceptable);
  clusters under 60 s of speech folded into the nearest.
- Viterbi smoothing: change penalty 3 per window step (half across a pause over 2 s), two re-estimation rounds,
  minimum run 1 s.
- One-to-one naming, centroid-to-enrolled cosine at least 0.45; unmatched clusters `Speaker A`, `Speaker B`, … by
  speech time.
- Safeguards: warn when the two largest clusters are close; fall back to per-stretch labels when only one speaker is
  found; keep the per-segment score (cluster-to-name cosine and fit to the cluster) visible.
- Live dictation and `listen` stay per-utterance.

Limits: seven meetings in three groups, enrolment from a clean channel of the same recording family, and the
degraded condition still merges voices in some meetings.

## How the numbers were produced

`cmd/speaker-eval` runs the production code (`pipeline.TranscribeFile` with the real labeler, only the recogniser is
replaced by a placeholder) over annotated meetings and scores the segments against the reference. The experiments
listed above that were dropped (the B+C+D variants, the automatic speaker count, many-to-one naming) lived in the
prototype and are not in the tool; their results stay in this document.

1. Get the AMI corpus (CC-BY 4.0, <https://groups.inf.ed.ac.uk/ami/corpus/>). Take the headset mix of a meeting
   (for example `ES2004c`) and convert it to 16 kHz mono 16-bit PCM:
   `ffmpeg -i ES2004c.Mix-Headset.wav -ac 1 -ar 16000 -c:a pcm_s16le ES2004c.wav`.
2. Write the reference segments as an RTTM file `ES2004c.rttm` (`SPEAKER <meeting> 1 <start> <duration> <NA> <NA>
   <speaker> <NA> <NA>`), from the AMI annotations or from the `diarizers-community/ami` copy on Hugging Face.
   Audio and RTTM files stay outside the repository.
3. For the degraded condition make `ES2004c_mm.wav` with
   `ffmpeg -i ES2004c.wav -af "highpass=f=300,lowpass=f=3400,aecho=0.8:0.7:60:0.25,volume=0.5" -ar 16000 -ac 1 ES2004c_mm.wav`.
4. Download the speaker model (`nemo_en_titanet_small.onnx`, release URL in `cmd/gleann-plugin-sound/speakers_onnx.go`) and the Silero VAD
   model, point `ORT_LIB_PATH` at ONNX Runtime and `GLEANN_SILERO_VAD` at the VAD file, then run, with the
   enrolled voices taken from another meeting of the same speakers (`-enrol-meeting`, its two speakers given by their
   RTTM ids) and the others left unenrolled:

   ```bash
   go run -tags onnx ./cmd/speaker-eval ami -dir DIR -enrol-meeting ES2004b -enrol-speakers FEE013,MEE014 \
     -tests ES2004c,ES2004d -model nemo_en_titanet_small.onnx -merge 0.60,0.65,0.70 -min-cluster 60
   ```

   Add `-suffix _mm` for the degraded copies (enrolment keeps using the clean file). The report prints DER (0.25 s
   collar, optimal one-to-one mapping), the share of speech with the right name / unresolved / a wrong name, and how much
   speech of the non-enrolled speakers was absorbed into an enrolled name, per meeting and pooled.
