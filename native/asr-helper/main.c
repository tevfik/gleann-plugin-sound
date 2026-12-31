// gleann-asr-helper: a small sidecar around transcribe.cpp (https://github.com/handy-computer/transcribe.cpp) and
// TinyASR (tinyasr.c).
//
// It runs every local model of gleann-plugin-sound. It is a separate process so
// that the plugin links no model runtime, a crash in a model does not take the
// plugin down, and stopping the process gives all of a model's memory back.
//
//   gleann-asr-helper stream  <model.gguf> <language> [att_right]   cache-aware streaming (Nemotron)
//   gleann-asr-helper stream  <TinyASR packs> <language>             the same with TinyASR; its caps say "live":true
//   gleann-asr-helper offline <model.gguf> <language>               whole-utterance transcription (Whisper, Qwen3-ASR, ...)
//                                                                   (or a directory of TinyASR language packs)
//   gleann-asr-helper vad     <model.gguf>                          voice activity detection (Silero VAD)
//   gleann-asr-helper caps    <model.gguf>                          what the model can do, as one JSON line, then exit:
//                                                                   {"caps":true,"proto":2,"arch":"..","streaming":bool,
//                                                                    "detect":bool,"max_audio_ms":N,"languages":["tr",..]}
//
// The first line of stream and offline is {"ready":true,"mode":"..","proto":2}. proto 2 added caps, 'U' and the
// "language" of an offline reply; a caller that sees no proto must not send 'U'.
//
// Requests arrive on stdin as 1 opcode byte; replies are one JSON line each on stdout.
//
//   'A' u32 n, n x int16 LE   stream: feed PCM        -> {"text":"<utterance so far>","committed":"..","tentative":"..","ms":N}
//   'F'                       stream: finalize+reset  -> {"text":"<final utterance>","committed":"..","tentative":"","ms":N,"final":true}
//                             TinyASR answers 'A' and 'F' with {"events":[..]} instead (tinyasr.c)
//   'R'                       stream: discard utterance and start a new one -> {"ok":true}
//   'T' u32 n, n x int16 LE   offline: transcribe     -> {"text":"..","language":"<the model's own guess, if it made one>"}
//                                                        plus "cut":"truncated"|"repetition" when the decode stopped
//                                                        early (out of room, or repeating itself): the text is what
//                                                        it had until then
//                                                        TinyASR: "text" is empty and "pieces" has the timed words
//                                                        (tinyasr.c); plus "missing":"<language>" when no language was
//                                                        given and the one heard is in no installed pack
//   'U' u8 l, l bytes, u32 n, n x int16 LE   offline: transcribe in the language given ("" or "auto": the model decides)
//   'V' u32 n, n x int16 LE   vad: feed PCM           -> {"probs":[p,..]} one speech probability per finished frame
//                                                        (512 samples); samples short of a frame wait for the next call
//   'R'                       vad: forget the audio heard so far -> {"ok":true}
//   'Q'                       quit
//
// PCM is 16 kHz mono. Errors are reported as {"error":".."}; the process keeps running.

#include "helper.h"

#include "transcribe.h"
#include "transcribe/parakeet.h"
#include "transcribe/vad.h"
#include "transcribe/whisper.h"

#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#if defined(__linux__) || defined(__APPLE__)
#include <sys/mman.h>
#endif

void json_str(const char * s) {
    putchar('"');
    for (; s && *s; ++s) {
        unsigned char c = (unsigned char) *s;
        if (c == '"' || c == '\\') { putchar('\\'); putchar(c); }
        else if (c == '\n') fputs("\\n", stdout);
        else if (c == '\r') fputs("\\r", stdout);
        else if (c == '\t') fputs("\\t", stdout);
        else if (c < 0x20) printf("\\u%04x", c);
        else putchar(c);
    }
    putchar('"');
}

void reply_error(const char * msg) {
    fputs("{\"error\":", stdout); json_str(msg); fputs("}\n", stdout); fflush(stdout);
}

static int read_exact(void * buf, size_t n) { return fread(buf, 1, n, stdin) == n; }

static float * read_pcm(uint32_t n) {
    int16_t * raw = (int16_t *) malloc((size_t) n * sizeof(int16_t));
    float *   out = (float *) malloc((size_t) n * sizeof(float));
    if (!raw || !out || !read_exact(raw, (size_t) n * sizeof(int16_t))) { free(raw); free(out); return NULL; }
    for (uint32_t i = 0; i < n; ++i) out[i] = (float) raw[i] / 32768.0f;
    free(raw);
    return out;
}

int read_request(int op, char * lang, size_t lang_len, uint32_t * n, float ** pcm) {
    uint8_t l = 0;
    if (op == 'U' && (!read_exact(&l, 1) || l >= lang_len || !read_exact(lang, l))) return 0;
    lang[l] = 0;
    if (!read_exact(n, 4)) return 0;
    if ((*pcm = read_pcm(*n)) == NULL) { reply_error("short read"); return 0; }
    return 1;
}

static void reply_stream(struct transcribe_session * s, long long ms, int final_) {
    // "text" is the cumulative raw hypothesis; "committed"/"tentative" are the
    // library's own append-only split of it (committed never changes once sent).
    const char * text = transcribe_full_text(s);
    struct transcribe_stream_text t;
    transcribe_stream_text_init(&t);
    const char * committed = "", * tentative = "";
    if (transcribe_stream_get_text(s, &t) == TRANSCRIBE_OK) {
        if (t.committed_text) committed = t.committed_text;
        if (t.tentative_text) tentative = t.tentative_text;
    }
    fputs("{\"text\":", stdout); json_str(text ? text : "");
    fputs(",\"committed\":", stdout); json_str(committed);
    fputs(",\"tentative\":", stdout); json_str(tentative);
    printf(",\"ms\":%lld%s}\n", ms, final_ ? ",\"final\":true" : "");
    fflush(stdout);
}

const char * lang_or_null(const char * lang) {
    return (lang && *lang && strcmp(lang, "auto") != 0 && strcmp(lang, "none") != 0) ? lang : NULL;
}

// caps prints what the model can do. The plugin asks before it decides how to drive a model.
static int print_caps(const char * path) {
    struct transcribe_model * m = NULL;
    transcribe_status st = transcribe_model_load_file(path, NULL, &m);
    if (st != TRANSCRIBE_OK) { fprintf(stderr, "open %s: %s\n", path, transcribe_status_string(st)); return 1; }
    struct transcribe_capabilities c;
    transcribe_capabilities_init(&c);
    st = transcribe_model_get_capabilities(m, &c);
    if (st != TRANSCRIBE_OK) { fprintf(stderr, "capabilities: %s\n", transcribe_status_string(st)); transcribe_model_free(m); return 1; }
    fputs("{\"caps\":true,\"proto\":2,\"arch\":", stdout); json_str(transcribe_model_arch_string(m));
    printf(",\"streaming\":%s,\"detect\":%s,\"max_audio_ms\":%lld,\"languages\":[",
           c.supports_streaming ? "true" : "false", c.supports_language_detect ? "true" : "false", (long long) c.max_audio_ms);
    for (int i = 0; i < c.n_languages; ++i) { if (i) putchar(','); json_str(c.languages[i]); }
    fputs("]}\n", stdout);
    fflush(stdout);
    transcribe_model_free(m);
    return 0;
}

// vad serves a voice activity model: the caller feeds audio as it comes and gets the speech probability of every
// frame that became complete.
static int run_vad(const char * path) {
    struct transcribe_model * m = NULL;
    transcribe_status st = transcribe_model_load_file(path, NULL, &m);
    if (st != TRANSCRIBE_OK) { fprintf(stderr, "open %s: %s\n", path, transcribe_status_string(st)); return 1; }
    struct transcribe_vad_session * v = NULL;
    st = transcribe_vad_session_init(m, NULL, &v);
    if (st != TRANSCRIBE_OK) { fprintf(stderr, "vad %s: %s\n", path, transcribe_status_string(st)); transcribe_model_free(m); return 1; }
    fputs("{\"ready\":true,\"mode\":\"vad\",\"proto\":2}\n", stdout);
    fflush(stdout);
    int op;
    while ((op = getchar()) != EOF && op != 'Q') {
        if (op == 'V') {
            uint32_t n = 0;
            if (!read_exact(&n, 4)) break;
            float * pcm = read_pcm(n);
            if (!pcm) { reply_error("short read"); break; }
            st = transcribe_vad_stream_feed(v, pcm, (int) n);
            free(pcm);
            struct transcribe_vad_result r;
            transcribe_vad_result_init(&r);
            if (st == TRANSCRIBE_OK) st = transcribe_vad_get_result(v, &r);
            if (st != TRANSCRIBE_OK) { reply_error(transcribe_status_string(st)); continue; }
            const float * probs = transcribe_vad_probs(v);
            fputs("{\"probs\":[", stdout);
            for (int i = 0; i < r.n_probs; ++i) printf(i ? ",%.4f" : "%.4f", probs[i]);
            fputs("]}\n", stdout);
            fflush(stdout);
        } else if (op == 'R') {
            transcribe_vad_stream_reset(v);
            fputs("{\"ok\":true}\n", stdout);
            fflush(stdout);
        } else if (op != '\n') {
            reply_error("unknown opcode");
        }
    }
    transcribe_vad_session_free(v);
    transcribe_model_free(m);
    return 0;
}

static int begin_stream(struct transcribe_session * s, const char * lang, int att_right) {
    struct transcribe_run_params rp;
    transcribe_run_params_init(&rp);
    rp.timestamps = TRANSCRIBE_TIMESTAMPS_AUTO;
    rp.language = lang_or_null(lang);
    struct transcribe_stream_params sp;
    transcribe_stream_params_init(&sp);
    struct transcribe_parakeet_stream_ext ext;
    transcribe_parakeet_stream_ext_init(&ext);
    if (att_right >= 0) { ext.att_context_right = att_right; sp.family = &ext.ext; }
    return transcribe_stream_begin(s, &rp, &sp);
}

// The release this helper was built for; "dev" for a build from the source tree.
// gleann-plugin-sound replaces a release build that is not its own version and
// leaves a "dev" build alone.
#ifndef HELPER_VERSION
#define HELPER_VERSION "dev"
#endif

int main(int argc, char ** argv) {
    if (argc == 2 && strcmp(argv[1], "version") == 0) { puts(HELPER_VERSION); return 0; }
    if (argc == 3 && strcmp(argv[1], "caps") == 0) return is_tinyasr(argv[2]) ? tinyasr_caps(argv[2]) : print_caps(argv[2]);
    if (argc >= 3 && strcmp(argv[1], "vad") == 0) return run_vad(argv[2]);
    if (argc < 4) { fprintf(stderr, "usage: %s stream|offline model.gguf language [att_right]\n       %s caps|vad model.gguf\n       %s version\n", argv[0], argv[0], argv[0]); return 2; }
    const int stream_mode = strcmp(argv[1], "stream") == 0;
    const char * lang = argv[3];
    if (is_tinyasr(argv[2])) {
        return stream_mode ? tinyasr_stream(argv[2], lang_or_null(lang)) : tinyasr_serve(argv[2], lang_or_null(lang));
    }
    const int att_right = argc > 4 ? atoi(argv[4]) : -1;

    struct transcribe_session * s = NULL;
    transcribe_status st = transcribe_open(argv[2], NULL, NULL, &s);
    if (st != TRANSCRIBE_OK) { fprintf(stderr, "open %s: %s\n", argv[2], transcribe_status_string(st)); return 1; }
    if (stream_mode && (st = begin_stream(s, lang, att_right)) != TRANSCRIBE_OK) {
        fprintf(stderr, "stream_begin: %s\n", transcribe_status_string(st)); return 1;
    }
#if defined(__linux__) || defined(__APPLE__)
    const char * mlock_env = getenv("GLEANN_SOUND_MLOCK");
    if (mlock_env && (strcmp(mlock_env, "1") == 0 || strcmp(mlock_env, "true") == 0)) {
        if (mlockall(MCL_CURRENT | MCL_FUTURE) != 0) {
            perror("gleann-asr-helper: mlockall (check RLIMIT_MEMLOCK)");
        }
    }
#endif
    // Whisper draws words at random where it is unsure. A fixed seed gives the same recording the same text each time.
    struct transcribe_whisper_run_ext whisper;
    transcribe_whisper_run_ext_init(&whisper);
    whisper.seed = 1;
    const bool is_whisper = !stream_mode &&
        transcribe_model_accepts_ext_kind(transcribe_get_model(s), TRANSCRIBE_EXT_SLOT_RUN, whisper.ext.kind);

    printf("{\"ready\":true,\"mode\":\"%s\",\"proto\":2}\n", stream_mode ? "stream" : "offline");
    fflush(stdout);

    long long fed_ms = 0;
    int op;
    while ((op = getchar()) != EOF && op != 'Q') {
        if (op == 'A' || op == 'T' || op == 'U') {
            char     call_lang[64];
            uint32_t n;
            float *  pcm;
            if (!read_request(op, call_lang, sizeof call_lang, &n, &pcm)) break;
            if (op == 'A' && stream_mode) {
                struct transcribe_stream_update upd;
                transcribe_stream_update_init(&upd);
                st = transcribe_stream_feed(s, pcm, (int) n, &upd);
                if (st != TRANSCRIBE_OK) reply_error(transcribe_status_string(st));
                else { fed_ms += (long long) n * 1000 / 16000; reply_stream(s, fed_ms, 0); }
            } else if (op != 'A' && !stream_mode) {
                struct transcribe_run_params rp;
                transcribe_run_params_init(&rp);
                rp.timestamps = TRANSCRIBE_TIMESTAMPS_AUTO;
                rp.language = lang_or_null(op == 'U' ? call_lang : lang);
                if (is_whisper) rp.family = &whisper.ext;
                st = transcribe_run(s, pcm, (int) n, &rp);
                // A decode that ran out of room or began to repeat itself stops early and keeps what it had (the
                // repeats dropped): that is a result, not a failure. One such piece must not cost a whole recording.
                const char * cut = st == TRANSCRIBE_ERR_OUTPUT_TRUNCATED ? "truncated" : st == TRANSCRIBE_ERR_OUTPUT_REPETITION ? "repetition" : NULL;
                if (st != TRANSCRIBE_OK && !cut) reply_error(transcribe_status_string(st));
                else {
                    const char * heard = transcribe_detected_language(s);
                    fputs("{\"text\":", stdout); json_str(transcribe_full_text(s));
                    if (heard && *heard) { fputs(",\"language\":", stdout); json_str(heard); }
                    if (cut) { fputs(",\"cut\":", stdout); json_str(cut); }
                    fputs("}\n", stdout); fflush(stdout);
                }
            } else reply_error("opcode does not match mode");
            free(pcm);
        } else if (op == 'F' && stream_mode) {
            struct transcribe_stream_update fin;
            transcribe_stream_update_init(&fin);
            st = transcribe_stream_finalize(s, &fin);
            if (st != TRANSCRIBE_OK) reply_error(transcribe_status_string(st));
            else reply_stream(s, fed_ms, 1);
            transcribe_stream_reset(s);
            if ((st = begin_stream(s, lang, att_right)) != TRANSCRIBE_OK) { reply_error(transcribe_status_string(st)); break; }
            fed_ms = 0;
        } else if (op == 'R' && stream_mode) {
            transcribe_stream_reset(s);
            st = begin_stream(s, lang, att_right);
            fed_ms = 0;
            if (st != TRANSCRIBE_OK) reply_error(transcribe_status_string(st));
            else { fputs("{\"ok\":true}\n", stdout); fflush(stdout); }
        } else if (op != '\n') {
            reply_error("unknown opcode");
        }
    }
    transcribe_session_free(s);
    return 0;
}
