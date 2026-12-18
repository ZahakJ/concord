// Bot access (docs/BOT-ACCESS.md §5): the pure half of the Bots screen and of
// a channel's "Bots that read this channel". Every decision (who passes, what
// is suggested, how many members are on older versions) comes from the core;
// what is here only edits a draft of the record the core will check again,
// and puts the core's answers into words.

// A copy of the record, or a fresh deny record when there is none.
export function draftOf(record, suggested) {
  const src = record || suggested || { deny: true, bots: [] };
  return {
    deny: !!src.deny,
    bots: (src.bots || []).map((b) => ({ bot: b.bot, all: !!b.all, ch: (b.ch || []).map((c) => ({ id: c.id, from: c.from || 0 })) })),
  };
}

function lineOf(draft, bot) {
  let b = draft.bots.find((x) => x.bot === bot);
  if (!b) {
    b = { bot, all: false, ch: [] };
    draft.bots.push(b);
  }
  return b;
}

// grants reports whether the draft lets bot read channelId by the record
// alone (a channel's own rule may still keep it out).
export function grants(draft, bot, channelId) {
  const b = draft?.bots.find((x) => x.bot === bot);
  return !!b && (b.all || b.ch.some((c) => c.id === channelId));
}

// setChannel ticks or unticks one channel for one bot. A newly ticked channel
// opens from now on (from: -1, which the core stamps with its clock) unless
// withHistory; one ticked before keeps the time it had.
export function setChannel(draft, bot, channelId, on, withHistory = false) {
  const b = lineOf(draft, bot);
  if (b.all) return draft;
  const had = b.ch.find((c) => c.id === channelId);
  if (on && !had) b.ch.push({ id: channelId, from: withHistory ? 0 : -1 });
  if (on && had && withHistory) had.from = 0;
  if (!on) b.ch = b.ch.filter((c) => c.id !== channelId);
  return draft;
}

export function setAll(draft, bot, all) {
  const b = lineOf(draft, bot);
  b.all = !!all;
  if (all) b.ch = [];
  return draft;
}

// toWire is the record as SetBotAccess takes it: no empty lines, and nothing
// listed while bots read every open channel.
export function toWire(draft) {
  if (!draft.deny) return { deny: false };
  const bots = draft.bots
    .filter((b) => b.all || b.ch.length)
    .map((b) => (b.all ? { bot: b.bot, all: true } : { bot: b.bot, ch: b.ch.map((c) => (c.from ? { id: c.id, from: c.from } : { id: c.id })) }));
  return bots.length ? { deny: true, bots } : { deny: true };
}

// changes lists, in words, what saving the draft does against the record in
// force: what the review step shows before anything is signed.
export function changes(record, draft, nameOf, channelName) {
  const out = [];
  const before = draftOf(record && record.deny ? record : null, null);
  const on = !!(record && record.deny);
  if (!on && draft.deny) out.push("Bots will read only the channels chosen here; every other channel is sealed from them.");
  if (on && !draft.deny) out.push("Bots will read every channel that does not keep them out, as before.");
  if (!draft.deny) return out;
  const bots = new Set([...before.bots.map((b) => b.bot), ...draft.bots.map((b) => b.bot)]);
  for (const bot of [...bots].sort()) {
    const a = before.bots.find((b) => b.bot === bot) || { all: false, ch: [] };
    const b = draft.bots.find((x) => x.bot === bot) || { all: false, ch: [] };
    const who = nameOf(bot);
    if (b.all && !a.all) out.push(`${who} will read every channel, including ones made later.`);
    if (a.all && !b.all) out.push(`${who} will no longer read every channel.`);
    const was = new Set(a.all ? [] : a.ch.map((c) => c.id));
    for (const c of b.all ? [] : b.ch) {
      if (!was.has(c.id)) out.push(`${who} will read #${channelName(c.id)}${c.from === 0 ? ", including earlier messages" : " from now on"}.`);
    }
    const now = new Set(b.all ? [] : b.ch.map((c) => c.id));
    for (const id of was) if (!now.has(id) && !b.all) out.push(`${who} will stop reading #${channelName(id)}; an up-to-date bot deletes its copy.`);
  }
  return out;
}

// REASONS: the gate's reasons (ChannelAccess botReaders), in words.
export const REASONS = {
  granted: "chosen for this channel",
  "every channel": "reads every channel",
  "open to all": "bots read every open channel here",
  "channel rule": "kept out by this channel's own rule",
  denied: "not chosen for this channel",
  held: "waiting for the owner to confirm the bot rule",
  owner: "the owner",
  "not a bot": "not a bot",
};

export function reasonText(r) {
  return REASONS[r] || r || "";
}

// listening is the header chip's words for the bots that read a channel.
export function listening(names) {
  if (!names || !names.length) return "";
  if (names.length === 1) return `${names[0]} reads this`;
  if (names.length === 2) return `${names[0]} and ${names[1]} read this`;
  return `${names.length} bots read this`;
}
