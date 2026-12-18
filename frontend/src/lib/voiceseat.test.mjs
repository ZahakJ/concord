import { holdSeat, standDownMessage, workerTicker } from "./voiceseat.js";

let failures = 0;
const check = (name, ok) => {
  if (!ok) {
    failures++;
    console.log("  FAIL", name);
  }
};
const flush = () => new Promise((r) => setTimeout(r, 0));

// A fake clock: tick() runs every registered beat once.
function fakeTicker() {
  const fns = new Set();
  return {
    tick: (ms, fn) => {
      fns.add(fn);
      return () => fns.delete(fn);
    },
    fire: () => fns.forEach((fn) => fn()),
    get count() {
      return fns.size;
    },
  };
}

// Still held: nothing happens, beat after beat.
{
  const t = fakeTicker();
  const lost = [];
  let beats = 0;
  const stop = holdSeat("dm", {
    beat: async () => (beats++, ["dm"]),
    lost: (c) => lost.push(c),
    tick: t.tick,
  });
  t.fire();
  t.fire();
  await flush();
  check("beats at once and on every tick", beats === 3);
  check("a held call is not stood down", lost.length === 0);
  stop();
  check("stopping stops the ticker", t.count === 0);
}

// The answer leaves the call out: stand down.
{
  const t = fakeTicker();
  const lost = [];
  holdSeat("dm", {
    beat: async () => [],
    lost: (c) => lost.push(c),
    tick: t.tick,
  });
  await flush();
  check("a call missing from the answer is stood down", lost.length === 1 && lost[0] === "dm");
}

// A late answer, arriving after the page moved on (the effect re-ran for a
// new call), is about the old one: it must not stand anything down.
{
  const t = fakeTicker();
  const lost = [];
  let answer;
  const stop = holdSeat("dm", {
    beat: () => new Promise((r) => (answer = r)),
    lost: (c) => lost.push(c),
    tick: t.tick,
  });
  stop();
  answer([]);
  await flush();
  check("an answer after the stop is ignored", lost.length === 0);
}

// A failed beat (the core restarting, a network blip) is not a lost call.
{
  const lost = [];
  holdSeat("dm", {
    beat: async () => Promise.reject(new Error("down")),
    lost: (c) => lost.push(c),
    tick: fakeTicker().tick,
  });
  await flush();
  check("a failed beat stands nothing down", lost.length === 0);
}

// A worker that was made but then fails to load (its script refused or
// unreachable — only its error event says so) must not leave the page
// without a beat: it is dropped and the page's own timer takes over.
{
  const made = [];
  class FailingWorker {
    constructor() {
      made.push(this);
      setTimeout(() => this.onerror?.(new Event("error")), 5);
    }
    terminate() {
      this.terminated = true;
    }
  }
  let ticks = 0;
  const stop = workerTicker(10, () => ticks++, FailingWorker);
  await new Promise((r) => setTimeout(r, 80));
  check("the failed worker is terminated", made.length === 1 && made[0].terminated);
  check("the page's own timer beats instead", ticks >= 3);
  stop();
  const after = ticks;
  await new Promise((r) => setTimeout(r, 40));
  check("stopping stops the fallback timer", ticks === after);
}

// A worker that loads beats through its messages, and no page timer runs.
{
  class GoodWorker {
    constructor() {
      GoodWorker.last = this;
    }
    terminate() {
      this.terminated = true;
    }
  }
  let ticks = 0;
  const stop = workerTicker(10, () => ticks++, GoodWorker);
  GoodWorker.last.onmessage();
  GoodWorker.last.onmessage();
  await new Promise((r) => setTimeout(r, 40));
  check("a working worker drives the beat alone", ticks === 2);
  stop();
  check("stopping terminates the worker", GoodWorker.last.terminated);
  GoodWorker.last.onerror?.(new Event("error"));
  await new Promise((r) => setTimeout(r, 40));
  check("an error after the stop starts nothing", ticks === 2);
}

// A constructor that throws at once falls back too.
{
  let ticks = 0;
  const stop = workerTicker(
    10,
    () => ticks++,
    function () {
      throw new Error("refused");
    },
  );
  await new Promise((r) => setTimeout(r, 50));
  stop();
  check("a refused worker falls back to the page's timer", ticks >= 2);
}

// What the page says, from the seat table.
check("moved", standDownMessage({ dm: "tab-2" }, "dm", "tab-1") === "Your call moved to another window");
check("lost: nobody holds it", standDownMessage({}, "dm", "tab-1") === "This window was asleep and lost the call");
check("lost: no table", standDownMessage(undefined, "dm", "tab-1") === "This window was asleep and lost the call");

if (failures) {
  console.log(`voiceseat.test.mjs: ${failures} failure(s)`);
  process.exit(1);
}
console.log("voiceseat.test.mjs: OK");
