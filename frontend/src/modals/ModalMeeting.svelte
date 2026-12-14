<script>
  import Caution from "./Caution.svelte";
  // The just-created instant meeting. Two ways in:
  //   • the GUEST LINK — they click it and land in a browser meeting window,
  //     no install, no account (the killer demo);
  //   • the invite code — for people who have (or want) the full app, which
  //     keeps them fully end-to-end encrypted.
  import Modal from "./Modal.svelte";
  import Icon from "../Icon.svelte";
  import Switch from "../Switch.svelte";
  import { onMount } from "svelte";
  import { api } from "../lib/api.js";
  import { S, flash, appLocale } from "../lib/state.svelte.js";
  import { haptic } from "../lib/touch.js";

  // reopened: brought back from the call's menu after the first dialog was
  // closed — the same link, not a new one, and no lifetime is pre-chosen
  // because what is left of it is whatever was picked back then.
  let { code, guestLink = "", guildId = "", expires = 0, reopened = false, onClose } = $props();

  const DOWNLOAD = "https://github.com/ZahakJ/concord/releases/latest";

  // How long the link works. The room dies with it — one lifetime, not two
  // things to reason about — so the label says so out loud. These MIRROR
  // meetingLifetimes in internal/app/guild.go, which is what actually validates
  // the choice; anything off that menu is refused rather than rounded.
  const LIFETIMES = [
    { hours: 1, label: "1 hour" },
    { hours: 24, label: "24 hours" },
    { hours: 24 * 7, label: "7 days" },
    { hours: 24 * 30, label: "30 days" },
  ];

  let link = $state(guestLink);
  let expiresAt = $state(expires);
  // A brand-new meeting is on the 24h default, so that chip starts selected —
  // the control reads as "this is what it is now", not as an unanswered question.
  let picked = $state(reopened ? 0 : 24);
  let busy = $state(false);

  // Absolute date AND the human distance: "until Tue 3 Feb, 14:20" answers the
  // "can I send this to next week's meeting?" question that "in 7 days" doesn't.
  const expiryText = $derived(
    expiresAt
      ? new Date(expiresAt).toLocaleString(appLocale(), {
          weekday: "short",
          day: "numeric",
          month: "short",
          hour: "2-digit",
          minute: "2-digit",
        })
      : "",
  );

  async function setLifetime(hours) {
    if (!guildId || busy || hours === picked) return;
    busy = true;
    try {
      // Re-minting returns the SAME url with a new expiry, so a link already
      // pasted somewhere keeps working.
      link = await api.createGuestLink(guildId, hours);
      expiresAt = await api.meetingExpiry(guildId);
      picked = hours;
    } catch (err) {
      flash(err);
    } finally {
      busy = false;
    }
  }

  // History is off by default: a guest sees only what is said after they are
  // let in. The host can let guests read the last 30 messages instead.
  let history = $state(false);
  let historyBusy = $state(false);
  async function loadHistory() {
    if (!guildId || !link) return;
    try {
      history = !!(await api.guestLinkHistory(guildId));
    } catch {
      /* unknown: the switch stays off, which is the default */
    }
  }
  async function toggleHistory() {
    if (!guildId || historyBusy) return;
    historyBusy = true;
    const next = !history;
    try {
      await api.setGuestLinkHistory(guildId, next);
      history = next;
    } catch (err) {
      flash(err);
    } finally {
      historyBusy = false;
    }
  }

  // Revoking deletes the link and ends every guest session in the meeting at
  // once. Nothing is minted until the host asks for a new link.
  let revoked = $state(false);
  async function revoke() {
    if (!guildId || busy) return;
    busy = true;
    try {
      await api.revokeGuestLink(guildId);
      revoked = true;
      link = "";
      history = false;
    } catch (err) {
      flash(err);
    } finally {
      busy = false;
    }
  }
  async function newLink() {
    if (!guildId || busy) return;
    busy = true;
    try {
      link = await api.createGuestLink(guildId, picked || 0);
      expiresAt = await api.meetingExpiry(guildId);
      revoked = false;
      await loadHistory();
    } catch (err) {
      flash(err);
    } finally {
      busy = false;
    }
  }

  const guestBlurb = $derived(
    link
      ? `Hop on a quick call with me ⚡\n\n${link}\n\n` +
        `Just click it — it opens in your browser, no install, no account.` +
        (expiryText ? `\n\n(The link works until ${expiryText}.)` : "")
      : "",
  );

  const appBlurb =
    `Join my Concord meeting ⚡\n` +
    `\n` +
    `1. Grab Concord (free, no account needed): ${DOWNLOAD}\n` +
    `2. Open it, pick any passphrase, and paste this invite:\n` +
    `\n` +
    `${code}\n` +
    `\n` +
    `See you there! (End-to-end encrypted — no server ever sees the call.)`;

  // The guest page tells the person who clicks the link that a relay-less call
  // shows their IP to everyone else in it. This is the other half of that
  // sentence, and it was missing: the person HANDING the link to a stranger was
  // told only that guests aren't end-to-end encrypted, and learned about their
  // own address from a toast at the moment they joined the call — after the link
  // had already gone out. Same condition the guest page uses (a meeting always
  // asks for the relay, so the only question is whether one exists), so the
  // warning appears exactly when there is something to warn about.
  let noRelay = $state(false);
  onMount(async () => {
    loadHistory();
    try {
      const cfg = await api.callIceServers();
      noRelay = cfg?.relayAvailable !== true;
    } catch {
      /* can't tell: say nothing rather than guess in either direction */
    }
  });

  let copied = $state("");
  function copy(what, text) {
    navigator.clipboard?.writeText(text);
    haptic("light");
    copied = what;
    setTimeout(() => (copied = ""), 1600);
  }

  // Getting the link to someone is the entire purpose of this screen, and on a
  // phone the destination is another messaging app. Copy-then-switch-then-paste
  // is the desktop route; the OS share sheet is the native one. Copy stays as
  // the fallback for when the sheet is dismissed or missing.
  const canShare = typeof navigator !== "undefined" && !!navigator.share && S.isMobile;
  async function share(text) {
    try {
      await navigator.share({ text });
      haptic("light");
    } catch {
      /* dismissed or refused — Copy is still right there */
    }
  }
</script>

<Modal title={reopened ? "Meeting details" : "Your meeting is live"} wide {onClose}>
  {#if link}
    <section class="way primary-way">
      <div class="way-head">
        <span class="chip guest"><Icon name="link" size={15} /></span>
        <div class="way-text">
          <strong>Guest link — no install</strong>
          <span class="muted">They click it and they're in, right in their browser.</span>
        </div>
      </div>
      <div class="link-row">
        <code class="link">{link}</code>
        {#if canShare}
          <button class="primary" onclick={() => share(link)}>Share…</button>
        {/if}
        <button class="ghost" class:done={copied === "link"} onclick={() => copy("link", link)}>
          {copied === "link" ? "Copied ✓" : "Copy link"}
        </button>
      </div>
      <div class="life">
        <span class="muted tiny life-label">Works for</span>
        <div class="chips" role="group" aria-label="Guest link lifetime">
          {#each LIFETIMES as l (l.hours)}
            <button
              class="chip-btn"
              class:on={picked === l.hours}
              disabled={busy || !guildId}
              onclick={() => setLifetime(l.hours)}
            >
              {l.label}
            </button>
          {/each}
        </div>
      </div>
      {#if expiryText}
        <p class="muted tiny" aria-live="polite">
          Link and meeting expire <strong>{expiryText}</strong>. Until then the
          link lets in up to 5 guests — lock the call to make them knock first,
          which is how you'd run office hours.
        </p>
      {/if}
      <button
        class="ghost small"
        class:done={copied === "guest"}
        onclick={() => (canShare ? share(guestBlurb) : copy("guest", guestBlurb))}
      >
        {#if canShare}
          Share link + a friendly note
        {:else}
          {copied === "guest" ? "Copied ✓" : "Copy link + a friendly note"}
        {/if}
      </button>
      <label class="hist">
        <span>Guests can read the last 30 messages</span>
        <Switch on={history}>
          <input
            type="checkbox"
            role="switch"
            aria-label="Guests can read the last 30 messages"
            checked={history}
            disabled={historyBusy || !guildId}
            onchange={(e) => {
              e.currentTarget.checked = history;
              toggleHistory();
            }}
          />
        </Switch>
      </label>
      <p class="muted tiny">
        Guests join the chat and the call, labelled in the room. Their chat and
        calls are encrypted between the guest's browser and your app; the
        rendezvous relays only ciphertext. It also serves the guest page, so an
        operator who altered that page could read the meeting.
      </p>
      <button class="ghost small danger" disabled={busy || !guildId} onclick={revoke}>
        Revoke link
      </button>
      {#if noRelay}
        <Caution
          text="No media relay: whoever opens the link may see your IP once you're both on the call."
          detail="A connected rendezvous does not hide that; only a media relay does."
        />
      {/if}
    </section>
  {/if}

  <section class="way">
    <div class="way-head">
      <span class="chip"><Icon name="concorde" size={15} /></span>
      <div class="way-text">
        <strong>Invite to the full app</strong>
        <span class="muted">Voice + chat, fully end-to-end encrypted. Best for people who'll stick around.</span>
      </div>
    </div>
    <div class="btn-row">
      <button class="ghost" class:done={copied === "code"} onclick={() => copy("code", code)}>
        {copied === "code" ? "Copied ✓" : "Copy invite code"}
      </button>
      <button
        class:done={copied === "app"}
        onclick={() => (canShare ? share(appBlurb) : copy("app", appBlurb))}
      >
        <Icon name="copy" size={14} />
        {#if canShare}
          Share invitation
        {:else}
          {copied === "app" ? "Copied ✓" : "Copy invitation"}
        {/if}
      </button>
    </div>
  </section>

  {#if revoked}
    <section class="way primary-way">
      <p class="muted" aria-live="polite">
        The link is revoked: it no longer works, and any guests were sent out.
      </p>
      <button class="primary" disabled={busy} onclick={newLink}>New link</button>
    </section>
  {/if}

  {#if !link && !revoked}
    <p class="muted tiny nofoot">
      Guest links (browser, no install) need a rendezvous server — set one in
      Settings → Connection.
    </p>
  {/if}
</Modal>

<style>
  /* Each way is a group, told apart by a hairline — not a bordered card
     with a tinted ground for the recommended one. */
  .way {
    padding: var(--sp-3) 0;
    display: flex;
    flex-direction: column;
    gap: 9px;
  }
  .hist {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-3);
    font-size: var(--fs-ui);
    cursor: pointer;
  }
  .hist input {
    position: absolute;
    inset: 0;
    opacity: 0;
    margin: 0;
    cursor: pointer;
  }
  .danger {
    color: var(--danger);
    align-self: flex-start;
  }
  .way + .way {
    border-top: 1px solid var(--hairline);
  }
  .way-head {
    display: flex;
    align-items: flex-start;
    gap: 10px;
  }
  .chip {
    display: grid;
    place-items: center;
    width: 16px;
    height: 20px;
    flex: none;
    color: var(--text-muted);
  }
  .chip.guest {
    color: var(--text-muted);
  }
  .way-text {
    display: flex;
    flex-direction: column;
    gap: 1px;
    font-size: var(--fs-ui);
  }
  .way-text .muted {
    font-size: var(--fs-compact);
    line-height: 1.45;
  }
  .link-row {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .link {
    flex: 1;
    min-width: 0;
    background: var(--bg-0);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    padding: 8px 10px;
    font-size: var(--fs-small);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .btn-row {
    display: flex;
    justify-content: flex-end;
    gap: var(--sp-2);
  }
  .btn-row button,
  .link-row button {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    flex: none;
  }
  .life {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    flex-wrap: wrap;
  }
  .life-label {
    flex: none;
  }
  .chips {
    display: flex;
    gap: 6px;
    flex-wrap: wrap;
  }
  .chip-btn {
    font-size: var(--fs-compact);
    padding: 5px 10px;
    background: var(--bg-0);
    border: 1px solid var(--border);
    color: var(--text-muted);
  }
  .chip-btn.on {
    border-color: var(--accent);
    background: var(--accent-soft);
    color: var(--accent-hover);
  }
  .chip-btn:disabled {
    opacity: 0.55;
    cursor: default;
  }
  .small {
    font-size: var(--fs-compact);
    padding: 6px 10px;
    align-self: flex-start;
  }
  .done {
    background: var(--ok) !important;
    color: var(--ok-fg);
  }
  .tiny {
    font-size: var(--fs-small);
    margin: 0;
    line-height: 1.5;
  }
  .nofoot {
    margin-top: 10px;
  }
  /* A 393px sheet cannot hold a truncated URL and two buttons on one line, and
     the pair of copy buttons below it were huddling at the right edge. Both
     become stacked full-width rows — the same treatment app.css gives .actions. */
  @media (pointer: coarse), (max-width: 768px) {
    .link-row,
    .btn-row {
      flex-wrap: wrap;
    }
    .link {
      flex: 1 0 100%;
    }
    .btn-row button,
    .link-row button {
      flex: 1;
      justify-content: center;
    }
  }
</style>
