// TinyASR language packs (https://github.com/dkaraush/tinyasr) behind the protocol of main.c, modes "offline" and
// "stream" (one language, text while the speaker talks).
//
// The model is a directory of packs (tinyasr-tr-az.tzf.gz, tinyasr-en-ru-uk.tzf.gz, ...) with the two files they need
// next to them: silero_vad.onnx and tinylid.bin (each plain or .gz). It may also be one pack of such a directory. A
// request goes to the pack that has its language; without a language, the one that is heard among all packs decides.
// The languages of a pack are read from its file name; a pack is loaded when it is first needed.

#include "helper.h"

#ifndef WITH_TINYASR

int is_tinyasr(const char * path) { (void) path; return 0; }
int tinyasr_caps(const char * path) { (void) path; return 1; }
int tinyasr_serve(const char * path, const char * lang) { (void) path; (void) lang; return 1; }
int tinyasr_stream(const char * path, const char * lang) { (void) path; (void) lang; return 1; }

#else

#include "tinyasr.h"
#include "tinylid.h"

#include <ctype.h>
#include <dirent.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <strings.h>
#include <sys/stat.h>
#include <unistd.h>
#include <zlib.h>

enum {
    MAX_PACKS  = 64,
    MAX_LANGS  = 12,
    MAX_LOADED = 3,             // packs in memory at once, some 120 MB each
    THREADS    = 4,             // the library gets no faster with more on most machines
    LID_AUDIO  = 60 * 16000,    // the language is told from the first 30 s of speech
    MAX_FILE   = 512 << 20,     // what a file may unpack to: a damaged one must not fill the memory
};

// A recording is in none of the installed languages when the probability of all others together is this high. Measured
// on clean recordings without a pack for their language: 0.96 or more, but for one Arabic recording at 0.91; on 146
// Turkish ones with the pack, 100 of them in babble, noise or room echo: 0.88 at most. A noisy recording without a pack
// can stay below it: refusing one that a pack has is worse.
static const float MISSING = 0.90f;

struct pack {
    char             path[4096];
    char             langs[MAX_LANGS][4];
    int              n_langs;
    tinyasr_models * m;         // NULL until needed
    unsigned long    used;
};

struct bytes { uint8_t * p; size_t n; };

static struct {
    char           dir[4096];
    const char *   only;        // the one pack to serve, NULL: all of dir
    struct pack    packs[MAX_PACKS];
    int            n;
    struct bytes   vad;
    TinylidModel * lid;
    unsigned long  clock;
    char           err[512];
} g;

static int ends_with(const char * s, const char * end) {
    size_t a = strlen(s), b = strlen(end);
    return a >= b && strcasecmp(s + a - b, end) == 0;
}

static int is_pack(const char * name) { return ends_with(name, ".tzf") || ends_with(name, ".tzf.gz"); }

int is_tinyasr(const char * path) {
    struct stat st;
    return is_pack(path) || (stat(path, &st) == 0 && S_ISDIR(st.st_mode));
}

// read_file returns a file's content, unpacked when it is gzipped (zlib passes a plain file through).
static struct bytes read_file(const char * path) {
    struct bytes out = { NULL, 0 };
    gzFile f = gzopen(path, "rb");
    if (!f) return out;
    size_t cap = 0;
    for (;;) {
        if (out.n == cap) {
            cap = cap ? cap * 2 : 1 << 20;
            uint8_t * p = cap <= MAX_FILE ? realloc(out.p, cap) : NULL;
            if (!p) break;
            out.p = p;
        }
        int got = gzread(f, out.p + out.n, (unsigned) (cap - out.n));
        if (got > 0) { out.n += (size_t) got; continue; }
        int bad = 0;
        gzerror(f, &bad);
        gzclose(f);
        if (got == 0 && bad == Z_OK && out.n > 0) return out;
        free(out.p);
        return (struct bytes) { NULL, 0 };
    }
    gzclose(f);
    free(out.p);
    return (struct bytes) { NULL, 0 };
}

// read_beside reads dir/name or dir/name.gz.
static struct bytes read_beside(const char * name) {
    char path[4400];
    snprintf(path, sizeof path, "%s/%s", g.dir, name);
    if (access(path, R_OK) != 0) snprintf(path, sizeof path, "%s/%s.gz", g.dir, name);
    return read_file(path);
}

// parse_langs reads "tinyasr-en-ru-uk.tzf.gz" into its codes; 0 when the name is not of that form.
static int parse_langs(const char * name, struct pack * p) {
    if (strncasecmp(name, "tinyasr-", 8) == 0) name += 8;
    p->n_langs = 0;
    while (p->n_langs < MAX_LANGS) {
        int l = 0;
        char * code = p->langs[p->n_langs];
        while (isalpha((unsigned char) name[l]) && l < 4) { if (l < 3) code[l] = (char) tolower((unsigned char) name[l]); ++l; }
        if (l < 2 || l > 3) return 0;
        code[l] = 0;
        p->n_langs++;
        if (name[l] == '.') return 1;
        if (name[l] != '-') return 0;
        name += l + 1;
    }
    return 0;
}

static int by_path(const void * a, const void * b) { return strcmp(((const struct pack *) a)->path, ((const struct pack *) b)->path); }

// scan lists the packs of the directory; those already listed keep their place and what they have loaded.
static void scan(void) {
    DIR * d = opendir(g.dir);
    if (!d) return;
    int before = g.n;
    for (struct dirent * e; (e = readdir(d)) != NULL && g.n < MAX_PACKS;) {
        if (!is_pack(e->d_name) || (g.only && strcmp(e->d_name, g.only) != 0)) continue;
        struct pack p = { .m = NULL };
        if (!parse_langs(e->d_name, &p)) {
            fprintf(stderr, "tinyasr: %s left out: its name does not say its languages\n", e->d_name);
            continue;
        }
        snprintf(p.path, sizeof p.path, "%.3800s/%.255s", g.dir, e->d_name);
        int known = 0;
        for (int i = 0; i < g.n && !known; ++i) known = strcmp(g.packs[i].path, p.path) == 0;
        if (!known) g.packs[g.n++] = p;
    }
    closedir(d);
    if (before == 0) qsort(g.packs, (size_t) g.n, sizeof g.packs[0], by_path);
}

static int open_dir(const char * path) {
    struct stat st;
    snprintf(g.dir, sizeof g.dir, "%s", path);
    if (stat(path, &st) != 0) { fprintf(stderr, "tinyasr: %s: not found\n", path); return 0; }
    if (!S_ISDIR(st.st_mode)) {
        char * slash = strrchr(g.dir, '/');
        g.only = strrchr(path, '/') ? strrchr(path, '/') + 1 : path;
        if (slash) *slash = 0; else strcpy(g.dir, ".");
    }
    scan();
    if (g.n == 0) fprintf(stderr, "tinyasr: no language pack in %s\n", g.dir);
    return g.n > 0;
}

// same_language compares the plain languages of two codes ("pt-BR" and "pt").
static int same_language(const char * asked, const char * code) {
    size_t n = strcspn(asked, "-_");
    return strlen(code) == n && strncasecmp(asked, code, n) == 0;
}

// find returns the pack for a language. Several packs carry English next to their own language: en-ru-uk is the one
// upstream measured it with. Otherwise the pack with the fewest languages (fa rather than en-fa).
static struct pack * find(const char * lang) {
    struct pack * best = NULL;
    for (int i = 0; i < g.n; ++i) {
        struct pack * p = &g.packs[i];
        for (int k = 0; k < p->n_langs; ++k) {
            if (!same_language(lang, p->langs[k])) continue;
            if (strcmp(p->langs[k], "en") == 0 && p->n_langs == 3 && strcmp(p->langs[1], "ru") == 0) return p;
            if (!best || p->n_langs < best->n_langs) best = p;
        }
    }
    return best;
}

static int load(struct pack * p) {
    p->used = ++g.clock;
    if (p->m) return 1;
    for (;;) { // room for this one: the pack not used for longest goes
        struct pack * oldest = NULL;
        int loaded = 0;
        for (int i = 0; i < g.n; ++i) {
            if (!g.packs[i].m) continue;
            loaded++;
            if (!oldest || g.packs[i].used < oldest->used) oldest = &g.packs[i];
        }
        if (loaded < MAX_LOADED) break;
        tinyasr_free(oldest->m);
        oldest->m = NULL;
    }
    struct bytes b = read_file(p->path);
    if (!b.p) { snprintf(g.err, sizeof g.err, "cannot read the language pack %.300s", p->path); return 0; }
    char err[256] = "";
    p->m = tinyasr_load(b.p, b.n, g.vad.p, g.vad.n, err, sizeof err);
    free(b.p);
    if (!p->m) { snprintf(g.err, sizeof g.err, "language pack %.200s: %s", p->path, err); return 0; }
    tinyasr_set_threads(p->m, THREADS);
    return 1;
}

// missing returns the language spoken in pcm when none of those listed is, else NULL.
static const char * missing(const float * pcm, uint32_t n, const char * list) {
    uint32_t     langs  = tinylid_num_languages(g.lid);
    const char * heard  = NULL;
    float *      speech = malloc(n * sizeof *speech);
    float *      all    = malloc(langs * sizeof *all);
    float *      among  = malloc(langs * sizeof *among);
    int64_t      len    = speech ? tinylid_speech(g.lid, pcm, n, speech) : 0;
    if (all && among && len > 0 && tinylid_predict_parallel(g.lid, speech, (size_t) len, 16000, 1, all) == 0 &&
        tinylid_restrict(g.lid, all, list, among) == 0) {
        float other = 0, best = 0;
        for (uint32_t i = 0; i < langs; ++i) {
            const char * l = tinylid_language(g.lid, i);
            if (strcmp(l, "other") == 0) { other = among[i]; continue; }
            if (strcmp(l, "nospeech") != 0 && all[i] > best) { best = all[i]; heard = l; }
        }
        if (other < MISSING) heard = NULL;
    }
    free(speech);
    free(all);
    free(among);
    return heard;
}

// hear returns the language spoken in pcm among those of all packs; the first pack's without speech. *none is set to
// the language when it is in no pack.
static const char * hear(const float * pcm, uint32_t n, const char ** none) {
    static char lang[32];
    float p = 1;
    char list[MAX_PACKS * MAX_LANGS * 4] = "";
    size_t at = 0;
    for (int i = 0; i < g.n; ++i)
        for (int k = 0; k < g.packs[i].n_langs; ++k) at += (size_t) snprintf(list + at, sizeof list - at, at ? ",%s" : "%s", g.packs[i].langs[k]);
    if (n > LID_AUDIO) n = LID_AUDIO;
    if (tinylid_detect(g.lid, pcm, n, list, lang, sizeof lang, &p) != 1) return g.packs[0].langs[0];
    if (p < 0.5f) *none = missing(pcm, n, list); // surely in one of them otherwise
    return lang;
}

int tinyasr_caps(const char * path) {
    if (!open_dir(path)) return 1;
    fputs("{\"caps\":true,\"proto\":2,\"arch\":\"tinyasr\",\"streaming\":false,\"live\":true,\"detect\":true,\"max_audio_ms\":0,\"languages\":[", stdout);
    int n = 0;
    for (int i = 0; i < g.n; ++i)
        for (int k = 0; k < g.packs[i].n_langs; ++k) {
            int again = 0;
            for (int j = 0; j < i && !again; ++j)
                for (int l = 0; l < g.packs[j].n_langs && !again; ++l) again = strcmp(g.packs[j].langs[l], g.packs[i].langs[k]) == 0;
            if (again) continue;
            if (n++) putchar(',');
            json_str(g.packs[i].langs[k]);
        }
    fputs("]}\n", stdout);
    fflush(stdout);
    return 0;
}

// pack_code is lang as the loaded pack writes it: a pack may name variants ("uz-Latn"), which a plain "uz" selects; a
// region form ("tr-TR") selects none, so only its language is passed on.
static void pack_code(const struct pack * p, const char * lang, char code[32]) {
    int exact = 0;
    for (uint32_t i = 0; i < tinyasr_lang_count(p->m) && !exact; ++i) exact = strcasecmp(tinyasr_lang(p->m, i), lang) == 0;
    snprintf(code, 32, "%.*s", exact ? 31 : (int) strcspn(lang, "-_"), lang);
}

// transcribe answers one request. "pieces" are the library's own results, one JSON array of timed words per stretch of
// speech ([{"text":"..","start":s,"end":s,"join":bool},..]); the caller joins the words. "missing" names the language
// heard when no pack has it: the words are then what the closest pack made of it.
static void transcribe(const float * pcm, uint32_t n, const char * lang) {
    const char * none = NULL;
    if (!lang) lang = hear(pcm, n, &none);
    if (none) { // its pack may have been added since
        int before = g.n;
        scan();
        if (g.n > before) { none = NULL; lang = hear(pcm, n, &none); }
    }
    struct pack * p = find(lang);
    if (!p) { scan(); p = find(lang); } // a pack that was added since
    if (!p) {
        snprintf(g.err, sizeof g.err, "no language pack for \"%.20s\"", lang);
        reply_error(g.err);
        return;
    }
    if (!load(p)) { reply_error(g.err); return; }
    char code[32];
    pack_code(p, lang, code);
    char err[256] = "";
    tinyasr_file * f = tinyasr_file_new(p->m, code, 0, err, sizeof err);
    if (!f) { reply_error(err); return; }
    tinyasr_file_push(f, pcm, n);
    tinyasr_file_finish(f);
    fputs("{\"text\":\"\",\"pieces\":[", stdout);
    int k = 0;
    for (const char * piece; (piece = tinyasr_file_next(f)) != NULL; ) { if (k++) putchar(','); fputs(piece, stdout); }
    putchar(']');
    if (k) { fputs(",\"language\":", stdout); json_str(tinyasr_file_lang(f)); }
    if (none) { fputs(",\"missing\":", stdout); json_str(none); }
    fputs("}\n", stdout);
    fflush(stdout);
    tinyasr_file_free(f);
}

int tinyasr_serve(const char * path, const char * lang) {
    if (!open_dir(path)) return 1;
    g.vad = read_beside("silero_vad.onnx");
    if (!g.vad.p) { fprintf(stderr, "tinyasr: silero_vad.onnx.gz is missing in %s\n", g.dir); return 1; }
    struct bytes b = read_beside("tinylid.bin");
    if (b.p) g.lid = tinylid_load(b.p, b.n);
    free(b.p);
    if (!g.lid) { fprintf(stderr, "tinyasr: tinylid.bin.gz is missing or damaged in %s\n", g.dir); return 1; }
    tinylid_set_vad(g.lid, g.vad.p, g.vad.n);
    tinylid_set_threads(g.lid, THREADS);
    // A pack is opened before "ready", so that a damaged file is reported at the start.
    struct pack * first = lang ? find(lang) : NULL;
    if (!load(first ? first : &g.packs[0])) { fprintf(stderr, "tinyasr: %s\n", g.err); return 1; }
    fputs("{\"ready\":true,\"mode\":\"offline\",\"proto\":2}\n", stdout);
    fflush(stdout);
    int op;
    while ((op = getchar()) != EOF && op != 'Q') {
        if (op == 'T' || op == 'U') {
            char     call_lang[64];
            uint32_t n;
            float *  pcm;
            if (!read_request(op, call_lang, sizeof call_lang, &n, &pcm)) break;
            transcribe(pcm, n, op == 'U' ? lang_or_null(call_lang) : lang);
            free(pcm);
        } else if (op != '\n') {
            reply_error("unknown opcode");
        }
    }
    return 0;
}

// tinyasr_stream serves one live session in one language. The answers carry the library's own events,
// {"events":[{"type":"commit","words":[..]},{"type":"partial","open":[..],"tail":[..]},..]}: committed words are final,
// a partial replaces the one before it. Every utterance is a library session of its own.
int tinyasr_stream(const char * path, const char * lang) {
    if (!lang) { fputs("tinyasr: a live session needs a language\n", stderr); return 1; }
    if (!open_dir(path)) return 1;
    g.vad = read_beside("silero_vad.onnx");
    if (!g.vad.p) { fprintf(stderr, "tinyasr: silero_vad.onnx.gz is missing in %s\n", g.dir); return 1; }
    struct pack * p = find(lang);
    if (!p) { fprintf(stderr, "tinyasr: no language pack for \"%.20s\"\n", lang); return 1; }
    if (!load(p)) { fprintf(stderr, "tinyasr: %s\n", g.err); return 1; }
    char code[32], err[256] = "";
    pack_code(p, lang, code);
    fputs("{\"ready\":true,\"mode\":\"stream\",\"proto\":2}\n", stdout);
    fflush(stdout);
    tinyasr_session * s = NULL;
    int op;
    while ((op = getchar()) != EOF && op != 'Q') {
        if (op == 'A') {
            char     none[1];
            uint32_t n;
            float *  pcm;
            if (!read_request(op, none, sizeof none, &n, &pcm)) break;
            if (!s) s = tinyasr_session_new(p->m, code, NULL, 0, 0, err, sizeof err);
            if (s) { printf("{\"events\":%s}\n", tinyasr_session_push(s, pcm, n)); fflush(stdout); }
            else reply_error(err);
            free(pcm);
        } else if (op == 'F') {
            printf("{\"events\":%s,\"final\":true}\n", s ? tinyasr_session_finish(s) : "[]");
            fflush(stdout);
            tinyasr_session_free(s);
            s = NULL;
        } else if (op == 'R') {
            tinyasr_session_free(s);
            s = NULL;
            fputs("{\"ok\":true}\n", stdout);
            fflush(stdout);
        } else if (op != '\n') {
            reply_error("unknown opcode");
        }
    }
    tinyasr_session_free(s);
    return 0;
}

#endif
