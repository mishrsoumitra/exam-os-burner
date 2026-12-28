#!/bin/bash
# Runs the real writing code in a virtual machine with emulated USB sticks, so
# no real drive is ever touched.
#
# usage: sudo test/vm.sh IMAGE WORKDIR
# needs: mmdebstrap qemu-system-x86 dosfstools mtools e2fsprogs go
set -euo pipefail
image=$(realpath "$1") work=$2
here=$(dirname "$(realpath "$0")")
mkdir "$work"
work=$(realpath "$work")
size=$(stat -c %s "$image")

(cd "$here/.." && CGO_ENABLED=0 go test -c -o "$work/vm.test" ./internal/helper)

cat > "$work/init" <<'EOF'
#!/bin/bash
export PATH=/usr/sbin:/usr/bin
mount -t proc proc /proc; mount -t sysfs sys /sys; mount -t devtmpfs dev /dev 2>/dev/null
mount -t tmpfs tmp /tmp; mount -t tmpfs run /run
ip link set lo up
/usr/lib/systemd/systemd-udevd --daemon
udevadm trigger --action=add; udevadm settle
for i in $(seq 60); do [ "$(lsblk -dno TRAN | grep -c usb)" = 4 ] && break; sleep 1; done
udevadm settle
mkdir -p /media/photos /srv
mount LABEL=PHOTOS /media/photos && mount LABEL=SYSTEM /srv || echo "mount failed"
lsblk -o PATH,SIZE,TRAN,SERIAL,LABEL,MOUNTPOINTS
EXAM_BURNER_VM_IMAGE=/image /vm.test -test.v -test.run TestVM && echo VM-TEST-PASSED
sync; echo o > /proc/sysrq-trigger; while :; do :; done
EOF
chmod 755 "$work/init"

root="$work/root"
mmdebstrap --variant=minbase --include=linux-image-virtual,udev,kmod,iproute2,eject,util-linux \
  --customize-hook="copy-in $work/vm.test /" --customize-hook="copy-in $work/init /" \
  noble "$root" >"$work/mmdebstrap.log" 2>&1
cp "$image" "$root/image"
cp "$root"/boot/vmlinuz-* "$work/vmlinuz"
truncate -s $((size + (2 << 30))) "$work/root.img"
mkfs.ext4 -q -d "$root" "$work/root.img"
rm -rf "$root"

stick() { truncate -s "$2" "$work/$1.img"; if [ -n "$3" ]; then mkfs.vfat -n "$3" "$work/$1.img" >/dev/null; fi; }
stick good1 $((size + (64 << 20))) PHOTOS
stick good2 $((size + (64 << 20))) ""
stick small 32M ""
stick system $((size + (64 << 20))) SYSTEM
stick internal 64M WINDOWS
# A used stick: its former student must not survive.
dd if="$here/../docs/sample-block.bin" of="$work/good2.img" bs=1M seek=$((($(stat -c %s "$work/good2.img") / 4096 * 4096 - 1048576))) oflag=seek_bytes conv=notrunc status=none
before=$(sha256sum "$work/internal.img" "$work/small.img")

accel=(-accel tcg,thread=multi -cpu max)
[ -w /dev/kvm ] && accel=(-accel kvm -cpu host)
usb=()
for s in good1 good2 small system; do
  usb+=(-drive "if=none,id=$s,format=raw,file=$work/$s.img" -device "usb-storage,bus=x.0,drive=$s,serial=${s^^},removable=on")
done
timeout 1500 qemu-system-x86_64 -machine q35 "${accel[@]}" -m 3072 -smp 4 -display none -no-reboot \
  -kernel "$work/vmlinuz" -append "root=/dev/vda rw console=ttyS0 quiet init=/init" \
  -drive "if=virtio,format=raw,file=$work/root.img" -drive "if=virtio,format=raw,file=$work/internal.img" \
  -device qemu-xhci,id=x,p2=8,p3=8 "${usb[@]}" -nic none -serial "file:$work/serial.log"

cat "$work/serial.log"
grep -q VM-TEST-PASSED "$work/serial.log"
# Checked from outside, without trusting anything that ran in the machine.
cmp -n "$size" "$image" "$work/good1.img"
cmp -n "$size" "$image" "$work/good2.img"
python3 "$here/../docs/read_student.py" "$work/good1.img" | grep -x '{"name": "Example Student", "student_id": "S-0001", "test_id": "DEMO"}'
python3 "$here/../docs/read_student.py" "$work/good2.img" | grep -x null
[ "$before" = "$(sha256sum "$work/internal.img" "$work/small.img")" ]
mdir -i "$work/system.img" >/dev/null
echo "Both sticks match the image; the internal, small and in-use disks are untouched."
