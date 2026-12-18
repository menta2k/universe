#!/usr/bin/env bash
# Create isolated host-only bridges for E2E netboot tests:
#   $BRIDGE      (nbtest0, 192.168.90.1/24)  provisioning: DHCP/TFTP/boot-HTTP
#   $PROD_BRIDGE (nbprod0, 192.0.2.1/24)     production: installed hosts' static
#                                             addresses; netbootd's verify_url
# Neither bridge is NATed or forwarded, so test VMs have no internet route and
# never touch a real network.
#
# Requires root (or CAP_NET_ADMIN) and: ip, qemu-system-x86_64, ovmf.
set -euo pipefail

BRIDGE="${BRIDGE:-nbtest0}"
HOST_IP="${HOST_IP:-192.168.90.1}"
PREFIX="${PREFIX:-24}"
PROD_BRIDGE="${PROD_BRIDGE:-nbprod0}"
PROD_IP="${PROD_IP:-192.0.2.1}"
PROD_PREFIX="${PROD_PREFIX:-24}"

bridge_up() {
  local name="$1" addr="$2"
  if ip link show "$name" >/dev/null 2>&1; then
    echo "bridge $name already exists"
  else
    ip link add name "$name" type bridge
    ip addr add "$addr" dev "$name"
    ip link set "$name" up
    echo "created bridge $name with $addr"
  fi
}

bridge_up "$BRIDGE" "${HOST_IP}/${PREFIX}"
bridge_up "$PROD_BRIDGE" "${PROD_IP}/${PROD_PREFIX}"

# qemu-bridge-helper must be allowed to attach to both bridges.
ACL=/etc/qemu/bridge.conf
mkdir -p /etc/qemu
for b in "$BRIDGE" "$PROD_BRIDGE"; do
  grep -qx "allow $b" "$ACL" 2>/dev/null || echo "allow $b" >> "$ACL"
done

# Allow the netbootd on the host to bind privileged ports without root:
#   setcap 'cap_net_bind_service=+ep' backend/bin/netbootd
cat <<MSG
bridges ready:
  point netbootd's dhcp_interface at $BRIDGE;
  listen boot-HTTP on 0.0.0.0 (or both bridge IPs), and set
  boot.verify_url: http://${PROD_IP}:<boot-port> so installed hosts can report.
MSG
