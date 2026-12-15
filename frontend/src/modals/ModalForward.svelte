<script>
  // Pick a destination (any text channel or DM) to forward a message to.
  import Modal from "./Modal.svelte";
  import Icon from "../Icon.svelte";
  import Avatar from "../Avatar.svelte";
  import { S, forwardMessage, jumpToChannel, flash } from "../lib/state.svelte.js";
  import { plainSnippet } from "../lib/snippet.js";
  import { api } from "../lib/api.js";
  import { KIND_PHOTO, KIND_VIDEO } from "../lib/gallery.js";

  // `items`: media picked in a conversation's media panel. Each is opened
  // here and sent again into the destination as a new attachment, since its
  // keys belong to the conversation it came from.
  // `messages`: several picked with Select (SelectBar.svelte), oldest first;
  // each goes on as its own forwarded message, in that order.
  let { message = null, items = null, messages = null, onClose } = $props();
  const what = $derived.by(() => {
    if (messages) return messages.length === 1 ? plainSnippet(messages[0].content || "", 140) || "(message)" : `${messages.length} messages`;
    if (!items) return plainSnippet(message?.content || "", 140) || "(message)";
    const pics = items.filter((it) => it.kind === KIND_PHOTO).length;
    const vids = items.filter((it) => it.kind === KIND_VIDEO).length;
    const files = items.length - pics - vids;
    const n = (k, one, many) => (k ? `${k} ${k === 1 ? one : many}` : "");
    return [n(pics, "photo", "photos"), n(vids, "video", "videos"), n(files, "file", "files")].filter(Boolean).join(", ");
  });
  async function sendItems(dest) {
    for (const it of items) {
      if (it.kind === KIND_PHOTO) {
        const url = await api.fetchAttachment(it.channelId, it.blobId, it.keys, it.subtype);
        await api.sendAttachment(dest, url, it.w || 0, it.h || 0, "", !!it.spoiler, it.name || "", it.desc || "", "", "");
      } else {
        const url = await api.fetchFile(it.channelId, it.blobId, it.keys, it.mime);
        await api.sendFile(dest, url, it.name || "file", "", "", "");
      }
    }
  }

  // How many of `messages` have gone, and how many parts (words, then each
  // picture and file) of the one in flight: a retry after a failure part way
  // carries on from there rather than sending anything twice.
  let sent = 0;
  let part = { done: 0 };
  let sentTo = "";

  let query = $state("");
  let busy = $state(false);

  // Flatten every forwardable destination: text channels in guilds + DMs.
  const destinations = $derived.by(() => {
    const out = [];
    for (const g of S.guilds) {
      if (g.kind === "dm") {
        out.push({
          id: g.channels[0]?.id,
          label: g.name,
          sub: "DM",
          dm: true,
          guild: g,
          // Same face the DM list shows, so the picker rows match it.
          avatar: g.dmPeerAvatar || g.dmFaces?.[0]?.avatar || g.icon || "",
          // A face that is an emoji on a colour, not a picture, is still a face.
          emoji: (g.dmMembers ?? 2) > 2 ? "" : g.dmFaces?.[0]?.emoji || "",
          color: (g.dmMembers ?? 2) > 2 ? "" : g.dmFaces?.[0]?.color || "",
        });
      } else {
        for (const c of g.channels) {
          if (c.type === "voice") continue;
          out.push({ id: c.id, label: `#${c.name}`, sub: g.name, dm: false });
        }
      }
    }
    const q = query.trim().toLowerCase();
    // Drop destinations with no channel id (a channel-less DM) — they can't be
    // forwarded to anyway, and duplicate `undefined` keys crash the {#each}.
    const withId = out.filter((d) => d.id);
    return q
      ? withId.filter((d) => (d.label + " " + d.sub).toLowerCase().includes(q))
      : withId;
  });

  async function send(dest) {
    if (busy || !dest.id) return;
    busy = true;
    try {
      if (items) await sendItems(dest.id);
      else if (messages) {
        if (sentTo !== dest.id) [sent, part, sentTo] = [0, { done: 0 }, dest.id];
        for (; sent < messages.length; sent++, part = { done: 0 }) await forwardMessage(messages[sent], dest.id, part);
      } else {
        if (sentTo !== dest.id) [part, sentTo] = [{ done: 0 }, dest.id];
        await forwardMessage(message, dest.id, part);
      }
      await jumpToChannel(dest.id);
      onClose();
    } catch (err) {
      flash(err);
      busy = false;
    }
  }
</script>

<Modal title={items ? "Forward" : messages?.length > 1 ? "Forward messages" : "Forward message"} {onClose}>
  <div class="snippet">{what}</div>
  <input class="search" bind:value={query} placeholder="Search channels and DMs…" />
  <div class="list scroll-fade">
    {#each destinations as d (d.id)}
      <button class="dest" disabled={busy} onclick={() => send(d)}>
        {#if d.dm}
          <Avatar name={d.label} image={d.avatar || ""} emoji={d.emoji || ""} color={d.color || ""} size={22} />
        {:else}
          <span class="hashicon"><Icon name="hash" size={13} /></span>
        {/if}
        <span class="dest-label">{d.label}</span>
        <span class="muted dest-sub">{d.sub}</span>
      </button>
    {:else}
      <div class="muted none">No matching channel</div>
    {/each}
  </div>
</Modal>

<style>
  .snippet {
    font-size: var(--fs-compact);
    color: var(--text-muted);
    background: var(--bg-0);
    border-left: 3px solid var(--border);
    border-radius: 0 var(--radius-sm) var(--radius-sm) 0;
    padding: 8px 10px;
    max-height: 60px;
    overflow: hidden;
  }
  .search {
    font-size: var(--fs-ui);
  }
  .list {
    display: flex;
    flex-direction: column;
    gap: 2px;
    max-height: 280px;
    overflow-y: auto;
  }
  /* One scroller per sheet — see Modal.svelte. */
  @media (pointer: coarse), (max-width: 768px) {
    .list {
      max-height: none;
      overflow-y: visible;
    }
  }
  .dest {
    display: flex;
    align-items: center;
    gap: 9px;
    background: transparent;
    color: var(--text);
    text-align: left;
    padding: 7px 8px;
    border-radius: var(--radius-sm);
  }
  .dest:hover,
  .dest:active {
    background: var(--bg-3);
  }
  .hashicon {
    width: 22px;
    display: grid;
    place-items: center;
    color: var(--text-muted);
  }
  .dest-label {
    flex: 1;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .dest-sub {
    font-size: var(--fs-compact);
  }
  .none {
    padding: var(--sp-3);
    font-size: var(--fs-ui);
    text-align: center;
  }
</style>
