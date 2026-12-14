// The update flow's pieces that are not drawing: progress words, the Android
// installer bridge, and the restart into a new build. ModalUpdate draws them;
// the About card shares the restart.
import { api } from "./api.js";
import { S } from "./state.svelte.js";
import { restartNote } from "./updatestage.js";

export { progressWords, updateStage, readRestartNote, restartNote } from "./updatestage.js";

const core = () => globalThis.window?.Capacitor?.Plugins?.ConcordCore;

// Whether Android lets Concord install apps ("Install unknown apps").
export async function canInstallUpdates() {
  try {
    return !!(await core()?.updateInstallState?.())?.canInstall;
  } catch {
    return false;
  }
}

export async function openInstallPermission() {
  await core()?.openInstallPermission?.();
}

// Hands the staged, verified APK to the system. Resolves {status, message}.
export async function installStagedUpdate() {
  const c = core();
  if (!c?.installUpdate) return { status: "failed", message: "This build cannot install updates itself." };
  try {
    return await c.installUpdate();
  } catch (err) {
    return { status: "failed", message: err?.message || String(err) };
  }
}

// The system's answers to the install session: {status, message}.
export function onInstallResult(fn) {
  const c = core();
  if (!c?.addListener) return () => {};
  const h = c.addListener("updateInstall", fn);
  return () => {
    Promise.resolve(h)
      .then((x) => x?.remove?.())
      .catch(() => {});
  };
}

// Restart the backend into the new binary, wait for the NEW build to be the
// one answering, then reload. A curtain (S.restarting, App.svelte) covers the
// outgoing UI meanwhile; the poll compares the version and the core's boot id
// so a reply from the old process cannot trigger a reload into the old page.
export async function restartIntoNewBuild() {
  const before = await api.appVersion().catch(() => "");
  const bootBefore = await api.bootId().catch(() => "");
  try {
    sessionStorage.setItem("concord.sessionEnded", restartNote());
  } catch {
    /* private mode: the unlock page just will not say why */
  }
  S.restarting = true;
  S.modal = null;
  try {
    await api.restartApp();
  } catch {
    /* the connection may drop mid-response — that IS the restart */
  }
  const t0 = Date.now();
  const timer = setInterval(async () => {
    try {
      const boot = bootBefore ? await api.bootId().catch(() => "") : "";
      const v = await api.appVersion();
      if ((v && v !== before) || (boot && boot !== bootBefore)) {
        clearInterval(timer);
        location.reload();
        return;
      }
    } catch {
      /* backend mid-swap — keep waiting */
    }
    if (Date.now() - t0 > 45000) {
      clearInterval(timer);
      location.reload();
    }
  }, 600);
}
