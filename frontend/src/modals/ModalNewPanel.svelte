<script>
  // ModalNewPanel — "New panel" from the composer's add menu or the channel
  // menu (docs/CHANNEL-PANELS.md §2, §14). Asks for the title, makes the
  // panel, pins it as the channel's card where this account may pin, and
  // hands the card the add form for the first item.
  import Modal from "./Modal.svelte";
  import PanelStatus from "../PanelStatus.svelte";
  import { api } from "../lib/api.js";
  import { S, activeGuild, flash } from "../lib/state.svelte.js";
  import { mayPinPanel, requestFirstItem } from "../lib/panels.js";
  import { isDashboard, managesChannels } from "../lib/dashboard.js";

  let { channelId, onClose } = $props();
  let title = $state("");
  let busy = $state(false);

  const g = $derived(activeGuild());
  const ch = $derived((g?.channels || []).find((c) => c.id === channelId));
  // A dashboard channel shows its panels in the grid, so a new one is not
  // pinned there: the pin would only add a card above its timeline.
  const dash = $derived(isDashboard(ch));
  const pins = $derived(!dash && mayPinPanel(g));
  const where = $derived(g?.kind ? "this conversation" : ch?.name ? `#${ch.name}` : "this channel");

  async function create() {
    if (busy) return;
    busy = true;
    try {
      const id = await api.panelCreate(channelId, title.trim());
      let pinned = false;
      if (pins) {
        try {
          await api.pinMessage(channelId, id);
          pinned = true;
        } catch {
          // A full pin list leaves the panel in the timeline, where it works
          // the same; nothing to undo.
        }
      }
      requestFirstItem(id, pinned);
      onClose();
    } catch (err) {
      flash(err);
      busy = false;
    }
  }
</script>

<Modal title="New panel" {onClose}>
  <p class="muted">
    A live list in {where}. Each item has a status, an owner, a release and a date, and every change shows for
    everyone at once.
    {#if dash}
      {managesChannels(g) ? "It appears on the dashboard." : "It appears in the timeline; the dashboard shows panels from people who manage the channel."}
    {:else}
      {pins ? "It is pinned at the top." : "It appears in the timeline; a moderator can pin it to the top."}
    {/if}
  </p>
  <label class="field">
    <span>Title</span>
    <input
      placeholder="Projects"
      maxlength="60"
      bind:value={title}
      autofocus={!S.isMobile}
      onkeydown={(e) => e.key === "Enter" && create()}
    />
  </label>
  <!-- What is about to be made, drawn the way the panel draws it: the title
       as typed, the rule that fills as items ship, and what a row looks like
       in each state. -->
  <div class="preview" aria-hidden="true">
    <div class="pv-head"><span class="pv-title">{title.trim() || "Projects"}</span><span class="pv-count">1 of 3 shipped</span></div>
    <div class="pv-rule"><i class="a"></i><i class="b"></i><i class="c"></i></div>
    <div class="pv-row"><PanelStatus st="asked" size={13} /><span>An item somebody asked for</span></div>
    <div class="pv-row"><PanelStatus st="building" size={13} /><span>One being built</span></div>
    <div class="pv-row done"><PanelStatus st="shipped" size={13} /><span>One that shipped</span></div>
  </div>
  <div class="actions">
    <button class="ghost cancel" onclick={onClose}>Cancel</button>
    <button class="primary" onclick={create} disabled={busy}>Create panel</button>
  </div>
</Modal>

<style>
  p {
    margin: 0 0 var(--sp-3);
    font-size: var(--fs-ui);
    line-height: 1.45;
  }
  .field {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .field span {
    font-size: var(--fs-small);
    font-weight: 600;
    color: var(--text-muted);
  }
  /* The title is written on a rule, as the panel's own fields are. */
  .field input {
    height: 36px;
    padding: 0;
    border: 0;
    border-bottom: 1px solid var(--border);
    border-radius: 0;
    background: none;
    box-shadow: none;
    outline: none;
    font-family: var(--display-font);
    font-size: var(--fs-title);
    font-weight: 600;
    color: var(--text);
  }
  .field input:focus {
    border-bottom-color: var(--accent);
    box-shadow: none;
  }
  .preview {
    margin-top: var(--sp-5);
    color: var(--text-muted);
  }
  .pv-head {
    display: flex;
    align-items: baseline;
    gap: var(--sp-3);
    padding-bottom: var(--sp-2);
  }
  .pv-title {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-family: var(--display-font);
    font-size: 15px;
    font-weight: 600;
    color: var(--text);
    unicode-bidi: plaintext;
  }
  .pv-count {
    flex: none;
    font-size: var(--fs-small);
  }
  .pv-rule {
    display: flex;
    gap: 2px;
    height: 2px;
    margin-bottom: var(--sp-2);
  }
  .pv-rule i {
    flex: 1;
    border-radius: 1px;
  }
  .pv-rule .a {
    background: var(--border-strong);
  }
  .pv-rule .b {
    background: var(--warn);
  }
  .pv-rule .c {
    background: var(--accent);
  }
  .pv-row {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    height: 28px;
    font-size: var(--fs-ui);
    color: var(--text);
  }
  .pv-row.done {
    color: var(--text-muted);
  }
  .actions {
    display: flex;
    justify-content: flex-end;
    gap: var(--sp-2);
    margin-top: var(--sp-3);
  }
</style>
