import assert from "node:assert/strict";
import { test } from "node:test";
import { guardMark, guardSentence, guardTitle, nickRefusal, profileNote } from "./nameguard.js";

const text = (parts) => parts.map((p) => (p.name !== undefined ? p.name : p.text)).join("");

test("the mark is the guard's, and nothing without one", () => {
  assert.equal(guardMark({ guard: { mark: "7Q4F", kind: "archive" } }), "7Q4F");
  assert.equal(guardMark({ name: "Malik" }), "");
  assert.equal(guardMark(null), "");
});

test("the card says whom the member is not, in words", () => {
  assert.equal(
    text(guardSentence({ kind: "archive", name: "Malikovnikov's Rule", author: 3 })),
    "Not the Malikovnikov's Rule who wrote here before the move.",
  );
  assert.equal(guardSentence({ kind: "archive", name: "M", author: 3 })[1].author, 3);
  assert.equal(text(guardSentence({ kind: "owner", name: "Avicenna", other: "AAAA" })), "Not the guild’s owner, Avicenna.");
  assert.equal(text(guardSentence({ kind: "bot", name: "Binary" })), "Not the bot Binary.");
  assert.equal(text(guardSentence({ kind: "member", name: "Sam" })), "Not Sam, who was here first.");
  assert.deepEqual(guardSentence(null), []);
  assert.equal(guardTitle(null), "");
  assert.match(guardTitle({ kind: "bot", name: "Binary" }), /fingerprint/);
});

test("no word of the guard accuses anybody or names another product", () => {
  for (const kind of ["archive", "mirror", "owner", "bot", "member"]) {
    const g = { kind, name: "X", mark: "7Q4F" };
    for (const s of [text(guardSentence(g)), nickRefusal(g), guardTitle(g)]) {
      assert.doesNotMatch(s, /impostor|imperson|fake|warning|discord|server/i, s);
    }
  }
});

test("the nickname field gives the reason", () => {
  assert.match(nickRefusal({ kind: "archive", name: "ada" }), /^That reads the same as ada, a name from this guild’s history/);
  assert.match(nickRefusal({ kind: "member", name: "Sam" }), /reads the same as Sam/);
  assert.match(nickRefusal({ kind: "owner", name: "A" }), /owner/);
  assert.equal(nickRefusal(null), "");
});

test("the profile editor says where the mark follows the name", () => {
  assert.equal(profileNote([]), "");
  assert.equal(
    profileNote([{ guildName: "Benzene", guard: { mark: "7Q4F", kind: "archive" } }]),
    "In Benzene this name is already taken, so members there will see 7Q4F after it.",
  );
  assert.match(profileNote([{ guildName: "A", guard: { mark: "7Q4F" } }, { guildName: "B", guard: { mark: "7Q4F" } }]), /In 2 guilds/);
});

test("a mention carries the mark only when the name can mean nobody unmarked", async () => {
  const { mentionTable } = await import("./nameguard.js");
  const { renderMarkdown } = await import("./markdown.js");
  const one = mentionTable([
    { name: "Malik", guard: { mark: "7Q4F" } },
    { name: "Sam", isSelf: true },
  ]);
  assert.deepEqual(one.find((n) => n.name === "Malik"), { name: "Malik", self: false, mark: "7Q4F" });
  const html = renderMarkdown("hi @Malik", one);
  assert.match(html, /@Malik<span class="name-mark">7Q4F<\/span><\/span>/);
  // Two accounts go by Malik, one plain: the mention is left as typed.
  const two = mentionTable([
    { name: "Malik", guard: { mark: "7Q4F" } },
    { name: "Malik" },
  ]);
  assert.equal(two.length, 1);
  assert.equal(two[0].mark, "");
  assert.doesNotMatch(renderMarkdown("hi @Malik", two), /name-mark/);
});
