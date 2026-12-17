<script>
  // Message requests: people you have no relationship with who want to DM you.
  // Nothing here has been joined — the backend is holding their invite code
  // un-redeemed (internal/app/request.go), which is why the row can show who
  // knocked but not what they said: reading it would mean joining their group,
  // and joining is what hands them your profile, presence and mailbox key.
  import EmptyState from "../EmptyState.svelte";
  import RailShell from "./RailShell.svelte";
  import Icon from "../Icon.svelte";
  import Avatar from "../Avatar.svelte";
  import { S, flash, acceptRequest, declineRequest, acceptContact, declineContact, nameFor } from "../lib/state.svelte.js";

  let { onClose } = $props();
  let busy = $state("");

  const label = (r) => r.fromName || nameFor(r.from) || r.from.slice(0, 9);

  // A request carries only a self-asserted name — never an image (we haven't
  // joined their group, so there's nothing else to know). But if we've already
  // LEARNED this person's profile elsewhere (a shared guild, a past session),
  // show that locally-known face instead of an initials disc. Never rendered
  // from anything the request itself supplied.
  const face = (r) => S.contacts.find((c) => c.fingerprint === r.from);

  async function accept(r) {
    busy = r.from;
    try {
      await acceptRequest(r.from);
      flash(`Opened your conversation with ${label(r)}`, "success");
    } catch (err) {
      flash(err);
    } finally {
      busy = "";
    }
  }

  // Contact requests (docs/CONTACT-LINKS.md): someone used one of your
  // contact links. The name is the one they gave themselves; the safety
  // number is the only thing that says who they are.
  let openNote = $state("");
  async function acceptC(r) {
    busy = r.nonce;
    try {
      await acceptContact(r.nonce);
      flash(`Accepted. The conversation opens when ${r.name || "they"} next come online.`, "success");
    } catch (err) {
      flash(err);
    } finally {
      busy = "";
    }
  }
  async function declineC(r, block) {
    busy = r.nonce;
    try {
      await declineContact(r.nonce, block);
      flash(block ? "Blocked" : "Request deleted", "success");
    } catch (err) {
      flash(err);
    } finally {
      busy = "";
    }
  }

  async function decline(r, block) {
    busy = r.from;
    try {
      await declineRequest(r.from, block);
      flash(block ? `Blocked ${label(r)}` : "Request deleted", "success");
    } catch (err) {
      flash(err);
    } finally {
      busy = "";
    }
  }
</script>

<RailShell title="Message requests" {onClose}>
  {#if S.contactRequests.length}
    <section class="contacts" aria-label="Contact requests">
      <h4 class="ch">Through your contact link</h4>
      {#each S.contactRequests as r (r.nonce)}
        <div class="crow" data-testid="contact-request">
          <Avatar
            name={r.name || r.from}
            image={face(r)?.avatar || ""}
            emoji={face(r)?.emoji || ""}
            color={face(r)?.color || ""}
            size={40}
          />
          <div class="cbody">
            <div class="cwho">
              <span class="cname">{r.name || "No name given"}</span>
              <span class="cself">the name they gave themselves{r.nameClash ? ", and the same as someone you know" : ""}</span>
            </div>
            <span class="cfpr" title="Safety number">{r.from}</span>
            {#if r.label}<span class="cvia">{r.label}</span>{/if}
            {#if r.note}
              {#if openNote === r.nonce}
                <p class="cnote">{r.note}</p>
              {:else}
                <button class="link cshow" onclick={() => (openNote = r.nonce)}>Show their note</button>
              {/if}
            {/if}
            <div class="cacts">
              <button class="link neutral" disabled={busy === r.nonce} onclick={() => declineC(r, false)}>Delete</button>
              <button class="link danger" disabled={busy === r.nonce} onclick={() => declineC(r, true)}>Block</button>
              <button class="primary" disabled={busy === r.nonce} onclick={() => acceptC(r)}>Accept</button>
            </div>
          </div>
        </div>
      {/each}
    </section>
  {/if}
  {#if S.requests.length === 0 && S.contactRequests.length}
    <!-- Only contact requests: nothing more to say. -->
  {:else if S.requests.length === 0}
    <EmptyState
      compact
      icon="user"
      headline="No requests"
      sub="When someone you don't share a guild with wants to talk, their request waits here until you accept it."
    />
  {:else}
    <p class="muted tiny intro">
      They haven't reached you yet — Concord is holding the invitation, not the conversation. Until
      you accept, they can't see your profile, whether you're online, or anything else. Deleting is
      silent: they're never told.
    </p>
    <div class="list">
      {#each S.requests as r (r.from)}
        <div class="row">
          <Avatar
            name={label(r)}
            image={face(r)?.avatar || ""}
            emoji={face(r)?.emoji || ""}
            color={face(r)?.color || ""}
            size={32}
          />
          <span class="who">
            <strong>{label(r)}</strong>
            <span class="tiny muted mono">{r.from.slice(0, 12)}…</span>
          </span>
          <div class="acts">
            <button
              class="ghost"
              disabled={busy === r.from}
              title="Delete without telling them"
              onclick={() => decline(r, false)}>Delete</button
            >
            <button
              class="ghost danger"
              disabled={busy === r.from}
              title="Delete and stop them contacting you again"
              onclick={() => decline(r, true)}>Block</button
            >
            <button class="primary" disabled={busy === r.from} onclick={() => accept(r)}>
              <Icon name="check" size={13} /> Accept
            </button>
          </div>
        </div>
      {/each}
    </div>
  {/if}
</RailShell>

<style>
  .contacts {
    margin-bottom: var(--sp-5);
  }
  .ch {
    margin: 0 0 var(--sp-1);
    font-size: var(--fs-compact);
    font-weight: 600;
    color: var(--text-muted);
  }
  .crow {
    display: flex;
    align-items: flex-start;
    gap: var(--sp-3);
    padding: var(--sp-4) 0;
    border-top: 1px solid var(--border);
  }
  .cbody {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .cwho {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 2px var(--sp-2);
  }
  .cname {
    font-size: var(--fs-ui);
    font-weight: 650;
  }
  .cself,
  .cvia {
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .cself {
    font-style: italic;
  }
  .cfpr {
    font-family: var(--mono-font);
    font-size: var(--fs-small);
    color: var(--text-muted);
    overflow-wrap: anywhere;
  }
  .cnote {
    margin: 2px 0 0;
    font-size: var(--fs-ui);
    line-height: 1.5;
    white-space: pre-wrap;
    overflow-wrap: anywhere;
  }
  .cshow {
    align-self: flex-start;
    font-size: var(--fs-small);
  }
  .cacts {
    display: flex;
    justify-content: flex-end;
    align-items: center;
    gap: var(--sp-5);
    margin-top: var(--sp-2);
  }
  .cacts .neutral {
    color: var(--text-muted);
  }
  .cacts .neutral:hover {
    color: var(--text);
  }
  .cacts .danger {
    color: var(--danger);
  }
  .empty {
    font-size: var(--fs-ui);
    line-height: 1.5;
    margin: 0;
  }
  .intro {
    font-size: var(--fs-small);
    line-height: 1.5;
    margin: 0 0 10px;
  }
  .list {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .row {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 8px 10px;
    background: var(--bg-1);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    flex-wrap: wrap;
  }
  .who {
    display: flex;
    flex-direction: column;
    min-width: 0;
    flex: 1;
  }
  .who strong {
    font-size: var(--fs-ui);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  /* The fingerprint is one unbroken token, so without this it wraps to three
     lines and squeezes the name beside it down to an ellipsis. */
  .mono {
    font-family: var(--mono, monospace);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .tiny {
    font-size: var(--fs-small);
  }
  .acts {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
  }
  .acts button {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 6px 11px;
    font-size: var(--fs-ui);
    border-radius: var(--radius-sm);
  }
  .acts .ghost {
    background: var(--bg-3);
    color: var(--text);
  }
  .acts .ghost:hover,
  .acts .ghost:active {
    background: var(--bg-2);
  }
  .acts .danger:hover,
  .acts .danger:active {
    background: var(--danger);
    color: var(--danger-fg);
  }
</style>
