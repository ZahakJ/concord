#!/bin/sh
# Runs its arguments in a fresh, rootless user and network namespace whose
# firewall drops every UDP packet, loopback included: a network that passes
# only TCP. The namespace has no route out; everything the e2e suite runs is
# on 127.0.0.1 inside it. Nothing outside it is touched.
#   scripts/e2e/udp-blocked.sh node scripts/e2e/run.mjs voice-udp-blocked
set -eu
exec unshare --user --map-root-user --net -- sh -c '
  set -eu
  ip link set lo up
  nft -f - <<NFT
table inet udpblock {
  chain out { type filter hook output priority 0; meta l4proto udp drop; }
  chain in { type filter hook input priority 0; meta l4proto udp drop; }
}
NFT
  export E2E_UDP_BLOCKED=1
  exec "$@"
' sh "$@"
