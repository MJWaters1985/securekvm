// SPDX-License-Identifier: GPL-2.0-only
/*
 * HDMI audio: the bridge sends I2S to the SoC's SAI (the bridge is the clock
 * master). The PCM is opened non-blocking and polled, so a source without
 * audio (no I2S clock) just times out instead of blocking the caller.
 *
 * Capture uses mmap access. On the RV1126B vendor kernel (stock firmware
 * too), read() access (SNDRV_PCM_IOCTL_READI_FRAMES) returns one period
 * over and over once the ring has more than two periods: the copy out of
 * the DMA buffer sees stale data. The mmap'd buffer is always current;
 * stock firmware captures the same way.
 */
#include "audio.h"

#include <errno.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include <opus/opus.h>
#include <tinyalsa/pcm.h>

#define RATE 48000
#define CHANNELS 2
#define FRAME 960 /* 20 ms */
#define MAXPKT 4000

struct skvm_audio {
	struct pcm *pcm;
	OpusEncoder *enc;
	int16_t pcmbuf[FRAME * CHANNELS];
	int have; /* frames already in pcmbuf */
	uint8_t out[MAXPKT];
	char err[256];
};

static void set_err(char *buf, int len, const char *fmt, ...)
{
	va_list ap;

	if (!buf || len <= 0)
		return;
	va_start(ap, fmt);
	vsnprintf(buf, (size_t)len, fmt, ap);
	va_end(ap);
}

skvm_audio *skvm_audio_open(unsigned int card, unsigned int device, int bitrate_bps,
			    char *errbuf, int errlen)
{
	struct pcm_config cfg = {
		.channels = CHANNELS,
		.rate = RATE,
		.period_size = FRAME,
		.period_count = 4,
		.format = PCM_FORMAT_S16_LE,
	};
	skvm_audio *a;
	int e;

	a = calloc(1, sizeof(*a));
	if (!a) {
		set_err(errbuf, errlen, "out of memory");
		return NULL;
	}
	a->pcm = pcm_open(card, device, PCM_IN | PCM_MMAP | PCM_NONBLOCK, &cfg);
	if (!a->pcm || !pcm_is_ready(a->pcm)) {
		set_err(errbuf, errlen, "open audio capture: %s", a->pcm ? pcm_get_error(a->pcm) : "failed");
		skvm_audio_close(a);
		return NULL;
	}
	a->enc = opus_encoder_create(RATE, CHANNELS, OPUS_APPLICATION_AUDIO, &e);
	if (!a->enc || e != OPUS_OK) {
		set_err(errbuf, errlen, "opus encoder: %s", opus_strerror(e));
		skvm_audio_close(a);
		return NULL;
	}
	opus_encoder_ctl(a->enc, OPUS_SET_BITRATE(bitrate_bps));
	opus_encoder_ctl(a->enc, OPUS_SET_INBAND_FEC(1));
	opus_encoder_ctl(a->enc, OPUS_SET_PACKET_LOSS_PERC(5));
	/* tinyalsa 2.0 leaves the PCM in SETUP: prepare it before starting. */
	if (pcm_prepare(a->pcm) < 0 || pcm_start(a->pcm) < 0) {
		set_err(errbuf, errlen, "start audio capture: %s", pcm_get_error(a->pcm));
		skvm_audio_close(a);
		return NULL;
	}
	return a;
}

/* Recovers from an overrun (the reader fell behind): drop what was buffered
 * and restart, rather than reopening the device. */
static int recover(skvm_audio *a)
{
	a->have = 0;
	return pcm_prepare(a->pcm) < 0 || pcm_start(a->pcm) < 0 ? -1 : 0;
}

int skvm_audio_next(skvm_audio *a, int timeout_ms, const uint8_t **data, int *len)
{
	while (a->have < FRAME) {
		int r = pcm_wait(a->pcm, timeout_ms);

		if (r == 0)
			return 1;
		/* Go preempts threads with signals (SIGURG), which interrupts
		 * poll(); tinyalsa passes that up as -EINTR. Just wait again. */
		if (r == -EINTR)
			continue;
		if (r == -EPIPE || r == -ESTRPIPE) {
			if (recover(a) == 0)
				continue;
		}
		if (r < 0) {
			snprintf(a->err, sizeof(a->err), "audio wait: %s", strerror(-r));
			return -1;
		}
		/* tinyalsa 2.0 returns -1 with errno set (EAGAIN: nothing ready yet). */
		r = pcm_readi(a->pcm, a->pcmbuf + a->have * CHANNELS, (unsigned int)(FRAME - a->have));
		if (r < 0) {
			if (errno == EAGAIN || errno == EINTR)
				continue;
			if ((errno == EPIPE || errno == ESTRPIPE) && recover(a) == 0)
				continue;
			snprintf(a->err, sizeof(a->err), "audio read: %s", strerror(errno));
			return -1;
		}
		a->have += r;
	}
	a->have = 0;
	*len = opus_encode(a->enc, a->pcmbuf, FRAME, a->out, MAXPKT);
	if (*len < 0) {
		snprintf(a->err, sizeof(a->err), "opus: %s", opus_strerror(*len));
		return -1;
	}
	*data = a->out;
	return 0;
}

const char *skvm_audio_error(skvm_audio *a) { return a->err; }

void skvm_audio_close(skvm_audio *a)
{
	if (!a)
		return;
	if (a->pcm)
		pcm_close(a->pcm);
	if (a->enc)
		opus_encoder_destroy(a->enc);
	free(a);
}
