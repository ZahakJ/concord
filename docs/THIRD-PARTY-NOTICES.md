# Third-party notices

Concord itself is AGPL-3.0-or-later (see `LICENSE`). It also redistributes
third-party code and artwork under their own licences, listed here.

Each entry names the upstream project, the copyright holder, the licence, and
what Concord changed. Where an upstream licence text has to travel with the
files, a copy sits next to them; those files are pointed at from each entry.

Ordinary Go and npm dependencies are resolved at build time rather than
committed, so they are not enumerated one by one here — `go.mod`/`go.sum` and
`frontend/package-lock.json` are the exact manifest, pinned by hash. The two npm
packages that end up compiled into the shipped web bundle are noted at the end.

That is the right answer for the *source*, and an incomplete one for the
*binaries*. Concord links its Go dependencies statically, so a downloaded
release contains code under MIT, BSD-2-Clause, BSD-3-Clause and Apache-2.0, and
each of those licences asks that its copyright notice travel with the copy. The
dependency tree is machine-readable, so the notice can be too:

```sh
go install github.com/google/go-licenses@latest
go-licenses report ./... > NOTICES-go.txt     # every module, licence and holder
```

Anyone redistributing a built Concord binary should generate that and ship it
alongside. The maintainers' own releases are covered by the source being
published under AGPL-3.0-or-later at the URL in the binary, but "you could go
and look" is a weaker position than handing someone the list.

---

## Twemoji (emoji SVGs)

- **Upstream:** [jdecked/twemoji](https://github.com/jdecked/twemoji), the
  community continuation of Twitter's Twemoji. Obtained through the npm package
  [`@twemoji/svg`](https://github.com/boywithkeyboard/twemoji_svg) v15.0.0,
  which republishes the optimized SVGs.
- **Copyright (graphics):** © 2014–2021 Twitter, Inc; © 2022–present Jason
  Sofonia & Justine De Caires, and other contributors.
- **Licence (graphics):** CC BY 4.0 —
  https://creativecommons.org/licenses/by/4.0/
- **Copyright/licence (packaging):** the `@twemoji/svg` package declares MIT
  (© 2023 Samuel Kopp). That covers the packaging around the images. The
  images are the CC BY 4.0 work and stay under it regardless of how they are
  packaged, which is why this entry lists both.
- **Where:** `frontend/public/twemoji/`. Not committed — the `prep-twemoji`
  script in `frontend/package.json` copies the SVGs out of `node_modules` on
  every `npm run build` and `npm run dev`, so they exist in build output and in
  release artifacts but not in the source tree.
- **Concord's changes:** none. The SVGs are copied byte-for-byte.

jdecked's Twemoji accepts attribution in a project README, an About section, or
a footer. This file, shipped at the root of the source distribution, is that
attribution; the app has no About screen linking to it yet.

## Unicode emoji names and grouping (`emoji-test.txt`)

- **Upstream:** the Unicode Consortium's own emoji data file,
  https://unicode.org/Public/emoji/12.0/emoji-test.txt.
- **Copyright:** © 1991–present Unicode, Inc.
- **Licence:** the Unicode License (permissive; attribution required) —
  https://www.unicode.org/license.txt.
- **Where:** `frontend/src/lib/emojitable.js`, which IS committed. It carries,
  for ~1,700 emoji, the character itself, its CLDR short name, which of the
  nine standard groups it belongs to, and whether a skin-tone modifier applies.
- **Concord's changes:** `frontend/scripts/prep-emoji.mjs` reads the file and
  re-emits that subset as one tab-delimited string. Skin-tone sequences and the
  Component group are dropped; nothing is renamed. The generator is run by hand
  and its input is not vendored — see its header.

## Noto Animated Emoji

- **Upstream:** [Noto Animated
  Emoji](https://googlefonts.github.io/noto-emoji-animation/), fetched from
  `fonts.gstatic.com/s/e/notoemoji/latest/<codepoints>/512.webp`.
- **Copyright:** © Google Inc.
- **Licence:** CC BY 4.0 — https://creativecommons.org/licenses/by/4.0/
  (upstream's own FAQ: "Animated Noto Emoji is licensed under CC BY 4.0").
- **Where:** `frontend/public/anemoji/` (committed), licence notice in
  `frontend/public/anemoji/LICENSE`. Built by
  `frontend/scripts/prep-anemoji.mjs`.
- **Concord's changes:** each animation is downscaled from 512x512 to 80x80;
  every second frame is dropped and the per-frame delay doubled so the timing
  is unchanged at half the frame rate; re-encoded as WebP at quality 38. Files
  are renamed to the codepoint spelling the app's emoji renderer looks up
  rather than Noto's. Only a curated subset of roughly 150 emoji is included.

## Bundled typefaces

Eight families in `frontend/public/fonts/`, all **SIL Open Font License 1.1**
(https://openfontlicense.org). Full licence text: `frontend/public/fonts/OFL.txt`.
Per-family detail: `frontend/public/fonts/README.md`.

| Family | Upstream | Copyright | Reserved Font Name |
|--------|----------|-----------|--------------------|
| Inter | https://github.com/rsms/inter | Copyright 2020 The Inter Project Authors | none |
| Space Grotesk | https://github.com/floriankarsten/space-grotesk | Copyright 2020 The Space Grotesk Project Authors | none |
| Source Serif 4 | https://github.com/adobe-fonts/source-serif | Copyright 2014 The Source Serif 4 Project Authors | none |
| JetBrains Mono | https://github.com/JetBrains/JetBrainsMono | Copyright 2020 The JetBrains Mono Project Authors | none |
| Atkinson Hyperlegible | https://www.brailleinstitute.org/freefont/ | Copyright 2020 Braille Institute of America, Inc. | none |
| Nunito | https://github.com/googlefonts/nunito | Copyright 2014 The Nunito Project Authors | none |
| Chakra Petch | https://github.com/m4rc1e/Chakra-Petch | Copyright 2018 The Chakra Petch Project Authors | none |
| Comic Neue | https://github.com/crozynski/comicneue | Copyright 2014 The Comic Neue Project Authors | none |

Copyright lines are quoted from each family's `OFL.txt` in the Google Fonts
repository (`google/fonts/ofl/<family>/OFL.txt`), the distribution these files
come from. No family in the set declares a Reserved Font Name.

- **Concord's changes:** `frontend/scripts/prep-fonts.mjs` keeps only the
  `latin` and `latin-ext` subsets of each Google Fonts `.woff2` and renames the
  files to the app's internal font ids. Glyphs, metrics, and font naming are
  untouched. Subsetting makes these Modified Versions under the OFL, hence the
  licence text travelling alongside them.

## mls-go

- **Upstream:** https://github.com/thomas-vilte/mls-go, an RFC 9420 (MLS)
  implementation in Go. Vendored at **v1.5.0**.
- **Copyright:** © 2026 Thomas Vilte.
- **Licence:** MIT — https://opensource.org/licenses/MIT. Text preserved at
  `third_party/mls-go/LICENSE`.
- **Where:** `third_party/mls-go/`, wired in by a `replace` directive in the
  root `go.mod`.
- **Concord's changes** (everything else is upstream v1.5.0 verbatim):
  - Added `client_concord_ed25519.go` — a `WithEd25519SignatureKey` client
    option. Upstream generates a random signature key per client and never
    reloads it, so after a restart a member signs with a key its leaf is not
    bound to and peers reject its messages. Intended to go upstream.
  - `client.go` — the `clientConfig` field and `NewClient` branch that the
    option above needs.
  - `storage/file/file.go` — `syncDir` skips the directory `fsync` on Windows,
    which rejects it with "Access is denied"; the temp file is already synced
    and atomically renamed, so nothing is lost.
  - Added `secrettree/pastsecrets.go`, `Group.TakePastSecrets` /
    `AdoptPastSecrets` in `group/messaging.go`, and a `past` field plus a few
    lines in `Client.ReceiveMessage` (`client.go`): an out-of-order window
    that survives the reload a `CacheNone` client does on every operation.
    Upstream keeps past generations only in the in-memory tree, and a
    `CacheNone` client discards that tree after each message, so a message
    arriving after a later one from the same sender could never be decrypted.
    Security consequence: per sender leaf, at most 2048 ratchet secrets (the
    library's own past-generation cap) of
    generations whose messages have not arrived yet are kept in memory (never
    on disk) until they arrive or the epoch changes; a generation's secret is
    zeroed the moment its message decrypts. Forward secrecy within an epoch is
    therefore weaker only for those not-yet-delivered messages, exactly as
    RFC 9420 §9.2 allows for out-of-order delivery. Test:
    `client_outoforder_test.go`.
  - `secrettree/secret_tree.go`, `group/state.go`, `schedule/state.go` and
    the five places a group builds its secret tree: the deletion schedule of
    RFC 9420 §9.2. Upstream keeps `encryption_secret` and every derived
    `leaf_secret` for the whole epoch, in memory and in the stored state
    (in the tree, in each leaf's state and again in the epoch secrets), so
    the stored state of a group opens every message of its current epoch,
    read or not. Now a node's secret is deleted when its two children are
    derived, a `leaf_secret` when its two ratchet roots are, and
    `encryption_secret` is no longer written with the epoch secrets. The
    stored tree holds the subtrees nobody has sent from yet (`nodes`), an
    epoch name (`epoch_id`, a hash) and each sender's ratchet at its current
    generation. A state in the older form is converted when it is loaded and
    written without its root at the next save; a build from before this
    change cannot load the newer form. Tests:
    `internal/crypto/mls/forwardsecrecy_test.go`,
    `secrettree/deletion_test.go`. Intended to go upstream.
  - `secrettree/secret_tree.go` (`ConsumeApplication`) and
    `framing/private_message.go`: a generation's application ratchet secret
    is deleted when its message has been sealed or opened. Upstream's ratchet
    stops at the generation it is asked for, so the secret of the last
    message each sender sent stayed the current one, in memory and in the
    stored state, until that sender's next message: a copy of the stored
    state opened that message, and a device that restarted took a replay of
    it, the record of used generations being kept in memory only. Tests:
    `secrettree/deletion_test.go` (`TestAConsumedGenerationIsDeletedAtOnce`),
    `internal/crypto/mls/model_test.go`. Intended to go upstream.
  - `group/group.go` (`NewGroup`): a new group's first epoch started from
    an all-zero init secret and an all-zero commit secret, so its secrets
    were a function of the GroupContext alone, where RFC 9420 §11 has
    "Epoch secret: a fresh random value". The first join's epoch inherited
    that, since a group's only member commits with no path. The init secret
    is now random, and its bytes are wiped once the key schedule has its
    copy. Nobody else derives epoch 0, so nothing on the wire changes. Test: `group/concord_firstepoch_test.go`. To be reported
    upstream.
  - `schedule/exporter.go`: MLS-Exporter used the label `"exporter"` where
    RFC 9420 §8.5 has `"exported"`, so its output matched no other
    implementation. Nothing called it before the change below. Fixed, and
    `schedule/concord_exporter_interop_test.go` runs the working group's
    exporter vectors, which upstream's interop run skipped. Intended to go
    upstream.
  - The post-quantum welcome (`docs/POST-QUANTUM.md` §3). Added
    `group/concord_pq.go` and `client_concord_pq.go`, and the few lines that
    call them: `keypackages.WithCapabilityExtensions` and `WithExtension`
    (a key package may list a private extension type and carry one);
    `Group.SetAdvertisedExtensions` and one line in `createUpdatePath` (a
    commit's own leaf lists it too); `Group.SetExporterPSKs` and a branch in
    `collectPSKsFromProposals` (an external pre-shared key whose value is
    derived from the current epoch's exporter, with the added key packages
    as context, and never stored; the same function notes what the commit
    carried, `Group.LastCommit`);
    `Group.ProposeExporterPSK`; `JoinFacts`, set in `JoinFromWelcome`, and
    `Client.JoinGroupWith` (the caller hands over a pre-shared key for the
    welcome and sees the joined group before anything is stored);
    `Client.ProcessCommitWith` (the caller sees a group a received commit
    has moved before it is stored, and a refusal drops the cached group);
    `Client.DropPendingKeyPackage` (a pending key package is forgotten with
    the offer the caller kept beside it);
    `TreeLeaf.Extensions`. No cryptographic primitive is added to the
    library: ML-KEM and the seal are Concord's (`internal/pqwelcome`, Go's
    `crypto/mlkem`). Tests: `internal/crypto/mls/pq_test.go`.
  - Removed `interop/server` and `interop/testrunner` (upstream's cross-library
    interop harness, which Concord does not build).

## modernc.org/libc overlay

- **Upstream:** `modernc.org/libc` — https://gitlab.com/cznic/libc, the pure-Go
  C runtime `modernc.org/sqlite` compiles against. Forked at **v1.77.1**.
- **Copyright:** © 2017 The Libc Authors. All rights reserved.
- **Licence:** BSD-3-Clause. Text at `third_party/_libc-overlay/LICENSE`,
  copied verbatim from the upstream module.
- **Where:** `third_party/_libc-overlay/syscall_musl.go` — one patched file,
  applied over a scratch copy of the module during the `android-core` Makefile
  target only. Desktop and server builds use the unmodified upstream module.
- **Concord's changes:** adds `androidRemap`, which rewrites the legacy x86_64
  path syscalls (`open`, `stat`, `mkdir`, …) that musl-derived code issues into
  their modern `*at` equivalents, because Android's seccomp filter denies the
  legacy numbers and kills the process with SIGSYS as soon as sqlite touches a
  file. Guards are added at the top of `___syscall_cp` and `X__syscall1`
  through `X__syscall6`. The remap compiles away on every architecture but
  amd64. Details in `third_party/_libc-overlay/README.md`.

## Meme templates

The meme editor takes an optional pack of 101 image-macro templates sourced from
imgflip's public catalogue and re-encoded to WebP. They are third-party
photographs and artwork, several with identifiable commercial rightsholders, and
Concord claims no rights in them and holds no licence to them.

For that reason **the images are not in this repository and not in any release**.
`frontend/scripts/prep-memes.mjs` builds the pack into
`frontend/public/memes/` on the machine that runs it; only the README describing
the position is tracked. The pack is optional either way — deleting the
directory costs nothing and breaks nothing. See
`frontend/public/memes/README.md` for the full position.

## npm packages compiled into the web bundle

Not committed to this repository, but present in built artifacts:

- **jsQR** v1.4.0 — https://github.com/cozmo/jsQR — Apache-2.0
- **node-qrcode** v1.5.4 — https://github.com/soldair/node-qrcode — MIT

Both are used unmodified.
