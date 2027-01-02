// "Search the rest": the archive pages this device does not hold, brought one
// at a time so the reader sees how far it has got and can stop it.
//
// The core decides which page comes next and when none is left
// (ChronicleFetchPages: newest first, a page no member serves is not asked
// for again); this only loops, counts and stops. FETCH_CAP bounds one press:
// an archive of a decade is thousands of pages, and nobody asked for all of
// them by pressing a button once.
export const FETCH_CAP = 300;

// fetchRest calls fetchPage() (one page a call) until the core says nothing is
// missing, the cap is reached, or stop() says so. onProgress({ done, target })
// is told after every page; target is the pages this press will fetch at most.
export async function fetchRest({ fetchPage, onProgress = () => {}, stop = () => false, cap = FETCH_CAP, missing = cap }) {
  let done = 0;
  let failed = 0;
  let target = Math.min(cap, Math.max(1, missing));
  onProgress({ done, target });
  while (done + failed < cap && !stop()) {
    const r = await fetchPage();
    done += r?.fetched || 0;
    failed += r?.failed || 0;
    target = Math.min(cap, done + failed + (r?.missing || 0));
    onProgress({ done, target });
    if (!r || (!r.missing && !r.fetched && !r.failed) || !r.missing) break;
  }
  return { done, failed, stopped: stop() };
}

// coverage is the sentence under the archive's search results.
export function coverage({ pages = 0, pagesHeld = 0 } = {}) {
  if (!pages) return "";
  if (pagesHeld >= pages) return `Searched all ${pages.toLocaleString()} pages of the archive.`;
  return `Searched ${pagesHeld.toLocaleString()} of ${pages.toLocaleString()} pages on this device.`;
}
