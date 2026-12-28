<script>
  // The Concord mark (lib/brandmark.js is its one source). Every screen that
  // shows the app's own mark draws it through here.
  import { markSVG } from "./lib/brandmark.js";
  let { size = 44, cls = "" } = $props();
  // A gradient id per instance: two marks on one page (the phone brand and
  // the desktop hero) must not share one, or hiding one blanks the other.
  const id = `cm-${Math.random().toString(36).slice(2, 9)}`;
  const svg = $derived(markSVG({ size, id, attrs: `class="mark ${cls}" aria-hidden="true"` }));
</script>

{@html svg}
