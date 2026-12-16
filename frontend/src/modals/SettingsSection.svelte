<script>
  // A section of a settings page: a heading, an optional one-line description,
  // and its rows, flat on the page.
  //
  // A drop-in for SettingGroup (same `label`, `info`, `note`). It once drew a
  // card per section; a page of cards inside the dialog's own card was boxes
  // in a box. Now a section is told from the next by its heading and the air
  // above it, and its rows by a hairline: a grouped list. lib/flat.test.mjs
  // keeps the card from coming back.
  //
  //   label  the heading, sentence case
  //   desc   one plain sentence under the heading, printed (use sparingly)
  //   info   the long version, behind an ⓘ beside the heading
  //   note   a line under the card, for what must be read after the rows
  //   tone   "danger" for the destructive actions at the foot of a page:
  //          red heading, always last, always confirmed
  //
  // SettingRow, forms and notes all sit in it as they are. The inner element
  // keeps the class `card` because pages and specs address it by that name.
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
    padding-bottom: var(--sp-1);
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

  /* The rows: no fill, no edge, no corner. */
  .card {
    display: flex;
    flex-direction: column;
  }
  .card > :global(.row) {
    min-height: 56px;
  }
  /* Anything that is not a row (an inline form, a word grid, a caution)
     keeps clear of the heading and of what follows. */
  .card > :global(:not(.row):first-child) {
    margin-top: var(--sp-2);
    border-top: 0;
  }
  .card > :global(:not(.row):last-child) {
    margin-bottom: var(--sp-1);
  }

  .note {
    margin: var(--sp-1) 0 0;
    font-size: var(--fs-compact);
    line-height: 1.5;
    color: var(--text-muted);
  }

  /* Danger: separated by air above and named in red. Nothing in it acts
     without a confirmation of its own. */
  .grp.danger .sec-label {
    color: var(--danger-text);
  }
</style>
