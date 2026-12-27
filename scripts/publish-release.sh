#!/usr/bin/env bash
#
# Local release publisher — the ZERO-GitHub-compute path.
#
# GitHub Actions bills macOS runners at a 10x minute multiplier, so
# CI-building each release was burning real money. This script replaces that
# for the common case: it builds everything THIS machine can build (web
# binaries for all OSes via cross-compilation, the native Linux and Windows
# desktop apps, the Windows installer), checksums and signs it, and uploads it
# to this repository's releases with `gh` — GitHub only stores the files.
#
# Windows/macOS native desktop apps still need their own OS: run the `release`
# workflow manually (workflow_dispatch) when billing headroom exists, or build
# on that machine and `gh release upload` the extra assets afterward.
#
# Usage:
#   scripts/publish-release.sh vX.Y.Z [notes-file.md]
#   scripts/publish-release.sh --dev vX.Y.Z-dev.N [notes-file.md]
#   --no-rendezvous (before the version) publishes a build that names no node.
#   --no-call-servers (before the version) publishes although the rendezvous
#   hands out no STUN server and no relay (see below).
#
# --dev publishes a build for the Dev update channel: a GitHub PRERELEASE that
# never becomes "latest", so Stable devices (which read /releases/latest) never
# see it. It is built, checksummed and signed exactly like a release, with the
# same key. Its asset names carry the version without the leading "v"
# (concord-linux-amd64-1.2.0-dev.3): a build from before the dev channel reads
# "v1.2.0" out of "-v1.2.0-dev.3" and would accept the asset re-uploaded under
# the v1.2.0 tag; with no "v" it finds no version and refuses it
# (internal/bridge/update.go, devAssetVersionRe). The Android APK is already
# named that way (concord-1.2.0-dev.3-android.apk), and its versionCode is
# computed so that it sits below the release that follows (version-code.mjs).
set -euo pipefail
cd "$(dirname "$0")/.."

DEV=""
NO_RDV=""
NO_ICE=""
while [[ "${1:-}" == --* ]]; do
  case "$1" in
    --dev) DEV=1 ;;
    --no-rendezvous) NO_RDV="--no-rendezvous" ;;
    --no-call-servers) NO_ICE=1 ;;
    *) echo "error: unknown option $1" >&2; exit 1 ;;
  esac
  shift
done
# A build that asks for a staged relay is a development build (Makefile,
# DEV_STAGED_RELAY): make would take the variable from this environment.
if [[ -n "${DEV_STAGED_RELAY:-}" ]]; then
  echo "error: DEV_STAGED_RELAY is set; a release must not ask for a relay its rendezvous has not advertised" >&2
  exit 1
fi
VERSION="${1:?usage: publish-release.sh [--dev] [--no-rendezvous] [--no-call-servers] vX.Y.Z[-dev.N] [notes-file.md]}"
NOTES_FILE="${2:-}"
RELEASE_REPO="ZahakJ/concord"

if [[ -n "$DEV" ]]; then
  [[ "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+-dev\.[1-9][0-9]*$ ]] || { echo "error: a dev version must look like v0.9.0-dev.1" >&2; exit 1; }
else
  [[ "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "error: version must look like v0.9.0 (dev builds: --dev v0.9.0-dev.1)" >&2; exit 1; }
fi
command -v gh >/dev/null || { echo "error: needs the gh CLI, authenticated" >&2; exit 1; }

# The site's download buttons name the version in their URLs, so a release the
# site was not stamped for leaves the front page offering the previous one.
# A dev build is not on the site: the site keeps offering the release.
if [[ -z "$DEV" ]] && ! grep -q "releases/download/$VERSION/" docs/index.html; then
  echo "error: docs/index.html does not link $VERSION; run scripts/stamp-site.sh $VERSION and commit it first" >&2
  exit 1
fi

# The GPU render check (scripts/gpu-check.mjs) must have passed on this very
# commit: the built app scrolled on the real GPU, every frame checked for
# bands and flicker, layers held to a budget, once under video-memory
# pressure. A full-width band drawn wrong under memory pressure shipped once
# (2026-12-26) because nothing looked at real frames. A skipped check (a game
# on the card) is not a pass: run it again when the card is free.
if [[ -z "$DEV" ]]; then
  GPU_LAST=.dev/gpu-check/last.json
  [[ -f "$GPU_LAST" ]] || { echo "error: no GPU render check on record; run: node scripts/gpu-check.mjs" >&2; exit 1; }
  GPU_STATUS=$(node -e 'const r=require("./"+process.argv[1]); console.log(r.status+" "+r.pressure+" "+r.commit)' "$GPU_LAST")
  [[ "$GPU_STATUS" == "pass ran $(git rev-parse HEAD)" ]] || { echo "error: the GPU render check, with its pressure run, has not passed on HEAD ($GPU_STATUS); run: node scripts/gpu-check.mjs when the card is free" >&2; exit 1; }
  echo "==> GPU render check passed on $(git rev-parse --short HEAD)"
fi

# The rendezvous built in to every binary of this release (see the Makefile's
# RENDEZVOUS): $RENDEZVOUS, else the repository variable CONCORD_RENDEZVOUS.
# An empty one is refused unless --no-rendezvous is given: a build that names
# no node finds nobody on a fresh install (scripts/release-rendezvous.sh).
RENDEZVOUS=$(scripts/release-rendezvous.sh resolve $NO_RDV)
RDV_X="-X github.com/ZahakJ/concord/internal/version.Rendezvous=$RENDEZVOUS"
echo "==> built-in rendezvous: ${RENDEZVOUS:-none}"
# That rendezvous must hand a client a call server, asked the way the app asks
# at every call start. One that does not leaves every install of this release
# with no STUN answer and no relay, and its calls between two networks never
# connect. Checked before anything is built: it fails in a second.
if [[ -n "$RENDEZVOUS" ]]; then
  if [[ -n "$NO_ICE" ]]; then
    scripts/release-rendezvous.sh ice "$RENDEZVOUS" || echo "==> WARNING: publishing anyway (--no-call-servers): calls from this release connect only on one network or through a member's computer" >&2
  else
    scripts/release-rendezvous.sh ice "$RENDEZVOUS"
  fi
  # A relay on that list must carry media, proved by carrying some: one that
  # is listed and dead silences every call that needs it. Never waived.
  scripts/release-rendezvous.sh relay "$RENDEZVOUS"
fi
echo "==> building web release binaries ($VERSION)"
make release VERSION="$VERSION" RENDEZVOUS="$RENDEZVOUS"

# Native Linux desktop app — buildable right here when the WebView dev package
# is present; skipped (with a note) otherwise.
if pkg-config --exists webkit2gtk-4.1 2>/dev/null; then
  echo "==> building native Linux desktop app"
  go build -tags "wails desktop production webkit2_41" -trimpath \
    -ldflags "-X github.com/ZahakJ/concord/internal/version.Version=$VERSION $RDV_X" \
    -o "dist-release/concord-desktop-linux-$VERSION" ./cmd/concord-app
else
  echo "==> webkit2gtk-4.1 not found; skipping the native Linux desktop build"
fi

# Native WINDOWS desktop app — the one Wails target that cross-compiles from
# Linux (its WebView2 backend is pure Go, no cgo). -H windowsgui hides the
# console; the goversioninfo .syso stamps icon + version resource. macOS's
# .app still needs a Mac (or the manual CI workflow).
echo "==> cross-building native Windows desktop app"
# goversioninfo runs in the package dir: the .syso links only from there, and
# the icon and manifest paths in versioninfo.json are relative to it.
(cd cmd/concord-app && go run github.com/josephspurrier/goversioninfo/cmd/goversioninfo@v1.7.0 -64 \
  -o resource_windows_amd64.syso build/versioninfo.json)
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath \
  -tags "wails desktop production" \
  -ldflags "-s -w -H windowsgui -X github.com/ZahakJ/concord/internal/version.Version=$VERSION $RDV_X" \
  -o "dist-release/concord-desktop-windows-$VERSION.exe" ./cmd/concord-app
rm -f cmd/concord-app/resource_windows_amd64.syso

# Windows one-click INSTALLER (Concord-Setup-*.exe): NSIS compiled under wine
# (fully user-space; the portable NSIS zip is cached on first use). The name
# deliberately carries no OS keyword so the in-app updater can never mistake
# the installer for the app binary.
NSIS_DIR="$HOME/.cache/concord-nsis/nsis-3.11"
if command -v wine >/dev/null; then
  if [[ ! -x "$NSIS_DIR/makensis.exe" && ! -f "$NSIS_DIR/makensis.exe" ]]; then
    echo "==> fetching portable NSIS"
    mkdir -p "$HOME/.cache/concord-nsis"
    curl -sL --max-time 180 -o "$HOME/.cache/concord-nsis/nsis.zip" \
      "https://downloads.sourceforge.net/project/nsis/NSIS%203/3.11/nsis-3.11.zip" &&
      python3 -c "import zipfile;zipfile.ZipFile('$HOME/.cache/concord-nsis/nsis.zip').extractall('$HOME/.cache/concord-nsis')" || true
  fi
  if [[ -f "$NSIS_DIR/makensis.exe" ]]; then
    echo "==> building Windows installer (Concord-Setup-$VERSION.exe)"
    WINEDEBUG=-all wine "$NSIS_DIR/makensis.exe" \
      "/DVERSION=$VERSION" \
      "/DEXE=$(winepath -w "dist-release/concord-desktop-windows-$VERSION.exe")" \
      "/DICON=$(winepath -w cmd/concord-app/build/windows/icon.ico)" \
      "/DOUT=$(winepath -w "dist-release/Concord-Setup-$VERSION.exe")" \
      "$(winepath -w cmd/concord-app/build/windows/installer.nsi)" >/dev/null
    ls -lh "dist-release/Concord-Setup-$VERSION.exe"
  else
    echo "!!! NSIS unavailable — release will lack the Windows installer" >&2
  fi
else
  echo "!!! wine unavailable — release will lack the Windows installer" >&2
fi

# Android: ship the sideload APK when it's been built for THIS version
# (`make android-app VERSION=vX.Y.Z`, which computes the versionCode).
# Missing APK is a loud warning, not a failure — but don't let Android
# silently fall out of releases again.
APK="apps/mobile/android/app/build/outputs/apk/release/concord-${VERSION#v}-android.apk"
if [[ -f "$APK" ]]; then
  # The APK's versionCode must be the one computed from the version
  # (scripts/version-code.mjs): a dev APK at or above its release's code would
  # leave every Dev user on Android unable to install that release.
  want=$(node scripts/version-code.mjs "$VERSION")
  AAPT2=$(command -v aapt2 || ls -1d "${ANDROID_HOME:-$HOME/Android/Sdk}"/build-tools/*/aapt2 2>/dev/null | sort -V | tail -1 || true)
  [[ -n "$AAPT2" && -x "$AAPT2" ]] || { echo "error: aapt2 is needed to read $APK's versionCode" >&2; exit 1; }
  got=$("$AAPT2" dump badging "$APK" | sed -n "s/.*versionCode='\([0-9]*\)'.*/\1/p" | head -1)
  if [[ "$got" != "$want" ]]; then
    echo "error: $APK has versionCode '${got}', but $VERSION is $want; rebuild with: make android-app VERSION=$VERSION" >&2
    exit 1
  fi
  echo "==> APK versionCode $got"
  cp "$APK" dist-release/
  echo "==> including $(basename "$APK")"
else
  echo "!!! NO ANDROID APK for $VERSION — run: make android-app VERSION=$VERSION RENDEZVOUS=\"$RENDEZVOUS\"" >&2
fi

# No asset may carry the e2e suite's test methods (build tag e2ehooks), which
# can send forged Discord origins; `make release` checks its own binaries, and
# this checks the desktop builds too.
if grep -l -a -F E2EForgeMirrored dist-release/*; then
  echo "error: a release asset was built with the e2ehooks test methods" >&2
  exit 1
fi
# The APK's native libraries are compressed inside it, so a raw grep cannot
# see them: each one is read out of the archive and checked.
for apk in dist-release/*.apk; do
  [[ -f "$apk" ]] || continue
  command -v unzip >/dev/null || { echo "error: unzip is needed to check $apk for the e2ehooks test methods" >&2; exit 1; }
  libs=$(unzip -Z1 "$apk" | grep -E '^lib/.*\.so$' || true)
  [[ -n "$libs" ]] || { echo "error: $apk has no native libraries to check" >&2; exit 1; }
  while IFS= read -r lib; do
    if unzip -p "$apk" "$lib" | grep -q -a -F E2EForgeMirrored; then
      echo "error: $apk ($lib) was built with the e2ehooks test methods" >&2
      exit 1
    fi
  done <<<"$libs"
done
# Dev assets drop the "v" from their version stamp (see the header), before
# anything is checksummed, so SHA256SUMS and its signature name the final files.
if [[ -n "$DEV" ]]; then
  for f in dist-release/*"$VERSION"*; do
    [[ -e "$f" ]] || continue
    mv -- "$f" "${f//$VERSION/${VERSION#v}}"
  done
  if ls dist-release | grep -F -q -- "$VERSION"; then
    echo "error: a dev asset still carries the v-prefixed version" >&2
    exit 1
  fi
fi
# Every binary and the APK carry each address the release was built with; an
# APK built apart with another RENDEZVOUS, or none, is caught here. The
# installer is left out: it holds the desktop exe compressed, and that exe is
# checked itself.
if [[ -n "$RENDEZVOUS" ]]; then
  scripts/release-rendezvous.sh check "$RENDEZVOUS" $(ls -d dist-release/* | grep -vE '\.(md|sig)$|/SHA256SUMS$|/Concord-Setup-')
fi
cp docs/WINDOWS.md dist-release/
(cd dist-release && sha256sum $(ls | grep -v '^SHA256SUMS$') > SHA256SUMS)

# Sign the manifest. SHA256SUMS covers every asset, so one signature
# authenticates the whole release — and clients verify the signature BEFORE
# trusting any hash in it. A release published without this is one that
# signature-enforcing builds will refuse, so fail loudly rather than shipping
# something nobody can install.
if go run ./cmd/releasekey sign dist-release/SHA256SUMS; then
  echo "==> manifest signed"
else
  echo "!!! could not sign SHA256SUMS — run 'make release-keygen' first." >&2
  echo "!!! publishing unsigned would leave signed builds unable to update." >&2
  exit 1
fi
echo && ls -lh dist-release/ && echo

echo "==> publishing $VERSION to $RELEASE_REPO${DEV:+ (dev prerelease)}"
# Create the release EMPTY, then upload assets one-by-one with retries.
# (`gh release create` with assets rolls the whole release back if any single
# upload hiccups — and large uploads DO hiccup with transient TLS resets.)
# A dev build is created as a DRAFT prerelease and made visible only once every
# asset is up, so the Dev channel never sees it half-uploaded; --latest=false
# keeps "latest" on the release it was on.
KIND=()
[[ -n "$DEV" ]] && KIND=(--prerelease --latest=false --draft)
if ! gh release view "$VERSION" --repo "$RELEASE_REPO" >/dev/null 2>&1; then
  if [[ -n "$NOTES_FILE" ]]; then
    gh release create "$VERSION" --repo "$RELEASE_REPO" --title "Concord $VERSION" --notes-file "$NOTES_FILE" "${KIND[@]}"
  else
    gh release create "$VERSION" --repo "$RELEASE_REPO" --title "Concord $VERSION" --notes "Concord $VERSION" "${KIND[@]}"
  fi
elif [[ -n "$DEV" ]]; then
  # Re-running onto an existing dev release: it must still be a prerelease.
  [[ "$(gh release view "$VERSION" --repo "$RELEASE_REPO" --json isPrerelease -q .isPrerelease)" == "true" ]] ||
    { echo "error: $VERSION exists and is not a prerelease" >&2; exit 1; }
fi
for f in dist-release/*; do
  ok=""
  for try in 1 2 3 4 5; do
    if gh release upload "$VERSION" "$f" --repo "$RELEASE_REPO" --clobber; then
      ok=1
      echo "uploaded: $(basename "$f")"
      break
    fi
    echo "upload hiccup ($try/5): $(basename "$f") — retrying" >&2
    sleep 2
  done
  [[ -n "$ok" ]] || { echo "error: gave up on $(basename "$f")" >&2; exit 1; }
done

if [[ -n "$DEV" ]]; then
  gh release edit "$VERSION" --repo "$RELEASE_REPO" --draft=false --prerelease --latest=false
fi
echo "done: https://github.com/$RELEASE_REPO/releases/tag/$VERSION (built-in rendezvous: ${RENDEZVOUS:-none})"
