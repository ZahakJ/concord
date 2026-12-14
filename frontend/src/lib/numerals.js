// numerals.js — Eastern Arabic digits (٠١٢٣٤٥٦٧٨٩) for the numbers the app
// itself prints: times, dates, counts. Appearance › Digits, off by default.
//
// Only what the app formats through Intl changes. A digit somebody typed into
// a message is theirs and stays as written; so is a code, a key fingerprint or
// a version string, which are identifiers rather than quantities.
//
// The switch is a Unicode locale extension, -u-nu-arab, on the reader's own
// language: the words stay in that language ("December", "Today") and only
// the digits change. Off, the locales argument is undefined, which is exactly
// what every call site passed before this existed.

let eastern = false;
const tags = new Map();

// setEasternDigits is called by state.svelte.js whenever the prefs are applied.
export function setEasternDigits(on) {
  eastern = on === true;
}

export function easternDigits() {
  return eastern;
}

// localeFor: the locales argument for an Intl call. `base` is injectable for
// tests; it defaults to the reader's language.
export function localeFor(on, base) {
  if (!on) return undefined;
  const lang = base || (typeof navigator !== "undefined" && navigator.language) || "en";
  let tag = tags.get(lang);
  if (!tag) {
    // Intl.Locale, not string concatenation: a language tag that already
    // carries a -u- extension ("en-US-u-ca-gregory") would be malformed with a
    // second one appended, and Intl throws on it.
    try {
      tag = new Intl.Locale(lang, { numberingSystem: "arab" }).toString();
    } catch {
      tag = "en-u-nu-arab";
    }
    tags.set(lang, tag);
  }
  return [tag];
}

// numLocale: the locales argument under the current setting.
export function numLocale() {
  return localeFor(eastern);
}
