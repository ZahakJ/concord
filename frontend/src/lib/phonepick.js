// phonepick.js — choosing a chat export on the phone.
//
// Android's apps cannot read the shared storage by path, so the import
// wizard's path field is no use there. The system document picker (Storage
// Access Framework) is: the person picks a folder or a file, the app gets
// read access to exactly that, and ConcordCore.pickImport copies it into the
// app's own storage and answers with the copy's path, which the core's
// importer then reads like any other. An APK without the method (an older
// one) reports no picker and the wizard falls back to its in-app browser.

function core() {
  return (typeof window !== "undefined" && window.Capacitor?.Plugins?.ConcordCore) || null;
}

export function hasPhonePicker() {
  const p = core();
  return !!(p && typeof p.pickImport === "function");
}

// phonePick resolves to the copied path, or "" when the picker was dismissed.
export async function phonePick(folder) {
  const p = core();
  if (!p || typeof p.pickImport !== "function") return "";
  const r = await p.pickImport({ folder: !!folder });
  return (r && typeof r.path === "string" && r.path) || "";
}
