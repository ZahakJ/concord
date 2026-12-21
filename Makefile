# Concord build targets.
#
# Two front ends share one backend:
#   - `make gui`  native desktop window (needs webkit2gtk-4.1)
#   - `make web`  browser-served app (no system dependencies)

GUI_TAGS := wails desktop production webkit2_41
# The app (web + desktop builds of one package) and its Wails project dir, which
# also holds the packaging inputs under build/ (icons, versioninfo, installer).
APP_DIR := cmd/concord-app
N ?= 2

# Stamped into the binary as internal/version.Version (drives the in-app update check).
# CI passes the git tag (e.g. VERSION=v0.4.9); local builds stay "dev" (no nag).
VERSION ?= dev

# The rendezvous built in to this copy of Concord: one address, or several
# comma-separated, in the /dns4/<host>/tcp/<port>/p2p/<peer id> form a node
# prints at startup (a DNS name survives the node moving to a new IP). Empty by
# default, so a plain clone builds a Concord that names no node and starts on
# the local network only. Every target below honours it:
#   make web RENDEZVOUS=/dns4/rdv.example.com/tcp/4001/p2p/12D3KooW…
# A user's own address (Settings, the restore screen, an invite) replaces it.
# See docs/RENDEZVOUS.md, "Building Concord with your rendezvous built in".
RENDEZVOUS ?=
RDV_X := -X github.com/ZahakJ/concord/internal/version.Rendezvous=$(RENDEZVOUS)

.PHONY: docs gui gui-dev web cli rendezvous frontend test race test-fast test-full e2e-udp-blocked e2e-https-only fmt clean release-keygen \
        peers rendezvous-run dev-clean help release icons banner native \
        android-core ios-core android-app ios-app e2e formal

# gomobile bind flags shared by both mobile cores.
#   -checklinkname=0: github.com/wlynxg/anet (libp2p's Android net shim) uses
#    go:linkname into net internals that Go 1.23+ rejects by default.
#   -extldflags max-page-size=16384: Android 15 ships 16KB memory pages on new
#    64-bit devices and Play refuses uploads at targetSdk 35+ whose native
#    libraries are laid out for 4KB pages. The external linker (cgo/c-shared
#    always uses one) decides the ELF LOAD alignment, so the flag has to reach
#    the NDK's lld rather than the Go linker. Verify with
#    `llvm-readelf -lW libgojni.so`: every LOAD must read 0x4000, not 0x1000.
#    Single quotes because this expands inside a double-quoted -ldflags string.
MOBILE_PAGE_ALIGN := -extldflags '-Wl,-z,max-page-size=16384,-z,common-page-size=16384'
# DEV_STAGED_RELAY=1 makes a phone core ask its rendezvous for the call relay
# it runs and does not list yet (/turn?staged=1, docs/CALL-RELAY.md), for
# proving a staged relay with real calls; a desktop sets
# CONCORD_DEV_STAGED_RELAY=1 in its environment instead. publish-release.sh
# refuses to run with it set, and the APK such a build makes is named
# concord-<version>-staged-android.apk, which is not the name a release picks
# up: an APK built by hand before publishing cannot be the staged one.
STAGED_X := $(if $(DEV_STAGED_RELAY),-X github.com/ZahakJ/concord/internal/app.stagedRelayBuild=1)
STAGED_APK := $(if $(DEV_STAGED_RELAY),-staged)
MOBILE_LDFLAGS := -checklinkname=0 -s -w $(MOBILE_PAGE_ALIGN) -X github.com/ZahakJ/concord/internal/version.Version=$(VERSION) $(RDV_X) $(STAGED_X)
ANDROID_API    := 26
# Which ABIs android-core binds. Releases need all four (`android`). CI builds
# only `android/amd64`, which still exercises the libc overlay and gives
# Gradle a real core to compile against, at a quarter of the cgo link time.
ANDROID_TARGET ?= android
IOS_VERSION    := 15.0

# Every shippable artifact goes through here: the desktop window, the web
# binaries, the .aab and the .apk all depend on `frontend`, and all of them
# embed or copy frontend/dist wholesale.
#
# Which is why the meme pack is removed from dist right after the build. Those
# 101 images are third-party photographs and film stills with identifiable
# rightsholders (frontend/public/memes/README.md sets out the position); they
# are gitignored so the repository does not redistribute them, but a gitignore
# says nothing about a binary built on a machine where prep-memes.mjs has been
# run — which is every machine that has ever cut a release. The README claimed
# they were "in neither the repository nor any release" and only the first half
# was true.
#
# CONCORD_MEMES=1 keeps them, for a build going nowhere. `make peers` and the
# vite dev server are unaffected: neither goes through this target, and the dev
# server reads public/ directly.
frontend:
	cd frontend && npm install && npm run build && node src/lib/keydoor.test.mjs --dist
	@if [ "$(CONCORD_MEMES)" = "1" ]; then \
		echo "frontend: keeping the bundled meme pack (CONCORD_MEMES=1) — do not ship this build"; \
	elif [ -d frontend/dist/memes ]; then \
		rm -rf frontend/dist/memes; \
		echo "frontend: pruned the bundled meme pack from dist/"; \
	fi

# Create the release signing keypair. Run ONCE, on the machine that publishes
# releases; the private half stays there (back it up offline), the public half
# gets committed to internal/bridge/release-pubkey.txt so every build carries it.
release-keygen:
	go run ./cmd/releasekey gen

# README banner and social-preview card, rendered from docs/media/*.svg rather
# than hand-exported, so a wording change is a text edit and not a trip through
# an image editor.
#
# The wordmark is set in Inter, which the app already bundles — but as woff2,
# which neither fontconfig nor rsvg will read. So it is decompressed into a
# throwaway font directory that only this command can see, keeping the banner in
# the app's own typeface without installing anything on the machine. Needs
# rsvg-convert and woff2_decompress.
banner:
	@tmp=$$(mktemp -d); mkdir -p "$$tmp/fonts"; \
	cp frontend/public/fonts/inter-latin-300700.woff2 "$$tmp/fonts/"; \
	( cd "$$tmp/fonts" && woff2_decompress inter-latin-300700.woff2 >/dev/null ); \
	XDG_DATA_HOME="$$tmp" fc-cache -f "$$tmp/fonts" >/dev/null 2>&1; \
	for v in banner banner-light; do \
		XDG_DATA_HOME="$$tmp" rsvg-convert -w 2000 -o docs/media/$$v.png docs/media/$$v.svg || exit 1; \
	done; \
	XDG_DATA_HOME="$$tmp" rsvg-convert -w 1280 -o docs/media/social-preview.png docs/media/social-preview.svg || exit 1; \
	rm -rf "$$tmp"
	@echo "banner + social preview regenerated under docs/media/"

# Regenerate app-icon assets from $(APP_DIR)/build/appicon.svg (needs ImageMagick).
# Produces the PNG (Wails/Linux), the multi-size Windows .ico, and macOS .icns.
icons:
	magick -background none -density 300 $(APP_DIR)/build/appicon.svg -resize 1024x1024 $(APP_DIR)/build/appicon.png
	mkdir -p $(APP_DIR)/build/windows $(APP_DIR)/build/darwin
	magick $(APP_DIR)/build/appicon.png -define icon:auto-resize=256,128,64,48,32,16 $(APP_DIR)/build/windows/icon.ico
	magick $(APP_DIR)/build/appicon.png -resize 512x512 $(APP_DIR)/build/darwin/icon.icns
	@echo "icons regenerated under $(APP_DIR)/build/"

# Native desktop app: a real branded window (Concorde logo), not a browser.
# Uses a direct tagged build (verified) rather than the wails CLI so the
# webkit2gtk-4.1 tag is always applied. Needs cgo + the system WebView.
gui: frontend
	go build -tags "$(GUI_TAGS)" -ldflags "$(RDV_X)" -o bin/concord-gui ./$(APP_DIR)
	@echo "built bin/concord-gui — run it to open the desktop app"

# native is an alias for gui, kept distinct from `release` (the zero-dependency
# web binary). CI builds `native` per-OS to produce branded installers, while
# `release` stays the single-file cross-compiled download.
native: gui

# Hot-reloading dev window (requires the wails CLI on PATH).
gui-dev:
	cd $(APP_DIR) && wails dev -tags "wails webkit2_41"

# Browser-served app: go run ./$(APP_DIR) then open http://127.0.0.1:8787
web: frontend
	go build -ldflags "$(RDV_X)" -o bin/concord-web ./$(APP_DIR)
	@echo "built bin/concord-web — run it, then open http://127.0.0.1:8787"

# Mobile core: the whole Go backend (identity, MLS, libp2p, store, bridge)
# bound for the native shells under apps/mobile/. Needs gomobile on PATH
# (go install golang.org/x/mobile/cmd/gomobile@latest) and, for Android,
# ANDROID_HOME + an NDK. iOS requires building on macOS with Xcode.
# The x86 ABIs need a one-file patch on modernc.org/libc: Android's seccomp
# filter denies the legacy x86_64 path syscalls it uses, so the process dies
# with SIGSYS on emulators the moment sqlite opens. The patched file lives in
# third_party/_libc-overlay/ (committed); the target materializes a local module
# fork under build/libc-fork/ (gitignored) and builds against it via an
# alternate -modfile, leaving go.mod and all desktop builds untouched. arm64
# (real devices) never compiles the patched file.
# Where the Android bind runs from (see android-core): a link to this tree
# under the user's runtime directory, a path with no name in it.
MOBILE_SRC ?= /run/user/$(shell id -u)/concord-src
LIBC_VERSION = $(shell go list -m -f '{{.Version}}' modernc.org/libc)

android-core:
	mkdir -p apps/mobile/android/app/libs build/libc-fork
	go mod download modernc.org/libc
	rsync -a --delete --chmod=u+w "$$(go env GOMODCACHE)/modernc.org/libc@$(LIBC_VERSION)/" build/libc-fork/
	cp third_party/_libc-overlay/syscall_musl.go build/libc-fork/syscall_musl.go
	# The replace lives in go.mod only while the bind runs (gomobile spawns its
	# own temp work modules, so a GOFLAGS=-modfile override would poison them);
	# it is dropped again even when the bind fails.
	# -trimpath does not reach the build info's replace lines: gomobile writes
	# its work module with every replace (this one and third_party's) as an
	# absolute directory, and those landed in libgojni.so with the builder's
	# home in them. So the bind runs from MOBILE_SRC, a link to this tree at a
	# path that names nobody, and the replace is given relative to it. git
	# will not read the tree through that link, so VCS stamping is off; the
	# version comes from VERSION as for every other build.
	go mod edit -replace modernc.org/libc=./build/libc-fork
	ln -sfn $(CURDIR) $(MOBILE_SRC)
	cd $(MOBILE_SRC) && PWD=$(MOBILE_SRC) GOFLAGS=-buildvcs=false gomobile bind -target=$(ANDROID_TARGET) -androidapi $(ANDROID_API) -trimpath \
		-ldflags "$(MOBILE_LDFLAGS)" \
		-o apps/mobile/android/app/libs/concord.aar ./mobile; \
	status=$$?; rm -f $(MOBILE_SRC); go mod edit -dropreplace modernc.org/libc; exit $$status
	@echo "built apps/mobile/android/app/libs/concord.aar"

ios-core:
	mkdir -p apps/mobile/ios/Frameworks
	gomobile bind -target=ios,iossimulator -iosversion $(IOS_VERSION) -trimpath \
		-ldflags "$(MOBILE_LDFLAGS)" \
		-o apps/mobile/ios/Frameworks/Concord.xcframework ./mobile
	@echo "built apps/mobile/ios/Frameworks/Concord.xcframework"

# Installable mobile apps. Each rebuilds the web UI, the gomobile core, syncs
# Capacitor, then invokes the platform build. Android needs a JDK 17–21 on
# JAVA_HOME (see apps/mobile/android/gradle.properties); iOS needs macOS + Xcode.
# Release signing is supplied out-of-band (keystore / provisioning profile); an
# unconfigured build still produces an unsigned artifact for testing.
# MOBILE_VERSION_NAME strips a leading "v" from VERSION (v0.6.0 -> 0.6.0) for
# the store-required numeric versionName. The versionCode must never go down:
# Play rejects any upload whose code is not strictly greater than the last one,
# and Android installs a sideloaded APK only over a lower code.
# It is computed from VERSION by scripts/version-code.mjs (v0.70.0 -> 700099,
# v0.70.0-dev.2 -> 700002), so a dev build always sits below its release and
# the codes never go down; a MOBILE_VERSION_CODE given by hand must equal it.
MOBILE_VERSION_NAME := $(patsubst v%,%,$(VERSION))
MOBILE_VERSION_CODE ?=

# Windows version resource, stamped from the same tag (see the `release` target).
# WIN_PATCH is empty unless VERSION splits into three dot-separated parts, so an
# unstamped local build (VERSION=dev) passes no flags and goversioninfo falls
# back to whatever $(APP_DIR)/build/versioninfo.json carries.
WIN_VERSION := $(patsubst v%,%,$(VERSION))
WIN_MAJOR   := $(word 1,$(subst ., ,$(WIN_VERSION)))
WIN_MINOR   := $(word 2,$(subst ., ,$(WIN_VERSION)))
WIN_PATCH   := $(word 3,$(subst ., ,$(WIN_VERSION)))
WIN_STAMP    = $(if $(WIN_PATCH),\
	-ver-major $(WIN_MAJOR) -ver-minor $(WIN_MINOR) -ver-patch $(WIN_PATCH) \
	-product-ver-major $(WIN_MAJOR) -product-ver-minor $(WIN_MINOR) -product-ver-patch $(WIN_PATCH) \
	-file-version "$(WIN_VERSION).0" -product-version "$(WIN_VERSION)")

android-app: frontend android-core
	@want=$$(node scripts/version-code.mjs "$(VERSION)") || { \
		echo "make: android-app needs VERSION=vX.Y.Z or vX.Y.Z-dev.N" >&2; exit 1; }; \
	if [ -n "$(MOBILE_VERSION_CODE)" ] && [ "$(MOBILE_VERSION_CODE)" != "$$want" ]; then \
		echo "make: MOBILE_VERSION_CODE=$(MOBILE_VERSION_CODE), but $(VERSION) is $$want (scripts/version-code.mjs)." >&2; \
		exit 1; \
	fi
	cd apps/mobile && npm ci && npx cap sync android
	# No Java object in every frame: Capacitor's cookie and HTTP interfaces are patched out (npm ci's postinstall)
	# and MessageHandler's old-WebView fallbacks throw; Gradle's preBuild runs the same check.
	node scripts/patch-capacitor.mjs
	node scripts/check-capacitor-jsi.test.mjs && node scripts/check-capacitor-jsi.mjs
	cd apps/mobile/android && ./gradlew bundleRelease -PconcordStore \
		-PconcordVersionName=$(MOBILE_VERSION_NAME) \
		-PconcordVersionCode=$$(node $(CURDIR)/scripts/version-code.mjs "$(VERSION)")
	@echo "built apps/mobile/android/app/build/outputs/bundle/release/app-release.aab"
	# Sideloadable APK for direct distribution (GitHub Release download).
	# arm64-only: every phone since ~2017; halves the size vs universal.
	cd apps/mobile/android && ./gradlew assembleRelease \
		-PconcordAbi=arm64-v8a \
		-PconcordVersionName=$(MOBILE_VERSION_NAME) \
		-PconcordVersionCode=$$(node $(CURDIR)/scripts/version-code.mjs "$(VERSION)")
	# The built APK, jars included: addJavascriptInterface only where it can't run (scripts/check-apk-jsi.mjs).
	node scripts/check-apk-jsi.test.mjs
	node scripts/check-apk-jsi.mjs apps/mobile/android/app/build/outputs/apk/release/app-release.apk
	# Only MainActivity is exported; no permission of Concord's own, no other app's key.
	node scripts/check-exports.mjs apps/mobile/android/app/src/main/AndroidManifest.xml
	node scripts/check-exports.mjs --merged apps/mobile/android
	cp apps/mobile/android/app/build/outputs/apk/release/app-release.apk \
		apps/mobile/android/app/build/outputs/apk/release/concord-$(MOBILE_VERSION_NAME)$(STAGED_APK)-android.apk
	@echo "built apps/mobile/android/app/build/outputs/apk/release/concord-$(MOBILE_VERSION_NAME)$(STAGED_APK)-android.apk"

ios-app: frontend ios-core
	cd apps/mobile && npm ci && npx cap sync ios
	cd apps/mobile/ios/App && xcodebuild -project App.xcodeproj -scheme App \
		-configuration Release -archivePath build/App.xcarchive archive
	@echo "archived apps/mobile/ios/App/build/App.xcarchive"

# Self-contained WEB release binaries (UI embedded, pure Go, no dependencies).
# Friends download ONE file for their OS, run it, and the browser opens.
#
# This builds the web track ONLY, into dist-release/ — it does NOT build the
# desktop apps or publish anything. Real releases go through
# scripts/publish-release.sh, which calls this target and then adds the native
# desktop apps, SHA256SUMS and the GitHub Release. See README "Cutting a
# release". Use this target only for a quick local smoke test of the binaries.
release: frontend
	rm -rf dist-release && mkdir -p dist-release
	# The version is stamped into each filename so downloaded builds are visibly
	# distinct across releases; the updater matches assets by OS keyword.
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "-s -w -X github.com/ZahakJ/concord/internal/version.Version=$(VERSION) $(RDV_X)" -o dist-release/concord-linux-amd64-$(VERSION) ./$(APP_DIR)
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -trimpath -ldflags "-s -w -X github.com/ZahakJ/concord/internal/version.Version=$(VERSION) $(RDV_X)" -o dist-release/concord-linux-arm64-$(VERSION) ./$(APP_DIR)
	CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags "-s -w -X github.com/ZahakJ/concord/internal/version.Version=$(VERSION) $(RDV_X)" -o dist-release/concord-macos-arm64-$(VERSION) ./$(APP_DIR)
	CGO_ENABLED=0 GOOS=darwin  GOARCH=amd64 go build -trimpath -ldflags "-s -w -X github.com/ZahakJ/concord/internal/version.Version=$(VERSION) $(RDV_X)" -o dist-release/concord-macos-intel-$(VERSION) ./$(APP_DIR)
	# Windows: embed version info + manifest (goversioninfo) and DON'T strip
	# symbols — both markedly reduce Defender false positives on unsigned exes.
	# The version is stamped from the tag rather than read out of the JSON: the
	# committed numbers rot silently otherwise, and once did — v0.55.1 shipped an
	# exe whose Properties pane read 0.31.0. See WIN_* above for the dev case.
	# Run in the package dir: the .syso links only from there, and the paths
	# inside versioninfo.json are relative to it.
	cd $(APP_DIR) && go run github.com/josephspurrier/goversioninfo/cmd/goversioninfo@v1.7.0 -64 $(WIN_STAMP) -o resource_windows_amd64.syso build/versioninfo.json
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-X github.com/ZahakJ/concord/internal/version.Version=$(VERSION) $(RDV_X)" -o dist-release/concord-windows-$(VERSION).exe ./$(APP_DIR)
	@rm -f $(APP_DIR)/resource_windows_amd64.syso
	@# The e2e suite's test methods (internal/bridge/mirror_e2e.go, build tag
	@# e2ehooks) can send forged Discord origins. A release never carries them.
	@if grep -l -a -F E2EForgeMirrored dist-release/*; then \
		echo "error: a release binary was built with the e2ehooks test methods" >&2; exit 1; \
	fi
	@echo && echo "Release binaries in dist-release/:" && ls -lh dist-release/
	@echo "built-in rendezvous: $(if $(RENDEZVOUS),$(RENDEZVOUS),none)"

cli:
	go build -o bin/concord ./cmd/concord

rendezvous:
	go build -o bin/rendezvous ./cmd/rendezvous

# --- Local multi-peer testing ---------------------------------------------

# Launch N isolated browser peers (default 2) that discover each other on the
# LAN. Open the printed URLs in separate windows. Override count with N=3.
#   make peers          make peers N=3
peers:
	./scripts/local-peers.sh $(N)

# Run a local rendezvous/relay node with a stable identity, then point peers at
# the printed multiaddr via CONCORD_BOOTSTRAP to test internet-style discovery.
rendezvous-run:
	CONCORD_RELAY_SEED=$${CONCORD_RELAY_SEED:-00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff} \
		go run ./cmd/rendezvous

# Browser end-to-end suite (scripts/e2e/README.md): real peers on a private
# local rendezvous, driven by headless Chromium. Depends on `frontend` because
# the binary it builds embeds frontend/dist. Pass a subset or flags through
# E2E_ARGS, e.g. `make e2e E2E_ARGS="guild-join --keep"`.
e2e: frontend
	node scripts/e2e/run.mjs $(E2E_ARGS)

# The UDP-blocked call spec in a rootless network namespace that drops every
# UDP packet (scripts/e2e/udp-blocked.sh); touches nothing outside it.
e2e-udp-blocked: frontend
	scripts/e2e/udp-blocked.sh node scripts/e2e/run.mjs voice-udp-blocked $(E2E_ARGS)

# The same call on a network that lets nothing out but tcp/443: the cores meet
# the rendezvous through its guest gateway's WebSocket door.
e2e-https-only: frontend
	E2E_NET=https-only scripts/e2e/udp-blocked.sh node scripts/e2e/run.mjs voice-udp-blocked $(E2E_ARGS)

# Remove all local test data / binaries created by `make peers`.
dev-clean:
	rm -rf .dev

test:
	go test ./internal/... ./$(APP_DIR) -count=1

race:
	go test -race ./internal/... ./$(APP_DIR) -count=1

# Two tiers. TEST_PAR is how many tests marked t.Parallel run at once: they
# wait on the network far more than they compute, so it is above the CPU count.
TEST_PAR ?= 8

# The merge gate: what CI runs on every push (ci.yml), in under five minutes.
# -short skips the tests that stand up several nodes and wait for them
# ("network integration test"); test-full runs those.
test-fast:
	go vet ./...
	go test -short -race -count=1 -parallel $(TEST_PAR) -timeout 15m ./...
	cd frontend && npm test
	bash scripts/release-rendezvous.test.sh

# Nightly, and before a release: every Go test under the race detector, the
# frontend tests, and the browser suite.
test-full: frontend
	go vet ./...
	go test -race -count=1 -parallel $(TEST_PAR) -timeout 60m ./...
	cd frontend && npm test
	node scripts/e2e/run.mjs $(E2E_ARGS)

# The formal models (docs/formal/README.md): fetches the pinned tamarin-prover and
# Maude into .formal-tools if they are not on PATH, proves every lemma, and
# fails if one is not verified.
formal:
	scripts/formal.sh

fmt:
	gofmt -w frontend/embed.go internal cmd

clean:
	rm -rf bin frontend/dist

# Rebuild the documentation site (docs/manual/) from the Markdown sources.
# Pages publishes docs/ from main, so the output is committed with its sources;
# CI fails when they disagree.
docs:
	node scripts/build-docs.mjs

help:
	@echo "Concord make targets:"
	@echo "  make peers [N=3]   run N local browser peers (multi-peer testing)"
	@echo "  make gui           build the native desktop app (bin/concord-gui)"
	@echo "  make gui-dev       hot-reloading native dev window"
	@echo "  make web           build the browser-served app (bin/concord-web)"
	@echo "  make rendezvous-run run a local rendezvous/relay node"
	@echo "  make release       build web binaries locally (smoke test only)"
	@echo "  make test | race   run tests (optionally with the race detector)"
	@echo "  make test-fast     the merge gate: vet, short tests with -race, frontend tests"
	@echo "  make test-full     nightly: every test with -race, frontend tests, e2e"
	@echo "  make e2e           run the browser end-to-end suite (scripts/e2e)"
	@echo "  make docs          rebuild the documentation site (docs/manual/)"
	@echo "  make dev-clean      delete local test data (.dev/)"
	@echo "  make icons|banner  regenerate the app icons / README artwork"
	@echo
	@echo "Releases are built locally: 'scripts/publish-release.sh vX.Y.Z' builds"
	@echo "the web binaries + desktop apps and publishes the GitHub Release."
	@echo "See docs/RELEASING.md."
