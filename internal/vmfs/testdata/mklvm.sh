#!/bin/sh
# Makes the LVM test disks in this folder with the real LVM tools (as root,
# on Linux, needs loop devices; device-mapper is not needed: the logical
# volumes are written with vgcfgrestore and their file systems with dd).
#   lvm-a.img: GPT, p1 and p2 are PVs of VG "vg0" with LVs "span" (linear,
#              one segment on each PV), "stripe" (2 stripes of 64 KiB),
#              "mirror" (raid1, legs on both PVs), "thin" (thin LV in pool "pool").
#   lvm-b1.img + lvm-b2.img: two disks of one machine, VG "data-vg" with PV
#              p1 of b1 and the whole b2; LV "data" spans both.
#   gpt4k.img: GPT with 4 KiB sectors, p1 ext4.
set -eu
lvn=0
out=${1:-.}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export LVM_SYSTEM_DIR=$tmp/lvm
mkdir -p "$LVM_SYSTEM_DIR"
printf 'devices { scan = [ "/dev" ] filter = [ "a|loop|", "r|.*|" ] use_devicesfile = 0 }\nbackup { backup = 0 archive = 0 }\n' > "$LVM_SYSTEM_DIR/lvm.conf"

mkfs() { # name size_MiB label -> $tmp/name.ext4 with files
	mkdir -p "$tmp/$1/dir"
	echo "$1" > "$tmp/$1/name.txt"
	seq -f "$1 line %06g" 1 20000 > "$tmp/$1/dir/big.bin"
	sha256sum "$tmp/$1/dir/big.bin" | cut -c1-64 > "$tmp/$1/big.sha256"
	mkfs.ext4 -q -F -O ^has_journal -b 1024 -L "$3" -d "$tmp/$1" "$tmp/$1.ext4" "$2M"
}
lv() { # lv name, then segment lines
	n=$1; shift
	echo "		$n {"
	lvn=$((lvn+1))
	echo "			id = \"$(printf 'lv%04d-aaaa-bbbb-cccc-dddd-eeee-ffffff' "$lvn")\""
	echo "			status = [$status]"
	echo "			flags = []"
	echo "			segment_count = $#"
	i=1
	for s in "$@"; do
		echo "			segment$i { $s }"
		i=$((i+1))
	done
	echo "		}"
}
restore() { # vg cfgfile lvs-text
	vgcfgbackup -q -f "$tmp/$1.txt" "$1" 2>/dev/null
	python3 - "$tmp/$1.txt" "$2" <<'PY'
import sys
t=open(sys.argv[1]).read(); i=t.rindex('}')
open(sys.argv[1],'w').write(t[:i]+"\tlogical_volumes {\n"+open(sys.argv[2]).read()+"\t}\n"+t[i:])
PY
	vgcfgrestore -q --force -f "$tmp/$1.txt" "$1" >"$tmp/restore.log" 2>&1 || { cat "$tmp/restore.log"; exit 1; }
}
pe_start() { pvs --noheadings --units b -o pe_start "$1" 2>/dev/null | tr -dc 0-9; }

# --- lvm-a.img
rm -f "$out/lvm-a.img"; truncate -s 32M "$out/lvm-a.img"
sgdisk -n1:2048:+14M -t1:8e00 -n2:0:+14M -t2:8e00 "$out/lvm-a.img" >/dev/null
p1=$(losetup -f --show -o $((2048*512)) --sizelimit $((14<<20)) "$out/lvm-a.img")
p2=$(losetup -f --show -o $(((2048+28672)*512)) --sizelimit $((14<<20)) "$out/lvm-a.img")
pvcreate -q "$p1" "$p2" 2>/dev/null; vgcreate -q -s 1m vg0 "$p1" "$p2" 2>/dev/null
status='"READ", "WRITE", "VISIBLE"'
{
lv span 'start_extent = 0 extent_count = 3 type = "striped" stripe_count = 1 stripes = ["pv0", 0]' \
	'start_extent = 3 extent_count = 3 type = "striped" stripe_count = 1 stripes = ["pv1", 0]'
lv stripe 'start_extent = 0 extent_count = 4 type = "striped" stripe_count = 2 stripe_size = 128 stripes = ["pv0", 3, "pv1", 3]'
lv mirror 'start_extent = 0 extent_count = 3 type = "raid1" device_count = 2 region_size = 1024 raids = ["mirror_rmeta_0", "mirror_rimage_0", "mirror_rmeta_1", "mirror_rimage_1"]'
lv thin 'start_extent = 0 extent_count = 4 type = "thin" thin_pool = "pool" transaction_id = 0 device_id = 1'
lv pool 'start_extent = 0 extent_count = 2 type = "thin-pool" metadata = "pool_tmeta" pool = "pool_tdata" transaction_id = 1 chunk_size = 128 discards = "passdown" zero_new_blocks = 1'
status='"READ", "WRITE"'
lv mirror_rmeta_0 'start_extent = 0 extent_count = 1 type = "striped" stripe_count = 1 stripes = ["pv0", 5]'
lv mirror_rimage_0 'start_extent = 0 extent_count = 3 type = "striped" stripe_count = 1 stripes = ["pv0", 6]'
lv mirror_rmeta_1 'start_extent = 0 extent_count = 1 type = "striped" stripe_count = 1 stripes = ["pv1", 5]'
lv mirror_rimage_1 'start_extent = 0 extent_count = 3 type = "striped" stripe_count = 1 stripes = ["pv1", 6]'
lv pool_tmeta 'start_extent = 0 extent_count = 1 type = "striped" stripe_count = 1 stripes = ["pv0", 9]'
lv pool_tdata 'start_extent = 0 extent_count = 2 type = "striped" stripe_count = 1 stripes = ["pv1", 9]'
} > "$tmp/a.lvs"
restore vg0 "$tmp/a.lvs"
s1=$(pe_start "$p1"); s2=$(pe_start "$p2")
mkfs span 6 span
dd if="$tmp/span.ext4" of="$p1" bs=1M count=3 seek=$((s1>>20)) conv=notrunc status=none
dd if="$tmp/span.ext4" of="$p2" bs=1M skip=3 count=3 seek=$((s2>>20)) conv=notrunc status=none
mkfs stripe 4 stripe
# 64 KiB chunks alternate between the PVs.
python3 - "$tmp/stripe.ext4" "$p1" "$p2" "$((s1 + 3*1048576))" "$((s2 + 3*1048576))" <<'PY'
import sys
d=open(sys.argv[1],'rb').read(); a=open(sys.argv[2],'r+b'); b=open(sys.argv[3],'r+b')
oa,ob=int(sys.argv[4]),int(sys.argv[5]); c=65536
for i in range(len(d)//c):
    f,o=(a,oa) if i%2==0 else (b,ob)
    f.seek(o+(i//2)*c); f.write(d[i*c:(i+1)*c])
PY
mkfs mirror 3 mirror
dd if="$tmp/mirror.ext4" of="$p1" bs=1M seek=$(((s1>>20)+6)) conv=notrunc status=none
dd if="$tmp/mirror.ext4" of="$p2" bs=1M seek=$(((s2>>20)+6)) conv=notrunc status=none
cp "$tmp/span/big.sha256" "$out/lvm-a-span.sha256"; cp "$tmp/stripe/big.sha256" "$out/lvm-a-stripe.sha256"; cp "$tmp/mirror/big.sha256" "$out/lvm-a-mirror.sha256"
losetup -d "$p1" "$p2"

# --- lvm-b1.img + lvm-b2.img
rm -f "$out/lvm-b1.img" "$out/lvm-b2.img"; truncate -s 16M "$out/lvm-b1.img"; truncate -s 8M "$out/lvm-b2.img"
sgdisk -n1:2048:+14M -t1:8e00 "$out/lvm-b1.img" >/dev/null
q1=$(losetup -f --show -o $((2048*512)) --sizelimit $((14<<20)) "$out/lvm-b1.img")
q2=$(losetup -f --show "$out/lvm-b2.img")
pvcreate -q "$q1" "$q2" 2>/dev/null; vgcreate -q -s 1m data-vg "$q1" "$q2" 2>/dev/null
status='"READ", "WRITE", "VISIBLE"'
lv data 'start_extent = 0 extent_count = 4 type = "striped" stripe_count = 1 stripes = ["pv0", 0]' \
	'start_extent = 4 extent_count = 4 type = "striped" stripe_count = 1 stripes = ["pv1", 0]' > "$tmp/b.lvs"
restore data-vg "$tmp/b.lvs"
t1=$(pe_start "$q1"); t2=$(pe_start "$q2")
mkfs data 8 data
dd if="$tmp/data.ext4" of="$q1" bs=1M count=4 seek=$((t1>>20)) conv=notrunc status=none
dd if="$tmp/data.ext4" of="$q2" bs=1M skip=4 count=4 seek=$((t2>>20)) conv=notrunc status=none
cp "$tmp/data/big.sha256" "$out/lvm-b-data.sha256"
losetup -d "$q1" "$q2"

# --- gpt4k.img
rm -f "$out/gpt4k.img"; truncate -s 8M "$out/gpt4k.img"
k=$(losetup -f --show -b 4096 "$out/gpt4k.img")
sgdisk -n1:256:0 -t1:8300 "$k" >/dev/null
losetup -d "$k"
mkfs g4k 4 g4k
dd if="$tmp/g4k.ext4" of="$out/gpt4k.img" bs=1M seek=1 conv=notrunc status=none
cp "$tmp/g4k/big.sha256" "$out/gpt4k.sha256"

for f in lvm-a lvm-b1 lvm-b2 gpt4k; do gzip -9 -f "$out/$f.img"; done
