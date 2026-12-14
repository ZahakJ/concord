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

case "${1:-}" in
  resolve) shift; resolve "$@" ;;
  check) shift; check "$@" ;;
  *) echo "usage: release-rendezvous.sh resolve [--no-rendezvous] | check LIST FILE..." >&2; exit 2 ;;
esac
