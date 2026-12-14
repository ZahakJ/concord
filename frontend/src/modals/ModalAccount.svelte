<script>
  // The Account page: what has no other home. Who you are on this machine, the
  // words that ARE that account, the copy you keep, the version you are
  // running, and the way out. The overview (ModalSettings) is the door to it;
  // the backup nudge and the update banner come straight here.
  import { passphraseUsed } from "../lib/passnudge.js";
  import RailShell from "./RailShell.svelte";
  import SettingsSection from "./SettingsSection.svelte";
  import SettingRow from "./SettingRow.svelte";
  import Icon from "../Icon.svelte";
  import Avatar from "../Avatar.svelte";
  import Segmented from "../Segmented.svelte";
  import { onMount, onDestroy } from "svelte";
  import { api } from "../lib/api.js";
  import { S, flash, openPanel, setPref, signOut } from "../lib/state.svelte.js";
  import { haptic } from "../lib/touch.js";
  import { selfUpdateAllowed, platform } from "../lib/installsource.js";
  import { backToStableOffer, RETURNS_NOTE } from "../lib/updatechannel.js";
  import PassphraseField from "../PassphraseField.svelte";
  import { samePassphrase } from "../lib/passphrase.js";
  import { errorField, humanError } from "../lib/errors.js";

  let { onClose } = $props();
  let phrase = $state("");
  let copiedPhrase = $state(false);
  let phraseOpen = $state(false);

  // Recovery phrase disclosure. The words ARE the account — the row itself
  // says anyone who reads them can become you — and they used to appear on one
  // click (on a phone, one tap anywhere on the row, easy to hit while
  // scrolling). An unlocked laptop left on a desk is the realistic threat, so
  // the first reveal asks for the passphrase again; the core checks it too.
  let phraseAsk = $state(false);
  let phrasePass = $state("");
  let phraseErr = $state("");
  function togglePhrase() {
    if (phraseOpen) {
      phraseOpen = false;
      return;
    }
    if (phrase) {
      phraseOpen = true;
      return;
    }
    phraseAsk = !phraseAsk;
    phraseErr = "";
  }
  async function revealPhrase(e) {
    e?.preventDefault();
    if (!phrasePass) return;
    try {
      phrase = await api.revealMnemonic(phrasePass);
    } catch (err) {
      phraseErr = humanError(err);
      return;
    }
    phrasePass = "";
    phraseAsk = false;
    phraseOpen = true;
    // Coming here and reading them is the thing the nudge was asking for, so
    // reaching this line is the answer — no second confirmation to click.
    if (S.prefs.backupPending) setPref("backupPending", false);
  }
  // The backup nudge's "Show me" lands here with the reveal already asked for,
  // rather than on the generic page with the row somewhere among four cards.
  if (S.modal?.focus === "phrase") phraseAsk = true;

  // ---- change passphrase ----
  // There was no way to do this while signed in: the meter nudges toward a
  // stronger passphrase on day one and then nothing could act on it, and the
  // only other routes (recovery phrase, re-link) rebuild the device. The core
  // re-seals the keystore beside the old one and renames it into place, so a
  // failure part-way leaves the old passphrase working.
  let changeOpen = $state(false);
  let curPass = $state("");
  let newPass = $state("");
  let newPass2 = $state("");
  let changeErr = $state("");
  let changeField = $state("");
  let changing = $state(false);
  $effect(() => {
    void [curPass, newPass, newPass2];
    changeErr = "";
    changeField = "";
  });
  async function changePassphrase(e) {
    e?.preventDefault();
    if (changing) return;
    if (!curPass) return void ((changeErr = "Enter your current passphrase."), (changeField = "cur"));
    if (!newPass) return void ((changeErr = "Choose a new passphrase."), (changeField = "new"));
    if (!samePassphrase(newPass, newPass2)) {
      changeErr = "The new passphrases don't match.";
      changeField = "confirm";
      return;
    }
    changing = true;
    try {
      await api.changePassphrase(curPass, newPass);
      // Fingerprint unlock survives this: the device slot is sealed under
      // the phone's own secret, not the passphrase.
      passphraseUsed(); // typed just now: the reminder card can wait
      curPass = newPass = newPass2 = "";
      changeOpen = false;
      flash("Passphrase changed. Use the new one from now on.", "success");
    } catch (err) {
      changeErr = humanError(err);
      changeField = errorField(err) === "pass" ? "cur" : "";
    } finally {
      changing = false;
    }
  }
  function copyPhrase() {
    navigator.clipboard?.writeText(phrase);
    haptic("light"); // the clipboard is invisible; the buzz is the receipt
    copiedPhrase = true;
    setTimeout(() => (copiedPhrase = false), 1600);
  }

  // App version for the subtle footer ("dev" for unstamped local builds).
  let appVersion = $state("");
  // The rendezvous built in to this copy, named on the About card: whoever
  // built it chose a node that sees every user's address, so it is said.
  let builtInHosts = $state([]);
  let copiedVersion = $state(false);
  function copyVersion() {
    navigator.clipboard?.writeText(`Concord ${appVersion}`);
    haptic("light");
    copiedVersion = true;
    setTimeout(() => (copiedVersion = false), 1400);
  }

  // ---- software update (full in-place self-update) ----
  // Desktop/web swap their own binary. A sideloaded Android build can't
  // self-swap, but the card still checks and one-taps the APK download — the OS
  // installer upgrades in place (same signing key). A build installed from Play
  // must not offer any of that, and iOS is store-only, so the card hides in
  // both cases. selfUpdateAllowed() asks the running install where it came
  // from; until it answers, the card stays down rather than flashing on and
  // off in front of someone on a store build.
  let canUpdate = $state(false);
  (async () => {
    canUpdate = await selfUpdateAllowed();
  })();
  let updInfo = $state(null); // CheckForUpdate view, once the user checks
  let peerInfo = $state(null); // CheckPeerUpdate view, when GitHub had nothing
  let checking = $state(false);
  let canSelf = $state(false); // this install can swap its own binary
  let upd = $state({ phase: "idle", percent: 0 }); // backend UpdateProgress
  let restarting = $state(false);
  let pollTimer;
  // The update channel (internal/bridge/update.go): "stable" or "dev", null
  // until the core answers (an older core has none, and the row stays away).
  let channel = $state(null);
  const devBuild = $derived(/-dev\.\d+$/.test(appVersion));
  const leaveDev = $derived(backToStableOffer({ devBuild, platform: platform() }));
  async function pickChannel(ch) {
    try {
      await api.setUpdateChannel(ch);
      channel = ch;
      updInfo = null;
      peerInfo = null;
      if (upd.phase === "idle" || upd.phase === "error") checkNow();
    } catch (err) {
      flash(err);
    }
  }
  // Back to stable: the latest release, even when it is older than this dev
  // build. Where the app can replace itself it installs in place; elsewhere
  // (Android) the card offers the release to download.
  async function backToStable() {
    try {
      if (canSelf) {
        await api.backToStable();
        channel = "stable";
        poll();
        return;
      }
      await api.setUpdateChannel("stable");
      channel = "stable";
      peerInfo = null;
      updInfo = await api.checkBackToStable();
    } catch (err) {
      flash(err);
    }
  }

  async function checkNow() {
    checking = true;
    peerInfo = null;
    try {
      updInfo = await api.checkForUpdate();
    } catch (err) {
      flash(err);
    }
    // GitHub is the canonical source, but it can be unreachable, rate-limited
    // or blocked on the day a fix ships. A peer we're already connected to may
    // hold the very same signed build; the signature is verified either way, so
    // where the bytes came from doesn't change what gets installed. Silent on
    // failure — this is a bonus source, never the reason a check "fails".
    if (!updInfo?.available) {
      try {
        peerInfo = await api.checkPeerUpdate();
      } catch {
        /* locked, or a backend without peer updates */
      }
    }
    checking = false;
  }
  async function updateNow() {
    try {
      await api.applyUpdate();
      poll();
    } catch (err) {
      flash(err);
    }
  }
  async function updateFromPeer() {
    try {
      await api.applyPeerUpdate();
      poll();
    } catch (err) {
      flash(err);
    }
  }
  function poll() {
    clearInterval(pollTimer);
    pollTimer = setInterval(async () => {
      try {
        upd = await api.updateState();
      } catch {
        return;
      }
      if (upd.phase === "ready" || upd.phase === "error" || upd.phase === "idle") {
        clearInterval(pollTimer);
      }
    }, 450);
  }
  // Restart the backend into the new binary, wait for the NEW version to be
  // the one answering, then reload. Two subtleties make this seamless:
  //  - a full-bleed curtain (S.restarting, App.svelte) goes up first, so the
  //    outgoing version's UI — update banner and all — is never visible while
  //    the old process winds down;
  //  - the poll compares AppVersion instead of merely waiting for an answer,
  //    so a reply from the not-yet-dead OLD process can't trigger a premature
  //    reload into the old frontend.
  async function restartNow() {
    restarting = true;
    const before = appVersion;
    // The core's run, too: a restart in place can come back as the same
    // version (a reinstall, a test build), and waiting for a new version
    // string then held the curtain up until the deadline.
    const bootBefore = await api.bootId().catch(() => "");
    S.restarting = true; // raise the curtain
    S.modal = null;
    try {
      await api.restartApp();
    } catch {
      /* the connection may drop mid-response — that IS the restart */
    }
    const t0 = Date.now();
    const timer = setInterval(async () => {
      try {
        const boot = bootBefore ? await api.bootId().catch(() => "") : "";
        const v = await api.appVersion();
        if ((v && v !== before) || (boot && boot !== bootBefore)) {
          clearInterval(timer);
          location.reload();
          return;
        }
      } catch {
        /* backend mid-swap — keep waiting */
      }
      if (Date.now() - t0 > 45000) {
        clearInterval(timer);
        location.reload(); // give up gracefully; worst case the old UI returns
      }
    }, 600);
  }

  onMount(async () => {
    try {
      appVersion = (await api.appVersion()) || "";
    } catch {
      /* ignore */
    }
    try {
      builtInHosts = (await api.getRendezvousSource())?.builtInHosts || [];
    } catch {
      /* ignore */
    }
    try {
      channel = (await api.updateChannel()) || "stable";
    } catch {
      /* an older core: no channels */
    }
    try {
      canSelf = !!(await api.canSelfUpdate());
      // Resume progress display if an update is already in flight/installed.
      upd = await api.updateState();
      if (upd.phase === "downloading" || upd.phase === "verifying") poll();
    } catch {
      /* older backend without self-update — the card just offers Check */
    }
    // The boot-time check may already know an update exists; surface it.
    if (S.update?.available) updInfo = S.update;
    // Arriving from the update banner's "Update now": start installing right
    // away (when this build can self-swap) — one click, zero ceremony.
    if (S.modal?.startUpdate && updInfo?.available && canSelf && upd.phase === "idle") {
      updateNow();
    }
  });

  onDestroy(() => clearInterval(pollTimer));

</script>

<RailShell title="Account" here="account" {onClose}>
  <!-- WHO. Every row under it is about protecting or replacing exactly this
       account, so it leads; the profile is one quiet button away. -->
  <div class="who">
    <Avatar
      name={S.displayName || S.identity.displayName || "You"}
      emoji={S.identity.emoji}
      color={S.identity.color}
      image={S.identity.avatar}
      size={52}
    />
    <div class="who-text">
      <span class="who-name">{S.displayName || S.identity.displayName || "Your account"}</span>
      <span class="who-sub">
        {#if S.identity.status}{S.identity.status}{:else}This account lives on this device and nowhere else.{/if}
      </span>
    </div>
    <button class="quiet who-edit" onclick={() => openPanel("profile", "account")}>Edit profile</button>
  </div>

  <div class="desk-cols">
  <!-- KEEPING IT. The two things that decide whether this account survives the
       machine it is on, said in that order and nowhere else in the app. -->
  <SettingsSection
    label="Your safety net"
    info="No server keeps a copy of your account. These are the whole of your safety net."
  >
    <SettingRow
      icon="download"
      title="Backup & restore"
      sub="The copy of your history you keep"
      onclick={() => openPanel("backup")}
    />
    <SettingRow
      icon="alert"
      title="Recovery phrase"
      sub={phraseOpen
        ? "On screen now — anyone who reads them can become you."
        : "24 words that are your account — reveal them and write them down."}
      onclick={togglePhrase}
    >
      <span class="reveal" class:open={phraseOpen}>{phraseOpen ? "Hide" : "Reveal"}</span>
    </SettingRow>
    {#if phraseAsk && !phraseOpen}
      <form class="inline-form" onsubmit={revealPhrase}>
        <span class="row-sub">Enter your passphrase to show the 24 words.</span>
        <PassphraseField placeholder="Passphrase" bind:value={phrasePass} invalid={!!phraseErr} autofocus />
        {#if phraseErr}<span class="form-err" role="alert">{phraseErr}</span>{/if}
        <div class="form-actions">
          <button type="button" class="ghost small-btn" onclick={() => ((phraseAsk = false), (phrasePass = ""))}>Cancel</button>
          <button type="submit" class="primary small-btn" disabled={!phrasePass}>Show the words</button>
        </div>
      </form>
    {/if}
    {#if phraseOpen && phrase}
      <div class="phrase-body">
        <div class="phrase">
          {#each phrase.split(" ") as w, i (i)}
            <span class="word"><span class="num">{i + 1}</span>{w}</span>
          {/each}
        </div>
        <div class="phrase-foot">
          <span class="row-sub">Write them down and keep them somewhere safe.</span>
          <button class="ghost small-btn" class:done={copiedPhrase} onclick={copyPhrase}>
            {copiedPhrase ? "Copied ✓" : "Copy"}
          </button>
        </div>
      </div>
    {/if}
    <SettingRow
      icon="lock"
      title="Passphrase"
      sub="Unlocks Concord on this device"
      onclick={() => (changeOpen = !changeOpen)}
    >
      <span class="reveal" class:open={changeOpen}>{changeOpen ? "Close" : "Change"}</span>
    </SettingRow>
    {#if changeOpen}
      <form class="inline-form" onsubmit={changePassphrase}>
        <PassphraseField placeholder="Current passphrase" bind:value={curPass} invalid={changeField === "cur"} autofocus />
        <PassphraseField
          placeholder="New passphrase"
          autocomplete="new-password"
          meter
          bind:value={newPass}
          invalid={changeField === "new"}
        />
        <PassphraseField
          placeholder="Confirm new passphrase"
          autocomplete="new-password"
          bind:value={newPass2}
          invalid={changeField === "confirm"}
        />
        {#if changeErr}<span class="form-err" role="alert">{changeErr}</span>{/if}
        <span class="row-sub">
          Only this device changes. Each of your devices has its own passphrase, and your
          recovery phrase stays the same.
        </span>
        <div class="form-actions">
          <button type="button" class="ghost small-btn" onclick={() => (changeOpen = false)}>Cancel</button>
          <button type="submit" class="primary small-btn" disabled={changing}>
            {changing ? "Changing…" : "Change passphrase"}
          </button>
        </div>
      </form>
    {/if}
  </SettingsSection>

  <!-- ABOUT & UPDATES. Version and update are one statement, not two sections. -->
  <SettingsSection label="About &amp; updates">
    <div class="upd">
      <div class="upd-head">
        <span class="chip" class:spin-chip={upd.phase === "downloading" || upd.phase === "verifying"}>
          <Icon name="download" size={16} />
        </span>
        <span class="row-text">
          <span class="row-title">Concord {appVersion === "dev" ? "dev build" : appVersion || "…"}</span>
          <span class="row-sub">
            {#if !canUpdate}
              Updates arrive through the store this build came from.
            {:else if upd.phase === "downloading"}
              Downloading {upd.version}… {upd.percent}%
            {:else if upd.phase === "verifying"}
              Verifying {upd.version}…
            {:else if upd.phase === "ready"}
              {upd.version} installed — restart to finish.
            {:else if upd.phase === "error"}
              {upd.error}
            {:else if updInfo?.available}
              {updInfo.latest} is available.
            {:else if peerInfo?.available}
              {peerInfo.latest} is available from
              {peerInfo.peers === 1 ? "a peer" : `${peerInfo.peers} peers`} on your network.
            {:else if updInfo}
              You're on the latest version.
            {:else if canSelf}
              Updates install in place — one click, no downloads to juggle.
            {:else}
              Updates are signed releases: download one, then confirm the install.
            {/if}
          </span>
        </span>
        {#if canUpdate}
          {#if restarting}
            <button class="upd-btn" disabled>Restarting…</button>
          {:else if upd.phase === "downloading" || upd.phase === "verifying"}
            <button class="upd-btn" disabled>{upd.percent}%</button>
          {:else if upd.phase === "ready"}
            <button class="upd-btn" onclick={restartNow}>Restart now</button>
          {:else if updInfo?.available && canSelf}
            <button class="upd-btn" onclick={updateNow}>Update now</button>
          {:else if updInfo?.available}
            <a class="upd-btn link" href={updInfo.download || updInfo.url} target="_blank" rel="noreferrer">
              Download {updInfo.latest}
            </a>
          {:else if peerInfo?.available && canSelf}
            <button class="upd-btn" onclick={updateFromPeer}>Update from peer</button>
          {:else}
            <button class="upd-btn ghosted" onclick={checkNow} disabled={checking}>
              {checking ? "Checking…" : "Check for updates"}
            </button>
          {/if}
        {:else if appVersion}
          <button class="upd-btn ghosted" onclick={copyVersion}>
            {copiedVersion ? "Copied ✓" : "Copy version"}
          </button>
        {/if}
      </div>
      <!-- The bar is always in the layout, empty at rest: a card that grows a
           row when a download starts pushes everything under it down the page
           at the exact moment somebody is watching a number. -->
      {#if canUpdate && channel}
        <div class="upd-chan">
          <span class="chan-lbl">Update channel</span>
          <Segmented
            size="sm"
            label="Update channel"
            value={channel}
            onChange={pickChannel}
            disabled={upd.phase === "downloading" || upd.phase === "verifying" || restarting}
            options={[
              { value: "stable", label: "Stable" },
              { value: "dev", label: "Dev" },
            ]}
          />
          {#if leaveDev === "note" && channel === "stable"}
            <span class="chan-note">{RETURNS_NOTE}</span>
          {:else if leaveDev === "button" && upd.phase !== "ready"}
            <button
              class="upd-btn ghosted back"
              onclick={backToStable}
              disabled={upd.phase === "downloading" || upd.phase === "verifying" || restarting}>Back to stable</button
            >
          {/if}
        </div>
      {/if}
      {#if builtInHosts.length}
        <p class="built-rdv">Built-in rendezvous: {builtInHosts.join(", ")}</p>
      {/if}
      <div class="upd-bar" class:live={upd.phase === "downloading" || upd.phase === "verifying"}>
        <span style="width:{upd.phase === 'downloading' || upd.phase === 'verifying' ? upd.percent : 0}%"></span>
      </div>
    </div>
  </SettingsSection>

  <!-- LEAVING. Signing out locks this device; the passphrase opens it again,
       so it is a plain action, not a danger-zone one — but it is the last
       thing on the page and it says exactly what it does. -->
  <SettingsSection label="Session">
    <SettingRow
      icon="door"
      title="Sign out"
      sub="Your passphrase opens it again"
    >
      <button
        class="quiet small-btn signout"
        onclick={async () => {
          await signOut();
          location.reload();
        }}
      >
        Sign out
      </button>
    </SettingRow>
  </SettingsSection>
  </div>
</RailShell>

<style>
  .upd-chan {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: var(--sp-3);
    margin-top: var(--sp-2);
    padding-inline-start: calc(16px + var(--sp-5) - var(--sp-2));
  }
  .chan-lbl {
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  .upd-btn.back {
    margin-inline-start: auto;
  }
  .chan-note {
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  @media (max-width: 768px) {
    .upd-chan {
      padding-inline-start: 0;
      justify-content: space-between;
    }
    /* The phone's tap floor lifts each segment to 44px; the track grows with
       it instead of the chosen segment spilling out of it. */
    .upd-chan :global(.seg) {
      height: auto;
    }
    .upd-btn.back {
      flex-basis: 100%;
      margin-inline-start: 0;
    }
  }
  .built-rdv {
    margin: var(--sp-1) 0 0;
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  /* ---- who this account is ------------------------------------------------
     The one thing on this page that is not a control. It leads because every
     other row here is about protecting or replacing exactly this. */
  /* A line, not a card (no boxed cards in a settings pane): the avatar, the
     name and the status, with Edit profile on the trailing side. */
  .who {
    display: flex;
    align-items: center;
    gap: var(--sp-4);
    padding: var(--sp-4);
    border: 1px solid var(--hairline);
    border-radius: var(--radius-lg);
    background:
      radial-gradient(120% 140% at 0% 0%, color-mix(in srgb, var(--accent) 14%, transparent), transparent 60%),
      color-mix(in srgb, var(--bg-3) 50%, var(--bg-elevated));
    flex: none;
  }
  .who-text {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 3px;
  }
  .who-name {
    font-family: var(--display-font);
    font-size: var(--fs-display);
    font-weight: 600;
    line-height: 1.15;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .who-sub {
    font-size: var(--fs-small);
    line-height: 1.45;
    color: var(--text-muted);
    unicode-bidi: plaintext;
  }
  .who-edit {
    flex: none;
  }

  /* The recovery row's trailing control. A chevron would promise another page;
     this row opens in place, and the word says which way it is about to go. */
  .reveal {
    font-size: var(--fs-compact);
    font-weight: 650;
    color: var(--accent-hover);
    white-space: nowrap;
  }
  .reveal.open {
    color: var(--text-muted);
  }

  .inline-form {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding: 0 0 var(--sp-3);
  }
  .form-actions {
    display: flex;
    justify-content: flex-end;
    gap: var(--sp-2);
  }
  .form-err {
    font-size: var(--fs-small);
    color: var(--danger-text);
  }
  .phrase-body {
    display: flex;
    flex-direction: column;
    gap: 10px;
    padding: 0 0 var(--sp-3);
  }
  .phrase {
    display: grid;
    grid-template-columns: repeat(4, 1fr);
    gap: 5px;
    background: var(--bg-0);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    padding: 10px;
  }
  .word {
    display: flex;
    align-items: baseline;
    gap: 5px;
    font-family: ui-monospace, monospace;
    font-size: var(--fs-compact);
  }
  /* Which word this is, not decoration — you read it to check word 17. */
  .num {
    color: var(--text-muted);
    font-size: var(--fs-tiny);
    width: 16px;
    text-align: right;
  }
  .phrase-foot {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
  }
  .row-sub {
    font-size: var(--fs-small);
    line-height: 1.45;
    color: var(--text-muted);
  }
  .row-text {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .row-title {
    font-size: var(--fs-ui);
    font-weight: 500;
    line-height: 1.3;
  }
  .small-btn {
    flex-shrink: 0;
    font-size: var(--fs-compact);
    padding: 5px 14px;
  }
  .small-btn.done {
    color: var(--ok-text);
    border-color: var(--ok);
  }

  /* ---- this install -------------------------------------------------------- */
  /* The same line as a SettingRow: a muted 16px icon in the leading column,
     the version and its state, the one action on the trailing side. It was a
     card in the right half of a two-column grid, which squeezed "Updates
     install in place" into a 70px column one word per line. */
  .upd {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    padding: 0;
  }
  .upd-head {
    display: flex;
    align-items: center;
    gap: var(--sp-5);
    min-height: 38px;
  }
  .chip {
    display: grid;
    place-items: center;
    width: 16px;
    flex-shrink: 0;
    margin-right: calc(-1 * var(--sp-2));
    color: var(--text-muted);
  }
  .spin-chip :global(svg) {
    animation: upd-bob 1.1s ease-in-out infinite;
  }
  @keyframes upd-bob {
    0%,
    100% {
      transform: translateY(-1px);
    }
    50% {
      transform: translateY(2px);
    }
  }
  :global(:root[data-motion="reduced"]) .spin-chip :global(svg) {
    animation: none;
  }
  /* The md button: primary when there is an update to take, quiet to check. */
  .upd-btn {
    flex: none;
    display: inline-flex;
    align-items: center;
    min-height: 32px;
    font-size: var(--fs-compact);
    font-weight: 600;
    padding: 0 14px;
    border-radius: var(--radius-sm);
    border: none;
    background: var(--accent);
    color: var(--accent-fg);
    cursor: pointer;
    text-decoration: none;
  }
  .upd-btn:hover {
    background: var(--accent-hover);
  }
  .upd-btn:disabled {
    opacity: 0.7;
    cursor: default;
    box-shadow: none;
  }
  .upd-btn.ghosted {
    background: var(--bg-3);
    color: var(--text);
    font-weight: 500;
    box-shadow: none;
  }
  .upd-btn.ghosted:hover {
    background: var(--border);
  }
  .upd-btn.link {
    display: inline-flex;
    align-items: center;
  }
  /* Reserved, not conditional: see the note at the markup. At rest it is a
     hairline the width of the card, which reads as the floor of the section. */
  .upd-bar {
    height: 6px;
    border-radius: 999px;
    background: transparent;
    overflow: hidden;
    transition: background var(--dur-quick) ease;
  }
  .upd-bar.live {
    background: var(--bg-3);
  }
  .upd-bar span {
    display: block;
    height: 100%;
    border-radius: inherit;
    background: var(--accent);
    /* Progress, not a state change — see ModalChronicle. */
    transition: width 0.3s ease;
  }

  /* One column: the safety net, then this install, as groups of rows. */
  .desk-cols {
    display: contents;
  }
  /* The first section follows the account card, not the page header: it is
     the first child of this wrapper but not the first thing on the page. */
  .desk-cols > :global(.grp:first-child) {
    margin-top: var(--sp-3);
  }
  .signout {
    flex: none;
  }
  .signout:hover {
    color: var(--danger-text);
  }

  /* Phone: the word grid drops to two columns so long mnemonic words never
     collide, and sign-out goes full-width. */
  @media (max-width: 768px) {
    .who {
      padding: var(--sp-3);
      gap: var(--sp-3);
    }
    .who-sub {
      display: none;
    }
    .phrase {
      grid-template-columns: repeat(2, 1fr);
      gap: 7px;
    }
    .upd-head {
      flex-wrap: wrap;
    }
    .upd-btn {
      flex: 1 0 100%;
      min-height: 44px;
    }
  }
  /* A narrow desktop pane: three columns of mnemonic still fit, four do not. */
  @media (min-width: 769px) and (max-width: 1050px) {
    .phrase {
      grid-template-columns: repeat(3, 1fr);
    }
  }
</style>
