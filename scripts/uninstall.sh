#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-only
#
# Put the stock GL.iNet firmware back on a GL-RM1, GL-RM1PE or GL-RM4PE running
# SecureKVM.
#
#   sh uninstall.sh [options] root@<kvm-address> <stock-source>
#
# (uninstall.sh is in each release folder, and in scripts/ of the repository.)
#
# <stock-source> is either GL's firmware download for the device's model (a
# Rockchip update image, *.img) or a folder made by install.sh --full-backup;
# its model (RK_MODEL in the stock root filesystem) must match the device.
# Options:
#   --keep-settings  leave SecureKVM's settings folder on the device
#                    (by default it is deleted: it holds password hashes,
#                    SSH keys and the TLS key)
#   --yes            don't ask for confirmation
#
# Extra ssh options can be given in INSTALL_SSH_OPTS.
# Needs SSH turned on in SecureKVM (Settings -> Security -> SSH) with your key.
# Writes stock's boot, rootfs and recovery partitions, and oem when the source
# has it, from SecureKVM's spare slot, verifying every write. Never writes
# uboot, misc, factory or media. Stock then starts with its own settings if
# they were kept at install time, otherwise with factory defaults.
set -eu

die() {
	echo "uninstall: $*" >&2
	case "${STAGE:-}" in
	check) echo "uninstall: nothing was changed on the device." >&2 ;;
	writing) echo "uninstall: the device is part-way back to stock and still running SecureKVM from its spare slot;" >&2
		echo "uninstall: don't power it off. Run the uninstaller again to retry." >&2 ;;
	esac
	exit 1
}
say() { printf '%s\n' "$*"; }
sha() { (sha256sum "$1" 2>/dev/null || shasum -a 256 "$1") | cut -d' ' -f1; }

KEEP=0 YES=0
while [ $# -gt 0 ]; do
	case "$1" in
	--keep-settings) KEEP=1 ;;
	--yes) YES=1 ;;
	-h|--help) sed -n '3,25p' "$0"; exit 0 ;;
	-*) die "unknown option $1" ;;
	*) break ;;
	esac
	shift
done
[ $# -eq 2 ] || { sed -n '3,18p' "$0" >&2; exit 2; }
HOST=$1 SRC=$2
ADDR=${HOST#*@}
HERE=$(cd "$(dirname "$0")" && pwd)

TMP=$(mktemp -d)
CTL="$TMP/ssh.ctl"
ssh_close() { ssh -o ControlPath="$CTL" -O exit "$HOST" >/dev/null 2>&1 || true; }
trap 'ssh_close; rm -rf "$TMP"' EXIT
trap 'echo >&2; die interrupted' INT TERM HUP
# One connection is reused: SecureKVM's firewall limits new SSH connections.
SSH="ssh -o BatchMode=yes -o ForwardAgent=no -o ClearAllForwardings=yes -o ConnectTimeout=8 ${INSTALL_SSH_OPTS:-} -o ControlMaster=auto -o ControlPath=$CTL -o ControlPersist=900 -o ServerAliveInterval=10 -o ServerAliveCountMax=6 $HOST"
PARTFN='part() { for u in /sys/class/block/mmcblk0p*/uevent; do grep -qx "PARTNAME=$1" "$u" && { echo /dev/$(sed -n "s/^DEVNAME=//p" "$u"); return 0; }; done; return 1; }'

# ---- stock images ----
STAGE=check
if [ -d "$SRC" ]; then
	(cd "$SRC" && { sha256sum -c --quiet SHA256SUMS 2>/dev/null || shasum -a 256 -c --quiet SHA256SUMS; }) >/dev/null ||
		die "$SRC: files don't match its SHA256SUMS"
	D=$SRC
	say "Stock images from the backup in $SRC"
elif [ -f "$SRC" ]; then
	command -v python3 >/dev/null || die "python3 is needed to read GL's firmware file"
	python3 -I "$HERE/rkfw-list.py" "$SRC" "$TMP/pkg" > "$TMP/pkg.txt" || die "$SRC is not a Rockchip firmware image"
	D=$TMP/pkg
else
	die "$SRC not found"
fi
for f in boot rootfs recovery; do [ -s "$D/$f.img" ] || die "the stock source has no $f image"; done
[ "$(head -c 4 "$D/rootfs.img")" = hsqs ] || die "the stock rootfs image is not a squashfs image"
for f in boot recovery; do
	[ "$(head -c 4 "$D/$f.img" | od -An -tx1 | tr -d ' \n')" = d00dfeed ] || die "the stock $f image is not a boot image"
done
# A backup holds whole partitions; write only what the root filesystem uses.
python3 -c 'import sys' 2>/dev/null && ROOTFS_LEN=$(python3 -I -c '
import struct, sys
b = open(sys.argv[1], "rb").read(48)
print((struct.unpack_from("<Q", b, 40)[0] + 4095) // 4096 * 4096)' "$D/rootfs.img") || ROOTFS_LEN=$(wc -c < "$D/rootfs.img" | tr -d ' ')
OEM=
[ -s "$D/oem.img" ] && OEM=$D/oem.img
# The model the stock firmware is for: one board's stock doesn't run on the other.
command -v python3 >/dev/null || die "python3 is needed to read the stock root filesystem"
python3 -I "$HERE/squashfs-cat.py" "$D/rootfs.img" /etc/version > "$TMP/version" ||
	die "can't read the stock firmware's model"
STOCK_MODEL=$(sed -n "s/^RK_MODEL=//p" "$TMP/version" | head -n1)
case "$STOCK_MODEL" in RM1|RM1PE|RM4PE) ;; *) die "the stock firmware is for an unknown model '$STOCK_MODEL'" ;; esac
[ -f "$SRC" ] && say "GL firmware for the GL-$STOCK_MODEL: $(basename "$SRC")"

# ---- the device ----
info=$($SSH "$PARTFN"'
	sed -n "s/^SECUREKVM_VERSION=/version=/p;s/^SECUREKVM_BOARD=/board=/p" /etc/securekvm-release 2>/dev/null
	sed -n "s/^MODE=/netmode=/p" /data/network.conf 2>/dev/null
	echo "root=$(tr " " "\n" < /proc/cmdline | sed -n -e "s/^skvm\.root=//p" -e "s/^root=\(\/dev\/mmcblk\)/\1/p")"
	for n in boot recovery backup rootfs oem; do echo "part_$n=$(part $n)"; done
') || die "can't reach $HOST over SSH (is SSH turned on in SecureKVM, with your key?)"
get() { echo "$info" | sed -n "s/^$1=//p" | head -n1; }
[ -n "$(get version)" ] || die "the device doesn't run SecureKVM"
for n in boot recovery backup rootfs oem; do [ -n "$(get part_$n)" ] || die "partition $n not found"; done
MODEL=$(get board | tr a-z A-Z)
[ "$MODEL" = "$STOCK_MODEL" ] || die "the device is a GL-${MODEL:-?}, but the stock firmware is for the GL-$STOCK_MODEL"

say ""
say "This will put the stock firmware back on $ADDR, a GL-$MODEL (now SecureKVM $(get version)):"
say "  - stock's boot, root and recovery partitions$( [ -n "$OEM" ] && echo ", and its oem partition") are written"
if [ $KEEP = 1 ]; then say "  - SecureKVM's settings stay on the device"
else say "  - SecureKVM's settings (password hashes, SSH and TLS keys) are deleted"; fi
say "  - virtual-media images and the factory data are kept"
[ "$(get netmode)" = static ] &&
	say "  - stock uses DHCP, so the device may get a different address"
if [ $YES = 0 ]; then
	printf 'Type "uninstall" to go ahead: '
	read -r answer
	[ "$answer" = uninstall ] || die "cancelled"
fi

# ---- into the spare slot ----
if [ "$(get root)" != "$(get part_backup)" ]; then
	say "== Starting SecureKVM's spare slot once"
	$SSH 'nohup skvmd boot-test-slot </dev/null >/dev/null 2>&1 &' || true
	ssh_close
	sleep 20
	end=$(( $(date +%s) + 300 ))
	ok=
	while [ "$(date +%s)" -lt "$end" ]; do
		r=$($SSH "tr ' ' '\\n' < /proc/cmdline | sed -n -e 's/^skvm\.root=//p' -e 's/^root=\(\/dev\/mmcblk\)/\1/p'" 2>/dev/null) && { ok=1; break; }
		sleep 5
	done
	[ -n "$ok" ] || die "the device didn't come back within 5 minutes"
	[ "$r" = "$(get part_backup)" ] || die "the spare slot didn't start (running from '$r')"
fi

put() { # partition-name file [length]
	n=$1 f=$2 len=${3:-$(wc -c < "$2" | tr -d ' ')}
	d=$(get "part_$n")
	[ "$($SSH "grep -c '^$d ' /proc/mounts || true")" = 0 ] || die "$n is in use"
	head -c "$len" "$f" > "$TMP/part.img"
	want=$(sha "$TMP/part.img")
	say "   $n <- $len bytes"
	$SSH "cat > $d && sync" < "$TMP/part.img"
	got=$($SSH "echo 3 > /proc/sys/vm/drop_caches; head -c $len $d | sha256sum" | cut -d' ' -f1)
	rm -f "$TMP/part.img"
	[ "$got" = "$want" ] || die "$n: what was written doesn't read back correctly"
}

STAGE=writing
say "== Writing the stock firmware"
put rootfs "$D/rootfs.img" "$ROOTFS_LEN"
[ -n "$OEM" ] && put oem "$OEM"
put recovery "$D/recovery.img"
put boot "$D/boot.img"
STAGE=done

# Deleting the settings also deletes the SSH keys, so the restart has to be
# in the same connection.
if [ $KEEP = 0 ]; then
	say "== Deleting SecureKVM's settings and restarting into the stock firmware"
	CLEAN='cd /data && rm -rf -- * .[!.]* ..?* 2>/dev/null; sync; [ -z "$(ls -A /data)" ] || echo "   (some files couldn'"'"'t be deleted)"; '
else
	say "== Restarting into the stock firmware"
	CLEAN=
fi
$SSH "$CLEAN"'sync; (sleep 1; reboot) </dev/null >/dev/null 2>&1 &' ||
	die "couldn't restart the device: the stock firmware is written, so restart it yourself (Settings -> System, or power it off and on)"
say ""
# SecureKVM's page goes away, then stock's answers.
sleep 40
end=$(( $(date +%s) + 300 )) up=
while [ "$(date +%s)" -lt "$end" ]; do
	p=$(curl -sk --max-time 5 "https://$ADDR/" 2>/dev/null) && ! echo "$p" | grep -q '<title>SecureKVM' && { up=1; break; }
	sleep 5
done
if [ -n "$up" ]; then say "The stock firmware is back on $ADDR."
elif [ "$(get netmode)" = static ]; then
	say "Stock didn't answer at $ADDR within 6 minutes. It uses DHCP, so look for the device's new"
	say "address in your DHCP server's leases."
else say "Stock didn't answer at $ADDR within 6 minutes; if SecureKVM still answers there, restart the device."; fi
say "Its SSH host key differs from SecureKVM's, so ssh will warn about a changed host key:"
say "remove the old entry with ssh-keygen -R <address>."
say "The spare-slot partition (backup) still holds SecureKVM's root filesystem; stock doesn't use it."
