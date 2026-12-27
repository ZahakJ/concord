<script>
  // Connecting: show a code, or enter the other person's. The card is here
  // too, since it is what they will see.
  import { onDestroy } from "svelte";
  import Icon from "../Icon.svelte";
  import Segmented from "../Segmented.svelte";
  import QRScanner from "../QRScanner.svelte";
  import SocialPicture from "./SocialPicture.svelte";
  import SocialUnheard from "./SocialUnheard.svelte";
  import { S, flash } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { humanError } from "../lib/errors.js";
  import { MAX_NAME, MAX_NOTE, bytesOf, nameOf, timeLeft } from "../lib/social.js";

  // onchanged reads what is held again; onconnected fetches, so a new contact
  // has their name and posts at once.
  let { contacts, hasStore, onchanged, onconnected, onnonotes, onperson } = $props();

  // ---- the card ----
  let cardName = $state("");
  let cardNote = $state("");
  let cardKept = $state(true); // false until a name has been saved
  let cardBusy = $state(false);
  let cardSaid = $state("");
  let cardAsk = $state(false); // held: this device may be out of date
  api
    .socialCard()
    .then((c) => {
      cardKept = !!c?.name;
      cardName = c?.name || S.displayName || "";
      cardNote = c?.note || "";
    })
    .catch((err) => (cardSaid = humanError(err)));
  const cardOk = $derived(!!cardName.trim() && bytesOf(cardName) <= MAX_NAME && bytesOf(cardNote) <= MAX_NOTE);

  async function saveCard(e, unheard = false) {
    e?.preventDefault();
    if (cardBusy || !cardOk) return;
    cardBusy = true;
    cardSaid = "";
    cardAsk = false;
    try {
      const res = await api.socialSetCard(cardName.trim(), cardNote, unheard);
      cardKept = true;
      cardSaid = res?.unsent ? "Saved here. No store has it yet." : "Saved.";
      await onchanged();
    } catch (err) {
      if (err?.code === "social-no-notes") onnonotes();
      if (err?.code === "social-unheard") cardAsk = true;
      else cardSaid = `Not saved: ${humanError(err)}`;
    } finally {
      cardBusy = false;
    }
  }

  // ---- show or enter ----
  let way = $state("show");
  let meet = $state(true);
  let code = $state(null); // { code, expires }
  let qr = $state("");
  let now = $state(Date.now());
  let typed = $state("");
  let busy = $state(false);
  let failed = $state("");
  let newest = $state(""); // the contact this visit just connected
  let scanning = $state(false);
  let copied = $state(false);
  const canScan = typeof navigator !== "undefined" && !!navigator.mediaDevices?.getUserMedia;

  const done = $derived.by(() => {
    if (!newest) return "";
    const who = contacts.find((c) => c.id === newest);
    const name = who?.name?.trim();
    // A new code does not undo a shut-out; say so rather than imply it.
    if (who?.shut) return `${nameOf(who)} is still shut out. Let them back in from their page.`;
    return name ? `Connected with ${name}.` : "Connected.";
  });
  const left = $derived(code ? timeLeft(code.expires, now) : "");
  const clock = setInterval(() => (now = Date.now()), 1000);
  onDestroy(() => clearInterval(clock));

  // While a code is out, look for whoever takes it. The held feed is read,
  // which fetches nothing.
  let before = new Map();
  $effect(() => {
    if (!code) return;
    const watch = setInterval(async () => {
      await onchanged();
      // Someone connecting again has a new link and not a new id.
      const fresh = contacts.find((c) => before.get(c.id) !== c.link);
      if (!fresh) return;
      newest = fresh.id;
      code = null;
      onconnected();
    }, 3000);
    // Past its time a code connects nobody, so there is nothing to look for.
    const stop = setTimeout(() => clearInterval(watch), Math.max(0, code.expires - Date.now()) + 6000);
    return () => {
      clearInterval(watch);
      clearTimeout(stop);
    };
  });

  async function make() {
    busy = true;
    failed = "";
    newest = "";
    qr = "";
    copied = false;
    try {
      before = new Map(contacts.map((c) => [c.id, c.link]));
      const made = await api.socialCodeMake(meet);
      now = Date.now();
      code = made;
      const { default: QRCode } = await import("qrcode");
      qr = await QRCode.toDataURL(made.code, { margin: 1, width: 360, errorCorrectionLevel: "M" });
    } catch (err) {
      if (err?.code === "social-no-notes") onnonotes();
      failed = humanError(err);
    } finally {
      busy = false;
    }
  }

  async function copy() {
    try {
      await navigator.clipboard.writeText(code.code);
      copied = true;
    } catch (err) {
      flash(err);
    }
  }

  async function redeem(value, camera) {
    if (busy || !value.trim()) return;
    busy = true;
    failed = "";
    newest = "";
    try {
      newest = await api.socialCodeRedeem(value.trim(), camera);
      typed = "";
      await onchanged();
      onconnected();
    } catch (err) {
      if (err?.code === "social-no-notes") onnonotes();
      failed = humanError(err);
    } finally {
      busy = false;
    }
  }

  function scanned(value) {
    scanning = false;
    redeem(value, true);
  }
</script>

{#snippet card()}
  <form class="card" onsubmit={saveCard}>
    <h4>What your contacts see</h4>
    <label>
      Name
      <input bind:value={cardName} autocomplete="off" />
    </label>
    <label>
      About you (optional)
      <input bind:value={cardNote} autocomplete="off" />
    </label>
    {#if cardAsk}
      <SocialUnheard verb="Save anyway" busy={cardBusy || !cardOk} onyes={() => saveCard(null, true)} onno={() => (cardAsk = false)} />
    {/if}
    <div class="row">
      <button type="submit" class={cardKept ? "link" : "primary"} disabled={cardBusy || !cardOk}>
        {cardBusy ? "Saving…" : "Save"}
      </button>
      <span class="said" role="status">
        {bytesOf(cardName) > MAX_NAME ? "That name is too long." : bytesOf(cardNote) > MAX_NOTE ? "That is too long." : cardSaid}
      </span>
    </div>
  </form>
{/snippet}

<div class="connect">
  <!-- Without a name a contact sees "No name yet": ask before the code. -->
  {#if !cardKept}{@render card()}{/if}

  <Segmented
    label="How to connect"
    value={way}
    options={[
      { value: "show", label: "Show my code" },
      { value: "enter", label: "Enter a code" },
    ]}
    onChange={(v) => ((way = v), (failed = ""), (newest = ""))}
  />

  {#if way === "show"}
    {#if code && left}
      <div class="shown">
        {#if qr}<img class="qr" src={qr} alt="Your connect code as a QR code" />{/if}
        <code aria-label="Your connect code">{code.code}</code>
        <p class="note">Works once, for one person. Time left: {left}.</p>
        <div class="row">
          <button type="button" class="primary" onclick={copy}>
            <Icon name={copied ? "check" : "copy"} size={14} />
            {copied ? "Copied" : "Copy code"}
          </button>
          <button type="button" class="link" onclick={() => (code = null)}>Done</button>
        </div>
      </div>
    {:else}
      {#if code}<p class="warn" role="status">That code has expired. Make a new one.</p>{/if}
      <Segmented
        label="Where they are"
        value={meet}
        options={[
          { value: true, label: "They are here" },
          { value: false, label: "I will send it" },
        ]}
        onChange={(v) => (meet = v)}
      />
      <p class="note">
        {meet
          ? "Lasts 2 minutes. Whoever uses it is marked as met, so show it only to the person with you."
          : "Lasts 24 hours. Send it any way you like. Whoever uses it is marked as not met."}
      </p>
      <button type="button" class="primary" disabled={busy} onclick={make}>{busy ? "Making…" : "Show code"}</button>
    {/if}
  {:else}
    <form class="enter" onsubmit={(e) => (e.preventDefault(), redeem(typed, false))}>
      <label>
        Their code
        <input bind:value={typed} autocomplete="off" autocapitalize="off" spellcheck="false" />
      </label>
      <div class="row">
        <button type="submit" class="primary" disabled={busy || !typed.trim()}>{busy ? "Connecting…" : "Connect"}</button>
        {#if canScan}
          <button type="button" class="link" disabled={busy} onclick={() => (scanning = true)}>Scan it</button>
        {/if}
      </div>
      <p class="note">Scan it off their screen and they are marked as met. Typing or pasting does not do that.</p>
    </form>
  {/if}

  {#if failed}<p class="warn" role="alert">{failed}</p>{/if}
  <p class="done" role="status">{done}</p>

  {#if !hasStore}
    <p class="warn">You have no store yet. Add one first: whoever connects now has nothing of yours to read, and has to connect again once you have one.</p>
  {/if}
  {#if contacts.length}
    <h4>Your contacts</h4>
    <ul class="people">
      {#each contacts as c (c.id)}
        <li>
          <button type="button" onclick={() => onperson(c.id)}>
            <SocialPicture face author={c.id} hasPic={c.pic} look={c.face} name={nameOf(c)} size={32} />
            <span class="who">
              <span class="name">{nameOf(c)}</span>
              <span class="note">{c.shut ? "Shut out" : c.met ? "You met in person" : "You have not met in person"}</span>
            </span>
          </button>
        </li>
      {/each}
    </ul>
  {/if}

  {#if cardKept}{@render card()}{/if}
</div>

{#if scanning}
  <QRScanner onScan={scanned} onClose={() => (scanning = false)} />
{/if}

<style>
  .connect {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--sp-3);
  }
  h4 {
    margin: var(--sp-3) 0 0;
    font-size: var(--fs-compact);
    font-weight: 600;
    color: var(--text-muted);
  }
  form,
  .shown {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    align-self: stretch;
  }
  label {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .shown {
    align-items: center;
  }
  .qr {
    width: 200px;
    height: 200px;
    padding: var(--sp-2);
    box-sizing: border-box;
    border-radius: var(--radius-md);
    background: #fff;
  }
  code {
    max-width: 100%;
    font-family: var(--mono-font);
    font-size: var(--fs-small);
    color: var(--text-muted);
    text-align: center;
    overflow-wrap: anywhere;
    user-select: all;
  }
  .row {
    display: flex;
    align-items: center;
    gap: var(--sp-4);
  }
  .row .primary {
    display: inline-flex;
    align-items: center;
    gap: 6px;
  }
  .note,
  .said {
    margin: 0;
    font-size: var(--fs-small);
    line-height: 1.5;
    color: var(--text-muted);
  }
  .warn {
    margin: 0;
    font-size: var(--fs-small);
    color: var(--danger);
  }
  .done {
    margin: 0;
    font-size: var(--fs-ui);
    font-weight: 600;
  }
  .people {
    align-self: stretch;
    list-style: none;
    margin: 0;
    padding: 0;
  }
  .people button {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    width: 100%;
    min-height: 44px;
    padding: var(--sp-2) 0;
    border: 0;
    border-top: 1px solid var(--border);
    background: none;
    color: var(--text);
    font: inherit;
    text-align: left;
    cursor: pointer;
  }
  .who {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }
  .name {
    font-size: var(--fs-ui);
    font-weight: 600;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .card {
    margin-top: var(--sp-2);
  }
  @media (pointer: coarse) {
    .row button,
    .connect > .primary {
      min-height: 44px;
    }
  }
</style>
