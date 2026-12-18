// govlog.js — turning one signed governance operation into a sentence.
//
// Pure, so the wording is testable and so the panel stays markup. Every function
// here takes an entry as the backend hands it over and returns data; nothing
// reads the app state and nothing formats HTML.
//
// The sentences are written in the past tense and in the guild's own vocabulary
// ("guild", never "server"), and they say what HAPPENED rather than naming the
// op type: "Ada banned Ben" reads; "ban op, target Ben" does not. Where the log
// cannot support a claim, the sentence does not make one — an op whose type this
// build has never heard of is reported as exactly that instead of being guessed
// at, which is the same fail-closed reading every other peer-supplied value in
// the app gets.

import { PERM_LIST, has } from "./perms.js";
import { muteHasNoEnd } from "./muteend.js";

// The filter groups. Order is the order the chips appear in.
export const GOV_FILTERS = [
  { id: "all", label: "Everything", types: null },
  {
    id: "members",
    label: "Members",
    types: ["ban", "unban", "mute", "unmute", "remove_member", "readmit", "bot_mark"],
  },
  { id: "roles", label: "Roles", types: ["role_upsert", "role_delete", "role_assign"] },
  {
    id: "channels",
    label: "Channels",
    // A Channels tab that could only ever show slow mode was worse than no tab:
    // "who deleted #introductions and when" is the first question asked after a
    // bad night, and it was unanswerable.
    types: [
      "slow_mode",
      "retention",
      "channel_create",
      "channel_rename",
      "channel_delete",
      "channel_move",
      "channel_topic",
      "channel_view",
      "channel_type",
      "channel_links",
      "forum_tags",
      "forum_banner",
      "post_meta",
      "category_create",
      "category_rename",
      "category_delete",
      "channel_access",
      "thread_bind",
      "thread_unbind",
    ],
  },
  {
    id: "guild",
    label: "Guild",
    types: ["guild_rename", "emoji_add", "emoji_remove", "link_add", "link_remove", "persona_hold", "persona_open", "persona_offer", "persona_mode"],
  },
  { id: "ownership", label: "Ownership", types: ["transfer_owner", "set_heir", "claim_heir"] },
];

// Ops the log keeps for devices that were away but that are not worth a row:
// a drag within a category logs a place for every channel it moves.
const QUIET = new Set(["channel_position"]);

export function matchesFilter(entry, filterId) {
  if (QUIET.has(entry?.type)) return false;
  const f = GOV_FILTERS.find((x) => x.id === filterId);
  if (!f || !f.types) return true;
  return f.types.includes(entry?.type);
}

// A fingerprint is a 40-character grouped base32 string. When there is no name
// to show — a member who was banned before this device ever saw their profile —
// the first group or two is the honest stand-in, and it is what the bans panel
// already shows.
export function shortFingerprint(fpr) {
  return fpr ? fpr.slice(0, 14).trim() : "";
}

export function actorLabel(name, fpr) {
  return name || shortFingerprint(fpr) || "Someone";
}

// humanDuration turns a span of seconds into the shortest phrase that is still
// exact. Governance durations are always chosen from menus, so they are whole
// minutes, hours and days — a value that is not is a hand-crafted op, and it
// falls back to seconds rather than lying by rounding.
export function humanDuration(seconds) {
  const s = Math.max(0, Math.floor(Number(seconds) || 0));
  const units = [
    [86400, "day"],
    [3600, "hour"],
    [60, "minute"],
  ];
  for (const [size, name] of units) {
    if (s >= size && s % size === 0) {
      const n = s / size;
      return `${n} ${name}${n === 1 ? "" : "s"}`;
    }
  }
  return `${s} second${s === 1 ? "" : "s"}`;
}

// permNames lists the permissions a bitmask carries, using the same labels the
// Roles panel prints so the two screens never disagree about what a bit means.
export function permNames(perms) {
  return PERM_LIST.filter((p) => has(perms, p.bit)).map((p) => p.label);
}

const text = (v) => ({ k: "t", v });
const person = (e, which) =>
  which === "signer"
    ? { k: "person", v: actorLabel(e.signerName, e.signer), fpr: e.signer }
    : { k: "person", v: actorLabel(e.targetName, e.target), fpr: e.target };
const role = (e) => ({ k: "role", v: e.roleName || "a role", color: e.color || "" });
// The hash rides in the value rather than in the markup, so the sentence the
// screen shows and the sentence the accessible name reads are the same string.
const channel = (e) => ({ k: "channel", v: e.channelName ? `#${e.channelName}` : "a channel" });
// A rename names what THAT op set, not what the channel is called today: a
// later rename would otherwise rewrite every earlier row ("renamed #a to #a").
const renamedTo = (e) => (e.name ? { k: "channel", v: `#${e.name}` } : channel(e));

// govSentence returns the sentence as parts, so the panel can style a name, a
// role and a channel differently without this file emitting markup.
// What a channel_type op names, in the article a sentence wants.
const CHANNEL_KINDS = {
  text: "a text",
  voice: "a voice",
  announcement: "an announcement",
  forum: "a forum",
  thread: "a thread",
};

export function govSentence(e) {
  const parts = baseSentence(e);
  // The moderator's note, when there is one. Appended rather than woven in:
  // it is the author's own words, it is optional, and a sentence that has to
  // read correctly with and without it is a sentence with two shapes.
  if (e?.reason) parts.push(text(` \u2014 \u201c${e.reason}\u201d`));
  return parts;
}

function baseSentence(e) {
  if (!e) return [text("An unreadable entry")];
  const who = person(e, "signer");
  const whom = () => person(e, "target");
  switch (e?.type) {
    case "role_upsert":
      return [who, text(e.created ? " created the role " : " changed the role "), role(e)];
    case "role_delete":
      return [who, text(" deleted the role "), role(e)];
    case "role_assign":
      return e.add
        ? [who, text(" gave "), whom(), text(" the "), role(e), text(" role")]
        : [who, text(" took the "), role(e), text(" role from "), whom()];
    case "ban":
      return [who, text(" banned "), whom()];
    case "unban":
      return [who, text(" lifted the ban on "), whom()];
    case "remove_member":
      return [who, text(" removed "), whom(), text(" from the guild")];
    case "readmit":
      return [who, text(" allowed "), whom(), text(" back in")];
    case "mute":
      if (muteHasNoEnd(e.until)) return [who, text(" muted "), whom(), text(" until unmuted")];
      return e.until > 0
        ? [who, text(" muted "), whom(), text(" until "), { k: "time", v: e.until * 1000 }]
        : [who, text(" muted "), whom()];
    case "unmute":
      return [who, text(" unmuted "), whom()];
    case "slow_mode":
      return e.seconds > 0
        ? [who, text(" set slow mode in "), channel(e), text(` to one message every ${humanDuration(e.seconds)}`)]
        : [who, text(" turned slow mode off in "), channel(e)];
    case "retention":
      if (e.channelId) {
        return e.seconds > 0
          ? [who, text(" set "), channel(e), text(` to keep messages for ${humanDuration(e.seconds)}`)]
          : [who, text(" turned message expiry off in "), channel(e)];
      }
      return e.seconds > 0
        ? [who, text(` set this guild to keep messages for ${humanDuration(e.seconds)}`)]
        : [who, text(" turned message expiry off for this guild")];
    case "transfer_owner":
      return [who, text(" handed ownership to "), whom()];
    case "set_heir":
      return e.target
        ? [who, text(" named "), whom(), text(" as heir")]
        : [who, text(" revoked the heir designation")];
    case "claim_heir":
      return [who, text(" claimed ownership as the named heir")];
    case "channel_create":
      return [who, text(" created "), channel(e)];
    case "channel_delete":
      return [who, text(" deleted "), channel(e)];
    case "channel_rename":
      // The "from" half only appears when the log actually knows it. A guild
      // whose channels predate this record has nothing to recover, and inventing
      // a former name would be the one thing an audit trail must never do.
      return e.prevName
        ? [who, text(" renamed "), { k: "channel", v: `#${e.prevName}` }, text(" to "), renamedTo(e)]
        : [who, text(" renamed a channel to "), renamedTo(e)];
    case "channel_move":
      return [who, text(" moved "), channel(e), text(" to another category")];
    case "channel_topic":
      return e.name
        ? [who, text(" set the topic of "), channel(e), text(` to “${e.name}”`)]
        : [who, text(" cleared the topic of "), channel(e)];
    case "channel_view":
      return [who, text(" set "), channel(e), text(e.name === "dashboard" ? " to show as a dashboard" : " to show as a timeline")];
    case "channel_type":
      return [who, text(" turned "), channel(e), text(` into ${CHANNEL_KINDS[e.name || "text"] || "another kind of"} channel`)];
    case "channel_position":
      return [who, text(" moved "), channel(e), text(" within its category")];
    case "channel_links":
      return [who, text(" changed where "), channel(e), text(" publishes")];
    case "forum_tags":
      return [who, text(" changed the tags of "), channel(e)];
    case "forum_banner":
      return e.name
        ? [who, text(" set the banner of "), channel(e)]
        : [who, text(" removed the banner of "), channel(e)];
    case "post_meta":
      switch (e.name) {
        case "tags":
          return [who, text(" retagged the post "), channel(e)];
        case "pinned":
          return [who, text(e.add ? " pinned the post " : " unpinned the post "), channel(e)];
        case "solved":
          return e.add
            ? [who, text(" marked the post "), channel(e), text(" answered")]
            : [who, text(" marked the post "), channel(e), text(" unanswered")];
        case "locked":
          return [who, text(e.add ? " closed the post " : " reopened the post "), channel(e)];
        default:
          return [who, text(" changed the post "), channel(e)];
      }
    // A category names itself in the same field a channel does, but it is not
    // a channel and must not wear the # sigil — that sigil is the thing you
    // type to link a room.
    case "category_create":
      return [who, text(` created the category ${e.name || "a category"}`)];
    case "category_delete":
      return [who, text(` deleted the category ${e.name || "a category"}`)];
    case "category_rename":
      return e.prevName
        ? [who, text(` renamed the category ${e.prevName} to ${e.name}`)]
        : [who, text(` renamed a category to ${e.name}`)];
    case "guild_rename":
      return e.prevName
        ? [who, text(` renamed the guild from ${e.prevName} to ${e.name}`)]
        : [who, text(` renamed the guild to ${e.name}`)];
    case "emoji_add":
      return [who, text(` added the emoji :${e.name}:`)];
    case "emoji_remove":
      return [who, text(` removed the emoji :${e.name}:`)];
    // Archive links (MIGRATION-DISCORD 2.10): the owner linked or unlinked a
    // member to an archived author's messages.
    case "link_add":
      return [who, text(" linked "), whom(), text(` to the archived author ${e.name || "an author"}`)];
    case "link_remove":
      return [who, text(" unlinked "), whom(), text(` from the archived author ${e.name || "an author"}`)];
    // The register (MIGRATION-DISCORD 2.18): who may ask for which name.
    case "persona_hold":
      return [who, text(` held back the name ${e.name || "a name"}`)];
    case "persona_open":
      return [who, text(` released the name ${e.name || "a name"}`)];
    case "persona_offer":
      return [who, text(` reserved the name ${e.name || "a name"}`)];
    case "persona_mode":
      return e.name === "handed"
        ? [who, text(" chose to hand out old messages")]
        : [who, text(" let members ask for their old messages")];
    // Channel access (app/chanaccess.go). The record arrives already in words,
    // with role and member names resolved by the node.
    case "channel_access":
      return e.name && e.name !== "everyone"
        ? [who, text(" set who can see "), channel(e), text(`: ${e.name}`)]
        : [who, text(" opened "), channel(e), text(" to everyone")];
    // Written by apps when a thread starts in a restricted channel: the
    // signed tie that keeps the thread as closed as its channel.
    case "thread_bind":
      return [who, text(" kept the thread "), channel(e), text(" as private as its channel")];
    case "thread_unbind":
      return [who, text(" untied the thread "), channel(e), text(" from a channel")];
    case "bot_mark":
      return e.add
        ? [who, text(" marked "), whom(), text(" as a bot")]
        : [who, text(" unmarked "), whom(), text(" as a bot")];
    default:
      // Not an error and not a blank row: a member on a newer build did
      // something this one has no words for, and saying so is more honest than
      // hiding it.
      return [who, text(" recorded an operation this version does not recognise")];
  }
}

// govSentenceText is the same sentence flattened, for an accessible name and for
// the tests. The time part renders as a locale string in the panel; here it is
// left as an ISO date so the assertion does not depend on the machine's locale.
export function govSentenceText(e) {
  return govSentence(e)
    .map((p) => (p.k === "time" ? new Date(p.v).toISOString() : p.v))
    .join("");
}

// verdictLabel says what the signature check found, in the two words the row has
// room for. The distinction matters: "signed" and "took effect" are different
// questions, and a log that showed only the first would print bans that never
// happened.
export function verdictLabel(e) {
  if (!e?.verified) return { id: "bad", label: "Signature does not verify", icon: "alert" };
  if (!e.applied) return { id: "refused", label: "Signed, but not permitted", icon: "eyeOff" };
  return { id: "ok", label: "Signature verified", icon: "check" };
}
