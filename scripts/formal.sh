#!/usr/bin/env bash
# Runs the formal models under docs/formal/ and fails unless every lemma is
# verified. `make formal` and the `formal` CI job both call this.
#
# The tools are pinned. If the pinned tamarin-prover is not on PATH, the
# release binaries are fetched into $FORMAL_TOOLS (default .formal-tools),
# checked against the hashes below, and used from there. Nothing is installed
# system-wide and nothing needs root.
#
#   scripts/formal.sh            prove everything
#   scripts/formal.sh --tools    only fetch and check the tools
set -euo pipefail

TAMARIN_VERSION=1.12.0
TAMARIN_SHA256=201be06f469e47cff554df6ca93db8366fc2c69d70c61fcbd1370a1074b469c6
MAUDE_VERSION=3.5.1
MAUDE_SHA256=72ed1ca87e3b3d0dfc6ee1436baf154bf04c45ff97d521bec040c5e8dfc8f92c

root=$(cd "$(dirname "$0")/.." && pwd)
tools=${FORMAL_TOOLS:-$root/.formal-tools}
# Proof search is memory-hungry. Four threads keeps it inside 4 GiB here.
threads=${FORMAL_THREADS:-4}
# Optional GHC heap cap, e.g. FORMAL_HEAP=2g. A lemma that hits it fails.
heap=${FORMAL_HEAP:+-M$FORMAL_HEAP}

have_pinned() {
	command -v tamarin-prover >/dev/null 2>&1 && command -v maude >/dev/null 2>&1 &&
		tamarin-prover --version 2>/dev/null | grep -q "tamarin-prover $TAMARIN_VERSION" &&
		[ "$(maude --version 2>/dev/null)" = "$MAUDE_VERSION" ]
}

fetch() { # url sha256 dest
	curl -fsSL --retry 3 -o "$3" "$1"
	echo "$2  $3" | sha256sum -c - >/dev/null || { echo "formal: $3 does not match its pinned hash" >&2; exit 1; }
}

if ! have_pinned; then
	if [ "$(uname -s)-$(uname -m)" != "Linux-x86_64" ]; then
		echo "formal: need tamarin-prover $TAMARIN_VERSION and maude $MAUDE_VERSION on PATH (no pinned binaries for this platform)" >&2
		exit 1
	fi
	if [ ! -x "$tools/tamarin-prover" ] || [ ! -x "$tools/maude" ]; then
		mkdir -p "$tools"
		tmp=$(mktemp -d "$tools/dl.XXXXXX")
		fetch "https://github.com/tamarin-prover/tamarin-prover/releases/download/$TAMARIN_VERSION/tamarin-prover-$TAMARIN_VERSION-linux64-ubuntu.tar.gz" "$TAMARIN_SHA256" "$tmp/tamarin.tar.gz"
		fetch "https://github.com/maude-lang/Maude/releases/download/Maude$MAUDE_VERSION/Maude-$MAUDE_VERSION-linux-x86_64.zip" "$MAUDE_SHA256" "$tmp/maude.zip"
		tar -xzf "$tmp/tamarin.tar.gz" -C "$tools"
		unzip -qo "$tmp/maude.zip" -d "$tools"
		chmod +x "$tools/tamarin-prover" "$tools/maude"
		rm -rf "$tmp"
	fi
	export PATH="$tools:$PATH"
	have_pinned || { echo "formal: the fetched tools do not report the pinned versions" >&2; exit 1; }
fi
echo "formal: tamarin-prover $TAMARIN_VERSION, maude $MAUDE_VERSION"
[ "${1:-}" = "--tools" ] && exit 0

fail=0
tam() { tamarin-prover --derivcheck-timeout=0 -c=60 "$@" +RTS "-N$threads" $heap -RTS; }
summary() { grep -E '^  [A-Za-z0-9_]+ \((all-traces|exists-trace)\)' "$1" | sed 's/^  //'; }

# prove <theory> <lemma list> <all|each> [tamarin flags]: every lemma in the
# list must be reported verified, and the theory must hold no lemma outside
# the list. "all" proves the theory in one process. "each" starts a process
# per lemma: the precomputation is repeated, but the memory of one proof is
# returned before the next, which keeps the larger variant under 4 GiB.
prove() {
	theory=$1 want=$2 mode=$3
	shift 3
	log=$(mktemp)
	echo "formal: $theory $*"
	# The lemmas the theory holds, without proving anything.
	if ! tam "$@" "$root/docs/formal/$theory" >"$log" 2>&1; then
		tail -n 40 "$log" >&2
		echo "formal: tamarin-prover cannot load $theory" >&2
		fail=1
		return
	fi
	held=$(summary "$log" | awk '{print $1}')
	if [ "$held" != "$(grep -v '^$' "$want")" ]; then
		echo "formal: the lemmas of $theory $* are not those of $(basename "$want"):" >&2
		diff <(echo "$held") <(grep -v '^$' "$want") >&2 || true
		fail=1
		return
	fi
	: >"$log.sum"
	if [ "$mode" = all ]; then
		if ! tam "$@" --prove "$root/docs/formal/$theory" >"$log" 2>&1; then
			tail -n 40 "$log" >&2
			echo "formal: tamarin-prover failed on $theory $*" >&2
		fi
		summary "$log" >"$log.sum"
	else
		while read -r lemma; do
			tam "$@" "--prove=$lemma" "$root/docs/formal/$theory" >"$log" 2>&1 || true
			summary "$log" | grep "^$lemma " >>"$log.sum" || echo "$lemma: no result (killed or timed out)" >>"$log.sum"
			tail -n 1 "$log.sum"
		done <"$want"
	fi
	[ "$mode" = all ] && cat "$log.sum"
	while read -r lemma; do
		grep -q "^$lemma (.*): verified" "$log.sum" || { echo "formal: NOT VERIFIED: $lemma ($theory $*)" >&2; fail=1; }
	done <"$want"
	rm -f "$log" "$log.sum"
}

prove dm-handshake.spthy "$root/docs/formal/dm-handshake.lemmas" all
prove dm-handshake.spthy "$root/docs/formal/dm-handshake.pqfix.lemmas" each -DPQFIX
prove dm-envelope.spthy "$root/docs/formal/dm-envelope.lemmas" all
prove pages.spthy "$root/docs/formal/pages.lemmas" each
prove pages.spthy "$root/docs/formal/pages.device.lemmas" each -DDEVICE

[ "$fail" = 0 ] || exit 1
echo "formal: every lemma verified"
