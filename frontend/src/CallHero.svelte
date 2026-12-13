<script>
  // The face of a call that is not a room yet, on a phone: calling someone,
  // being called, or waiting for them to come back. One person, large, with a
  // soft pulse while it rings; their name; and one line that says what is
  // happening, with how long it has been. The call screen's controls sit
  // under it (VoicePanel), and an incoming call puts its answer buttons there
  // instead (App.svelte).
  import Avatar from "./Avatar.svelte";

  let {
    name = "",
    image = "",
    emoji = "",
    color = "",
    status = "",
    since = 0, // ms epoch: the line counts up from here when set
    pulse = true,
    sub = "",
  } = $props();

  let now = $state(Date.now());
  $effect(() => {
    if (!since) return;
    now = Date.now();
    const t = setInterval(() => (now = Date.now()), 1000);
    return () => clearInterval(t);
  });
  const elapsed = $derived.by(() => {
    if (!since) return "";
    const s = Math.max(0, Math.floor((now - since) / 1000));
    return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
  });
</script>

<div class="call-hero" class:pulse>
  <div class="ch-face">
    <span class="ch-wave w1" aria-hidden="true"></span>
    <span class="ch-wave w2" aria-hidden="true"></span>
    <Avatar {name} {image} {emoji} {color} size={128} />
  </div>
  <h2 class="ch-name">{name}</h2>
  <p class="ch-status" role="status">
    {status}{#if elapsed}<span class="ch-time">{elapsed}</span>{/if}
  </p>
  {#if sub}<p class="ch-sub">{sub}</p>{/if}
</div>

<style>
  .call-hero {
    display: flex;
    flex: 1;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: var(--sp-2);
    min-height: 0;
    padding: var(--sp-6) var(--sp-5);
    text-align: center;
  }
  .ch-face {
    position: relative;
    display: grid;
    place-items: center;
    margin-bottom: var(--sp-4);
    border-radius: 50%;
    line-height: 0;
  }
  .ch-face > :global(*) {
    grid-area: 1 / 1;
  }
  /* Two soft rings breathing out from the face while it rings: transform and
     opacity only, offset by half a period so one is always on its way. */
  .ch-wave {
    width: 128px;
    height: 128px;
    border-radius: 50%;
    background: radial-gradient(closest-side, transparent 62%, color-mix(in srgb, var(--presence-on) 30%, transparent) 63%, transparent);
    opacity: 0;
    pointer-events: none;
  }
  .pulse .ch-wave {
    animation: ch-wave 2.6s cubic-bezier(0.2, 0.6, 0.35, 1) infinite;
  }
  .pulse .w2 {
    animation-delay: 1.3s;
  }
  @keyframes ch-wave {
    0% {
      opacity: 0.9;
      transform: scale(1);
    }
    100% {
      opacity: 0;
      transform: scale(1.9);
    }
  }
  .ch-name {
    margin: 0;
    overflow: hidden;
    max-width: 100%;
    color: var(--text);
    font-size: var(--fs-headline);
    font-weight: 650;
    letter-spacing: -0.01em;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .ch-status {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
    margin: 0;
    color: var(--text-muted);
    font-size: var(--fs-body);
  }
  .ch-time {
    color: var(--text-faint);
    font-variant-numeric: tabular-nums;
  }
  .ch-sub {
    margin: 0;
    color: var(--text-faint);
    font-size: var(--fs-compact);
  }
  :global(:root[data-motion="reduced"]) .ch-wave {
    animation: none;
    opacity: 0;
  }
</style>
