#!/usr/bin/env bash
# scripts/release-rendezvous.sh on fixtures: a stub gh and fake assets.
set -euo pipefail
S="$(cd "$(dirname "$0")" && pwd)/release-rendezvous.sh"
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
A=/dns4/rdv.example.com/tcp/4001/p2p/12D3KooWExample
B=/dns/rdv.example.com/tcp/443/tls/ws/p2p/12D3KooWExample
fail() { echo "FAIL: $*" >&2; exit 1; }

mkdir "$T/bin"
cat >"$T/bin/gh" <<'EOF'
#!/bin/sh
printf '%s\n' "$GH_VALUE"
EOF
chmod +x "$T/bin/gh"
export PATH="$T/bin:$PATH"

# RENDEZVOUS wins; unset, the repository variable is read.
[[ $(RENDEZVOUS="$A" GH_VALUE="$B" "$S" resolve) == "$A" ]] || fail "RENDEZVOUS not preferred"
[[ $(env -u RENDEZVOUS GH_VALUE="$A,$B" "$S" resolve) == "$A,$B" ]] || fail "repository variable not read"
# Empty is refused, unless asked for.
if env -u RENDEZVOUS GH_VALUE="" "$S" resolve 2>/dev/null; then fail "empty rendezvous accepted"; fi
[[ -z $(env -u RENDEZVOUS GH_VALUE="" "$S" resolve --no-rendezvous) ]] || fail "--no-rendezvous not empty"
# Something that is not a multiaddr is refused.
if RENDEZVOUS="rdv.example.com:4001" "$S" resolve 2>/dev/null; then fail "a host:port accepted"; fi

# Plain binaries: each address, in each file.
printf 'xx%s,%syy' "$A" "$B" >"$T/both"
printf 'xx%syy' "$A" >"$T/one"
: >"$T/none"
"$S" check "$A,$B" "$T/both" >/dev/null || fail "a file with both refused"
if "$S" check "$A,$B" "$T/both" "$T/one" 2>/dev/null; then fail "a file missing the door accepted"; fi
if "$S" check "$A" "$T/none" 2>/dev/null; then fail "a file with none accepted"; fi

# An APK: its compressed libgojni.so is read out.
mkapk() { # name content
  python3 - "$T/$1" "$2" <<'EOF'
import os, sys, zipfile
with zipfile.ZipFile(sys.argv[1], "w", zipfile.ZIP_DEFLATED) as z:
    z.writestr("classes.dex", "dex")
    if sys.argv[2] != "-":
        # The list early in a library much larger than a pipe's buffer, as in
        # a real libgojni.so: a check that stops reading at the first match
        # must not fail for it.
        z.writestr("lib/arm64-v8a/libgojni.so", b"pad" * 4000 + sys.argv[2].encode() + os.urandom(4 << 20))
EOF
}
mkapk good.apk "$A,$B"
mkapk bare.apk ""
mkapk nolib.apk -
"$S" check "$A,$B" "$T/good.apk" >/dev/null || fail "a good APK refused"
if "$S" check "$A,$B" "$T/bare.apk" 2>/dev/null; then fail "an APK without the list accepted"; fi
if "$S" check "$A" "$T/nolib.apk" 2>/dev/null; then fail "an APK without libgojni.so accepted"; fi

# The rendezvous hands out a call server: a stub curl answers for it.
cat >"$T/bin/curl" <<'EOF'
#!/bin/sh
# -o FILE receives $CURL_BODY, the status goes to stdout, the URL to $CURL_ASKED.
while [ $# -gt 0 ]; do
  case "$1" in -o) out="$2"; shift ;; http*) printf '%s' "$1" >"$CURL_ASKED" ;; esac
  shift
done
printf '%s' "$CURL_BODY" >"$out"
printf '%s' "$CURL_CODE"
EOF
chmod +x "$T/bin/curl"
export CURL_ASKED="$T/asked"
STUN='{"iceServers":[{"urls":["stun:rdv.example.com:3478"]}],"ttl":3600}'
TURN='{"iceServers":[{"urls":["turn:rdv.example.com:3478?transport=tcp"],"username":"1700000000","credential":"SECRETPASS"}],"ttl":3600}'
out=$(CURL_CODE=200 CURL_BODY="$STUN" "$S" ice "$A,$B") || fail "a rendezvous with a STUN responder refused"
[[ $(cat "$T/asked") == "https://rdv.example.com/turn" ]] || fail "asked $(cat "$T/asked"), not the gateway's /turn"
out=$(CURL_CODE=200 CURL_BODY="$TURN" "$S" ice "$B" 2>&1) || fail "a rendezvous with a relay refused"
[[ "$out" == *turn* && "$out" != *SECRETPASS* && "$out" != *1700000000* ]] || fail "the relay's credentials were printed: $out"
if CURL_CODE=404 CURL_BODY="404 page not found" "$S" ice "$A" 2>/dev/null; then fail "a rendezvous with no /turn accepted"; fi
if CURL_CODE=200 CURL_BODY='{"iceServers":[],"ttl":3600}' "$S" ice "$A" 2>/dev/null; then fail "an empty list of call servers accepted"; fi
if CURL_CODE=200 CURL_BODY='{"iceServers":[{"urls":["https://rdv.example.com"]}]}' "$S" ice "$A" 2>/dev/null; then fail "a list with no stun: or turn: URL accepted"; fi
if CURL_CODE=000 CURL_BODY="" "$S" ice "$A" 2>/dev/null; then fail "an unreachable gateway accepted"; fi
if CURL_CODE=200 CURL_BODY="$STUN" "$S" ice "/ip4/203.0.113.7/tcp/4001/p2p/12D3KooWExample" 2>/dev/null; then fail "a list with no dns name accepted"; fi

# A listed relay must carry media: a stub probe answers for it.
cat >"$T/bin/relayprobe" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >"$PROBE_ASKED"
exit "$PROBE_CODE"
EOF
chmod +x "$T/bin/relayprobe"
export RELAYPROBE="$T/bin/relayprobe" PROBE_ASKED="$T/probe-asked"
PROBE_CODE=0 "$S" relay "$A,$B" >/dev/null || fail "a relay that carries media refused"
[[ $(cat "$T/probe-asked") == "https://rdv.example.com" ]] || fail "probed $(cat "$T/probe-asked"), not the gateway"
PROBE_CODE=3 "$S" relay "$A" >/dev/null || fail "a rendezvous that lists no relay refused by the relay check"
if PROBE_CODE=1 "$S" relay "$A" 2>/dev/null; then fail "a relay that carries nothing accepted"; fi
PROBE_CODE=0 "$S" relay --staged "$A" >/dev/null || fail "a staged relay that carries media refused"
[[ $(cat "$T/probe-asked") == "--staged https://rdv.example.com" ]] || fail "the staged probe asked: $(cat "$T/probe-asked")"
if PROBE_CODE=3 "$S" relay --staged "$A" 2>/dev/null; then fail "a staged check with no relay to prove accepted"; fi
if PROBE_CODE=1 "$S" relay --staged "$A" 2>/dev/null; then fail "a staged relay that carries nothing accepted"; fi
echo "release-rendezvous: ok"
