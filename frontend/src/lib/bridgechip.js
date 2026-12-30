// The Discord bridge as members see it (docs/DISCORD-BRIDGE.md 9.4): the
// live chip in a mirrored channel's header, and the read-only composer.
// Pure functions of the policy and status views the core hands over
// (internal/app/bridgestart.go), so the states can be tested without a page.

// A status older than this means the computer running the mirror is off or
// Concord is closed there (1.3): the bridge republishes every five minutes
// even when nothing changed.
export const OFFLINE_AFTER_MS = 12 * 60 * 1000;

// roomOf is the policy's room for a channel here, or null.
export function roomOf(policy, channelId) {
  if (!policy || !channelId) return null;
  return (policy.rooms || []).find((r) => r.channel === channelId) || null;
}

function dayLabel(unixSec) {
  return new Date(unixSec * 1000).toLocaleDateString(undefined, { day: "numeric", month: "short" });
}

function clock(unixSec) {
  return new Date(unixSec * 1000).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
}

// ago is a short span: "40 s", "12 min", "2 h", "3 d".
export function ago(ms) {
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 60) return `${s} s`;
  const m = Math.round(s / 60);
  if (m < 60) return `${m} min`;
  const h = Math.round(m / 60);
  if (h < 48) return `${h} h`;
  return `${Math.round(h / 24)} d`;
}

function count(n) {
  return Number(n).toLocaleString("en-US");
}

// mirrorEnded: the owner ended the mirror (docs/DISCORD-BRIDGE.md 14.1).
// From then on the guild is drawn as a plain guild with its history: no
// chip, no state line, no seam, no link lines.
export function mirrorEnded(policy) {
  return policy?.state === "off";
}

// startedAt is when this mirror started (unix seconds): the earliest start
// of a room still mirrored (a reconnect leaves the old mirror's rooms ended;
// a channel adopted later is not a new start), 0 when none says.
export function startedAt(policy) {
  let t = 0;
  for (const r of policy?.rooms || []) if (r.mode !== "ended" && r.since > 0 && (!t || r.since < t)) t = r.since;
  return t;
}

// chipFor is the chip for a channel, or null when the channel is not
// mirrored, or no longer is: its room ended, or the whole mirror did (14.1).
// kind is one of connecting, live, bridged, catching, waiting, paused,
// offline, problem. ownerName names who paused it.
export function chipFor(policy, status, channelId, nowMs, ownerName = "The owner") {
  const room = roomOf(policy, channelId);
  if (!room) return null;
  return line(policy, room, status, channelId, nowMs, ownerName);
}

// stateLine is the mirror's state as a whole, for the status page (9.3):
// the chip without a channel.
// It adds when the bridge last reported, as "synced 2 min ago".
export function stateLine(policy, status, nowMs, ownerName = "The owner") {
  if (!policy) return null;
  const l = line(policy, { mode: "mirror" }, status, null, nowMs, ownerName);
  if (!l) return null;
  if (status && (l.kind === "live" || l.kind === "catching" || l.kind === "waiting")) {
    l.synced = `synced ${ago(nowMs - status.at * 1000)} ago`;
  }
  return l;
}

// catchingUp sums the rooms still catching up: their messages applied so
// far and queued, and how many rooms.
export function catchingUp(status) {
  let messages = 0;
  let rooms = 0;
  for (const rs of Object.values(status?.rooms || {})) {
    if (rs.state !== "catching-up") continue;
    rooms++;
    messages += (rs.caught || 0) + (rs.behind || 0);
  }
  return { messages, rooms };
}

function line(policy, room, status, channelId, nowMs, ownerName) {
  // An ended room, or a mirror the owner ended, is an ordinary channel:
  // nothing to say about a copy that no longer runs.
  if (room.mode === "ended" || mirrorEnded(policy)) return null;
  // The policy is the owner's word and reaches members directly, so a
  // pause shows at once, before the bridge's own status says so.
  if (policy.state === "paused") {
    const at = policy.pausedAt || 0;
    return {
      kind: "paused",
      label: "Mirror paused",
      tip: `${ownerName} paused the mirror${at ? ` on ${dayLabel(at)}` : ""}. Messages from Discord will appear when it resumes.`,
    };
  }
  // Just started, and the bridge has not reported yet: one calm state, not
  // "offline" before it has had the chance to be on. A report from before
  // the start (an ended mirror's, served again on a reconnect) is none.
  const since = startedAt(policy);
  if (status && since && status.at < since) status = null;
  const age = status ? nowMs - status.at * 1000 : Infinity;
  if (!status && since && nowMs - since * 1000 < OFFLINE_AFTER_MS) {
    return {
      kind: "connecting",
      label: "Connecting…",
      tip: "The mirror is starting. Messages from Discord will appear in a moment.",
    };
  }
  if (!status || age > OFFLINE_AFTER_MS) {
    return {
      kind: "offline",
      label: status ? `Mirror offline · ${ago(age)}` : "Mirror offline",
      tip: status
        ? `The computer that runs the mirror has been off since ${clock(status.at)}. Nothing is lost; messages will appear when it is back.`
        : startedAt(policy)
          ? "The computer that runs the mirror has not reported since the mirror started. Nothing is lost; messages will appear when it does."
          : "The mirror has not started yet. Messages from Discord will appear when it does.",
    };
  }
  if (status.state === "problem") {
    return {
      kind: "problem",
      label: "Mirror needs attention",
      tip: "The mirror has a problem the owner has to fix. Nothing is lost; messages will appear when it is fixed.",
    };
  }
  const rs = channelId ? (status.rooms || {})[channelId] || null : null;
  const state = rs ? rs.state : status.state;
  if (state === "catching-up") {
    let tip = "Fetching what was said on Discord while the mirror was off.";
    if (rs?.stuck) {
      tip = `This channel has fetched nothing from Discord since ${clock(rs.stuck)}. The mirror keeps trying; the other channels are live.`;
    }
    if (channelId) {
      const n = (rs?.caught || 0) + (rs?.behind || 0);
      return { kind: "catching", label: n > 0 ? `Catching up: ${count(n)} ${n === 1 ? "message" : "messages"}` : "Catching up", tip };
    }
    const { messages, rooms } = catchingUp(status);
    const where = `${count(rooms)} channel${rooms === 1 ? "" : "s"}`;
    return {
      kind: "catching",
      label: messages > 0 ? `Catching up: ${count(messages)} ${messages === 1 ? "message" : "messages"} in ${where}` : rooms ? `Catching up in ${where}` : "Catching up",
      tip,
    };
  }
  if (state === "waiting") {
    return {
      kind: "waiting",
      label: "Waiting for Discord",
      tip: "Discord isn't answering the mirror. It tries again by itself; nothing is lost.",
    };
  }
  if (room.mode === "twoway") {
    return {
      kind: "bridged",
      label: "Bridged with Discord",
      tip: "Messages here are also sent to Discord, where they are not end-to-end encrypted.",
    };
  }
  const last = rs?.last || status.last || 0;
  return {
    kind: "live",
    label: "Mirrored from Discord",
    tip: last
      ? `New messages from Discord appear here as they are written. Last one ${ago(nowMs - last * 1000)} ago.`
      : "New messages from Discord appear here as they are written.",
  };
}

// mirrorOnlyNote is the line that replaces the composer in a channel that
// is mirrored from Discord and not open to posting here, or "". A channel
// whose mirror ended is an ordinary channel again. The owner always keeps
// his composer, live or paused: the core's mirror-only rule lets the owner
// through (mirrorOnlyRefuses), and a composer that came and went with the
// pause, saying nothing, read as broken (walkthrough 023–027, 046–050).
export function mirrorOnlyNote(policy, channelId, isOwner = false) {
  const room = roomOf(policy, channelId);
  if (!room || room.mode !== "mirror" || room.local || policy.state === "off" || isOwner) return "";
  if (policy.state === "paused") return "The conversation is still on Discord. This copy is paused.";
  return "The conversation is still on Discord. This is a live copy.";
}

// ownerMirrorNote is the owner's placeholder in a mirror-only channel while
// the mirror runs or is paused, or "": what he writes stays here and is not
// sent to Discord. Short on a phone, where the long form was cut mid-word
// ("Message #general · not s", walkthrough 048).
export function ownerMirrorNote(policy, channelId, channelName, isOwner, { short = false } = {}) {
  const room = roomOf(policy, channelId);
  if (!isOwner || !room || room.mode !== "mirror" || room.local || policy.state === "off") return "";
  return short ? "Not sent to Discord" : `Message #${channelName} · not sent to Discord`;
}
// ownerMirrorNotes is every form of that placeholder, longest first, for a
// composer to take the longest that fits its width: the channel's name when
// there is room, and never a sentence cut mid-word (walkthrough 048).
export function ownerMirrorNotes(policy, channelId, channelName, isOwner) {
  const full = ownerMirrorNote(policy, channelId, channelName, isOwner);
  if (!full) return [];
  return [full, `#${channelName} · not sent to Discord`, "Message · not sent to Discord", `#${channelName} · not on Discord`, "Here only, not on Discord", "Here, not on Discord"];
}
// pausedOwnerNote is the old name of ownerMirrorNote.
export const pausedOwnerNote = ownerMirrorNote;

// twoWayNote is the composer's placeholder in a channel whose posts are also
// sent to Discord (MIGRATION-DISCORD 2.18), or "". One of the places a member
// must be told where their words go, so it names it (D8).
export function twoWayNote(policy, channelId, channelName) {
  const room = roomOf(policy, channelId);
  if (!room || room.mode !== "twoway" || policy.state === "off") return "";
  return `Message #${channelName} · also sent to Discord, outside encryption`;
}

function longAgo(ms) {
  const m = Math.max(1, Math.round(ms / 60000));
  if (m < 60) return `${m} minute${m === 1 ? "" : "s"}`;
  const h = Math.round(m / 60);
  if (h < 48) return `${h} hour${h === 1 ? "" : "s"}`;
  const d = Math.round(h / 24);
  return `${d} day${d === 1 ? "" : "s"}`;
}

function longDay(unixSec, withYear) {
  return new Date(unixSec * 1000).toLocaleDateString("en-GB", withYear ? { day: "numeric", month: "long", year: "numeric" } : { day: "numeric", month: "long" });
}

// headerLine is the one plain line under a mirrored channel's title
// (MIGRATION-DISCORD 2.18): nothing while the copy is healthy, otherwise
// what is wrong, in a sentence. It names no other service: a member reading
// the channel need not act there.
export function headerLine(policy, status, channelId, nowMs, ownerName = "The owner") {
  const c = chipFor(policy, status, channelId, nowMs, ownerName);
  if (!c) return "";
  switch (c.kind) {
    case "live":
    case "bridged":
    case "connecting":
      return "";
    case "paused":
      return policy.pausedAt ? `Paused by ${ownerName} on ${longDay(policy.pausedAt, false)}.` : `Paused by ${ownerName}.`;
    case "offline":
      // No report at all: "not started" only when nothing says it started.
      if (status) return `The copy is ${longAgo(nowMs - status.at * 1000)} behind.`;
      return startedAt(policy) ? "The copy has not reported since it started." : "The copy has not started yet.";
    case "catching":
      return "The copy is catching up.";
    case "waiting":
      return "The copy is waiting for the old guild to answer.";
    case "problem":
      return "The copy has stopped until the owner fixes it.";
  }
  return "";
}

// What a channel's row says on the status page, after its state dot. A live
// channel says nothing (the dot and "3 min ago" beside it are the statement);
// forty rows each reading "Live from Discord" told nobody anything. Any other
// state keeps its words.
export function rowStateText(chip) {
  if (!chip) return "";
  if (chip.kind === "live" || chip.kind === "connecting") return "";
  if (chip.kind === "bridged") return "Two-way";
  return chip.label;
}

// The status page's first line: "39 channels · 37 live · 2 catching up".
// `kinds` is each mirrored channel's chip kind. Live and two-way both count
// as live; a state with no channels in it is left out.
export function mirrorSummary(kinds) {
  const list = kinds || [];
  const n = list.length;
  if (!n) return "No channels";
  const tally = { live: 0, catching: 0, waiting: 0, offline: 0, paused: 0, problem: 0, ended: 0 };
  for (const k of list) {
    if (k === "live" || k === "bridged") tally.live++;
    else if (k in tally) tally[k]++;
  }
  const parts = [`${count(n)} channel${n === 1 ? "" : "s"}`];
  const say = [
    ["live", "live"],
    ["catching", "catching up"],
    ["waiting", "waiting for Discord"],
    ["paused", "paused"],
    ["offline", "offline"],
    ["problem", (c) => (c === 1 ? "needs attention" : "need attention")],
    ["ended", "ended"],
  ];
  for (const [k, word] of say) {
    if (tally[k]) parts.push(`${count(tally[k])} ${typeof word === "function" ? word(tally[k]) : word}`);
  }
  return parts.join(" · ");
}
