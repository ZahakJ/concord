// The personal invite's landing page (docs/j/index.html, PERSONAL-INVITES
// 4.1), served the way a static host serves it. It shows the guild and the
// expiry from the fragment, hands the code to the app by concord://join, and
// otherwise does nothing: no request after load, an injected fetch blocked by
// its policy, nothing in page storage, and the fragment never in the server's
// log. With SHOTS_OUT set it writes the page on a Pixel and a 1440 desktop,
// light and dark.
import fs from "node:fs";
import http from "node:http";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
// The same code internal/app/pinvite_landing_test.go checks this build mints.
const CODE =
  "CP1AQEGah8AwP_uB0JlbnplbmUBJgAkCAESIMKXFPlO7M_w7BMi4Pmg-mdT1Hs1YPNPIqRlXAIMZvs3AQEIBH8AAAEGuiwBATEEfwAAAQa6LaUDJgAkCAESIMKXFPlO7M_w7BMi4Pmg-mdT1Hs1YPNPIqRlXAIMZvs3AAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4fgMOl2gY";
// A guild's own code, the one internal/bridge/joincode_test.go holds.
const GUILD_CODE = "CI1ARAKGyw9Tl9gcYKTpLXG1-j5B0JlbnplbmUBJgAkCAESIC8_153b0J6rjhq4yaEYovzU469ZhBxIr9cA1lr1z8EsAAAA";
const ANDROID_UA = "Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Mobile Safari/537.36";
const IPHONE_UA = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1";

test("the landing page shows the invite, hands it to the app, and sends nothing", async ({ world, assert, step }) => {
  const page = fs.readFileSync(path.join(repo, "docs", "j", "index.html"));
  const seen = [];
  const srv = http.createServer((req, res) => {
    seen.push(req.url);
    if (req.url === "/concord/j" ) {
      res.writeHead(301, { Location: "/concord/j/" });
      return res.end();
    }
    if (req.url === "/concord/j/") {
      res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" });
      return res.end(page);
    }
    res.writeHead(404);
    res.end();
  });
  await new Promise((r) => srv.listen(0, "127.0.0.1", r));
  const base = `http://127.0.0.1:${srv.address().port}`;
  const browser = await world.browser();
  const out = process.env.SHOTS_OUT || "";

  try {
    step("the link as sent, through the host's redirect");
    const ctx = await browser.newContext({ viewport: { width: 412, height: 915 }, deviceScaleFactor: 2, isMobile: true, userAgent: ANDROID_UA, timezoneId: "UTC", locale: "en-GB" });
    const p = await ctx.newPage();
    await p.goto(`${base}/concord/j#c=${CODE}`, { waitUntil: "load" });
    await p.waitForTimeout(800);
    assert.equal(await p.locator("#guild").textContent(), "Benzene");
    assert.ok(/15 January 2027|January 15, 2027/.test(await p.locator("#until").textContent()), await p.locator("#until").textContent());
    assert.equal(await p.locator("#open").getAttribute("href"), `concord://join?c=${CODE}`);
    assert.equal(await p.locator("#dl").textContent(), "Download for Android");
    // What reached the server: the redirect and the page, nothing else.
    const loaded = seen.length;
    assert.deepEqual(seen, ["/concord/j", "/concord/j/"], `the server saw ${seen.join(", ")}`);

    step("nothing after load, and an injected fetch is blocked");
    const fetched = await p.evaluate(async (u) => {
      try {
        await fetch(u + "/leak?" + location.hash.slice(1));
        return "sent";
      } catch {
        return "blocked";
      }
    }, base);
    assert.equal(fetched, "blocked");
    const img = await p.evaluate((u) => new Promise((resolve) => {
      const i = new Image();
      i.onload = () => resolve("loaded");
      i.onerror = () => resolve("blocked");
      i.src = u + "/pixel.png";
    }), base);
    assert.equal(img, "blocked");
    await p.locator("#copy").click().catch(() => {});
    await p.waitForTimeout(500);
    assert.equal(seen.length, loaded, `requests after load reached the server: ${seen.slice(loaded).join(", ")}`);

    step("the fragment never reached the server, and nothing is stored");
    assert.ok(seen.every((u) => !u.includes("CP1") && !u.includes("leak")), `server saw ${seen.join(", ")}`);
    const stored = await p.evaluate(async () => ({
      local: localStorage.length,
      session: sessionStorage.length,
      cookie: document.cookie,
      idb: indexedDB.databases ? (await indexedDB.databases()).length : 0,
    }));
    assert.deepEqual(stored, { local: 0, session: 0, cookie: "", idb: 0 });

    if (out) {
      for (const theme of ["light", "dark"]) {
        await p.emulateMedia({ colorScheme: theme });
        await p.waitForTimeout(200);
        await p.screenshot({ path: path.join(out, `landing-after-phone-${theme}.png`) });
      }
    }
    await ctx.close();

    step("an iPhone is told to open it elsewhere");
    const ictx = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true, userAgent: IPHONE_UA });
    const ip = await ictx.newPage();
    await ip.goto(`${base}/concord/j/#c=${CODE}`);
    assert.ok(await ip.locator("#ios").isVisible());
    assert.ok(!(await ip.locator("#get").isVisible()));
    await ictx.close();

    step("a guild's own invite (CI1) opens the same way, and says anyone with it can join");
    const gctx = await browser.newContext({ viewport: { width: 412, height: 915 }, isMobile: true, userAgent: ANDROID_UA });
    const gp = await gctx.newPage();
    await gp.goto(`${base}/concord/j/#c=${GUILD_CODE}`);
    assert.equal(await gp.locator("#guild").textContent(), "Benzene");
    assert.equal(await gp.locator("#lead").textContent(), "You're invited to");
    assert.equal(await gp.locator("#until").textContent(), "Anyone with this link can join.");
    assert.equal(await gp.locator("#open").getAttribute("href"), `concord://join?c=${GUILD_CODE}`);
    for (const n of [30, 40, 41, 42]) {
      await gp.goto(`${base}/concord/j/#c=${GUILD_CODE.slice(0, n)}`);
      await gp.reload();
      assert.ok(await gp.locator("#bad").isVisible(), `a guild code cut at ${n} did not say the link is incomplete`);
    }
    if (out) {
      await gp.goto(`${base}/concord/j/#c=${GUILD_CODE}`);
      await gp.reload();
      await gp.screenshot({ path: path.join(out, "landing-guild-phone.png") });
    }
    await gctx.close();

    step("a link that lost its fragment says so");
    const bctx = await browser.newContext({ viewport: { width: 1440, height: 900 } });
    const bp = await bctx.newPage();
    await bp.goto(`${base}/concord/j/`);
    assert.ok(await bp.locator("#bad").isVisible());
    await bp.goto(`${base}/concord/j/#c=CP1notacode`);
    await bp.reload();
    assert.ok(await bp.locator("#bad").isVisible());
    if (out) {
      await bp.goto(`${base}/concord/j/#c=${CODE}`);
      await bp.reload();
      for (const theme of ["light", "dark"]) {
        await bp.emulateMedia({ colorScheme: theme });
        await bp.waitForTimeout(200);
        await bp.screenshot({ path: path.join(out, `landing-after-desktop-${theme}.png`) });
      }
    }
    await bctx.close();
  } finally {
    srv.close();
  }
});
