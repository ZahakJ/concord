import { keepsCallsInBackground, dmCallButton, backAtRoot, LEFT_CALL_NOTE } from "./callbg.js";

let failures = 0;
const check = (name, ok) => {
  if (!ok) {
    failures++;
    console.log("  FAIL", name);
  }
};

// "Keep calls going in the background": on unless turned off.
check("default on", keepsCallsInBackground({}) === true);
check("missing prefs on", keepsCallsInBackground(undefined) === true);
check("explicit on", keepsCallsInBackground({ callsInBackground: true }) === true);
check("off", keepsCallsInBackground({ callsInBackground: false }) === false);

// The DM header's call button.
const dm = { kind: "dm", hasChannel: true, activeChannelId: "c1" };
check("a DM gets one-tap call", dmCallButton(dm) === "start");
check("a meeting too", dmCallButton({ ...dm, kind: "meeting" }) === "start");
check("a guild channel does not", dmCallButton({ ...dm, kind: "guild" }) === null);
check("Notes does not", dmCallButton({ ...dm, notes: true }) === null);
check("an evicted DM does not", dmCallButton({ ...dm, evicted: true }) === null);
check("no channel, no button", dmCallButton({ ...dm, hasChannel: false }) === null);
check("the other side is live: join", dmCallButton({ ...dm, peerLive: true }) === "join");
check("in this call: the call bar has it", dmCallButton({ ...dm, voiceChannelId: "c1" }) === null);
check("ringing this one: the bar has it", dmCallButton({ ...dm, joiningVoice: "c1" }) === null);
check("in a call elsewhere: no second call", dmCallButton({ ...dm, voiceChannelId: "c9" }) === null);
check("in a call elsewhere, peer live: still none", dmCallButton({ ...dm, voiceChannelId: "c9", peerLive: true }) === null);

// Back at the root of the app.
check("no call: leave", backAtRoot({ inCall: false, background: true }) === "exit");
check("a call kept in the background: step aside", backAtRoot({ inCall: true, background: true }) === "minimize");
check("a call with background calls off: leave (and the call ends)", backAtRoot({ inCall: true, background: false }) === "exit");

check("the note names the setting", /Keep calls going in the background/.test(LEFT_CALL_NOTE));

if (failures) {
  console.log(`callbg: ${failures} failing`);
  process.exit(1);
}
console.log("callbg: ok");
