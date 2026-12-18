// ONE moderation menu, wherever a member is on screen.
//
// There used to be two, on the same object, with different action sets, and
// the complete one was the hidden one: right-clicking a member — the natural
// gesture — offered View profile / Copy user ID / Transfer ownership / Name as
// heir / Remove from guild, while Mute and Ban lived behind an unlabelled 30px
// dots button painted on top of the profile card's decorative art. This module
// is the single list; the card's `⋯`, the member list's context menu and the
// members table's row overflow all render it.
//
// It also settles the naming. "Remove from guild" and "Kick" were the same
// operation under two words in two places. The verb is KICK everywhere a human
// reads it — short, unambiguous, and the word people already use — while the
// governance op stays `remove_member`, because that is a signed record on
// forty devices and renaming it would be a wire change for a synonym.
import {
  S,
  activeGuild,
  flash,
  refreshRightPanel,
  closeProfilePopover,
  isBlocked,
  blockUser,
  unblockUser,
} from "./state.svelte.js";
import { api } from "./api.js";
import { PERM, PERM_ALL, has, adminRoleOf, permLabels } from "./perms.js";
import { MUTE_NO_END, mutedTitle } from "./muteend.js";

// The durations the picker offers. A mute is a cool-off, and the shape of a
// cool-off is minutes-to-days: sixty seconds for "stop typing", a week for
// "come back when the thread is over". A longer TIMEOUT is really a kick, and
// saying so is better than one nobody remembers setting. The exception is the
// mute that is not a timeout at all — a bot made listen-only, say — which is
// "No end", last, and lasts until someone unmutes.
export const MUTE_DURATIONS = [
  { minutes: 1, label: "60 seconds" },
  { minutes: 5, label: "5 minutes" },
  { minutes: 10, label: "10 minutes" },
  { minutes: 60, label: "1 hour" },
  { minutes: 1440, label: "1 day" },
  { minutes: 10080, label: "1 week" },
  { minutes: MUTE_NO_END, label: "No end" },
];

export function muteDurationLabel(minutes) {
  if (minutes < 0) return "no end";
  const hit = MUTE_DURATIONS.find((d) => d.minutes === minutes);
  if (hit) return hit.label;
  if (minutes >= 1440) return `${Math.round(minutes / 1440)} days`;
  if (minutes >= 60) return `${Math.round(minutes / 60)} hours`;
  return `${minutes} minutes`;
}

export function isMemberMuted(mem) {
  return !!mem && mem.mutedUntil > Date.now() / 1000;
}

// ---- the actions ----------------------------------------------------------

export async function muteMember(mem, minutes, reason) {
  try {
    await api.muteMember(S.activeGuildId, mem.fingerprint, minutes, reason || "");
    await refreshRightPanel();
    flash(minutes < 0 ? "Muted until unmuted" : `Muted for ${muteDurationLabel(minutes)}`, "success");
  } catch (err) {
    flash(err);
  }
}

export async function unmuteMember(mem) {
  try {
    await api.unmuteMember(S.activeGuildId, mem.fingerprint);
    await refreshRightPanel();
    flash("Unmuted", "success");
  } catch (err) {
    flash(err);
  }
}

export async function setBotMark(mem, bot) {
  const name = mem.name || "this member";
  try {
    await api.markBot(S.activeGuildId, mem.fingerprint, bot);
    await refreshRightPanel();
    flash(bot ? `${name} is marked as a bot` : `${name} is no longer marked as a bot`, "success");
  } catch (err) {
    flash(err);
  }
}

export function confirmKick(mem, after) {
  const fpr = mem.fingerprint;
  const name = mem.name || "this member";
  S.modal = {
    kind: "confirm",
    title: `Kick ${name}?`,
    body: "They lose access now but can rejoin with a new invite.",
    confirmLabel: "Kick",
    reasonLabel: "Reason",
    reasonPlaceholder: "For the moderation log",
    onConfirm: async (reason) => {
      try {
        await api.removeMember(S.activeGuildId, fpr, reason);
        await refreshRightPanel();
        flash(`${name} was kicked`, "success");
        after?.();
      } catch (err) {
        flash(err);
      }
      S.modal = null;
    },
  };
}

export function confirmBan(mem, after) {
  const fpr = mem.fingerprint;
  const name = mem.name || "this member";
  // A ban also ends their links to the history and holds those names
  // (MIGRATION-DISCORD 2.18): said as a consequence, before it happens.
  const held = Object.values(S.chronLinks || {}).filter((l) => l.member === fpr).map((l) => l.name);
  const names = held.length > 2 ? `${held.slice(0, 2).join(", ")} and ${held.length - 2} more` : held.join(" and ");
  S.modal = {
    kind: "confirm",
    title: `Ban ${name}?`,
    body:
      "They're removed now and can't rejoin, even with a new invite." +
      (held.length ? ` Their name comes off the messages written as ${names}, and ${held.length === 1 ? "that name is" : "those names are"} held back.` : ""),
    confirmLabel: "Ban",
    reasonLabel: "Reason",
    reasonPlaceholder: "For the moderation log and the ban list",
    onConfirm: async (reason) => {
      try {
        await api.banMember(S.activeGuildId, fpr, reason);
        await refreshRightPanel();
        flash(`${name} was banned`, "success");
        after?.();
      } catch (err) {
        flash(err);
      }
      S.modal = null;
    },
  };
}

export function openMuteDialog(mem) {
  S.modal = { kind: "mute", member: mem };
}

// "Make admin": assign the guild's admin role (adminRoleOf — reusing a role
// already called Admin rather than minting a twin), or create one when there is
// none. Granting asks first and names what it hands over: it is kick, ban,
// roles and the guild in one click, and the other moderation actions already
// confirm. Removing does not ask. Only offered to someone whose op would
// actually stick (owner, or a holder of every permission).
export function toggleAdmin(mem) {
  const adminRole = adminRoleOf(S.roles);
  const grant = !(adminRole && mem?.roleIds?.includes(adminRole.id));
  if (!grant) return applyAdmin(mem, adminRole, false);
  const name = mem?.name || "this member";
  const perms = permLabels(adminRole ? adminRole.perms : PERM_ALL).join(", ");
  S.modal = {
    kind: "confirm",
    title: `Make ${name} an admin?`,
    body: `They get the ${adminRole ? `“${adminRole.name}”` : "Admin"} role: ${perms}.`,
    confirmLabel: "Make admin",
    onConfirm: async () => {
      S.modal = null;
      await applyAdmin(mem, adminRole, true);
    },
  };
}

async function applyAdmin(mem, adminRole, grant) {
  try {
    let role = adminRole;
    if (!role) {
      await api.upsertRole(S.activeGuildId, "", "Admin", "#e0a63c", PERM_ALL, 100);
      S.roles = (await api.roles(S.activeGuildId)) || [];
      role = adminRoleOf(S.roles);
    }
    if (!role) throw new Error("Couldn't create the Admin role.");
    const gid = S.activeGuildId;
    await api.assignRole(gid, mem.fingerprint, role.id, grant);
    await refreshRightPanel();
    if (grant) flash(`${mem.name || "Member"} is now an admin`, "success");
    // Removing does not ask, so it can be taken back (see the card's role ×).
    else
      flash(`Removed ${role.name} from ${mem.name || "this member"}`, "info", {
        label: "Undo",
        run: () =>
          api
            .assignRole(gid, mem.fingerprint, role.id, true)
            .then(() => gid === S.activeGuildId && refreshRightPanel())
            .catch((err) => flash(err)),
      });
  } catch (err) {
    flash(err);
  }
}

// ---- the menu -------------------------------------------------------------

// moderationItems returns the ContextMenu item list for one member. `close`
// runs before anything that opens a dialog, so a popover holding the menu gets
// out of the way. Every gate is computed here, once, which is what makes the
// two surfaces provably identical rather than identical by inspection.
export function moderationItems(mem, { close } = {}) {
  const g = activeGuild();
  if (!mem) return [];
  const go = (fn) => () => {
    close?.();
    fn();
  };
  // Block is yours, not the guild's: it needs no rights and belongs wherever
  // the person is, a DM included. Leaving it out there emptied the card's ⋯.
  const blocked = isBlocked(mem.fingerprint);
  const block = !mem.isSelf && {
    label: blocked ? "Unblock" : "Block",
    icon: blocked ? "eye" : "eyeOff",
    onClick: go(() => (blocked ? unblockUser(mem.fingerprint, mem.name) : blockUser(mem.fingerprint, mem.name))),
  };
  if (!g || g.kind === "dm") return [block].filter(Boolean);
  const myPerms = g.myPerms || 0;
  // Equal or senior roles are out of reach (the core refuses too). A member
  // view from a build without the flag reads as reachable, as before.
  const canModerate = !mem.isSelf && !mem.isOwner && (g.isOwner || g.canManage) && mem.outranked !== false;
  const canMute = canModerate && has(myPerms, PERM.MUTE_MEMBERS);
  const canMakeAdmin = !mem.isSelf && (g.isOwner || has(myPerms, PERM_ALL));
  const adminRole = adminRoleOf(S.roles);
  const isAdmin = !!adminRole && !!mem.roleIds?.includes(adminRole.id);
  const muted = isMemberMuted(mem);
  const canMarkBot = !mem.isSelf && !mem.isOwner && !!g.channelAccess && !!g.isOwner;

  return [
    canMakeAdmin && {
      label: isAdmin ? "Remove admin" : "Make admin",
      icon: "crown",
      onClick: go(() => toggleAdmin(mem)),
    },
    canMute && {
      label: muted ? "Unmute" : "Mute…",
      // When it would lift by itself, if ever: "Muted until unmuted" is the
      // one a moderator most needs to see before deciding.
      sub: muted ? mutedTitle(mem.mutedUntil) : undefined,
      icon: muted ? "micOff" : "mic",
      onClick: go(() => (muted ? unmuteMember(mem) : openMuteDialog(mem))),
    },
    // The bot mark is what "keep bots out" acts on (app/chanaccess.go). The
    // member's own claim is shown as the hint, never acted on by itself.
    canMarkBot && {
      label: mem.bot ? "Unmark as bot" : "Mark as bot",
      sub: !mem.bot && mem.declaresBot ? "Says it is a bot" : undefined,
      icon: "apps",
      onClick: go(() => setBotMark(mem, !mem.bot)),
    },
    (canMakeAdmin || canMute || canMarkBot) && { sep: true },
    canModerate && { label: "Kick", icon: "door", onClick: go(() => confirmKick(mem)) },
    canModerate && {
      label: "Ban",
      icon: "trash",
      danger: true,
      onClick: go(() => confirmBan(mem)),
    },
    block,
  ].filter(Boolean);
}

// closeCard is the `close` a profile card passes: the menu items are shared,
// the dismissal is not.
export const closeCard = () => closeProfilePopover();
