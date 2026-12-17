<script>
  import InfoDot from "./InfoDot.svelte";
  // Migration (docs/MIGRATION-DISCORD.md 2.11, 2.14): the owner's chores on
  // the history. Requests, links and the register moved to People (2.18).
  //
  //   Mirrored authors  the mirror's match of Discord authors, waiting for
  //                     Apply, and rooms the mirror made twice.
  //   Locate export     the export the archive was made from, read again for
  //                     the Discord ids it recorded. Kept on this device only.
  import RailShell from "./RailShell.svelte";
  import Icon from "../Icon.svelte";
  import EmptyState from "../EmptyState.svelte";
  import { S, flash, refreshChronLinks, refreshChronicle } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { plural } from "../lib/plural.js";

  let { onClose } = $props();

  let located = $state(null);
  let dir = $state("");
  let locating = $state(false);
  let locateErr = $state("");
  let canBrowse = $state(false);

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

</script>

<RailShell title="Migration" wide {onClose}>
  {#if !S.chronicle}
    <div class="empty-wrap">
      <EmptyState icon="members" headline="No archive to link" sub="Import an archive first." />
    </div>
  {:else}
    <p class="body faint">
      Requests, links and who may ask for which name are under <button type="button" class="link" onclick={() => (S.modal = { kind: "people", guildId: S.activeGuildId })}>People</button>.
    </p>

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
        {#if mirrorAuthors.pending}
          <div class="pic-row">
            <span class="sm-faint">The mirror{mirrorAuthors.hosted ? "" : " runs on another computer and"} proposes {plural(mirrorAuthors.pending, "change")}. Once applied, a match is kept for good.</span>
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
  .sm-faint {
    font-size: var(--fs-small);
    color: var(--text-faint);
  }
  .sm {
    padding: 4px 10px;
    font-size: var(--fs-small);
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
  .bad {
    margin: 0;
    display: inline-flex;
    align-items: center;
    gap: 5px;
    font-size: var(--fs-small);
    color: var(--danger-text);
  }
  @media (max-width: 620px) {
    .pathrow {
      flex-wrap: wrap;
    }
  }
</style>
