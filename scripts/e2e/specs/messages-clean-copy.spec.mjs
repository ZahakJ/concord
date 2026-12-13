// Selecting down the feed and copying gives the conversation, not the page:
// "Name [time]: words" lines built from the messages, with a reply quoted
// briefly, and none of the times-as-drawn, reaction counts, "(edited)", hover
// toolbar labels or day dividers that used to come along. A selection inside
// one message copies just the words selected.
import { test, waitFor } from "../harness.mjs";

// Selects from the start of one message's words to the end of another's and
// copies, then returns what the clipboard holds.
async function selectAndCopy(page, fromText, toText, { inner = false } = {}) {
  await page.evaluate(
    ({ fromText, toText, inner }) => {
      const body = (t) =>
        [...document.querySelectorAll(".msg .body")].find((el) => el.textContent.includes(t));
      const from = body(fromText);
      const to = body(toText);
      const r = document.createRange();
      if (inner) {
        // "brown fox" out of the middle of one message.
        const walker = document.createTreeWalker(from, NodeFilter.SHOW_TEXT);
        let n;
        while ((n = walker.nextNode()) && !n.data.includes("brown fox"));
        const at = n.data.indexOf("brown fox");
        r.setStart(n, at);
        r.setEnd(n, at + "brown fox".length);
      } else {
        // From the first message's own row (its header and all) to the end
        // of the last one's row: the chrome is inside the selection.
        r.setStartBefore(from.closest(".msg"));
        r.setEndAfter(to.closest(".msg"));
      }
      const s = getSelection();
      s.removeAllRanges();
      s.addRange(r);
    },
    { fromText, toText, inner },
  );
  await page.evaluate(() => navigator.clipboard.writeText(""));
  await page.keyboard.press("Control+c");
  let got = "";
  await waitFor(
    async () => {
      got = await page.evaluate(() => navigator.clipboard.readText());
      return got !== "";
    },
    { timeout: 5000, message: "the clipboard to fill" },
  );
  return got;
}

test("copying several messages gives Name [time]: text lines, with no UI chrome", async ({ world, assert, step, shot }) => {
  const [alice, bashir] = await world.peers(2);
  const g = await world.guild({ name: "Copy", members: [alice, bashir] });
  const ch = g.allChannels[0];
  const first = await alice.send(ch.id, "the quick brown fox");
  const second = await bashir.send(ch.id, "jumps over\nthe lazy dog", first.id);
  await bashir.rpc("EditMessage", ch.id, second.id, "jumps over\nthe lazy dog!", "");
  await alice.send(ch.id, "and that is that");
  await alice.waitForMessage(ch.id, (m) => m.id === second.id && m.edited);

  const a = await alice.open({ viewport: "laptop" });
  const { page } = a;
  await a.openChannel(ch.name, "Copy");
  await a.waitForMessage("and that is that");
  await a.react("the quick brown fox", "👍");
  await page.locator(".msg .reaction").first().waitFor();

  step("Three messages, header to footer: lines built from the messages");
  const text = await selectAndCopy(page, "the quick brown fox", "and that is that");
  const lines = text.split("\n");
  assert.match(lines[0], /^Alice \[[^\]]+\]: the quick brown fox$/, text);
  assert.match(lines[1], /^Bashir \[[^\]]+\]: > Alice: the quick brown fox$/, text);
  assert.equal(lines[2], "jumps over");
  assert.equal(lines[3], "the lazy dog!");
  assert.match(lines[4], /^Alice \[[^\]]+\]: and that is that$/, text);
  assert.equal(lines.length, 5, text);
  assert.doesNotMatch(text, /edited|👍|Today|Yesterday|Reply|More/i, "no chrome on the clipboard");
  const html = await page.evaluate(async () => {
    const items = await navigator.clipboard.read();
    const it = items.find((i) => i.types.includes("text/html"));
    return it ? await (await it.getType("text/html")).text() : "";
  });
  assert.match(html, /<b>Alice<\/b>/, "an HTML version comes with it");
  await shot(a, "selected");

  step("Inside one message: just the words selected");
  const inner = await selectAndCopy(page, "the quick brown fox", "the quick brown fox", { inner: true });
  assert.equal(inner.trim(), "brown fox");
});
