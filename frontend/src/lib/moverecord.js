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
  // The same day or not is asked with one reference for both: against today,
  // a day of last year carries its year and would never match.
  return day(a, b) === day(b, b) ? day(b) : `${day(a, b)} to ${day(b)}`;
}

// What was brought over, as one line: the archive's messages and the
// mirror's, from the record's channels (or one channel).
export function broughtLine(channels) {
  let arch = 0;
  let mir = 0;
  for (const c of channels || []) {
    arch += c.archived || 0;
    mir += c.messages || 0;
  }
  const n = (v) => v.toLocaleString("en-US");
  if (arch && mir) return `${count(arch + mir, "message")}: ${n(arch)} from the archive, ${n(mir)} mirrored`;
  if (arch) return `${count(arch, "message")} from the archive`;
  if (mir) return `${count(mir, "message")} mirrored`;
  return "None on this device yet";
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
  else pts.push({ key: "now", word: r.paused ? "Paused" : "Live", date: "now", x: 1, open: true });
  let ran = r.paused && !r.ended ? at(r.paused) : 1;
  // A pause close to now is drawn at the end: a run line stopping a few
  // pixels short of the Paused dot read as a broken line (walkthrough 044).
  if (ran < 1 && ran > 0.92) {
    ran = 1;
    for (const p of pts) if (p.key === "paused") p.x = 1;
  }
  return { pts, ran };
}

// The strip's labels laid out on a strip `width` px wide, so none runs over
// another or past the edge. The first label hangs from the left end, the
// last from the right; a pause between is centred under its dot, nudged
// inward as long as it still sits under the dot. A pause with no room is
// folded into a neighbour: while paused, the end reads "Paused, since
// <its day>"; after the end, the nearer end's word takes it ("Started, then
// paused", "Paused, then ended"). Two end labels that cannot both fit make
// the strip one line. `measure` is a label's width in px.
export const LABEL_GAP = 12;
export function labelWidth(p) {
  return Math.ceil(Math.max(p.word.length * 7.4, p.date.length * 6.9)) + 6;
}
export function placeTimeline(line, width, measure = labelWidth) {
  if (!line || line.one) return line;
  const W = width > 0 ? width : 640;
  let pts = line.pts.map((p) => ({ ...p }));
  let first = pts[0];
  let last = pts[pts.length - 1];
  const mids = pts.slice(1, -1);
  const fits = () => measure(first) + measure(last) + LABEL_GAP <= W;
  for (const m of mids) {
    const wm = measure(m);
    const lo = measure(first) + LABEL_GAP;
    const hi = W - measure(last) - LABEL_GAP;
    const cx = m.x * W;
    const left = Math.min(Math.max(cx - wm / 2, lo), hi - wm);
    if (hi - lo >= wm && left <= cx - 6 && left + wm >= cx + 6) {
      m.left = left;
      m.width = wm;
      continue;
    }
    m.fold = true;
    if (last.key === "now") {
      last = { key: "paused", word: "Paused", date: `since ${m.date}`, x: 1 };
    } else if (m.x >= 0.5) {
      last = { ...last, word: "Paused, then ended" };
    } else {
      first = { ...first, word: "Started, then paused" };
    }
  }
  pts = [first, ...mids.filter((m) => !m.fold), last];
  if (!fits()) return { one: oneLine(line.pts), pts: [], ran: line.ran };
  first.align = "start";
  last.align = "end";
  return { pts, ran: line.ran };
}

// The strip said as one line, for a strip too narrow for its labels.
function oneLine(pts) {
  return pts
    .map((p, i) => {
      const word = p.key === "now" ? (p.word === "Live" ? "live now" : "still paused") : i ? p.word.toLowerCase() : p.word;
      return p.key === "now" ? word : `${word} ${p.date}`;
    })
    .join(" · ");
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

// foldRenames keeps each unlinked name once (walkthrough 060: Amina in Not
// linked, grey, and again in Name changes, in her colour). A rename of a
// name nobody is linked to rides on its Not linked entry as "now amina.k";
// Name changes keeps the renames of linked names and of personas the table
// has not taken in. Returns { faces, renames }.
export function foldRenames(rec) {
  const top = rec?.unclaimedTop || [];
  const shown = new Set(top.filter((n) => n.author >= 0).map((n) => n.author));
  const now = new Map();
  const renames = [];
  for (const r of rec?.renames || []) {
    if (r.author >= 0 && !r.member && shown.has(r.author) && r.names?.length > 1) {
      now.set(r.author, r.names[r.names.length - 1].name);
      continue;
    }
    renames.push(r);
  }
  const faces = top.map((n) => {
    const later = n.author >= 0 ? now.get(n.author) : "";
    return later && later !== n.name ? { ...n, now: later } : n;
  });
  return { faces, renames };
}
