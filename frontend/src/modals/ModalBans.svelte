<script>
  // Lists a guild's banned members and lets a moderator lift a ban.
  import EmptyState from "../EmptyState.svelte";
  import RailShell from "./RailShell.svelte";
  import Icon from "../Icon.svelte";
  import Avatar from "../Avatar.svelte";
  import { S, refreshRightPanel, flash, appLocale, openContextMenu } from "../lib/state.svelte.js";
  import { ListRow, SearchField, NoResults, ListSkeleton, LoadError } from "../lib/kit/index.js";
  import { api } from "../lib/api.js";
  import { humanError } from "../lib/errors.js";

  let { onClose } = $props();

  let bans = $state([]);
  let loading = $state(true);
  let busy = $state("");
  let q = $state("");

  // Display names are self-asserted and collide, so this is the one screen
  // that cannot identify people by name alone. The fingerprint is the durable
  // identity; the date, the moderator and the reason all come out of the
  // guild's own signed log, where they already were.
  const shortFpr = (f) => (f || "").replace(/\s+/g, "").slice(0, 16).replace(/(.{4})/g, "$1 ").trim();
  const banLine = (b) =>
    ["Banned", b.at ? when(b.at) : "", b.byName ? `by ${b.byName}` : ""].filter(Boolean).join(" ");
  const when = (ms) =>
    ms ? new Date(ms).toLocaleDateString(appLocale(), { year: "numeric", month: "short", day: "numeric" }) : "";

  const rows = $derived.by(() => {
    const needle = q.trim().toLowerCase();
    if (!needle) return bans;
    return bans.filter((b) =>
      `${b.name || ""} ${b.fingerprint || ""} ${b.reason || ""} ${b.byName || ""}`
        .toLowerCase()
        .includes(needle),
    );
  });

  let loadErr = $state("");
  async function load() {
    loading = true;
    loadErr = "";
    try {
      bans = (await api.bans(S.activeGuildId)) || [];
    } catch (err) {
      loadErr = humanError(err);
    } finally {
      loading = false;
    }
  }

  // Lifting a ban lets someone back into a room they were thrown out of, and
  // the Unban button used to be a single unguarded click beside a row whose
  // only identifier was a display name.
  // The question is raised over this page, not instead of it: swapping
  // S.modal for the confirm took the whole Guild settings window with it, so
  // lifting a ban dropped you back in the channel.
  // Lifting a ban does not ask: it is taken back from the toast's Undo,
  // which bans again with the same reason (principle: removing does not ask,
  // so it can be undone).
  function confirmUnban(b) {
    unban(b);
  }

  async function unban(b) {
    const fpr = b.fingerprint;
    const gid = S.activeGuildId;
    busy = fpr;
    try {
      await api.unbanMember(gid, fpr);
      await refreshRightPanel();
      bans = bans.filter((x) => x.fingerprint !== fpr);
      flash(`Lifted the ban on ${b.name || shortFpr(fpr)}`, "info", {
        label: "Undo",
        run: () =>
          api
            .banMember(gid, fpr, b.reason || "")
            .then(() => gid === S.activeGuildId && load())
            .catch((err) => flash(err)),
      });
    } catch (err) {
      flash(err);
    } finally {
      busy = "";
    }
  }

  load();
  // A row's other action (copying the fingerprint) is on a long-press or a
  // right-click, so the row itself carries one control: Unban.
  function rowMenu(b, el) {
    openContextMenu(
      { preventDefault() {} },
      [
        {
          label: "Copy fingerprint",
          icon: "copy",
          onClick: () => {
            navigator.clipboard?.writeText(b.fingerprint);
            flash("Fingerprint copied", "success");
          },
        },
        { label: "Unban", icon: "door", onClick: () => confirmUnban(b) },
      ],
      { title: b.name || shortFpr(b.fingerprint), anchorEl: el },
    );
  }
</script>

<RailShell title="Banned members" {onClose}>
  {#if loading && !bans.length}
    <ListSkeleton rows={4} label="Loading bans" />
  {:else if loadErr}
    <LoadError what="the ban list" reason={loadErr} onRetry={load} busy={loading} />
  {:else if bans.length === 0}
    <EmptyState
      compact
      icon="door"
      headline="Nobody banned"
    />
  {:else}
    <div class="col">
      {#if bans.length > 4}
        <SearchField bind:value={q} label="Search bans" />
      {/if}
      {#if !rows.length}
        <NoResults query={q} onClear={() => (q = "")} />
      {/if}
      <div role="list" aria-label="Banned members">
        {#each rows as b (b.fingerprint)}
          <ListRow
            primary={b.name || "Unknown"}
            secondary={b.reason ? `“${b.reason}” · ${banLine(b)}` : banLine(b)}
            data-fpr={b.fingerprint}
            onLongPress={(el) => rowMenu(b, el)}
          >
            {#snippet leading()}<Avatar name={b.name || b.fingerprint} size={40} />{/snippet}
            {#snippet trailing()}
              <button class="ghost unban" disabled={busy === b.fingerprint} onclick={() => confirmUnban(b)}>Unban</button>
            {/snippet}
          </ListRow>
        {/each}
      </div>
    </div>
  {/if}
</RailShell>
<style>
  .col {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    inline-size: 100%;
    max-inline-size: 640px;
  }
  .unban {
    min-block-size: 36px;
  }
</style>
