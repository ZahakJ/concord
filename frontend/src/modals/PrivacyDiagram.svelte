<script>
  // The picture at the top of Privacy & safety: where a message goes, drawn,
  // so the switches under it read as exceptions to a rule you have just seen
  // rather than fifteen unrelated toggles. The rule (PRIVACY.md, "The model in
  // one paragraph"): messages go device to device, sealed end to end; a
  // rendezvous helps peers find each other and sees addresses, never words.
  import Icon from "../Icon.svelte";
</script>

<figure class="pd" aria-labelledby="pd-cap">
  <div class="art" aria-hidden="true">
    <div class="node you">
      <span class="dev"><Icon name="screen" size={18} /></span>
      <span class="lbl">You</span>
    </div>
    <div class="wire">
      <svg viewBox="0 0 200 24" preserveAspectRatio="none">
        <line x1="0" y1="12" x2="200" y2="12" />
      </svg>
      <span class="seal"><Icon name="lock" size={12} /> sealed end to end</span>
    </div>
    <div class="node them">
      <span class="dev"><Icon name="phone" size={18} /></span>
      <span class="lbl">Them</span>
    </div>
    <div class="rdv">
      <span class="tick"></span>
      <span class="rdv-chip"><Icon name="globe" size={12} /> Rendezvous sees addresses, never words</span>
    </div>
  </div>
  <figcaption id="pd-cap">
    Messages travel from your device to theirs, encrypted so only the people in the conversation can read
    them. No server keeps a copy. The switches below are the few things that do leave this device, and each
    one says who learns what.
  </figcaption>
</figure>

<style>
  .pd {
    margin: 0;
    padding: var(--sp-4) var(--sp-5) var(--sp-4);
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
    border: 1px solid var(--hairline);
    border-radius: var(--radius-lg);
    background:
      radial-gradient(80% 120% at 50% 0%, color-mix(in srgb, #2f86eb 12%, transparent), transparent 70%),
      color-mix(in srgb, var(--bg-3) 30%, var(--bg-elevated));
  }
  .art {
    display: grid;
    grid-template-columns: auto minmax(0, 1fr) auto;
    grid-template-rows: auto auto;
    align-items: center;
    column-gap: var(--sp-3);
    row-gap: var(--sp-2);
  }
  .node {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--sp-1);
  }
  .dev {
    display: grid;
    place-items: center;
    width: 40px;
    height: 40px;
    border-radius: var(--radius-md);
    background: var(--bg-elevated);
    border: 1px solid var(--border);
    color: var(--text);
    box-shadow: 0 4px 12px -6px color-mix(in srgb, #000 30%, transparent);
  }
  .lbl {
    font-size: var(--fs-tiny);
    font-weight: 600;
    color: var(--text-muted);
  }
  .wire {
    position: relative;
    display: grid;
    place-items: center;
    height: 24px;
    margin-bottom: 18px;
  }
  .wire svg {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
    overflow: visible;
  }
  .wire line {
    stroke: color-mix(in srgb, #2f86eb 70%, var(--text));
    stroke-width: 2;
    stroke-linecap: round;
    stroke-dasharray: 1 7;
    vector-effect: non-scaling-stroke;
  }
  .seal {
    position: relative;
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 3px 10px;
    border-radius: 999px;
    background: linear-gradient(160deg, color-mix(in srgb, #2f86eb 78%, #fff), #2f86eb);
    color: #fff;
    font-size: var(--fs-tiny);
    font-weight: 650;
    white-space: nowrap;
    box-shadow: 0 4px 14px -6px #2f86eb;
  }
  .rdv {
    grid-column: 1 / -1;
    display: flex;
    flex-direction: column;
    align-items: center;
    margin-top: -8px;
  }
  .tick {
    width: 0;
    height: 12px;
    border-left: 1.5px dashed var(--text-faint);
  }
  .rdv-chip {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 3px 10px;
    border-radius: 999px;
    border: 1px dashed var(--border);
    color: var(--text-muted);
    font-size: var(--fs-tiny);
    text-align: center;
  }
  figcaption {
    font-size: var(--fs-compact);
    line-height: 1.5;
    color: var(--text-muted);
    text-align: center;
    max-width: 60ch;
    margin: 0 auto;
  }
  @media (max-width: 768px) {
    .pd {
      padding: var(--sp-4) var(--sp-3);
    }
    figcaption {
      text-align: start;
    }
  }
</style>
