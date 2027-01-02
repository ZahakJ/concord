<script>
  import RailShell from "./RailShell.svelte";
  import Icon from "../Icon.svelte";
  import Avatar from "../Avatar.svelte";
  import GuildHead from "./GuildHead.svelte";
  import SettingsSection from "./SettingsSection.svelte";
  import { inviteText } from "../lib/invitetext.js";
  import { S, flash, refreshGuilds, nameFor } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { haptic } from "../lib/touch.js";
  let { code = "", guildId = "", onCopy, onClose } = $props();
  // The guild the code is for: the one the caller named (a guild's menu can
  // invite to a guild that is not open), else the open one.
  const gid = $derived(guildId || S.activeGuildId);
  const guild = $derived(S.guilds.find((x) => x.id === gid) || null);

  // Reached from the guild rail there is no code in hand: a rail entry is a
  // destination, not a call site that can go and fetch one first. So the panel
  // fetches its own when it was handed none, which is also what makes "Invite
  // people" a place you can walk back to rather than a button you have to find
  // again. Every other caller still passes the code it already had.
  let own = $state("");
  const shown = $derived(code || own);
  $effect(() => {
    if (code || own || !gid) return;
    let live = true;
    api.inviteCode(gid).then(
      (c) => {
        if (live) own = c;
      },
      (err) => flash(err),
    );
    return () => (live = false);
  });

  // The code as a picture. Three hundred characters is not a thing anyone reads
  // aloud or retypes, and until now the only way to move it between two people
  // in the same room was a messaging app and a round trip through the network
  // the code exists to bootstrap. A camera does it directly.
  //
  // The qrcode library is a lazy chunk (it is 152KB and most sessions never
  // open this dialog); a failure to load simply leaves the code on its own,
  // which is exactly what this dialog was before.
  let qr = $state("");
  $effect(() => {
    let live = true;
    const raw = shown;
    if (!raw) return;
    import("qrcode")
      .then(({ default: QRCode }) =>
        QRCode.toDataURL(raw, { margin: 1, width: 320, errorCorrectionLevel: "L" }),
      )
      .then((url) => {
        if (live) qr = url;
      })
      .catch(() => {
        /* no picture, same dialog as before */
      });
    return () => (live = false);
  });

  // Copy invite sends a sentence a person can read (lib/invitetext.js): the
  // guild, the code, where to paste it. No link: nothing the code does not
  // already carry. The button is the one confirmation: it turns into
  // "Copied", and no toast says it again (App's onCopy flashes one).
  const message = $derived(shown ? inviteText(guild?.name, shown) : "");
  // The same code as a link a person can tap in any chat (the core makes it:
  // the project's invite page, the code in the fragment, which never reaches
  // that host). Tapped, it opens Concord at Join with the code filled in, or
  // says how to get Concord first. Fetched ahead so Copy link writes at once.
  let link = $state("");
  $effect(() => {
    if (!shown || !gid) return;
    let live = true;
    api.inviteLink(gid).then(
      (l) => {
        if (live) link = l || "";
      },
      () => {},
    );
    return () => (live = false);
  });
  let copied = $state("");
  let copyTimer = 0;
  async function copy(what) {
    if (!shown) return;
    const text = what === "link" ? link : message;
    if (!text) return;
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      onCopy(text); // the app's own path, with its toast, when this one is refused
      return;
    }
    haptic("light");
    copied = what;
    clearTimeout(copyTimer);
    copyTimer = setTimeout(() => (copied = ""), 1600);
  }
  // An invite code carries no expiry: it works until the guild changes who
  // may come in (Who can come in). Revoking one code is for the contact
  // links work; when it lands, its control goes in `.terms` below.
  const terms = $derived(
    guild?.door === "invited" ? "Does not expire. Only people this guild invited can use it." : "Does not expire. Anyone with it can join.",
  );

  // On a phone the whole point of this screen is to get the code into whatever
  // messaging app the other person is already in. Copy-then-switch-apps-then-
  // paste is the desktop
  // metaphor; the OS share sheet is one tap. Offered only where it exists, and
  // it falls back to Copy if the sheet is dismissed or the API is missing.
  const canShare = typeof navigator !== "undefined" && !!navigator.share && S.isMobile;
  async function share() {
    try {
      await navigator.share({ text: message });
      haptic("light");
    } catch {
      /* dismissed, or the platform refused — the Copy button is still there */
    }
  }

  // Add verified contacts straight in — no code needed. Their client
  // auto-accepts only because they verified US, so this is safe both ways.
  const memberFprs = $derived(new Set(S.members.map((m) => m.fingerprint)));
  // S.members is the open guild's, so the list is offered only there.
  const candidates = $derived(
    gid === S.activeGuildId ? S.contacts.filter((c) => c.verified && !memberFprs.has(c.fingerprint)) : [],
  );
  let busy = $state("");
  let added = $state(new Set());
  async function add(c) {
    busy = c.fingerprint;
    try {
      await api.addMember(gid, c.fingerprint);
      added = new Set([...added, c.fingerprint]);
      flash(`Invited ${nameFor(c.fingerprint) || "them"} — they'll show up when they accept`, "success");
      setTimeout(refreshGuilds, 2500);
    } catch (err) {
      flash(err);
    } finally {
      busy = "";
    }
  }
</script>

<RailShell title="Invite people" size="m" {onClose}>
  <GuildHead g={guild}>
    <h3 class="gname">{guild?.name || "This guild"}</h3>
  </GuildHead>

  <!-- The invitation as it will be read: what Copy puts on the clipboard,
       a sentence and the code, not a bare 300-character string cut off
       mid-way. The QR is the same code for a camera in the room. -->
  <section class="invite" aria-label="Invitation">
    {#if qr}
      <figure class="qr">
        <img src={qr} alt="This invite code, as a QR code" />
        <figcaption>Scan with a phone camera</figcaption>
      </figure>
    {/if}
    <div class="code-side">
      {#if shown}
        <!-- No code on screen: three hundred characters cut off mid-way said
             nothing. The QR carries it, and Copy invite copies it whole. -->
        <p class="said" data-testid="invite-said" title={shown}>Join <strong>{guild?.name || "this guild"}</strong> on Concord</p>
        <p class="terms">Copy invite puts the whole invitation, code included, on the clipboard. Copy link gives a link that opens Concord with it.</p>
      {:else}
        <p class="said faint">Fetching this guild's code…</p>
      {/if}
      <p class="terms" data-testid="invite-terms">{terms}</p>
      <div class="go">
        <button class="primary" class:ok={copied === "invite"} disabled={!shown} onclick={() => copy("invite")}>
          <Icon name={copied === "invite" ? "check" : "copy"} size={14} />
          {copied === "invite" ? "Copied" : "Copy invite"}
        </button>
        <button class="quiet" class:ok={copied === "link"} disabled={!link} onclick={() => copy("link")} data-testid="invite-copy-link">
          <Icon name={copied === "link" ? "check" : "link"} size={14} />
          {copied === "link" ? "Copied" : "Copy link"}
        </button>
        {#if canShare}
          <button class="quiet" disabled={!shown} onclick={share}>Share…</button>
        {/if}
      </div>
    </div>
  </section>

  {#if candidates.length}
    <SettingsSection label="Add a verified contact" desc="No code needed. They join once they accept.">
      <div class="add-list">
        {#each candidates as c (c.fingerprint)}
          <div class="add-row">
            <Avatar
              name={nameFor(c.fingerprint)}
              image={c.avatar || ""}
              emoji={c.emoji || ""}
              color={c.color || ""}
              size={28}
            />
            <span class="who">
              <strong>{nameFor(c.fingerprint)}</strong>
            </span>
            {#if added.has(c.fingerprint)}
              <span class="done tiny"><Icon name="check" size={12} /> Invited</span>
            {:else}
              <button class="quiet sm" disabled={busy === c.fingerprint} onclick={() => add(c)}>
                {busy === c.fingerprint ? "Adding…" : "Add"}
              </button>
            {/if}
          </div>
        {/each}
      </div>
    </SettingsSection>
  {/if}
</RailShell>

<style>
  .gname {
    margin: 0;
    font-size: var(--fs-title);
    font-weight: 700;
    line-height: 1.2;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .gsub {
    margin: 0;
    font-size: var(--fs-compact);
    line-height: 1.45;
    color: var(--text-muted);
  }
  /* No card: the QR's own white plate is the one object here. */
  .invite {
    display: flex;
    align-items: center;
    gap: var(--sp-5);
  }
  .qr {
    margin: 0;
    flex: none;
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--sp-2);
  }
  /* White, rounded, its own quiet zone, whatever the theme. */
  .qr img {
    display: block;
    width: 172px;
    height: 172px;
    box-sizing: border-box;
    padding: var(--sp-3);
    border-radius: var(--radius-lg);
    background: #fff;
    box-shadow:
      0 1px 2px rgb(0 0 0 / 0.08),
      0 6px 18px rgb(0 0 0 / 0.1);
  }
  .qr figcaption {
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .code-side {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }
  .said {
    margin: 0;
    font-size: var(--fs-ui);
    color: var(--text-muted);
  }
  .said strong {
    color: var(--text);
  }
  .terms {
    margin: 0;
    font-size: var(--fs-small);
    line-height: 1.45;
    color: var(--text-muted);
  }
  .faint {
    color: var(--text-faint);
  }
  .go {
    display: flex;
    gap: var(--sp-2);
    margin-top: var(--sp-1);
  }
  .go .primary {
    flex: 1;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 6px;
  }
  /* Copied: the check and the word say it; the button keeps its own colour.
     --ok is the theme's ink, and on the dark theme that flashed a cream
     slab (walkthrough 068). */
  .primary.ok {
    background: var(--accent);
    color: var(--accent-fg);
  }
  .add-list {
    display: flex;
    flex-direction: column;
    max-height: 240px;
    overflow-y: auto;
  }
  .add-row {
    display: flex;
    align-items: center;
    gap: 10px;
    min-height: 44px;
    padding: 6px 0;
  }
  .add-row + .add-row {
    border-top: 1px solid var(--hairline);
  }
  .who {
    display: flex;
    flex-direction: column;
    min-width: 0;
    flex: 1;
  }
  .who strong {
    font-size: var(--fs-ui);
    font-weight: 500;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .mono {
    font-family: var(--mono-font);
  }
  .tiny {
    font-size: var(--fs-small);
  }
  .done {
    flex-shrink: 0;
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    color: var(--ok-text);
  }
  @media (max-width: 768px), (max-device-width: 599px) and (pointer: coarse), (max-device-height: 599px) and (pointer: coarse) {
    .invite {
      flex-direction: column;
      align-items: stretch;
    }
    .qr {
      align-self: center;
    }
  }
</style>
