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
echo "release-rendezvous: ok"
