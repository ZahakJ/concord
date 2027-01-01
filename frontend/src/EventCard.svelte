<script>
  // One calendar event, everywhere an event appears: the per-guild panel and
  // the aggregated "Your calendar". Editorial card: a KICKER line above the
  // title is the state machine (when / starts-in / live / ended), color is
  // reserved for state, boxes are reserved for heat — an ordinary upcoming
  // event is ink on the page, a soon event is warm, the live one is the only
  // surfaced card in the list. One phase-driven CTA; everything else folds
  // into ⋯.
  import Icon from "./Icon.svelte";
  import Avatar from "./Avatar.svelte";
  import { isNotesLike } from "./lib/notes.js";
  import { S, nameFor, memberByFpr, flash, openContextMenu, selectGuild, refreshGuilds, jumpToChannel, appLocale } from "./lib/state.svelte.js";
  import { api } from "./lib/api.js";
  import { PERM, has } from "./lib/perms.js";
  import { addReminder } from "./lib/scheduled.svelte.js";
  import { haptic, longpress } from "./lib/touch.js";
  import { clockOpts } from "./lib/state.svelte.js";
  import { radialBurst } from "./lib/burst.js";
  import {
    fmtEventTime,
    eventPhase,
    fmtCountdown,
    isPast,
    rsvpBuckets,
    guildTint,
    guildInitials,
    downloadICS,
    icsName,
    eventReminderTimes,
    loadEvents,
  } from "./lib/events.svelte.js";
  import { repeatSentence } from "./lib/recurrence.js";

  // bubble: "date" (default) or "time" — "time" is an agenda under a day
  // heading, which already owns the date and weekday, so the row drops its
  // date tile and its weekday kicker and says the time once, on the meta line. onJoinVoice is App's real voice lifecycle
  // (mesh, knock, call view), threaded down so a voice-channel-located event's
  // Join can enter the call exactly like clicking the channel would.
  let { ev, g, showGuild = false, onEdit, onJoinVoice, bubble = "date", inFeed = false } = $props();

  // Soon-aware tick: 30s normally, 10s inside the T-60m window so the
  // countdown never visibly stalls. Minute-grained copy needs no 1s tick.
  // Paused while the tab is hidden; a visibility flip re-syncs immediately.
  let now = $state(Date.now() / 1000);
  $effect(() => {
    let t;
    const tick = () => {
      now = Date.now() / 1000;
      if (!document.hidden) schedule();
    };
    const schedule = () => {
      clearTimeout(t);
      t = setTimeout(tick, eventPhase(ev, Date.now() / 1000) === "soon" ? 10000 : 30000);
    };
    const onVis = () => {
      if (!document.hidden) tick();
    };
    document.addEventListener("visibilitychange", onVis);
    schedule();
    return () => {
      clearTimeout(t);
      document.removeEventListener("visibilitychange", onVis);
    };
  });

  const phase = $derived(eventPhase(ev, now));
  // Whether the kicker has a word of its own after the source tag: a phase,
  // or the weekday when no day heading above already says it.
  const kickerWord = $derived(phase === "live" || phase === "soon" || phase === "ended" || bubble !== "time");
  const hasKicker = $derived(kickerWord || (showGuild && !!g));
  const past = $derived(isPast(ev, now));

  // ---- the flip to LIVE ----
  // A tiny burst out of the now-dot, only for the transition you actually
  // watched: prevLive starts null so a card that MOUNTS live (opening the
  // calendar mid-event) stays quiet — the ripple is for "it just started",
  // never "it already was". Effects run post-render, so by the time the flip
  // is observed the live kicker (and its dot) is in the DOM to measure.
  // Color is --ok, not --accent: on this card color is reserved for state,
  // and live's ink is --ok everywhere else. burst.js owns the reduced-motion
  // bail and the layer cap.
  let nowDot = $state(null);
  let prevLive = null;
  $effect(() => {
    const isLive = phase === "live";
    if (prevLive === false && isLive) {
      const r = nowDot?.getBoundingClientRect();
      if (r)
        radialBurst(r.left + r.width / 2, r.top + r.height / 2, {
          glyphs: ["●", "✦"],
          colors: ["var(--ok)"],
          n: 6,
          dist: [16, 40],
          seed: `live-${ev.id}`,
        });
    }
    prevLive = isLive;
  });
  const mine = $derived(ev.rsvps?.[S.identity.fingerprint] || "");
  const buckets = $derived(rsvpBuckets(ev));
  const repeats = $derived(repeatSentence(ev).replace(/^Repeats /, ""));
  // Mirrors the backend's mayCurateEvent gate (author or ManageMessages), so
  // the actions only appear where they would succeed.
  const canEdit = $derived(
    !!g && (ev.createdBy === S.identity.fingerprint || g.isOwner || has(g.myPerms || 0, PERM.MANAGE_MESSAGES)),
  );
  // The tile's top line: the weekday while the event is within the coming
  // week (that is how people say it — "on Tuesday"), the month beyond that.
  const mon = $derived.by(() => {
    const at = new Date(ev.startUnix * 1000);
    const soonish = ev.startUnix * 1000 - Date.now() < 6 * 86400000 && ev.startUnix * 1000 > Date.now() - 86400000;
    return at.toLocaleDateString(appLocale(), soonish ? { weekday: "short" } : { month: "short" });
  });
  const dayN = $derived(new Date(ev.startUnix * 1000).getDate());
  const fmtT = (u) =>
    new Date(u * 1000).toLocaleTimeString(appLocale(), { hour: "numeric", minute: "2-digit", ...clockOpts() });
  const weekday = $derived(
    new Date(ev.startUnix * 1000).toLocaleDateString(appLocale(), { weekday: "long" }),
  );

  // ---- channel-located events ----
  // The location is a REAL channel of this guild when the record names one AND
  // it still resolves in OUR copy of the guild — the same receive-side rule
  // the backend's announcer holds: a record naming a foreign or vanished
  // channel renders as its free-text label, never as a door. In that mode the
  // event needs no meeting room for members: Join IS the channel (voice = its
  // call), and the guest room remains only as the outsiders' bridge.
  const locCh = $derived(g?.channels?.find((c) => c.id === ev.locationChannelId) || null);
  const locIsVoice = $derived(locCh?.type === "voice");
  // DM-located events: the DM's single channel doubles as its call (the same
  // fact ChatHeader's "Call" button rests on), so a text-typed channel still
  // joins like a voice room here. Notes is a DM of one — no call to join, so
  // it never takes the call arm (and Notes events carry no channel anyway).
  const isDM = $derived(g?.kind === "dm");
  const isNotes = $derived(isNotesLike(g));
  const locIsCall = $derived(locIsVoice || (isDM && !isNotes && !!locCh));

  async function joinChannelLoc() {
    if (!locCh) return;
    const chId = locCh.id;
    const voice = locIsCall;
    S.modal = null; // the channel is the destination; the calendar's job is done
    haptic("light");
    await jumpToChannel(chId);
    // Voice room: enter its call through App's one true join path — it owns
    // the knock-if-locked courtesy, mic capture and the call view. Without the
    // callback (unexpected) navigation alone is still the honest 90%.
    if (voice) onJoinVoice?.(chId);
  }

  async function rsvp(state) {
    const next = mine === state ? "" : state; // tapping your answer clears it
    // Optimistic: flip the chip under the finger; the guild-updated refresh
    // confirms, and a failure reloads the truth.
    const r = { ...(ev.rsvps || {}) };
    if (next) r[S.identity.fingerprint] = next;
    else delete r[S.identity.fingerprint];
    ev.rsvps = r;
    try {
      await api.rsvpEvent(ev.guildId, ev.id, next);
    } catch (err) {
      flash(err);
      loadEvents(ev.guildId);
    }
  }

  // ---- facepile ----
  // Faces instead of a names line: going first, maybe faded behind them, +N
  // for the rest. Tap → full names, bucketed — hover tooltips don't exist on
  // a phone, a tap target does.
  const pile = $derived(
    [
      ...buckets.going.map((f) => ({ f, st: "going" })),
      ...buckets.maybe.map((f) => ({ f, st: "maybe" })),
    ].slice(0, 5),
  );
  const pileExtra = $derived(Math.max(0, buckets.going.length + buckets.maybe.length - 5));
  const countsLine = $derived.by(() => {
    const parts = [];
    if (buckets.going.length) parts.push(`${buckets.going.length} going`);
    if (buckets.maybe.length) parts.push(`${buckets.maybe.length} maybe`);
    if (buckets.no.length) parts.push(`${buckets.no.length} can't`);
    return parts.join(" · ");
  });
  function showWho(e) {
    // Faces, not a list of names. Everywhere else in the app a person is a
    // coloured circle with their picture in it; a roster that answers "who is
    // coming" with plain text makes you read the names instead of recognising
    // them, which is the whole point of an identity people can choose.
    const bucketItems = (label, list) =>
      list.length
        ? [
            { header: true, label },
            ...list.map((f) => {
              const m = memberByFpr(f);
              return { label: nameFor(f), avatar: { name: nameFor(f), emoji: m?.emoji, color: m?.color, image: m?.avatar } };
            }),
          ]
        : [];
    openContextMenu(
      e,
      [
        ...bucketItems("Going", buckets.going),
        ...bucketItems("Maybe", buckets.maybe),
        ...bucketItems("Can't", buckets.no),
      ],
      { title: ev.title },
    );
  }

  function remind(e) {
    const times = eventReminderTimes(ev.startUnix);
    if (!times.length) {
      flash("It's already started — go!", "info");
      return;
    }
    // Jump target for the fired reminder: the event's OWN channel when it has
    // one, else the guild's first ordinary text channel.
    const chId =
      locCh?.id ||
      g?.channels?.find((c) => !c.parent && c.type !== "voice" && c.type !== "forum")?.id ||
      g?.channels?.[0]?.id ||
      "";
    openContextMenu(
      e,
      times.map((t) => ({
        label: t.label,
        icon: "bell",
        onClick: () => {
          addReminder(chId, "", ev.title, t.at);
          flash("Reminder set", "success");
        },
      })),
      { title: "Remind me" },
    );
  }

  async function addToCal() {
    try {
      downloadICS(`${icsName(ev.title)}.ics`, await api.eventICS(ev.guildId, ev.id));
      flash("Saved — open it with your calendar app", "success");
    } catch (err) {
      flash(err);
    }
  }

  // ---- guest access ----
  // Only the account that opened the event to guests can revoke: the room and
  // its tokens live on that member's node — the same rule the backend enforces
  // on receive, mirrored here so the action only appears where it works.
  const isGuestHost = $derived(!!ev.guestUrl && ev.guestHost === S.identity.fingerprint);
  // Guests are for rooms with people in them — a meeting is already a guest
  // room (the backend refuses a second), and Notes is a party of one: nobody
  // to admit, so the door never renders there.
  const canInviteGuests = $derived(canEdit && !ev.guestUrl && g?.kind !== "meeting" && !isNotes);

  function inviteGuests(e) {
    // The door choice happens at mint time and governs the GUEST LINK only:
    // knock (default, safe to forward the link anywhere) or walk-in for an
    // openly shared event. Members always walk in — their Join is a real
    // invite, not the guest door.
    openContextMenu(
      e,
      [
        { label: "Guests knock, you admit", icon: "door", onClick: () => openGuests(false) },
        { label: "Open door — guests walk in", icon: "link", onClick: () => openGuests(true) },
      ],
      { title: "Open meeting room" },
    );
  }

  async function openGuests(autoAdmit) {
    try {
      const updated = await api.openEventGuests(ev.guildId, ev.id, autoAdmit);
      ev.guestUrl = updated.guestUrl;
      ev.guestHost = updated.guestHost;
      ev.memberCode = updated.memberCode;
      await copyGuestLink();
      loadEvents(ev.guildId);
    } catch (err) {
      flash(err);
    }
  }

  async function copyGuestLink() {
    try {
      await navigator.clipboard?.writeText(ev.guestUrl);
      flash("Guest link copied — it lets up to 5 guests in from a browser", "success");
    } catch {
      flash("Couldn't copy — long-press the link to copy it", "info");
    }
  }

  // ---- member Join: the threshold ----
  // People already IN this guild/DM tap Join and walk straight in as
  // themselves — the memberCode on the event is a real invite into the meeting
  // room (full identity, E2EE, never the guest knock). The veil covers the
  // ~500ms doorway: who you are, that it's E2EE, then you land mid-fade in the
  // room. A minimum dwell keeps a fast join from strobing; a slow one is
  // masked and says "Still knocking…" (JoinVeil owns that line).
  let joining = $state(false);
  async function joinRoom() {
    if (joining) return;
    joining = true;
    S.joinVeil = { title: ev.title };
    const dwell = new Promise((r) => setTimeout(r, 500));
    try {
      const [room] = await Promise.all([api.joinEventRoom(ev.guildId, ev.id), dwell]);
      // A fresh join means a guild S.guilds hasn't heard of yet — refresh
      // before navigating or selectGuild lands on nothing.
      if (!S.guilds.some((x) => x.id === room.id)) await refreshGuilds();
      await selectGuild(room.id);
      S.modal = null; // the room is the destination; the calendar's job is done
      haptic("light"); // you're through the door
      S.joinVeil = { title: ev.title, leaving: true };
      setTimeout(() => {
        if (S.joinVeil?.leaving) S.joinVeil = null;
      }, 260);
    } catch (err) {
      S.joinVeil = null; // drop the veil before the honest flash
      flash(err); // e.g. "this event's room has ended" — honest, not silent
      loadEvents(ev.guildId); // a dead room usually means a stale card too
    } finally {
      joining = false;
    }
  }

  // ---- the ⋯ menu ----
  // The whole former icon toolbar folds into one overflow: Remind / .ics /
  // room / edit / danger. Two-tap arming lives IN the item label (keepOpen
  // keeps the sheet up for the first tap), reusing the same 2.6s timers.
  let menuAnchor = null;
  const anchorEvt = () => {
    // Submenus (Remind me…, Open meeting room…) open after the ⋯ menu closed —
    // re-anchor them to the ⋯ button instead of a stale pointer position.
    const r = menuAnchor?.getBoundingClientRect();
    return {
      clientX: r ? r.left : window.innerWidth / 2,
      clientY: r ? r.bottom + 4 : window.innerHeight / 2,
      preventDefault() {},
      stopPropagation() {},
    };
  };
  function buildMenu() {
    return [
      !past && { label: "Remind me…", icon: "bell", onClick: () => remind(anchorEvt()) },
      { label: "Add to calendar (.ics)", icon: "download", onClick: addToCal },
      canInviteGuests && {
        // A channel-located event already has its members' door (the channel):
        // the room is then explicitly the OUTSIDERS' bridge, and says so.
        label: locCh ? "Invite outside guests…" : "Open meeting room…",
        icon: "camera",
        onClick: () => inviteGuests(anchorEvt()),
      },
      !!ev.guestUrl && { label: "Copy guest link", icon: "copy", onClick: copyGuestLink },
      canEdit && !!onEdit && { label: "Edit event", icon: "edit", onClick: () => onEdit(ev) },
      { sep: true },
      isGuestHost && { label: "Revoke guest link", icon: "link", onClick: revokeGuestLink },
      isGuestHost && canEdit && !!ev.guestUrl && {
        label: revokeArmed ? "Tap again — ends the room for everyone" : "End meeting room…",
        icon: "close",
        danger: true,
        keepOpen: !revokeArmed,
        onClick: revokeGuests,
      },
      canEdit && {
        label: armed ? "Tap again — deletes for everyone" : "Delete event…",
        icon: "trash",
        danger: true,
        keepOpen: !armed,
        onClick: del,
      },
    ];
  }
  function openMenu(e) {
    menuAnchor = e.currentTarget;
    openContextMenu(e, buildMenu(), { title: ev.title });
  }

  // In the feed the card is a guest in a message row, so it follows the row's
  // rules: its delete and ⋯ show on hover or focus with a mouse, and on touch
  // they are not drawn at all — a long-press on the card opens the same menu,
  // the way a long-press on a message does. They used to sit on every event
  // card permanently, the only controls in the feed that never went away.
  const coarse = typeof window !== "undefined" && (window.matchMedia?.("(pointer: coarse)")?.matches ?? false);
  function feedTouchMenu(node, on) {
    if (!on) return;
    // The row's own long-press would open the message menu too. A native
    // listener here stops the touch before the row's listener arms, the same
    // way a reaction pill does (see Message.svelte's stopTouch).
    const stop = (e) => e.stopPropagation();
    node.addEventListener("touchstart", stop, { passive: true });
    const lp = longpress(node, {
      handler: (e) => {
        menuAnchor = node;
        openContextMenu(e, buildMenu(), { title: ev.title });
      },
    });
    return {
      destroy() {
        node.removeEventListener("touchstart", stop);
        lp?.destroy?.();
      },
    };
  }
  // Re-render the OPEN menu after an arming state flips, so the label is the
  // confirmation ("Tap again — …") instead of a second identical line.
  function refreshMenu() {
    if (S.contextMenu) S.contextMenu = { ...S.contextMenu, items: buildMenu().filter(Boolean) };
  }

  // Two-tap revoke, armed in place inside the menu.
  let revokeArmed = $state(false);
  let revokeT;
  async function revokeGuests() {
    if (!revokeArmed) {
      revokeArmed = true;
      refreshMenu();
      revokeT = setTimeout(() => {
        revokeArmed = false;
        refreshMenu();
      }, 2600);
      return;
    }
    clearTimeout(revokeT);
    revokeArmed = false;
    try {
      const updated = await api.revokeEventGuests(ev.guildId, ev.id);
      ev.guestUrl = updated.guestUrl || "";
      ev.guestHost = updated.guestHost || "";
      ev.memberCode = updated.memberCode || "";
      flash("Room closed — the guest link and member Join are both dead", "success");
      loadEvents(ev.guildId);
    } catch (err) {
      flash(err);
    }
  }

  // Replace the guest link without closing the room: the old link stops
  // working, guests in the room are sent out, and the node that hosts the room
  // stamps a fresh link on the event so every member's card shows it.
  async function revokeGuestLink() {
    try {
      const updated = await api.revokeEventGuestLink(ev.guildId, ev.id);
      if (updated?.guestUrl) {
        ev.guestUrl = updated.guestUrl;
        ev.guestHost = updated.guestHost || ev.guestHost;
      }
      flash("The old guest link no longer works — the new one is on the card", "success");
      loadEvents(ev.guildId);
    } catch (err) {
      flash(err);
    }
  }

  // Two-tap delete: arms, then confirms in place. A ConfirmDialog would
  // replace S.modal — i.e. close the calendar the user is standing in.
  let armed = $state(false);
  let armT;
  async function del() {
    if (!armed) {
      armed = true;
      refreshMenu();
      armT = setTimeout(() => {
        armed = false;
        refreshMenu();
      }, 2600);
      return;
    }
    clearTimeout(armT);
    armed = false;
    try {
      await api.deleteEvent(ev.guildId, ev.id);
      await loadEvents(ev.guildId);
    } catch (err) {
      flash(err);
    }
  }
</script>

<article class="evcard" class:in-feed={inFeed} use:feedTouchMenu={inFeed && coarse} class:soon={phase === "soon"} class:live={phase === "live"} class:ended={phase === "ended"}>
  <!-- The time is said once, on the meta line. Under an agenda's day heading
       the tile used to repeat the start time and the kicker the weekday and
       time again — three times in one row — so there the row has no tile. -->
  {#if bubble !== "time"}
    <div class="date" aria-hidden="true">
      <span class="mon">{mon}</span>
      <span class="dayn">{dayN.toLocaleString(appLocale())}</span>
    </div>
  {/if}
  <div class="body">
    <header class="top">
      {#if !hasKicker}
        <!-- Nothing to say above the title, so the title is the header's
             first line rather than a blank one. -->
        <strong class="title">{ev.title}</strong>
      {:else}
      <div class="kicker st" class:k-soon={phase === "soon"} class:k-live={phase === "live"}>
        {#if showGuild && g}
          <!-- The blend's source tag: a guild wears its rail badge, a DM wears
               the person/group with a tap-through into the conversation, and
               Notes wears a lock — Private is a state, not a place. -->
          {#if isNotes}
            <span class="srctag private"><Icon name="lock" size={9} /> Private</span>
          {:else if isDM}
            <button
              class="srctag dm"
              title="Open the conversation"
              onclick={async () => { S.modal = null; await selectGuild(g.id); }}
            >
              <Icon name="forum" size={10} />
              <span class="srcname">{g.name}</span>
            </button>
          {:else}
            <span class="gbadge" style={guildTint(g.id)}>{guildInitials(g.name)}</span>
            <span class="gname">{g.name}</span>
          {/if}
          {#if kickerWord}<span class="ksep" aria-hidden="true">·</span>{/if}
        {/if}
        {#if phase === "live"}
          <span class="now-dot" bind:this={nowDot}></span><span>Happening now</span>
        {:else if phase === "soon"}
          <span>{fmtCountdown(ev.startUnix, now)}</span>
        {:else if phase === "ended"}
          <span>Ended · {fmtT(ev.endUnix || ev.startUnix + 3600)}</span>
        {:else if bubble !== "time"}
          <!-- The weekday only: the meta line below carries the time. -->
          <span>{weekday}</span>
        {/if}
      </div>
      {/if}
      <!-- Delete lives in ⋯ with Edit, as it does on a message row: a bare
           trash can on every row of an agenda was the loudest thing on it. -->
      <button class="dots" aria-label="Event options" title="Event options" onclick={openMenu}>
        <Icon name="dots" size={15} />
      </button>
    </header>
    {#if hasKicker}<strong class="title">{ev.title}</strong>{/if}
    <div class="meta muted">
      <Icon name="clock" size={11} />
      <span>{fmtEventTime(ev)}</span>
      {#if repeats}
        <!-- One record, many days: the card is showing ONE occurrence, so it
             has to say the thing is a series or "Tuesday" reads as the only
             Tuesday. -->
        <span class="dotsep">·</span>
        <span class="repeat"><Icon name="undo" size={10} /> {repeats}</span>
      {/if}
      {#if locCh}
        <span class="dotsep">·</span>
        <!-- The location IS a channel: a door, not a caption — tap to stand
             in it (chat only; the call stays behind the explicit Join). In a
             DM the channel's stored name ("dm") means nothing — say what it
             is: this very conversation. -->
        <button class="locbtn" title={isDM ? "Open the conversation" : `Open ${locIsVoice ? "the voice channel" : "the channel"}`} onclick={async () => { S.modal = null; await jumpToChannel(locCh.id); }}>
          <Icon name={isDM ? "phone" : locIsVoice ? "speaker" : "hash"} size={11} />
          <span class="locname">{isDM ? "This chat" : locCh.name}</span>
        </button>
      {:else if ev.location}
        <span class="dotsep">·</span>
        <span class="loc">{ev.location}</span>
      {/if}
    </div>
    {#if ev.details}
      <p class="details">{ev.details}</p>
    {/if}
    <div class="ctarow">
      <div class="rsvps" class:readonly={phase === "ended"} role="group" aria-label="RSVP">
        <button class="chip going" class:on={mine === "going"} onclick={() => rsvp("going")}>
          <Icon name="check" size={11} /> Going{#if buckets.going.length}<span class="cnt">{buckets.going.length}</span>{/if}
        </button>
        <button class="chip maybe" class:on={mine === "maybe"} onclick={() => rsvp("maybe")}>
          Maybe{#if buckets.maybe.length}<span class="cnt">{buckets.maybe.length}</span>{/if}
        </button>
        <button class="chip no" class:on={mine === "no"} onclick={() => rsvp("no")}>
          <Icon name="close" size={10} /> No{#if buckets.no.length}<span class="cnt">{buckets.no.length}</span>{/if}
        </button>
      </div>
      {#if buckets.going.length || buckets.maybe.length || buckets.no.length}
        <!-- "Going 1" is a number an organizer cannot act on. The roster was
             already reachable from the facepile, but the facepile only exists
             when somebody has answered AND the card is wide enough for it, so
             the counts themselves open it too. -->
        <button class="whobtn" onclick={showWho} aria-label="See who answered">
          <Icon name="members" size={11} /> <span class="who-l">Who</span>
        </button>
      {/if}
      <span class="spring"></span>
      {#if locCh && phase !== "ended"}
        <!-- Channel mode: Join IS the channel — no meeting guild is minted,
             ever. A voice location also enters its call; a text one lands in
             the chat. This REPLACES the room join for this event; the guest
             room (if opened) stays the outsiders-only door below. -->
        <button class="gjoin" onclick={joinChannelLoc}>
          {#if locIsCall}
            <!-- A DM location wears the phone (its channel IS the call);
                 a guild voice channel keeps the speaker. -->
            {#if phase === "live"}<Icon name={isDM ? "phone" : "speaker"} size={13} /> Join the call
            {:else if phase === "soon"}<Icon name={isDM ? "phone" : "speaker"} size={13} /> Join early
            {:else if isDM}<Icon name="phone" size={13} /> Join the call
            {:else}<Icon name="speaker" size={13} /> Join in{/if}
          {:else}
            <Icon name="hash" size={13} /> Go to #{locCh.name}
          {/if}
        </button>
      {:else if ev.guestUrl && (ev.memberCode || isGuestHost)}
        <!-- THE button. The only filled control on the page when live. -->
        <!-- Visible text IS the accessible name ("Join now" / "Join early"),
             so voice control users can say what they see. -->
        <button class="gjoin" disabled={joining} onclick={joinRoom}>
          {#if joining}<span class="spin" aria-hidden="true"></span> Opening the room…
          {:else if phase === "live"}<Icon name="camera" size={13} /> Join now
          {:else if phase === "soon"}<Icon name="camera" size={13} /> Join early
          {:else}<Icon name="camera" size={13} /> Join{/if}
        </button>
      {:else if ev.guestUrl}
        <span class="gtag"><Icon name="camera" size={11} /> Room open</span>
      {/if}
      {#if isGuestHost && canEdit && ev.guestUrl}
        <!-- The loop-closer, right next to the room state: a meeting guild lives
             until you end it (or the 30-day backstop). This IS the "delete it"
             the room needs — same action as the menu's, surfaced where the eye
             already is. Two-tap so a mis-tap can't tear down a live meeting. -->
        <button class="gend" onclick={revokeGuests}>
          {revokeArmed ? "Tap again to end" : "End room"}
        </button>
      {/if}
    </div>
    {#if pile.length || buckets.no.length || ev.guestUrl || (canInviteGuests && !past)}
      <div class="footrow">
        {#if pile.length || buckets.no.length}
          <button class="faces" aria-label="See who's coming" onclick={showWho}>
            {#each pile as p (p.f)}
              {@const m = memberByFpr(p.f)}
              <!-- The only Avatar in the app that used to be handed a name and
                   nothing else, so every RSVP was grey initials while the same
                   person is a colour and a picture two panels away. -->
              <span class="face" class:maybe={p.st === "maybe"}>
                <Avatar name={nameFor(p.f)} emoji={m?.emoji} color={m?.color} image={m?.avatar} size={22} />
              </span>
            {/each}
            {#if pileExtra}<span class="face more">+{pileExtra}</span>{/if}
            <span class="counts">{countsLine}</span>
          </button>
        {/if}
        <span class="spring"></span>
        {#if ev.guestUrl && !past}
          <!-- The guest door, as a whisper — outsiders only; members use Join. -->
          <button class="gcopy" aria-label="Copy guest link" title="For people outside this {g?.kind === 'dm' ? 'chat' : 'guild'} — they join from a browser and knock" onclick={copyGuestLink}>
            <Icon name="copy" size={11} /> Copy guest link
          </button>
        {:else if canInviteGuests && !past}
          <!-- The way to a guest link, where the eye is: it used to live only
               in ⋯, which is where nobody looked for "invite someone outside". -->
          <button class="gcopy" aria-haspopup="menu" onclick={inviteGuests}>
            <Icon name="link" size={11} /> {locCh ? "Invite outside guests…" : "Open meeting room…"}
          </button>
        {/if}
      </div>
    {/if}
  </div>
</article>

<style>
  /* Default temperature: ink on the page. No box, no border — the list's
     hairlines (owned by the parent) do the separating. */
  .evcard {
    display: flex;
    gap: var(--sp-3);
    padding: var(--sp-3) 2px;
    background: transparent;
    border: 1px solid transparent;
    border-radius: var(--radius-lg);
    text-align: left;
  }
  /* T-60m: warmth, not alarm. A still, warm frame lifts the card off the page. */
  .evcard.soon {
    border-color: color-mix(in srgb, var(--warn) 45%, var(--border));
    padding: var(--sp-3);
    box-shadow: 0 0 10px color-mix(in srgb, var(--warn) 8%, transparent);
  }
  /* LIVE: the only surfaced card in the list — one beacon. Its frame says
     so; it no longer breathes a glow (decoration never loops, and nothing
     glows). */
  .evcard.live {
    background: var(--bg-1);
    border-color: color-mix(in srgb, var(--ok) 45%, transparent);
    padding: var(--sp-3);
  }
  /* Ended: dimmed with ink, not opacity — a blanket fade muddies facepiles. */
  .evcard.ended .title {
    color: var(--text-muted);
  }
  .evcard.ended .meta,
  .evcard.ended .details {
    color: var(--text-faint);
  }
  .date {
    flex-shrink: 0;
    width: 46px;
    height: 50px;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    border-radius: var(--radius-md);
    /* A date, not a signal: the tile is neutral in every state. The state
       line beside it (soon, happening now) carries the colour. */
    background: var(--bg-3);
    color: var(--text);
  }
  .evcard.ended .date {
    color: var(--text-faint);
  }
  .mon {
    font-size: var(--fs-tiny);
    font-weight: 600;
    color: var(--text-muted);
    line-height: 1.1;
  }
  .dayn {
    font-size: var(--fs-display);
    font-weight: 700;
    line-height: 1.1;
    font-variant-numeric: tabular-nums;
  }
  /* End room: a quiet danger-text button, not a loud one — ending a meeting is
     deliberate but not the card's headline. Two-tap arming reuses revokeArmed. */
  .gend {
    flex-shrink: 0;
    padding: 3px 9px;
    border-radius: 999px;
    background: transparent;
    border: 1px solid color-mix(in srgb, var(--danger) 35%, transparent);
    color: var(--danger-text);
    font-size: var(--fs-tiny);
    font-weight: 600;
  }
  @media (pointer: coarse), (max-width: 768px) {
    .gend {
      min-height: var(--tap-min);
      padding-inline: var(--sp-3);
    }
  }

  .body {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 5px;
  }
  .top {
    display: flex;
    align-items: flex-start;
    gap: var(--sp-2);
    min-width: 0;
  }
  /* The kicker IS the state machine: one line above the title answers
     when / what-now before the eye reaches the words. */
  .st {
    flex: 1;
    min-width: 0;
    display: inline-flex;
    align-items: center;
    gap: 5px;
    color: var(--text-muted);
    padding-top: 3px;
    white-space: nowrap;
    overflow: hidden;
  }
  .st.k-soon {
    color: var(--warn-text);
  }
  .st.k-live {
    color: var(--ok-text);
  }
  .now-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--ok);
    flex-shrink: 0;
    animation: ev-now-pulse 1.4s ease-in-out infinite;
  }
  @keyframes ev-now-pulse {
    50% {
      opacity: 0.3;
    }
  }
  .gbadge {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 16px;
    height: 16px;
    border-radius: var(--radius-sm);
    font-size: var(--fs-micro);
    letter-spacing: 0;
    flex-shrink: 0;
  }
  .gname {
    overflow: hidden;
    text-overflow: ellipsis;
    max-width: 14ch;
    color: var(--text-muted);
  }
  /* ---- source tags (the "Your calendar" blend) ---- */
  /* Shared pill geometry; the two flavors diverge in voice: Private is a
     quiet uppercase seal (state, not place), a DM is a tinted door you can
     tap through to the conversation. */
  .srctag {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    flex-shrink: 0;
    padding: 1px 8px;
    min-width: 0;
    border-radius: 999px;
    font-size: var(--fs-tiny);
    font-weight: 700;
    line-height: 1.6;
  }
  .srctag.private {
    background: var(--bg-2);
    border: 1px solid var(--border);
    color: var(--text-muted);
    font-size: var(--fs-micro);
  }
  .srctag.dm {
    background: var(--accent-soft);
    color: var(--accent-hover);
  }
  .srctag.dm:hover {
    background: color-mix(in srgb, var(--accent) 22%, transparent);
  }
  .srcname {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    max-width: 14ch;
  }
  .ksep {
    color: var(--text-faint);
  }
  .dots {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    width: 28px;
    height: 28px;
    margin: -4px -4px 0 0;
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--text-muted);
  }
  .dots:hover {
    background: var(--bg-3);
    color: var(--text);
  }
  /* In the feed: revealed by hover or focus, like a message's own actions (see
     feedTouchMenu). An armed delete stays put — it is mid-confirmation. */
  .in-feed .dots {
    opacity: 0;
    transition: opacity var(--dur-quick) ease;
  }
  .in-feed:hover .dots,
  .in-feed:focus-within .dots {
    opacity: 1;
  }
  @media (pointer: coarse) {
    .in-feed .dots {
      display: none;
    }
  }
  .title {
    font-size: var(--fs-ui);
    overflow: hidden;
    text-overflow: ellipsis;
    /* Two lines, then cut — one long title must not eat the card. */
    display: -webkit-box;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
  }
  .top > .title {
    flex: 1;
    min-width: 0;
    padding-top: 3px;
  }
  .meta {
    display: flex;
    align-items: center;
    gap: 5px;
    font-size: var(--fs-compact);
    flex-wrap: wrap;
    min-width: 0;
    font-variant-numeric: tabular-nums;
  }
  .meta :global(svg) {
    flex-shrink: 0;
  }
  /* Same guard for the header's icon buttons and source tags: a flex-item svg
     with no explicit shrink lock can be crushed to 0 width (this is what made
     the ⋯ menu button render as an invisible 28px square). */
  .dots :global(svg),
  .chip :global(svg),
  .whobtn :global(svg),
  .srctag :global(svg) {
    flex-shrink: 0;
  }
  .dotsep {
    color: var(--text-faint);
  }
  .loc {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    max-width: 24ch;
  }
  /* A channel location is a door: accent ink, inline with the meta line —
     louder than the free-text caption, quieter than the Join pill. */
  .locbtn {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    padding: 0 3px;
    background: transparent;
    border-radius: var(--radius-sm);
    color: var(--accent-hover);
    font-size: var(--fs-compact);
    font-weight: 600;
    min-width: 0;
  }
  .locbtn:hover {
    text-decoration: underline;
  }
  .locname {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    max-width: 20ch;
  }
  .details {
    margin: 0;
    font-size: var(--fs-compact);
    color: var(--text-muted);
    line-height: 1.45;
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    /* Same discipline as the title: a paragraph, not an essay. */
    display: -webkit-box;
    -webkit-line-clamp: 3;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }
  .ctarow {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    flex-wrap: wrap;
    margin-top: 2px;
  }
  .whobtn {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    padding: 3px 9px;
    border-radius: 999px;
    background: transparent;
    border: 1px solid var(--border);
    color: var(--text-muted);
    font-size: var(--fs-small);
  }
  .whobtn:hover {
    color: var(--text);
    border-color: var(--accent);
  }
  .repeat {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    white-space: nowrap;
  }
  .rsvps {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
  }
  /* History matters: an ended card keeps its counts, loses its buttons. */
  .rsvps.readonly {
    pointer-events: none;
  }
  .rsvps.readonly .chip {
    background: transparent;
    border-color: var(--hairline);
    color: var(--text-faint);
  }
  .spring {
    flex: 1;
  }
  .chip {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    padding: 4px 11px;
    border-radius: 999px;
    background: var(--bg-2);
    border: 1px solid var(--border);
    color: var(--text-muted);
    font-size: var(--fs-compact);
    font-weight: 600;
    transition: background var(--dur-quick) ease, color var(--dur-quick) ease, border-color var(--dur-quick) ease;
  }
  .chip:hover {
    background: var(--bg-3);
    color: var(--text);
  }
  .cnt {
    font-size: var(--fs-tiny);
    padding: 0 5px;
    border-radius: 999px;
    background: var(--bg-3);
    font-variant-numeric: tabular-nums;
  }
  .chip.going.on {
    background: var(--ok-soft);
    border-color: var(--ok);
    color: var(--ok-text);
  }
  .chip.maybe.on {
    background: var(--accent-soft);
    border-color: var(--accent);
    color: var(--accent-hover);
  }
  .chip.no.on {
    background: var(--danger-soft);
    border-color: var(--danger);
    color: var(--danger-text);
  }
  .chip.on .cnt {
    background: transparent;
  }
  /* Join is THE action — filled pill, promoted early ("soon") and loud when
     live. Accent before the hour, --ok during it. */
  .gjoin {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 5px 16px;
    border-radius: 999px;
    background: var(--accent);
    color: var(--accent-fg);
    font-size: var(--fs-compact);
    font-weight: 700;
    transition: background var(--dur-quick) ease;
  }
  .gjoin:hover {
    background: var(--accent-hover);
  }
  .gjoin:disabled {
    opacity: 0.7;
  }
  .evcard.live .gjoin {
    background: var(--ok);
    color: var(--ok-fg);
  }
  .spin {
    width: 12px;
    height: 12px;
    border: 2px solid currentColor;
    border-top-color: transparent;
    border-radius: 50%;
    animation: gjoin-spin 0.7s linear infinite;
  }
  @keyframes gjoin-spin {
    to {
      transform: rotate(360deg);
    }
  }
  .gtag {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    padding: 3px 9px;
    border-radius: 999px;
    background: var(--ok-soft);
    color: var(--ok-text);
    font-size: var(--fs-tiny);
    font-weight: 700;
  }
  .gtag.over {
    background: transparent;
    border: 1px solid var(--hairline);
    color: var(--text-faint);
  }
  .footrow {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    flex-wrap: wrap;
    min-height: 24px;
  }
  .faces {
    display: inline-flex;
    align-items: center;
    background: transparent;
    padding: 1px 2px;
    border-radius: 999px;
    min-width: 0;
  }
  .faces:hover .counts {
    color: var(--text);
  }
  .face {
    display: inline-flex;
    border-radius: 50%;
    border: 2px solid var(--bg-1);
    flex-shrink: 0;
  }
  .face + .face {
    margin-left: -6px;
  }
  .face.maybe {
    opacity: 0.55;
  }
  .face.more {
    width: 22px;
    height: 22px;
    align-items: center;
    justify-content: center;
    background: var(--bg-3);
    color: var(--text-muted);
    font-size: var(--fs-micro);
    font-weight: 700;
  }
  .counts {
    margin-left: 7px;
    font-size: var(--fs-tiny);
    color: var(--text-muted);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  /* The guest link is a whisper, not a pill — outsiders' door, kept quiet. */
  .gcopy {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    padding: 3px 4px;
    background: transparent;
    border-radius: var(--radius-sm);
    color: var(--text-faint);
    font-size: var(--fs-tiny);
    font-weight: 600;
  }
  .gcopy:hover {
    color: var(--text-muted);
    text-decoration: underline;
  }
  .gcopy:active {
    text-decoration: underline;
  }
  :global(:root[data-motion="reduced"]) .now-dot,
  :global(:root[data-motion="reduced"]) .evcard.live,
  :global(:root[data-motion="reduced"]) .spin {
    animation: none;
  }
  /* Phones: every primary tappable reaches 44px; Join stretches to a full
     row so the thumb cannot miss the door. */
  /* On a phone the answers are one control the width of the card, so Going,
     Maybe, No and Who share a row instead of wrapping one per line. */
  @media (max-width: 768px), (max-device-width: 599px) and (pointer: coarse), (max-device-height: 599px) and (pointer: coarse) {
    /* Going, Maybe, No and Who on one row: the answers take the room and Who
       sits at the end of it, rather than alone on a line of its own. */
    .ctarow:not(:has(.gjoin, .gtag, .gend)) {
      flex-wrap: nowrap;
    }
    .rsvps {
      display: flex;
      flex-wrap: nowrap;
      flex: 1 1 auto;
      min-width: 0;
      gap: var(--sp-1);
    }
    /* The glyph alone on a phone (its label stays the accessible name), so
       it fits beside the three answers even on a card beside a date tile. */
    .whobtn {
      flex: none;
      min-height: 44px;
      min-width: 44px;
      justify-content: center;
      padding: 0;
    }
    .who-l {
      display: none;
    }
    .rsvps > :global(*) {
      flex: 1 1 auto;
      min-width: 0;
      justify-content: center;
    }
    .chip {
      min-height: 44px;
      padding: var(--sp-1) 6px;
      white-space: nowrap;
    }
    .dots {
      width: 40px;
      height: 40px;
      margin-top: -8px;
    }
    .srctag {
      min-height: 24px; /* inline kicker chip; the row's 40px buttons carry the tap floor */
    }
    .gjoin {
      min-height: 44px;
      padding: 4px 20px;
      flex: 1 1 auto;
      justify-content: center;
    }
    .gcopy,
    .faces {
      min-height: 36px;
    }
    .locbtn {
      min-height: 32px;
      padding-inline: var(--sp-2);
    }
  }
</style>
