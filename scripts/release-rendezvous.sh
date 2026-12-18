#!/usr/bin/env bash
#
# The rendezvous a release is built with, and the proof that every asset
# carries it. A build linked with an empty version.Rendezvous names no node:
# a fresh install of it (a new phone, an invitee who has not joined yet) finds
# nobody, and only an install with a saved netconfig.json still connects.
# Every release up to 0.69.13 was published that way, because RENDEZVOUS
# defaulted to empty here.
#
#   scripts/release-rendezvous.sh resolve [--no-rendezvous]
#       Prints the list to build with: $RENDEZVOUS when set, else the
#       repository variable CONCORD_RENDEZVOUS (the one CI builds with).
#       An empty result is an error unless --no-rendezvous is given.
#
#   scripts/release-rendezvous.sh check LIST FILE...
#       Fails unless every FILE carries every comma-separated address of
#       LIST. An .apk is opened, and each native library is checked, since
#       they are compressed inside it.
#
#   scripts/release-rendezvous.sh ice LIST
#       Fails unless the rendezvous of LIST hands a client a call server: its
#       gateway's /turn lists a stun: or a turn: URL. That is the request the
#       app makes at every call start (internal/app/ice.go), to the same host
#       it works out the same way. A release whose rendezvous answers 404
#       there gives every install no STUN answer and no relay, and a call
#       between two networks then offers local addresses and never connects:
#       0.69.14 and 0.69.15 were published like that. Credentials in the
#       answer are not printed.
#
#   scripts/release-rendezvous.sh relay [--staged] LIST
#       Fails if a relay that rendezvous lists does not carry media. Listing
#       one is not the proof: in July 2026 the relay authenticated, allocated
#       and delivered nothing, and every check that stopped at the list or at
#       the allocation called it healthy. This takes two allocations on each
#       relay, as the two ends of a call do, and sends datagrams between them
#       (cmd/relayprobe). A rendezvous that lists no relay passes: whether a
#       release may go out without one is ice's question. With --staged it
#       asks for the relay a node runs but does not list yet (/turn?staged=1),
#       and none is then a failure: this is the check to pass before
#       CONCORD_TURN_ADVERTISE=1 is set on a node.
set -euo pipefail

RELEASE_REPO="${RELEASE_REPO:-ZahakJ/concord}"

resolve() {
  local allow_none="" v
  [[ "${1:-}" == "--no-rendezvous" ]] && allow_none=1
  if [[ -n "${RENDEZVOUS:-}" ]]; then
    v="$RENDEZVOUS"
  else
    v=$(gh variable get CONCORD_RENDEZVOUS --repo "$RELEASE_REPO" 2>/dev/null || true)
  fi
  v=$(printf '%s' "$v" | tr -d '[:space:]')
  if [[ -z "$v" && -z "$allow_none" ]]; then
    echo "error: no rendezvous to build in: RENDEZVOUS is unset and the repository variable CONCORD_RENDEZVOUS is empty or unreadable." >&2
    echo "error: a release without one finds nobody on a fresh install; pass --no-rendezvous only if that is meant." >&2
    return 1
  fi
  local a
  IFS=',' read -ra addrs <<<"$v"
  for a in "${addrs[@]}"; do
    [[ "$a" == /* && "$a" == */p2p/* ]] || { echo "error: $a is not a rendezvous multiaddr (/…/p2p/<id>)" >&2; return 1; }
  done
  printf '%s\n' "$v"
}

carries() { # file addr: does this file hold addr
  grep -q -a -F -- "$2" "$1"
}

check() {
  local list="${1:?usage: release-rendezvous.sh check LIST FILE...}"
  shift
  [[ $# -gt 0 ]] || { echo "error: no files to check" >&2; return 1; }
  local bad=0 f a lib libs addrs
  IFS=',' read -ra addrs <<<"$list"
  for f in "$@"; do
    if [[ "$f" == *.apk ]]; then
      libs=$(unzip -Z1 "$f" | grep -E '^lib/.*libgojni\.so$' || true)
      [[ -n "$libs" ]] || { echo "error: $f has no libgojni.so to check" >&2; bad=1; continue; }
      # Each library is read out to a file first: grep -q on a pipe stops at
      # the first match, and under pipefail the unzip it cut off fails the
      # check of a library that does carry the address.
      local tmp
      tmp=$(mktemp)
      while IFS= read -r lib; do
        unzip -p "$f" "$lib" >"$tmp"
        for a in "${addrs[@]}"; do
          carries "$tmp" "$a" || { echo "error: $f ($lib) does not carry $a" >&2; bad=1; }
        done
      done <<<"$libs"
      rm -f "$tmp"
    else
      for a in "${addrs[@]}"; do
        carries "$f" "$a" || { echo "error: $f does not carry $a" >&2; bad=1; }
      done
    fi
  done
  [[ $bad -eq 0 ]] && echo "==> every asset carries the ${#addrs[@]} rendezvous address(es)"
  return $bad
}

gateway() { # LIST: the https origin the app asks, the first dns name in LIST
  local a i
  IFS=',' read -ra addrs <<<"$1"
  for a in "${addrs[@]}"; do
    IFS='/' read -ra f <<<"$a"
    for ((i = 0; i + 1 < ${#f[@]}; i++)); do
      case "${f[i]}" in dns | dns4 | dns6) printf 'https://%s\n' "${f[i + 1]}"; return 0 ;; esac
    done
  done
  return 1
}

ice() {
  local list="${1:?usage: release-rendezvous.sh ice LIST}" base body code kinds
  base=$(gateway "$list") || { echo "error: no dns name in $list, so the app has no gateway to ask for call servers" >&2; return 1; }
  body=$(mktemp)
  code=$(curl -s -m 20 --retry 2 -o "$body" -w '%{http_code}' "$base/turn" || true)
  # Only the kinds of server are read out of the answer; the relay's
  # credentials stay in the temporary file, which is removed.
  kinds=$(python3 -I -c '
import json, sys
try:
    servers = json.load(open(sys.argv[1])).get("iceServers") or []
except Exception:
    servers = []
kinds = set()
for s in servers:
    urls = s.get("urls") or []
    for u in [urls] if isinstance(urls, str) else urls:
        k = str(u).split(":", 1)[0].lower()
        if k in ("stun", "stuns", "turn", "turns"):
            kinds.add(k)
print(" ".join(sorted(kinds)))
' "$body" 2>/dev/null || true)
  rm -f "$body"
  if [[ "$code" != 200 || -z "$kinds" ]]; then
    echo "error: $base/turn answered ${code:-nothing} and lists no STUN server and no relay." >&2
    echo "error: every install of this release would start its calls with no call server: local addresses only, no connection across networks." >&2
    echo "error: turn on the rendezvous's STUN responder or relay (infra/rendezvous/fly.rendezvous.toml) and try again; publish-release.sh --no-call-servers publishes anyway." >&2
    return 1
  fi
  echo "==> $base/turn offers: $kinds"
}

relay() {
  local staged="" base rc=0
  [[ "${1:-}" == "--staged" ]] && { staged=--staged; shift; }
  local list="${1:?usage: release-rendezvous.sh relay [--staged] LIST}"
  base=$(gateway "$list") || { echo "error: no dns name in $list, so the app has no gateway to ask for call servers" >&2; return 1; }
  # RELAYPROBE names another probe binary (the tests stub it).
  local -a probe=(go run ./cmd/relayprobe)
  [[ -n "${RELAYPROBE:-}" ]] && probe=("$RELAYPROBE")
  "${probe[@]}" $staged "$base" || rc=$?
  case $rc in
    0) echo "==> every relay $base lists carries media" ;;
    3)
      if [[ -n "$staged" ]]; then
        echo "error: $base runs no relay to prove (/turn?staged=1 lists none)." >&2
        return 1
      fi
      echo "==> $base lists no relay: a call that cannot connect directly needs a member's computer"
      ;;
    *)
      echo "error: a relay that $base hands to every install does not carry media." >&2
      echo "error: a call that needs it would connect its signalling and stay silent; with a guest, or with the caller's IP hidden, every call would." >&2
      echo "error: take the relay off the list (unset CONCORD_TURN_ADVERTISE on the node) or repair it, and try again." >&2
      return 1
      ;;
  esac
}

case "${1:-}" in
  relay) shift; relay "$@" ;;
  resolve) shift; resolve "$@" ;;
  check) shift; check "$@" ;;
  ice) shift; ice "$@" ;;
  *) echo "usage: release-rendezvous.sh resolve [--no-rendezvous] | check LIST FILE... | ice LIST | relay [--staged] LIST" >&2; exit 2 ;;
esac
