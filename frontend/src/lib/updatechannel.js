// What the About & updates card offers a dev build for leaving Dev
// (review 29, U3). Android installs an APK only over a lower or equal
// versionCode, and a dev build's code is above every earlier release's, so
// until the next release exists there is nothing Back to stable could install
// there: the card says the device returns to Stable with that release instead
// (picking Stable already does that). Elsewhere the button installs the newest
// release in place.
//
//   "button" | "note" | "none"
export function backToStableOffer({ devBuild, platform }) {
  if (!devBuild) return "none";
  return platform === "android" ? "note" : "button";
}

export const RETURNS_NOTE = "Returns to Stable with the next release";
