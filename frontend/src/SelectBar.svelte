<script>
  // The bar for messages picked with Select (lib/msgpick.svelte.js): how many,
  // Copy, Forward, Cancel. The composer renders it in its own place while a
  // pick is on, so every shell (desktop, phone, Pocket's embed) gets the same
  // bar where the thumb already is.
  import Icon from "./Icon.svelte";
  import KitSelectBar from "./lib/kit/SelectBar.svelte";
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
    // The time as the feed shows it; the date only when it is not today.
    const today = new Date().toDateString();
    const text = formatPicked(list, {
      nameOf: (m) => (m.kind === "guest" ? m.senderName || "Guest" : nameFor(m.sender, m.senderName)),
      timeOf: (t) => {
        const d = new Date(t);
        if (Number.isNaN(d.getTime())) return "";
        const opts = { ...(d.toDateString() === today ? {} : { dateStyle: "short" }), timeStyle: "short", ...clockOpts() };
        return d.toLocaleString(appLocale(), opts);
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

<!-- The kit's select-mode bar (close, count), with this mode's two verbs. -->
<div class="pick-bar">
  <KitSelectBar {count} onClose={endPick}>
    <button class="k-act pb-act" onclick={copy} disabled={!count}>
      <Icon name="copy" size={16} /><span>Copy</span>
    </button>
    <button class="k-act pb-act" onclick={forward} disabled={!count}>
      <Icon name="forward" size={16} /><span>Forward</span>
    </button>
  </KitSelectBar>
</div>

<style>
  /* The kit bar runs edge to edge in a panel; here it sits where the
     composer was, so it gets the composer's inset and ground. */
  .pick-bar {
    margin: 0 var(--sp-3) var(--sp-3);
    padding: 0 var(--sp-2);
    border-radius: var(--radius-md, 10px);
    background: var(--bg-elevated, var(--bg-1));
  }
  .pb-act {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    cursor: pointer;
  }
</style>
