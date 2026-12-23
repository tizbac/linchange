#!/bin/bash
# Boot the newest appliance ISO in QEMU.
#
# The first-boot wizard is on tty1, so use a graphical display (or -nographic
# with a serial console) to interact with it. KVM is optional but strongly
# recommended; without it the Calamares installer is very slow.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ISO="$(ls -1t "$HERE"/../out/linchange-appliance_*.iso 2>/dev/null | head -1 || true)"
[ -n "$ISO" ] || { echo "no ISO in appliance/out; run ./build.sh" >&2; exit 1; }

MEM="${MEM:-4096}"
CPUS="${CPUS:-2}"
DISPLAY_MODE="${DISPLAY_MODE:-gtk}"
DISK="${DISK:-$HERE/../out/appliance-test.qcow2}"

if [ ! -f "$DISK" ]; then
    command -v qemu-img >/dev/null 2>&1 || { echo "qemu-img is required to create the test disk" >&2; exit 1; }
    qemu-img create -f qcow2 "$DISK" 20G >/dev/null
fi

args=(
    -m "$MEM"
    -smp "$CPUS"
    -cdrom "$ISO"
    -boot d
    -drive "file=$DISK,if=virtio,format=qcow2"
    -netdev "user,id=net0,hostfwd=tcp::18080-:80,hostfwd=tcp::18443-:443"
    -device "virtio-net-pci,netdev=net0"
    -serial mon:stdio
)

if [ "$DISPLAY_MODE" = "none" ]; then
    args+=(-display none)
else
    args+=(-display "$DISPLAY_MODE")
fi

# Goldfish/IDE is the most compatible CD-ROM controller; virtio works on
# modern kernels but the installer is more predictable with the default.
if [ -w /dev/kvm ]; then
    args+=(-enable-kvm -cpu host)
fi

echo "Booting $ISO (display=$DISPLAY_MODE, mem=$MEM MB). Ctrl-A X exits the serial mux."
exec qemu-system-x86_64 "${args[@]}" "$@"
