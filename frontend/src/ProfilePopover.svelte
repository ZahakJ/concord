<script module>
  // Props tallies, guildId -> {fingerprint: count}, cached for the session:
  // the card opens dozens of times and the history behind the number changes
  // slowly, so one fetch per guild is plenty. Module scope on purpose — the
  // cache outlives any one card.
  const propsCache = new Map();
</script>

<script>
  // Floating profile card. Reads S.profilePopover ({fingerprint,
  // rect}); positions itself beside the anchor, top edges level (the other
  // side when there's no room), clamped to the viewport. Rendered once at the
  // app root so nothing clips it.
  import BotBadge from "./BotBadge.svelte";
  import { popoverFocus } from "./lib/popoverfocus.js";
  import { tick } from "svelte";
  import { holdKeyboard, landKeyboard } from "./lib/kbfocus.js";
  import Icon from "./Icon.svelte";
  import { NEW_DEVICE_MARK } from "./lib/contactdevices.js";
  import Avatar from "./Avatar.svelte";
  import GameShelf, { coverStyle, gameHue } from "./GameShelf.svelte";
  import { syncLayer } from "./lib/navstack.svelte.js";
  import { place as placeCard, rectOf, sizeOf } from "./lib/place.js";
  import { sheetdrag } from "./lib/sheet.js";
  import {
    S,
    activeGuild,
    memberByFpr,
    personByFpr,
    holdProfilePopover,
    scheduleCloseProfilePopover,
    closeProfilePopover,
    popoverJustOpened,
    refreshRightPanel,
    startDM,
    flash,
    openProfilePopover,
    roleColorFor,
    nameInk,
    isBlocked,
    blockUser,
    unblockUser,
    openContextMenu,
  } from "./lib/state.svelte.js";
  import PersonaSection from "./PersonaSection.svelte";
  import { alsoWrote } from "./lib/oldname.js";
  import NameMark from "./NameMark.svelte";
  import { guardSentence, nickRefusal } from "./lib/nameguard.js";
  import { api } from "./lib/api.js";
  import { PERM, PERM_ALL, has, adminRoleOf } from "./lib/perms.js";
  import { splitStatus } from "./lib/presence.js";
  import Banner from "./Banner.svelte";
  import { moderationItems, closeCard, toggleAdmin as toggleAdminFor } from "./lib/moderation.svelte.js";
  // Escape with the caret in the nickname or the quick-DM box steps out of the
  // field; only the press after that closes the card. See lib/fieldescape.js.
  import { fieldEscape } from "./lib/fieldescape.js";

  // The card was a hardcoded rung underneath every registered overlay, so an
  // emoji picker or a studio opened from inside it closed only after the card
  // that raised them had already gone.
  syncLayer("popover", () => !!S.profilePopover, closeProfilePopover);

  let dmText = $state("");
  let dmBusy = $state(false);

  // Nickname editing (self, in a real guild — not a DM).
  let editingNick = $state(false);
  let nickText = $state("");
  let nickBusy = $state(false);
  // You can always rename yourself in a guild. A moderator with MANAGE_MEMBERS
  // can rename anyone they outrank — never the owner. Every peer re-checks that
  // rule independently when the change arrives.
  const canNick = $derived.by(() => {
    const g = activeGuild();
    if (!mem || !S.activeGuildId || g?.kind === "dm") return false;
    if (mem.isSelf) return true;
    return !!g?.canManage && !mem.isOwner;
  });

  function startEditNick() {
    nickText = mem?.username ? mem.name : "";
    nickWhy = "";
    editingNick = true;
  }

  // The name guard (MIGRATION-DISCORD 2.16): the field says, as the name is
  // typed, why the core would refuse it, and Save waits until it would not.
  let nickWhy = $state("");
  let nickAsk = 0;
  $effect(() => {
    if (!editingNick) return;
    const name = nickText.trim();
    const who = mem?.isSelf ? "" : mem?.fingerprint || "";
    const guild = S.activeGuildId;
    const ask = ++nickAsk;
    if (!name) {
      nickWhy = "";
      return;
    }
    const t = setTimeout(async () => {
      try {
        const g = await api.nameClash(guild, who, name);
        if (ask === nickAsk) nickWhy = nickRefusal(g);
      } catch {
        if (ask === nickAsk) nickWhy = "";
      }
    }, 180);
    return () => clearTimeout(t);
  });

  // The card's sentence. The owner's, a bot's or an earlier member's name
  // opens that account's own card.
  const guardLine = $derived(guardSentence(mem?.guard));

  async function saveNick(e) {
    e?.preventDefault();
    if (nickBusy) return;
    nickBusy = true;
    try {
      if (mem.isSelf) await api.setNickname(S.activeGuildId, nickText.trim());
      else await api.setMemberNickname(S.activeGuildId, mem.fingerprint, nickText.trim());
      await refreshRightPanel();
      editingNick = false;
      flash(nickText.trim() ? "Nickname set" : "Nickname cleared", "success");
    } catch (err) {
      flash(err);
    } finally {
      nickBusy = false;
    }
  }

  async function sendDM(e) {
    e?.preventDefault();
    if (dmBusy) return;
    dmBusy = true;
    const text = dmText;
    dmText = "";
    // On a phone the conversation opens ready to type in, keyboard up. The DM
    // only exists after a round trip to the core, and a focus made after that
    // await raises no keyboard, so a stand-in takes focus inside this tap and
    // hands it to the DM's composer once it is there (lib/kbfocus.js).
    if (S.isMobile) holdKeyboard();
    try {
      await startDM(mem.fingerprint, text);
      closeProfilePopover();
      if (S.isMobile) {
        await tick();
        landKeyboard(document.querySelector("textarea.draft"));
      }
    } catch (err) {
      dmText = text;
      if (S.isMobile) landKeyboard(null);
      flash(err);
    } finally {
      dmBusy = false;
    }
  }

  // Anyone with a face anywhere, not only the open guild's roster.
  const mem = $derived(S.profilePopover ? personByFpr(S.profilePopover.fingerprint) : null);
  // The old names this member also wrote as, in the guild on screen
  // (MIGRATION-DISCORD 2.18): every viewer sees a link the rows draw; its
  // member and the owner also see one that does not draw yet.
  const personas = $derived(
    mem?.fingerprint
      ? alsoWrote(S.chronLinks, { member: mem.fingerprint, viewer: S.identity?.fingerprint || "", isOwner: !!activeGuild()?.isOwner })
      : [],
  );
  // Clear per-person editor state when the card switches to a different person.
  $effect(() => {
    S.profilePopover?.fingerprint;
    dmText = "";
    editingNick = false;
    copied = false;
    revealFpr = false;
  });

  // Game collection lives in GameShelf; saving re-announces the profile.
  async function saveGames(next) {
    await api.setGames(next);
    S.identity = await api.identity();
    await refreshRightPanel();
  }

  let card = $state(null);
  // The sheet presentation's moving parts, for the shared drag (lib/sheet.js):
  // the wrapper travels, .pop is what scrolls inside it, .pp-scrim is the dim.
  let popEl = $state(null);
  let scrimEl = $state(null);
  let pos = $state(null); // {left, top} once measured

  // Measure then place: beside the anchor if it fits, else the other side; clamp to
  // the viewport with an 8px margin. (Desktop only — the mobile presentation
  // is a bottom sheet and ignores the anchor entirely.)
  $effect(() => {
    const pop = S.profilePopover;
    if (!pop || !card || S.isMobile) {
      pos = null;
      return;
    }
    // Height is NOT reactive state: revealing the safety number (or any
    // section that grows) would otherwise leave `top` stale and the card would
    // extend downward off the screen. Re-place on every size change so growth
    // moves the top edge up and the card stays anchored.
    // The anchor rect is client (visual) pixels and the card's size is layout
    // pixels; under the UI-scale zoom those are different units, and the card
    // used to open off-screen with its full-screen scrim still over the app —
    // which is what made avatars stop answering clicks entirely. placeCard
    // does the whole sum in layout pixels. Above the anchor if it fits, else
    // below; clamped low AND high, so a card taller than the viewport sits at
    // the margin and scrolls internally rather than losing its top edge.
    const place = () => {
      // Beside the name, its top level with the name's: a card centred
      // above a name near the feed's edge sat over the sidebar, nowhere near
      // what was clicked (walkthrough 084). A name in the member list, at the
      // window's right edge, flips the card to its left.
      const p = placeCard({
        anchor: rectOf(pop.rect),
        ...sizeOf(card),
        side: "right",
        align: "start",
        gap: 8,
      });
      pos = { left: p.left, top: p.top };
    };
    place();
    const ro = new ResizeObserver(place);
    ro.observe(card);
    window.addEventListener("resize", place);
    return () => {
      ro.disconnect();
      window.removeEventListener("resize", place);
    };
  });

  async function verify() {
    try {
      await api.verifyFingerprint(mem.fingerprint);
      await refreshRightPanel();
      flash("Member verified", "success");
    } catch (err) {
      flash(err);
    }
  }

  // ---- moderation & roles ----
  // Controls show for a non-self, non-owner member in a real guild.
  const canModerate = $derived(
    !!mem && !mem.isSelf && !mem.isOwner && activeGuild()?.kind !== "dm" && !!activeGuild()?.canManage,
  );
  // Role assignment needs the Manage Roles permission (or owner).
  // Role assignment works on ANY member, including yourself: if you can manage
  // roles you can already grant them to others, so hiding your own card just
  // made it impossible to give yourself a role (e.g. the owner taking the
  // Admin badge). The guild owner keeps full authority regardless of roles.
  const canAssignRoles = $derived(
    !!mem &&
      activeGuild()?.kind !== "dm" &&
      (has(activeGuild()?.myPerms || 0, PERM.MANAGE_ROLES) || !!activeGuild()?.isOwner),
  );

  // One-click admin. Making somebody an admin normally means hand-building a
  // role first; here, "Make admin" finds (or creates) an Admin role with every
  // permission and assigns it. Owner or Manage Roles only.
  const adminRole = $derived(adminRoleOf(S.roles));
  const isAdmin = $derived(!!adminRole && !!mem?.roleIds?.includes(adminRole.id));

  const blocked = $derived(isBlocked(mem?.fingerprint));
  function toggleBlock() {
    if (!mem) return;
    if (blocked) unblockUser(mem.fingerprint, mem.name);
    else blockUser(mem.fingerprint, mem.name);
    closeProfilePopover();
  }
  // Only offer "Make admin" to someone whose op would actually stick: the
  // guild's governance refuses a role granting MORE than the actor holds, so
  // a plain moderator clicking this would just watch it vanish. Owner, or a
  // member who already holds every permission.
  const canMakeAdmin = $derived(
    !!mem &&
      activeGuild()?.kind !== "dm" &&
      (!!activeGuild()?.isOwner || has(activeGuild()?.myPerms || 0, PERM_ALL)),
  );

  function toggleAdmin() {
    closeProfilePopover();
    toggleAdminFor(mem);
  }

  // Taking a role away is one press of its ×, so it says what it did and
  // offers it back: a slip of the keyboard or the thumb should cost an Undo,
  // not a trip to the guild's settings to find out what was lost. The undo
  // carries its own guild, person and role — the card may be closed or showing
  // someone else by the time it is pressed.
  async function assign(gid, fpr, role, on) {
    try {
      await api.assignRole(gid, fpr, role.id, on);
      if (gid === S.activeGuildId) await refreshRightPanel();
      return true;
    } catch (err) {
      flash(err);
      return false;
    }
  }

  async function toggleRole(role) {
    const gid = S.activeGuildId;
    const fpr = mem.fingerprint;
    const name = mem.name || "this member";
    const hasRole = mem.roleIds?.includes(role.id);
    if (!(await assign(gid, fpr, role, !hasRole)) || !hasRole) return;
    flash(`Removed ${role.name} from ${name}`, "info", {
      label: "Undo",
      run: () => assign(gid, fpr, role, true),
    });
  }

  const canMute = $derived(canModerate && has(activeGuild()?.myPerms || 0, PERM.MUTE_MEMBERS));
  const isMuted = $derived(!!mem && mem.mutedUntil > Date.now() / 1000);

  async function toggleMute() {
    try {
      if (isMuted) await api.unmuteMember(S.activeGuildId, mem.fingerprint);
      else await api.muteMember(S.activeGuildId, mem.fingerprint, 10);
      await refreshRightPanel();
      flash(isMuted ? "Unmuted" : "Muted for 10 min");
    } catch (err) {
      flash(err);
    }
  }

  function kick() {
    const fpr = mem.fingerprint;
    const name = mem.name || "this member";
    S.modal = {
      kind: "confirm",
      title: `Kick ${name}?`,
      body: "They lose access now but can rejoin with a new invite.",
      confirmLabel: "Kick",
      onConfirm: async () => {
        try {
          await api.removeMember(S.activeGuildId, fpr);
          await refreshRightPanel();
          flash("Member kicked");
        } catch (err) {
          flash(err);
        }
        S.modal = null;
      },
    };
    closeProfilePopover();
  }

  function ban() {
    const fpr = mem.fingerprint;
    const name = mem.name || "this member";
    S.modal = {
      kind: "confirm",
      title: `Ban ${name}?`,
      body: "They're removed now and can't rejoin, even with a new invite.",
      confirmLabel: "Ban",
      onConfirm: async () => {
        try {
          await api.banMember(S.activeGuildId, fpr);
          await refreshRightPanel();
          flash("Member banned");
        } catch (err) {
          flash(err);
        }
        S.modal = null;
      },
    };
    closeProfilePopover();
  }

  // Fingerprints already arrive space-grouped; re-chunking the raw string
  // counted those spaces as characters and produced "YXNO  YAD U MX G3" — and
  // this is the string two people read aloud to each other to verify a key.
  const fprShort = $derived(
    mem ? mem.fingerprint.replace(/\s+/g, "").replace(/(.{4})/g, "$1 ").trim() : "",
  );

  // Custom status split into emoji + text so each part can be styled.
  const statusParts = $derived(mem ? splitStatus(mem.status) : { emoji: "", text: "" });

  // The 🎂 chip is a per-VIEWER render: the member's "MM-DD" (no year — the
  // backend refuses to store one) compared against THIS client's local clock
  // when the card opens. Nothing is posted or announced on anyone's behalf,
  // so viewers in different timezones may briefly disagree about the day.
  const isBirthday = $derived.by(() => {
    if (!mem?.birthday) return false;
    const now = new Date();
    return mem.birthday === `${String(now.getMonth() + 1).padStart(2, "0")}-${String(now.getDate()).padStart(2, "0")}`;
  });
  // "🎮 <name>" is the GameShelf's now-playing convention — promote it from a
  // plain status line to the PLAYING block. The wire format stays an ordinary
  // custom status, so peers on older builds render it fine as-is.
  const playingGame = $derived(statusParts.emoji === "🎮" && statusParts.text ? statusParts.text : "");
  // The status string carries only the NAME; box art has to come from a shelf
  // this client can already see — theirs (rendered further down this card) or
  // our own. No match falls back to the generated-cover gradient.
  const playingCover = $derived.by(() => {
    if (!playingGame) return "";
    const lc = playingGame.toLowerCase();
    const hit = [...(mem?.games || []), ...(S.identity.games || [])].find(
      (g) => g.name.toLowerCase() === lc,
    );
    return hit?.cover || "";
  });

  // A peer on an older build fills its status with the "Artist — Title" line
  // when it has no manual status — don't render that twice here. Current
  // builds send the track in `activity` alone and leave the status to the user.
  const activityLine = $derived.by(() => {
    const a = mem?.activity;
    if (!a) return "";
    return a.artist ? `${a.artist} — ${a.title}` : a.title;
  });

  // Now-playing progress ticks locally: position snapshot + wall time since it
  // was taken, capped at the track length. One 1s interval, only while a card
  // with a duration is actually showing.
  let nowMs = $state(Date.now());
  $effect(() => {
    if (!mem?.activity?.durationMs) return;
    const id = setInterval(() => (nowMs = Date.now()), 1000);
    return () => clearInterval(id);
  });
  const actPosMs = $derived.by(() => {
    const a = mem?.activity;
    if (!a) return 0;
    const pos = (a.positionMs || 0) + (a.atMs ? nowMs - a.atMs : 0);
    return Math.max(0, a.durationMs ? Math.min(pos, a.durationMs) : pos);
  });
  const actPct = $derived(mem?.activity?.durationMs ? (actPosMs / mem.activity.durationMs) * 100 : 0);

  function fmtTime(ms) {
    const s = Math.floor(ms / 1000);
    const m = Math.floor(s / 60);
    return `${m}:${String(s % 60).padStart(2, "0")}`;
  }

  // What this member actually HOLDS. One list, drawn the same way whether or
  // not you can change it — the card's job is to say what is true, and only
  // then to offer the edit.
  const memberRoles = $derived(mem ? S.roles.filter((r) => mem.roleIds?.includes(r.id)) : []);
  // The rest of the guild's roles, which are what "Add role" can offer.
  const addableRoles = $derived(mem ? S.roles.filter((r) => !mem.roleIds?.includes(r.id)) : []);

  // Adding goes through a menu instead of a row of unheld pills. A pill that
  // looks like a badge but means "click to grant" is a permission control that
  // is ambiguous about current state, which is the one thing a permission
  // control may never be — the card was showing Cyra a Moderator pill she did
  // not have.
  function addRoleMenu(e) {
    openContextMenu(
      e,
      addableRoles.map((role) => ({
        label: role.name,
        swatch: role.color || "var(--text-faint)",
        onClick: () => toggleRole(role),
      })),
      { title: "Add a role" },
    );
  }

  // Best-effort "also in": peer DMs carry the other side's fingerprint, so
  // shared DMs are cheap to count. Guild member lists other than the active
  // guild's aren't loaded, so mutual guilds are skipped silently.
  const sharedDMs = $derived(
    mem && !mem.isSelf
      ? S.guilds.filter(
          (g) => g.kind === "dm" && g.dmPeer === mem.fingerprint && g.id !== S.activeGuildId,
        ).length
      : 0,
  );

  // Props: celebratory reactions (🏆 ⭐ 💯 ❤️ 👏) received on this member's
  // messages in the active guild, counted from OUR OWN replica's reaction
  // history — no wire format, so it's eventually consistent exactly the way
  // reaction counts already are. Fetched lazily when a card opens in a guild.
  let propsTally = $state(null);
  $effect(() => {
    const gid = S.profilePopover ? S.activeGuildId : "";
    propsTally = null;
    if (!gid || activeGuild()?.kind === "dm") return;
    const cached = propsCache.get(gid);
    if (cached) {
      propsTally = cached;
      return;
    }
    let stale = false;
    api
      .propsTally(gid)
      .then((t) => {
        propsCache.set(gid, t || {});
        if (!stale) propsTally = t || {};
      })
      .catch(() => {});
    return () => (stale = true);
  });
  const propsCount = $derived(mem && propsTally ? propsTally[mem.fingerprint] || 0 : 0);

  // The safety number stays off the resting card (it dominated the layout) but
  // is one tap away — NOT in the overflow menu, because revealing it is the
  // start of the app's only identity check and shouldn't hide behind chrome.
  let revealFpr = $state(false);

  // Secondary and destructive actions live behind ⋯ — the card keeps chat,
  // identity and roles. Items snapshot nothing: the card is held open while
  // the menu is up (see the window pointerdown guard), so handlers can keep
  // reading `mem` live exactly as the old inline buttons did.
  //
  // The ⋯ is drawn only when the list has something in it. It used to be drawn
  // for anyone but you while the list held only what nickname and moderation
  // rights allowed — none, in a DM — so the tap opened an empty menu.
  function overflowItems() {
    if (!mem) return [];
    const g = activeGuild();
    // Not inside the one conversation it would open.
    const inTheirDM = g?.kind === "dm" && g.dmPeer === mem.fingerprint;
    return [
      canNick && {
        label: mem.isSelf
          ? mem.username
            ? "Change guild nickname"
            : "Set guild nickname"
          : mem.username
            ? "Change their nickname"
            : "Give them a nickname",
        icon: "edit",
        onClick: startEditNick,
      },
      { sep: true },
      !mem.isSelf &&
        !inTheirDM && {
          label: "Message",
          icon: "send",
          onClick: () => {
            const fpr = mem.fingerprint;
            closeProfilePopover();
            startDM(fpr).catch((err) => flash(err));
          },
        },
      // The member list's label, so one action has one name.
      !mem.isSelf && {
        label: "Copy user ID",
        icon: "copy",
        onClick: () => {
          navigator.clipboard?.writeText(mem.fingerprint);
          flash("Copied user ID", "success");
        },
      },
      { sep: true },
      // The card's ⋯ and the member list's right-click render the SAME list
      // now. `closeCard` is the only thing that differs: a dialog opening
      // behind a popover that is still up is how the mute picker ended up
      // under the card it was launched from.
      ...moderationItems(mem, { close: closeCard }),
    ].filter(Boolean);
  }
  const hasOverflow = $derived(overflowItems().some((it) => !it.sep));
  function openOverflow(e) {
    openContextMenu(e, overflowItems(), { title: mem.name || "Member" });
  }

  // Copy the full fingerprint; the button flips to "Copied" briefly.
  let copied = $state(false);
  let copyTimer;
  async function copyFpr() {
    const full = mem.fingerprint;
    try {
      await navigator.clipboard.writeText(full);
    } catch {
      // Clipboard API unavailable (e.g. insecure context): textarea fallback.
      const ta = document.createElement("textarea");
      ta.value = full;
      ta.style.position = "fixed";
      ta.style.opacity = "0";
      document.body.appendChild(ta);
      ta.select();
      try {
        document.execCommand("copy");
      } finally {
        ta.remove();
      }
    }
    copied = true;
    clearTimeout(copyTimer);
    copyTimer = setTimeout(() => (copied = false), 1600);
  }
</script>

<!-- The ⋯ menu renders at the app root, outside .pop, so while it's up every
     interaction with it (its backdrop, its sheet, an item) must not count as
     "clicked outside the card" — the menu's actions read the card's member.
     Escape is not handled here at all any more: the card is a layer like any
     other, and whichever of it and the menu was opened last is the one back
     takes away. A toast is not outside either: "Removed Mentor from Juno ·
     Undo" is raised by this card, and pressing Undo used to put the role back
     and shut the card it was being put back on. (So did the mouseleave a
     touch screen emulates on the way to it: the sheet is not a hover card.) -->
<svelte:window
  onscroll={closeProfilePopover}
  onresize={closeProfilePopover}

  onpointerdown={(e) => {
    if (!S.profilePopover || popoverJustOpened()) return;
    if (e.target.closest(".pop-wrap, .cm, .cm-backdrop, .bs-sheet, .bs-scrim, .toasts")) return;
    closeProfilePopover();
  }}
/>

{#if S.profilePopover && mem}
  {#if S.isMobile}
    <!-- Sheet presentation gets a dimming scrim; tap it to dismiss. -->
    <button bind:this={scrimEl} class="pp-scrim" onclick={closeProfilePopover} aria-label="Close profile"></button>
  {/if}
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <div
    class="pop-wrap"
    class:sheet={S.isMobile}
    bind:this={card}
    style={S.isMobile ? "" : pos ? `left:${pos.left}px;top:${pos.top}px` : "opacity:0;pointer-events:none"}
    role="dialog"
    aria-label="{mem.name || 'Member'} profile"
    use:fieldEscape
    use:popoverFocus={!S.profilePopover.hover}
    onmouseenter={holdProfilePopover}
    onmouseleave={() => !S.isMobile && !S.contextMenu && scheduleCloseProfilePopover()}
  >
  <div
    class="pop"
    class:sheet={S.isMobile}
    bind:this={popEl}
  >
    <!-- Banner: a live preset scene wins, then an uploaded image, then the
         member's two theme colors as a gradient. It's tall, and the avatar
         straddles its bottom edge — the card is art, not empty background. -->
    <Banner
      banner={mem.banner}
      color={mem.color}
      color2={mem.color2}
      style={mem.style}
      class="banner"
    />
    <div class="head">
      <div class="av-wrap">
        {#if mem.color}
          <!-- A soft breathing halo in the member's theme colors. -->
          <span
            class="av-glow"
            style={`background:radial-gradient(circle, ${mem.color2 || mem.color} 0%, transparent 70%)`}
            aria-hidden="true"
          ></span>
        {/if}
        <Avatar
          name={mem.name || mem.fingerprint}
          emoji={mem.emoji}
          color={mem.color}
          image={mem.avatar}
          size={72}
          online={mem.online}
          presence={mem.presence}
        />
      </div>
      {#if mem.verified && !mem.isSelf}
        <span class="verified" title="You checked their safety code: this is really them">
          <Icon name="check" size={12} /> You verified them
        </span>
      {/if}
    </div>

    <div class="body">
      <div class="name-row">
        <strong style={S.prefs.roleNameColors && roleColorFor(mem.fingerprint) ? `color:${nameInk(roleColorFor(mem.fingerprint))}` : ""}
          >{mem.name || mem.fingerprint.slice(0, 9)}</strong
        >
        {#if mem.guard}<NameMark guard={mem.guard} />{/if}
        {#if mem.isSelf}<span class="tag">you</span>{/if}
        {#if mem.bot}<BotBadge owner={mem.botOwner} ownerName={mem.botOwnerName} />{:else if mem.declaresBot}<BotBadge claimed title="Says it is a bot; no moderator has marked it" />{/if}
        <!-- Roles are named once, in the Roles row below; a "mod" tag here
             was a third word for authority beside the role and the member
             list's section. Ownership is not a role, so it stays. -->
        {#if mem.isOwner}
          <span class="role-badge owner" title="Guild owner">Owner</span>
        {/if}
        {#if isBirthday}
          <span class="bday-chip">Birthday today</span>
        {/if}
      </div>
      {#if mem.username}<div class="username muted">{mem.username}</div>{/if}
      {#if guardLine.length}
        <p class="guard-line" data-testid="guard-line">
          {#each guardLine as p, i (i)}{#if p.name !== undefined}{#if p.other}<button
                  type="button"
                  class="guard-name"
                  onclick={(e) => openProfilePopover(p.other, e.currentTarget)}>{p.name}</button
                >{:else}<strong>{p.name}</strong>{/if}{:else}{p.text}{/if}{/each}
        </p>
      {/if}

      {#if mem.verified && mem.newDevice && !mem.isSelf}
        <!-- Verified, and a device has joined their account since: on its
             chain, so a fact, not a warning. Verifying again clears it. -->
        <div class="newdev"><Icon name="devices" size={12} /> {NEW_DEVICE_MARK}</div>
      {/if}
      {#if sharedDMs > 0}
        <div class="mutual muted">
          <Icon name="members" size={12} />
          {sharedDMs === 1 ? "1 shared DM" : `${sharedDMs} shared DMs`}
        </div>
      {/if}

      {#if playingGame}
        <!-- Now playing (manual, from the GameShelf's Play button): the music
             card's shape, tinted to the game instead of the accent. Replaces
             the plain status box — the status string IS this line. -->
        <div class="activity playing" style="--game-tint:hsl({gameHue(playingGame)} 45% 55%)">
          <div class="act-label"><Icon name="die" size={12} /> Playing</div>
          <div class="act-row">
            {#if playingCover}
              <img class="act-art game" src={playingCover} alt="" />
            {:else}
              <span class="act-art game ph-game" style={coverStyle(playingGame)}>
                <Icon name="die" size={18} />
              </span>
            {/if}
            <div class="act-meta">
              <div class="act-title" title={playingGame}>{playingGame}</div>
            </div>
          </div>
        </div>
      {:else if (statusParts.emoji || statusParts.text) && !(mem.activity && statusParts.text === activityLine)}
        <div class="status-box">
          {#if statusParts.emoji}<span class="status-emoji">{statusParts.emoji}</span>{/if}
          {#if statusParts.text}<span class="status-text">{statusParts.text}</span>{/if}
        </div>
      {/if}
      {#if mem.activity}
        <!-- Rich presence: live now-playing card (progress extrapolated locally
             from the broadcast position snapshot — no network ticking). Shown
             alongside the manual status, never instead of it. -->
        <div class="activity">
          <div class="act-label">
            <Icon name="speaker" size={12} /> Listening to music
          </div>
          <div class="act-row">
            <!-- Art renders by default: the backend only admits allowlisted
                 music-CDN URLs into profiles, so no arbitrary-host IP leak. -->
            {#if mem.activity.artUrl}
              <img class="act-art" src={mem.activity.artUrl} alt="" />
            {:else}
              <span class="act-art ph"><Icon name="headphones" size={18} /></span>
            {/if}
            <div class="act-meta">
              <div class="act-title" title={mem.activity.title}>{mem.activity.title}</div>
              {#if mem.activity.artist}<div class="act-artist">{mem.activity.artist}</div>{/if}
              {#if mem.activity.durationMs > 0}
                <div class="act-progress">
                  <div class="act-bar" style="width:{actPct}%"></div>
                </div>
                <div class="act-times">
                  <span>{fmtTime(actPosMs)}</span>
                  <span>{fmtTime(mem.activity.durationMs)}</span>
                </div>
              {/if}
            </div>
          </div>
        </div>
      {/if}

      {#if mem.bio}
        <div class="divider"></div>
        <div class="sec-label muted">About me</div>
        <div class="bio">{mem.bio}</div>
      {/if}

      {#if propsCount > 0}
        <!-- Hidden at zero: "0 props" reads as a judgment, absence doesn't. -->
        <div class="props muted" title="Celebratory reactions received on their messages in this guild">
          <Icon name="shStar" size={11} /> {propsCount} {propsCount === 1 ? "prop" : "props"}
        </div>
      {/if}

      <!-- Only a shelf with games on it: an empty "add your first game"
           prompt is the profile editor's business, not a card opened from a
           message. -->
      {#if (mem.games || []).length}
        <div class="divider"></div>
        <GameShelf games={mem.games || []} editable={mem.isSelf} onchange={saveGames} />
      {/if}

      {#if canNick && editingNick}
        <!-- Reached from the ⋯ menu; only the live editor earns card space. -->
        <form class="nick-box" onsubmit={saveNick}>
          <input
            bind:value={nickText}
            placeholder="Nickname for this guild"
            aria-label="Nickname for this guild"
            maxlength="64"
            disabled={nickBusy}
          />
          <button type="submit" class="primary nick-save" disabled={nickBusy || !!nickWhy}>Save</button>
        </form>
        {#if nickWhy}<p class="nick-why" role="status" data-testid="nick-why">{nickWhy}</p>{/if}
      {/if}

      {#if memberRoles.length || (canAssignRoles && addableRoles.length)}
        <div class="divider"></div>
        <div class="sec-label muted">Roles</div>
        <div class="role-pills">
          {#each memberRoles as role (role.id)}
            <span class="role-pill" class:editable={canAssignRoles} style="--role:{role.color || 'var(--text-faint)'}">
              <span class="role-dot"></span>
              {role.name}
              {#if canAssignRoles}
                <button
                  class="role-x tap-hit"
                  aria-label="Remove the {role.name} role"
                  onclick={() => toggleRole(role)}>×</button
                >
              {/if}
            </span>
          {/each}
          {#if !memberRoles.length}
            <span class="role-none muted">No roles</span>
          {/if}
          {#if canAssignRoles && addableRoles.length}
            <button class="role-add" aria-label="Add a role" onclick={addRoleMenu}>
              <Icon name="plus" size={11} /> Add
            </button>
          {/if}
        </div>
      {/if}

      {#if personas.length}
        <!-- MIGRATION-DISCORD 2.18: one quiet line per old name. -->
        <div class="divider"></div>
        {#each personas as p (p.author)}
          <PersonaSection link={p} />
        {/each}
      {/if}

      <div class="divider"></div>

      <div class="sec-head">
        <span class="sec-label muted">Safety number</span>
        {#if revealFpr}
          <button
            class="copy-btn"
            class:copied
            onclick={copyFpr}
            title="Copy the full safety number"
            aria-label="Copy safety number"
          >
            <Icon name={copied ? "check" : "copy"} size={11} />
            {copied ? "Copied" : "Copy"}
          </button>
        {:else}
          <!-- title carries the number, so a desktop hover peeks it — but the
               button is the real route: hover doesn't exist on a phone. -->
          <button
            class="copy-btn"
            onclick={() => (revealFpr = true)}
            title={fprShort}
            aria-label="Show safety number"
          >
            <Icon name="eye" size={11} /> Show
          </button>
        {/if}
      </div>
      {#if revealFpr}
        <code class="fpr">{fprShort}</code>
        {#if mem.isSelf}
          <p class="hint muted">Others confirm it's really you by comparing this out-of-band.</p>
        {:else if mem.verified}
          <p class="hint muted">You've verified this fingerprint — no one can impersonate them.</p>
        {:else}
          <p class="hint muted">Compare this with them over a call; if it matches, verify.</p>
          <!-- Verify lives behind the reveal on purpose: you cannot honestly
               confirm a number you haven't looked at. -->
          <button
            class="primary verify-btn"
            onclick={() => {
              const fingerprint = mem.fingerprint;
              const name = mem.name;
              closeProfilePopover();
              S.modal = { kind: "verify", fingerprint, name };
            }}>Verify with a QR code</button
          >
          <button class="ghost verify-btn" onclick={verify}>It matches, verify</button>
        {/if}
      {/if}

      {#if mem.isSelf}
        <!-- Your own card is now what the footer opens, so the way to change
             what's on it has to live here. -->
        <button
          class="primary verify-btn"
          onclick={() => {
            closeProfilePopover();
            S.modal = { kind: "profile" };
          }}>Edit profile</button
        >
      {/if}

      {#if !mem.isSelf}
        <form class="dm-box" onsubmit={sendDM}>
          <input
            bind:value={dmText}
            placeholder="Message @{mem.name || 'them'}"
            aria-label="Message {mem.name || 'them'}"
            disabled={dmBusy}
          />
          <button type="submit" class="primary dm-send" disabled={dmBusy} aria-label="Send message">
            <Icon name={dmBusy ? "spark" : "send"} size={15} />
          </button>
        </form>
      {/if}

    </div>
  </div>
    <!-- The two over-image controls are siblings of .pop, not children of it.
         .pop is its own stacking context, and leaving these inside it put
         banner art on top of the sheet's grip — the only visible way off the
         card on a phone. Out here they sit above the art. -->
    {#if S.isMobile}
      <!-- The grip DRAGS. It used to be a button that closed on click and did
           nothing at all under a pull, which is worse than having no handle:
           the one universal "grab me" affordance on the screen answered the
           gesture it invites by ignoring it. Same physics as every other sheet
           (lib/sheet.js). The click stays, for anyone who taps it. It rides on
           the banner art, so it's over-image chrome (light pill, dark shadow)
           rather than a themed surface. -->
      <button
        class="grip"
        use:sheetdrag={{
          sheet: () => card,
          scrim: () => scrimEl,
          scroller: () => popEl,
          onDismiss: closeProfilePopover,
        }}
        onclick={closeProfilePopover}
        aria-label="Close profile"
      ></button>
    {/if}
    {#if hasOverflow}
      <!-- Overflow menu: moderation, nickname and block live here so
           the resting card stays about the person. Rides the banner art, so
           over-image chrome like the grip, not a themed surface. -->
      <button class="more-btn" onclick={openOverflow} aria-label="More options" title="More options">
        <Icon name="dots" size={16} />
      </button>
    {/if}
  </div>
{/if}

<style>
  /* The wrapper carries the placement; the card carries the surface. The
     wrapper shrink-wraps the card, so the measurement the placement effect
     does is the card's own box. */
  .pop-wrap {
    position: fixed;
    z-index: 250;
    width: 272px;
    animation: pop-in var(--dur-enter) ease;
  }
  .pop {
    position: relative;
    z-index: 1;
    width: 100%;
    /* --bg-elevated, not --bg-1: this card floats over the message list, and
       thirty-one of the packs give --bg-1 an alpha so the backdrop shows
       through. A card lifted off the page is opaque — see the note over
       --bg-elevated in themepacks.css, which names popovers explicitly. */
    background: var(--bg-elevated, var(--bg-1));
    border: 1px solid var(--border);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-pop);
    overflow: hidden;
    /* Revealing the safety number can outgrow the viewport — cap and scroll
       inside instead of running off the bottom of the screen. */
    max-height: calc(100 * var(--dvh) - 16px);
    overflow-y: auto;
    overscroll-behavior: contain;
  }
  @keyframes pop-in {
    from {
      opacity: 0;
      transform: translateY(4px) scale(0.98);
    }
  }
  :global(:root[data-motion="reduced"]) .pop-wrap {
    animation: none;
  }
  /* ---- mobile: the same card as a bottom sheet ---- */
  .pp-scrim {
    position: fixed;
    inset: 0;
    background: var(--scrim);
    z-index: 400;
    border: none;
    animation: pp-fade var(--dur-enter) ease;
  }
  @keyframes pp-fade {
    from {
      opacity: 0;
    }
  }
  .pop-wrap.sheet {
    left: 0;
    right: 0;
    top: auto;
    bottom: 0;
    width: auto;
    z-index: 401;
    animation: pp-up 0.22s var(--ease-out);
  }
  .pop.sheet {
    /* dvh: the nickname and DM fields open the keyboard, and vh does not shrink
       for it in an Android WebView — the card kept sizing to the whole screen
       and put its own input underneath. */
    max-height: calc(84 * var(--dvh));
    overflow-y: auto;
    overscroll-behavior: contain;
    -webkit-overflow-scrolling: touch;
    border: none;
    border-radius: var(--radius-sheet) var(--radius-sheet) 0 0;
    padding-bottom: var(--safe-bottom);
  }
  @keyframes pp-up {
    from {
      transform: translateY(100%);
    }
  }
  .pop.sheet :global(.banner) {
    height: 130px;
  }
  /* 44px of tap area around a 40×5 pill — same pill as Modal's sheets. */
  .grip {
    position: absolute;
    top: 4px;
    left: 50%;
    transform: translateX(-50%);
    width: 64px;
    height: 44px;
    padding: 0;
    background: transparent;
    border: none;
    z-index: 4;
  }
  .grip::before {
    content: "";
    position: absolute;
    top: 6px;
    left: 12px;
    width: 40px;
    height: 5px;
    border-radius: 999px;
    background: rgba(255, 255, 255, 0.55);
    box-shadow: 0 1px 2px rgba(0, 0, 0, 0.45);
  }
  .pop.sheet .body {
    padding: 8px 18px 18px;
    gap: 6px;
  }
  .pop.sheet .name-row strong {
    font-size: var(--fs-title);
  }
  /* A role's × carries a 44px hit box (.tap-hit) around its 16px glyph; the
     chips stand far enough apart that the box never lands on "+ Add" or on
     the next chip's own ×. */
  .pop.sheet .role-pills {
    gap: var(--sp-3) var(--sp-4);
  }
  .pop.sheet .bio,
  .pop.sheet .status-text {
    font-size: var(--fs-ui);
  }
  /* A safety number is compared glyph by glyph against another device. It is
     the string in the app that least tolerates being squinted at. */
  .pop.sheet .fpr {
    font-size: var(--fs-body);
  }
  /* 16px inputs: stops iOS auto-zoom on focus, and finger-sized buttons. */
  .pop.sheet input {
    font-size: 16px;
    padding: 10px 12px;
  }
  .pop.sheet .verify-btn {
    min-height: 44px;
    font-size: 14px;
  }
  /* The copy control sits inline with the safety number and can't grow without
     pushing that block around, so pad the tap area instead. */
  .pop.sheet .copy-btn {
    position: relative;
  }
  .pop.sheet .copy-btn::after {
    content: "";
    position: absolute;
    inset: -13px -4px;
  }
  .pop.sheet .dm-send {
    width: 40px;
    height: 40px;
  }
  .pop :global(.banner) {
    height: 112px;
  }
  /* Over-image chrome (like the grip): a dark disc so it survives any banner.
     Visually 30px; the ::after squares the hit box off at --tap-min. */
  .more-btn {
    position: absolute;
    top: 10px;
    right: 10px;
    z-index: 4;
    display: grid;
    place-items: center;
    width: 30px;
    height: 30px;
    padding: 0;
    border: none;
    border-radius: 50%;
    background: rgba(0, 0, 0, 0.4);
    color: #fff;
  }
  .more-btn::after {
    content: "";
    position: absolute;
    inset: calc((var(--tap-min) - 100%) / -2);
  }
  .more-btn:hover {
    background: rgba(0, 0, 0, 0.6);
  }
  /* Avatar and name sit above the banner they straddle. */
  .head,
  .body {
    position: relative;
    z-index: 2;
  }
  .head {
    display: flex;
    align-items: flex-end;
    justify-content: space-between;
    padding: 0 14px;
  }
  .av-wrap {
    position: relative;
    width: fit-content;
    margin-top: -38px;
    padding: 3px;
    /* The punch-out ring the avatar sits in. It has to be the panel's own
       ground or it haloes against it. */
    background: var(--bg-elevated, var(--bg-1));
    border-radius: 50%;
    z-index: 1;
  }
  /* Breathing theme-colored halo behind the avatar — pure delight, no data. */
  .av-glow {
    position: absolute;
    inset: -12px;
    border-radius: 50%;
    opacity: 0.35;
    filter: blur(10px);
    animation: av-breathe 4s ease-in-out infinite;
    pointer-events: none;
  }
  @keyframes av-breathe {
    0%,
    100% {
      opacity: 0.22;
      transform: scale(0.94);
    }
    50% {
      opacity: 0.42;
      transform: scale(1.05);
    }
  }
  :global(:root[data-motion="reduced"]) .av-glow {
    animation: none;
    opacity: 0.25;
  }
  .verified {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    margin-bottom: var(--sp-1);
    padding: 2px 9px;
    font-size: var(--fs-small);
    font-weight: 600;
    border-radius: 999px;
    color: var(--ok-text);
    background: color-mix(in srgb, var(--ok) 14%, transparent);
    border: 1px solid color-mix(in srgb, var(--ok) 35%, transparent);
  }
  .newdev {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    font-size: var(--fs-small);
    color: var(--warn-text);
  }
  .body {
    padding: 6px 14px 14px;
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
  }
  .name-row {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
  }
  .name-row strong {
    /* Content, not chrome — deliberately off the UI scale. The sheet raises it
       to --fs-title, where the card is the whole screen. */
    font-size: 16px;
  }
  .tag {
    font-size: var(--fs-tiny);
    background: var(--bg-3);
    color: var(--text-muted);
    padding: 1px 6px;
    border-radius: var(--radius-md);
  }
  .username {
    font-size: var(--fs-compact);
    margin-top: -2px;
  }
  /* Birthday chip: same quiet shape as the "you" tag, emoji does the talking. */
  .bday-chip {
    font-size: var(--fs-ui);
    background: var(--bg-3);
    padding: 1px 6px;
    border-radius: var(--radius-md);
    line-height: 1.4;
  }
  .mutual {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    font-size: var(--fs-small);
  }
  /* Received props — a quiet count in the bio's neighborhood, not a badge. */
  .props {
    font-size: var(--fs-small);
    margin-top: 2px;
  }
  /* Their status is something they said, shown as text: on a dark well it
     looked like a field you could type into. */
  .status-box {
    display: flex;
    align-items: flex-start;
    gap: var(--sp-2);
    margin-top: var(--sp-1);
    color: var(--text-muted);
  }
  /* Now-playing card: art + track + a live progress bar. */
  .activity {
    margin-top: var(--sp-1);
    padding: 9px 10px 8px;
    background: var(--bg-2);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
  }
  /* PLAYING variant: same card, tinted to the game's generated-cover hue
     (GameShelf's title hash) instead of the accent. Eyebrow text blends
     toward --text so any hue stays readable on its own tint. */
  .activity.playing {
    background: var(--bg-2);
    border-color: var(--border);
  }
  .activity.playing .act-label {
    color: color-mix(in srgb, var(--game-tint) 55%, var(--text));
  }
  /* Game box art is portrait (2:3), not the music card's square. */
  .act-art.game {
    width: 36px;
    height: 52px;
    border-radius: var(--radius-sm);
  }
  .act-art.ph-game {
    display: grid;
    place-items: center;
    color: rgba(255, 255, 255, 0.85);
  }
  .act-label {
    display: flex;
    align-items: center;
    gap: 5px;
    font-size: var(--fs-tiny);
    font-weight: 700;
    color: var(--accent-hover);
    margin-bottom: 7px;
  }
  .act-row {
    display: flex;
    gap: 10px;
    align-items: center;
  }
  .act-art {
    width: 52px;
    height: 52px;
    border-radius: var(--radius-md);
    object-fit: cover;
    flex-shrink: 0;
    box-shadow: 0 2px 8px rgb(0 0 0 / 0.3);
  }
  .act-art.ph {
    display: grid;
    place-items: center;
    font-size: var(--fs-display);
    background: var(--bg-3);
  }
  .act-meta {
    flex: 1;
    min-width: 0;
  }
  .act-title {
    font-size: var(--fs-ui);
    font-weight: 600;
    color: var(--text);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .act-artist {
    font-size: var(--fs-compact);
    color: var(--text-muted);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .act-progress {
    margin-top: 6px;
    height: 4px;
    border-radius: 2px;
    background: color-mix(in srgb, var(--text-faint) 30%, transparent);
    overflow: hidden;
  }
  .act-bar {
    height: 100%;
    border-radius: 2px;
    background: var(--accent);
    /* One second because it is measuring one second: this bar IS the clock,
       so its duration is data, not styling. */
    transition: width 1s linear;
  }
  .act-times {
    display: flex;
    justify-content: space-between;
    font-size: var(--fs-tiny);
    font-variant-numeric: tabular-nums;
    color: var(--text-faint);
    margin-top: 3px;
  }
  .status-emoji {
    font-size: 16px;
    line-height: 1.25;
  }
  .status-text {
    font-size: var(--fs-ui);
    line-height: 1.4;
    color: var(--text);
    word-break: break-word;
  }
  .sec-label {
    font-size: var(--fs-tiny);
  }
  .sec-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-2);
  }
  .bio {
    font-size: var(--fs-compact);
    line-height: 1.45;
    white-space: pre-wrap;
    word-break: break-word;
    max-height: 120px;
    overflow-y: auto;
  }
  .role-badge {
    font-size: var(--fs-tiny);
    padding: 1px 6px;
    border-radius: var(--radius-md);
    font-weight: 600;
  }
  .role-badge.owner {
    background: color-mix(in srgb, var(--accent) 22%, transparent);
    color: var(--accent-hover);
  }
  .role-pills {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 5px;
    margin-top: 2px;
  }
  /* A held role is a FILLED chip in the role's own colour. The old treatment
     drew held and unheld with the same --bg-3 ground (the "on" rule reached
     for a --bg-4 that no theme defines), so the only difference between "is a
     moderator" and "could be made one" was a small ×. */
  .role-pill {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 3px 9px;
    font-size: var(--fs-compact);
    color: var(--text);
    background: color-mix(in srgb, var(--role) 22%, var(--bg-3));
    border: 1px solid color-mix(in srgb, var(--role) 45%, transparent);
    border-radius: 999px;
  }
  /* Room for the × only when there is one. */
  .role-pill.editable {
    padding-right: var(--sp-1);
  }
  .role-dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: var(--role, var(--text-faint));
    flex: none;
  }
  .role-none {
    font-size: var(--fs-compact);
  }
  .role-x {
    display: grid;
    place-items: center;
    width: 16px;
    height: 16px;
    padding: 0;
    background: transparent;
    border: none;
    border-radius: 50%;
    color: var(--text-muted);
    font-size: var(--fs-ui);
    line-height: 1;
  }
  @media (pointer: fine) {
    .role-x:hover {
      background: var(--danger-soft);
      color: var(--danger-text);
    }
  }
  /* Dashed, because this one IS an empty slot — the idiom the guild rail
     misuses for three real actions is exactly right here. */
  .role-add {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    padding: 3px 9px;
    font-size: var(--fs-compact);
    background: transparent;
    color: var(--text-muted);
    border: 1px dashed var(--border);
    border-radius: 999px;
  }
  @media (pointer: fine) {
    .role-add:hover {
      color: var(--accent-hover);
      border-color: var(--accent-hover);
      background: var(--bg-3);
    }
  }
  .guard-line {
    margin: var(--sp-1) 0 0;
    font-size: var(--fs-small, 13px);
    line-height: 1.45;
    color: var(--text-muted);
  }
  .guard-line strong,
  .guard-name {
    font-weight: 600;
    color: var(--text);
  }
  .guard-name {
    all: unset;
    cursor: pointer;
    font-weight: 600;
    color: var(--text);
    text-decoration: underline;
    text-decoration-color: color-mix(in srgb, currentColor 35%, transparent);
    text-underline-offset: 2px;
  }
  .guard-name:hover {
    text-decoration-color: currentColor;
  }
  .guard-name:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
    border-radius: 2px;
  }
  .nick-why {
    margin: var(--sp-1) 0 0;
    font-size: var(--fs-small, 13px);
    line-height: 1.4;
    color: var(--text-muted);
  }
  .nick-box {
    display: flex;
    gap: 6px;
    margin-top: 6px;
  }
  .nick-box input {
    flex: 1;
    padding: 7px 9px;
    font-size: var(--fs-ui);
    border-radius: var(--radius-sm);
  }
  .nick-save {
    padding: 0 12px;
    font-size: var(--fs-ui);
  }
  .divider {
    height: 1px;
    background: var(--border);
    margin: 8px 0 4px;
  }
  .copy-btn {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    padding: 2px 7px;
    font-size: var(--fs-small);
    background: var(--bg-3);
    color: var(--text-muted);
    border-radius: var(--radius-md);
  }
  .copy-btn:hover {
    color: var(--text);
  }
  .copy-btn.copied {
    color: var(--ok-text);
  }
  .fpr {
    font-family: ui-monospace, monospace;
    /* Revealed on demand now, so it can afford to be read-aloud legible
       instead of resting-layout small. */
    font-size: var(--fs-ui);
    letter-spacing: 0.04em;
    line-height: 1.5;
    word-break: break-word;
    background: var(--bg-0);
    border-radius: var(--radius-sm);
    padding: 6px 8px;
    color: var(--text);
  }
  .hint {
    font-size: var(--fs-small);
    line-height: 1.4;
    margin: 4px 0 0;
  }
  .verify-btn {
    margin-top: var(--sp-2);
    font-size: var(--fs-ui);
    padding: 7px;
  }
  .dm-box {
    display: flex;
    gap: 6px;
    margin-top: 10px;
    padding-top: 10px;
    border-top: 1px solid var(--border);
  }
  .dm-box input {
    flex: 1;
    padding: 8px 10px;
    font-size: var(--fs-ui);
    border-radius: var(--radius-sm);
  }
  .dm-send {
    flex: none;
    width: 32px;
    height: 32px;
    padding: 0;
    border-radius: 50%;
    display: grid;
    place-items: center;
  }
</style>
