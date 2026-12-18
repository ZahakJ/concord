// Box art for collection entries that were added without it.
//
// A cover is stored on an entry when the entry is added, from the suggestion
// that was picked. Entries typed while title search was off, or picked while
// box art was off, were stored with no cover, and nothing ever looked again:
// turning "Game box art" on later left them on generated tiles for good.
//
// This fills them in through the same proxied Steam search the editor uses
// (SearchGames in internal/app/games.go), so it sends Valve exactly what the
// "Game title search" switch already discloses: a title and your IP. It runs
// only while both that switch and box art are on, takes a cover only from a
// result whose name is the entry's name (case and outer spaces aside), asks
// one title at a time with a pause between, and remembers a title that found
// nothing for MISS_TTL_MS so a load does not ask Valve the same thing again.
//
// The search and the clock are passed in, so this file has no app state and
// the tests can run it as it is.

export const MISS_TTL_MS = 3 * 24 * 60 * 60 * 1000;
export const LOOKUP_GAP_MS = 1500;
export const MAX_PER_RUN = 12;

const keyOf = (name) => String(name || "").trim().toLowerCase();

// pruneMisses drops remembered misses that have expired (and junk values).
export function pruneMisses(misses, now) {
  const out = {};
  for (const [k, at] of Object.entries(misses || {})) {
    if (typeof at === "number" && at <= now && now - at < MISS_TTL_MS) out[k] = at;
  }
  return out;
}

// needsCover lists the entries with no cover that are not a recent miss.
export function needsCover(games, misses, now) {
  const fresh = pruneMisses(misses, now);
  return (games || []).filter((g) => g && keyOf(g.name) && !g.cover && !(keyOf(g.name) in fresh));
}

// exactCover is the cover of the result named exactly `name`, or "".
export function exactCover(name, results) {
  const k = keyOf(name);
  const hit = (results || []).find((r) => r && r.cover && keyOf(r.name) === k);
  return hit ? hit.cover : "";
}

// findCovers looks up the entries that need a cover. `stillWanted` is asked
// before each lookup and after it: when the switches go off mid-run it stops,
// and the answer to a lookup made as they went off is not filed as a miss
// (the backend answers nothing at all while search is off). A lookup that
// throws is not a miss either; it is tried again on the next run.
// Returns { found: {lowercased name: cover}, misses } — misses pruned and
// updated, ready to be stored.
export async function findCovers(
  games,
  { search, sleep, misses = {}, now = Date.now(), gap = LOOKUP_GAP_MS, max = MAX_PER_RUN, stillWanted = () => true },
) {
  const todo = needsCover(games, misses, now).slice(0, max);
  const found = {};
  const nextMisses = pruneMisses(misses, now);
  for (let i = 0; i < todo.length; i++) {
    if (!stillWanted()) break;
    if (i) await sleep(gap);
    if (!stillWanted()) break;
    const name = todo[i].name.trim();
    let results;
    try {
      results = await search(name);
    } catch {
      continue;
    }
    if (!stillWanted()) break;
    const cover = exactCover(name, results);
    if (cover) found[keyOf(name)] = cover;
    else nextMisses[keyOf(name)] = now;
  }
  return { found, misses: nextMisses };
}

// coverMap is { lowercased name: cover } for the entries that have one.
export function coverMap(games) {
  const out = {};
  for (const g of games || []) if (g?.cover) out[keyOf(g.name)] = g.cover;
  return out;
}

// mergeCovers puts found covers on the entries still without one. It returns
// the new list, or null when nothing changed, so a caller saves only real
// changes. An entry that has a cover keeps it.
export function mergeCovers(games, found) {
  let changed = false;
  const next = (games || []).map((g) => {
    const c = !g.cover && found[keyOf(g.name)];
    if (!c) return g;
    changed = true;
    return { ...g, cover: c };
  });
  return changed ? next : null;
}

// runBackfill is one whole pass, with the app's pieces passed in:
//   wanted()        both switches on, right now
//   games()         the stored collection, read fresh (async)
//   search(name)    the proxied Steam search
//   loadMisses() / saveMisses(m)   the remembered misses
//   saveGames(list) persists the collection
// It saves the collection only when a cover was found, and merges into the
// collection as stored AFTER the lookups, so an edit made meanwhile is kept.
// Resolves to the number of covers found (0 when nothing was saved).
export async function runBackfill({ wanted, games, search, loadMisses, saveMisses, saveGames, sleep, now = Date.now() }) {
  if (!wanted()) return 0;
  const before = await games();
  if (!needsCover(before, loadMisses(), now).length) return 0;
  const { found, misses } = await findCovers(before, { search, sleep, misses: loadMisses(), now, stillWanted: wanted });
  saveMisses(misses);
  if (!Object.keys(found).length || !wanted()) return 0;
  const next = mergeCovers(await games(), found);
  if (!next) return 0;
  await saveGames(next);
  return Object.keys(found).length;
}
