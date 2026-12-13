// gateraise.js: asking App to put the App Lock gate up.
//
// Two things ask without being App. The login screen, when the core refuses
// an unlock with "app-locked" (a session is open behind the gate, so the
// passphrase is not the problem). And the phone's shell, the moment Concord
// leaves the screen with App Lock on: the gate the core keeps may close a
// moment later (or, on a core stuck under its lock, never), and what is on the
// screen must not stay readable meanwhile.
//
// The gate goes up at once. It comes down only when the core says it is not
// shut (App's syncGate asks SessionState) or the fingerprint opens it; a core
// that does not answer leaves it up.

export const GATE_EVENT = "concord:raise-gate";

export function raiseGate(win) {
  try {
    win?.dispatchEvent?.(new Event(GATE_EVENT));
  } catch {
    /* no window: nothing on screen to cover */
  }
}

// onRaiseGate calls cb on every ask; returns the unsubscribe.
export function onRaiseGate(win, cb) {
  if (!win?.addEventListener) return () => {};
  win.addEventListener(GATE_EVENT, cb);
  return () => win.removeEventListener(GATE_EVENT, cb);
}
