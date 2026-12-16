<script>
  // ModalNewPanel — "New panel" from the composer's add menu or the channel
  // menu (docs/CHANNEL-PANELS.md §2, §14). Asks for the title, makes the
  // panel, pins it as the channel's card where this account may pin, and
  // hands the card the add form for the first item.
  import Modal from "./Modal.svelte";
  import { api } from "../lib/api.js";
  import { S, activeGuild, flash } from "../lib/state.svelte.js";
  import { mayPinPanel, requestFirstItem } from "../lib/panels.js";

  let { channelId, onClose } = $props();
  let title = $state("");
  let busy = $state(false);

  const g = $derived(activeGuild());
  const ch = $derived((g?.channels || []).find((c) => c.id === channelId));
  const pins = $derived(mayPinPanel(g));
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
    {pins ? "It is pinned at the top." : "It appears in the timeline; a moderator can pin it to the top."}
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
  .actions {
    display: flex;
    justify-content: flex-end;
    gap: var(--sp-2);
    margin-top: var(--sp-3);
  }
</style>
