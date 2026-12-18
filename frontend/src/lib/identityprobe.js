// identityprobe.js: whether this device holds an account, asked until the core
// gives a real answer.
//
// The login screen picks "Unlock Concord" or "Create your account" from this
// one answer, so an error must never stand in for "no". It used to: any
// failure of HasIdentity (a core the phone had frozen, a page reloaded after
// its renderer crashed, the App Lock gate refusing the call) put the create
// screen over an account that was there all along, inviting the user to make
// a second one. Now only the core saying false shows that screen; anything
// else is retried, and the page says it is waiting.

// How long one question may take before it counts as unanswered. A core that
// is busy answers HasIdentity in milliseconds; one that has not answered in
// this long is wedged or frozen, and the user should see that rather than a
// screen that says "Loading…" forever.
export const ASK_TIMEOUT = 8000;

// The wait before the next try after `misses` unanswered ones: half a second,
// doubling, at most ten.
export function backoff(misses) {
  return Math.min(10000, 500 * 2 ** Math.max(0, misses - 1));
}

// After this many misses the page offers to restart Concord (on the phone,
// where a wedged core lives in the app's own process and only a restart of
// that process clears it).
export const OFFER_RESTART_AFTER = 3;

function withTimeout(p, ms) {
  let t;
  const late = new Promise((_, reject) => {
    t = setTimeout(() => reject(Object.assign(new Error("Concord's core did not answer"), { timeout: true })), ms);
  });
  return Promise.race([p, late]).finally(() => clearTimeout(t));
}

// askIdentity asks `ask` (api.hasIdentity) until it answers true or false.
//
//   sleep(ms)       waits between tries; the caller's version can be cut short
//                   by a Retry button.
//   onMiss(n, err)  told of each unanswered try, n counting from 1.
//   stopped()       true once the caller has gone (the screen unmounted).
//
// Resolves true or false, or null if stopped. An "app-locked" refusal is an
// answer: the App Lock gate only exists over an open session, so there is an
// account.
export async function askIdentity(ask, { sleep, onMiss, stopped = () => false, timeout = ASK_TIMEOUT } = {}) {
  for (let misses = 0; ; ) {
    if (stopped()) return null;
    let err;
    try {
      const v = await withTimeout(Promise.resolve().then(ask), timeout);
      if (v === true || v === false) return v;
      err = new Error("Concord's core gave no answer");
    } catch (e) {
      if (e?.code === "app-locked") return true;
      err = e;
    }
    if (stopped()) return null;
    misses++;
    onMiss?.(misses, err);
    await sleep(backoff(misses));
  }
}

// askFew asks `ask` up to `tries` times for something nice to have (the
// account name on the unlock screen): an error is retried, then given up on,
// and never turned into an answer. Resolves the value or `fallback`.
export async function askFew(ask, { tries = 3, sleep, fallback = null, timeout = ASK_TIMEOUT } = {}) {
  for (let i = 1; i <= tries; i++) {
    try {
      return await withTimeout(Promise.resolve().then(ask), timeout);
    } catch (e) {
      if (i < tries) await sleep(backoff(i));
    }
  }
  return fallback;
}

// wakeableSleep is a sleep a Retry button can end early: sleep(ms) waits,
// wake() ends the current wait at once.
export function wakeableSleep() {
  let wake = () => {};
  return {
    sleep: (ms) =>
      new Promise((resolve) => {
        const t = setTimeout(done, ms);
        function done() {
          clearTimeout(t);
          wake = () => {};
          resolve();
        }
        wake = done;
      }),
    wake: () => wake(),
  };
}
