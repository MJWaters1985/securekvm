#!/bin/sh
# A/B slot management over SSH, for a device running SecureKVM or stock.
#
#   Slot A (installed): FIT on 'boot' (U-Boot's default), root on 'rootfs'.
#   Slot B (test):      FIT on 'recovery' (booted once with the "recovery"
#                       reboot reason), root on 'backup'.
#
#   scripts/slot.sh status  <host>
#   scripts/slot.sh write   <host> <partition> <file>     write + verify
#   scripts/slot.sh copy    <host> <from-part> <to-part>  on-device copy + verify
#   scripts/slot.sh test-b  <host>                        boot slot B once
#   scripts/slot.sh install-b <host> <boot-b.img> <rootfs.squashfs>
#   scripts/slot.sh install-a <host> <boot-a.img> <rootfs.squashfs>
#   scripts/slot.sh restore-stock <host> <backup-dir>     put GL stock back
#   scripts/slot.sh update <host> <bundle.skvm>          automatic update from a signed
#                       bundle (make-bundle.sh): the device verifies it, checks the
#                       new version in slot B and installs it to A itself, or
#                       falls back to A
#   scripts/slot.sh update <host> <dir>                  the same, unsigned, for
#                       development: dir has boot-a.img, boot-b.img,
#                       rootfs.squashfs and version (out/rm1pe or a release folder)
#
# This script only ever writes boot, recovery, backup and rootfs (and, for
# update, /data/update); uboot, misc, media and factory are never touched
# here. During an automatic update the device itself sets and clears the
# bootloader switch in misc (see skvm-update). Every write is
# checked by reading it back. <host> is user@host; extra ssh options can be
# given in SLOT_SSH_OPTS.
#
# Workflow for a new build: install-b, test-b (a power cycle returns to A),
# and only when it works, install-a with the slot-A FIT of the same build.
set -eu
cd "$(dirname "$0")/.."

die() { echo "slot.sh: $*" >&2; exit 1; }
[ $# -ge 2 ] || { sed -n '2,31p' "$0" >&2; exit 2; }
CMD=$1 HOST=$2
shift 2
# set -e stops on a failed command without a word (an SSH connection that
# drops, say): say so.
trap 'rc=$?; [ $rc = 0 ] || echo "slot.sh: $CMD stopped (exit $rc): a command failed or the connection to $HOST dropped; check the device before retrying" >&2' EXIT
SSH="ssh -o BatchMode=yes -o ForwardAgent=no -o ServerAliveInterval=5 -o ServerAliveCountMax=3 ${SLOT_SSH_OPTS:-} $HOST"
sha() { (sha256sum "$1" 2>/dev/null || shasum -a 256 "$1") | cut -d' ' -f1; }

# Partition name -> /dev node, via sysfs (works without /dev/block/by-name).
dev() {
	case "$1" in boot|recovery|backup|rootfs) ;; *) die "refusing to touch partition '$1'" ;; esac
	d=$($SSH "for p in /sys/class/block/mmcblk0p*; do grep -qx 'PARTNAME=$1' \$p/uevent && echo /dev/\${p##*/}; done; true")
	[ -n "$d" ] || die "partition $1 not found"
	echo "$d"
}
psize() { $SSH "echo \$((\$(cat /sys/class/block/${1#/dev/}/size) * 512))"; }

write() { # part file
	d=$(dev "$1")
	[ -f "$2" ] || die "missing $2"
	n=$(wc -c < "$2" | tr -d ' ')
	[ "$n" -le "$(psize "$d")" ] || die "$2 is larger than $1"
	mounted=$($SSH "grep -c '^$d ' /proc/mounts || true")
	[ "$mounted" = 0 ] || die "$1 ($d) is mounted (running from it?)"
	want=$(sha "$2")
	echo "== $1 ($d) <- $2 ($n bytes)"
	$SSH "cat > $d && sync" < "$2"
	got=$($SSH "head -c $n $d | sha256sum" | cut -d' ' -f1)
	[ "$got" = "$want" ] || die "$1: verify failed ($got != $want)"
	echo "   verified $want"
}

copy() { # from to
	f=$(dev "$1") t=$(dev "$2")
	mounted=$($SSH "grep -c '^$t ' /proc/mounts || true")
	[ "$mounted" = 0 ] || die "$2 ($t) is mounted"
	[ "$(psize "$f")" -le "$(psize "$t")" ] || die "$1 is larger than $2"
	echo "== $2 ($t) <- $1 ($f)"
	$SSH "dd if=$f of=$t bs=1M conv=fsync 2>/dev/null && sync"
	n=$(psize "$f")
	a=$($SSH "head -c $n $f | sha256sum" | cut -d' ' -f1)
	b=$($SSH "head -c $n $t | sha256sum" | cut -d' ' -f1)
	[ "$a" = "$b" ] || die "$2: verify failed"
	echo "   verified $a"
}

running_root() { $SSH "tr ' ' '\n' < /proc/cmdline | sed -n -e 's/^skvm\.root=//p' -e 's/^root=\(\/dev\/mmcblk\)/\1/p'"; }

case "$CMD" in
status)
	v=$($SSH 'grep -h VERSION /etc/securekvm-release 2>/dev/null || head -1 /etc/version 2>/dev/null' | tr '\n' ' ')
	echo "running: root=$(running_root) $v"
	for p in boot recovery backup rootfs; do
		d=$(dev "$p"); echo "$p $d $($SSH "sha256sum $d" | cut -d' ' -f1)"
	done ;;
write)
	[ $# -eq 2 ] || die "write <host> <partition> <file>"
	write "$1" "$2" ;;
copy)
	[ $# -eq 2 ] || die "copy <host> <from> <to>"
	copy "$1" "$2" ;;
test-b)
	if $SSH 'command -v skvmd >/dev/null && skvmd 2>&1 | grep -q boot-test-slot'; then
		$SSH 'nohup skvmd boot-test-slot >/dev/null 2>&1 &' || true
	else
		scripts/test-boot.sh "$HOST"
	fi
	echo "booting slot B once; a power cycle returns to slot A" ;;
install-b)
	[ $# -eq 2 ] || die "install-b <host> <boot-b.img> <rootfs.squashfs>"
	[ "$(running_root)" != "$(dev backup)" ] || die "running from slot B; boot slot A first"
	write backup "$2"
	write recovery "$1" ;;
install-a)
	[ $# -eq 2 ] || die "install-a <host> <boot-a.img> <rootfs.squashfs>"
	[ "$(running_root)" != "$(dev rootfs)" ] || die "running from slot A; boot slot B first"
	write rootfs "$2"
	write boot "$1" ;;
update)
	[ $# -eq 1 ] || die "update <host> <bundle.skvm | dir>"
	D=$1
	if [ -f "$D" ]; then # a signed bundle: the device checks it (skvmd update)
		[ "$(running_root)" = "$(dev rootfs)" ] || die "the device must be running slot A"
		echo "== /data/upload.skvm <- $D ($(wc -c < "$D" | tr -d ' ') bytes)"
		$SSH 'umask 077; cat > /data/upload.skvm && sync' < "$D"
		[ "$($SSH 'sha256sum /data/upload.skvm' | cut -d' ' -f1)" = "$(sha "$D")" ] || die "upload corrupted"
		$SSH 'skvmd update install /data/upload.skvm; rc=$?; rm -f /data/upload.skvm; exit $rc' || die "the device refused or failed to install it"
		echo "follow it with: scripts/slot.sh status $HOST, or the audit log"
		exit 0
	fi
	# A build folder, unsigned: development only (needs root over SSH).
	for f in boot-a.img boot-b.img rootfs.squashfs version; do [ -s "$D/$f" ] || die "$D/$f missing"; done
	v=$(head -n1 "$D/version")
	echo "$v" | grep -qE '^[A-Za-z0-9._+-]+$' || die "bad version '$v'"
	[ "$(running_root)" = "$(dev rootfs)" ] || die "the device must be running slot A"
	$SSH 'test -x /usr/sbin/skvm-update' || die "the installed version has no skvm-update; use install-b/install-a once"
	write backup "$D/rootfs.squashfs"
	write recovery "$D/boot-b.img"
	echo "== /data/update/boot-a.img <- $D/boot-a.img"
	$SSH 'umask 077; rm -rf /data/update; mkdir -p /data/update; cat > /data/update/boot-a.img && sync' < "$D/boot-a.img"
	[ "$($SSH 'sha256sum /data/update/boot-a.img' | cut -d' ' -f1)" = "$(sha "$D/boot-a.img")" ] || die "upload of boot-a.img corrupted"
	size=$(wc -c < "$D/rootfs.squashfs" | tr -d ' ')
	$SSH "skvm-update stage '$v' $size $(sha "$D/rootfs.squashfs")" || die "staging failed"
	echo "staged $v: the device restarts into slot B, checks itself, and installs to slot A or falls back."
	echo "follow it with: scripts/slot.sh status $HOST, or the audit log" ;;
restore-stock)
	[ $# -eq 1 ] || die "restore-stock <host> <backup-dir>"
	B=$1
	(cd "$B" && (sha256sum -c SHA256SUMS 2>/dev/null || shasum -a 256 -c SHA256SUMS)) >/dev/null ||
		die "$B: backup checksums do not match"
	[ "$(running_root)" != "$(dev rootfs)" ] || die "running from slot A; boot slot B first"
	write rootfs "$B/rootfs.img"
	write boot "$B/boot.img"
	echo "stock restored on boot+rootfs; the next normal boot starts GL firmware" ;;
*)
	die "unknown command $CMD" ;;
esac
