import { askIdentity, askFew, backoff, wakeableSleep } from "./identityprobe.js";
import { canRestartApp, restartApp } from "./restartapp.js";

let failures = 0;
const check = (what, ok) => {
  if (!ok) {
    console.error(`  FAIL ${what}`);
    failures++;
  }
};
const noSleep = () => Promise.resolve();

// The bug: a HasIdentity that failed was taken for "no account", and the
// create screen went up over an account that was there. An error must be
// retried, never answered.
{
  const answers = [new Error("Concord isn't responding — trying to reconnect"), new Error("rpc HasIdentity: HTTP 502"), true];
  const misses = [];
  const has = await askIdentity(
    async () => {
      const a = answers.shift();
      if (a instanceof Error) throw a;
      return a;
    },
    { sleep: noSleep, onMiss: (n) => misses.push(n) },
  );
  check("two failures then true: the account is found", has === true);
  check("each failure is reported as a miss", misses.join(",") === "1,2");
}
{
  // Failing forever never resolves to false: it keeps asking until stopped.
  let asked = 0;
  let stop = false;
  const has = await askIdentity(
    async () => {
      if (++asked === 5) stop = true;
      throw new Error("down");
    },
    { sleep: noSleep, stopped: () => stop },
  );
  check("a core that never answers is never 'no account'", has === null && asked === 5);
}
{
  const has = await askIdentity(async () => false, { sleep: noSleep });
  check("only the core's own false is no account", has === false);
}
{
  const has = await askIdentity(
    async () => {
      throw Object.assign(new Error("locked"), { code: "app-locked" });
    },
    { sleep: noSleep },
  );
  check("the App Lock gate's refusal means an account is there", has === true);
}
{
  let n = 0;
  const has = await askIdentity(async () => (++n < 3 ? undefined : true), { sleep: noSleep });
  check("a non-answer (no boolean) is retried, not read as false", has === true && n === 3);
}
{
  // A call that never settles counts as a miss after the timeout.
  let n = 0;
  const misses = [];
  const has = await askIdentity(() => (++n === 1 ? new Promise(() => {}) : true), {
    sleep: noSleep,
    timeout: 20,
    onMiss: (m, err) => misses.push(err?.timeout),
  });
  check("a hung call times out and is asked again", has === true && misses.length === 1 && misses[0] === true);
}
check("backoff starts at half a second", backoff(1) === 500);
check("backoff doubles", backoff(3) === 2000);
check("backoff is capped at ten seconds", backoff(20) === 10000);
{
  let n = 0;
  const v = await askFew(
    async () => {
      if (++n < 2) throw new Error("away");
      return { name: "ada" };
    },
    { sleep: noSleep },
  );
  check("askFew retries then answers", v?.name === "ada");
  const none = await askFew(
    async () => {
      throw new Error("away");
    },
    { sleep: noSleep, tries: 2, fallback: "x" },
  );
  check("askFew gives up to its fallback", none === "x");
}
{
  const w = wakeableSleep();
  const t0 = Date.now();
  const p = w.sleep(5000);
  w.wake();
  await p;
  check("Retry ends the wait at once", Date.now() - t0 < 1000);
}
{
  check("no restart off the phone", !canRestartApp({}) && (await restartApp({})) === false);
  let called = 0;
  const win = { Capacitor: { Plugins: { ConcordCore: { restartApp: async () => called++ } } } };
  check("the phone can restart", canRestartApp(win) && (await restartApp(win)) === true && called === 1);
  const bad = { Capacitor: { Plugins: { ConcordCore: { restartApp: async () => { throw new Error("no"); } } } } };
  check("a refused restart says so", (await restartApp(bad)) === false);
}

if (failures) {
  console.error(`identityprobe: ${failures} failure(s)`);
  process.exit(1);
}
console.log("identityprobe: ok");
