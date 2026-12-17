import assert from "node:assert/strict";
import { test } from "node:test";
import { alsoWrote, cardLines, countLine, kindLine, linkedLine, privateLine } from "./oldname.js";

const text = (parts) => parts.map((p) => p.text ?? p.name).join("");
const nano = (y, m = 0) => Date.UTC(y, m, 15) * 1e6;

test("the three-line card", () => {
  const stat = { messages: 12345, first: nano(2021, 2), last: nano(2026, 11) };
  assert.deepEqual(cardLines({ stat }), { line: "Wrote here before the move. Not a member.", count: "12,345 messages · 2021 to 2026" });
  assert.equal(cardLines({ archived: false }).line, "Writes in the old guild. Not a member.");
  assert.equal(cardLines({ archived: false, gone: true }).line, "Wrote in the old guild. Not a member.");
  assert.equal(cardLines({ archived: false, stat }).count, "", "a mirror-only name has no archive count");
  assert.equal(cardLines({}).count, "", "an unknown count is not drawn");
  assert.equal(countLine({ messages: 1, first: nano(2021), last: nano(2021) }), "1 message · 2021");
  assert.equal(countLine({ messages: 0 }), "");
});

test("how a link was made, in the three wordings", () => {
  const l = (basis, extra = {}) => ({ basis, confirmed: 1765627200, ...extra });
  assert.equal(text(kindLine(l("post"), "Malik", "Avicenna")), "Avicenna saw the code posted from the old account.");
  assert.equal(text(kindLine(l("bot"), "Malik", "Avicenna")), "Avicenna saw the code posted from the old account.");
  assert.equal(text(kindLine(l("word"), "Malik", "Avicenna")), "Given to Malik by Avicenna on their own word.");
  assert.equal(text(kindLine(l("invite", { confirmedBy: "owner" }), "Malik", "Avicenna")), "Given to Malik by Avicenna on their own word.");
  assert.equal(text(kindLine(l("invite", { confirmedBy: "discord" }), "Malik", "Avicenna")), "The old account confirmed this on 13 December 2025.");
  assert.equal(text(kindLine(l("self"), "Avicenna", "Avicenna")), "Avicenna’s own.");
  assert.equal(text(linkedLine(l("word"), "Malik", "Avicenna")), "Linked by Avicenna on 13 December 2025. Given to Malik by Avicenna on their own word.");
});

test("no public surface draws an unconfirmed link", () => {
  const unconfirmed = { author: 1, member: "M", basis: "invite", unconfirmed: true, look: false, seated: true };
  const left = { author: 2, member: "M", basis: "word", look: false, seated: false };
  const drawn = { author: 3, member: "M", basis: "word", look: true, seated: true };
  for (const link of [unconfirmed, left, drawn]) {
    assert.deepEqual(privateLine({ link, viewer: "X", isOwner: false, memberName: "Malik", ownerName: "A" }), [], "a bystander's card says nothing of a link");
    assert.ok(privateLine({ link, viewer: "M", isOwner: false, memberName: "Malik", ownerName: "A" }).length, "its member is told");
    assert.ok(privateLine({ link, viewer: "O", isOwner: true, memberName: "Malik", ownerName: "A" }).length, "the owner is told");
  }
  assert.match(text(privateLine({ link: unconfirmed, viewer: "M", memberName: "Malik", ownerName: "A" })), /Not yet confirmed/);
  assert.match(text(privateLine({ link: left, viewer: "O", isOwner: true, memberName: "Malik", ownerName: "A" })), /no longer a member/);
  // The profile card's line: a bystander sees only drawn links.
  const links = { 1: unconfirmed, 2: left, 3: drawn };
  assert.deepEqual(alsoWrote(links, { member: "M", viewer: "X", isOwner: false }).map((l) => l.author), [3]);
  assert.deepEqual(alsoWrote(links, { member: "M", viewer: "M", isOwner: false }).map((l) => l.author), [1, 2, 3]);
  assert.deepEqual(alsoWrote(links, { member: "M", viewer: "O", isOwner: true }).map((l) => l.author), [1, 2, 3]);
  assert.deepEqual(alsoWrote(links, { member: "Z", viewer: "Z", isOwner: false }), []);
});

test("no card word names another service or the old vocabulary", () => {
  const all = [];
  for (const basis of ["post", "bot", "word", "self", "invite"]) {
    for (const confirmedBy of ["owner", "discord"]) {
      const link = { basis, confirmedBy, confirmed: 1, look: true, member: "M", seated: true };
      all.push(text(kindLine(link, "M", "A")), text(linkedLine(link, "M", "A")));
      all.push(text(privateLine({ link, viewer: "M", memberName: "M", ownerName: "A" })));
    }
  }
  all.push(...Object.values(cardLines({})), ...Object.values(cardLines({ archived: false })));
  for (const w of all) assert.doesNotMatch(w, /discord|imported|persona|server|claim/i, w);
});
