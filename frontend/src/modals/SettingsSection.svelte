<script>
  // A section of a settings page: a heading, an optional one-line description,
  // and its rows on one card.
  //
  // This is the app-settings successor to SettingGroup, and a drop-in for it
  // (same `label`, `info`, `note`). The difference is the card: a page of
  // fifteen rows separated only by hairlines read as one long list, and the
  // group headings were the only thing saying where one subject ended. A card
  // per subject makes the page scan as five things instead of fifteen.
  //
  //   label  the heading, sentence case
  //   desc   one plain sentence under the heading, printed (use sparingly)
  //   info   the long version, behind an ⓘ beside the heading
  //   note   a line under the card, for what must be read after the rows
  //   tone   "danger" for the destructive actions at the foot of a page:
  //          red heading, red-edged card, always last, always confirmed
  //
  // SettingRow, forms and notes all sit on the card as they are; the card owns
  // the side padding and the rows bleed their hover to its edges.
  import InfoDot from "./InfoDot.svelte";
  let { label = "", desc = "", note = "", info = "", tone = "", children } = $props();
</script>

<section class="grp set-sec" class:danger={tone === "danger"}>
  {#if label}
    <div class="sec-head">
      <div class="sec-label">
        {label}{#if info}<InfoDot text={info} label="About {label}" />{/if}
      </div>
      {#if desc}<p class="sec-desc">{desc}</p>{/if}
    </div>
  {/if}
  <div class="card">{@render children()}</div>
  {#if note}<p class="note">{note}</p>{/if}
</section>

<style>
  .grp {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    text-align: start;
    margin-top: var(--sp-5);
  }
  .grp:first-child,
  :global(.sheet-top) + .grp,
  :global(.page-lead) + .grp {
    margin-top: 0;
  }
  .sec-head {
    display: flex;
    flex-direction: column;
    gap: 2px;
    padding: 0 var(--sp-1);
  }
  .sec-label {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    font-size: var(--fs-small);
    font-weight: 600;
    letter-spacing: 0.02em;
    color: var(--text-muted);
  }
  .sec-desc {
    margin: 0;
    font-size: var(--fs-compact);
    line-height: 1.45;
    color: var(--text-muted);
  }

  /* The card: a step up from the pane, one hairline, the large corner. */
  .card {
    display: flex;
    flex-direction: column;
    padding: 0 var(--sp-4);
    background: color-mix(in srgb, var(--bg-3) 50%, var(--bg-elevated));
    border: 1px solid var(--hairline);
    border-radius: var(--radius-lg);
  }
  /* Rows reach the card's edges so their hover fill and their hairlines do;
     the text stays on the card's inner line. */
  .card > :global(.row) {
    width: auto;
    margin-inline: calc(-1 * var(--sp-4));
    padding-inline: var(--sp-4);
    min-height: 56px;
  }
  .card > :global(.row:first-child) {
    border-top-left-radius: calc(var(--radius-lg) - 1px);
    border-top-right-radius: calc(var(--radius-lg) - 1px);
  }
  .card > :global(.row:last-child) {
    border-bottom-left-radius: calc(var(--radius-lg) - 1px);
    border-bottom-right-radius: calc(var(--radius-lg) - 1px);
  }
  @media (pointer: fine) {
    .card > :global(button.row:hover:not(:disabled)) {
      box-shadow: none;
    }
  }
  /* Anything that is not a row (an inline form, a word grid, a caution)
     keeps clear of the card's top and bottom edge. */
  .card > :global(:not(.row):first-child) {
    margin-top: var(--sp-3);
    border-top: 0;
  }
  .card > :global(:not(.row):last-child) {
    margin-bottom: var(--sp-3);
  }

  .note {
    margin: 0;
    padding: 0 var(--sp-1);
    font-size: var(--fs-compact);
    line-height: 1.5;
    color: var(--text-muted);
  }

  /* Danger: separated by air above, named in red, edged in red. Nothing in it
     acts without a confirmation of its own. */
  .grp.danger {
    margin-top: var(--sp-6);
  }
  .grp.danger .sec-label {
    color: var(--danger-text);
  }
  .grp.danger .card {
    background: color-mix(in srgb, var(--danger) 4%, var(--bg-elevated));
    border-color: color-mix(in srgb, var(--danger) 30%, var(--hairline));
  }
  .grp.danger .card > :global(.row + .row) {
    border-top-color: color-mix(in srgb, var(--danger) 16%, var(--hairline));
  }

  @media (max-width: 768px) {
    .card > :global(.row) {
      min-height: 56px;
    }
  }
</style>
