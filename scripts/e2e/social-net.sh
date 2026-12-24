#!/bin/sh
# Runs its arguments in a fresh, rootless user and network namespace with only
# a loopback interface, which also carries 203.0.113.1 (TEST-NET-3, RFC 5737:
# nobody's). A device dials a Social store's relay only at a public address and
# the relay counts a client only by one, so the social specs need an address
# that reads as public. Nothing outside the namespace is touched and it has no
# route out.
#
#   scripts/e2e/social-net.sh node scripts/e2e/run.mjs social
set -eu
exec unshare --user --map-root-user --net -- sh -c '
  set -eu
  ip link set lo up
  ip addr add 203.0.113.1/32 dev lo
  export E2E_SOCIAL_HOST=203.0.113.1
  "$@"
' sh "$@"
