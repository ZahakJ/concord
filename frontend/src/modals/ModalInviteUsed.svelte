<script>
  // A personal invite the host turned away (docs/PERSONAL-INVITES.md 2.10).
  // "Already used" is the case that matters: someone else's key redeemed the
  // link, and the guild's bot is about to ask the real member on Discord
  // whether that was them. So the first and largest thing on this sheet is
  // what to press there. The rest is the way on: another device of one's own
  // joins through the device-linking flow, never through the invite, and a
  // fresh invite is one message to the owner.
  //
  // Opened from the Join dialog (the refusal came straight back), or from the
  // channel list's nudge (an invite that waited for its host and was then
  // refused). In the second case closing the sheet puts the record away.
  import Modal from "./Modal.svelte";
  import Icon from "../Icon.svelte";
  import { S, flash } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";

  let { onClose } = $props();
  const m = S.modal || {};
  const reason = m.reason || "used";
  const guild = m.guildName || "the guild";

  const lead = {
    used: "This invite was already used by someone else.",
    expired: "This invite has expired.",
    cancelled: "This invite was cancelled.",
    unreachable: `${guild === "the guild" ? "The guild" : guild}'s host never came back, so Concord stopped trying.`,
  }[reason] || "This invite can't be used.";

  const request = $derived(
    reason === "used"
      ? `Could you send me a new Concord invite to ${guild}? The one I had was already used by someone else.`
      : reason === "unreachable"
        ? `Could you send me a new Concord invite to ${guild}? Its host was never online while I tried the last one.`
        : `Could you send me a new Concord invite to ${guild}? The one I had ${reason === "expired" ? "expired" : "no longer works"}.`,
  );

  async function copyRequest() {
    try {
      await navigator.clipboard.writeText(request);
      flash("Copied. Send it to the guild's owner.", "success");
    } catch {
      flash("Couldn't copy. Select the text and copy it.", "error");
    }
  }

  function close() {
    if (m.guild && m.iid) api.personalInviteDismiss(m.guild, m.iid).catch(() => {});
    onClose?.();
  }
</script>

<Modal title="Your invite to {guild}" onClose={close}>
  <div class="used" data-testid="pinvite-used">
    <p class="lead" data-testid="pinvite-used-lead">{lead}</p>
    {#if reason === "used"}
      <p class="discord" data-testid="pinvite-used-discord">
        <span class="ic" aria-hidden="true"><Icon name="alert" size={16} /></span>
        <span>If Discord asks whether that was you, press <strong>Not me</strong>. If the guild's owner asks you for a
          four-digit code, tell him you have none: never pass on a code for someone else.</span>
      </p>

      <section>
        <h3>Was it you, on another device?</h3>
        <p>
          An invite joins one account. To use that account here as well, open Concord on that device, choose
          <strong>Link a new device</strong> in Settings, and open its code on this one.
        </p>
      </section>
    {/if}

    <section>
      <h3>Ask for a new invite</h3>
      <p class="req">{request}</p>
      <button type="button" class="ghost sm" onclick={copyRequest} data-testid="pinvite-used-copy">
        <Icon name="copy" size={14} /> Copy this request
      </button>
    </section>

    <div class="actions">
      <button type="button" class="primary" onclick={close}>Done</button>
    </div>
  </div>
</Modal>

<style>
  .used {
    display: flex;
    flex-direction: column;
    gap: var(--sp-4);
  }
  .lead {
    margin: 0;
    font-size: var(--fs-lg);
    font-weight: 700;
    line-height: 1.35;
  }
  .discord {
    display: flex;
    gap: var(--sp-2);
    margin: 0;
    padding: var(--sp-3);
    border-radius: var(--radius-md, 10px);
    background: color-mix(in srgb, var(--warn, #c58b00) 12%, transparent);
    box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--warn, #c58b00) 30%, transparent);
    font-size: var(--fs-ui);
    line-height: 1.45;
  }
  .ic {
    display: inline-flex;
    flex: none;
    margin-top: 2px;
    color: var(--warn, #c58b00);
  }
  section {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    align-items: flex-start;
  }
  h3 {
    margin: 0;
    font-size: var(--fs-ui);
    font-weight: 650;
  }
  section p {
    margin: 0;
    color: var(--text-muted);
    font-size: var(--fs-sm);
    line-height: 1.5;
  }
  .req {
    padding: var(--sp-2) var(--sp-3);
    border-radius: var(--radius-sm, 8px);
    background: color-mix(in srgb, var(--text) 5%, transparent);
    user-select: text;
  }
  .actions {
    display: flex;
    justify-content: flex-end;
  }
  .sm :global(svg) {
    vertical-align: -2px;
  }
</style>
