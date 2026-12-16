<script>
  import InfoDot from "./InfoDot.svelte";
  // Migration (docs/MIGRATION-DISCORD.md 2.3, 2.4, 2.11): the owner's side of
  // linking archived authors to members.
  //
  //   Link requests   one row per pending claim, Confirm… and Decline, and
  //                   nothing automatic. Confirm asks on what he bases the
  //                   link and records it, for every member to see.
  //   Linked          the links in force, each with Unlink.
  //   Locate export   the export the archive was made from, read again for
  //                   the Discord ids it recorded. Kept on this device only.
  //
  // Every refusal that matters (a wrong code, another server, a conflict, a
  // withdrawn claim) is the core's; the sheet only says early what the core
  // would say late.
  import RailShell from "./RailShell.svelte";
  import Avatar from "../Avatar.svelte";
  import Icon from "../Icon.svelte";
  import EmptyState from "../EmptyState.svelte";
  import Segmented from "../Segmented.svelte";
  import Switch from "../Switch.svelte";
  import { S, activeGuild, faceFor, flash, refreshChronLinks, refreshChronicle, tintFor, appLocale } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { codeMatch, confirmReady, lineText, linkLine, linkDate, linkSelf, parseMessageLink, postURL } from "../lib/chronlink.js";
  import { plural } from "../lib/plural.js";

  let { onClose } = $props();

  const g = $derived(activeGuild());
  const me = $derived(S.identity?.fingerprint || "");
  let located = $state(null);
  let dir = $state("");
  let locating = $state(false);
  let locateErr = $state("");
  let canBrowse = $state(false);
  let authors = $state({}); // index -> ChronicleAuthorView, for the Linked list

  // The request being confirmed, and the sheet's answers.
  // The request being confirmed, by member and claim id together: two
  // accounts may hold claims with one id.
  let confirming = $state(S.modal?.confirm?.claimId ? S.modal.confirm : null);
  let basis = $state("post");
  let pasted = $state("");
  let msgLink = $state("");
  let sameAccount = $state(false);
  let sending = $state(false);
  let sheetErr = $state("");

  $effect(() => {
    if (!S.chronicle) refreshChronicle(S.activeGuildId);
    else refreshChronLinks(S.activeGuildId);
    api.chronicleLocatedExport(S.activeGuildId).then((r) => {
      located = r?.dir ? r : null;
      if (located && !dir) dir = located.dir;
    }).catch(() => {});
    api.canChooseFolder().then((v) => (canBrowse = !!v)).catch(() => (canBrowse = false));
    loadMirrorAuthors();
  });

  // The mirror's correspondence of Discord authors to archive authors
  // (DISCORD-BRIDGE 15.2) and the owner's auto-confirm switch (15.5).
  let mirrorAuthors = $state(null);
  let applying = $state(false);
  function loadMirrorAuthors() {
    api.mirrorAuthors(S.activeGuildId).then((v) => (mirrorAuthors = v || null)).catch(() => (mirrorAuthors = null));
    api.mirrorRehome(S.activeGuildId, false).then((v) => (rehome = v || [])).catch(() => (rehome = []));
  }
  // Rooms the mirror made a second channel for (DISCORD-BRIDGE 15.7).
  let rehome = $state([]);
  let rehoming = $state(false);
  async function applyRehome() {
    if (rehoming) return;
    rehoming = true;
    try {
      const done = await api.mirrorRehome(S.activeGuildId, true);
      flash(`Moved ${plural(done?.length || 0, "channel")} back to the import's`, "success");
      loadMirrorAuthors();
    } catch (e) {
      flash(e);
    } finally {
      rehoming = false;
    }
  }
  async function applyMirrorAuthors() {
    if (applying) return;
    applying = true;
    try {
      const n = await api.mirrorAuthorsApply(S.activeGuildId);
      flash(n ? `Applied ${plural(n, "change")}` : "Nothing to apply", n ? "success" : "info");
      loadMirrorAuthors();
    } catch (e) {
      flash(e);
    } finally {
      applying = false;
    }
  }
  async function setAutoConfirm() {
    if (!mirrorAuthors) return;
    try {
      await api.setMirrorAutoConfirm(S.activeGuildId, !mirrorAuthors.autoConfirm);
      loadMirrorAuthors();
      await refreshChronLinks();
    } catch (e) {
      flash(e);
    }
  }
  // One tap on a request the mirror checked.
  async function confirmChecked(q) {
    try {
      await api.chronicleLinkConfirm(S.activeGuildId, q.member, q.claimId, "bot", "", "");
      await refreshChronLinks();
      flash(`${q.memberName || "The member"} is linked to ${q.name}`, "success");
    } catch (e) {
      flash(e);
    }
  }

  // His own request: one tap, confirmed as his own (2.5).
  async function confirmSelf(q) {
    try {
      await linkSelf(api, { guild: S.activeGuildId, chronicle: S.chronicle?.id || "", author: q.author, me, pending: q.claimId });
      await refreshChronLinks();
      flash(`You are linked to ${q.name}`, "success");
    } catch (e) {
      flash(e);
    }
  }

  // Persona faces for the Linked list (the link view carries names only).
  $effect(() => {
    const want = Object.keys(S.chronLinks || {}).length;
    if (!want) return;
    api.chronicleAuthors(S.activeGuildId, "", 500).then((list) => {
      const by = {};
      for (const a of list || []) by[a.index] = a;
      authors = by;
    }).catch(() => {});
  });

  const queue = $derived(S.chronQueue || []);
  const expired = $derived(S.chronExpired || []);
  const links = $derived(Object.values(S.chronLinks || {}));
  // The guild-wide switch (2.10): on leaves each member's choice to them;
  // off keeps the archive's names for everyone. Nothing turns it on for a
  // member who has not chosen it.
  const lookOff = $derived(links.some((l) => l.lookOff));
  const noPicture = $derived(links.filter((l) => !l.picture).length);
  let policyBusy = $state(false);
  async function setLookPolicy() {
    policyBusy = true;
    try {
      await api.chronicleLinkLookPolicy(S.activeGuildId, !lookOff);
      await refreshChronLinks();
    } catch (e) {
      flash(e);
    } finally {
      policyBusy = false;
    }
  }
  let attaching = $state(false);
  async function attachPictures() {
    attaching = true;
    try {
      const n = await api.chronicleLinkAttachPictures(S.activeGuildId);
      await refreshChronLinks();
      flash(n ? `Attached ${plural(n, "full-size picture")}` : "The export holds no picture for the links left", n ? "success" : "info");
    } catch (e) {
      flash(e);
    } finally {
      attaching = false;
    }
  }
  const req = $derived(confirming ? queue.find((q) => q.claimId === confirming.claimId && q.member === confirming.member) || null : null);
  const ready = $derived(
    req
      ? confirmReady({ basis: req.mine ? "self" : basis, mine: req.mine, code: req.code, pasted, link: msgLink, mapServer: located?.discordServer || req.mapDiscordServer || "", checked: !!req.checked })
      : { ok: false },
  );
  const pasteState = $derived(req && !req.mine && basis === "post" && pasted.trim() ? codeMatch(pasted, req.code) : "");
  const linkState = $derived(msgLink.trim() ? parseMessageLink(msgLink) : null);

  function openConfirm(q) {
    confirming = { member: q.member, claimId: q.claimId };
    basis = q.mine ? "self" : q.checked ? "bot" : "post";
    pasted = "";
    msgLink = "";
    sameAccount = false;
    sheetErr = "";
  }

  async function doConfirm() {
    if (!req || sending || !ready.ok || (!req.mine && basis === "post" && !sameAccount)) return;
    sending = true;
    sheetErr = "";
    try {
      await api.chronicleLinkConfirm(S.activeGuildId, req.member, req.claimId, req.mine ? "self" : basis, pasted, msgLink);
      await refreshChronLinks();
      flash(req.mine ? `You are linked to ${req.name}` : `${req.memberName || "The member"} is linked to ${req.name}`, "success");
      confirming = null;
    } catch (e) {
      sheetErr = e?.message || String(e);
    } finally {
      sending = false;
    }
  }

  function decline(q) {
    S.modal = {
      kind: "confirm",
      title: `Decline ${q.mine ? "your" : `${q.memberName || "this member"}'s`} request?`,
      body: `${q.name} stays unlinked. ${q.mine ? "You" : q.memberName || "They"} will see it was not confirmed, and may ask again.`,
      confirmLabel: "Decline",
      onConfirm: async () => {
        S.modal = { kind: "migration", guildId: S.activeGuildId };
        try {
          await api.chronicleLinkDecline(S.activeGuildId, q.member, q.claimId);
          await refreshChronLinks();
          flash("Request declined", "success");
        } catch (e) {
          flash(e);
        }
      },
    };
  }

  function unlink(l) {
    const persona = authors[l.author]?.name || l.name;
    S.modal = {
      kind: "confirm",
      title: `Unlink ${persona}?`,
      body: `${faceFor(l.member).name} stops being shown as ${persona}. Their profile is not touched. A new link needs a new request from them.`,
      confirmLabel: "Unlink",
      onConfirm: async () => {
        S.modal = { kind: "migration", guildId: S.activeGuildId };
        try {
          await api.chronicleLinkRemove(S.activeGuildId, l.author);
          await refreshChronLinks();
          flash(`${persona} is unlinked`, "success");
        } catch (e) {
          flash(e);
        }
      },
    };
  }

  async function browse() {
    try {
      const chosen = await api.chooseFolder("Choose the export this archive was made from");
      if (chosen) dir = chosen;
    } catch (e) {
      flash(e);
    }
  }

  async function locate() {
    const path = dir.trim();
    if (!path || locating) return;
    locating = true;
    locateErr = "";
    try {
      located = await api.chronicleLocateExport(S.activeGuildId, path);
      await refreshChronLinks();
      flash(`Found the export: ${plural(located.authors, "author")}`, "success");
    } catch (e) {
      locateErr = e?.message || String(e);
    } finally {
      locating = false;
    }
  }

  const since = (unix) => (unix ? new Date(unix * 1000).toLocaleDateString(appLocale(), { month: "short", year: "numeric" }) : "");
  const short = (f) => (f ? f.replace(/\s+/g, "").slice(0, 12).replace(/(.{4})/g, "$1 ").trim() : "");
  const ownerName = $derived(g?.ownerFingerprint ? faceFor(g.ownerFingerprint).name : "you");
</script>

<RailShell title="Migration" wide {onClose}>
  {#if !S.chronicle}
    <div class="empty-wrap">
      <EmptyState icon="members" headline="No archive to link" sub="Import an archive first." />
    </div>
  {:else if req}
    <!-- The confirm sheet. -->
    <div class="sheet" data-testid="confirm-sheet">
      <button type="button" class="back link" onclick={() => (confirming = null)}><Icon name="back" size={12} /> Link requests</button>
      <div class="pair">
        <div class="side">
          <Avatar name={req.memberName || "?"} image={req.memberAvatar || ""} color={tintFor(req.memberName || "?")} size={44} />
          <span class="nm">{req.mine ? "You" : req.memberName}</span>
          <span class="sm-faint mono">{short(req.member)}</span>
        </div>
        <span class="arrow" aria-hidden="true"><Icon name="link" size={16} /></span>
        <div class="side">
          <Avatar name={req.name} image={req.avatar || ""} color={tintFor(req.name)} size={44} />
          <span class="nm">{req.name}</span>
          <span class="sm-faint">in the archive</span>
        </div>
      </div>

      {#if req.mine}
        <p class="body">
          This is your own persona. You made the export, so a post from your Discord account would show
          members nothing they are not already taking on your word. The link is shown as
          <em>{lineText(linkLine({ basis: "self", confirmed: Date.now() / 1000, seated: true }, ownerName, ownerName))}</em>
        </p>
        <p class="body faint">Your name, picture and profile stay exactly as they are.</p>
      {:else}
        <Segmented label="On what do you base the link?" value={basis} onChange={(v) => (basis = v)}
          options={[
            ...(req.checked ? [{ value: "bot", label: "Checked by the mirror" }] : []),
            { value: "post", label: "I saw their Discord post" },
            { value: "word", label: "I know it another way" },
          ]} />
        {#if basis === "bot"}
          <p class="body">
            The mirror saw this request's code posted on {linkDate(req.checked.at)} from the Discord account that wrote {req.name}'s
            messages, by Discord's own record of who posted it. Webhooks and bots never count.
            {#if postURL(req.checked.post)}<a href={postURL(req.checked.post)} target="_blank" rel="noopener noreferrer">See the post</a>{/if}
          </p>
          <p class="body faint">Members will see that the mirror checked it and that you confirmed it.</p>
        {:else if basis === "post"}
          <ol class="checks">
            <li>
              <span class="ck-head">The post carries this request's code.</span>
              <span class="ck-sub">Paste the text of the Discord message. The code must be exactly <code>{req.code}</code>.</span>
              <textarea rows="2" placeholder="CONCORD-LINK …" bind:value={pasted} aria-label="The text of the Discord message"></textarea>
              {#if pasteState === "ok"}<span class="ok"><Icon name="check" size={12} /> The code matches.</span>
              {:else if pasteState === "other"}<span class="bad"><Icon name="alert" size={12} /> A different code. This is not this request's post.</span>
              {:else if pasteState === "none"}<span class="bad"><Icon name="alert" size={12} /> No CONCORD-LINK code in that text.</span>{/if}
            </li>
            <li>
              <span class="ck-head">The account that posted it is the account that wrote {req.name}'s messages.</span>
              <span class="ck-sub">
                Not the same display name: the same account. In Discord, open the poster's profile from the post and from one
                of {req.name}'s old messages, or use Copy User ID and compare.
                {#if req.mapDiscordId}The export recorded <strong class="mono">{req.mapDiscordId}</strong>{req.mapDiscordName ? ` (${req.mapDiscordName})` : ""}.{/if}
              </span>
              <label class="tick"><input type="checkbox" bind:checked={sameAccount} /> I checked: it is the same account</label>
            </li>
            <li>
              <span class="ck-head">The message link.</span>
              <span class="ck-sub">Copy Message Link in Discord. A direct message has no server, and no link is recorded for it.</span>
              <input type="text" placeholder="https://discord.com/channels/…" bind:value={msgLink} aria-label="The Discord message link" />
              {#if linkState && !linkState.ok}<span class="bad"><Icon name="alert" size={12} /> That is not a Discord message link.</span>{/if}
            </li>
          </ol>
        {:else}
          <p class="body">
            A call, a meeting, years of knowing who is who, or {req.memberName || "the member"} lost the Discord account.
            No code is needed. Every member will see that you confirmed it on your own word.
          </p>
        {/if}
      {/if}

      {#if req.warnings?.length}
        <div class="warns">{#each req.warnings as w (w)}<p><Icon name="alert" size={12} /> {w}</p>{/each}</div>
      {/if}
      {#if !ready.ok && ready.why && (req.mine || basis === "word" || basis === "bot" || (pasteState === "ok" && linkState?.ok))}<p class="why">{ready.why}</p>{/if}
      {#if sheetErr}<p class="bad" role="alert">{sheetErr}</p>{/if}
      <div class="actions">
        <button type="button" class="ghost" onclick={() => (confirming = null)}>Cancel</button>
        <button type="button" class="primary" data-testid="confirm-link"
          disabled={sending || !ready.ok || !!req.warnings?.length || (!req.mine && basis === "post" && !sameAccount)} onclick={doConfirm}>
          {sending ? "Confirming…" : req.mine ? "Link me" : "Confirm link"}
        </button>
      </div>
    </div>
  {:else}
    <section>
      <div class="sec-head"><h4>Link requests</h4>{#if queue.length}<span class="count">{queue.length}</span>{/if}</div>
      {#if !queue.length}
        <p class="faint-box">No one is waiting. Members ask from an archived author's card, or from <em>Link my Discord history</em> in the guild menu.</p>
      {:else}
        <div class="reqs">
          {#each queue as q (q.member + q.claimId)}
            <div class="req" data-testid="link-request">
              <div class="req-who">
                <Avatar name={q.memberName || "?"} image={q.memberAvatar || ""} color={tintFor(q.memberName || "?")} size={36} />
                <div class="col">
                  <span class="nm">{q.mine ? "You" : q.memberName}{#if q.mine}<span class="tag">your own</span>{/if}</span>
                  <span class="sm-faint mono">{short(q.member)}</span>
                </div>
              </div>
              <span class="arrow" aria-hidden="true"><Icon name="link" size={14} /></span>
              <div class="req-who">
                <Avatar name={q.name} image={q.avatar || ""} color={tintFor(q.name)} size={36} />
                <div class="col">
                  <span class="nm">{q.name}</span>
                  <span class="sm-faint">
                    {#if q.mapMessages}{plural(q.mapMessages, "message")}{q.mapFirst ? ` since ${since(q.mapFirst)}` : ""}{:else}in the archive{/if}
                  </span>
                </div>
              </div>
              <div class="req-facts">
                {#if q.mapDiscordId}<span class="fact"><span class="k">export</span> <span class="mono">{q.mapDiscordId}</span>{q.mapDiscordName ? ` · ${q.mapDiscordName}` : ""}</span>{/if}
                {#if !q.mine}<span class="fact"><span class="k">code</span> <span class="mono">{q.code}</span></span>{/if}
              </div>
              {#if q.warnings?.length}<div class="warns">{#each q.warnings as w (w)}<p><Icon name="alert" size={12} /> {w}</p>{/each}</div>{/if}
              {#if q.checked}
                <p class="checked" data-testid="link-checked"><Icon name="check" size={12} />
                  <span>Checked by the mirror: the code was posted from this author's Discord account, {linkDate(q.checked.at)}.
                    {#if postURL(q.checked.post)}<a href={postURL(q.checked.post)} target="_blank" rel="noopener noreferrer">See the post</a>{/if}</span>
                </p>
              {/if}
              <div class="req-acts">
                <button type="button" class="ghost" onclick={() => decline(q)}>Decline</button>
                {#if q.mine && !q.warnings?.length}
                  <button type="button" class="primary" data-testid="confirm-self" onclick={() => confirmSelf(q)}>This is me</button>
                {:else if q.checked && !q.warnings?.length}
                  <button type="button" class="quiet" onclick={() => openConfirm(q)}>Other basis…</button>
                  <button type="button" class="primary" data-testid="confirm-checked" onclick={() => confirmChecked(q)}>Confirm</button>
                {:else}
                  <button type="button" class="primary" onclick={() => openConfirm(q)}>Confirm…</button>
                {/if}
              </div>
            </div>
          {/each}
        </div>
      {/if}
      {#if expired.length}
        <!-- Shown a few days after the 90 days ran out; the member can ask again. -->
        <div class="expired" data-testid="link-expired">
          {#each expired as q (q.member + q.claimId)}
            <p class="sm-faint"><Icon name="info" size={12} /> {q.mine ? "Your" : `${q.memberName}'s`} request for {q.name} expired unanswered after 90 days.</p>
          {/each}
        </div>
      {/if}
    </section>

    {#if links.length}
      <section>
        <div class="sec-head"><h4>Linked</h4><span class="count">{links.length}</span></div>
        <div class="tbl">
          {#each links as l (l.author)}
            {@const f = faceFor(l.member)}
            {@const a = authors[l.author]}
            <div class="trow" data-testid="link-row">
              <Avatar name={a?.name || l.name} image={a?.avatar || ""} color={tintFor(a?.name || l.name)} size={26} />
              <span class="nm">{a?.name || l.name}</span>
              <Icon name="link" size={12} />
              <Avatar name={f.name} image={f.image} color={f.color} size={26} />
              <span class="nm">{l.member === me ? "You" : f.name}</span>
              <span class="basis">{l.basis === "self" ? "your own" : l.basis === "post" ? "from a post" : l.basis === "bot" ? "checked by the mirror" : "on your word"}</span>
              <button type="button" class="ghost danger sm" onclick={() => unlink(l)}>Unlink</button>
            </div>
          {/each}
        </div>
        <button type="button" class="policy" role="switch" aria-checked={!lookOff} disabled={policyBusy}
          onclick={setLookPolicy} data-testid="look-policy">
          <span class="pw">
            <span class="pt">Members may show their current look on their old messages</span>
            <span class="ps">
              {lookOff
                ? "Off: every archived message shows the archive's name and picture, whatever members chose."
                : "Each linked member decides for their own messages; the archive's name always stays on the row. You can only turn this off for everyone, never on for anyone."}
            </span>
          </span>
          <Switch on={!lookOff} />
        </button>
        {#if located && noPicture}
          <div class="pic-row">
            <span class="sm-faint">{plural(noPicture, "link")} without the full-size picture. Members may use it as their profile picture if they choose.</span>
            <button type="button" class="quiet sm" disabled={attaching} onclick={attachPictures} data-testid="attach-pictures">
              {attaching ? "Attaching…" : "Attach full-size pictures"}
            </button>
          </div>
        {/if}
      </section>
    {/if}

    {#if mirrorAuthors}
      <section data-testid="mirror-authors">
        <div class="sec-head"><h4>Mirrored authors</h4></div>
        <p class="body faint">
          {#if !mirrorAuthors.proposal}
            The mirror has not yet matched Discord's authors to the archive's.
          {:else}
            {plural(mirrorAuthors.matched, "archive author")} matched to their Discord account{mirrorAuthors.mirrorAuthors ? `, and ${plural(mirrorAuthors.mirrorAuthors, "author")} who joined Discord after the import` : ""}.
            Their mirrored messages look like their archived ones, and they can be claimed the same way.
          {/if}
          <InfoDot label="How the mirror matches authors" text="Every archived message is a Discord message. The mirror asks Discord who wrote one of each author's archived messages, and matches that account to the author. Webhooks and bots are never matched. The Discord ids stay with the mirror; members see only the match, which you sign." />
        </p>
        {#if mirrorAuthors.pending && !mirrorAuthors.hosted}
          <div class="pic-row">
            <span class="sm-faint">The mirror runs on another computer and proposes {plural(mirrorAuthors.pending, "change")}.</span>
            <button type="button" class="quiet sm" disabled={applying} onclick={applyMirrorAuthors} data-testid="apply-mirror-authors">
              {applying ? "Applying…" : "Apply"}
            </button>
          </div>
        {/if}
        {#if rehome.length}
          <div class="rehome" data-testid="rehome">
            <p class="body">
              The mirror made a second channel for {plural(rehome.length, "channel")} the import had already made. Moving the mirror
              back continues each in the import's channel, from where the archive ends. Nothing is deleted: the copies stay until you
              remove them.
            </p>
            <ul>
              {#each rehome as r (r.remote)}
                <li><strong>#{r.name}</strong> · {r.kind}{r.posts ? ` · ${plural(r.posts, "post")} in the copy` : ""}{#if r.byName}<span class="sm-faint"> · found by its name</span>{/if}</li>
              {/each}
            </ul>
            <button type="button" class="quiet sm" disabled={rehoming} onclick={applyRehome} data-testid="apply-rehome">
              {rehoming ? "Moving…" : "Move the mirror back"}
            </button>
          </div>
        {/if}
        <button type="button" class="policy" role="switch" aria-checked={mirrorAuthors.autoConfirm} onclick={setAutoConfirm} data-testid="auto-confirm">
          <span class="pw">
            <span class="pt">Confirm links the mirror checked</span>
            <span class="ps">
              When a member posts their code in a mirrored channel from the Discord account that wrote the author's messages, link
              them without asking. Off: you confirm each with one tap.
            </span>
          </span>
          <Switch on={mirrorAuthors.autoConfirm} />
        </button>
      </section>
    {/if}

    <section>
      <div class="sec-head"><h4>Locate the export</h4></div>
      {#if located}
        <p class="located"><Icon name="check" size={13} />
          <span><strong>{located.dir}</strong><br /><span class="sm-faint">{plural(located.authors, "author")}, {located.withIds} with a Discord id{located.discordServer ? ` · server ${located.discordServer}` : ""}. Kept on this device only.</span></span>
        </p>
      {:else}
        <p class="body faint">
          Point at the export this archive was made from.
          <InfoDot label="What reading the export does" text="Concord reads it again without importing anything and keeps, on this device only, which Discord account wrote as which author. The queue then shows the account the export recorded, and a message link from another server is refused." />
        </p>
      {/if}
      <div class="pathrow">
        <input id="locate-dir" type="text" placeholder="The export folder" bind:value={dir} onkeydown={(e) => e.key === "Enter" && locate()} aria-label="The export folder" />
        {#if canBrowse}<button type="button" class="ghost" onclick={browse}><Icon name="folder" size={14} /> Browse…</button>{/if}
        <button type="button" class="quiet" disabled={locating || !dir.trim()} onclick={locate}>{locating ? "Reading…" : located ? "Locate again" : "Locate"}</button>
      </div>
      {#if locateErr}<p class="bad" role="alert">{locateErr}</p>{/if}
    </section>
  {/if}
</RailShell>

<style>
  .rehome ul {
    margin: var(--sp-1) 0 var(--sp-2);
    padding-left: var(--sp-4);
    font-size: var(--fs-small);
  }
  .checked {
    display: flex;
    gap: var(--sp-2);
    align-items: flex-start;
    margin: var(--sp-2) 0 0;
    font-size: var(--fs-small);
    color: var(--ok, var(--text-2));
  }
  .checked a {
    margin-left: var(--sp-1);
  }
  .empty-wrap {
    flex: 1;
    display: grid;
    place-items: center;
    min-height: 220px;
  }
  section {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }
  .sec-head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .sec-head h4 {
    margin: var(--sp-2) 0 0;
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-faint);
  }
  .count {
    margin-top: var(--sp-2);
    padding: 0 7px;
    border-radius: var(--radius-pill);
    background: var(--accent-soft);
    color: var(--accent-hover);
    font-size: var(--fs-micro, 11px);
    font-weight: 700;
    line-height: 18px;
  }
  .faint-box {
    margin: 0;
    padding: var(--sp-3);
    border: 1px dashed var(--border);
    border-radius: var(--radius-md);
    font-size: var(--fs-small);
    color: var(--text-faint);
  }
  .reqs {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }
  .expired {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    margin-top: var(--sp-2);
  }
  .req {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto minmax(0, 1fr);
    gap: var(--sp-2) var(--sp-3);
    align-items: center;
    padding: var(--sp-3);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: var(--bg-2);
  }
  .req-who {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    min-width: 0;
  }
  .col {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }
  .nm {
    font-weight: 600;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    min-width: 0;
  }
  .tag {
    margin-left: 6px;
    padding: 0 6px;
    border-radius: var(--radius-pill);
    background: var(--accent-soft);
    color: var(--accent-hover);
    font-size: var(--fs-micro, 11px);
    font-weight: 600;
  }
  .arrow {
    display: grid;
    place-items: center;
    width: 28px;
    height: 28px;
    border-radius: 50%;
    background: var(--bg-3);
    color: var(--text-muted);
  }
  .req-facts,
  .req-acts,
  .req .warns {
    grid-column: 1 / -1;
  }
  .req-facts {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1) var(--sp-2);
  }
  .fact {
    padding: 2px 8px;
    border-radius: var(--radius-sm);
    background: var(--bg-3);
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .k {
    color: var(--text-faint);
    margin-right: var(--sp-1);
  }
  .mono {
    font-family: var(--font-mono, ui-monospace, monospace);
    letter-spacing: 0.02em;
  }
  .req-acts {
    display: flex;
    justify-content: flex-end;
    gap: var(--sp-2);
  }
  .warns p {
    margin: 0;
    display: flex;
    align-items: center;
    gap: 5px;
    font-size: var(--fs-small);
    color: var(--warn-text);
  }
  .sm-faint {
    font-size: var(--fs-small);
    color: var(--text-faint);
  }
  .tbl {
    display: flex;
    flex-direction: column;
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    overflow: hidden;
    flex: none;
    background: var(--bg-2);
  }
  .trow {
    display: grid;
    grid-template-columns: 26px minmax(0, 1fr) 14px 26px minmax(0, 1fr) auto auto;
    align-items: center;
    gap: var(--sp-2);
    padding: 7px var(--sp-3);
    border-bottom: 1px solid var(--hairline, var(--border));
    font-size: var(--fs-compact, 14px);
  }
  .trow:last-child {
    border-bottom: none;
  }
  .basis {
    font-size: var(--fs-small);
    color: var(--text-faint);
  }
  .sm {
    padding: 4px 10px;
    font-size: var(--fs-small);
  }
  .policy {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    width: 100%;
    margin-top: var(--sp-3);
    padding: var(--sp-2) var(--sp-3);
    border-radius: var(--radius-md);
    background: var(--bg-2);
    border: 1px solid var(--border);
    color: var(--text);
    font: inherit;
    text-align: left;
    cursor: pointer;
  }
  .policy:hover:not(:disabled) {
    border-color: var(--border-strong);
  }
  .policy:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }
  .pw {
    display: flex;
    flex-direction: column;
    gap: 2px;
    flex: 1;
    min-width: 0;
  }
  .pt {
    font-size: var(--fs-ui);
    font-weight: 600;
  }
  .ps {
    font-size: var(--fs-small);
    line-height: 1.45;
    color: var(--text-muted);
  }
  .pic-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-3);
    margin-top: var(--sp-2);
  }
  .located {
    margin: 0;
    display: flex;
    gap: var(--sp-2);
    align-items: flex-start;
    padding: var(--sp-3);
    border-radius: var(--radius-md);
    background: var(--bg-2);
    border: 1px solid var(--border);
    font-size: var(--fs-small);
    overflow-wrap: anywhere;
  }
  .located :global(svg) {
    flex-shrink: 0;
    margin-top: 2px;
    color: var(--accent-hover);
  }
  .pathrow {
    display: flex;
    gap: var(--sp-2);
  }
  .pathrow input {
    flex: 1;
    min-width: 0;
  }
  .body {
    margin: 0;
    font-size: var(--fs-ui);
    line-height: 1.55;
  }
  .faint {
    color: var(--text-faint);
    font-size: var(--fs-small);
  }
  .bad,
  .why {
    margin: 0;
    display: inline-flex;
    align-items: center;
    gap: 5px;
    font-size: var(--fs-small);
    color: var(--danger-text);
  }
  .why {
    color: var(--text-muted);
  }
  .ok {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    font-size: var(--fs-small);
    color: var(--accent-hover);
  }
  .sheet {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
  }
  .back {
    align-self: flex-start;
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    font-size: var(--fs-small);
  }
  .pair {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: var(--sp-4);
    padding: var(--sp-3);
    border-radius: var(--radius-md);
    background: var(--bg-2);
    border: 1px solid var(--border);
  }
  .side {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--sp-1);
    min-width: 0;
    max-width: 40%;
    text-align: center;
  }
  .checks {
    margin: 0;
    padding-left: 1.4em;
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
  }
  .checks li {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .checks li::marker {
    font-weight: 700;
    color: var(--accent-hover);
  }
  .ck-head {
    font-weight: 600;
  }
  .ck-sub {
    font-size: var(--fs-small);
    line-height: 1.5;
    color: var(--text-muted);
  }
  .checks textarea {
    resize: vertical;
    font-family: var(--font-mono, ui-monospace, monospace);
  }
  .tick {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-2);
    font-size: var(--fs-small);
    font-weight: 600;
    cursor: pointer;
  }
  .actions {
    display: flex;
    justify-content: flex-end;
    gap: var(--sp-2);
  }
  @media (max-width: 620px) {
    .req {
      grid-template-columns: minmax(0, 1fr);
    }
    .req .arrow {
      display: none;
    }
    .trow {
      grid-template-columns: 26px minmax(0, 1fr) 12px 26px minmax(0, 1fr) auto;
      padding: 7px var(--sp-2);
    }
    .trow > .basis {
      display: none;
    }
    .pathrow {
      flex-wrap: wrap;
    }
  }
</style>
