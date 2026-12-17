<script>
  // Your contact link (docs/CONTACT-LINKS.md). A standing offer: whoever opens
  // it can ask to talk with you, and nothing happens until you accept. The
  // core makes, lists and revokes links; this page shows them and nothing
  // else. Typographic on purpose: one QR, one line of link, a quiet list.
  import RailShell from "./RailShell.svelte";
  import Icon from "../Icon.svelte";
  import { S, flash } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { haptic } from "../lib/touch.js";

  let { onClose } = $props();

  let links = $state([]);
  let loaded = $state(false);
  let busy = $state("");
  let copied = $state(false);
  let renaming = $state("");
  let label = $state("");

  async function load() {
    try {
      links = (await api.contactLinks()) || [];
    } catch (err) {
      flash(err);
    } finally {
      loaded = true;
    }
  }
  $effect(() => {
    load();
  });

  const live = $derived(links.filter((l) => l.live));
  // The one shown large: the newest reusable link, else the newest live one.
  const main = $derived(live.find((l) => !l.once) || live[0] || null);
  const others = $derived(links.filter((l) => l !== main));

  let qr = $state("");
  $effect(() => {
    let alive = true;
    const url = main?.url;
    qr = "";
    if (!url) return;
    import("qrcode")
      .then(({ default: QRCode }) => QRCode.toDataURL(url, { margin: 1, width: 360, errorCorrectionLevel: "M" }))
      .then((d) => {
        if (alive) qr = d;
      })
      .catch(() => {});
    return () => (alive = false);
  });

  async function make(once) {
    busy = once ? "once" : "make";
    try {
      await api.mintContactLink(once, once ? "One-time" : "");
      await load();
    } catch (err) {
      flash(err);
    } finally {
      busy = "";
    }
  }

  async function revoke(l) {
    busy = l.id;
    try {
      await api.revokeContactLink(l.id);
      await load();
      flash("Link revoked. People who already reached you stay.", "success");
    } catch (err) {
      flash(err);
    } finally {
      busy = "";
    }
  }

  async function saveLabel(l) {
    try {
      await api.renameContactLink(l.id, label);
      renaming = "";
      await load();
    } catch (err) {
      flash(err);
    }
  }

  async function copy() {
    if (!main) return;
    try {
      await navigator.clipboard.writeText(main.url);
      haptic("light");
      copied = true;
      setTimeout(() => (copied = false), 1600);
    } catch (err) {
      flash(err);
    }
  }

  const canShare = typeof navigator !== "undefined" && !!navigator.share && S.isMobile;
  async function share() {
    try {
      await navigator.share({ text: main.url });
    } catch {
      /* dismissed */
    }
  }

  const when = (ms) => new Date(ms).toLocaleDateString(undefined, { month: "short", day: "numeric" });
  function linkState(l) {
    if (l.revoked) return "Revoked";
    if (l.spent) return "Used";
    if (!l.live) return "Lapsed";
    const bits = [l.once ? "One-time" : "Reusable"];
    if (l.once && l.expires) bits.push(`until ${when(l.expires)}`);
    if (l.pending) bits.push(`${l.pending} waiting`);
    if (l.dropped) bits.push(`${l.dropped} turned away`);
    return bits.join(" · ");
  }
</script>

<RailShell title="Your contact link" size="m" {onClose}>
  <p class="lead">
    Anyone with your link can ask to talk with you. Their request waits under Message requests, and
    nothing opens until you accept.
  </p>

  {#if !loaded}
    <p class="muted">Loading…</p>
  {:else if main}
    <section class="main" data-testid="contact-link-main">
      {#if qr}
        <img class="qr" src={qr} alt="Your contact link, as a QR code" />
      {/if}
      <div class="side">
        <span class="kind">{main.label || (main.once ? "One-time link" : "Your link")}</span>
        <code class="url" title={main.url}>{main.url}</code>
        <div class="acts">
          <button class="primary" onclick={copy}>
            <Icon name={copied ? "check" : "copy"} size={14} />
            {copied ? "Copied" : "Copy link"}
          </button>
          {#if canShare}
            <button class="link" onclick={share}>Share…</button>
          {/if}
          <button class="link danger" disabled={busy === main.id} onclick={() => revoke(main)}>Revoke</button>
        </div>
        <p class="note">
          It shows your safety number and your rendezvous, never your address. Revoking it stops new
          requests and leaves everyone else alone.
        </p>
      </div>
    </section>
  {:else}
    <section class="first">
      <button class="primary" disabled={!!busy} onclick={() => make(false)}>
        {busy === "make" ? "Making your link…" : "Make your link"}
      </button>
      <p class="note">Reusable until you revoke it: for a bio, a card or a guild's welcome.</p>
    </section>
  {/if}

  {#if loaded}
    <div class="more">
      <button class="link" disabled={!!busy} onclick={() => make(true)}>
        {busy === "once" ? "Making…" : "New one-time link"}
      </button>
      <span class="muted small">for one person; it ends when you accept them, or in a week.</span>
    </div>
  {/if}

  {#if others.length}
    <h4 class="h">Other links</h4>
    <ul class="list">
      {#each others as l (l.id)}
        <li class:off={!l.live}>
          {#if renaming === l.id}
            <form class="rename" onsubmit={(e) => (e.preventDefault(), saveLabel(l))}>
              <input bind:value={label} maxlength="48" placeholder="A name only you see" autofocus />
              <button class="link" type="submit">Save</button>
            </form>
          {:else}
            <span class="name">{l.label || (l.once ? "One-time link" : "Link")}</span>
          {/if}
          <span class="meta">{linkState(l)} · made {when(l.created)}</span>
          {#if l.live}
            <span class="row-acts">
              <button class="link" onclick={() => navigator.clipboard?.writeText(l.url).then(() => flash("Link copied", "success"))}>Copy</button>
              <button class="link" onclick={() => ((renaming = l.id), (label = l.label))}>Rename</button>
              <button class="link danger" disabled={busy === l.id} onclick={() => revoke(l)}>Revoke</button>
            </span>
          {/if}
        </li>
      {/each}
    </ul>
  {/if}
</RailShell>

<style>
  .lead {
    margin: 0 0 var(--sp-4);
    font-size: var(--fs-ui);
    line-height: 1.55;
    color: var(--text-muted);
    max-width: 52ch;
  }
  .main {
    display: flex;
    gap: var(--sp-5);
    align-items: flex-start;
  }
  .qr {
    flex: none;
    width: 168px;
    height: 168px;
    padding: var(--sp-2);
    box-sizing: border-box;
    border-radius: var(--radius-md);
    background: #fff;
  }
  .side {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }
  .kind {
    font-size: var(--fs-title);
    font-weight: 650;
    line-height: 1.2;
  }
  .url {
    font-family: var(--mono-font);
    font-size: var(--fs-small);
    color: var(--text-muted);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .acts {
    display: flex;
    align-items: center;
    gap: var(--sp-4);
    margin-top: var(--sp-1);
  }
  .acts .primary {
    display: inline-flex;
    align-items: center;
    gap: 6px;
  }
  .note {
    margin: var(--sp-2) 0 0;
    font-size: var(--fs-small);
    line-height: 1.5;
    color: var(--text-muted);
  }
  .first {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--sp-2);
  }
  .more {
    margin-top: var(--sp-5);
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: var(--sp-2);
  }
  .small {
    font-size: var(--fs-small);
  }
  .h {
    margin: var(--sp-6) 0 var(--sp-2);
    font-size: var(--fs-compact);
    font-weight: 600;
    color: var(--text-muted);
  }
  .list {
    list-style: none;
    margin: 0;
    padding: 0;
  }
  .list li {
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: var(--sp-1) var(--sp-3);
    padding: var(--sp-2) 0;
    border-top: 1px solid var(--border);
  }
  .list li.off {
    opacity: 0.6;
  }
  .name {
    font-size: var(--fs-ui);
    font-weight: 600;
  }
  .meta {
    font-size: var(--fs-small);
    color: var(--text-muted);
    flex: 1;
  }
  .row-acts {
    display: flex;
    gap: var(--sp-3);
  }
  .rename {
    display: flex;
    gap: var(--sp-2);
    align-items: baseline;
  }
  .rename input {
    font-size: var(--fs-ui);
    padding: 2px 6px;
  }
  .link.danger {
    color: var(--danger);
  }
  @media (max-width: 560px) {
    .main {
      flex-direction: column;
      align-items: center;
    }
    .side {
      align-items: center;
      text-align: center;
      width: 100%;
    }
    .url {
      align-self: stretch;
      max-width: 100%;
    }
    .more {
      flex-direction: column;
      gap: 2px;
    }
  }
</style>
