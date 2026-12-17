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
