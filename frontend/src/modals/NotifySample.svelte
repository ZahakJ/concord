<script>
  // A message notification as this device would show it now: the same
  // redaction the real one goes through (lib/notifprivacy.js), under the mode
  // set in Privacy & safety, and greyed with a word when Do Not Disturb would
  // keep it from appearing at all. A setting you can see is a setting you do
  // not have to imagine.
  import Icon from "../Icon.svelte";
  import { S, switchPanel, openPanel } from "../lib/state.svelte.js";
  import { redactNotification, normalizeNotifyMode, NOTIFY_MODES } from "../lib/notifprivacy.js";
  import { requestJump } from "../lib/settingsearch.js";

  let { dnd = false } = $props();
  const mode = $derived(normalizeNotifyMode(S.prefs.notifyShows));
  const shown = $derived(redactNotification(mode, "message", { title: "Bashir", body: "Lunch at noon? I found a new place 🍜" }));
  const label = $derived(NOTIFY_MODES.find((m) => m.id === mode)?.label || "");

  function change() {
    requestJump({ kind: "privacy", title: "Notification shows" });
    if (S.isMobile) openPanel("privacy", "notifications");
    else switchPanel("privacy");
  }
</script>

<figure class="ns" class:dnd aria-label="Notification preview">
  <div class="stage" aria-hidden="true">
    <div class="note">
      <span class="app"><Icon name="bubble" size={14} /></span>
      <span class="body">
        <span class="top"><span class="who">{shown.title}</span><span class="when">now</span></span>
        <span class="msg">{shown.body}</span>
      </span>
    </div>
    {#if dnd}
      <span class="hush"><Icon name="bellOff" size={12} /> Do Not Disturb: held back</span>
    {/if}
  </div>
  <figcaption>
    <span>
      A message notification on this device shows <b>{label.toLowerCase()}</b>{#if mode === "nothing"}: just that Concord has something{/if}.
    </span>
    <button type="button" class="link" onclick={change}>Change</button>
  </figcaption>
</figure>

<style>
  .ns {
    margin: 0;
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
    padding: var(--sp-4);
    border: 1px solid var(--hairline);
    border-radius: var(--radius-lg);
    background:
      radial-gradient(90% 140% at 100% 0%, color-mix(in srgb, #ef5a45 12%, transparent), transparent 65%),
      color-mix(in srgb, var(--bg-3) 30%, var(--bg-elevated));
  }
  .stage {
    position: relative;
    display: grid;
    place-items: center;
    padding: var(--sp-2) 0;
  }
  .note {
    display: flex;
    align-items: flex-start;
    gap: 10px;
    width: min(360px, 100%);
    padding: 10px 12px;
    border-radius: 14px;
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    box-shadow:
      0 12px 28px -14px color-mix(in srgb, #000 45%, transparent),
      0 2px 6px -2px color-mix(in srgb, #000 20%, transparent);
    transition:
      opacity var(--dur-standard) ease,
      filter var(--dur-standard) ease;
  }
  .app {
    flex: none;
    display: grid;
    place-items: center;
    width: 28px;
    height: 28px;
    border-radius: var(--radius-sm);
    background: linear-gradient(160deg, color-mix(in srgb, var(--accent) 78%, #fff), var(--accent));
    color: var(--accent-fg);
  }
  .body {
    min-width: 0;
    flex: 1;
    display: flex;
    flex-direction: column;
    gap: 1px;
  }
  .top {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
  }
  .who {
    font-size: var(--fs-compact);
    font-weight: 650;
    color: var(--text);
  }
  .when {
    margin-left: auto;
    font-size: var(--fs-tiny);
    color: var(--text-faint);
  }
  .msg {
    font-size: var(--fs-compact);
    color: var(--text-muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .dnd .note {
    opacity: 0.45;
    filter: grayscale(1);
  }
  .hush {
    position: absolute;
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 3px 10px;
    border-radius: 999px;
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    font-size: var(--fs-tiny);
    font-weight: 600;
    color: var(--text);
  }
  figcaption {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-3);
    font-size: var(--fs-compact);
    line-height: 1.45;
    color: var(--text-muted);
  }
  figcaption b {
    color: var(--text);
    font-weight: 600;
  }
  .link {
    flex: none;
    padding: 4px 10px;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--accent-hover);
    font-size: var(--fs-compact);
    font-weight: 650;
  }
  .link:hover {
    background: color-mix(in srgb, var(--accent) 12%, transparent);
  }
</style>
