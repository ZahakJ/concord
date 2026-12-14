<script>
  // Who can come in (app/door.go). Two answers: anyone holding an invite
  // code, or only the people this guild invited (members it already seats,
  // their other devices, and personal invites). Only the owner sets it.
  //
  // Shutting it rests on a rule every version of Concord keeps: only someone
  // who may admit members can let anyone in. So it cannot be shut while
  // anyone besides the owner holds that permission, or while one of the
  // owner's own devices runs a version that does not know the door. The page
  // says which, and offers the fix it can make.
  import RailShell from "./RailShell.svelte";
  import Icon from "../Icon.svelte";
  import ConfirmDialog from "./ConfirmDialog.svelte";
  import { S, flash, refreshGuilds } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";

  let { onClose } = $props();

  let view = $state(null);
  let busy = $state(false);
  let confirmStrip = $state(false);
  let confirmGone = $state(false);

  async function load() {
    try {
      view = await api.guildDoor(S.activeGuildId);
    } catch (err) {
      flash(err);
    }
  }
  load();

  const shut = $derived(view?.door === "invited");
  const blocked = $derived(!!view && ((view.holders?.length || 0) > 0 || (view.oldDevices?.length || 0) > 0));

  async function set(door) {
    if (busy || !view?.canSet || view.door === door) return;
    busy = true;
    try {
      await api.setGuildDoor(S.activeGuildId, door);
      await refreshGuilds();
      flash(door ? "Only people this guild invited can come in" : "Anyone with an invite code can come in", "success");
    } catch (err) {
      flash(err);
    } finally {
      busy = false;
      load();
    }
  }

  async function strip() {
    confirmStrip = false;
    busy = true;
    try {
      await api.doorTakeAdmitFromRoles(S.activeGuildId);
      await refreshGuilds();
    } catch (err) {
      flash(err);
    } finally {
      busy = false;
      load();
    }
  }

  async function originalGone() {
    confirmGone = false;
    busy = true;
    try {
      await api.doorOriginalGone();
      await refreshGuilds();
    } catch (err) {
      flash(err);
    } finally {
      busy = false;
      load();
    }
  }

  const list = (xs) => (xs.length < 3 ? xs.join(" and ") : `${xs.slice(0, -1).join(", ")} and ${xs.at(-1)}`);
</script>

<RailShell title="Who can come in" {onClose}>
  {#if view}
    {#if view.openInEffect}
      <div class="warn" role="status">
        <Icon name="alert" size={16} />
        <span>
          The door is open in effect: {list(view.holders)}
          can still admit members, and on an older version of Concord that lets anyone with
          the guild's address in.
          {#if view.canSet}Take the permission back below.{:else}The owner has been told.{/if}
        </span>
      </div>
    {/if}

    <div class="choices" role="radiogroup" aria-label="Who can come in">
      <button
        class="choice"
        class:sel={!shut}
        role="radio"
        aria-checked={!shut}
        disabled={busy || !view.canSet}
        onclick={() => set("")}
      >
        <span class="lbl">
          Anyone with an invite code
          <span class="sub">Whoever holds a code can join, including one that was passed on.</span>
        </span>
        {#if !shut}<Icon name="check" size={15} />{/if}
      </button>
      <button
        class="choice"
        class:sel={shut}
        role="radio"
        aria-checked={shut}
        disabled={busy || !view.canSet || (!shut && blocked)}
        onclick={() => set("invited")}
      >
        <span class="lbl">
          Only people this guild invited
          <span class="sub">Members, their other devices, and personal invites. A plain code lets nobody new in.</span>
        </span>
        {#if shut}<Icon name="check" size={15} />{/if}
      </button>
    </div>

    {#if view.canSet && !shut && blocked}
      <div class="blockers">
        <div class="bh">Before the door can shut</div>
        {#if view.holders?.length}
          <div class="row">
            <span class="ico"><Icon name="members" size={18} /></span>
            <span class="txt">
              {list(view.holders)} can also admit members, so the door would stay open on their devices.
              {#if view.roles?.length}It comes from {list(view.roles.map((r) => r.name))}.{/if}
            </span>
            {#if view.roles?.length}
              <button class="act" disabled={busy} onclick={() => (confirmStrip = true)}>Take it out</button>
            {/if}
          </div>
        {/if}
        {#if view.oldDevices?.length}
          <div class="row">
            <span class="ico"><Icon name="alert" size={18} /></span>
            <span class="txt">
              {list(view.oldDevices)} {view.oldDevices.length === 1 ? "has" : "have"} not run a version that knows the door,
              and would let anyone in. Open Concord on {view.oldDevices.length === 1 ? "it" : "them"} once, or unlink
              {view.oldDevices.length === 1 ? "it" : "them"} in Settings.
              {#if view.originalOld}Your original device cannot be unlinked; if you no longer have it, say so.{/if}
            </span>
            {#if view.originalOld}
              <button class="act" disabled={busy} onclick={() => (confirmGone = true)}>I no longer have it</button>
            {/if}
          </div>
        {/if}
      </div>
    {/if}

    {#if view.canSet && shut && view.oldDevices?.length}
      <div class="warn" role="status">
        <Icon name="alert" size={16} />
        <span>
          {list(view.oldDevices)} {view.oldDevices.length === 1 ? "is" : "are"} on a version that does not know the door, and would
          let anyone in. Update {view.oldDevices.length === 1 ? "it" : "them"} or unlink {view.oldDevices.length === 1 ? "it" : "them"}.
        </span>
      </div>
    {/if}

    <p class="note">
      While the door is shut, only {view.canSet ? "you" : "the owner"} can admit, kick or ban: the three share one permission.
      {#if !view.canSet}Only the owner can change this. Whether one of the owner's own devices runs an older version, only the owner's app can
        tell; this page says what this device can see.{/if}
    </p>
  {/if}
</RailShell>

{#if confirmGone}
  <ConfirmDialog
    title="You no longer have your original device?"
    body="It will stop keeping the door from shutting. If it still exists and runs a version of Concord that does not know the door, it lets anyone in. If it ever connects on such a version, Concord takes this back."
    confirmLabel="I no longer have it"
    onConfirm={originalGone}
    onClose={() => (confirmGone = false)}
  />
{/if}

{#if confirmStrip}
  <ConfirmDialog
    title="Take the permission to admit members out of {list(view.roles.map((r) => r.name))}?"
    body="Kicking and banning ride the same permission, so for as long as the door is shut they are yours alone. You can give it back afterwards, but doing so while the door is shut opens it in effect."
    confirmLabel="Take it out"
    onConfirm={strip}
    onClose={() => (confirmStrip = false)}
  />
{/if}

<style>
  .choices {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }
  .lbl {
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .sub {
    font-size: var(--fs-small);
    font-weight: 400;
    color: var(--text-muted);
  }
  .warn {
    display: flex;
    gap: var(--sp-2);
    align-items: flex-start;
    margin: 0 0 var(--sp-3);
    padding: var(--sp-2) var(--sp-3);
    border-radius: var(--radius-md);
    background: color-mix(in srgb, var(--warn) 14%, transparent);
    color: var(--text);
    font-size: var(--fs-ui);
    line-height: 1.5;
  }
  .warn :global(svg) {
    flex: none;
    margin-top: 3px;
    color: var(--warn-text);
  }
  .blockers {
    margin-top: var(--sp-4);
    display: flex;
    flex-direction: column;
  }
  .bh {
    padding-bottom: var(--sp-1);
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  .row {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding: var(--sp-2) 0;
  }
  .row + .row {
    border-top: 1px solid var(--hairline);
  }
  .ico {
    flex: none;
    display: grid;
    place-items: center;
    color: var(--text-muted);
  }
  .txt {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-ui);
    line-height: 1.5;
  }
  .act {
    flex: none;
  }
  .note {
    margin: var(--sp-4) 0 0;
    font-size: var(--fs-small);
    line-height: 1.5;
    color: var(--text-muted);
  }
</style>
