// The move record (docs/DISCORD-BRIDGE.md 14.2): the words the Discord page
// draws from the core's MoveRecord. The core decides every fact; this only
// writes them as sentences.

import { has, PERM } from "./perms.js";

const MONTHS = ["January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"];

// Admins: the owner and members with Manage guild. The core checks it too.
export function moveRecordAdmin(guild) {
  return !!guild && (!!guild.isOwner || has(guild.myPerms || 0, PERM.MANAGE_GUILD));
}

// A day, in full the first time and without the year when it is the year of
// `near` (unix seconds) or of today.
export function day(sec, near) {
  if (!sec) return "";
  const d = new Date(sec * 1000);
  const ref = new Date((near || Date.now() / 1000) * 1000);
  const base = `${d.getDate()} ${MONTHS[d.getMonth()]}`;
  return d.getFullYear() === ref.getFullYear() ? base : `${base} ${d.getFullYear()}`;
}

// The record's dates as one line: started, paused, ended.
export function datesLine(r) {
  if (!r?.started) return "";
  const parts = [`Started ${day(r.started, 1)}`];
  if (r.paused) parts.push(`paused ${day(r.paused, r.started)}`);
  if (r.ended) parts.push(`ended ${day(r.ended, r.started)}`);
  return parts.join(" · ");
}

export function count(n, one, many) {
  return `${(n || 0).toLocaleString("en-US")} ${n === 1 ? one : many || `${one}s`}`;
}

// A channel's span: "12 March to 2 January 2027", or one day.
export function spanLine(c) {
  if (!c?.messages) return "none on this device";
  const a = Math.floor(c.first / 1000);
  const b = Math.floor(c.last / 1000);
  const da = day(a, b);
  const db = day(b);
  return da === db ? db : `${da} to ${db}`;
}

// A rename's steps: the names in order, and for each step after the first
// whether it came after the name was linked to the member.
export function renameSteps(r) {
  const names = r?.names || [];
  return names.map((n, i) => ({
    name: n.name,
    at: n.at || 0,
    first: i === 0,
    afterLink: i > 0 && !!r.linked && !!n.at && n.at > r.linked,
  }));
}

// How many names are not shown in the unclaimed list.
export function moreUnclaimed(r) {
  return Math.max(0, (r?.unclaimed || 0) - (r?.unclaimedTop?.length || 0));
}

// The timeline strip: the mirror's start, its pause and its end placed along
// one line, from the start to the end (or to now while it runs). Each point
// has its place x in 0..1, a word and a date. `live` is the part that ran.
// A mirror that started and ended on one day has no span to draw: `one` is
// then its single line ("Started and ended 17 December") and pts is empty.
export function timeline(r, now = Date.now() / 1000) {
  if (!r?.started) return null;
  const a = r.started;
  if (r.ended && sameDay(a, r.ended)) {
    const words = r.paused ? "Started, paused and ended" : "Started and ended";
    return { one: `${words} ${day(a)}`, pts: [], ran: 1 };
  }
  const b = Math.max(a + 1, r.ended || now);
  const at = (t) => Math.min(1, Math.max(0, (t - a) / (b - a)));
  const pts = [{ key: "started", word: "Started", date: day(a, 1), x: 0 }];
  if (r.paused) pts.push({ key: "paused", word: "Paused", date: day(r.paused, a), x: at(r.paused) });
  if (r.ended) pts.push({ key: "ended", word: "Ended", date: day(r.ended, a), x: 1 });
  else pts.push({ key: "now", word: r.paused ? "Still paused" : "Live", date: "now", x: 1, open: true });
  return { pts, ran: r.paused && !r.ended ? at(r.paused) : 1 };
}

function sameDay(a, b) {
  const x = new Date(a * 1000);
  const y = new Date(b * 1000);
  return x.getFullYear() === y.getFullYear() && x.getMonth() === y.getMonth() && x.getDate() === y.getDate();
}

// Roles as the member list draws them: highest first, each a name and the
// colour its dot takes ("" for none). From a member's role ids and the
// guild's roles (highest first already).
export function memberRoles(roleIds, roles) {
  if (!roleIds?.length || !roles?.length) return [];
  return roles.filter((r) => roleIds.includes(r.id)).map((r) => ({ name: r.name, color: r.color || "" }));
}
