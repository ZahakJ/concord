<script>
  // The bar for messages picked with Select (lib/msgpick.svelte.js): how many,
  // Copy, Forward, Cancel. The composer renders it in its own place while a
  // pick is on, so every shell (desktop, phone, Pocket's embed) gets the same
  // bar where the thumb already is.
  import Icon from "./Icon.svelte";
  import { S, nameFor, clockOpts, appLocale, flash } from "./lib/state.svelte.js";
  import { pick, pickCount, endPick } from "./lib/msgpick.svelte.js";
  import { formatPicked } from "./lib/cleancopy.js";
  import { inFeedOrder } from "./lib/pickrange.js";
  import { syncLayer } from "./lib/navstack.svelte.js";
  import { hapticNotify } from "./lib/touch.js";

  const count = $derived(pickCount());

  // Back (Android) and Escape (desktop) cancel the pick like any other layer.
  syncLayer("pick", () => pick.on, endPick, { restore: false });

  // A pick belongs to one conversation: leaving it drops the pick.
  $effect(() => {
    if (pick.on && pick.channelId !== S.activeChannelId) endPick();
  });

  // The picked messages oldest first, each as it reads NOW (an edit since the
  // pick is what gets copied); a row deleted meanwhile drops out.
  function picked() {
    const live = new Map(S.messages.map((m) => [m.id, m]));
    const list = Object.values(pick.sel).map((m) => live.get(m.id) || m);
    return inFeedOrder(list, S.messages.map((m) => m.id)).filter((m) => !m.deleted);
  }

  function writeClipboard(text) {
    // execCommand first where the async API is missing (a non-secure embed):
    // it has to run inside the tap's own task to be allowed.
    if (!navigator.clipboard?.writeText) return Promise.resolve(legacyCopy(text));
    return navigator.clipboard.writeText(text).then(
      () => true,
      () => legacyCopy(text),
    );
  }
  function legacyCopy(text) {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.setAttribute("readonly", "");
    ta.style.cssText = "position:fixed;top:0;left:0;opacity:0;font-size:16px";
    document.body.appendChild(ta);
    ta.select();
    ta.setSelectionRange(0, text.length);
    let ok = false;
    try {
      ok = document.execCommand("copy");
    } catch {
      ok = false;
    }
    ta.remove();
    return ok;
  }

  async function copy() {
    const list = picked();
    if (!list.length) return endPick();
    const opts = { dateStyle: "short", timeStyle: "short", ...clockOpts() };
    const text = formatPicked(list, {
      nameOf: (m) => (m.kind === "guest" ? m.senderName || "Guest" : nameFor(m.sender, m.senderName)),
      timeOf: (t) => {
        const d = new Date(t);
        return Number.isNaN(d.getTime()) ? "" : d.toLocaleString(appLocale(), opts);
      },
    });
    if (await writeClipboard(text)) {
      hapticNotify("SUCCESS");
      flash(list.length === 1 ? "Copied 1 message" : `Copied ${list.length} messages`, "success");
      endPick();
    } else {
      flash("Couldn't copy to the clipboard", "error");
    }
  }

  function forward() {
    const list = picked();
    if (!list.length) return endPick();
    S.modal = { kind: "forward", messages: list };
    endPick();
  }
</script>

<div class="pick-bar" role="toolbar" aria-label="Selected messages">
  <button class="pb-btn pb-cancel" onclick={endPick} aria-label="Cancel selection">
    <Icon name="close" size={18} />
  </button>
  <span class="pb-count" role="status" aria-live="polite">{count} selected</span>
  <button class="pb-btn" onclick={copy} disabled={!count}>
    <Icon name="copy" size={16} /><span>Copy</span>
  </button>
  <button class="pb-btn" onclick={forward} disabled={!count}>
    <Icon name="forward" size={16} /><span>Forward</span>
  </button>
</div>

<style>
  .pick-bar {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    margin: 0 var(--sp-3) var(--sp-3);
    padding: 6px 8px;
    min-height: 48px;
    border-radius: var(--radius-md, 10px);
    background: var(--bg-elevated, var(--bg-1));
    border: 1px solid var(--border);
  }
  .pb-count {
    flex: 1;
    font-weight: 600;
    font-size: var(--fs-ui);
    font-variant-numeric: tabular-nums;
  }
  .pb-btn {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    min-height: 36px;
    padding: 0 12px;
    border-radius: var(--radius-sm);
    background: var(--bg-0);
    color: var(--text);
    border: 1px solid var(--border);
    font-size: var(--fs-ui);
    cursor: pointer;
  }
  .pb-btn:disabled {
    opacity: 0.5;
    cursor: default;
  }
  .pb-cancel {
    padding: 0;
    width: 36px;
    justify-content: center;
    background: transparent;
    border-color: transparent;
  }
  @media (pointer: fine) {
    .pb-btn:not(:disabled):hover {
      background: var(--accent-soft);
    }
  }
</style>
