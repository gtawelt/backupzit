#!/bin/sh
# Builds the BackupZit Linux recovery ISO: a small Debian 12 live system
# (BIOS and UEFI, CD or USB) that starts the offline recovery program, with the
# tools a Linux system restore needs (gdisk, LVM, ext4/XFS/FAT tools) and the
# guest services of Hyper-V and QEMU/Proxmox, so that the hypervisor shows the
# live system's IP address (Hyper-V manager, Get-VMNetworkAdapter, Proxmox
# summary). The services only start in their own hypervisor.
#
#   sudo [BZ_LANG=de] ./build-iso.sh <version> <backupzit-agent> [<backupzit-recovery-linux>]
#
# BZ_LANG is the language of the recovery programs on the medium (one of
# the console's: en cs de es fr it ja nl pl pt pt-PT ru sr tr zh); without
# it they speak English. At boot, backupzit.lang=xx on the kernel command
# line (edit the boot menu entry) picks another one. The text console shows
# Latin, Greek and Cyrillic letters; Japanese and Chinese texts cannot be
# shown there, so the medium speaks English for ja and zh.
#
# Runs on Debian 12 (or a Proxmox VE node) with live-build installed:
#   apt install live-build
# Output: backupzit-recovery-linux-<version>.iso in the current directory.
set -eu
# live-build bind-mounts /proc, /sys and /dev into its chroot and unmounts
# them again. The host's mounts are shared (systemd), so that would also
# unmount host mounts such as /sys/fs/cgroup (on a Proxmox node no VM could
# start any more). Run in a mount namespace of its own instead.
if [ -z "${BZ_ISO_NS:-}" ] && command -v unshare >/dev/null; then
	exec env BZ_ISO_NS=1 unshare --mount --propagation slave sh "$0" "$@"
fi
VERSION=${1:?usage: build-iso.sh <version> <agent binary>}
AGENT=${2:?usage: build-iso.sh <version> <agent binary>}
RECOVERY=${3:-$(dirname "$AGENT")/backupzit-recovery-linux}
[ -x "$RECOVERY" ] || { echo "offline recovery binary not found or not executable: $RECOVERY" >&2; exit 1; }
SIGNER=${4:-$(dirname "$RECOVERY")/backupzit-recovery-journal}
[ -x "$SIGNER" ] || { echo "recovery journal signer not found or not executable: $SIGNER" >&2; exit 1; }
ISO_LANG=${BZ_LANG:-}
case "$ISO_LANG" in
    *[!A-Za-z-]*) echo "BZ_LANG must be a language code such as de or pt-PT: $ISO_LANG" >&2; exit 1 ;;
esac
OUT=$(pwd)
WORK=${WORK:-/var/tmp/backupzit-live}
SRC=$(cd "$(dirname "$0")" && pwd)

rm -rf "$WORK" && mkdir -p "$WORK" && cd "$WORK"
lb config \
    --distribution bookworm \
    --archive-areas "main" \
    --debian-installer none \
    --binary-images iso-hybrid \
    --apt-recommends false \
    --memtest none \
    --iso-volume "BACKUPZIT_RECOVERY" \
    --iso-application "BackupZit recovery" \
    --iso-publisher "MaxZit" \
    --bootappend-live "boot=live components quiet hostname=backupzit-recovery username=root"

# Boot the live system automatically after 5 seconds (BIOS and UEFI menus).
mkdir -p config/bootloaders
cp -r /usr/share/live/build/bootloaders/isolinux /usr/share/live/build/bootloaders/grub-pc config/bootloaders/
sed -i "s/^timeout .*/timeout 50/" config/bootloaders/isolinux/isolinux.cfg
printf "
set timeout=5
" >> config/bootloaders/grub-pc/config.cfg

cat > config/package-lists/backupzit.list.chroot <<'PKGS'
live-boot
live-config
live-config-systemd
systemd-sysv
linux-image-amd64
firmware-linux-free
util-linux
fdisk
gdisk
parted
dosfstools
e2fsprogs
xfsprogs
lvm2
thin-provisioning-tools
kmod
udev
iproute2
iputils-ping
ca-certificates
less
nano
openssh-client
console-setup
hyperv-daemons
qemu-guest-agent
PKGS

mkdir -p config/includes.chroot/usr/local/bin config/includes.chroot/etc/systemd/network \
         config/includes.chroot/etc/systemd/system/getty@tty1.service.d config/includes.chroot/etc/profile.d config/hooks/live
install -m 0755 "$AGENT" config/includes.chroot/usr/local/bin/backupzit-agent
install -m 0755 "$RECOVERY" config/includes.chroot/usr/local/bin/backupzit-recovery-linux
install -m 0755 "$SIGNER" config/includes.chroot/usr/local/bin/backupzit-recovery-journal
install -m 0755 "$SRC/bz-recovery-start" config/includes.chroot/usr/local/bin/bz-recovery-start
mkdir -p config/includes.chroot/etc/default
echo "BACKUPZIT_LANG=$ISO_LANG" > config/includes.chroot/etc/default/backupzit-recovery
# The text console's font: the kernel's own has about 256 characters, too
# few for Polish, Czech, Turkish or Cyrillic texts. Terminus in Uni2 has
# Latin, Greek and Cyrillic; Japanese and Chinese do not fit in a console
# font at all (bz-recovery-start shows English for them).
cat > config/includes.chroot/etc/default/console-setup <<'CONSOLE'
ACTIVE_CONSOLES="/dev/tty[1-6]"
CHARMAP="UTF-8"
CODESET="Uni2"
FONTFACE="Terminus"
FONTSIZE="8x16"
VIDEOMODE=
CONSOLE
# Where to get the source code of the GPL software, in the live system and on
# the ISO (the hook below lists the exact Debian packages).
SOURCES="$SRC/../appliance/SOURCE-CODE.txt"
[ -f "$SOURCES" ] || SOURCES="$SRC/SOURCE-CODE.txt"
mkdir -p config/includes.chroot/usr/share/doc/backupzit config/includes.binary
install -m 0644 "$SOURCES" config/includes.chroot/usr/share/doc/backupzit/SOURCE-CODE.txt
install -m 0644 "$SOURCES" config/includes.binary/SOURCE-CODE.txt
# The agent's license (AGPLv3) and the licenses of what it contains ship
# with it, in the live system and on the ISO: from the repository, or from
# the agent package the binary was taken from (its LICENSE is "copyright").
LIC="" TPL=""
for d in "$SRC/../.." "$(dirname "$AGENT")/../share/doc/backupzit-agent"; do
    for l in "$d/LICENSE" "$d/copyright"; do
        if [ -z "$LIC" ] && [ -f "$l" ] && [ -f "$d/THIRD_PARTY_LICENSES.txt" ]; then LIC="$l" TPL="$d/THIRD_PARTY_LICENSES.txt"; fi
    done
done
[ -n "$LIC" ] || { echo "LICENSE and THIRD_PARTY_LICENSES.txt not found (in the repository or the extracted agent package)" >&2; exit 1; }
for dst in config/includes.chroot/usr/share/doc/backupzit config/includes.binary; do
    install -m 0644 "$LIC" "$dst/LICENSE.txt"
    install -m 0644 "$TPL" "$dst/THIRD_PARTY_LICENSES.txt"
done
cat > config/includes.chroot/etc/systemd/network/80-dhcp.network <<'NET'
[Match]
Name=en* eth*

[Network]
DHCP=yes
NET
cat > config/includes.chroot/etc/systemd/system/getty@tty1.service.d/autologin.conf <<'GETTY'
[Service]
ExecStart=
ExecStart=-/sbin/agetty --autologin root --noclear %I $TERM
GETTY
cat > config/includes.chroot/etc/profile.d/zz-backupzit.sh <<'PROFILE'
# Start the recovery agent on the first console.
if [ "$(tty)" = /dev/tty1 ] && [ -z "${BZ_STARTED:-}" ]; then
    export BZ_STARTED=1
    /usr/local/bin/bz-recovery-start
fi
PROFILE
cat > config/hooks/live/0100-backupzit.hook.chroot <<'HOOK'
#!/bin/sh
set -e
systemctl enable systemd-networkd
# Hyper-V data exchange (KVP: IP address, host name) and VSS. The units only
# start in a Hyper-V VM (ConditionVirtualization); the QEMU agent starts by
# udev when the VM has its channel.
for u in hv-kvp-daemon.service hv-vss-daemon.service; do
    systemctl enable "$u"
done
echo "BackupZit recovery @VERSION@" > /etc/backupzit-recovery
dpkg-query -W -f '${Package} ${Version}\n' > /usr/share/doc/backupzit/debian-packages.txt
HOOK
sed -i "s/@VERSION@/$VERSION/" config/hooks/live/0100-backupzit.hook.chroot

lb build
mv live-image-amd64.hybrid.iso "$OUT/backupzit-recovery-linux-$VERSION.iso"
echo "built $OUT/backupzit-recovery-linux-$VERSION.iso"
