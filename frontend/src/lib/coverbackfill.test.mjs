// coverbackfill.test.mjs — turning "Game box art" on fills in covers for the
// entries that were saved without one.
//
// The bug: a cover was stored only when an entry was added, so a collection
// built while box art (or title search) was off kept its generated tiles after
// the switch went on. These run the backfill as the app wires it and check
// that existing entries get their covers, that only exact-name matches count,
// that nothing is asked while either switch is off, and that misses are
// remembered instead of re-asked on every load.
//
// Run: node src/lib/coverbackfill.test.mjs
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  runBackfill,
  findCovers,
  exactCover,
  mergeCovers,
  needsCover,
  pruneMisses,
  MISS_TTL_MS,
  LOOKUP_GAP_MS,
  MAX_PER_RUN,
} from "./coverbackfill.js";

const CDN = (id) => `https://cdn.cloudflare.steamstatic.com/steam/apps/${id}/library_600x900.jpg`;
const STEAM = {
  portal: [{ name: "Portal", cover: CDN(400) }, { name: "Portal 2", cover: CDN(620) }],
  "portal 2": [{ name: "Portal 2", cover: CDN(620) }],
  "celeste": [{ name: "Celeste", cover: CDN(504230) }],
  // Only near matches: must not be taken.
  "tt": [{ name: "TT Isle of Man", cover: CDN(1) }],
  "co": [],
};

function world({ games, covers = true, search = true, misses = {} }) {
  const w = {
    stored: games.map((g) => ({ ...g })),
    misses: { ...misses },
    asked: [],
    slept: [],
    saves: 0,
    prefs: { gameCovers: covers },
    offDevice: { gameSearch: search },
  };
  w.deps = (now = 1_000_000) => ({
    wanted: () => w.prefs.gameCovers && w.offDevice.gameSearch,
    games: async () => w.stored.map((g) => ({ ...g })),
    search: async (name) => {
      w.asked.push(name);
      return STEAM[name.toLowerCase()] || [];
    },
    loadMisses: () => ({ ...w.misses }),
    saveMisses: (m) => (w.misses = m),
    saveGames: async (list) => {
      w.saves++;
      w.stored = list;
    },
    sleep: async (ms) => void w.slept.push(ms),
    now,
  });
  return w;
}

// The owner's case: a collection added with covers off, then covers turned on.
{
  const w = world({
    games: [{ name: "Portal" }, { name: "Portal 2", cover: "" }, { name: "CO" }, { name: "TT" }],
  });
  const n = await runBackfill(w.deps());
  assert.equal(n, 2);
  assert.equal(w.saves, 1, "one save for the whole pass");
  assert.deepEqual(
    w.stored.map((g) => [g.name, g.cover || ""]),
    [
      ["Portal", CDN(400)],
      ["Portal 2", CDN(620)],
      ["CO", ""],
      ["TT", ""], // "TT Isle of Man" is not "TT"
    ],
  );
  assert.deepEqual(w.asked, ["Portal", "Portal 2", "CO", "TT"]);
  assert.deepEqual(w.slept, [LOOKUP_GAP_MS, LOOKUP_GAP_MS, LOOKUP_GAP_MS], "throttled between lookups");
  assert.deepEqual(Object.keys(w.misses).sort(), ["co", "tt"]);

  // The next load asks nothing: hits are stored, misses remembered.
  w.asked = [];
  assert.equal(await runBackfill(w.deps(1_000_000 + 60_000)), 0);
  assert.deepEqual(w.asked, []);
  // …until the misses expire.
  await runBackfill(w.deps(1_000_000 + MISS_TTL_MS + 1));
  assert.deepEqual(w.asked, ["CO", "TT"]);
}

// Either switch off: nothing is asked, nothing saved.
for (const [covers, search] of [
  [false, true],
  [true, false],
  [false, false],
]) {
  const w = world({ games: [{ name: "Portal" }], covers, search });
  assert.equal(await runBackfill(w.deps()), 0);
  assert.deepEqual(w.asked, []);
  assert.equal(w.saves, 0);
}

// A switch going off mid-run stops it, and the lookup made as it went off is
// not filed as a miss.
{
  const w = world({ games: [{ name: "CO" }, { name: "Portal" }] });
  const d = w.deps();
  const search = d.search;
  d.search = async (name) => {
    const r = await search(name);
    w.offDevice.gameSearch = false;
    return r;
  };
  assert.equal(await runBackfill(d), 0);
  assert.deepEqual(w.asked, ["CO"]);
  assert.deepEqual(w.misses, {});
  assert.equal(w.saves, 0);
}

// A lookup that throws is not a miss; it is asked again next time.
{
  const w = world({ games: [{ name: "Celeste" }] });
  const d = w.deps();
  d.search = async () => {
    throw new Error("offline");
  };
  assert.equal(await runBackfill(d), 0);
  assert.deepEqual(w.misses, {});
  assert.equal(await runBackfill(w.deps()), 1);
  assert.equal(w.stored[0].cover, CDN(504230));
}

// An edit made during the lookups is kept: the merge goes into the collection
// as stored afterwards, and an entry that gained a cover meanwhile keeps it.
{
  const w = world({ games: [{ name: "Portal" }, { name: "Celeste" }] });
  const d = w.deps();
  const search = d.search;
  d.search = async (name) => {
    const r = await search(name);
    if (name === "Celeste") w.stored = [{ name: "Portal", cover: CDN(9) }, { name: "Celeste" }, { name: "Hades" }];
    return r;
  };
  await runBackfill(d);
  assert.deepEqual(w.stored, [{ name: "Portal", cover: CDN(9) }, { name: "Celeste", cover: CDN(504230) }, { name: "Hades" }]);
}

// One pass asks at most MAX_PER_RUN titles.
{
  const games = Array.from({ length: MAX_PER_RUN + 5 }, (_, i) => ({ name: `Game ${i}` }));
  const r = await findCovers(games, { search: async () => [], sleep: async () => {}, now: 5 });
  assert.equal(Object.keys(r.misses).length, MAX_PER_RUN);
}

// Small pieces.
assert.equal(exactCover("  portal ", STEAM.portal), CDN(400));
assert.equal(exactCover("Portal 3", STEAM.portal), "");
assert.equal(exactCover("X", [{ name: "X" }]), "", "a result without a cover is no match");
assert.equal(mergeCovers([{ name: "A", cover: "c" }], { a: "d" }), null, "an existing cover is never replaced");
assert.deepEqual(pruneMisses({ a: 10, b: "x", c: 10 + MISS_TTL_MS }, 10 + MISS_TTL_MS), { c: 10 + MISS_TTL_MS });
assert.deepEqual(needsCover([{ name: "" }, { name: "A", cover: "c" }, { name: "B" }], {}, 0), [{ name: "B" }]);

// The wiring: the box-art switch turning on starts a backfill, and so do the
// title-search switch turning on and the login that loads the app.
{
  const src = readFileSync(new URL("./state.svelte.js", import.meta.url), "utf8");
  const setPref = src.slice(src.indexOf("export function setPref("), src.indexOf("export function backfillGameCovers"));
  assert.match(setPref, /key === "gameCovers" && value\) backfillGameCovers\(\)/);
  assert.match(src, /key === "gameSearch" && on\) backfillGameCovers\(\)/);
  const login = src.slice(src.indexOf("export async function onLogin"), src.indexOf("S.ready = true;", src.indexOf("export async function onLogin")));
  assert.match(login, /backfillGameCovers\(\)/);
  const fn = src.slice(src.indexOf("export function backfillGameCovers"));
  assert.match(fn.slice(0, 600), /S\.prefs\.gameCovers && !!S\.offDevice\.gameSearch/, "gated on both switches");
  assert.match(fn.slice(0, 1200), /api\.searchGames\(name\)/, "through the backend's proxied search");
}

console.log("coverbackfill: ok");
