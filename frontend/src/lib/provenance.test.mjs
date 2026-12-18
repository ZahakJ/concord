import assert from "node:assert/strict";
import { test } from "node:test";
import {
  archiveSpot,
  byline,
  linkNoteParts,
  linkNotes,
  mergeLinkNotes,
  rowSentence,
  seamText,
  showSeam,
  sentenceText,
  timeLabel,
  whenText,
} from "./provenance.js";

const OLD = "Malikovnikov's Rule";
const at = new Date(2021, 2, 12, 14, 2);
const clock = (d) => `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;

test("the sentence behind the dotted time, in its four states", () => {
  const when = whenText(at, { now: new Date(2026, 11, 16), clock, locale: "en-GB" });
  assert.equal(when, "on 12 March 2021 at 14:02");
  assert.equal(
    sentenceText(rowSentence({ kind: "archive", oldName: OLD, when, by: "Avicenna" })),
    "Written as Malikovnikov's Rule on 12 March 2021 at 14:02, before the guild moved here. Brought over by Avicenna. Not signed by a member.",
  );
  assert.equal(
    sentenceText(rowSentence({ kind: "archive", oldName: OLD, when, by: "Avicenna", member: "Malik" })),
    "Written as Malikovnikov's Rule on 12 March 2021 at 14:02, before the guild moved here. Brought over by Avicenna, who links that name to Malik. Malik accepted the link but did not sign this message.",
  );
  const today = whenText(new Date(2026, 11, 16, 14, 2), { now: new Date(2026, 11, 16, 18), clock, locale: "en-GB" });
  assert.equal(today, "today at 14:02");
  assert.equal(
    sentenceText(rowSentence({ kind: "mirror", oldName: OLD, when: today })),
    "Written in the old guild as Malikovnikov's Rule, today at 14:02. Copied here by the mirror. Not signed by a member.",
  );
  assert.equal(
    sentenceText(rowSentence({ kind: "mirror", oldName: OLD, when: today, member: "Malik", owner: "Avicenna" })),
    "Written in the old guild as Malikovnikov's Rule, today at 14:02. Copied here by the mirror. Avicenna links that name to Malik, who did not sign this message.",
  );
});

test("the old name is in the sentence and the accessible label in every state", () => {
  for (const kind of ["archive", "mirror"]) {
    for (const member of ["", "Malik"]) {
      const s = sentenceText(rowSentence({ kind, oldName: OLD, when: "today at 14:02", by: "Avicenna", member, owner: "Avicenna" }));
      assert.ok(s.includes(OLD), `${kind}/${member}: ${s}`);
      const l = timeLabel({ kind, oldName: OLD, time: "14:02", member });
      assert.ok(l.includes(OLD) && l.startsWith("14:02. "), `${kind}/${member}: ${l}`);
      assert.match(l, /not signed by/);
      if (member) assert.ok(s.includes(member) && l.includes(member));
    }
  }
  // A nameless author is never an empty name.
  assert.ok(sentenceText(rowSentence({ kind: "archive", oldName: "" })).includes("unknown"));
});

test("no word on a row names another service or the old vocabulary (D1, D8)", () => {
  const words = [];
  for (const kind of ["archive", "mirror"]) {
    for (const member of ["", "Malik"]) {
      words.push(sentenceText(rowSentence({ kind, oldName: "X", when: "today at 1", by: "A", member, owner: "A" })));
      words.push(timeLabel({ kind, oldName: "X", time: "1", member }));
    }
  }
  words.push(byline("X", "archive"), byline("X", "mirror"), seamText(1765497600), archiveSpot(at));
  for (const w of words) {
    assert.doesNotMatch(w, /discord|imported|persona|server|unconfirmed|claim/i, w);
  }
});

test("the full byline away from the channel", () => {
  assert.equal(byline("Malik", "archive"), "Malik · from the archive");
  assert.equal(byline("Malik", "mirror"), "Malik · via the mirror");
  assert.equal(byline("Malik", ""), "Malik");
  assert.equal(byline("", "archive"), "unknown · from the archive");
});

test("the seam and the in-archive control", () => {
  assert.equal(seamText(Date.UTC(2026, 11, 12, 12) / 1000, "en-GB"), "The move began on 12 December 2026");
  assert.equal(seamText(0), "The move began");
  // Only a move draws the seam: not a plain import, not an ended mirror.
  assert.equal(showSeam(null), false);
  assert.equal(showSeam({ state: "on" }), true);
  assert.equal(showSeam({ state: "paused" }), true);
  assert.equal(showSeam({ state: "off" }), false);
  assert.equal(archiveSpot(at, "en-GB"), "From the archive · March 2021 · Jump to now");
  assert.equal(archiveSpot(new Date(NaN)), "From the archive · Jump to now");
  assert.equal(archiveSpot(at, "en-GB", { plain: true }), "March 2021 · Jump to now");
  assert.equal(archiveSpot(new Date(NaN), "en-GB", { plain: true }), "Jump to now");
});

test("a line is drawn only for a link the core draws", () => {
  const links = {
    1: { author: 1, name: OLD, member: "m1", confirmed: 200, look: true },
    2: { author: 2, name: "Grace", member: "m2", confirmed: 100, look: false, unconfirmed: true },
    3: { author: 3, name: "Ada", member: "m3", confirmed: 0, look: true },
    4: { author: 4, name: "Sam", member: "m4", confirmed: 150, look: true },
  };
  const n = linkNotes(links);
  assert.deepEqual(n.map((x) => x.key), ["link:4", "link:1"], "the unconfirmed and the undated link draw no line");
  assert.equal(n[0].at, 150000);
});

test("lines next to each other are one line", () => {
  const names = { m1: "Malik", m2: "Sara", m3: "Ada", m4: "Sam" };
  const nameOf = (f) => names[f];
  const one = [{ member: "m1", oldName: OLD }];
  assert.equal(sentenceText(linkNoteParts(one, nameOf)), "Malik wrote here as Malikovnikov's Rule.");
  const two = [...one, { member: "m2", oldName: "sara_h" }];
  assert.equal(sentenceText(linkNoteParts(two, nameOf)), "Malik wrote here as Malikovnikov's Rule and Sara as sara_h.");
  const five = [...two, { member: "m3", oldName: "a" }, { member: "m4", oldName: "b" }, { member: "m4", oldName: "c" }];
  assert.equal(sentenceText(linkNoteParts(five, nameOf)), "Malik wrote here as Malikovnikov's Rule, Sara as sara_h, Ada as a, and 2 more.");
  assert.deepEqual(linkNoteParts([], nameOf), []);
});

test("lines take their place in the feed, inside what it holds", () => {
  const row = (id, ms) => ({ id, kind: "", sender: "s", sent: new Date(ms).toISOString() });
  const rows = [row("a", 1000), row("b", 5000), row("c", 9000)];
  const notes = [
    { key: "link:0", at: 500, member: "m0", oldName: "o0" },
    { key: "link:1", at: 6000, member: "m1", oldName: "o1" },
    { key: "link:2", at: 7000, member: "m2", oldName: "o2" },
    { key: "link:3", at: 20000, member: "m3", oldName: "o3" },
  ];
  const out = mergeLinkNotes(rows, notes);
  assert.deepEqual(out.map((r) => r.id), ["a", "b", "linknote:link:1", "c", "linknote:link:3"], "before the oldest loaded row, nothing");
  assert.equal(out[2].notes.length, 2, "neighbours coalesce");
  assert.equal(out[2].kind, "linknote");
  const all = mergeLinkNotes(rows, notes, { reachedStart: true });
  assert.equal(all[0].id, "linknote:link:0");
  assert.equal(mergeLinkNotes(rows, []), rows);
  assert.deepEqual(mergeLinkNotes([], notes, { reachedStart: true }).map((r) => r.notes.length), [4]);
});
