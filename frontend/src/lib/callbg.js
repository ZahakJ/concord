// callbg.js: the phone's call decisions that are not drawing (0.69).
//
// Pure, so they are tested (callbg.test.mjs): the setting that keeps a call
// going with Concord in the background, the one-tap call button in a DM's top
// bar, and what Back does at the root of the app while a call runs.

// "Keep calls going in the background" (Voice & video, phone only). On unless
// turned off: the owner asked for calls that carry on while he uses the phone
// or turns the screen off, and the ongoing-call notification (with Mute and
// Hang up) says plainly that one is running.
export function keepsCallsInBackground(prefs) {
  return prefs?.callsInBackground !== false;
}

// The top bar's call button in a conversation on a phone: "start" (ring them),
// "join" (they are already on), or null (no button). One button, one tap: the
// call used to be two taps deep, in the ⋯ sheet.
//
// No button while you are in this conversation's call (or ringing it): the call
// bar under the top bar has mute and hang-up already, and a second way to hang
// up is a second thing to hit by mistake. None while you are in a call
// elsewhere either: starting this one would leave that one.
export function dmCallButton({
  kind,
  notes = false,
  evicted = false,
  hasChannel = false,
  activeChannelId = "",
  voiceChannelId = "",
  joiningVoice = "",
  peerLive = false,
} = {}) {
  if (!hasChannel || notes || evicted) return null;
  if (kind !== "dm" && kind !== "meeting") return null;
  if (voiceChannelId || (joiningVoice && joiningVoice === activeChannelId)) return null;
  return peerLive ? "join" : "start";
}

// Back with nowhere left to go. Leaving the app finishes its activity, and the
// WebView holding the call goes with it, so with a call kept in the background
// Back steps aside to the home screen instead, as a phone call does.
export function backAtRoot({ inCall = false, background = true } = {}) {
  return inCall && background ? "minimize" : "exit";
}

// Shown on coming back after a call ended because Concord left the screen.
export const LEFT_CALL_NOTE =
  "Your call ended when you left Concord. Turn on Keep calls going in the background in Voice & video to stay on.";
