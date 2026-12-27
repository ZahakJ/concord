# Maintainer runbook

Everything a maintainer needs that a user does not: building each front end from
source, running a handful of peers side by side, standing up your own rendezvous
node, and cutting a signed release.

Day-to-day contribution flow, code style and pull-request expectations live in
[CONTRIBUTING.md](../.github/CONTRIBUTING.md). How any of this works lives in
[DESIGN.md](DESIGN.md).

## Prerequisites

| For | You need |
|---|---|
| The browser-served build, tests, releases | Go (the version in `go.mod`) and Node 22+ |
| The native desktop window (`make gui`) | `webkit2gtk-4.1` and cgo |
| The Windows installer in a release | `wine` (NSIS is fetched and cached on first use) |
| Publishing a release | the `gh` CLI, authenticated, with write access to this repo |
| App icons (`make icons`) | ImageMagick |
| Android | gomobile, `ANDROID_HOME` with an NDK, a JDK 17–21 on `JAVA_HOME` |
| iOS | macOS with Xcode |

Nothing else is fetched at build time. The MLS library is vendored under
`third_party/mls-go` with a `replace` in `go.mod`.

## Building

`make help` lists every target. The ones that matter:

```sh
make web     # browser-served binary -> bin/concord-web, then open :8787
make gui     # native desktop window -> bin/concord-gui
make cli     # headless client       -> bin/concord
make rendezvous   # the untrusted node -> bin/rendezvous
```

Both app targets rebuild the frontend first, and that ordering is not optional:
the UI is embedded in the Go binary, so a bare `go build` without a fresh
`frontend/dist` silently ships the previous UI.

`make gui` applies the build tags that select the native variant
(`wails desktop production webkit2_41`). A plain `go build` or `go run ./cmd/concord-app` builds
the browser variant.

`make release VERSION=vX.Y.Z` cross-compiles the zero-dependency web binaries
into `dist-release/`. It publishes nothing and builds no desktop app; it is a
local smoke test. Without `VERSION` the binaries are stamped `dev`, which
disables the in-app update check.

## Running several peers

Almost every interesting bug is a bug *between* two peers, so the normal way to
work is to run several at once. Each peer is a whole app with its own identity
and database; there is no server to point them at.

```sh
make peers          # 2 isolated peers on :8801 and :8802
make peers N=3      # or more
make dev-clean      # delete the local test data under .dev/
```

They find each other over mDNS on loopback within a couple of seconds. To reset
one peer, delete its directory: `rm -rf .dev/peer2`. `BASE_PORT=9000 make peers`
moves the block if 8801 is taken.

To exercise internet-style discovery without deploying anything:

```sh
make rendezvous-run   # stable identity; prints a multiaddr
```

Point peers at the printed address with `CONCORD_BOOTSTRAP`, or paste it on the
login screen.

## Tests

```sh
make test    # go test ./internal/... ./cmd/concord-app   (includes a multi-node E2EE integration test)
make race    # the same under the race detector
```

The Go suite spins up real libp2p hosts and is occasionally timing-flaky under
load, so re-run a single failure alone before hunting it.

**Guest-meeting smoke tests.** The browser-guest path crosses a process
boundary: the rendezvous gateway relays bytes to a guest page that buffers and
parses newline-terminated JSON lines. Each half once looked correct alone while
the pair was broken for weeks (the gateway forwarded lines without the trailing
`\n`, and every guest join hung at "Connecting…"). Two guards cover it now:

- `cmd/rendezvous/guest_smoke_test.go` runs in `go test ./...`, the suite CI
  gates on (`make test` covers only `internal/` and `cmd/concord-app`). It drives the
  real gateway handler over a real libp2p stream and a real WebSocket, and
  parses the output with a literal Go transcription of the guest page's
  `ws.onmessage` buffer-and-split loop, so the test *is* the other half of the
  framing contract.
- `scripts/smoke-guest.sh` is the full browser end-to-end: it builds and
  launches a local rendezvous plus a member app, mints a real guest link, and
  drives member and guest in two Chromium contexts, asserting chat both ways
  plus WebRTC audio packets and screen-share frames in both directions. Needs
  `chromium` and a `playwright-core` install (`PLAYWRIGHT_CORE=<path>`); see the
  script header.

`scripts/interop.sh` runs a previous release binary against a fresh build of
HEAD, both bootstrapping off a local rendezvous, to catch the regressions that
only appear against a peer that has not updated. Run it before a release that
touches the wire format, the storage schema, or governance rules.

## Hosting a rendezvous node

**How to run one is [docs/RENDEZVOUS.md](RENDEZVOUS.md)** — locally, in Docker,
on a VPS, or on fly.io, with every option and the trade-offs of hosting one. It
is written for anyone, not just maintainers, because the answer to "I installed
it and cannot reach my friend" is usually that somebody in the group needs to run
one. What the node can and cannot see is
[§6 of DESIGN.md](DESIGN.md#6-the-rendezvous-node); what breaks when it dies is
[§6.5](DESIGN.md#65-the-day-it-dies).

Two things that only matter if you run the project's own node rather than your
own:

- **Push wakes** (`CONCORD_PUSH_TOKENS`) exist only where platform credentials
  are configured. The offline mailbox behaves the same without them; the phone
  just learns about a message when it next opens rather than being woken.
- **The address you publish is a promise.** `CONCORD_RELAY_SEED` is the node's
  identity, and every invite code ever issued through it embeds the derived
  PeerID. Rotating the seed silently invalidates all of them, so treat it as
  permanent from the first code you hand out.

## Cutting a release

Releases are built on your machine and uploaded with `gh`. No GitHub Actions
compute is involved: CI-built releases burn macOS runner minutes at a 10×
multiplier, so the `release` workflow is `workflow_dispatch`-only and exists for
the rare case where you want CI-built Windows and macOS desktop apps.

```sh
scripts/stamp-site.sh v0.9.0 && git commit -am "Point the site at v0.9.0"
npm --prefix frontend run build && node scripts/gpu-check.mjs   # mandatory, on the final commit
git tag v0.9.0 && git push origin main v0.9.0
scripts/publish-release.sh v0.9.0 notes.md      # notes file is optional
```

**The GPU render check is mandatory.** `scripts/gpu-check.mjs` opens the built
app on this machine's real GPU (Chromium's new headless mode on ANGLE/Vulkan:
hardware compositing, no window on anyone's screen) against fixture guilds,
scrolls a text channel, a channel of pictures and a channel of link cards
under the live Aurora pack, Aurora with snow, and an opaque pack, and
screencasts every frame. It fails on a band (a strip of rows that differs from
the reference while the rows around it match), on flicker in a region that
does not move, and on composited layers over budget (16 viewports in all, 2.6
for any one). It proves its own detector each run by planting a band in the
page and finding it. Then it runs again while a throwaway process holds video
memory down to 1.5 GB free, the condition a full-width band shipped under on
2026-12-26. `publish-release.sh` refuses a release whose HEAD has no pass
(`.dev/gpu-check/last.json`), so run it after the last commit before the tag.
It will not start while a game is running (exit 3, "skipped"), skips the
pressure run when less than 4 GB is free or the card is busy, and lets go of
the memory at once if a game starts or the card runs short while it holds it.
None of those is a release pass: the publish script wants a pass with the
pressure run done, on a clean tree whose `frontend/dist` is newer than HEAD. `node scripts/e2e/frames.test.mjs` tests
the detector on synthetic frames without a GPU.

**The built-in rendezvous.** Every binary and the APK are linked with the
rendezvous list a fresh install starts from: `$RENDEZVOUS`, or when that is
unset the repository variable `CONCORD_RENDEZVOUS` (`gh variable get
CONCORD_RENDEZVOUS`). The script refuses an empty list unless `--no-rendezvous`
is given, and after building checks that every asset carries each address
(`scripts/release-rendezvous.sh`). Build the APK with the same list:
`make android-app VERSION=v0.9.0 RENDEZVOUS="$(gh variable get CONCORD_RENDEZVOUS)"`.
A build that names no node finds nobody on a fresh install; until 0.69.14 every
locally published release was one, and only installs with a saved connection
setting reached the rendezvous.

**Dev builds** go to devices on the Dev update channel (Settings › Account ›
About & updates). Tag `vX.Y.Z-dev.N`, where `vX.Y.Z` is the release it leads
up to, and publish with `--dev`:

```sh
git tag v0.9.0-dev.1 && git push origin v0.9.0-dev.1
scripts/publish-release.sh --dev v0.9.0-dev.1
```

It is built, checksummed and signed like a release, with the same key, and
published as a prerelease that never becomes "latest", so Stable devices never
see it. The site is not stamped. Asset names carry the version without the
`v` (`concord-linux-amd64-0.9.0-dev.1`), which older builds cannot mistake for
a release. Its APK's versionCode is computed so that it sits below the release's
(see below).

The release notes live in `frontend/src/releases/vX.Y.Z.md`, and that file is
the notes file to give `publish-release.sh`
(`scripts/publish-release.sh v0.9.0 frontend/src/releases/v0.9.0.md`). The
in-app "What's new" deck is built from the same file, so the splash and the
GitHub release say the same thing. Commit the notes before you build: the deck
is bundled into the frontend. Its shape: a lead paragraph that says the release
in one sentence, then one `## ` section per feature with its bullets, then the
fine print (`## Security`, `## Also`, `## Known limits`,
`## Before you downgrade`), which the deck shows word for word under Full notes
and never as a slide. A feature may name its drawing on the line under its
heading (`<!-- hero: attach -->`; the list is `HEROES` in
`frontend/src/lib/releasenotes.js`); GitHub does not render the comment. A
slide shows only a headline and one sentence, so give each feature its own
under the heading: `<!-- headline: Recent photos, one tap away -->` (about six
words, the benefit) and `<!-- tagline: … -->` (one sentence, twenty words at
most). The bullets appear only under Full notes. Without the fields the slide
falls back to the heading and a short first sentence, and `npm test` fails on
any shipped notes that lack them. A
patch release without notes of its own shows nothing new on devices that
already saw the previous notes.

**Every feature section needs a real picture of the feature.** The deck shows
a screenshot of the thing itself, in the theme the app is wearing, not a
drawing. Name it on the line under the heading, `<!-- shot: settings-search -->`,
or `<!-- shot: settings-search +phone -->` when the feature looks different on
a narrow screen. The files are
`frontend/public/releases/<version>/<name>-{light,dark}.webp`, plus
`<name>-phone-{light,dark}.webp` for `+phone`, and they are made, not drawn
by hand:

```sh
npm --prefix frontend run build            # the scenes drive this build
node scripts/release-shots.mjs 0.9.0       # every scene for 0.9.0
node scripts/release-shots.mjs 0.9.0 --only settings-search
```

Each shot is a scene in `scripts/release-shots/scenes.mjs`: it starts real
peers through the e2e harness (so `PLAYWRIGHT_CORE` and `E2E_BASE_PORT` apply,
as in `scripts/e2e/README.md`), gives them the invented cast in
`scripts/release-shots/kit.mjs` (names, portraits drawn by `avatars.mjs`,
believable conversations, never anyone's real data), drives the real UI to
the feature in the light and dark themes at twice the pixels, and crops to it.
The script encodes each capture to WebP at quality 80 and steps the quality,
then the size, down until the file is at most 120 KB; every shot ships inside
every build, so keep scenes tight on the feature. Add the release's scenes to
the registry in the same commit as the notes, and look at every picture before
committing it: a shot is only worth having if it shows the feature plainly.

`npm test` fails when a feature section in notes from 0.69.8 on has only a
`hero:` drawing, or names a shot whose files are missing, too large or not
WebP. `<!-- hero: … -->` stays as the fallback the deck draws if a shot fails
to load.

The project's own releases build its rendezvous in. Export it before publishing
(and pass the same value to `make android-app`):

```sh
export RENDEZVOUS=/dns4/concord-rdv-zahak.fly.dev/tcp/4001/p2p/12D3KooWCzonwxmETSLwgDY9JAe9WczUHssnYTrSpCqkp6UXZg1q
```

The id at the end is the node's peer id. It is fixed by the node's
`CONCORD_RELAY_SEED`, so it stays the same across deploys; the node prints it at
startup (`fly logs -a concord-rdv-zahak`, the `/dns/…/p2p/…` line). The CI
desktop build takes the same value from the `CONCORD_RENDEZVOUS` repository
variable. The source itself names no node. The script prints the built-in rendezvous before building and again at
the end; `none` means the release names no node.

The site's download buttons and the README's download links name the version,
because asset names carry it; `stamp-site.sh` rewrites both, and the publish script refuses a tag the site
was not stamped for.

The tag has to be plain semver `vX.Y.Z`. The update check recognises no other
shape, so a `-rc` tag reads as "no update", and the script rejects it outright.

### What the script builds and uploads

1. `make release VERSION=…`: the zero-dependency web binaries for Linux
   amd64/arm64, macOS arm64/intel, and Windows. One file per OS, "download, run,
   browser opens".
2. The native Linux desktop app, if `webkit2gtk-4.1` is installed. Skipped with a
   note otherwise.
3. The native Windows desktop app, cross-compiled from Linux. This is the one
   Wails target that cross-compiles, because its WebView2 backend is pure Go.
4. `Concord-Setup-vX.Y.Z.exe`, the one-click Windows installer, compiled by NSIS
   under wine. Its name carries no OS keyword, on purpose, so the in-app
   updater can never mistake the installer for the app binary.
5. The Android APK, if one has been built for this exact version (below).
   A missing APK is a loud warning rather than a failure.
6. `WINDOWS.md`, then `SHA256SUMS` over every asset, then a signature over
   `SHA256SUMS`.

Assets are uploaded one at a time with retries, because `gh release create` with
assets attached rolls the whole release back if a single large upload hits a
transient TLS reset.

### Android

Build the APK before running the publish script, for the same tag:

```sh
make android-app VERSION=v0.9.0
```

This produces both the Play bundle (`app-release.aab`, all ABIs) and an
arm64-only sideload APK named `concord-0.9.0-android.apk`, which is what the
publish script picks up. arm64-only covers every phone since roughly 2017 and
halves the download.

The versionCode must never decrease: Play rejects an upload whose code is
not higher than the last one, and Android installs a sideloaded APK only over
a lower code. `scripts/version-code.mjs` computes it from the tag, and the
build and the publish script refuse any other: major × 10000000 + minor × 10000
+ patch × 100, plus N for `-dev.N` and 99 for the release, so v0.70.0-dev.2 is
700002 and v0.70.0 is 700099. Every dev build sits below its release, and every
code is above the old minor × 100 + patch scheme.

The x86 ABIs need a patched `modernc.org/libc`, because Android's seccomp filter
denies the legacy x86_64 path syscalls it uses and the process dies with SIGSYS
the moment SQLite opens on an emulator. `make android-core` materializes a local
module fork under `build/libc-fork/` from the committed overlay in
`third_party/_libc-overlay/` and drops the `replace` again afterwards, even on
failure, so `go.mod` and every desktop build stay untouched. Real arm64 devices
never compile the patched file.

### What still needs a Mac

The macOS `.app` bundle. Everything else in a release, including the Windows
desktop app and installer, cross-compiles from Linux. Two options: build on a
Mac and `gh release upload` the extra asset afterwards, or run the `release`
workflow manually from the tag when there is billing headroom.

`make ios-app` likewise needs macOS with Xcode. iOS has no turnkey distribution
yet.

### Signing, and why the host stops mattering

Release trust is a signature, not a source. `SHA256SUMS` lists every asset's
hash, so signing that one file covers all of them. Releases are signed with an
offline Ed25519 key whose public half is compiled into every binary
(`internal/bridge/release-pubkey.txt`); a client verifies the signature over
`SHA256SUMS` first, then checks the download against the now-trusted hash, never
the other way round.

Because a signature is what is trusted, where the bytes came from stops
mattering, which is what makes peer-to-peer updates safe: a peer already running
the newer build can hand you the same bytes, as a courier rather than an
authority. The worst it can do is refuse, which is why GitHub stays a source
instead of being replaced. A build with no embedded key refuses peer updates
outright.

Generate the keypair once, on the machine that publishes:

```sh
make release-keygen     # private half stays here, back it up offline
```

Commit the printed public line to `internal/bridge/release-pubkey.txt`. Publishing
without a signature fails loudly rather than shipping a release that
signature-enforcing builds would refuse to install.

### Where releases go

Binaries are published to this repository's own Releases, which is also what the
in-app update check polls (`internal/bridge/update.go`). That poll is
unauthenticated, so no token is ever embedded in a shipped binary, and the
workflow signs in with the run's built-in `GITHUB_TOKEN` under
`permissions: contents: write`. There is no personal access token to create,
scope or rotate, and a fork can cut its own releases with no secrets configured.

### Windows false-positive submission

Unsigned executables lose SmartScreen reputation on every new build. After each
release, submit `concord-desktop-windows-vX.Y.Z.exe` to
<https://www.microsoft.com/en-us/wdsi/filesubmission> as an incorrectly detected
file, which whitelists that build's hash in Defender. It has to be redone every
release, because every release is a new hash. The durable fix is code signing,
deferred on cost. [WINDOWS.md](WINDOWS.md) has the user-facing bypass and the
web-binary fallback.

### Migration and mirroring: the real-data walkthrough

A release that touches migration or mirroring (the importer, the archive,
People, old-name cards, personal invites, the link table, the Discord mirror)
is walked on a copy of the owner's real guild before it is published. Tests
pass on fixtures that lack what real exports have: webhook bots posting under
people's names, archives imported by older builds, names with no Discord id.
0.69.32 shipped a card whose Invite failed for every name of the owner's
guild and a People page listing bots twice; neither showed on a fixture.

1. Make an isolated test home: its own `CONCORD_HOME`, `XDG_CONFIG_HOME`
   and `XDG_RUNTIME_DIR`, its own private rendezvous, mDNS off, a loopback
   port nobody else uses. Never the owner's profile, never his session's
   window, and never his `keystore.json`, `mls/` or any credential file:
   the store is sealed to his key, so it cannot be copied anyway.
2. Rebuild the guild in it from its source: create a guild of the same name
   and import the same export folder the owner imported (`ScanChatExport`,
   `ImportChatExport`), so the archive's authors, bots and ids are his.
3. Reproduce the owner's state where it differs, from what read-only calls
   to his running core show (`ChroniclePeople`, `ChronicleLocatedExport`,
   `ChronicleInfo`): for example an archive with no author map.
4. Have one fresh reviewer, told only how to drive the test home headless,
   walk People, every kind of old-name card, and Invite, Manage and the
   claim on a sample of real names, looking for duplicates, bots, dead
   buttons, empty sheets and toasts that point nowhere. Fix every finding
   and have the same reviewer recheck those spots.
5. Delete the test home when the walk is done.

### Rules that are easy to break once

- **Never move a published tag.** Bump to a new `vX.Y.Z` instead. The desktop
  matrix and the web track both key off the tag.
- **Tags are `vX.Y.Z` and nothing else.** Pre-release suffixes read as "no
  update" to every installed client.
- **`make release` alone publishes nothing.** It builds the web binaries only.
- **The rendezvous is deployed separately and rarely** (`fly deploy -c
  infra/rendezvous/fly.rendezvous.toml`), and its seed never changes.
