/* SPDX-License-Identifier: GPL-2.0-only
 *
 * HDMI audio capture (ALSA PCM via tinyalsa) + Opus encode for skvmd.
 * 48 kHz stereo S16, 20 ms frames. Not thread-safe: one thread per handle.
 */
#ifndef SKVM_AUDIO_H
#define SKVM_AUDIO_H

#include <stdint.h>

typedef struct skvm_audio skvm_audio;

/* Returns NULL on failure with a message in errbuf. */
skvm_audio *skvm_audio_open(unsigned int card, unsigned int device, int bitrate_bps,
                            char *errbuf, int errlen);

/* Waits up to timeout_ms for 20 ms of audio and encodes it. Returns 0 with
 * data and len set to one Opus packet (valid until the next call), 1 if no
 * audio arrived in time (no HDMI audio clock), -1 on error. */
int skvm_audio_next(skvm_audio *a, int timeout_ms, const uint8_t **data, int *len);

const char *skvm_audio_error(skvm_audio *a);
void skvm_audio_close(skvm_audio *a);

#endif
