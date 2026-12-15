<script>
  // Where a phone call's sound goes: Phone (earpiece), Speaker, Headset,
  // Bluetooth — the switch every calling app keeps one tap away.
  //
  // Self-contained on purpose, so a call screen can place it wherever its
  // layout wants: it asks the native layer what exists, shows the live route
  // as one button, and opens a sheet of the routes that are there right now.
  // A headset connecting moves the call by itself (CallAudioPlugin.java); the
  // button follows that too. Renders nothing where there is no native route
  // control (desktop, the web) — no button that pretends.
  //
  //   <AudioRoutePicker class="ctl callbtn lg" size={18} />
  import Icon from "./Icon.svelte";
  import BottomSheet from "./BottomSheet.svelte";
  import { AUDIO_ROUTES, canRouteAudio, currentRoute, setAudioRoute, onRouteChange } from "./lib/devices.js";
  import { haptic } from "./lib/touch.js";
  import { tooltip } from "./lib/tooltip.js";

  let { class: cls = "ctl callbtn lg", size = 18 } = $props();

  const can = canRouteAudio();
  let route = $state("earpiece");
  let available = $state(["earpiece", "speaker"]);
  let names = $state({});
  let open = $state(false);

  async function load() {
    const r = await currentRoute();
    if (!r) return;
    route = r.route;
    available = r.available;
    names = r.names || {};
  }

  $effect(() => {
    if (!can) return;
    load();
    // A headset connected or left and the native side moved the call.
    return onRouteChange((e) => {
      if (e?.route) route = e.route;
      if (e?.available?.length) available = e.available;
      if (e?.names) names = e.names;
    });
  });

  const info = $derived(AUDIO_ROUTES.find((r) => r.id === route) || AUDIO_ROUTES[0]);
  const choices = $derived(AUDIO_ROUTES.filter((r) => available.includes(r.id)));
  const label = (r) => (r.id === "bluetooth" || r.id === "headset") && names[r.id] ? names[r.id] : r.label;

  async function pick(id) {
    open = false;
    if (id === route) return;
    haptic("light");
    // The OS has the last word (a route can vanish between the tap and the
    // switch), so show what took effect rather than what was asked for.
    const got = await setAudioRoute(id);
    if (got) route = got;
    load();
  }

  function toggle() {
    if (!open) load(); // what's connected may have changed since the last look
    open = !open;
  }
</script>

{#if can}
  <button
    class={cls}
    class:on={route !== "earpiece"}
    use:tooltip={{ text: `Audio: ${label(info)}` }}
    aria-label="Audio output: {label(info)}. Change"
    aria-haspopup="dialog"
    aria-expanded={open}
    data-route={route}
    onclick={toggle}
  >
    <Icon name={info.icon} {size} />
  </button>
  {#if open}
    <BottomSheet title="Audio output" onClose={() => (open = false)}>
      <div class="routes" role="radiogroup" aria-label="Audio output">
        {#each choices as r (r.id)}
          <button
            class="route"
            class:active={route === r.id}
            role="radio"
            aria-checked={route === r.id}
            onclick={() => pick(r.id)}
          >
            <Icon name={r.icon} size={18} />
            <span class="name">{label(r)}</span>
            {#if route === r.id}<span class="tick" aria-hidden="true"><Icon name="check" size={13} /></span>{/if}
          </button>
        {/each}
      </div>
    </BottomSheet>
  {/if}
{/if}

<style>
  .routes {
    display: flex;
    flex-direction: column;
    gap: 2px;
    padding: 4px 0 8px;
  }
  .route {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    min-height: 48px;
    padding: 0 14px;
    border: 0;
    border-radius: 10px;
    background: transparent;
    color: var(--text);
    font: inherit;
    text-align: left;
  }
  .route:active,
  .route.active {
    background: var(--bg-hover, rgba(255, 255, 255, 0.06));
  }
  .route .name {
    flex: 1;
  }
  .route .tick {
    color: var(--accent);
    font-weight: 600;
  }
</style>
