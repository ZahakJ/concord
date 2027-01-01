<script>
  // The update, start to finish, in one place: what the new build is, its
  // notes, the download with a real progress bar (bytes of total, and Cancel),
  // then the last step, which differs by platform:
  //   - desktop and browser builds swapped their binary in place, verified,
  //     with the old one kept as .bak: Restart now;
  //   - Android staged the verified APK: Install hands it to the system
  //     installer, which asks once (a sideloaded app cannot skip that). If
  //     Android has not yet let Concord install apps, the dialog says so and
  //     opens that one switch, then carries on when the user comes back.
  // Every check that matters (signature, hash, version, channel, signer) is
  // the core's and the installer's (internal/bridge/apkupdate.go,
  // UpdateInstaller.java); this page only shows where things stand.
  import Modal from "./Modal.svelte";
  import Icon from "../Icon.svelte";
  import { onMount, onDestroy } from "svelte";
  import { api } from "../lib/api.js";
  import { S, flash } from "../lib/state.svelte.js";
  import { sheetNotes, inlineRuns } from "../lib/releasenotes.js";
  import {
    progressWords,
    updateStage,
    canInstallUpdates,
    openInstallPermission,
    installStagedUpdate,
    onInstallResult,
    restartIntoNewBuild,
  } from "../lib/appupdate.js";

  let { onClose } = $props();

  let info = $state(S.modal?.info || S.update || null); // CheckForUpdate view
  let prog = $state({ phase: "idle", percent: 0 });
  let install = $state(null); // the Android installer's word, see updateStage
  let installMsg = $state("");
  let checking = $state(true);
  const stage = $derived(updateStage(prog, install));
  const version = $derived(prog.version || info?.latest || "");
  const notes = $derived((info?.notes || "").trim());
  // The notes as the What's new deck reads them: headlines and taglines,
  // the markers read and never printed (releasenotes.js).
  const sheet = $derived(notes ? sheetNotes(notes, version) : null);

  let timer;
  function poll() {
    clearInterval(timer);
    timer = setInterval(async () => {
      try {
        prog = await api.updateState();
      } catch {
        return;
      }
      if (prog.phase !== "downloading" && prog.phase !== "verifying") clearInterval(timer);
    }, 300);
  }

  async function download() {
    install = null;
    installMsg = "";
    try {
      await api.applyUpdate();
      prog = { phase: "downloading", percent: 0, version: info?.latest };
      poll();
    } catch (err) {
      flash(err);
    }
  }
  async function cancel() {
    try {
      await api.cancelUpdate();
    } catch {
      /* an older core: the download just runs on */
    }
    clearInterval(timer);
    prog = await api.updateState().catch(() => ({ phase: "idle", percent: 0 }));
  }

  async function installNow() {
    installMsg = "";
    if (!(await canInstallUpdates())) {
      install = "needs-permission";
      return;
    }
    install = "starting";
    const r = await installStagedUpdate();
    if (r.status === "needs-permission") install = "needs-permission";
    else if (r.status === "failed") {
      install = "failed";
      installMsg = r.message || "";
    }
    // "started": the system's own screen comes up; its answer arrives below.
  }
  async function grant() {
    try {
      await openInstallPermission();
    } catch (err) {
      flash(err);
    }
  }
  // Back from the settings page with the switch on: go straight on.
  async function onVisible() {
    if (document.hidden || install !== "needs-permission") return;
    if (await canInstallUpdates()) installNow();
  }

  let offResult = () => {};
  onMount(async () => {
    offResult = onInstallResult((r) => {
      install = r?.status === "confirm" ? "confirm" : r?.status || "failed";
      installMsg = r?.message || "";
    });
    document.addEventListener("visibilitychange", onVisible);
    try {
      prog = await api.updateState();
      if (prog.phase === "downloading" || prog.phase === "verifying") poll();
    } catch {
      /* older core */
    }
    if (!info?.available) {
      try {
        info = await api.checkForUpdate();
      } catch {
        /* offline: the dialog says there is nothing to fetch */
      }
    }
    checking = false;
    // Opened from "Update" on the banner: the download starts at once.
    if (S.modal?.start && info?.available && stage === "offer") download();
  });
  onDestroy(() => {
    clearInterval(timer);
    offResult();
    document.removeEventListener("visibilitychange", onVisible);
  });

  const busy = $derived(stage === "downloading" || stage === "verifying");
  const pct = $derived(stage === "downloading" ? Math.max(0, Math.min(100, prog.percent || 0)) : 100);
</script>

{#snippet runs(text)}{#each inlineRuns(text) as r, i (i)}{#if r.t === "strong"}<strong>{r.v}</strong>{:else if r.t === "em"}<em>{r.v}</em>{:else if r.t === "code"}<code>{r.v}</code>{:else}{r.v}{/if}{/each}{/snippet}

<Modal title="Update Concord" {onClose}>
  <div class="upd" aria-live="polite">
    <div class="head">
      <span class="badge" class:done={stage === "restart" || stage === "install" || stage === "confirm"}>
        <Icon name={stage === "error" || stage === "failed" ? "alert" : "download"} size={20} />
      </span>
      <div class="who">
        <span class="ver">
          {#if version}Concord {version}{:else if checking}Checking…{:else}You're up to date{/if}
        </span>
        <span class="sub">
          {#if info?.current}You have {info.current}{/if}{#if info?.channel === "dev"} · Dev channel{/if}
        </span>
      </div>
    </div>

    {#if notes && (stage === "offer" || busy)}
      <div class="notes" data-testid="update-notes">
        <!-- With one feature, its headline says what the lead says. -->
        {#if sheet.features.length !== 1}
          {#each sheet.lead as p, i (i)}<p class="lead">{@render runs(p)}</p>{/each}
        {/if}
        {#if sheet.features.length}
          <ul class="feats">
            {#each sheet.features as f, i (i)}
              <li>
                <strong class="hl">{@render runs(f.headline)}</strong>
                {#if f.tagline}<span class="tl">{@render runs(f.tagline)}</span>{/if}
              </li>
            {/each}
          </ul>
        {/if}
        {#each sheet.fine as s, i (i)}
          <section class="fine">
            <h4>{@render runs(s.title)}</h4>
            {#if s.items.some((x) => x.kind === "li")}
              <ul>{#each s.items as it, j (j)}<li>{@render runs(it.text)}</li>{/each}</ul>
            {:else}
              {#each s.items as it, j (j)}<p>{@render runs(it.text)}</p>{/each}
            {/if}
          </section>
        {/each}
      </div>
    {/if}

    {#if busy}
      <div class="bar" class:indet={stage === "verifying"} role="progressbar" aria-valuemin="0" aria-valuemax="100" aria-valuenow={pct}>
        <span style:width="{pct}%"></span>
      </div>
      <div class="meter">
        <span>
          {#if stage === "verifying"}Checking the signature and the download…{:else}{progressWords(prog.done, prog.total)}{/if}
        </span>
        {#if stage === "downloading"}<span class="pct">{pct}%</span>{/if}
      </div>
    {:else if stage === "restart"}
      <p class="say">Downloaded and verified. Restart to start using {version}; the previous version is kept beside it.</p>
    {:else if stage === "install" || stage === "starting"}
      <p class="say">Downloaded and verified. Android will ask you once to confirm the install.</p>
    {:else if stage === "confirm"}
      <p class="say">Confirm the install in Android's dialog. Concord closes and reopens on the new version.</p>
    {:else if stage === "needs-permission"}
      <div class="ask">
        <p class="say">
          Android asks for your permission before an app can install updates, once. Open the setting, turn on
          <strong>Allow from this source</strong> for Concord, and come back here.
        </p>
      </div>
    {:else if stage === "cancelled"}
      <p class="say">The install was cancelled. The verified download is still here when you want it.</p>
    {:else if stage === "installed"}
      <p class="say">Installed. Concord is restarting on the new version.</p>
    {:else if stage === "failed"}
      <p class="say err">{installMsg || "The install did not finish."}</p>
    {:else if stage === "error"}
      <p class="say err">{prog.error || "The update did not finish."}</p>
    {:else if !checking && !info?.available}
      <p class="say">There is nothing newer on your channel.</p>
    {/if}

    <div class="actions">
      {#if busy}
        <button class="ghost" onclick={cancel} disabled={stage === "verifying"}>Cancel</button>
      {:else if stage === "restart"}
        <button class="ghost" onclick={onClose}>Later</button>
        <button class="primary" onclick={restartIntoNewBuild}><Icon name="rotate" size={16} /> Restart now</button>
      {:else if stage === "install" || stage === "cancelled" || stage === "failed"}
        <button class="ghost" onclick={onClose}>Later</button>
        <button class="primary" onclick={installNow}>{stage === "install" ? "Install" : "Try again"}</button>
      {:else if stage === "starting" || stage === "confirm"}
        <button class="primary" disabled>Installing…</button>
      {:else if stage === "needs-permission"}
        <button class="ghost" onclick={onClose}>Later</button>
        <button class="primary" onclick={grant}>Open setting</button>
      {:else if stage === "error"}
        <button class="ghost" onclick={onClose}>Close</button>
        <button class="primary" onclick={download}>Try again</button>
      {:else if info?.available}
        <button class="ghost" onclick={onClose}>Later</button>
        <button class="primary" onclick={download}><Icon name="download" size={16} /> Download</button>
      {:else}
        <button class="ghost" onclick={onClose}>Close</button>
      {/if}
    </div>
  </div>
</Modal>

<style>
  .upd {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
  }
  .head {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
  }
  .badge {
    flex: none;
    display: grid;
    place-items: center;
    width: 44px;
    height: 44px;
    border-radius: var(--radius-md);
    color: var(--accent-text, var(--accent));
    background: color-mix(in srgb, var(--accent) 14%, transparent);
    transition: background var(--dur-calm) ease;
  }
  .badge.done {
    color: #fff;
    background: linear-gradient(160deg, color-mix(in srgb, var(--accent) 78%, #fff), var(--accent));
  }
  .who {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }
  .ver {
    font-family: var(--display-font);
    font-size: var(--fs-title, 1.15rem);
    font-weight: 600;
    color: var(--text);
  }
  .sub {
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  .notes {
    max-height: min(calc(46 * var(--vh)), 420px);
    overflow: auto;
    padding: var(--sp-3) var(--sp-4);
    border: 1px solid var(--hairline);
    border-radius: var(--radius-lg);
    background: color-mix(in srgb, var(--bg-3) 50%, var(--bg-elevated));
    font-size: var(--fs-ui);
    line-height: 1.5;
    color: var(--text);
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
  }
  .notes p,
  .notes ul,
  .notes h4 {
    margin: 0;
  }
  .notes .lead {
    color: var(--text);
  }
  .feats {
    list-style: none;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
  }
  .feats li {
    display: flex;
    flex-direction: column;
    gap: 2px;
    padding-inline-start: var(--sp-3);
    border-inline-start: 2px solid color-mix(in srgb, var(--accent) 55%, transparent);
  }
  .feats .hl {
    font-weight: 600;
    color: var(--text);
  }
  .feats .tl {
    color: var(--text-muted);
    font-size: var(--fs-small);
  }
  .fine h4 {
    font-size: var(--fs-small);
    font-weight: 600;
    letter-spacing: 0.02em;
    color: var(--text-muted);
    margin-bottom: var(--sp-1);
  }
  .fine ul {
    padding-inline-start: 1.1em;
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    font-size: var(--fs-small);
    color: var(--text);
  }
  .fine p {
    font-size: var(--fs-small);
    color: var(--text);
  }
  @media (max-width: 768px), (max-device-width: 599px) and (pointer: coarse), (max-device-height: 599px) and (pointer: coarse) {
    .notes {
      max-height: calc(56 * var(--dvh));
    }
  }
  .bar {
    position: relative;
    height: 8px;
    border-radius: 999px;
    overflow: hidden;
    background: color-mix(in srgb, var(--text) 10%, transparent);
  }
  .bar > span {
    position: absolute;
    inset: 0 auto 0 0;
    border-radius: inherit;
    background: var(--accent);
    transition: width var(--dur-standard) linear;
  }
  .bar.indet > span {
    width: 35% !important;
    animation: slide 1.1s ease-in-out infinite;
  }
  @keyframes slide {
    from {
      left: -35%;
    }
    to {
      left: 100%;
    }
  }
  .meter {
    display: flex;
    justify-content: space-between;
    font-size: var(--fs-compact);
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
  }
  .pct {
    color: var(--text);
    font-weight: 600;
  }
  .say {
    margin: 0;
    font-size: var(--fs-ui);
    line-height: 1.5;
    color: var(--text-muted);
  }
  .say.err {
    color: var(--danger-text);
  }
  .actions button :global(svg) {
    margin-inline-end: 6px;
    vertical-align: -3px;
  }
</style>
