import { holdSeat, standDownMessage } from "./voiceseat.js";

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

// What the page says, from the seat table.
check("moved", standDownMessage({ dm: "tab-2" }, "dm", "tab-1") === "Your call moved to another window");
check("lost: nobody holds it", standDownMessage({}, "dm", "tab-1") === "This window was asleep and lost the call");
check("lost: no table", standDownMessage(undefined, "dm", "tab-1") === "This window was asleep and lost the call");

if (failures) {
  console.log(`voiceseat.test.mjs: ${failures} failure(s)`);
  process.exit(1);
}
console.log("voiceseat.test.mjs: OK");
