<script>
  import InfoDot from "./InfoDot.svelte";
  // The mirror's part of People (docs/MIGRATION-DISCORD.md 2.11, 2.14), once
  // a page of its own called Migration: two chores on the history, drawn on
  // the People page they belong to.
  //
  //   matches   the mirror's match of Discord's authors to the archive's,
  //             each change named, waiting for Apply; and rooms the mirror
  //             made twice.
  //   export    the export the archive was made from, read again for the
  //             Discord accounts it recorded. Kept on this device only.
  //
  // No ids on screen: an account is its name, the export is its folder.
  // Where the mirror runs is the Discord page's to say, not this one's.
  import Icon from "../Icon.svelte";
  import { S, flash, refreshChronLinks } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { plural } from "../lib/plural.js";
  import { humanError } from "../lib/errors.js";
  import { changeLine } from "../lib/people.js";

  // part: "matches" (the top of the page) or "export" (its foot).
  // onApplied: the page reloads its names after an Apply, or after the
  // export is located (it gives the names their accounts and invites).
  let { part = "matches", onApplied = null } = $props();

  // What the last Apply did, said where it was done (walkthrough 029)
  // rather than in a toast that is gone by the time the reader looks.
  let applied = $state(0);
  let located = $state(null);
  let dir = $state("");
  let editing = $state(false);
  let locating = $state(false);
  let locateErr = $state("");
  let canBrowse = $state(false);
  // With no map: the core's own search for the export, in the folder the
  // import was made from ("searching", "gone", "unknown"), and that folder.
  let search = $state("");
  let remembered = $state("");
  let adopting = $state(false);

  function readLocated() {
    return api.chronicleLocatedExport(S.activeGuildId).then((r) => {
      located = r?.dir ? r : null;
      search = located ? "" : r?.search || "";
      remembered = r?.remembered || "";
      if (located && !dir) dir = located.dir;
      if (!located && !dir && remembered) dir = remembered;
    }).catch(() => {});
  }
  $effect(() => {
    if (part !== "export") return;
    readLocated();
    api.canChooseFolder().then((v) => (canBrowse = !!v)).catch(() => (canBrowse = false));
  });
  // While the core reads the export, ask again now and then: the answer
  // opens invites without the owner doing anything.
  $effect(() => {
    if (part !== "export" || search !== "searching") return;
    const t = setInterval(async () => {
      await readLocated();
      if (search !== "searching") onApplied?.();
    }, 3000);
    return () => clearInterval(t);
  });
  async function adopt() {
    if (adopting) return;
    adopting = true;
    try {
      await api.chronicleExportAdopt(S.activeGuildId);
      await readLocated();
      await refreshChronLinks().catch(() => {});
      onApplied?.();
      flash("The register now uses the export", "success");
    } catch (e) {
      flash(e);
    } finally {
      adopting = false;
    }
  }
  $effect(() => {
    if (part === "matches") loadMirrorAuthors();
  });

  // The mirror's correspondence of Discord authors to archive authors
  // (DISCORD-BRIDGE 15.2).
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
      applied = n || 0;
      if (!n) flash("Nothing to apply", "info");
      loadMirrorAuthors();
      await refreshChronLinks().catch(() => {});
      onApplied?.();
    } catch (e) {
      flash(e);
    } finally {
      applying = false;
    }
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
      search = "";
      editing = false;
      await refreshChronLinks();
      onApplied?.();
      flash(`Found the export: ${plural(located.authors, "author")}`, "success");
    } catch (e) {
      locateErr = humanError(e);
    } finally {
      locating = false;
    }
  }
  const folder = (p) => String(p || "").replace(/[\\/]+$/, "").split(/[\\/]/).pop() || p;
  const changes = $derived(mirrorAuthors?.changes || []);
  const more = $derived(Math.max(0, (mirrorAuthors?.pending || 0) - changes.length));
</script>

{#if part === "matches" && mirrorAuthors && (applied || mirrorAuthors.pending || rehome.length || (S.bridge?.policy && !mirrorAuthors.proposal))}
  <section data-testid="mirror-authors">
    <h4>From the mirror</h4>
    {#if applied && !mirrorAuthors.pending}
      <p class="body" data-testid="mirror-applied">
        {plural(applied, "change")} applied. A matched name nobody is linked to shows its Discord name under Linked to.
      </p>
    {/if}
    {#if !mirrorAuthors.proposal && !applied}
      <p class="body">The mirror has not matched Discord's accounts to the history's names yet.</p>
    {/if}
    {#if mirrorAuthors.pending}
      <p class="body">
        The mirror matched Discord's accounts to the history's names. Once applied, a match is kept for good.
        <InfoDot label="How the mirror matches authors" text="Every archived message is a Discord message. The mirror asks Discord who wrote one of each author's archived messages, and matches that account to the author. Webhooks and bots are never matched. Members see only the match, which you sign." />
      </p>
      <ul class="changes" data-testid="mirror-changes">
        {#each changes as c, i (i)}
          <li>{#each changeLine(c) as p, k (k)}{#if p.name !== undefined}<strong>{p.name}</strong>{:else}{p.text}{/if}{/each}</li>
        {/each}
        {#if more}<li class="faint">and {plural(more, "other change")}</li>{/if}
      </ul>
      <div class="acts">
        <button type="button" class="text strong" disabled={applying} onclick={applyMirrorAuthors} data-testid="apply-mirror-authors">
          {applying ? "Applying…" : mirrorAuthors.pending === 1 ? "Apply this change" : `Apply these ${mirrorAuthors.pending} changes`}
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
        <ul class="changes">
          {#each rehome as r (r.remote)}
            <li><strong>#{r.name}</strong> · {r.kind}{r.posts ? ` · ${plural(r.posts, "post")} in the copy` : ""}{#if r.byName}<span class="faint"> · found by its name</span>{/if}</li>
          {/each}
        </ul>
        <div class="acts">
          <button type="button" class="text strong" disabled={rehoming} onclick={applyRehome} data-testid="apply-rehome">
            {rehoming ? "Moving…" : "Move the mirror back"}
          </button>
        </div>
      </div>
    {/if}
  </section>
{:else if part === "export"}
  <section data-testid="locate-export">
    <h4>The export</h4>
    {#if located?.auto && !editing}
      <p class="body" title={located.dir} data-testid="export-found">
        Found by itself in <strong>{folder(located.dir)}</strong>, where you imported it from: {plural(located.authors, "author")}, {located.withIds} with
        their Discord account. Invites are open. Kept on this device only.
        <button type="button" class="text" onclick={() => (editing = true)} title="Point at the export folder, if this is not it">Locate again</button>
      </p>
      <p class="body">
        The register doesn't use it yet: names have no ids to hold them back by, and bots aren't held back for everyone. Your first invite updates it, or
        <button type="button" class="text strong" disabled={adopting} onclick={adopt} data-testid="export-adopt">{adopting ? "Updating…" : "update the register now"}</button>
        <InfoDot label="What updating the register does" text="It publishes the next edition of the register to the guild, signed by you: every name gets its id, and each bot from the export is held back, with a line in the guild's log. Nothing is published until you press it or send your first invite." />
      </p>
    {:else if search === "searching" && !editing}
      <p class="body" data-testid="export-searching" title={remembered}>
        Reading the export in <strong>{folder(remembered)}</strong>, where you imported this history from. Invites open when it's done; there is nothing
        to do.
      </p>
    {:else if located && !editing}
      <p class="body" title={located.dir}>
        Read from <strong>{folder(located.dir)}</strong>: {plural(located.authors, "author")}, {located.withIds} with their Discord account.
        Kept on this device only.
        <button type="button" class="text" onclick={() => (editing = true)} title="Point at the export folder again, if it moved">Locate again</button>
      </p>
      <p class="body faint-line">Locate again if the folder moved: requests then show the account the export recorded for each name.</p>
    {:else}
      {#if search === "gone" && remembered}
        <p class="body" data-testid="export-gone" title={remembered}>
          You imported this history from <strong>{folder(remembered)}</strong>, and that folder is gone or no longer holds the same export.
        </p>
      {/if}
      <p class="body">
        Point at the export this archive was made from: requests then show the account it recorded for each name, and you can invite people.
        <InfoDot label="What reading the export does" text="Concord reads it again without importing anything and keeps, on this device only, which Discord account wrote as which author. A message link from another guild is then refused." />
      </p>
      <div class="pathrow">
        <input id="locate-dir" type="text" placeholder="The export folder" bind:value={dir} onkeydown={(e) => e.key === "Enter" && locate()} aria-label="The export folder" />
        {#if canBrowse}<button type="button" class="ghost" onclick={browse}><Icon name="folder" size={14} /> Browse…</button>{/if}
        <button type="button" class="quiet" disabled={locating || !dir.trim()} onclick={locate}>{locating ? "Reading…" : "Locate"}</button>
        {#if located}<button type="button" class="text" onclick={() => (editing = false)}>Keep</button>{/if}
      </div>
    {/if}
    {#if locateErr}<p class="bad" role="alert">{locateErr}</p>{/if}
  </section>
{/if}

<style>
  section {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }
  h4 {
    margin: var(--sp-3) 0 0;
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-faint);
    letter-spacing: 0.01em;
  }
  .body {
    margin: 0;
    font-size: var(--fs-small);
    line-height: 1.55;
    color: var(--text-muted);
  }
  .body strong,
  .changes strong {
    color: var(--text);
    font-weight: 600;
  }
  .changes {
    margin: 0;
    padding: 0;
    list-style: none;
    display: flex;
    flex-direction: column;
    gap: 2px;
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .faint {
    color: var(--text-faint);
  }
  .acts {
    display: flex;
    gap: var(--sp-3);
  }
  /* The People page's words-as-buttons, the same weight and ink. */
  .text {
    all: unset;
    cursor: pointer;
    font-size: var(--fs-ui);
    color: var(--text-muted);
    padding: 2px 0;
  }
  .body .text {
    font-size: inherit;
    margin-left: var(--sp-1);
  }
  .text.strong {
    color: var(--accent-hover);
    font-weight: 600;
  }
  .text:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
    border-radius: 2px;
  }
  .text:hover:not(:disabled) {
    text-decoration: underline;
  }
  .text:disabled {
    opacity: 0.6;
    cursor: default;
  }
  .pathrow {
    display: flex;
    gap: var(--sp-2);
    align-items: center;
  }
  .pathrow input {
    flex: 1;
    min-width: 0;
  }
  .bad {
    margin: 0;
    font-size: var(--fs-small);
    color: var(--danger-text);
  }
  @media (max-width: 620px) {
    .pathrow {
      flex-wrap: wrap;
    }
  }
</style>
