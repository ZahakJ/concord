// pickmedia.js — photos and videos from Android, into the composer.
//
// Two ways in, both ending here, and neither asks for any permission. The
// "+" panel's photo area is Android's embedded photo picker (lib/embedpicker.js,
// PickerPlugin), where the phone has one; its Photos button, and the photo
// area where there is no embedded picker, open the full system photo picker
// (ConcordCore.pickMedia, androidx's PickMultipleVisualMedia). Either way the
// system draws the library, the person picks up to ten, and only those reach
// the app. Concord never asks for access to the photo library or to storage;
// CI checks the merged manifest for that (scripts/check-media-permissions.mjs).
//
// What either returns has the shape of a share-sheet event: the native side
// copied each pick up to 25 MB into the app's private cache, and streamed
// each larger one straight into the core's large-file store (ShareIntake,
// same caps and skip reasons), so staging is the share path's: a copy
// through the composer's own attachFile, a staged file through its
// attachStaged (stageShare below). A PNG, JPEG, GIF or WebP photo has its
// location and the rest of its metadata removed when it is sealed (cleanImage
// in internal/app), as for every other way a picture is attached. A video,
// and a HEIC or HEIF photo this renderer cannot read, go as files and lose
// their location and device details in the core (internal/bmffmeta); one it
// cannot clean is held for the person's choice (lib/mediastrip.js).

import { parseShare, fileSrc, skippedNote } from "./sharein.js";

// The most the picker lets a person select at once (ShareIntake.MAX_ITEMS).
export const PICK_MAX = 10;

// nativePicker is the plugin when this is the Android app and its build has
// pickMedia, else null (desktop, a browser, an older APK): the sheet then
// keeps its one "Photo or file" tile.
export function nativePicker(cap) {
  const core = cap?.Plugins?.ConcordCore;
  if (!core || typeof core.pickMedia !== "function") return null;
  const platform = typeof cap.getPlatform === "function" ? cap.getPlatform() : "";
  return platform === "android" ? core : null;
}

// pickAndStage runs one pick: opens the picker, stages every copy that came
// back through `attach(file)` and every staged file through
// `attachStaged(entry)`, and has the copies deleted afterwards, staged or
// not. Resolves to { picked, staged, note } where note is the one line to
// show for anything that did not make it ("" when everything did, or the
// person backed out). `onBack` is called once the picker has answered, before
// its files are fetched. `fetchImpl` is the page's fetch; tests pass their own.
export async function pickAndStage({ core, cap, attach, attachStaged, discard, onBack, fetchImpl = fetch }) {
  const res = await core.pickMedia({ max: PICK_MAX });
  onBack?.();
  return stageShare({ res, core, cap, attach, attachStaged, discard, fetchImpl });
}

// stageShare is the second half of a pick: every private copy in `res` (a
// share-shaped result) is fetched once and staged through `attach(file)`,
// then all of them are deleted, staged or not. A file the native side staged
// in the core goes to `attachStaged(entry)`; one that cannot be held (no
// attachStaged, or it refused; "full" when the tray already said it was) is
// dropped from the core with
// `discard(stagedId)`, so nothing staged is left behind unnamed. `core` is
// the plugin with releaseShared (ConcordCore).
export async function stageShare({ res, core, cap, attach, attachStaged, discard, fetchImpl = fetch }) {
  const share = parseShare(res);
  const paths = [...share.files.filter((f) => f.path).map((f) => f.path), ...share.skipped.filter((s) => s.path).map((s) => s.path)];
  for (const s of share.skipped) if (s.staged) await discardQuietly(discard, s.staged);
  const skipped = [...share.skipped];
  let staged = 0;
  try {
    for (const f of share.files) {
      if (f.staged) {
        try {
          if (!attachStaged) throw new Error("no place for a staged file");
          const held = await attachStaged(f);
          // "full": the tray said so itself; dropped without a second note.
          if (held === "full") {
            await discardQuietly(discard, f.staged);
            continue;
          }
          if (held === false) throw new Error("not held");
          staged++;
        } catch {
          await discardQuietly(discard, f.staged);
          skipped.push({ name: f.name, reason: "unreadable" });
        }
        continue;
      }
      try {
        const r = await fetchImpl(fileSrc(f.path, cap));
        if (!r.ok) throw new Error(`pick copy ${r.status}`);
        const blob = await r.blob();
        await attach(new File([blob], f.name, { type: f.type }));
        staged++;
      } catch {
        skipped.push({ name: f.name, reason: "unreadable" });
      }
    }
  } finally {
    if (paths.length) await core.releaseShared?.({ paths })?.catch?.(() => {});
  }
  return { picked: share.files.length, staged, note: skippedNote(skipped) };
}

async function discardQuietly(discard, id) {
  try {
    await discard?.(id);
  } catch {
    /* the core forgets staged files at its next start anyway */
  }
}
