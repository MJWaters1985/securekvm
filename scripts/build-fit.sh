#!/bin/sh
# Pack our kernel into a FIT boot image, taking the device tree and the Rockchip
# resource blob from the owner's own stock boot partition (device/boot-stock.img,
# saved by scripts/backup-device.sh). Nothing proprietary is redistributed.
# Layout and mkimage flags follow macpit/glkvm-rm1pe-kernel scripts/build-fit.sh
# (GPL-2.0): external payloads at 0x800, header aligned to 0x200.
#   SLOT=a|b scripts/in-container.sh scripts/build-fit.sh [board]
# Output: out/<board>/boot-<slot>.img
set -eu
cd "$(dirname "$0")/.."
BOARD=${1:-rm1pe}
STOCK=device/boot-stock.img
SLOT=${SLOT:-b}
KERNEL=out/kernel-$SLOT/Image
OUT=out/$BOARD/boot-$SLOT.img

[ -f "$STOCK" ] || { echo "missing $STOCK (run scripts/backup-device.sh)" >&2; exit 1; }
[ -f "$KERNEL" ] || { echo "missing $KERNEL (run scripts/kernel-build.sh)" >&2; exit 1; }

W=$(mktemp -d)
trap 'rm -rf "$W"' EXIT
get() { fdtget -t x "$STOCK" "/images/$1" "$2" | tr -d ' \n'; }
for part in fdt resource; do
    pos=$((0x$(get "$part" data-position)))
    len=$((0x$(get "$part" data-size)))
    [ "$len" -gt 0 ] || { echo "$part: empty" >&2; exit 1; }
    dd if="$STOCK" of="$W/$part" bs=1 skip="$pos" count="$len" status=none
done
cp "$KERNEL" "$W/kernel"

cat > "$W/boot.its" <<'ITS'
/dts-v1/;
/ {
    description = "securekvm";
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
(cd "$W" && mkimage -f boot.its -E -p 0x800 -B 0x200 out.img >/dev/null)
fdtget -p "$W/out.img" /images/kernel | grep -q data-position || { echo "payloads not external" >&2; exit 1; }
mkdir -p "out/$BOARD"
cp "$W/out.img" "$OUT"
size=$(stat -c%s "$OUT")
[ "$size" -le $((32 * 1024 * 1024)) ] || { echo "boot image too big" >&2; exit 1; }
echo "$OUT: $size bytes, sha256 $(sha256sum "$OUT" | cut -d' ' -f1)"
