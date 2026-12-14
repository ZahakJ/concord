// Cold start from a personal invite on Android (PERSONAL-INVITES 4.3, 4.4,
// S7). Alice, the guild's owner, mints Grace's invite with the CLI. On a
// fresh emulator install the OS opens Concord with the concord://join link:
// the first-run screen names the guild and asks no name; after the recovery
// phrase the Join dialog stands ready with the invite; one press redeems it,
// the consent names Grace, and "Yes" lands in the guild with her archived
// messages on screen. The whole run, from the OS opening the link to the
// first archived row on screen, has a time budget.
//
// Needs an emulator and a debug APK of this tree, so it runs only when
// ANDROID_SERIAL and ANDROID_APK are set; otherwise it does nothing. The
// emulator reaches Alice's node and the rendezvous through `adb reverse`.
// One emulator at a time, never the owner's phone.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import net from "node:net";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "../harness.mjs";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
const serial = process.env.ANDROID_SERIAL || "";
const apk = process.env.ANDROID_APK || "";
const PKG = "app.concord.mobile";
const BUDGET_MS = 120000;

const adbBin = () => path.join(process.env.ANDROID_HOME || path.join(process.env.HOME, "Android", "Sdk"), "platform-tools", "adb");
const adb = (...args) => execFileSync(adbBin(), ["-s", serial, ...args], { encoding: "utf8", timeout: 120000 });

test("a personal invite opened on Android lands in the guild from a cold start", async ({ world, assert, step, waitFor }) => {
  if (!serial || !apk) {
    step("no emulator (ANDROID_SERIAL, ANDROID_APK unset): nothing to do");
    return;
  }
  const out = process.env.SHOTS_OUT || "";
  const pw = await import(path.join(process.env.PLAYWRIGHT_CORE, "index.mjs"));

  const [alice] = await world.peers(1, { names: ["Alice"] });
  const g = await world.guild({ name: "Benzene", members: [alice] });
  const dir = path.join(alice.home, "..", "benzene-export");
  fs.mkdirSync(dir, { recursive: true });
  execFileSync("go", ["run", "scripts/make-export-fixture.go", "-clone", dir], { cwd: repo, stdio: "ignore" });

  step("Alice imports the export and mints Grace's invite with the CLI");
  const job = await alice.rpc("ImportChatExport", g.id, dir, { maxAttachmentBytes: 5 << 20, includeImages: true, includeReactions: true, includeEmoji: true });
  await waitFor(async () => {
    const st = await alice.rpc("ChronicleImportStatus", job);
    if (st && !st.running && st.error) throw new Error(`import: ${st.error}`);
    return st && !st.running && st.finished;
  }, { timeout: 90000, message: "the import to finish" });
  await alice.rpc("ChronicleLocateExport", g.id, dir);
  const work = path.join(alice.home, "..", "invites");
  fs.mkdirSync(work, { recursive: true, mode: 0o700 });
  const cli = path.join(work, "concord");
  execFileSync("go", ["build", "-o", cli, "./cmd/concord"], { cwd: repo, stdio: "ignore" });
  await alice.stop();
  const port = await new Promise((resolve) => {
    const srv = net.createServer().listen(0, "127.0.0.1", () => {
      const p = srv.address().port;
      srv.close(() => resolve(p));
    });
  });
  fs.writeFileSync(path.join(alice.home, "netconfig.json"), JSON.stringify({ bootstrap: world.bootstrap.split(","), publicDHT: false, listenPort: port }), { mode: 0o600 });
  const env = {
    ...process.env,
    CONCORD_HOME: alice.home,
    XDG_CONFIG_HOME: path.join(alice.home, "xdg-config"),
    XDG_RUNTIME_DIR: alice.runtimeDir(),
    CONCORD_PASSPHRASE: alice.passphrase,
    CONCORD_DISABLE_MDNS: "1",
    CONCORD_BOOTSTRAP: world.bootstrap,
  };
  const plan = execFileSync(cli, ["invites", "plan", "--guild", "Benzene", "--min-messages", "1"], { env }).toString();
  const graceLine = plan.split("\n").find((l) => !l.startsWith("#") && l.split("\t")[2] === "Grace");
  assert.ok(graceLine, `Grace is in the plan:\n${plan}`);
  fs.writeFileSync(path.join(work, "plan.tsv"), graceLine + "\n");
  execFileSync(cli, ["invites", "mint", "--guild", "Benzene", "--plan", path.join(work, "plan.tsv"), "--out", path.join(work, "outbox.jsonl")], { env });
  const minted = JSON.parse(fs.readFileSync(path.join(work, "outbox.jsonl"), "utf8").trim().split("\n")[0]);
  const code = /#c=(CP1[A-Za-z0-9_-]+)/.exec(minted.url)?.[1];
  assert.ok(code, `a personal link: ${minted.url}`);
  await alice.start();
  await alice.unlock();

  step("the emulator reaches Alice and the rendezvous on the host's loopback");
  const ports = new Set([port]);
  for (const a of world.bootstrap.split(",")) {
    const m = /\/tcp\/(\d+)/.exec(a);
    if (m) ports.add(Number(m[1]));
  }
  for (const p of ports) adb("reverse", `tcp:${p}`, `tcp:${p}`);

  step("a fresh install; the OS opens Concord with the link");
  adb("install", "-r", apk);
  adb("shell", "pm", "clear", PKG);
  const t0 = Date.now();
  adb("shell", "am", "start", "-W", "-a", "android.intent.action.VIEW", "-d", `'concord://join?c=${code}'`, PKG);
  const [dev] = (await pw._android.devices()).filter((d) => d.serial() === serial);
  let page;
  await waitFor(async () => {
    page = await (await dev.webView({ pkg: PKG }, { timeout: 5000 })).page();
    return !!page;
  }, { timeout: 60000, message: "Concord's WebView" });
  const shot = async (name) => out && (await dev.screenshot({ path: path.join(out, `${name}.png`) }));

  try {
    step("first run names the invite and asks no name");
    await page.getByTestId("first-run-invite").waitFor({ timeout: 60000 });
    assert.ok((await page.getByTestId("first-run-invite").innerText()).includes("Benzene"));
    assert.equal(await page.getByRole("textbox", { name: "Your name" }).count(), 0);
    await shot("android-first-run-invite");
    await page.locator('input[aria-label="Choose a passphrase"]').fill("emu-pass-grace-1");
    await page.locator('input[aria-label="Confirm passphrase"]').fill("emu-pass-grace-1");
    await page.getByRole("button", { name: "Create account" }).click();

    step("the recovery phrase, as everyone's first run has it");
    await page.getByRole("button", { name: "Show the phrase" }).click({ timeout: 60000 });
    const words = await page.evaluate(() => {
      const t = document.body.innerText.split(/\n+/).map((s) => s.trim());
      const w = {};
      for (let i = 0; i + 1 < t.length; i++) if (/^\d{1,2}$/.test(t[i]) && /^[a-z]+$/.test(t[i + 1])) w[t[i]] = t[i + 1];
      return w;
    });
    assert.equal(Object.keys(words).length, 24, "24 words on screen");
    await page.getByRole("button", { name: "I've written it down" }).click();
    for (const input of await page.locator('input[aria-label^="Word "]').all()) {
      const n = /Word (\d+)/.exec(await input.getAttribute("aria-label"))[1];
      await input.fill(words[n]);
    }
    await page.getByRole("button", { name: "Confirm" }).click();

    step("the Join dialog stands ready with the invite; one press redeems it");
    const join = page.getByRole("button", { name: "Join", exact: true });
    await join.waitFor({ timeout: 60000 });
    await page.getByText("A personal invite, made for one person").waitFor();
    await join.click();
    const consent = page.getByTestId("pinvite-consent");
    await consent.waitFor({ timeout: 90000 });
    assert.ok((await consent.innerText()).includes("Grace"));
    await shot("android-consent");
    await page.getByTestId("pinvite-accept").click();

    step("welcomed, and in the guild with Grace's history on screen");
    await page.getByTestId("pinvite-welcome").waitFor({ timeout: 30000 });
    await shot("android-welcome");
    await page.getByTestId("pinvite-enter").click();
    await page.locator(".msg.arc[data-arc-id]").first().waitFor({ timeout: BUDGET_MS });
    const took = Date.now() - t0;
    await shot("android-landed");
    step(`from the link to the first archived row: ${(took / 1000).toFixed(1)}s`);
    assert.ok(took < BUDGET_MS, `the run took ${took}ms, over the ${BUDGET_MS}ms budget`);
    await waitFor(async () => (await alice.rpc("ChronicleLinks", g.id))?.some((l) => l.basis === "invite" && l.unconfirmed), {
      timeout: 60000,
      message: "Alice to see Grace linked, unconfirmed",
    });
  } finally {
    await dev.close().catch(() => {});
    for (const p of ports) {
      try {
        adb("reverse", "--remove", `tcp:${p}`);
      } catch {
        /* already gone */
      }
    }
  }
});
