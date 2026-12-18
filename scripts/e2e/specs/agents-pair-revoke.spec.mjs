// Settings, Agents, Add an agent, with a real `concord agent pair` on the
// other end: the dialog gives a command and a code, the agent prints its
// fingerprint, the dialog shows the same one and Approve makes it an agent.
// The code is then dead to anyone else, and Revoke, one tap, takes the agent
// off the list and stops its process.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { spawn } from "node:child_process";
import { test, started } from "../harness.mjs";

test("an agent is paired from Settings, approved by its fingerprint, and revoked", async ({ world, assert, step, waitFor, shot }) => {
  const [alice, mallory] = await world.peers(2, { names: ["Alice", "Mallory"] });
  const a = await alice.open({ viewport: "desktop" });
  const { page } = a;

  step("Settings, Agents, Add an agent gives a command and a code");
  const dlg = await a.openSettings("Agents");
  await dlg.getByRole("button", { name: "Add an agent", exact: true }).click();
  const boxes = page.locator(".cmd code");
  await waitFor(async () => (await boxes.count()) === 2, { timeout: 30000, message: "the command and the pairing code" });
  assert.equal((await boxes.nth(0).textContent()).trim(), "concord agent pair");
  const code = (await boxes.nth(1).textContent()).trim();
  assert.ok(code.length > 20, "a pairing code is shown");

  step("the agent takes the code on its standard input and prints its fingerprint");
  // Not made here: pairing makes the directory, private to its user.
  const home = path.join(world.dir, "agent-scout");
  const runDir = fs.mkdtempSync(path.join(os.tmpdir(), "concord-e2e-agent-"));
  world.tempDirs.push(runDir);
  const errLog = fs.openSync(`${home}.log`, "a");
  const child = spawn(world.cliBin, ["agent", "pair", "--name", "Scout", "--", "/bin/echo", "pong"], {
    env: {
      ...process.env,
      CONCORD_HOME: home,
      XDG_CONFIG_HOME: path.join(runDir, "xdg-config"),
      XDG_RUNTIME_DIR: runDir,
      CONCORD_PASSPHRASE: "",
      CONCORD_BOOTSTRAP: world.bootstrap,
      CONCORD_DISABLE_MDNS: "1",
    },
    cwd: world.dir,
    stdio: ["pipe", "pipe", errLog],
    detached: true,
  });
  fs.closeSync(errLog);
  if (child.pid) started.add(child.pid);
  child.once("exit", () => started.delete(child.pid));
  world.cleanups.push(() => {
    try {
      process.kill(-child.pid, "SIGTERM");
    } catch {}
  });
  let out = "";
  child.stdout.on("data", (d) => (out += d.toString()));
  child.stdin.write(code + "\n");
  child.stdin.end();
  await waitFor(
    () => {
      if (child.exitCode !== null) throw new Error(`the agent exited; see ${home}.log`);
      return /Fingerprint: ([^\n]+)\n/.test(out);
    },
    { timeout: 90000, message: "the agent to print its fingerprint", fatal: (e) => /the agent exited/.test(e.message) },
  );
  const fpr = out.match(/Fingerprint: ([^\n]+)\n/)[1].trim();

  step("the dialog shows that fingerprint, and Approve makes it an agent");
  const shown = page.locator("code.fpr");
  await shown.waitFor({ timeout: 60000 });
  assert.equal((await shown.textContent()).trim(), fpr, "the app and the terminal show the same fingerprint");
  const approve = page.getByRole("button", { name: "Approve", exact: true });
  await waitFor(async () => approve.isEnabled(), { timeout: 60000, message: "Approve to be offered once the agent says it is a bot" });
  await shot(a, "approve by fingerprint");
  await approve.click();
  await page.getByText("3. Where it answers").waitFor({ timeout: 60000 });
  await shot(a, "where it answers");
  await page.getByRole("button", { name: "Done", exact: true }).click();
  await waitFor(async () => (await alice.rpc("Agents")).some((x) => x.fingerprint === fpr), { message: "the agent to be listed" });

  step("the code lets nobody else in");
  let refused = "";
  try {
    await mallory.rpc("JoinViaInvite", code);
  } catch (e) {
    refused = String(e?.message || e);
  }
  assert.ok(refused, "a second account joined an approved agent's pairing chat with its code");

  step("the overview's Agents row names it; its own row says whether it is up and where it answers");
  const row = page.locator("li.agent").filter({ hasText: "Scout" });
  await row.waitFor({ timeout: 30000 });
  await waitFor(async () => (await row.locator("[data-agent-presence]").textContent())?.trim() === "Online", {
    timeout: 60000,
    message: "the running agent to read Online",
  });
  // A list of one opens with its channels showing; the page explains the four modes.
  assert.equal(await row.locator("button.head").getAttribute("aria-expanded"), "true");
  assert.deepEqual(await page.locator("dl.modes dt").evaluateAll((els) => els.map((e) => e.firstChild.textContent.trim())), [
    "Off",
    "Answers me",
    "Answers anyone",
    "Answers everything",
  ]);
  assert.match(await page.locator("dl.modes").innerText(), /Answers anyone\s*Default/);
  assert.match(await page.locator(".adopt code").innerText(), /^concord agent pair --adopt$/);
  await shot(a, "the agents page");
  await a.settingsHome();
  await waitFor(async () => /Scout · online/.test((await page.locator("[data-agents-line]").textContent()) || ""), {
    timeout: 30000,
    message: "the overview's Agents row to name the agent and say it is online",
  });
  await a.settingsSection("Agents");
  await row.waitFor({ timeout: 30000 });

  step("Revoke is one tap: the agent is off the list and its process stops");
  await row.getByRole("button", { name: "Revoke", exact: true }).click();
  await page.getByText("No agents yet.").waitFor({ timeout: 60000 });
  await waitFor(() => child.exitCode !== null, { timeout: 90000, message: "the revoked agent to stop" });
  assert.equal((await alice.rpc("Agents")).length, 0);
  await shot(a, "revoked");
});
