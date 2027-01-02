// Run with: node src/lib/people.test.mjs
import { askers, phrase, linkedTo, stateWord, phraseTip, waiting, waitLine, modeSentence, sheet, historyLine, changeLine, disagreeLine, forkLine, matches, windowOf, count, botsLine } from "./people.js";
import { cardState } from "./chronlink.js";

let fails = 0;
function eq(got, want, what) {
  if (JSON.stringify(got) !== JSON.stringify(want)) {
    fails++;
    console.error("FAIL:", what, "\n  got ", JSON.stringify(got), "\n  want", JSON.stringify(want));
  }
}
const text = (parts) => parts.map((p) => (p.name !== undefined ? p.name : p.text)).join("");
const day = Date.UTC(2026, 11, 13, 12) / 1000;

// ---- the right-hand phrase is the whole vocabulary ----
eq(phrase({ base: "open" }), "", "an open name says nothing");
eq(phrase({ base: "held" }), "held back", "held back");
eq(phrase({ base: "held", deleted: true }), "", "a deleted account is not called held");
eq(phrase({ base: "held", kind: "bot" }), "bot", "a bot");
eq(phrase({ base: "retired", kind: "memorial" }), "in memory", "in memory");
eq(phrase({ base: "retired", kind: "closed" }), "closed", "closed");
eq(phrase({ base: "open", asks: [{}] }), "1 asking", "one asking");
eq(phrase({ base: "open", asks: [{}, {}] }), "2 asking", "two asking");
eq(phrase({ base: "held", member: "M", memberName: "Malik", seated: true }), "Malik", "linked, even if held");
// Two columns: who a name is, and what can happen to it.
eq(linkedTo({ base: "held", member: "M", memberName: "Malik", seated: true }), "Malik", "the link column names the member");
eq(stateWord({ base: "held", member: "M", memberName: "Malik", seated: true }), "", "and the state column is quiet");
eq(linkedTo({ base: "held" }), "", "a held name is linked to nobody");
eq(linkedTo({ base: "open", discord: "amina.k" }), "amina.k on Discord", "a mirror match shows where no member is linked");
eq(stateWord({ base: "held" }), "held back", "and says held back");
eq(/release/.test(phraseTip({ base: "held" })), true, "held says how it ends");
eq(/ask/.test(phraseTip({ base: "open", asks: [{}] })), true, "asks says what it is");
eq(phrase({ base: "open", member: "M", memberName: "Malik", seated: false }), "left", "left");
eq(phrase({ base: "open", member: "M", you: true }), "you", "you");
eq(phrase({ base: "open", offered: true }), "offered", "offered");

// ---- who asks ----
eq(askers([{ memberName: "Layla" }, { memberName: "Omar" }]), "Layla and Omar", "two names");
eq(askers([{ memberName: "Layla" }, { memberName: "Omar" }, { memberName: "Sami" }, { memberName: "Noor" }]), "Layla, Omar and 2 others", "four");
eq(waitLine({ asks: [{ memberName: "Layla" }, { memberName: "Omar" }] }), "Layla and Omar both ask", "both ask");
eq(waitLine({ asks: [{ memberName: "Malik", checked: { at: day } }] }), "Malik asks · the mirror saw the old account post the code", "checked");
eq(waitLine({ asks: [{ memberName: "Malik" }] }), "Malik asks", "one asks");
eq(waitLine({ member: "M", memberName: "Malik", seated: false }), "Malik left", "left");
const w = waiting([
  { author: 1, name: "a", asks: [{ asked: 5 }] },
  { author: 2, name: "b", asks: [{ asked: 9, mine: true }] },
  { author: 3, name: "c", member: "X", seated: false },
  { author: 4, name: "d", member: "Y", seated: true },
]);
eq([w.asks.map((r) => r.author), w.left.map((r) => r.author)], [[2, 1], [3]], "the owner's own first; holders who left");

// ---- the mode sentence ----
eq(modeSentence("ask").join(""), "Members may ask for their old messages.", "ask");
eq(modeSentence("handed").join(""), "I hand out old messages myself.", "handed");

// ---- a name's sheet: one sentence and the acts it allows ----
const sh = (r) => {
  const s = sheet(r, "en-GB");
  return [text(s.parts), s.acts];
};
eq(sh({ name: "q", base: "open" }), ["Nobody has this. Members may ask.", ["hold"]], "open");
eq(sh({ name: "q", base: "held", explicit: true }), ["You are holding this back.", ["release"]], "held");
eq(sh({ name: "q", base: "held", explicit: false }), ["You hand this out yourself. Nobody can ask for it.", ["release"]], "handed");
eq(sh({ name: "q", base: "held", kind: "bot", explicit: true }), ["Held back: it was a bot.", ["release"]], "a bot");
eq(sh({ name: "q", base: "retired", kind: "closed" }), ["Closed. It cannot be linked.", []], "retired");
eq(sh({ name: "q", base: "open", asks: [{ memberName: "Malik" }] }), ["Malik asks to be linked to q.\nTheir code comes by Concord direct message, or as a post in the old Discord guild.", ["linkWord", "decline", "linkPost"]], "one ask");
{
  const s2 = sheet({ name: "q", base: "open", asks: [{ memberName: "Malik" }] }, "en-GB", { ended: true });
  eq(s2.acts, ["linkWord", "decline"], "after the end: no post to paste");
  eq(/direct message/.test(s2.parts.map((p) => p.text ?? p.name).join("")), true, "after the end the code comes by direct message");
}
eq(sh({ name: "q", base: "open", asks: [{ memberName: "Malik", checked: { at: day } }] }),
  ["Malik asks. The mirror saw the old account post the code on 13 December 2026.", ["link", "decline"]], "one checked ask");
eq(sh({ name: "q", base: "open", asks: [{ memberName: "Layla" }, { memberName: "Omar" }] }),
  ["Layla and Omar both ask. Linking one declines the other.", []], "two ask");
eq(sh({ name: "q", base: "open", asks: [{ mine: true }] }), ["You asked for this name.", ["self"]], "his own");
eq(sh({ name: "Malikovnikov's Rule", base: "held", member: "M", memberName: "Malik", seated: true, linked: day, basis: "bot" }),
  ["Malikovnikov's Rule is Malik since 13 December 2026; the mirror saw the old account post the code.", ["unlink"]], "linked");
eq(sh({ name: "R", base: "open", member: "M", memberName: "Malik", seated: false }), ["Malik left. R shows the old name until they come back.", ["unlink"]], "left");

// ---- History ----
const at = Date.UTC(2026, 11, 13, 12);
eq(historyLine({ type: "link_add", signerName: "Avi", targetName: "Malik", at }, "en-GB"), "Avi linked it to Malik on 13 December 2026.", "a link");
eq(historyLine({ type: "persona_hold", signerName: "Avi", at }, "en-GB"), "Avi held it back on 13 December 2026.", "a hold");
eq(historyLine({ type: "link_remove", signerName: "Avi", targetName: "Malik", at }, "en-GB"), "Avi unlinked Malik on 13 December 2026.", "an unlink");

eq(historyLine({ type: "link_decline", signerName: "Avi", targetName: "Chen", at }, "en-GB"), "Avi declined Chen's request of 13 December 2026.", "a decline");

// ---- the mirror's changes, named ----
const said = (parts) => parts.map((p) => p.name ?? p.text).join("");
eq(said(changeLine({ kind: "match", author: "Amina", name: "amina.k" })), "Amina is amina.k on Discord", "a match with another name");
eq(said(changeLine({ kind: "match", author: "deuterium", name: "deuterium" })), "deuterium is matched to their Discord account", "a match by the same name");
eq(said(changeLine({ kind: "new", name: "Sara Haddad" })), "Sara Haddad joins the history: wrote on Discord after the export", "a new author");
eq(said(changeLine({ kind: "unmatch", author: "Noor" })), "Noor is no longer matched", "a dropped match");
eq(/\d{6,}/.test(said(changeLine({ kind: "match", author: "a", name: "b" }))), false, "no ids");

// ---- what the device holds against the table ----
eq(disagreeLine([]), "", "agreement says nothing");
eq(disagreeLine([{ author: 3, name: "deuterium" }]), "The register and the moderation log disagree about deuterium.", "one name");
eq(disagreeLine([{ author: -1 }, { author: 3, name: "d" }]), "The register and the moderation log disagree about whether members may ask, and d.", "mode and a name");
eq(disagreeLine([{ author: -2 }]), "The register cannot be read, so every name is held back. Publish it again from this device.", "unreadable");
eq(disagreeLine([{ author: -3, name: "ab" }, { author: -3, name: "cd" }]), "The register and the moderation log disagree about 2 names the history does not have.", "orphans");
eq(forkLine({ forked: true, standing: true, seq: 41 }), "Two tables were signed at edition 41. Links show only where both agree until the next edition.", "a fork");
eq(forkLine({ forked: true, standing: false }), "", "a fork no longer standing says nothing");

// ---- search and the window ----
eq(matches({ name: "Deuterium", memberName: "Layla" }, "lay"), true, "finds by member");
eq(matches({ name: "Deuterium" }, "xyz"), false, "and not otherwise");
eq(windowOf({ scrollTop: 0, viewport: 440, top: 0, rowH: 44, n: 4096 }), { from: 0, to: 18 }, "the first screen and a few more");
eq(windowOf({ scrollTop: 44000, viewport: 440, top: 200, rowH: 44, n: 4096 }), { from: 987, to: 1014 }, "a middle window");
eq(windowOf({ scrollTop: 0, viewport: 440, top: 0, rowH: 44, n: 3 }), { from: 0, to: 3 }, "a short list");
eq(count(12345, "en-GB"), "12,345", "grouped");

// ---- the card: a closed name has nothing to press ----
eq(cardState({ authorIx: 1, links: {}, mine: [], viewer: "ME", closed: true }).canClaim, false, "closed");
eq(cardState({ authorIx: 1, links: {}, mine: [], viewer: "ME" }).canClaim, true, "open");
eq(cardState({ authorIx: 1, links: {}, mine: [{ author: 1, state: "other", claimId: "c" }], viewer: "ME" }).note, "other", "linked to someone else");

// The bots line says what the list does: it shows them once asked.
eq(botsLine(0, false), "", "no bots, no line");
eq(botsLine(1, false), "1 bot from the history is left out: bots are not people to link or invite.", "one bot hidden");
eq(botsLine(3, true), "3 bots from the history are shown below, but bots are not people to link or invite.", "bots shown");

if (fails) {
  console.error(`people.test.mjs: ${fails} failed`);
  process.exit(1);
}
console.log("people.test.mjs: all checks passed");
