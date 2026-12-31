// What main.c and tinyasr.c share.
#ifndef GLEANN_ASR_HELPER_H
#define GLEANN_ASR_HELPER_H

#include <stddef.h>
#include <stdint.h>

void json_str(const char * s);
void reply_error(const char * msg);
// lang_or_null: a language a library should be told, NULL for "", "auto" and "none".
const char * lang_or_null(const char * lang);
// read_request reads what follows an 'A', 'T' or 'U': the language ('U' only, else "") and the audio, which the
// caller frees. 0 when the input ended.
int read_request(int op, char * lang, size_t lang_len, uint32_t * n, float ** pcm);

// is_tinyasr: path is a TinyASR language pack or a directory of them (0 in a build without TinyASR).
int is_tinyasr(const char * path);
int tinyasr_caps(const char * path);
int tinyasr_serve(const char * path, const char * lang);
int tinyasr_stream(const char * path, const char * lang);

#endif
