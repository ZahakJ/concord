// An Instagram post or reel in a message is a placeholder that contacts
// nobody. Not the reader's device while it scrolls into view, and not the
// sender's either: an Instagram link gets no link card even with cards on.
// Only a tap loads Instagram's player, from the address rebuilt from the
// checked id, and it is shown only once the player itself has spoken.
import { test } from "../harness.mjs";

const ID = "C0xFHGOrBN7";
const LINK = `https://www.instagram.com/reel/${ID}/?igsh=c2hhcmVk`;
const EMBED = `https://www.instagram.com/reel/${ID}/embed/`;
const META = /(^|\.)(instagram\.com|instagr\.am|cdninstagram\.com|fbcdn\.net|facebook\.com|facebook\.net)$/;

// Every request a page makes to Meta, from any frame, and every core method.
function watch(page) {
  const meta = [];
  const methods = [];
  page.on("request", (r) => {
    const u = new URL(r.url());
    if (u.protocol.startsWith("http") && META.test(u.hostname)) meta.push(r.url());
    if (u.pathname === "/rpc") {
      try {
        methods.push(JSON.parse(r.postData() || "{}").method);
      } catch {
        /* not JSON */
      }
    }
  });
  return { meta, methods };
}

test("an Instagram reel loads nothing from Meta until it is tapped, then plays in place", async ({ world, assert, step, sleep, waitFor }) => {
  const [alice, bashir] = await world.peers(2, { names: ["Alice", "Bashir"] });
  const g = await world.guild({ name: "Reels", members: [alice, bashir] });
  const ch = g.allChannels.find((c) => c.name === "general") || g.allChannels[0];
  const a = await alice.open();
  // Cards on: the sender would fetch a page for any other link.
  await a.prefs({ sendLinkCards: true });
  await a.reload();
  await a.openChannel(ch.name, "Reels");
  const b = await bashir.open();
  await b.openChannel(ch.name, "Reels");
  const aw = watch(a.page);
  const bw = watch(b.page);
  // Should anything slip through, it reaches a stub and never Meta.
  let served = [];
  let speaks = true;
  for (const page of [a.page, b.page]) {
    await page.route(/^https?:\/\/([^/]*\.)?(instagram\.com|instagr\.am|cdninstagram\.com|fbcdn\.net)\//, (r) => {
      served.push(r.request().url());
      const body = speaks
        ? `<!doctype html><title>reel</title><p>reel</p><script>parent.postMessage(JSON.stringify({type:"MEASURE",details:{height:600}}),"*")</script>`
        : "<!doctype html><title>x</title>";
      return r.fulfill({ status: 200, contentType: "text/html", body });
    });
  }

  step("Alice sends a reel with words; it goes out with no card and no lookup");
  await a.composer().fill(`the one from last night ${LINK}`);
  await a.composer().press("Enter");
  const aBox = a.page.locator(".feed .igw").last();
  const bBox = b.page.locator(".feed .igw").last();
  await aBox.waitFor({ state: "visible" });
  await bBox.waitFor({ state: "visible" });
  await sleep(2500);
  assert.deepEqual(aw.methods.filter((m) => /^(LinkCard|LinkPreview|PrepareLinkPreviews)$/.test(m)), [], "the sender built no card");
  assert.deepEqual(aw.meta, [], "the sender's device asked Meta for nothing");
  assert.deepEqual(bw.meta, [], "the reader's device asked Meta for nothing");
  assert.equal(await bBox.locator("iframe, img").count(), 0, "no frame and no picture before the tap");
  assert.ok(await bBox.getByText("Plays from Instagram · contacts Meta").isVisible(), "the placeholder says what a tap does");
  const viewHref = await bBox.getByRole("link", { name: "Open on Instagram" }).getAttribute("href");
  assert.equal(viewHref, `https://www.instagram.com/reel/${ID}/`, "our own link out, rebuilt from the id");
  const shape = await bBox.locator(".ig").evaluate((e) => e.getBoundingClientRect().height / e.getBoundingClientRect().width);
  assert.ok(shape > 1.7 && shape < 1.8, `the box is portrait, 9:16 (${shape.toFixed(2)})`);
  assert.ok(!(await b.page.locator(".feed .msg").last().innerText()).includes("instagram.com/"), "the link's own line is not printed under the words");

  step("Bashir taps: the player loads from the rebuilt address and is shown once it speaks");
  await bBox.getByRole("button", { name: /^Play Instagram reel/ }).click();
  await waitFor(async () => (await bBox.locator("iframe.ready").count()) === 1, { message: "the player is shown" });
  assert.deepEqual(bw.meta, [EMBED], "one request, to the embed address built from the id");
  assert.deepEqual(aw.meta, [], "Alice's device still asked Meta for nothing");
  const frame = bBox.locator("iframe");
  assert.equal(await frame.getAttribute("sandbox"), "allow-scripts allow-same-origin allow-presentation");
  assert.equal(await frame.getAttribute("src"), EMBED);

  step("Esc takes the player away and gives the placeholder back");
  await bBox.getByRole("link", { name: "Open on Instagram" }).focus();
  await b.page.keyboard.press("Escape");
  assert.equal(await bBox.locator("iframe").count(), 0, "the frame is gone");
  await bBox.getByRole("button", { name: /^Play Instagram reel/ }).waitFor({ state: "visible" });

  step("A frame that loads but is not Instagram's player is never shown");
  speaks = false;
  await bBox.getByRole("button", { name: /^Play Instagram reel/ }).click();
  await bBox.getByText("Can't reach Instagram").waitFor({ state: "visible", timeout: 14000 });
  assert.equal(await bBox.locator("iframe").count(), 0, "the frame is gone, not showing what loaded");
  assert.ok(await bBox.getByRole("button", { name: "Try again" }).isVisible(), "a retry is offered");
  served = served.filter((u) => u !== EMBED);
  assert.deepEqual(served, [], "nothing but the embed address was ever asked for");
});
