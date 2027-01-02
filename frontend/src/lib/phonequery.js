// The one question "is this a phone?", for scripts and stylesheets alike.
//
// A narrow window is a phone. So is a phone turned on its side: wider than
// 768px, but still a phone. Turning it must not change the layout: the phone
// shell and the desktop shell are two component trees, and swapping them
// throws away whatever was going on in the first, a playing video included.
//
// What tells a phone on its side is the size of the SCREEN, whose short side
// is under 600px (Android's own line between phones and tablets), worked with
// a finger. Not the height of the window: a keyboard or a split screen takes
// that away from a tablet too, and its layout would change while typing. The
// screen's short side is asked for both ways round, because an iPhone goes on
// giving its upright width when it is turned. The device- queries are old and
// marked deprecated, and every engine keeps them; nothing else in CSS says how
// big the screen is.
//
// Every phone rule in the stylesheets is written as exactly this query
// (tokens.test.mjs, rule 5), so the script and the CSS cannot disagree.
export const PHONE_SIDEWAYS =
  "(max-device-width: 599px) and (pointer: coarse), (max-device-height: 599px) and (pointer: coarse)";
export const PHONE_QUERY = `(max-width: 768px), ${PHONE_SIDEWAYS}`;
// Its complement, for a rule that must hold only where the phone rules do not.
export const NOT_PHONE_QUERY =
  "(min-width: 769px) and (min-device-width: 600px) and (min-device-height: 600px), (min-width: 769px) and (pointer: fine), (min-width: 769px) and (pointer: none)";
