<script>
  // The call, put away, on a phone: one slim pill that says who and how long,
  // and opens the call again when tapped. Nothing else. It replaces a strip
  // of four cramped buttons that a tap on the label also landed on; mute and
  // hang-up are one tap away on the call screen, at full size, where a thumb
  // can find them without aiming.
  //
  // The faces are the people in the call (or, while it rings, the person
  // being called), wearing the same speaking ring as everywhere else.
  import Avatar from "./Avatar.svelte";
  import Icon from "./Icon.svelte";
  import { speakLevel, ANY } from "./lib/speaklevel.js";
  import { S, faceFor, callHealth, voiceMembersFor, openCallStage } from "./lib/state.svelte.js";
  import { callClock } from "./lib/calltimer.svelte.js";
  import { haptic } from "./lib/touch.js";

  let { label = "", onReturn = null } = $props();

  const health = $derived(callHealth());
  const clock = $derived(callClock());
  const callGuild = $derived(S.voice ? S.guilds.find((g) => g.channels?.some((c) => c.id === S.voice.channelId)) : null);
  const others = $derived(S.voice ? voiceMembersFor(S.voice.channelId).filter((m) => !m.self) : []);
  // While nobody else is here, a DM shows who it is calling.
  const faces = $derived.by(() => {
    if (others.length)
      return others.slice(0, 3).map((m) => {
        // faceFor, not the open guild's roster: the pill is on screen over any
        // chat, most of them ones the people in the call are not members of.
        const f = faceFor(m.fingerprint);
        return { key: m.peerId, name: f.name, image: f.image, emoji: f.emoji, color: f.color, speaking: m.speaking };
      });
    if (callGuild?.kind === "dm" && callGuild.dmPeer) {
      const f = faceFor(callGuild.dmPeer, callGuild.name);
      return [{ key: "", name: callGuild.name, image: callGuild.dmPeerAvatar || f.image, emoji: f.emoji, color: f.color, speaking: false }];
    }
    return [];
  });
  const status = $derived(health.state === "connected" ? clock || "Connected" : health.label);
  const muted = $derived(S.deafened ? "deafened" : S.muted ? "muted" : "");

  function open() {
    haptic("light");
    (onReturn || openCallStage)();
  }
</script>

<button
  class="call-pill"
  class:trouble={health.state === "failed" || health.state === "reconnecting"}
  class:pending={!health.live && health.state !== "failed" && health.state !== "reconnecting"}
  onclick={open}
  aria-label="Open the call: {label || 'call'}, {status}"
>
  {#if faces.length}
    <span class="cp-faces" aria-hidden="true">
      {#each faces as f (f.key || f.name)}
        <span class="cp-face speak-ring" class:speaking={f.speaking} use:speakLevel={f.key}>
          <Avatar name={f.name} image={f.image} emoji={f.emoji} color={f.color} size={26} />
        </span>
      {/each}
    </span>
  {:else}
    <span class="cp-live" aria-hidden="true"></span>
  {/if}
  <span class="cp-text">
    <span class="cp-name">{label || "Call"}</span>
    <span class="cp-status">{status}</span>
    {#if health.live}
      <!-- The call's pulse: three bars following the loudest voice in it. -->
      <span class="cp-meter" use:speakLevel={ANY} aria-hidden="true"><i></i><i></i><i></i></span>
    {/if}
  </span>
  {#if muted}
    <span class="cp-muted" role="img" aria-label={muted === "deafened" ? "You are deafened" : "You are muted"}>
      <Icon name={muted === "deafened" ? "deafened" : "micOff"} size={14} />
    </span>
  {/if}
  <span class="cp-open" aria-hidden="true"><Icon name="chevron" size={14} /></span>
</button>

<style>
  .call-pill {
    --tint: var(--presence-on);
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    width: 100%;
    min-height: 48px;
    padding: var(--sp-1) var(--sp-3) var(--sp-1) var(--sp-3);
    border-radius: var(--radius-pill);
    border: 1px solid color-mix(in srgb, var(--tint) 34%, var(--border));
    background:
      linear-gradient(color-mix(in srgb, var(--tint) 13%, transparent), color-mix(in srgb, var(--tint) 13%, transparent)),
      var(--bg-2);
    box-shadow: var(--shadow-pop);
    color: var(--text);
    text-align: left;
    -webkit-tap-highlight-color: transparent;
    transition: transform var(--dur-quick) ease;
  }
  .call-pill:active {
    transform: scale(0.98);
  }
  .call-pill.pending {
    --tint: var(--text-muted);
  }
  .call-pill.trouble {
    --tint: var(--warn);
  }
  .cp-faces {
    display: flex;
    flex-shrink: 0;
    padding: 0 var(--sp-1);
  }
  .cp-face {
    --ring-gap: 2px;
    display: inline-grid;
    margin: var(--sp-1) 0;
    line-height: 0;
  }
  .cp-face + .cp-face {
    margin-left: -6px;
  }
  .cp-live {
    flex-shrink: 0;
    width: 10px;
    height: 10px;
    margin-left: var(--sp-2);
    border-radius: 50%;
    background: var(--tint);
  }
  .cp-text {
    display: flex;
    flex: 1;
    min-width: 0;
    align-items: baseline;
    gap: var(--sp-2);
  }
  .cp-name {
    overflow: hidden;
    font-size: var(--fs-body);
    font-weight: 600;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .cp-status {
    flex-shrink: 0;
    color: color-mix(in srgb, var(--tint) 70%, var(--text));
    font-size: var(--fs-compact);
    font-variant-numeric: tabular-nums;
  }
  .call-pill.pending .cp-status {
    color: var(--text-muted);
  }
  .cp-meter {
    --lvl: 0;
    display: inline-flex;
    align-items: center;
    gap: 2px;
    height: 12px;
    align-self: center;
  }
  .cp-meter i {
    width: 3px;
    height: 12px;
    border-radius: 2px;
    background: color-mix(in srgb, var(--tint) 80%, var(--text));
    transform: scaleY(calc(var(--rest) + (1 - var(--rest)) * var(--lvl) * var(--k)));
    transform-origin: center;
    will-change: transform;
  }
  /* At rest a small equalizer, not three dots; each bar rises its own way. */
  .cp-meter i:nth-child(1) {
    --k: 0.75;
    --rest: 0.45;
  }
  .cp-meter i:nth-child(2) {
    --k: 1;
    --rest: 0.75;
  }
  .cp-meter i:nth-child(3) {
    --k: 0.6;
    --rest: 0.35;
  }
  :global(:root[data-motion="reduced"]) .cp-meter i {
    transform: scaleY(var(--rest));
  }
  .cp-muted {
    display: grid;
    place-items: center;
    flex-shrink: 0;
    width: 26px;
    height: 26px;
    border-radius: 50%;
    background: color-mix(in srgb, var(--danger) 16%, transparent);
    color: var(--danger);
  }
  .cp-open {
    display: grid;
    flex-shrink: 0;
    color: var(--text-muted);
    transform: rotate(-90deg); /* points up: the call is above, folded away */
  }
  :global(:root[data-motion="reduced"]) .call-pill:active {
    transform: none;
  }
</style>
