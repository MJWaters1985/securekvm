#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-only
#
# Check scripts/verity.py against cryptsetup's veritysetup: for images
# whose hash trees have one, two and three levels, the image it writes must
# be the data followed by exactly the tree veritysetup makes, with the same
# root hash, and veritysetup must verify it. Needs veritysetup
# (cryptsetup-bin) and python3; run by CI.
set -eu
cd "$(dirname "$0")/.."
command -v veritysetup >/dev/null || { echo "test-verity: veritysetup not installed" >&2; exit 2; }
W=$(mktemp -d)
trap 'rm -rf "$W"' EXIT
# blocks: 2 (one level), 129 (two), 16385 (three); 5000 blocks plus a
# partial one checks the padding.
for size in $((2 * 4096)) $((129 * 4096)) $((16385 * 4096)) $((5000 * 4096 + 100)); do
	head -c "$size" /dev/urandom > "$W/img"
	cp "$W/img" "$W/data"
	python3 scripts/verity.py "$W/img" > "$W/params"
	DATA_BLOCKS= HASH_START= ROOT_HASH= SALT=
	. "$W/params"
	truncate -s $((DATA_BLOCKS * 4096)) "$W/data"
	rm -f "$W/hash"
	want=$(veritysetup format "$W/data" "$W/hash" --no-superblock --salt="$SALT" \
		--data-blocks="$DATA_BLOCKS" --hash=sha256 --data-block-size=4096 --hash-block-size=4096 |
		sed -n 's/^Root hash:[[:space:]]*//p')
	[ "$want" = "$ROOT_HASH" ] || { echo "test-verity: $size bytes: root hash $ROOT_HASH, veritysetup $want" >&2; exit 1; }
	cat "$W/data" "$W/hash" | cmp -s - "$W/img" || { echo "test-verity: $size bytes: the image differs from veritysetup's" >&2; exit 1; }
	veritysetup verify "$W/img" "$W/img" "$ROOT_HASH" --no-superblock --salt="$SALT" \
		--data-blocks="$DATA_BLOCKS" --hash-offset=$((HASH_START * 4096)) >/dev/null ||
		{ echo "test-verity: $size bytes: veritysetup verify failed" >&2; exit 1; }
	echo "ok  $size bytes ($DATA_BLOCKS blocks)"
done
