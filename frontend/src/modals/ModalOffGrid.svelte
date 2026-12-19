<script>
  // Settings → Off-grid links: a guild's messages carried on a USB stick or
  // any file when there is no internet.
  //
  // Every link is off until switched on here. What a file holds is each
  // message's end-to-end ciphertext sealed again under the guild's current
  // key, so a lost stick gives its finder nothing to read and nothing to
  // recognise.
  import RailShell from "./RailShell.svelte";
  import SettingGroup from "./SettingGroup.svelte";
  import SettingRow from "./SettingRow.svelte";
  import { flash } from "../lib/state.svelte.js";
  import { api } from "../lib/api.js";
  import { statusLine, strandedLine, usable } from "../lib/offgrid.js";

  let { onClose } = $props();

  let view = $state({ links: [], stranded: [] });
  let fileInput = $state();

  async function refresh() {
    try {
      view = await api.offGrid();
    } catch (err) {
      flash(err);
    }
  }
  refresh();
  const timer = setInterval(refresh, 3000);
  $effect(() => () => clearInterval(timer));

  async function act(fn) {
    try {
      await fn();
    } catch (err) {
      flash(err);
    }
    await refresh();
  }

  async function saveFile(l) {
    await act(async () => {
      const b64 = await api.exportLink(l.name);
      if (!b64) return;
      const a = document.createElement("a");
      a.href = "data:application/octet-stream;base64," + b64;
      a.download = `concord-${new Date().toISOString().slice(0, 10)}.bundles`;
      a.click();
      flash("Saved. Carry the file to the other device and import it there.", "success");
    });
  }

  async function importFile(e) {
    const f = e.target.files?.[0];
    e.target.value = "";
    if (!f) return;
    const bytes = new Uint8Array(await f.arrayBuffer());
    let bin = "";
    for (let i = 0; i < bytes.length; i += 0x8000) bin += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
    await act(async () => {
      const n = await api.importLinkPack(btoa(bin));
      flash(`Read ${n} sealed message${n === 1 ? "" : "s"}`, "success");
    });
  }
</script>

<RailShell title="Off-grid links" here="offgrid" {onClose}>
  <SettingGroup
    label="Links"
    info="Guild channel messages and membership changes only; direct messages, attachments and invitations wait for the internet. A file holds each message sealed twice, under the guild's end-to-end encryption and under a key only members at its current membership hold, so whoever finds a lost stick can neither read it nor tell which guild it is for. Anyone who sees the file can still tell how many messages it holds and on what day they were written."
  >
    {#each view.links as l (l.name)}
      <SettingRow
        icon="drive"
        title={l.label}
        sub={statusLine(l)}
        checked={l.enabled}
        disabled={!usable(l)}
        onclick={() => act(() => api.setLinkEnabled(l.name, !l.enabled))}
      />
      {#if l.name === "file" && l.enabled}
        {#if l.queued > 0}
          <SettingRow icon="download" title="Save {l.queued} waiting as a file" onclick={() => saveFile(l)} />
        {/if}
        <SettingRow icon="folderOpen" title="Read a file" sub="Messages someone carried to you" onclick={() => fileInput.click()} />
      {/if}
    {/each}
  </SettingGroup>

  {#if view.stranded?.length}
    <SettingGroup label="Behind" info="A message arrived from a member who has not yet taken the latest change of membership. The change they need goes out again with your next saved file.">
      {#each view.stranded as s (s.guildId)}
        <SettingRow icon="alert" title={s.name} sub={strandedLine(s)} />
      {/each}
    </SettingGroup>
  {/if}
  <input type="file" accept=".bundles" hidden bind:this={fileInput} onchange={importFile} />
</RailShell>
