// The new-guild setup checklist's memory: one localStorage key per guild,
// written when THIS device creates the guild and removed when the card is
// dismissed or finished.
//
// Deliberately local and deliberately per device. It is a nudge about a first
// session, not a fact about the guild, so it has no business on the wire —
// and a member who joins a guild someone else made must never be handed the
// owner's checklist.
//
// The record also latches the one step that cannot be re-derived. "Have you
// written a welcome message" reads as YES the moment anything is in the
// guild, and a templated guild arrives holding five "created this channel"
// system rows. Counting rows was the first attempt and it ticked the box
// before the owner had typed a word. So the card watches the open channel for
// a message THIS account actually wrote, and latches it here — a fact about
// what you did, not an inference from a total.

import { acct } from "./pagestore.js";

const KEY = (guildID) => `setup:${guildID}`;

// localStorage throws in a private window with site data blocked, and the app
// is expected to keep working there — a missing nudge is not a failure state.
function safe(fn, fallback) {
  try {
    return fn();
  } catch {
    return fallback;
  }
}

function read(guildID) {
  return safe(() => {
    const raw = acct.getItem(KEY(guildID));
    if (raw === null) return null;
    // "1" is the shape the first version wrote; treat it as an armed record
    // with nothing latched rather than as corruption.
    if (raw === "1") return { welcome: false, invite: false };
    const v = JSON.parse(raw);
    return v && typeof v === "object" ? v : { welcome: false, invite: false };
  }, null);
}

function write(guildID, rec) {
  safe(() => acct.setItem(KEY(guildID), JSON.stringify(rec)));
}

export function armGuildSetup(guildID) {
  if (!guildID) return;
  write(guildID, { welcome: false, invite: false });
}

export function isGuildSetupArmed(guildID) {
  if (!guildID) return false;
  return read(guildID) !== null;
}

export function setupWelcomeDone(guildID) {
  return !!read(guildID)?.welcome;
}

export function markSetupWelcome(guildID) {
  const rec = read(guildID);
  if (!rec || rec.welcome) return false;
  write(guildID, { ...rec, welcome: true });
  return true;
}

export function setupInviteDone(guildID) {
  return !!read(guildID)?.invite;
}

export function markSetupInvite(guildID) {
  const rec = read(guildID);
  if (!rec || rec.invite) return false;
  write(guildID, { ...rec, invite: true });
  return true;
}

export function dismissGuildSetup(guildID) {
  if (!guildID) return;
  safe(() => acct.removeItem(KEY(guildID)));
}

// Whether the card's step list is open. Kept in the same record, so it goes
// when the card does. Open until the owner folds it.
export function setupOpen(guildID) {
  const rec = read(guildID);
  return !!rec && rec.open !== false;
}

export function setSetupOpen(guildID, open) {
  const rec = read(guildID);
  if (!rec) return;
  write(guildID, { ...rec, open: !!open });
}

// The steps, as data: what the card lists and what counts. Icon and name,
// channels, roles and people are the guild; importing from Discord is a way
// to arrive with a past, offered but not counted, since most guilds start
// without one.
//
//   g        the guild view (icon, channels)
//   facts    { roles, invited, imported } — the active guild's role count,
//            the latched invite step, whether an archive is attached
export function setupSteps(g, facts = {}) {
  if (!g) return [];
  const topLevel = (g.channels || []).filter((c) => !c.parent).length;
  return [
    { id: "face", label: "Icon and name", sub: "What everyone sees in their rail", icon: "image", done: !!g.icon },
    // An import brings its channels: matched or made, they are set up
    // (walkthrough 001–007: "0 of 4" with the import ticked).
    {
      id: "channels",
      label: "Channels",
      sub: facts.imported ? "Brought over with the history" : "Add channels, or use a template",
      icon: "hash",
      done: topLevel > 1 || !!facts.imported,
    },
    { id: "roles", label: "Roles", sub: "Who can do what", icon: "spark", done: (facts.roles || 0) > 0 },
    { id: "invite", label: "Invite people", sub: "Send people a code", icon: "personPlus", done: !!facts.invited },
    {
      id: "import",
      label: "Import from Discord",
      // Says what the move has done, not what it could do.
      sub: facts.mirroring
        ? `Mirroring ${facts.mirroring}`
        : facts.imported
          ? "History brought over"
          : "Bring a Discord guild's history with you",
      icon: "download",
      done: !!facts.imported || !!facts.mirroring,
      optional: true,
    },
  ];
}

// progress counts the steps that count: { done, total, frac }.
export function setupProgress(steps) {
  const counted = (steps || []).filter((s) => !s.optional);
  const done = counted.filter((s) => s.done).length;
  return { done, total: counted.length, frac: counted.length ? done / counted.length : 0 };
}
