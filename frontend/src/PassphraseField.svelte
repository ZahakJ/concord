<script>
  // A passphrase input with a show/hide toggle.
  //
  // Worth having on every one of these fields, not just the unlock: a Concord
  // passphrase is long, typed blind, and unrecoverable — there's no reset link
  // behind it. Being able to check what you typed before committing to it is
  // the difference between a typo you catch and an account you can't open.
  //
  // The toggle is a button, not a checkbox, so it never lands in the tab order
  // between the field and the submit button.
  import Icon from "./Icon.svelte";
  import { strength } from "./lib/passphrase.js";
  import { focusOnMount } from "./lib/focus.js";

  let {
    value = $bindable(""),
    placeholder = "Passphrase",
    // The field's name for assistive tech. Defaults to the placeholder; a form
    // with a visible label above the field passes the label and no placeholder,
    // so the box does not say the same word twice.
    label = undefined,
    autofocus = false,
    autocomplete = "current-password",
    onkeydown = undefined,
    // The last attempt with this field's contents failed. Marked for assistive
    // tech as well as painted: a red sentence under the card said nothing at
    // all about WHICH field a screen-reader user had to go back to.
    invalid = false,
    // Show the strength readout. Opt-in, and set only on the fields that CHOOSE
    // a passphrase — never on an unlock (where it would be scoring a
    // passphrase the person already has and cannot change from there) and never
    // on a Confirm field (where it would score the same string twice).
    //
    // It gates nothing. There is deliberately no minimum length anywhere in
    // this app: one imposed now could not be applied to the accounts that
    // already exist, and refusing to open an account whose passphrase the owner
    // chose last year is a worse outcome than a weak passphrase.
    meter = false,
  } = $props();

  const score = $derived(meter ? strength(value) : null);

  let shown = $state(false);
  let input = $state(null);

  function toggle() {
    // Keep the caret where it was: swapping the type moves focus off the field
    // in some engines, which is a jarring way to lose your place mid-passphrase.
    const pos = input?.selectionStart ?? null;
    shown = !shown;
    requestAnimationFrame(() => {
      input?.focus();
      if (pos !== null) input?.setSelectionRange?.(pos, pos);
    });
  }
</script>

<div class="wrap">
  <!-- The attribute AND the action. `autofocus` is dead as a browser feature
       here (it is honoured at parse time only) but Modal.svelte reads it as the
       marker for "this is the field the dialog opens on", so it stays; the
       action is what actually moves the caret. -->
  <!-- svelte-ignore a11y_autofocus -->
  <input
    bind:this={input}
    type={shown ? "text" : "password"}
    placeholder={label === undefined ? placeholder : placeholder || undefined}
    aria-label={label ?? placeholder}
    {autofocus}
    use:focusOnMount={{ skip: !autofocus }}
    {autocomplete}
    {onkeydown}
    aria-invalid={invalid ? "true" : undefined}
    bind:value
  />
  <button
    type="button"
    class="peek"
    onclick={toggle}
    aria-pressed={shown}
    aria-label={shown ? "Hide passphrase" : "Show passphrase"}
    title={shown ? "Hide passphrase" : "Show passphrase"}
    tabindex="-1"
  >
    <Icon name={shown ? "eyeOff" : "eye"} size={16} />
  </button>
</div>
{#if score?.label}
  <div class="strength" data-level={score.level}>
    <div class="bar" aria-hidden="true"><span style:transform="scaleX({score.percent / 100})"></span></div>
    <!-- Spoken as well as drawn, and politely: it changes on every keystroke,
         so an assertive region would interrupt the typing it is describing. -->
    <span class="slabel" role="status" aria-live="polite">{score.label}</span>
  </div>
{/if}

<style>
  .wrap {
    position: relative;
    display: flex;
  }
  .wrap input {
    width: 100%;
    /* Room for the button, so a long passphrase never slides under it. */
    padding-right: 40px;
  }
  .wrap input[aria-invalid] {
    box-shadow: inset 0 0 0 1.5px var(--danger);
  }
  /* A refused passphrase gives the field a short shake (transform only) as
     well as the red edge and the sentence under it. Reduced motion lands on
     the still frame. */
  .wrap:has(> input[aria-invalid]) {
    animation: pf-shake var(--dur-stage) var(--ease-out);
  }
  @keyframes pf-shake {
    20% {
      transform: translateX(-6px);
    }
    45% {
      transform: translateX(5px);
    }
    70% {
      transform: translateX(-3px);
    }
    90% {
      transform: translateX(1px);
    }
  }
  .wrap input[aria-invalid]:focus {
    box-shadow: inset 0 0 0 2px var(--danger);
  }
  .peek {
    position: absolute;
    top: 0;
    right: 0;
    bottom: 0;
    width: 38px;
    display: grid;
    place-items: center;
    padding: 0;
    background: transparent;
    border: none;
    color: var(--text-faint);
    transition: color var(--dur-quick) ease;
  }
  @media (pointer: fine) {
    .peek:hover {
      color: var(--text);
    }
  }
  .peek:active {
    color: var(--text);
  }
  /* A passphrase you can't re-read is a passphrase you can't recover from a
     typo in, so this toggle carries real weight on the one screen a phone user
     may never get past. It stretches to the field's height already; the width
     was 38px, just under the target. */
  @media (max-width: 768px), (max-device-width: 599px) and (pointer: coarse), (max-device-height: 599px) and (pointer: coarse) {
    .peek {
      width: 46px;
    }
    .wrap input {
      padding-right: 48px;
    }
  }
  .peek[aria-pressed="true"] {
    color: var(--accent-hover);
  }
  /* The field owns the focus ring; the button inside it shouldn't draw a
     second one on top. */
  .peek:focus-visible {
    outline: none;
    color: var(--accent-hover);
  }
  :global(:root[data-motion="reduced"]) .peek {
    transition: none;
  }
  :global(:root[data-motion="reduced"]) .strength .bar span {
    transition: none;
  }
  /* ---- strength readout ----
     A bar and a sentence. The sentence is the part that does the work: "Fair"
     on its own is a grade, and a grade invites arguing with it, whereas
     "fine unless someone is really trying" says what it actually means. */
  /* Bar over sentence, both the field's full width. Side by side, the label
     took most of a 270px field and wrapped, right-aligned, far from a bar
     squeezed to a 30px dash. */
  .strength {
    display: flex;
    flex-direction: column;
    align-items: stretch;
    gap: var(--sp-1);
    margin-top: 6px;
  }
  .bar {
    height: 4px;
    border-radius: 999px;
    /* A visible track, so the bar reads as "this far out of full". bg-3 was
       the card's own ground on the login screen: no track at all. */
    background: color-mix(in srgb, var(--text-muted) 22%, transparent);
    overflow: hidden;
  }
  /* Filled by scaleX, not width: a meter that moves on every keystroke
     should not lay the card out again each time. */
  .bar span {
    display: block;
    height: 100%;
    background: var(--danger);
    transform-origin: left center;
    transition:
      transform var(--dur-calm) var(--ease-out),
      background var(--dur-calm) ease;
  }
  .bar span:dir(rtl) {
    transform-origin: right center;
  }
  .slabel {
    font-size: var(--fs-tiny);
    color: var(--text-muted);
    text-align: start;
  }
  /* Tokens, so the six light packs get a readable bar without their own rules;
     --warn is the same amber the mention accent uses, and --ok the same green
     as every other "this is fine" in the app. */
  .strength[data-level="2"] .bar span {
    background: var(--warn);
  }
  .strength[data-level="3"] .bar span,
  .strength[data-level="4"] .bar span {
    background: var(--ok);
  }
  .strength[data-level="3"] .slabel,
  .strength[data-level="4"] .slabel {
    color: var(--ok-text);
  }
</style>
