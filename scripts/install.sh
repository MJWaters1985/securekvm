#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-only
#
# Install SecureKVM on a GL.iNet GL-RM1, GL-RM1PE or GL-RM4PE running the stock
# firmware, over SSH.
#
#   sh install.sh [options] root@<kvm-address> <bundle.skvm | release-dir>
#
# (install.sh is in each release folder, and in scripts/ of the repository.)
#
# <bundle.skvm> is a signed update bundle: its signature and signing
# certificate are checked on this computer first, against the SecureKVM root
# certificate (update-roots/), with verify-bundle.sh; needs openssl.
# <release-dir> holds boot-a.img, boot-b.img, rootfs.squashfs and SHA256SUMS,
# and securekvm-release naming the board it was built for (release-dir.sh);
# it is only checked against SHA256SUMS.
# Options:
#   --remove-stock     also wipe the stock firmware's settings and vendor files
#                      (the oem partition and stock's files on userdata)
#   --full-backup DIR  first copy every partition except media to DIR on this
#                      computer, checksum-verified (about 2.3 GB)
#   --ssh-key FILE     leave SSH on, accepting this public key; otherwise SSH
#                      is off after installing, as on every new device
#   --any-stock        install over a stock firmware version that isn't in
#                      stock-firmware.txt (its bootloader can't be checked)
#   --reset-settings   a SecureKVM settings folder from an earlier install is
#                      moved aside (kept as securekvm.old-<time>) instead of
#                      stopping the install
#   --yes              don't ask for confirmation
#
# What it does:
#   1. Checks the device: a stock RM1, RM1PE or RM4PE, matching the release, with
#      the expected partition layout, a stock version
#      listed in stock-firmware.txt, and a uboot partition identical to GL's
#      image of that version.
#   2. Writes SecureKVM to the spare slot (recovery + backup partitions) and
#      boots it once. Stock is untouched: a power cycle returns to it.
#   3. Checks SecureKVM came up, then from there writes it over stock (boot +
#      rootfs). From here on the device starts SecureKVM.
#   4. With --remove-stock, wipes stock's settings and vendor files.
#   5. Reboots and waits for the first-run setup page.
# It never writes uboot, misc, factory or media. Every write is read back and
# compared. To go back to stock: uninstall.sh (next to this script).
#
# Extra ssh options for reaching stock (a known_hosts file, a key) can be
# given in INSTALL_SSH_OPTS. The device is reached as root over SSH. Stock asks for its root password (or
# uses your key); once SecureKVM runs, a one-time key made for this install
# is used and removed at the end.
set -eu

die() {
	echo "install: $*" >&2
	case "${STAGE:-}" in
	stock)
		echo "install: nothing was changed on the device." >&2
		# The one-time key was never put on the device: remove it.
		if [ -n "${KEYDIR:-}" ]; then
			rm -rf "$KEYDIR"
			rmdir "$HOME/.securekvm-install" 2>/dev/null || true
		fi ;;
	slot-b) echo "install: the stock firmware is untouched; a power cycle starts it." >&2 ;;
	boot-b|slot-a)
		echo "install: the device now starts SecureKVM from the spare slot by default; stock is (partly) replaced." >&2
		echo "install: reach it with: ssh -i $KEYDIR/id root@$ADDR" >&2
		echo "install: and finish with scripts/slot.sh install-a from the SecureKVM repository (docs/ARCHITECTURE.md), or ask for help with the log above." >&2 ;;
	esac
	exit 1
}
say() { printf '%s\n' "$*"; }
sha() { (sha256sum "$1" 2>/dev/null || shasum -a 256 "$1") | cut -d' ' -f1; }

REMOVE_STOCK=0 BACKUP_DIR= SSH_KEY= RESET=0 YES=0 ANY_STOCK=0
while [ $# -gt 0 ]; do
	case "$1" in
	--remove-stock) REMOVE_STOCK=1 ;;
	--full-backup) BACKUP_DIR=${2:?--full-backup DIR}; shift ;;
	--ssh-key) SSH_KEY=${2:?--ssh-key FILE}; shift ;;
	--any-stock) ANY_STOCK=1 ;;
	--reset-settings) RESET=1 ;;
	--yes) YES=1 ;;
	-h|--help) sed -n '3,48p' "$0"; exit 0 ;;
	-*) die "unknown option $1" ;;
	*) break ;;
	esac
	shift
done
[ $# -eq 2 ] || { sed -n '3,29p' "$0" >&2; exit 2; }
HOST=$1 REL=$2
ADDR=${HOST#*@}
for c in ssh ssh-keygen curl; do command -v $c >/dev/null || die "$c is needed on this computer"; done
# Known stock versions and their bootloaders (next to this script, in
# scripts/ and in a release folder).
KNOWN=$(dirname "$0")/stock-firmware.txt
[ -f "$KNOWN" ] || die "$KNOWN is missing"

TMP=$(mktemp -d)
CTL="$TMP/stock.ctl"
SKVM_CTL="$TMP/skvm.ctl"
# The one-time key is kept until the install finishes, so a failed install
# can still be reached over SSH: $KEYDIR/id.
KEYDIR="$HOME/.securekvm-install/$ADDR"
skvm_close() { ssh -o ControlPath="$SKVM_CTL" -O exit "$HOST" >/dev/null 2>&1 || true; }
cleanup() {
	ssh -o ControlPath="$CTL" -O exit "$HOST" >/dev/null 2>&1 || true
	skvm_close
	rm -rf "$TMP"
}
trap cleanup EXIT
# Ctrl-C or a closed terminal stops the install like any failure: die says
# what state the device is in (and removes the unused one-time key).
trap 'echo >&2; die interrupted' INT TERM HUP

# A signed update bundle (.skvm) instead of a release folder: check its
# signature, signing certificate and images here first (verify-bundle.sh,
# next to this script), then install the images it holds.
if [ -f "$REL" ]; then
	VERIFY=$(dirname "$0")/verify-bundle.sh
	[ -f "$VERIFY" ] || die "$VERIFY is missing"
	command -v openssl >/dev/null || die "openssl is needed on this computer to check $REL"
	say "Checking the signed bundle $REL:"
	sh "$VERIFY" --extract "$TMP/release" "$REL" || die "$REL failed its checks; nothing was changed"
	REL=$TMP/release
fi

# ---- release files ----
for f in boot-a.img boot-b.img rootfs.squashfs SHA256SUMS; do
	[ -f "$REL/$f" ] || die "$REL/$f is missing"
done
(cd "$REL" && { sha256sum -c --quiet SHA256SUMS 2>/dev/null || shasum -a 256 -c --quiet SHA256SUMS; }) >/dev/null ||
	die "$REL: files don't match SHA256SUMS"
for f in boot-a.img boot-b.img rootfs.squashfs; do
	grep -q " \*\{0,1\}$f\$" "$REL/SHA256SUMS" || die "SHA256SUMS doesn't list $f"
done
[ "$(head -c 4 "$REL/rootfs.squashfs")" = hsqs ] || die "rootfs.squashfs is not a squashfs image"
# The board the release is for; releases from before the RM4PE have no
# securekvm-release and are for the RM1PE.
BOARD=rm1pe
if [ -f "$REL/securekvm-release" ]; then
	grep -q " \*\{0,1\}securekvm-release\$" "$REL/SHA256SUMS" || die "SHA256SUMS doesn't list securekvm-release"
	BOARD=$(sed -n "s/^SECUREKVM_BOARD=//p" "$REL/securekvm-release")
fi
ROOTFS_MIB=1024 # stock's rootfs partition
case "$BOARD" in
rm1) MODEL=RM1 ROOTFS_MIB=256 ;;
rm1pe) MODEL=RM1PE ;;
rm4pe) MODEL=RM4PE ;;
*) die "$REL is for an unknown board '$BOARD'" ;;
esac
if [ -n "$SSH_KEY" ]; then
	[ -f "$SSH_KEY" ] || die "$SSH_KEY not found"
	[ "$(grep -c . "$SSH_KEY")" = 1 ] && grep -qE '^(ssh-ed25519|ecdsa-sha2-nistp(256|384|521)|sk-ssh-ed25519@openssh.com|sk-ecdsa-sha2-nistp256@openssh.com|ssh-rsa) [A-Za-z0-9+/=]+( [^[:cntrl:]]*)?$' "$SSH_KEY" ||
		die "$SSH_KEY must hold one SSH public key (no options)"
	ssh-keygen -l -f "$SSH_KEY" >/dev/null 2>&1 || die "$SSH_KEY is not a valid public key"
fi


# Stock: your own known_hosts, one connection reused (one password prompt).
STOCK="ssh ${INSTALL_SSH_OPTS:-} -o ControlMaster=auto -o ControlPath=$CTL -o ControlPersist=900 -o ForwardAgent=no -o ForwardX11=no -o ClearAllForwardings=yes $HOST"
# SecureKVM: a one-time login key, and a host key made on the device before
# SecureKVM first starts (with stock's dropbearkey) and pinned here, so the
# installer knows it is talking to the system it just wrote. One connection is
# reused here too: SecureKVM's firewall limits new SSH connections.
mkdir -p "$KEYDIR" && chmod 700 "$KEYDIR"
rm -f "$KEYDIR/id" "$KEYDIR/id.pub" "$KEYDIR/known_hosts"
: > "$KEYDIR/known_hosts"
ssh-keygen -q -t ed25519 -N '' -C securekvm-install -f "$KEYDIR/id"
skvm() {
	ssh -o BatchMode=yes -o IdentitiesOnly=yes -i "$KEYDIR/id" -o UserKnownHostsFile="$KEYDIR/known_hosts" \
		-o StrictHostKeyChecking=yes -o HostKeyAlias=securekvm-install -o HostKeyAlgorithms=ssh-ed25519 -o ForwardAgent=no \
		-o ClearAllForwardings=yes -o ConnectTimeout=8 -o ControlMaster=auto -o ControlPath="$SKVM_CTL" \
		-o ControlPersist=900 -o ServerAliveInterval=10 -o ServerAliveCountMax=6 "root@$ADDR" "$@"
}
SKVM=skvm

# Shell function sent with remote commands: partition name -> /dev node.
PARTFN='part() { for u in /sys/class/block/mmcblk0p*/uevent; do grep -qx "PARTNAME=$1" "$u" && { echo /dev/$(sed -n "s/^DEVNAME=//p" "$u"); return 0; }; done; return 1; }'

# ---- 1. check the device ----
STAGE=stock
say "== Checking the device"
info=$($STOCK "$PARTFN"'
	[ -e /etc/securekvm-release ] && echo running=securekvm
	sed -n "s/^RK_MODEL=/model=/p;s/^RK_VERSION=/version=/p" /etc/version 2>/dev/null
	command -v python3 >/dev/null && echo python3=yes
	command -v dropbearkey >/dev/null && echo dropbearkey=yes
	for n in uboot misc boot recovery backup rootfs oem userdata factory media; do
		d=$(part $n) || { echo "part_$n=missing"; continue; }
		echo "part_$n=$d $(( $(cat /sys/class/block/${d#/dev/}/size) / 2048 ))"
	done
	echo "recovery_magic=$(head -c 4 $(part recovery) | od -An -tx1 | tr -d " \n")"
	echo "backup_magic=$(head -c 4 $(part backup) | od -An -tx1 | tr -d " \n")"
	echo "uboot_sha=$(sha256sum $(part uboot) | cut -d" " -f1)"
	s=$(cat /sys/class/block/$(basename $(part uboot))/start)
	echo "loader_sha=$(dd if=/dev/mmcblk0 bs=512 skip=64 count=$((s - 64)) 2>/dev/null | sha256sum | cut -d" " -f1)"
	echo "root=$(tr " " "\n" < /proc/cmdline | sed -n "s/^root=//p")"
	echo "mac=$(cat /sys/class/net/eth0/address 2>/dev/null)"
	echo "ipv4=$(ip -4 -o addr show eth0 2>/dev/null | awk "{ split(\$4, a, \"/\"); print a[1]; exit }")"
	ud=$(part userdata) && echo "userdata_mnt=$(awk -v d=$ud "\$1 == d { print \$2; exit }" /proc/mounts)"
') || die "can't reach $HOST over SSH"
get() { echo "$info" | sed -n "s/^$1=//p" | head -n1; }
[ "$(get running)" != securekvm ] || die "the device already runs SecureKVM; update it from its web page (Settings -> System -> Firmware update) with a signed .skvm bundle"
case "$(get model)" in
"$MODEL") ;;
RM1|RM1PE|RM4PE) die "this release is for the GL-$MODEL; the device is a GL-$(get model)" ;;
*) die "not a GL-$MODEL running the stock firmware (model '$(get model)')" ;;
esac
[ "$(get python3)" = yes ] || die "the stock firmware has no python3 (needed to start the spare slot once)"
[ "$(get dropbearkey)" = yes ] || die "the stock firmware has no dropbearkey (needed to make SecureKVM's SSH host key)"
for want in "uboot 4" "misc 4" "boot 32" "recovery 32" "backup 32" "rootfs $ROOTFS_MIB" "oem 192" "userdata 1024" "factory 1"; do
	n=${want% *} mib=${want#* }
	got=$(get "part_$n")
	[ "${got#* }" = "$mib" ] || die "unexpected partition layout: $n is '${got:-missing}', expected $mib MiB"
done
[ "$(get part_media)" != missing ] || die "no media partition"
dev() { get "part_$1" | cut -d' ' -f1; }
case "$(get root)" in "$(dev rootfs)"|/dev/mmcblk0p6|PARTUUID=*) ;; *) die "stock is running from an unexpected root ($(get root))" ;; esac
[ "$(get recovery_magic)" = d00dfeed ] || die "the recovery partition doesn't hold a boot image; refusing to overwrite unknown data"
case "$(get backup_magic)" in 00000000|68737173) ;; *) die "the backup partition holds unknown data" ;; esac
MAC=$(get mac | tr A-F a-f)
# Stock's IPv4 address: where to look for the device by its MAC address if
# it comes back elsewhere (ADDR may be a name).
NETADDR=$(get ipv4)
UD=$(get userdata_mnt)
[ -n "$UD" ] || die "stock's userdata partition is not mounted"
# uninstall.sh leaves the folder itself, empty: only files in it count.
if $STOCK "[ -n \"\$(ls -A '$UD/securekvm' 2>/dev/null)\" ]"; then
	[ $RESET = 1 ] || die "$UD/securekvm holds settings from an earlier SecureKVM install; use --reset-settings to move them aside"
fi
say "   GL-$MODEL, stock firmware $(get version), partition layout as expected"
# The bootloader: GL's uboot partition is rewritten by every stock update, so
# it must be byte for byte GL's image of the running version. The loader
# before it (DDR init and SPL) is written at the factory, never by updates,
# and differs between production batches, so it is only shown.
VER=$(get version)
want_uboot=$(awk -F'|' -v m="$MODEL" -v v="$VER" '!/^#/ && $1 == m && $2 == v { print $3; exit }' "$KNOWN")
if [ -n "$want_uboot" ]; then
	[ "$(get uboot_sha)" = "$want_uboot" ] ||
		die "the uboot partition doesn't match GL's $VER image: this device's bootloader has been changed. Don't install SecureKVM on it: SecureKVM keeps the bootloader it finds, so treat the device as compromised"
	say "   bootloader (uboot partition) identical to GL's $VER image"
elif [ $ANY_STOCK = 1 ]; then
	say "   warning: stock firmware '$VER' is not in stock-firmware.txt, so its bootloader can't be checked (--any-stock)"
	say "   uboot partition sha256 $(get uboot_sha)"
else
	die "stock firmware '$VER' is not one this installer knows ($(awk -F'|' -v m="$MODEL" '!/^#/ && $1 == m { printf "%s%s", s, $2; s = ", " }' "$KNOWN")), so its bootloader can't be checked. Use --any-stock to install anyway"
fi
say "   factory loader sha256 $(get loader_sha) (not checked: it differs between production batches)"

# ---- confirmation ----
say ""
say "This will replace the stock firmware on $ADDR with SecureKVM:"
say "  - SecureKVM is written to the spare slot and started once; stock stays untouched until it checks out"
say "  - then SecureKVM is written over stock's boot and root partitions"
if [ $REMOVE_STOCK = 1 ]; then
	say "  - stock's settings and vendor files are wiped (oem partition, stock files on userdata)"
else
	say "  - stock's settings and vendor files are left on the device"
fi
[ -n "$BACKUP_DIR" ] && say "  - first, every partition except media is copied to $BACKUP_DIR"
say "  - virtual-media images and the factory data (MAC address, serial) are kept"
say "  - SSH will be $( [ -n "$SSH_KEY" ] && echo "on, for the key in $SSH_KEY" || echo off)"
say "To return to stock later: uninstall.sh (next to install.sh) with GL's firmware download."
if [ $YES = 0 ]; then
	printf 'Type "install" to go ahead: '
	read -r answer
	[ "$answer" = install ] || die "cancelled"
fi

# ---- optional full backup ----
if [ -n "$BACKUP_DIR" ]; then
	say "== Backing up to $BACKUP_DIR"
	mkdir -p "$BACKUP_DIR"
	[ -z "$(ls -A "$BACKUP_DIR")" ] || die "$BACKUP_DIR is not empty"
	$STOCK sync
	for n in uboot misc boot recovery backup rootfs oem userdata factory; do
		d=$(dev $n)
		remote=$($STOCK "sha256sum $d" | cut -d' ' -f1)
		$STOCK "cat $d" > "$BACKUP_DIR/$n.img"
		[ "$(sha "$BACKUP_DIR/$n.img")" = "$remote" ] || die "backup of $n doesn't match the device (userdata changes while stock runs; try again)"
		say "   $n ok"
	done
	(cd "$BACKUP_DIR" && for f in *.img; do echo "$(sha "$f")  $f"; done) > "$BACKUP_DIR/SHA256SUMS"
	chmod 600 "$BACKUP_DIR"/*
fi

# Write a local file to a partition (not mounted) and verify it, over $1 (ssh).
put() { # ssh-command partition-name file
	s=$1 n=$2 f=$3
	d=$($s "$PARTFN; part $n") || die "partition $n not found"
	size=$(wc -c < "$f" | tr -d ' ')
	[ "$size" -le "$($s "echo \$((\$(cat /sys/class/block/${d#/dev/}/size) * 512))")" ] || die "$f is larger than $n"
	[ "$($s "grep -c '^$d ' /proc/mounts || true")" = 0 ] || die "$n is in use"
	want=$(sha "$f")
	say "   $n <- $(basename "$f") ($size bytes)"
	$s "cat > $d && sync" < "$f"
	got=$($s "echo 3 > /proc/sys/vm/drop_caches; head -c $size $d | sha256sum" | cut -d' ' -f1)
	[ "$got" = "$want" ] || die "$n: what was written doesn't read back correctly"
}

# ---- 2. spare slot ----
STAGE=slot-b
say "== Writing SecureKVM to the spare slot"
put "$STOCK" backup "$REL/rootfs.squashfs"
put "$STOCK" recovery "$REL/boot-b.img"

say "== Preparing SecureKVM's settings folder (one-time install key, SSH on during the install)"
pub=$(cat "$KEYDIR/id.pub")
$STOCK "set -e; umask 077
	D='$UD/securekvm'
	if [ -e \"\$D\" ]; then rmdir \"\$D\" 2>/dev/null || mv \"\$D\" \"\$D.old-\$(date +%Y%m%d%H%M%S)\"; fi
	mkdir -p \"\$D\"
	echo '$pub' > \"\$D/authorized_keys\"
	echo on > \"\$D/ssh-service\"
	: > \"\$D/install-session\"
	mkdir -p \"\$D/dropbear\"
	dropbearkey -t ed25519 -f \"\$D/dropbear/dropbear_ed25519_host_key\" >/dev/null 2>&1
	sync"
hostkey=$($STOCK "dropbearkey -y -f '$UD/securekvm/dropbear/dropbear_ed25519_host_key'" | grep '^ssh-ed25519 ' | cut -d' ' -f1,2)
[ -n "$hostkey" ] || die "couldn't make SecureKVM's SSH host key"
echo "securekvm-install $hostkey" > "$KEYDIR/known_hosts"

say "== Starting SecureKVM once (a power cycle would return to stock)"
$STOCK 'sync; nohup python3 -I -c "
import ctypes, os, time
os.sync(); time.sleep(1)
libc = ctypes.CDLL(None, use_errno=True)
nr = 142 if os.uname().machine == \"aarch64\" else 88  # reboot(2) on 64- and 32-bit ARM
libc.syscall(nr, ctypes.c_ulong(0xfee1dead), ctypes.c_ulong(672274793), ctypes.c_ulong(0xA1B2C3D4), ctypes.c_char_p(b\"recovery\"))
" >/dev/null 2>&1 &'
ssh -o ControlPath="$CTL" -O exit "$HOST" >/dev/null 2>&1 || true

# The device's address after a restart: normally unchanged; if it doesn't
# answer there, look for its MAC address on the local /24. Prints every
# address the MAC address has (the ARP cache may still hold the old one).
find_by_mac() {
	case "$NETADDR" in *.*.*.*) ;; *) return 1 ;; esac
	net=${NETADDR%.*}
	if [ "$(uname)" = Darwin ]; then wait1="-t 1"; else wait1="-W 1"; fi
	i=1
	while [ $i -le 254 ]; do ping -c 1 $wait1 "$net.$i" >/dev/null 2>&1 & i=$((i + 1)); done
	wait
	{ arp -an 2>/dev/null; ip neigh 2>/dev/null; } | awk -v want="$MAC" '
	function norm(m,  p, n, i, o) {
		n = split(tolower(m), p, ":"); if (n != 6) return ""
		o = ""; for (i = 1; i <= 6; i++) o = o (i > 1 ? ":" : "") (length(p[i]) == 1 ? "0" : "") p[i]
		return o
	}
	{
		ip = ""; mac = ""
		for (i = 1; i <= NF; i++) {
			f = tolower($i); gsub(/[()]/, "", f)
			if (ip == "" && f ~ /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$/) ip = f
			if (f ~ /^[0-9a-f]+:[0-9a-f]+:[0-9a-f]+:[0-9a-f]+:[0-9a-f]+:[0-9a-f]+$/) mac = f
		}
		if (ip != "" && mac != "" && norm(mac) == norm(want)) print ip
	}' | grep .
}
wait_ssh() { # seconds; after a restart, so the old connection is dead
	skvm_close
	end=$(( $(date +%s) + $1 ))
	next_scan=$(( $(date +%s) + 90 ))
	sleep 20
	while [ "$(date +%s)" -lt "$end" ]; do
		skvm true 2>/dev/null && return 0
		if [ -n "$MAC" ] && [ "$(date +%s)" -ge "$next_scan" ]; then
			next_scan=$(( $(date +%s) + 60 ))
			for new in $(find_by_mac); do
				if [ "$new" != "$ADDR" ] && ADDR=$new skvm true 2>/dev/null; then
					say "   the device is now at $new (a new address from DHCP)"
					ADDR=$new HOST=root@$new
					return 0
				fi
			done
		fi
		sleep 5
	done
	return 1
}
wait_ssh 300 || die "SecureKVM didn't come up in the spare slot within 5 minutes"
b_root=$($SKVM "tr ' ' '\n' < /proc/cmdline | sed -n -e 's/^skvm\.root=//p' -e 's/^root=\(\/dev\/mmcblk\)/\1/p'")
[ "$b_root" = "$(dev backup)" ] || die "the device came back on '$b_root', not the spare slot"
$SKVM 'for i in $(seq 1 30); do [ "$(pidof skvmd | wc -w)" -ge 2 ] && exit 0; sleep 2; done; exit 1' ||
	die "SecureKVM started, but its services did not"
say "   SecureKVM is running in the spare slot ($($SKVM 'sed -n s/^SECUREKVM_VERSION=//p /etc/securekvm-release'))"

# ---- 3. over stock ----
# The normal boot first gets the spare slot's kernel, whose root is the
# spare slot: after a reboot proves that boots, the main root and its kernel
# are written. At every step the device starts something that works.
STAGE=boot-b
say "== Making the normal boot start SecureKVM from the spare slot"
put "$SKVM" boot "$REL/boot-b.img"
$SKVM 'sync; (sleep 1; reboot) </dev/null >/dev/null 2>&1 &' || true
wait_ssh 300 || die "SecureKVM didn't come back after a normal reboot"
b_root=$($SKVM "tr ' ' '\n' < /proc/cmdline | sed -n -e 's/^skvm\.root=//p' -e 's/^root=\(\/dev\/mmcblk\)/\1/p'")
[ "$b_root" = "$(dev backup)" ] || die "after a normal reboot the device runs from '$b_root', not the spare slot"
say "   a normal boot now starts SecureKVM"

STAGE=slot-a
say "== Writing SecureKVM over stock"
size=$(wc -c < "$REL/rootfs.squashfs" | tr -d ' ')
want=$(sha "$REL/rootfs.squashfs")
say "   rootfs <- spare slot ($size bytes)"
got=$($SKVM "set -e; $PARTFN; f=\$(part backup) t=\$(part rootfs)
	dd if=\$f of=\$t bs=1M count=$(( (size + 1048575) / 1048576 )) conv=fsync 2>/dev/null; sync
	echo 3 > /proc/sys/vm/drop_caches; head -c $size \$t | sha256sum" | cut -d' ' -f1)
[ "$got" = "$want" ] || die "rootfs: what was written doesn't read back correctly"
put "$SKVM" boot "$REL/boot-a.img"
STAGE=installed

if [ $REMOVE_STOCK = 1 ]; then
	say "== Removing stock's settings and vendor files"
	$SKVM "set -e; $PARTFN; o=\$(part oem)
		grep -q \"^\$o \" /proc/mounts && { echo oem is mounted; exit 1; }
		dd if=/dev/zero of=\$o bs=1M conv=fsync 2>/dev/null || true; sync
		echo 3 > /proc/sys/vm/drop_caches
		[ \"\$(tr -d '\\000' < \$o | head -c 1 | wc -c)\" = 0 ]
		cd /run/userdata
		find . -mindepth 1 -maxdepth 1 ! -name securekvm ! -name lost+found -exec rm -rf {} +
		sync" || die "wiping stock's files failed (SecureKVM is installed)"
	say "   oem zeroed; userdata now holds only SecureKVM's settings"
fi

say "== Finishing"
if [ -n "$SSH_KEY" ]; then
	key=$(cat "$SSH_KEY")
	$SKVM "set -e; umask 077; echo '$key' > /data/authorized_keys; echo on > /data/ssh-service; rm -f /data/install-session; sync"
else
	$SKVM "set -e; rm -f /data/authorized_keys /data/install-session; echo off > /data/ssh-service; sync"
fi
$SKVM 'sync; (sleep 1; reboot) </dev/null >/dev/null 2>&1 &' || true
rm -rf "$KEYDIR"
rmdir "$HOME/.securekvm-install" 2>/dev/null || true

say "== Waiting for SecureKVM to start"
sleep 30
end=$(( $(date +%s) + 300 ))
up=
next_scan=$(( $(date +%s) + 90 ))
while [ "$(date +%s)" -lt "$end" ]; do
	s=$(curl -sk --max-time 5 "https://$ADDR/api/session" 2>/dev/null || true)
	case "$s" in *'"passwordSet"'*) up=$s; break ;; esac
	if [ -n "$MAC" ] && [ "$(date +%s)" -ge "$next_scan" ]; then
		next_scan=$(( $(date +%s) + 60 ))
		for new in $(find_by_mac); do
			s=$(curl -sk --max-time 5 "https://$new/api/session" 2>/dev/null || true)
			case "$s" in *'"passwordSet"'*)
				say "   the device is now at $new (a new address from DHCP)"
				ADDR=$new up=$s
				break ;;
			esac
		done
		[ -z "$up" ] || break
	fi
	sleep 5
done
[ -n "$up" ] || die "SecureKVM is installed but its web page didn't answer at https://$ADDR/ within 5 minutes (its address may have changed; it is now called 'securekvm' on the network)"
say ""
say "SecureKVM is installed."
case "$up" in
*'"passwordSet":false'*)
	left=$(echo "$up" | sed -n 's/.*"setupSeconds":\([0-9]*\).*/\1/p')
	say "Open https://$ADDR/ within $(( ${left:-0} / 60 )) minutes to create the admin password."
	say "Your browser will warn about the device's self-signed certificate the first time." ;;
*) say "Open https://$ADDR/ and log in with your existing SecureKVM password." ;;
esac
