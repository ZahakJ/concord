// A peer that never offers and only ever answers (Pocket now does this) must
// still get a call from us, whichever role we hold toward it and whoever joins
// first: impolite, we offer at once; polite, we hold our first offer for
// INITIAL_HOLD_MS (0.95 s) and then offer, since no offer is coming. Audio both
// ways within 5 s of the second join, with no deadlock.
import { test } from "../harness.mjs";

const bar = (app) => app.page.locator(".voice-bar, .voice-line");
const room = (app, name) => app.page.locator(".channel", { hasText: name }).first();

function answersOnly() {
  RTCPeerConnection.prototype.createOffer = function () {
    return Promise.reject(new DOMException("this side only answers", "InvalidStateError"));
  };
}

for (const ourRole of ["polite", "impolite"]) {
  for (const first of ["us", "them"]) {
    test(`an answer-only peer: we are ${ourRole}, ${first === "us" ? "we join" : "they join"} first`, async ({
      world,
      assert,
      step,
    }) => {
      const [alice, bashir] = await world.peers(2);
      await world.guild({ name: "Answers", members: [alice, bashir], channels: [{ name: "Lounge", type: "voice" }] });
      // Polite means the higher peer id.
      const hi = alice.peerId > bashir.peerId ? alice : bashir;
      const lo = hi === alice ? bashir : alice;
      const usP = ourRole === "polite" ? hi : lo;
      const themP = usP === hi ? lo : hi;
      step(`${usP.name} is us (${ourRole}); ${themP.name} only answers`);
      const us = await usP.open({ viewport: "laptop", watchMedia: true });
      const them = await themP.open({ viewport: "laptop", watchMedia: true, init: answersOnly });
      for (const app of [us, them]) await app.openGuild("Answers");

      const [a, b] = first === "us" ? [us, them] : [them, us];
      await room(a, "Lounge").click();
      await bar(a).waitFor({ timeout: 45000 });
      await room(b, "Lounge").click();
      await bar(b).waitFor({ timeout: 45000 });
      const joined = Date.now();

      step("audio both ways within 5 s of the second join");
      await Promise.all([them.waitForMedia("audio", { timeout: 5000 }), us.waitForMedia("audio", { timeout: 5000 })]);
      const took = Date.now() - joined;
      // waitForMedia samples packets over a 1 s window, so allow for it.
      assert.ok(took < 6500, `audio both ways ${took} ms after the second join`);
    });
  }
}
