#!/bin/sh
# Pack our kernel and the board device tree we build (kernel/dts) into a FIT
# boot image. U-Boot reads the device tree both from the FIT and from the
# Rockchip resource image inside it (rk-kernel.dtb), so it goes in both. On
# the RM4PE the resource also holds the boot logo U-Boot shows on the front
# display (logo.bmp, kept by the kernel as logo_kernel.bmp until skvmd draws),
# drawn by skvmd's own screen code (cmd/mklogo). Nothing comes from the stock
# firmware.
# Layout and mkimage flags follow macpit/glkvm-rm1pe-kernel scripts/build-fit.sh
# (GPL-2.0): external payloads at 0x800, header aligned to 0x200.
#   SLOT=a|b scripts/in-container.sh scripts/build-fit.sh [board]
# Output: out/<board>/boot-<slot>.img
set -eu
cd "$(dirname "$0")/.."
BOARD=${1:-rm1pe}
SLOT=${SLOT:-b}
case "$BOARD" in rm1pe) KO=out/kernel-$SLOT ;; *) KO=out/kernel-$BOARD-$SLOT ;; esac
KARCH=arm64 KERNEL=$KO/Image
[ "$BOARD" != rm1 ] || { KARCH=arm; KERNEL=$KO/zImage; }
DTB=$KO/board.dtb
OUT=out/$BOARD/boot-$SLOT.img

for f in "$KERNEL" "$DTB"; do
    [ -f "$f" ] || { echo "missing $f (run BOARD=$BOARD SLOT=$SLOT scripts/kernel-build.sh)" >&2; exit 1; }
done

W=$(mktemp -d)
trap 'rm -rf "$W"' EXIT
cp "$DTB" "$W/fdt"
LOGOS=
if [ "$BOARD" = rm4pe ]; then
    (cd skvmd && GOCACHE=/src/work/gocache GOFLAGS=-mod=vendor GOTOOLCHAIN=local CGO_ENABLED=0 \
        go run ./cmd/mklogo "$W/logo.bmp")
    LOGOS="logo.bmp=$W/logo.bmp logo_kernel.bmp=$W/logo.bmp"
fi
# shellcheck disable=SC2086 # LOGOS is a list of NAME=FILE words
python3 scripts/mkresource.py "$W/resource" rk-kernel.dtb="$DTB" $LOGOS
cp "$KERNEL" "$W/kernel"

cat > "$W/boot.its" <<'ITS'
/dts-v1/;
/ {
    description = "SecureKVM";
    images {
        fdt {
            data = /incbin/("fdt");
            type = "flat_dt"; arch = "arm64"; compression = "none";
            load = <0xffffff00>;
            hash { algo = "sha256"; };
        };
        kernel {
            data = /incbin/("kernel");
            type = "kernel"; arch = "arm64"; os = "linux"; compression = "none";
            entry = <0xffffff01>; load = <0xffffff01>;
            hash { algo = "sha256"; };
        };
        resource {
            data = /incbin/("resource");
            type = "multi"; arch = "arm64"; compression = "none";
            hash { algo = "sha256"; };
        };
    };
    configurations {
        default = "conf";
        conf { rollback-index = <0x00>; fdt = "fdt"; kernel = "kernel"; multi = "resource"; };
    };
};
ITS
sed -i "s/arch = \"arm64\"/arch = \"$KARCH\"/" "$W/boot.its"
(cd "$W" && mkimage -f boot.its -E -p 0x800 -B 0x200 out.img >/dev/null)
fdtget -p "$W/out.img" /images/kernel | grep -q data-position || { echo "payloads not external" >&2; exit 1; }
mkdir -p "out/$BOARD"
cp "$W/out.img" "$OUT"
size=$(stat -c%s "$OUT")
[ "$size" -le $((32 * 1024 * 1024)) ] || { echo "boot image too big" >&2; exit 1; }
echo "$OUT: $size bytes, sha256 $(sha256sum "$OUT" | cut -d' ' -f1)"
