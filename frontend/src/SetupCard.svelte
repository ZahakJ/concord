<script>
  // The first minutes of owning a guild: one compact card at the top of the
  // channel list. A ring and "2 of 4 done" when folded; the steps, each one
  // click from the panel that does it, when open. It ticks itself off from
  // live state, says "All set" once when the last step ticks in front of the
  // owner, and leaves.
  //
  // ARMED AT CREATION, not inferred. `armGuildSetup` writes a record when THIS
  // device creates a guild, and the card exists only for guilds carrying it.
  // Inferring "looks new" would put a checklist on a three-year-old community
  // that never bothered with an icon, on every device its owner signs into.
  //
  // It is not a nudge and not a toast. It still takes the sidebar's one nudge
  // slot (ChannelList's queue: security first, then this, then tips), so it
  // never stacks with another ask, and it draws nothing while something more
  // important holds the slot.
  import { onDestroy } from "svelte";
  import { slide } from "svelte/transition";
  import { cubicOut } from "svelte/easing";
  import Icon from "./Icon.svelte";
  import { S, activeGuild, flash, openGuildHub, openGuildPage, openPanel, refreshGuilds } from "./lib/state.svelte.js";
  import { api } from "./lib/api.js";
  import { reducedMotion } from "./lib/motion.js";
  import { GUILD_TEMPLATES, EMPTY_TEMPLATE, scaffoldTemplate, templateChannelCount } from "./lib/guildtemplates.js";
  import {
    dismissGuildSetup,
    isGuildSetupArmed,
    setupInviteDone,
    markSetupInvite,
    setupOpen,
    setSetupOpen,
    setupSteps,
    setupProgress,
  } from "./lib/setup.js";

  // hidden: another nudge holds the slot right now; the card keeps watching
  // (its steps tick from live state) and draws nothing. wants: whether it has
  // something to say, for the queue that decides who holds the slot.
  let { hidden = false, wants = $bindable(false) } = $props();

  const g = $derived(activeGuild());

  // The record lives in the account store, which is not reactive: these
  // counters are what the derived values below depend on.
  let dismissed = $state(0);
  let latched = $state(0);

  const armed = $derived.by(() => {
    void S.setupRev;
    return !!g && !dismissed && g.kind !== "dm" && g.isOwner && isGuildSetupArmed(g.id);
  });
  const invited = $derived.by(() => {
    void latched;
    return !!g && setupInviteDone(g.id);
  });
  let open = $state(true);
  $effect(() => {
    // Read again once the record exists: a card drawn before Create armed
    // it read "folded" from no record, and hid its steps, Import among them.
    void S.setupRev;
    if (g?.id) open = setupOpen(g.id);
  });

  // The invite step latches: once somebody else has been here, the errand is
  // done, whatever happens to that member later.
  $effect(() => {
    const id = g?.id;
    if (!id || !armed || invited) return;
    // S.members lags a guild switch: the last guild's list must not tick this one.
    if (S.membersFor === id && S.members.some((m) => !m.isSelf) && markSetupInvite(id)) {
      latched++;
      S.setupRev++;
    }
  });

  const steps = $derived(
    setupSteps(g, {
      roles: S.roles?.length || 0,
      invited,
      imported: !!S.chronicle?.id,
      mirroring: S.bridge?.policy && S.bridge.policy.state !== "off" ? S.bridge.policy.spaceName || "Discord" : "",
    }),
  );
  const prog = $derived(setupProgress(steps));
  const left = $derived(prog.total - prog.done);
  // The step to do next: drawn with its line of explanation.
  const nextId = $derived(steps.find((s) => !s.done && !s.optional)?.id || "");

  // Finishing is acknowledged once, and only when it was watched: opening a
  // guild whose steps were all done days ago retires the card silently.
  // `sawIncomplete` and `winTimer` are deliberately not $state: an effect that
  // reads what it writes re-runs itself, and its cleanup would clear the
  // retirement timer every time (measured once: the card never left).
  let sawIncomplete = false;
  let winTimer;
  let celebrating = $state(false);
  $effect(() => {
    if (!armed) return;
    if (left > 0) {
      sawIncomplete = true;
      return;
    }
    if (!sawIncomplete) {
      retire();
      return;
    }
    if (winTimer) return;
    celebrating = true;
    winTimer = setTimeout(retire, 3200);
  });
  onDestroy(() => clearTimeout(winTimer));

  $effect(() => {
    wants = armed && (left > 0 || celebrating);
  });

  function retire() {
    if (!g) return;
    dismissGuildSetup(g.id);
    dismissed++;
    S.setupRev++;
  }

  function toggle() {
    open = !open;
    if (g) setSetupOpen(g.id, open);
    if (!open) tplOpen = false;
  }

  async function invite() {
    try {
      S.modal = { kind: "invite", code: await api.inviteCode(g.id) };
    } catch (err) {
      flash(err);
    }
  }

  function go(id) {
    if (id === "face") openGuildHub();
    else if (id === "channels") S.modal = { kind: "channel" };
    else if (id === "roles") openGuildPage("roles");
    else if (id === "invite") invite();
    else if (id === "import") {
      // The wizard, drilled into from the history page it belongs to, so
      // the rail lights that page and Back lands on it.
      openGuildPage("chronicle");
      openPanel("chronicleImport", "chronicle");
    }
  }

  // ---- channels from a template ----
  let tplOpen = $state(false);
  let applying = $state("");
  const templates = GUILD_TEMPLATES.filter((t) => t.id !== EMPTY_TEMPLATE);
  async function useTemplate(t) {
    if (applying || !g) return;
    applying = t.id;
    try {
      const made = await scaffoldTemplate(api, g.id, t.id, flash);
      await refreshGuilds();
      if (made) flash(`${t.name}: ${made}`, "success");
      tplOpen = false;
    } finally {
      applying = "";
    }
  }

  // The ring: r 10 in a 24 box.
  const C = 2 * Math.PI * 10;
  const dash = $derived(C * (celebrating ? 1 : prog.frac));
  const dur = () => (reducedMotion() ? 0 : 200);
</script>

{#if armed && (left > 0 || celebrating) && !hidden}
  <section
    class="setup"
    class:won={celebrating}
    aria-label="Set up this guild"
    out:slide={{ duration: dur(), easing: cubicOut }}
  >
    <div class="head">
      <svelte:element
        this={celebrating ? "div" : "button"}
        class="head-btn"
        role={celebrating ? "status" : undefined}
        aria-expanded={celebrating ? undefined : open}
        onclick={celebrating ? undefined : toggle}
      >
        <span class="ring" aria-hidden="true">
          <svg viewBox="0 0 24 24" width="28" height="28">
            <circle class="track" cx="12" cy="12" r="10" />
            <circle class="fill" class:empty={dash === 0} cx="12" cy="12" r="10" stroke-dasharray={`${dash} ${C}`} />
          </svg>
          {#if celebrating}
            <span class="ring-mid pop"><Icon name="check" size={13} /></span>
          {:else}
            <span class="ring-mid num">{prog.done}</span>
          {/if}
        </span>
        <span class="ht">
          {#if celebrating}
            <span class="t">All set</span>
            <span class="s"><bdi>{g.name}</bdi> is ready for people</span>
          {:else}
            <span class="t">Set up <bdi>{g.name}</bdi></span>
            <span class="s">{prog.done} of {prog.total} done</span>
          {/if}
        </span>
        {#if !celebrating}
          <span class="chev" class:up={open}><Icon name="chevron" size={13} /></span>
        {/if}
      </svelte:element>
      {#if !celebrating}
        <button class="x" aria-label="Hide the setup steps" title="Hide the setup steps" onclick={retire}>
          <Icon name="close" size={13} />
        </button>
      {/if}
    </div>

    {#if open && !celebrating}
      <ol class="steps" transition:slide={{ duration: dur(), easing: cubicOut }}>
        {#each steps as s (s.id)}
          {#if s.optional}
            <li class="divider" aria-hidden="true"><span>Optional</span></li>
          {/if}
          <li class="step" class:done={s.done} class:next={s.id === nextId}>
            {#if s.done}
              <span class="row">
                <span class="ic ok"><Icon name="check" size={12} /></span>
                <span class="lbl">{s.label}</span>
              </span>
            {:else}
              <button class="row" onclick={() => go(s.id)}>
                <span class="ic"><Icon name={s.icon} size={13} /></span>
                <span class="txt">
                  <span class="lbl">{s.label}</span>
                  {#if s.id === nextId}<span class="sub">{s.sub}</span>{/if}
                </span>
                {#if s.id !== "channels"}<span class="go"><Icon name="chevron" size={12} /></span>{/if}
              </button>
              {#if s.id === "channels"}
                <button class="tpl-tg" class:on={tplOpen} aria-expanded={tplOpen} onclick={() => (tplOpen = !tplOpen)}>
                  Template
                </button>
              {/if}
            {/if}
          </li>
          {#if s.id === "channels" && !s.done && tplOpen}
            <li class="tpls" transition:slide={{ duration: dur(), easing: cubicOut }}>
              {#each templates as t (t.id)}
                <button class="tpl" disabled={!!applying} onclick={() => useTemplate(t)}>
                  <span class="ic"><Icon name={t.icon} size={13} /></span>
                  <span class="txt">
                    <span class="lbl">{t.name}</span>
                    <span class="sub">{templateChannelCount(t)} channels · {t.blurb}</span>
                  </span>
                  {#if applying === t.id}<span class="spin" aria-label="Adding"></span>{/if}
                </button>
              {/each}
            </li>
          {/if}
        {/each}
      </ol>
    {/if}
  </section>
{/if}

<style>
  .setup {
    margin: var(--sp-1) 0 var(--sp-2);
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    background: var(--bg-2);
    overflow: hidden;
    transition: border-color var(--dur-calm) var(--ease-out);
  }
  .setup.won {
    border-color: color-mix(in srgb, var(--ok) 45%, var(--border));
  }

  .head {
    display: flex;
    align-items: center;
    gap: 2px;
    padding: var(--sp-1);
  }
  .head-btn {
    display: flex;
    align-items: center;
    gap: 10px;
    flex: 1;
    min-width: 0;
    padding: 6px var(--sp-2) 6px 6px;
    border: 0;
    border-radius: var(--radius-md);
    background: none;
    color: var(--text);
    text-align: start;
    cursor: pointer;
  }
  div.head-btn {
    cursor: default;
  }
  @media (pointer: fine) {
    button.head-btn:hover {
      background: var(--bg-3);
    }
  }
  .head-btn:focus-visible,
  .row:focus-visible,
  .x:focus-visible,
  .tpl-tg:focus-visible,
  .tpl:focus-visible {
    outline: var(--focus-ring);
    outline-offset: -2px;
  }

  .ring {
    position: relative;
    display: grid;
    place-items: center;
    width: 28px;
    height: 28px;
    flex-shrink: 0;
  }
  .ring svg {
    transform: rotate(-90deg);
  }
  .ring circle {
    fill: none;
    stroke-width: 2.6;
  }
  .track {
    stroke: var(--bg-3);
  }
  .fill {
    stroke: var(--accent);
    stroke-linecap: round;
    transition:
      stroke-dasharray var(--dur-reveal) var(--ease-out),
      stroke var(--dur-calm) var(--ease-out);
  }
  .fill.empty {
    stroke-opacity: 0;
  }
  .won .fill {
    stroke: var(--ok);
  }
  .ring-mid {
    position: absolute;
    inset: 0;
    display: grid;
    place-items: center;
  }
  .num {
    font-size: var(--fs-tiny);
    font-weight: 700;
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
  }
  .pop {
    color: var(--ok-text);
    animation: pop var(--dur-reveal) var(--ease-spring) both;
  }
  @keyframes pop {
    from {
      transform: scale(0.4);
      opacity: 0;
    }
    to {
      transform: scale(1);
      opacity: 1;
    }
  }
  .won .ring::after {
    content: "";
    position: absolute;
    inset: 0;
    border-radius: 50%;
    box-shadow: 0 0 0 0 color-mix(in srgb, var(--ok) 45%, transparent);
    animation: halo var(--dur-stage) var(--ease-out) both;
  }
  @keyframes halo {
    to {
      box-shadow: 0 0 0 10px transparent;
    }
  }
  :global(:root[data-motion="reduced"]) .pop,
  :global(:root[data-motion="reduced"]) .won .ring::after {
    animation: none;
  }

  .ht {
    display: flex;
    flex-direction: column;
    min-width: 0;
    flex: 1;
  }
  .t {
    font-size: var(--fs-compact);
    font-weight: 600;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .s {
    font-size: var(--fs-small);
    color: var(--text-muted);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .chev {
    display: grid;
    color: var(--text-faint);
    transform: rotate(90deg);
    transition: transform var(--dur-calm) var(--ease-out);
  }
  .chev.up {
    transform: rotate(-90deg);
  }
  .x {
    display: grid;
    place-items: center;
    width: 28px;
    height: 28px;
    flex-shrink: 0;
    border: 0;
    border-radius: var(--radius-sm);
    background: none;
    color: var(--text-faint);
    cursor: pointer;
  }
  @media (pointer: fine) {
    .x:hover {
      background: var(--bg-3);
      color: var(--text);
    }
  }

  .steps {
    list-style: none;
    margin: 0;
    padding: 0 var(--sp-1) var(--sp-1);
  }
  .step {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    border-radius: var(--radius-md);
  }
  .step.next {
    background: var(--accent-soft);
  }
  .row {
    display: flex;
    align-items: center;
    gap: 10px;
    flex: 1;
    min-width: 0;
    min-height: 34px;
    padding: 5px var(--sp-2) 5px 8px;
    border: 0;
    border-radius: var(--radius-md);
    background: none;
    color: var(--text);
    font-size: var(--fs-compact);
    text-align: start;
  }
  button.row {
    cursor: pointer;
  }
  @media (pointer: fine) {
    .step:not(.next) button.row:hover {
      background: var(--bg-3);
    }
    button.row:hover .go {
      opacity: 1;
    }
  }
  .ic {
    display: grid;
    place-items: center;
    width: 22px;
    height: 22px;
    flex-shrink: 0;
    border-radius: var(--radius-sm);
    background: var(--bg-3);
    color: var(--text-muted);
  }
  .next .row .ic {
    background: var(--accent);
    color: var(--accent-fg);
  }
  .ic.ok {
    background: var(--ok-soft);
    color: var(--ok);
  }
  .txt {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-width: 0;
  }
  .lbl {
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .sub {
    font-size: var(--fs-small);
    line-height: 1.35;
    color: var(--text-muted);
  }
  .done .lbl {
    color: var(--text-faint);
  }
  .go {
    display: grid;
    color: var(--text-faint);
    opacity: 0;
    transition: opacity var(--dur-quick) var(--ease-out);
  }
  .next .go {
    opacity: 1;
  }
  /* A word, not a pill: the card is the only container here. */
  .tpl-tg {
    flex-shrink: 0;
    margin-right: var(--sp-2);
    padding: 2px 0;
    border: 0;
    background: none;
    color: var(--text-muted);
    font-size: var(--fs-small);
    cursor: pointer;
  }
  .tpl-tg.on,
  .tpl-tg:hover {
    color: var(--text);
    text-decoration: underline;
  }
  .divider {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    margin: var(--sp-1) var(--sp-2) 2px;
    font-size: var(--fs-tiny);
    color: var(--text-faint);
  }
  .divider::after {
    content: "";
    flex: 1;
    height: 1px;
    background: var(--border);
  }
  .tpls {
    display: flex;
    flex-direction: column;
    gap: 2px;
    margin: 2px 0 var(--sp-1) 18px;
    padding-left: var(--sp-2);
    border-left: 1px solid var(--border);
  }
  .tpl {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 6px var(--sp-2);
    border: 0;
    border-radius: var(--radius-md);
    background: none;
    color: var(--text);
    font-size: var(--fs-compact);
    text-align: start;
    cursor: pointer;
  }
  .tpl:disabled {
    opacity: 0.6;
    cursor: default;
  }
  @media (pointer: fine) {
    .tpl:hover:not(:disabled) {
      background: var(--bg-3);
    }
  }
  .tpl .sub {
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .spin {
    width: 12px;
    height: 12px;
    flex-shrink: 0;
    border: 2px solid var(--border);
    border-top-color: var(--accent);
    border-radius: 50%;
    animation: spin 0.8s linear infinite;
  }
  @keyframes spin {
    to {
      transform: rotate(360deg);
    }
  }

  @media (max-width: 768px), (max-device-width: 599px) and (pointer: coarse), (max-device-height: 599px) and (pointer: coarse) {
    .head-btn,
    .row,
    .tpl {
      min-height: var(--tap-min);
    }
    .x {
      width: var(--tap-min);
      height: var(--tap-min);
    }
    .go {
      opacity: 1;
    }
  }
</style>
