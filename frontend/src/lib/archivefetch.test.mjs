// Run with: node src/lib/archivefetch.test.mjs
import { coverage, fetchRest } from "./archivefetch.js";

let fails = 0;
function eq(got, want, what) {
  if (JSON.stringify(got) !== JSON.stringify(want)) {
    fails++;
    console.error("FAIL:", what, "\n  got ", JSON.stringify(got), "\n  want", JSON.stringify(want));
  }
}

eq(coverage({ pages: 80, pagesHeld: 12 }), "Searched 12 of 80 pages on this device.", "the part searched");
eq(coverage({ pages: 5, pagesHeld: 5 }), "Searched all 5 pages of the archive.", "all of it");
eq(coverage({}), "", "no archive");

// One page a call until the core says none is missing.
let left = 5;
const progress = [];
let r = await fetchRest({
  fetchPage: async () => ({ fetched: 1, failed: 0, missing: --left }),
  onProgress: (p) => progress.push(`${p.done}/${p.target}`),
  missing: 5,
});
eq(r, { done: 5, failed: 0, stopped: false }, "fetched all five");
eq(progress, ["0/5", "1/5", "2/5", "3/5", "4/5", "5/5"], "progress after every page");

// Bounded: a press never fetches more than the cap.
let calls = 0;
r = await fetchRest({ fetchPage: async () => (calls++, { fetched: 1, missing: 1000 }), cap: 7, missing: 1000 });
eq([r.done, calls], [7, 7], "the cap holds");

// Cancelable: stop() ends it before the next page.
calls = 0;
let stopAt = 3;
r = await fetchRest({ fetchPage: async () => (calls++, { fetched: 1, missing: 100 }), stop: () => calls >= stopAt, missing: 100 });
eq([r.done, r.stopped], [3, true], "stopped after three");

// Pages nobody serves end the loop too (the core stops naming them).
calls = 0;
r = await fetchRest({ fetchPage: async () => (calls++, { fetched: 0, failed: 1, missing: calls < 3 ? 1 : 0 }), missing: 3 });
eq([r.done, r.failed, calls], [0, 3, 3], "failures end it");

if (fails) {
  console.error(`${fails} failed`);
  process.exit(1);
}
console.log("archivefetch: ok");
