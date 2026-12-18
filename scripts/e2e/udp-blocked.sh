#!/bin/sh
# Runs its arguments in a fresh, rootless user and network namespace whose
# firewall stands in for a hostile network. Nothing outside it is touched; it
# has no route out, and everything the e2e suite runs is on loopback inside it.
#
#   scripts/e2e/udp-blocked.sh <command…>
#     Every UDP packet is dropped, loopback included: a network that passes
#     only TCP.
#   E2E_NET=https-only scripts/e2e/udp-blocked.sh <command…>
#     Also only HTTPS out, behind a NAT. The rendezvous runs in a second
#     namespace, "the internet", at 1.2.3.4, joined to this one by a veth pair
#     (10.9.0.1 there, 10.9.0.2 here); the harness starts it there through
#     E2E_RDV_NETNS_PID. From here only tcp/443 to 1.2.3.4 passes, where the
#     rendezvous's guest gateway hands libp2p WebSockets to the node
#     (cmd/rendezvous/p2pws.go). No core may dial another core directly
#     (CONCORD_E2E_BLOCKED_IPS, an e2ehooks firewall in each core), so they
#     meet through the rendezvous's relay. The browser's own loopback traffic
#     to its core is untouched.
set -eu
mode=${E2E_NET:-udp-blocked}
exec unshare --user --map-root-user --net -- sh -c '
  set -eu
  ip link set lo up
  extra=""
  inet=""
  if [ "$1" = https-only ]; then
    unshare --net sleep infinity &
    inet=$!
    trap "kill $inet" EXIT
    sleep 0.2
    ip link add veth1 type veth peer name veth0 netns "$inet"
    nsenter -t "$inet" -n sh -c "ip link set lo up; ip addr add 1.2.3.4/32 dev lo; ip addr add 10.9.0.1/24 dev veth0; ip link set veth0 up"
    ip addr add 10.9.0.2/24 dev veth1
    ip link set veth1 up
    ip route add 1.2.3.4/32 via 10.9.0.1
    extra="ip daddr 1.2.3.4 tcp dport != 443 drop;"
    export E2E_HTTPS_ONLY=1 E2E_RDV_GUEST_PORT=443 E2E_RDV_WS_HOST=1.2.3.4 E2E_RDV_NETNS_PID=$inet
    export CONCORD_E2E_BLOCKED_IPS=127.0.0.1,::1,10.9.0.2
  fi
  nft -f - <<NFT
table inet hostile {
  chain out { type filter hook output priority 0; meta l4proto udp drop; $extra }
  chain in { type filter hook input priority 0; meta l4proto udp drop; }
}
NFT
  export E2E_UDP_BLOCKED=1
  shift
  "$@"
' sh "$mode" "$@"
