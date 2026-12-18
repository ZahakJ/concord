// The update flow's pure parts, testable without a page (updatestage.test.mjs).

// "12.4 MB of 48.0 MB": the download's bytes, in the unit of the total.
export function progressWords(done, total) {
  const mb = (n) => (n / (1024 * 1024)).toFixed(1);
  if (!(done > 0)) return total > 0 ? `0 MB of ${mb(total)} MB` : "Starting…";
  if (!(total > 0)) return `${mb(done)} MB`;
  return `${mb(Math.min(done, total))} MB of ${mb(total)} MB`;
}

// What the update dialog should show for the core's UpdateProgress, plus
// what the Android installer has said since (install: null | "starting" |
// "needs-permission" | "confirm" | "cancelled" | "failed" | "installed").
export function updateStage(p, install) {
  const phase = p?.phase || "idle";
  if (phase === "downloading") return "downloading";
  if (phase === "verifying") return "verifying";
  if (phase === "error") return "error";
  if (phase === "ready") {
    if (p.install !== "android") return "restart";
    return install || "install";
  }
  return "offer";
}

// The note a restart leaves for the unlock page: if the new process comes up
// locked after all (Windows, or a carried unlock that could not be used), the
// page says why instead of just asking for the passphrase. Login.svelte reads
// it, and only for two minutes.
export function restartNote(now = Date.now()) {
  return `updated:${now}`;
}
export function readRestartNote(v, now = Date.now()) {
  const m = /^updated:(\d+)$/.exec(v || "");
  return !!m && now - Number(m[1]) < 120000;
}

