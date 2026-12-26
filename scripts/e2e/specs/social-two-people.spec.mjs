// Social between two people, through the screens and nothing else: a store and
// the relay that lists it, a page for each on that store, a connect code typed
// across, then a post with a picture read on the other side, edited, held over
// a restart while its author is away, and erased; then one shuts the other out
// and lets them back in.
//
// A device dials a store's relay only at a public address, so this runs under
// scripts/e2e/social-net.sh, which names one in E2E_SOCIAL_HOST.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import zlib from "node:zlib";
import { spawnLogged, startRendezvous, stopChild, test } from "../harness.mjs";

const HOST = process.env.E2E_SOCIAL_HOST;

// A w×h PNG of one colour.
function png(w, h, [r, g, b]) {
  const raw = Buffer.alloc((w * 3 + 1) * h);
  for (let y = 0; y < h; y++) for (let x = 0; x < w; x++) raw.set([r, g, b], y * (w * 3 + 1) + 1 + x * 3);
  const chunk = (type, data) => {
    const len = Buffer.alloc(4);
    len.writeUInt32BE(data.length);
    const body = Buffer.concat([Buffer.from(type), data]);
    const crc = Buffer.alloc(4);
    crc.writeUInt32BE(zlib.crc32(body));
    return Buffer.concat([len, body, crc]);
  };
  const head = Buffer.alloc(13);
  head.writeUInt32BE(w, 0);
  head.writeUInt32BE(h, 4);
  head.set([8, 2], 8);
  return Buffer.concat([
    Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]),
    chunk("IHDR", head),
    chunk("IDAT", zlib.deflateSync(raw)),
    chunk("IEND", Buffer.alloc(0)),
  ]);
}

// A store node and the relay that lists it. The relay names the store and the
// store dials the relay, so the store starts once alone to learn its own id.
async function storeAndRelay(world, waitFor) {
  const dir = path.join(world.dir, "store");
  fs.mkdirSync(dir, { recursive: true });
  const env = { CONCORD_SOCIAL: "1", CONCORD_HOME: path.join(world.dir, "store-home") };
  const start = (log, ...args) => spawnLogged(world.cliBin, ["--node", "--dir", dir, "--listen", "/ip4/127.0.0.1/tcp/0", ...args], { log, cwd: world.dir, env });

  const firstLog = path.join(world.dir, "store-first.log");
  const first = start(firstLog);
  world.cleanups.push(() => stopChild(first));
  const id = await waitFor(() => /^ *Node id: +(\S+)/m.exec(fs.readFileSync(firstLog, "utf8"))?.[1], { timeout: 30000, message: "the store to print its id" });
  await stopChild(first);

  const relayDir = path.join(world.dir, "relay");
  fs.mkdirSync(relayDir, { recursive: true });
  const relay = await startRendezvous({
    bin: world.rdvBin,
    port: world.portBase + 20,
    dir: relayDir,
    // An id of its own: the run's rendezvous has the harness's.
    env: { CONCORD_STORE_RELAY_NODES: id, CONCORD_RELAY_SEED: "50c1a1".repeat(10) + "50c1" },
  });
  world.cleanups.push(() => stopChild(relay.child));
  const relayAddr = relay.bootstrap.replace("127.0.0.1", HOST);
  const store = start(path.join(world.dir, "store.log"), "--relay", relayAddr);
  world.cleanups.push(() => stopChild(store));

  return {
    relayAddr,
    path: `/p2p/${relayAddr.split("/p2p/")[1]}/p2p-circuit/p2p/${id}`,
    // What the operator hands to one person.
    code: () => execFileSync(world.cliBin, ["--node", "--dir", dir, "store", "code"], { env: { ...process.env, ...env } }).toString().split("\n")[0].trim(),
  };
}

for (const viewport of ["desktop", "phone"]) {
  // The screen comes first in the name: the runner names a test's folder by the
  // first 60 letters, and two tests in one folder share their accounts.
  test(`${viewport}: two people connect by code and read each other's page`, async ({ world, assert, step, waitFor, shot }) => {
    if (!HOST) {
      step("E2E_SOCIAL_HOST is not set: skipped (run it under scripts/e2e/social-net.sh)");
      return;
    }
    const node = await storeAndRelay(world, waitFor);
    const [alice, bashir] = await world.peers(2, { start: false });
    for (const p of [alice, bashir]) {
      p.env = { CONCORD_SOCIAL: "1", CONCORD_SOCIAL_RELAY: node.relayAddr };
      await p.start();
      await p.unlock();
    }

    // The Social screen of a fresh page on `peer`.
    const open = async (peer) => {
      const app = await peer.open({ viewport });
      await app.phoneHome();
      await app.page.getByRole("button", { name: "Social", exact: true }).first().click();
      const s = app.page.locator(".social");
      await s.waitFor({ timeout: 20000 });
      return { app, page: app.page, s };
    };

    step("each puts a page on the store");
    const a = await open(alice);
    const b = await open(bashir);
    for (const [u, label] of [[a, "alice"], [b, "bashir"]]) {
      const notes = u.s.getByRole("button", { name: "Open Notes and try again" });
      const address = u.s.getByLabel("Store address");
      await notes.or(address).first().waitFor({ timeout: 30000 });
      if (await notes.isVisible()) await notes.click();
      await address.fill(node.path);
      await u.s.getByLabel("Code from its operator").fill(node.code());
      await shot(u.app, `${label} first run`);
      await u.s.getByRole("button", { name: "Add store", exact: true }).click();
      await u.s.getByRole("textbox", { name: "Write a post" }).waitFor({ timeout: 60000 });
    }

    step("alice shows a code, bashir types it");
    const connect = async (u, name) => {
      await u.page.getByRole("button", { name: "Connect", exact: true }).first().click();
      await u.s.getByLabel("Name", { exact: true }).fill(name);
      await u.s.getByRole("button", { name: "Save", exact: true }).click();
      await u.s.getByText(/^Saved/).waitFor({ timeout: 30000 });
    };
    await connect(a, "Alice");
    await a.s.getByRole("button", { name: "Show code" }).click();
    const code = (await a.s.getByLabel("Your connect code", { exact: true }).textContent()).trim();
    await shot(a.app, "alice code");
    await connect(b, "Bashir");
    await b.s.getByText("Enter a code", { exact: true }).click();
    await b.s.getByLabel("Their code").fill(code);
    await b.s.locator("form.enter").getByRole("button", { name: "Connect" }).click();
    await b.s.locator(".done", { hasText: /^Connected/ }).waitFor({ timeout: 60000 });
    await a.s.locator(".done", { hasText: "Connected with Bashir." }).waitFor({ timeout: 60000 });
    await shot(b.app, "bashir connected");
    for (const u of [a, b]) await u.page.keyboard.press("Escape");

    step("alice posts words and a picture");
    const pic = path.join(world.dir, "sea.png");
    fs.writeFileSync(pic, png(640, 400, [40, 110, 160]));
    const words = "First light over the **harbour**";
    await a.s.getByRole("textbox", { name: "Write a post" }).fill(words);
    await a.s.locator('form.composer input[type="file"]').setInputFiles(pic);
    await a.s.getByAltText("Chosen picture 1").waitFor({ timeout: 15000 });
    await a.s.getByRole("button", { name: "Post", exact: true }).click();
    await a.s.locator("article.post", { hasText: "First light over the harbour" }).waitFor({ timeout: 60000 });

    // Bashir's screen looks again when it is opened, as a person would open it.
    const reopen = async (u) => {
      await u.page.reload();
      const door = u.page.getByRole("button", { name: "Social", exact: true }).first();
      await u.app.phoneHome();
      await door.waitFor({ timeout: 30000 });
      if (!(await u.s.isVisible())) await door.click();
      await u.s.waitFor({ timeout: 20000 });
    };
    // Opens the screen until `cond` holds, for as long as a page may take to
    // reach the store and be read back from it.
    const seen = (u, cond, message) =>
      waitFor(
        async () => {
          await reopen(u);
          return waitFor(cond, { timeout: 12000, interval: 300 }).catch(() => false);
        },
        { timeout: 120000, interval: 500, message },
      );
    const postOn = (u, text) => u.s.locator("article.post", { hasText: text });

    step("bashir reads it, picture and all");
    const his = postOn(b, "First light over the harbour");
    await seen(b, () => his.isVisible(), "Bashir to see Alice's post");
    assert.equal(await his.getAttribute("aria-label"), "Post by Alice");
    assert.equal(await his.locator(".text strong").textContent(), "harbour");
    const img = his.getByAltText("Picture 1 of 1 from Alice");
    await img.waitFor({ timeout: 60000 });
    const size = await waitFor(() => img.evaluate((i) => i.complete && i.naturalWidth && [i.naturalWidth, i.naturalHeight]), { message: "the picture to load" });
    assert.equal(Math.round((size[0] / size[1]) * 10), 16, `the picture kept its shape: ${size}`);
    await shot(b.app, "bashir reads");
    assert.equal(await his.getByRole("button", { name: "Post options" }).count(), 0, "a contact's post offers no edit or erase");

    step("alice edits it");
    const options = async (text, item) => {
      await postOn(a, text).getByRole("button", { name: "Post options" }).click();
      await a.page.getByRole("menuitem", { name: item }).click();
    };
    await options("First light", "Edit");
    await a.s.getByRole("textbox", { name: "Post text" }).fill("Second light over the harbour");
    await a.s.getByRole("button", { name: "Save", exact: true }).click();
    await postOn(a, "Second light").waitFor({ timeout: 60000 });
    await seen(b, () => postOn(b, "Second light").isVisible(), "Bashir to see the edit");
    assert.equal(await postOn(b, "First light").count(), 0, "the words before the edit are gone from his screen");

    step("alice is away and bashir starts again: the store still has her page");
    await alice.stop();
    await bashir.restart();
    const b2 = await open(bashir);
    await seen(b2, () => postOn(b2, "Second light").getByAltText("Picture 1 of 1 from Alice").isVisible(), "Bashir to read Alice's page while she is away");

    step("alice comes back and erases it");
    await alice.start();
    await alice.unlock();
    const a2 = await open(alice);
    const mine = postOn(a2, "Second light");
    await mine.waitFor({ timeout: 60000 });
    await mine.getByRole("button", { name: "Post options" }).click();
    await a2.page.getByRole("menuitem", { name: "Erase" }).click();
    await a2.s.getByRole("group", { name: "Erase this post?" }).getByRole("button", { name: "Erase", exact: true }).click();
    await mine.waitFor({ state: "detached", timeout: 60000 });
    await seen(b2, async () => (await postOn(b2, "Second light").count()) === 0 && (await b2.s.getByText("No posts yet").isVisible()), "Bashir's screen to let go of the erased post");
    await shot(b2.app, "bashir after the erase");

    step("alice shuts bashir out, and what she posts next does not open for him");
    const post = async (text) => {
      await a2.s.getByRole("textbox", { name: "Write a post" }).fill(text);
      await a2.s.getByRole("button", { name: "Post", exact: true }).click();
      await postOn(a2, text).waitFor({ timeout: 60000 });
    };
    // One act from the menu on Bashir's page, and its question answered yes.
    const door = async (item, question, yes) => {
      await a2.page.getByRole("button", { name: "Connect", exact: true }).first().click();
      await a2.s.locator("li button", { hasText: "Bashir" }).click();
      await a2.s.getByRole("button", { name: "Contact options" }).click();
      await a2.page.getByRole("menuitem", { name: item }).click();
      const ask = a2.s.getByRole("group", { name: question });
      await shot(a2.app, `alice asked ${yes}`);
      await ask.getByRole("button", { name: yes, exact: true }).click();
      await ask.waitFor({ state: "detached", timeout: 60000 });
    };
    await post("While the door is open");
    await seen(b2, () => postOn(b2, "While the door is open").isVisible(), "Bashir to read the post before the shut-out");
    await door("Shut out…", "Shut out Bashir?", "Shut out");
    await a2.s.getByText("Shut out. Nothing new of yours opens for them.").waitFor({ timeout: 60000 });
    await shot(a2.app, "alice shut bashir out");
    await reopen(a2);
    await post("Behind the closed door");
    // What he had read goes only when a read finds no row for him, so this
    // waits for a read that reached her new page and not for one that failed.
    await seen(b2, async () => (await postOn(b2, "While the door is open").count()) === 0, "Bashir's read to find that the page no longer opens");
    assert.equal(await postOn(b2, "Behind the closed door").count(), 0, "a post made after the shut-out opened for him");
    await b2.s.getByText("Alice: Their page no longer opens for you.").waitFor({ timeout: 20000 });
    await shot(b2.app, "bashir shut out");

    step("alice lets him back in and he reads again");
    await door("Let back in…", "Let back in Bashir?", "Let back in");
    await reopen(a2);
    await seen(b2, () => postOn(b2, "Behind the closed door").isVisible(), "Bashir to read again after being let back in");
    await shot(b2.app, "bashir let back in");
  }, { timeout: 600000 });
}
