<script>
  // Lists a guild's banned members and lets a moderator lift a ban.
  import EmptyState from "../EmptyState.svelte";
  import RailShell from "./RailShell.svelte";
  import ConfirmDialog from "./ConfirmDialog.svelte";
  import Icon from "../Icon.svelte";
  import Avatar from "../Avatar.svelte";
  import { S, refreshRightPanel, flash, appLocale, openContextMenu } from "../lib/state.svelte.js";
  import { ListRow, SearchField, NoResults } from "../lib/kit/index.js";
  import { api } from "../lib/api.js";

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

  async function load() {
    loading = true;
    try {
      bans = (await api.bans(S.activeGuildId)) || [];
    } catch (err) {
      flash(err);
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
  let asking = $state(null);
  function confirmUnban(b) {
    asking = b;
  }

  async function unban(fpr) {
    busy = fpr;
    try {
      await api.unbanMember(S.activeGuildId, fpr);
      await refreshRightPanel();
      bans = bans.filter((b) => b.fingerprint !== fpr);
      flash("Ban lifted", "success");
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
  {#if loading}
    <p class="muted empty">Loading…</p>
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

{#if asking}
  <ConfirmDialog
    title={`Lift the ban on ${asking.name || shortFpr(asking.fingerprint)}?`}
    body="They'll be able to join again with an invite. Their old messages are unaffected either way."
    confirmLabel="Unban"
    danger={false}
    onConfirm={() => {
      const fpr = asking.fingerprint;
      asking = null;
      unban(fpr);
    }}
    onClose={() => (asking = null)}
  />
{/if}

<style>
  .empty {
    margin: 0;
    padding: var(--sp-4) var(--sp-3);
  }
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
