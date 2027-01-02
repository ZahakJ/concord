// People (docs/MIGRATION-DISCORD.md 2.18): the owner's page of every name in
// the history, and a name's sheet. Pure functions over what the core's
// ChroniclePeople returns, so every sentence is tested in one place.
//
// The words follow the design's 8.2 and 8.3: a name, not a persona; the
// right-hand phrase is the whole state vocabulary; one sentence of state on
// the sheet and only the acts that sentence allows.

import { plural } from "./plural.js";

// One way to write a day on this page, sheet and History alike: day, month
// and year. The page used to say "since 13 December" two lines above "on 13
// December 2026".
const fmtDate = (unix, locale) =>
  unix ? new Date(unix * 1000).toLocaleDateString(locale || "en-GB", { day: "numeric", month: "long", year: "numeric" }) : "";

// count is a message count with its thousands grouped, or "".
export function count(n, locale) {
  return n ? Number(n).toLocaleString(locale || "en-GB") : "";
}

// botsLine is the line about the bots from the history: left out of the list,
// or shown in it once asked. Either way they are not people to link or invite.
export function botsLine(n, shown) {
  if (!n) return "";
  const bots = plural(n, "bot");
  const are = n === 1 ? "is" : "are";
  return shown
    ? `${bots} from the history ${are} shown below, but bots are not people to link or invite.`
    : `${bots} from the history ${are} left out: bots are not people to link or invite.`;
}

// askers names the people asking, as a sentence: "Layla", "Layla and Omar",
// "Layla, Omar and 2 others".
export function askers(asks) {
  const names = (asks || []).map((a) => (a.mine ? "You" : a.memberName || "Someone"));
  if (names.length <= 1) return names[0] || "";
  if (names.length === 2) return `${names[0]} and ${names[1]}`;
  return `${names[0]}, ${names[1]} and ${plural(names.length - 2, "other")}`;
}

// phrase is a row's right-hand word in Everyone: a member's name, you, held,
// asks, left, bot, closed, in memory, offered, or nothing.
export function phrase(r) {
  if (r.member) {
    if (r.you) return "you";
    return r.seated ? r.memberName || "a member" : "left";
  }
  if (r.base === "retired") return r.kind === "memorial" ? "in memory" : "closed";
  if (r.offered) return "offered";
  if (r.asks?.length) return r.asks.length === 1 ? "1 asking" : `${r.asks.length} asking`;
  if (r.kind === "bot" || (r.bot && r.base === "held")) return "bot";
  // A deleted account has nobody behind it: "held" said a choice was made.
  if (r.deleted) return "";
  if (r.base === "held") return "held back";
  return "";
}

// linkedTo and stateWord split the phrase into People's two right-hand
// columns, so a member's name never shares a column with "held" or "bot":
// "Linked to" says who the name is; "State" says what can happen to it.
export function linkedTo(r) {
  if (r.member) return phrase(r);
  return r.discord ? `${r.discord} on Discord` : "";
}
export function stateWord(r) {
  return r.member ? "" : phrase(r);
}

// phraseTip is the one line behind the right-hand word, on hover: what the
// word means and what can be done about it.
export function phraseTip(r) {
  const p = phrase(r);
  if (!r.member && r.discord && !phrase(r)) return `The mirror matched this name to ${r.discord} on Discord. No member is linked to it yet.`;
  if (r.member) {
    if (r.you) return "Linked to you: these messages show your name.";
    return r.seated ? `Linked: these messages show ${r.memberName || "a member"}'s name.` : "Linked to someone who has left the guild.";
  }
  switch (p) {
    case "closed":
      return "Closed: nobody can be linked to this name.";
    case "in memory":
      return "Kept in memory: nobody can be linked to this name.";
    case "offered":
      return "You offered this name to a member; it waits for them to accept.";
    case "bot":
      return "A bot in the old guild: held back, so no member can be linked to it.";
    case "held back":
      return "Held back: nobody can ask for this name until you release it.";
    case "":
      return r.deleted ? "A deleted account: nobody can be linked to it." : "Not linked to anyone yet.";
  }
  return r.asks?.length === 1 ? "A member asks to be linked to this name. Open it to answer." : "Members ask to be linked to this name. Open it to answer.";
}

// waiting is what needs the owner, in order: requests (his own first), then
// holders who left.
export function waiting(names) {
  const asks = [];
  const left = [];
  for (const r of names || []) {
    if (r.asks?.length && !r.member) asks.push(r);
    else if (r.member && !r.seated && !r.you) left.push(r);
  }
  asks.sort((a, b) => (b.asks.some((x) => x.mine) ? 1 : 0) - (a.asks.some((x) => x.mine) ? 1 : 0) || firstAsked(a) - firstAsked(b));
  return { asks, left };
}

const firstAsked = (r) => Math.min(...r.asks.map((a) => a.asked || 0));

// waitLine is one row under Waiting for you, after the name.
export function waitLine(r) {
  if (!r.asks?.length) return r.member && !r.seated ? `${r.memberName || "Its member"} left` : "";
  if (r.asks.length > 1) return `${r.asks.length === 2 ? askers(r.asks) + " both" : askers(r.asks)} ask`;
  const a = r.asks[0];
  if (a.mine) return "you asked";
  return a.checked ? `${a.memberName || "Someone"} asks · the mirror saw the old account post the code` : `${a.memberName || "Someone"} asks`;
}

// modeSentence is the page's sentence for the mode, in two parts so the
// bold words can be the control: [before, bold, after].
export function modeSentence(mode) {
  return mode === "handed" ? ["I ", "hand out", " old messages myself."] : ["Members ", "may ask", " for their old messages."];
}

// basisClause says on what a link rests, after the date.
export function basisClause(r) {
  switch (r.basis) {
    case "bot":
      return "the mirror saw the old account post the code";
    case "post":
      return "you saw the old account post the code";
    case "self":
      return "your own";
    case "invite":
      return "by your personal invite";
    default:
      return "on your word";
  }
}

// sheet is a name's sheet: one sentence of state, as parts ({text} or
// {name}), and the acts it allows.
//
//   acts: hold, release, link, linkWord, linkPost, decline, self, unlink
export function sheet(r, locale, { ended = false } = {}) {
  const S = (...parts) => parts.map((p) => (typeof p === "string" ? { text: p } : p));
  if (r.base === "retired") {
    return { parts: S(r.kind === "memorial" ? "In memory. It cannot be linked." : "Closed. It cannot be linked."), acts: [] };
  }
  if (r.member) {
    const since = fmtDate(r.linked, locale);
    if (r.you) return { parts: S("This is you", since ? ` since ${since}.` : "."), acts: ["unlink"] };
    if (!r.seated) {
      return {
        parts: S({ name: r.memberName || "Its member" }, " left. ", { name: r.name }, " shows the old name until they come back."),
        acts: ["unlink"],
      };
    }
    return {
      parts: S({ name: r.name }, " is ", { name: r.memberName || "a member" }, since ? ` since ${since}; ` : "; ", `${basisClause(r)}.`),
      acts: ["unlink"],
    };
  }
  if (r.offered) return { parts: S("Offered."), acts: [] };
  const asks = r.asks || [];
  if (asks.length === 1 && asks[0].mine) return { parts: S("You asked for this name."), acts: ["self"] };
  if (asks.length === 1) {
    const a = asks[0];
    if (a.checked) {
      return {
        parts: S({ name: a.memberName || "Someone" }, ` asks. The mirror saw the old account post the code on ${fmtDate(a.checked.at, locale)}.`),
        acts: ["link", "decline"],
      };
    }
    // Where the member's code goes is said on both sides alike (the card's
    // "Send this code to …"): a direct message, or, while the mirror runs, a
    // post in the old Discord guild. After the end nothing can check the old
    // account, so the link rests on the owner's word.
    // Two short lines (walkthrough 034): who asks, and how the code comes.
    if (ended) {
      return {
        parts: S({ name: a.memberName || "Someone" }, " asks to be linked to ", { name: r.name }, ".\nTheir code comes by Concord direct message. The mirror has ended, so linking rests on your word."),
        acts: ["linkWord", "decline"],
      };
    }
    return {
      parts: S({ name: a.memberName || "Someone" }, " asks to be linked to ", { name: r.name }, ".\nTheir code comes by Concord direct message, or as a post in the old Discord guild."),
      acts: ["linkWord", "decline", "linkPost"],
    };
  }
  if (asks.length > 1) {
    return { parts: S(...joinNames(asks), asks.length === 2 ? " both ask. Linking one declines the other." : " ask. Linking one declines the others."), acts: [] };
  }
  if (r.base === "held") {
    if (r.kind === "bot" || r.bot) return { parts: S("Held back: it was a bot."), acts: ["release"] };
    if (r.deleted) return { parts: S("A deleted account: nobody is behind it, so nobody can be linked to it."), acts: [] };
    if (!r.explicit) return { parts: S("You hand this out yourself. Nobody can ask for it."), acts: ["release"] };
    return { parts: S("You are holding this back."), acts: ["release"] };
  }
  return { parts: S("Nobody has this. Members may ask."), acts: ["hold"] };
}

function joinNames(asks) {
  const out = [];
  asks.forEach((a, i) => {
    if (i > 0) out.push({ text: i === asks.length - 1 ? " and " : ", " });
    out.push({ name: a.mine ? "You" : a.memberName || "Someone" });
  });
  return out;
}

// askLine is one asker's line on a sheet with several.
export function askLine(a, locale) {
  if (a.checked) return `the mirror saw the old account post the code on ${fmtDate(a.checked.at, locale)}`;
  return "no word from the old account yet";
}

// changeLine is one change the mirror proposes (MirrorAuthors' changes), as
// sentence parts: { name } is bold, { text } plain. No ids: an account is
// its name on Discord.
export function changeLine(c) {
  const author = c?.author || "";
  const acct = c?.name || "";
  switch (c?.kind) {
    case "match":
      if (author && acct && acct !== author) return [{ name: author }, { text: " is " }, { name: acct }, { text: " on Discord" }];
      if (author) return [{ name: author }, { text: " is matched to their Discord account" }];
      return [{ text: "A name is matched to its Discord account" }];
    case "unmatch":
      return author ? [{ name: author }, { text: " is no longer matched" }] : [{ text: "A match is dropped" }];
    case "new":
      return acct ? [{ name: acct }, { text: " joins the history: wrote on Discord after the export" }] : [{ text: "Someone who wrote on Discord after the export joins the history" }];
    default:
      return [{ text: "A change this version has no words for" }];
  }
}

// historyLine is one line of a name's History, in a sentence.
export function historyLine(l, locale) {
  const who = l.signerName || "The owner";
  const whom = l.targetName || "a member";
  const on = fmtDate(Math.floor((l.at || 0) / 1000), locale);
  switch (l.type) {
    case "link_add":
      return `${who} linked it to ${whom} on ${on}.`;
    case "link_remove":
      return `${who} unlinked ${whom} on ${on}.`;
    case "persona_hold":
      return `${who} held it back on ${on}.`;
    case "persona_open":
      return `${who} released it on ${on}.`;
    case "persona_offer":
      return `${who} reserved it on ${on}.`;
    case "link_decline":
      // The decline is kept with the request's own date, not its answer's.
      return `${who} declined ${l.targetName ? `${l.targetName}'s` : "a member's"} request of ${on}.`;
    default:
      return `${who} did something this version has no words for, on ${on}.`;
  }
}

// disagreeLine says where the register and the log disagree.
export function disagreeLine(list) {
  const names = (list || []).filter((d) => d.author >= 0).map((d) => d.name);
  const mode = (list || []).some((d) => d.author === -1);
  const unreadable = (list || []).some((d) => d.author === -2);
  const strays = (list || []).filter((d) => d.author === -3).length;
  if (unreadable) return "The register cannot be read, so every name is held back. Publish it again from this device.";
  if (!names.length && !mode && !strays) return "";
  const parts = [];
  if (mode) parts.push("whether members may ask");
  if (strays) parts.push(plural(strays, "name") + " the history does not have");
  if (names.length) parts.push(names.length <= 3 ? names.join(", ") : `${names.slice(0, 3).join(", ")} and ${plural(names.length - 3, "other name")}`);
  return `The register and the moderation log disagree about ${parts.join(", and ")}.`;
}

// forkLine says what this device holds against the table.
export function forkLine(f) {
  if (!f) return "";
  const out = [];
  if (f.forked && f.standing) out.push(`Two tables were signed at edition ${f.seq}. Links show only where both agree until the next edition.`);
  if (f.refused?.count) {
    out.push(
      `This device refused ${plural(f.refused.count, "edition")} of the table, the last at edition ${f.refused.seq}: ${f.refused.reason}.`,
    );
  }
  return out.join(" ");
}

// matches is the search over names and the member a name is linked to.
export function matches(r, q) {
  if (!q) return true;
  const s = q.trim().toLowerCase();
  return r.name.toLowerCase().includes(s) || (r.memberName || "").toLowerCase().includes(s);
}

// windowOf is the slice of a fixed-height list to draw: the rows in view
// and a few either side.
export function windowOf({ scrollTop, viewport, top, rowH, n, over = 8 }) {
  const from = Math.max(0, Math.floor((scrollTop - top) / rowH) - over);
  const to = Math.min(n, Math.ceil((scrollTop - top + viewport) / rowH) + over);
  return { from: Math.min(from, n), to: Math.max(to, Math.min(from, n)) };
}
