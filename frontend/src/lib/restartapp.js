// restartapp.js: restarting Concord from the page, where the platform allows.
//
// On the phone the core lives in the app's own process and outlives the page,
// so a core the OS froze or wedged is not cleared by reloading the page, nor by
// swiping the app away (the "Stay connected" service keeps the process). Only
// a new process clears it; the native shell's restartApp makes one and opens
// Concord again in it. Nowhere else is there anything for the page to restart.

function plugin(win) {
  return win?.Capacitor?.Plugins?.ConcordCore || null;
}

export function canRestartApp(win) {
  return typeof plugin(win)?.restartApp === "function";
}

// restartApp resolves true once the restart is under way (the page is about
// to go with its process), false where it cannot be done.
export async function restartApp(win) {
  const p = plugin(win);
  if (typeof p?.restartApp !== "function") return false;
  try {
    await p.restartApp();
    return true;
  } catch {
    return false;
  }
}
