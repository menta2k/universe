#!/usr/bin/env bash
# Boot a QEMU VM that PXE-boots against the netbootd on the test bridge.
# Usage: boot-vm.sh --mac <mac> --firmware <bios|uefi> [--disk <path>[:serial]]...
#                   [--prod-mac <mac>] [--no-reboot]
#
# The VM boots from the network first (NIC bootindex 0), then from its disks
# in the order given, so it exercises DHCP -> TFTP(iPXE) -> HTTP -> installer,
# and an installed host that netboots again falls through (iPXE `exit`) to disk.
#
#   --disk       repeatable; PATH or PATH:SERIAL (virtio serial, which
#                Flatcar's disk identity uses). Default: one fresh 20G disk.
#   --prod-mac   add a second NIC on $PROD_BRIDGE (the production network).
#   --no-reboot  exit QEMU instead of rebooting (the test relaunches the VM,
#                e.g. with the disk order swapped).
#
# Env: BRIDGE (nbtest0), PROD_BRIDGE (nbprod0), E2E_VM_MEM (4096; Flatcar
# tests use 3072), OVMF. Neither bridge is NATed (netenv-up.sh), so the VM has
# no route to the internet: installs must use the local mirror only.
set -euo pipefail

MAC=""
PROD_MAC=""
FIRMWARE="uefi"
DISKS=()
NO_REBOOT=()
BRIDGE="${BRIDGE:-nbtest0}"
PROD_BRIDGE="${PROD_BRIDGE:-nbprod0}"
MEM="${E2E_VM_MEM:-${MEM:-4096}}"
OVMF="${OVMF:-/usr/share/OVMF/OVMF_CODE.fd}"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --mac) MAC="$2"; shift 2;;
    --prod-mac) PROD_MAC="$2"; shift 2;;
    --firmware) FIRMWARE="$2"; shift 2;;
    --disk) DISKS+=("$2"); shift 2;;
    --no-reboot) NO_REBOOT=(-no-reboot); shift;;
    *) echo "unknown arg: $1" >&2; exit 2;;
  esac
done

[[ -z "$MAC" ]] && { echo "--mac is required" >&2; exit 2; }
if [[ ${#DISKS[@]} -eq 0 ]]; then
  d="$(mktemp --suffix=.qcow2)"
  qemu-img create -f qcow2 "$d" 20G >/dev/null
  DISKS=("$d")
fi

FW_ARGS=()
if [[ "$FIRMWARE" == "uefi" ]]; then
  FW_ARGS=(-drive "if=pflash,format=raw,readonly=on,file=${OVMF}")
fi

DISK_ARGS=()
idx=1
for spec in "${DISKS[@]}"; do
  path="${spec%%:*}"
  serial=""
  [[ "$spec" == *:* ]] && serial=",serial=${spec#*:}"
  DISK_ARGS+=(-drive "file=${path},if=none,id=d${idx},format=qcow2"
              -device "virtio-blk-pci,drive=d${idx},bootindex=${idx}${serial}")
  idx=$((idx + 1))
done

NET_ARGS=(-netdev "bridge,id=n0,br=${BRIDGE}"
          -device "virtio-net-pci,netdev=n0,mac=${MAC},bootindex=0")
if [[ -n "$PROD_MAC" ]]; then
  NET_ARGS+=(-netdev "bridge,id=n1,br=${PROD_BRIDGE}"
             -device "virtio-net-pci,netdev=n1,mac=${PROD_MAC},romfile=")
fi

exec qemu-system-x86_64 \
  -enable-kvm -m "$MEM" -smp 2 \
  "${FW_ARGS[@]}" "${NO_REBOOT[@]}" \
  "${DISK_ARGS[@]}" "${NET_ARGS[@]}" \
  -nographic -serial mon:stdio
