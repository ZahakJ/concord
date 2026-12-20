<script>
  // The consent sheet of a personal invite (docs/PERSONAL-INVITES.md 2.5).
  // The guild's owner sent this person a link made for one archived persona.
  // Redeeming it let them in; it linked nothing. Here they say whether that
  // persona is them. Yes signs the acceptance with this account's key and
  // sends it to the host; "Join without my history" declines and keeps the
  // seat. Neither is ever chosen for them, and closing the sheet chooses
  // neither: the invite waits, unanswered.
  //
  // The four digits are the check of section 2.2: Binary asks the Discord
  // account about them, or, for a link the owner handed out himself
  // (confirm "owner", 13.2), the owner asks the person to read them back in
  // the chat he sent the link to, and types what they say.
  import Modal from "./Modal.svelte";
  import Avatar from "../Avatar.svelte";
  import Icon from "../Icon.svelte";
  import { S, flash, pinvAnswered, refreshChronLinks, selectGuild } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { humanError } from "../lib/errors.js";

  let { onClose } = $props();
  const start = S.modal || {};
  let inv = $state(start.invite || null);
  let err = $state("");
  let sending = $state("");
  // After "Yes": the welcome card (4.4), in place of the question.
  let welcome = $state(false);

  $effect(() => {
    if (inv) return;
    api
      .personalInvites()
      .then((list) => {
        inv = (list || []).find((v) => v.state === "pending" && (!start.guild || v.guild === start.guild)) || null;
        if (!inv) onClose?.();
      })
      .catch((e) => (err = humanError(e)));
  });

  const span = $derived.by(() => {
    if (!inv?.first) return "";
    const d = new Date(inv.first * 1000);
    return d.toLocaleDateString(undefined, { month: "long", year: "numeric" });
  });
  const firstDay = $derived(
    inv?.first ? new Date(inv.first * 1000).toLocaleDateString(undefined, { day: "numeric", month: "long", year: "numeric" }) : "",
  );

  async function enter() {
    const g = inv?.guild;
    onClose?.();
    if (g && S.activeGuildId !== g) await selectGuild(g).catch(() => {});
  }

  const count = $derived(inv ? `${Number(inv.messages || 0).toLocaleString()} message${inv.messages === 1 ? "" : "s"}` : "");

  async function answer(yes) {
    if (!inv || sending) return;
    sending = yes ? "accept" : "decline";
    err = "";
    try {
      if (yes) await api.personalInviteAccept(inv.guild, inv.iid);
      else await api.personalInviteDecline(inv.guild, inv.iid);
      pinvAnswered[inv.iid] = true;
      await refreshChronLinks?.();
      if (yes) {
        welcome = true;
        return;
      }
      flash("Joined without your history", "success");
      onClose?.();
    } catch (e) {
      err = humanError(e);
    } finally {
      sending = "";
    }
  }
</script>

<Modal
  title={welcome ? "Welcome back" : "Is this you?"}
  subtitle={inv?.guildName ? (welcome ? inv.guildName : `An invite to ${inv.guildName}`) : ""}
  {onClose}
>
  {#if inv && welcome}
    <div class="pi" data-testid="pinvite-welcome">
      <div class="who">
        <Avatar name={inv.name} image={inv.avatar || ""} size={56} />
        <div class="who-text">
          <span class="pname">{inv.name}</span>
          <span class="dname">@{inv.discordName}</span>
        </div>
      </div>
      <p class="ask">
        {#if inv.messages > 0}
          <strong>{Number(inv.messages).toLocaleString()}</strong> of your messages are here.
          {#if firstDay}Your first was on {firstDay}.{/if}
        {:else}
          Your history is here, under your name.
        {/if}
      </p>
      <div class="sas">
        <span class="sas-label">Check code</span>
        <span class="digits">{inv.sas}</span>
        {#if inv.confirm === "owner"}
          <span class="sas-hint" data-testid="pinvite-sas-hint"
            >Tell {inv.ownerName || "the owner"} these four digits, in the chat where you got the link. Until {inv.ownerName
              ? "he confirms"
              : "they are confirmed"}, members see your link as not yet confirmed.</span
          >
        {:else}
          <span class="sas-hint" data-testid="pinvite-sas-hint"
            >Your Discord account has been sent a message with this code. Until you press <strong>That's me</strong> there,
            your old messages keep their old name.</span
          >
        {/if}
      </div>
      <div class="actions">
        <button type="button" class="primary" onclick={enter} data-testid="pinvite-enter">
          Open {inv.guildName || "the guild"}
        </button>
      </div>
    </div>
  {:else if inv}
    <div class="pi" data-testid="pinvite-consent">
      <div class="who">
        <Avatar name={inv.name} image={inv.avatar || ""} size={56} />
        <div class="who-text">
          <span class="pname">{inv.name}</span>
          <span class="dname">@{inv.discordName}</span>
          <span class="meta">{count}{span ? ` since ${span}` : ""}</span>
        </div>
      </div>
      {#if inv.roles?.length}
        <div class="roles">
          {#each inv.roles as r (r.name)}
            <span class="role"><span class="dot" style={r.color ? `background:${r.color}` : ""}></span>{r.name}</span>
          {/each}
        </div>
      {/if}

      <p class="ask">
        {inv.ownerName || "The guild's owner"} made this invite for <strong>{inv.name}</strong>, from the guild's Discord
        archive. If that was you, your old messages show under your name here, marked as yours.
      </p>

      <div class="sas" aria-label="Check code {inv.sas}">
        <span class="sas-label">Check code</span>
        <span class="digits" data-testid="pinvite-sas">{inv.sas}</span>
        <span class="sas-hint"
          >{inv.confirm === "owner"
            ? `${inv.ownerName || "The owner"} will ask you for these four digits in the chat where you got the link. Give them only there.`
            : "Your Discord account will be asked about these four digits."}</span
        >
      </div>

      <p class="note">
        <span class="note-ic" aria-hidden="true"><Icon name="info" size={15} /></span>
        <span>Until it is confirmed, your old messages keep their old name. Your profile is not changed. You can take
          yourself off later; that is for good.</span>
      </p>
      {#if err}<p class="err" role="alert">{err}</p>{/if}
      <div class="actions">
        <button type="button" class="ghost" disabled={!!sending} onclick={() => answer(false)} data-testid="pinvite-decline">
          {sending === "decline" ? "Joining…" : "Join without my history"}
        </button>
        <button type="button" class="primary" disabled={!!sending} onclick={() => answer(true)} data-testid="pinvite-accept">
          {sending === "accept" ? "Signing…" : `Yes, I'm ${inv.name}`}
        </button>
      </div>
    </div>
  {:else if err}
    <p class="err" role="alert">{err}</p>
  {:else}
    <p class="empty">Reading the invite…</p>
  {/if}
</Modal>

<style>
  .pi {
    display: flex;
    flex-direction: column;
    gap: var(--sp-4);
  }
  .who {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
  }
  .who-text {
    display: flex;
    flex-direction: column;
    min-width: 0;
    gap: 2px;
  }
  .pname {
    font-size: var(--fs-lg);
    font-weight: 700;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .dname,
  .meta {
    color: var(--text-muted);
    font-size: var(--fs-sm);
  }
  .roles {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1);
  }
  .role {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    padding: 2px 8px;
    border-radius: 999px;
    font-size: var(--fs-micro);
    background: color-mix(in srgb, var(--text) 7%, transparent);
  }
  .dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: var(--text-muted);
  }
  .ask {
    margin: 0;
    line-height: 1.5;
  }
  .sas {
    display: grid;
    grid-template-columns: auto 1fr;
    align-items: baseline;
    column-gap: var(--sp-3);
    padding: var(--sp-3);
    border-radius: var(--radius-md, 10px);
    background: color-mix(in srgb, var(--accent) 9%, transparent);
    box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--accent) 24%, transparent);
  }
  .sas-label {
    font-size: var(--fs-sm);
    color: var(--text-muted);
  }
  .digits {
    font-family: var(--font-mono, ui-monospace, monospace);
    font-size: 1.6em;
    font-weight: 700;
    letter-spacing: 0.18em;
    justify-self: end;
  }
  .sas-hint {
    grid-column: 1 / -1;
    font-size: var(--fs-micro);
    color: var(--text-muted);
  }
  .note {
    display: flex;
    gap: var(--sp-2);
    margin: 0;
    font-size: var(--fs-sm);
    color: var(--text-muted);
  }
  .note-ic {
    display: inline-flex;
    flex: none;
    margin-top: 2px;
  }
  .err {
    color: var(--danger);
    margin: 0;
  }
  .empty {
    color: var(--text-muted);
  }
  .actions {
    display: flex;
    justify-content: flex-end;
    flex-wrap: wrap;
    gap: var(--sp-2);
  }
</style>
