/* SPDX-License-Identifier: GPL-2.0-only
 *
 * Capture (V4L2) + hardware H.264 encode (Rockchip MPP) for skvmd.
 * One handle = one capture device feeding one encoder. Not thread-safe:
 * call all functions for a handle from a single thread.
 */
#ifndef SKVM_MEDIA_H
#define SKVM_MEDIA_H

#include <stddef.h>
#include <stdint.h>

typedef struct skvm_media skvm_media;

/* Returns NULL on failure with a message in errbuf. */
skvm_media *skvm_media_open(const char *dev, int width, int height, int fps,
                            int bitrate_bps, char *errbuf, int errlen);

/* Waits up to timeout_ms for the next captured frame and encodes it.
 * Returns 0 with *data/*len set to one H.264 access unit (Annex B, valid until
 * the next call), 1 if no frame arrived in time (e.g. no HDMI signal), and -1
 * on error (see skvm_media_error). If force_idr is non-zero the frame is
 * encoded as an IDR with SPS/PPS. *keyframe is set for IDR frames. */
int skvm_media_next(skvm_media *m, int timeout_ms, int force_idr,
                    const uint8_t **data, size_t *len, int *keyframe);

const char *skvm_media_error(skvm_media *m);

/* Reads the HDMI input timings from the bridge's V4L2 subdev. Returns 0 with
 * the active size, the frame rate in millihertz and whether the signal is
 * interlaced, or -1 with a message in errbuf (no signal, bad timings). */
int skvm_query_input(const char *subdev, int *width, int *height, int *fps_mhz,
                     int *interlaced, char *errbuf, int errlen);

/* Set the RV1126 ISP and its main path to the input's size (RM1). */
int skvm_isp_setup(const char *isp, const char *bridge, const char *video, int width,
		   int height, char *errbuf, int errlen);
void skvm_media_close(skvm_media *m);

#endif
