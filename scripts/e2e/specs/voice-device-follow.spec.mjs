// A headset plugged in mid-call takes the call over, the way it does in any
// calling app: the microphone moves to it by replaceTrack (no renegotiation,
// the other side keeps hearing a voice throughout), a toast says so with an
// Undo, and Undo puts it back. Then the Voice & video panel lists the devices
// by name with no "Show device names" button, because the microphone has
// been allowed. The owner plugged a headset into a call and Concord stayed on
// the laptop mic; the panel then needed several clicks to show any names.
//
// Plugging in is simulated: the init script adds a "Jabra Evolve2 65" to
// enumerateDevices and fires devicechange. Each microphone is a tone (see
// callkit.mjs), so "which mic is Alice sending" is the frequency Bashir hears.
import { test, sleep, waitFor } from "../harness.mjs";
import { answer, expectBar, expectHeard, open, startDMCall, teardown, TONES } from "../callkit.mjs";

const HEADSET = { id: "e2e-jabra", label: "Jabra Evolve2 65", groupId: "e2e-jabra-group" };

// Alice's page: the laptop mic is her tone, the headset's mic is Chen's.
function aliceScript(laptopHz, headsetHz, hs) {
  return `(${function (laptopHz, headsetHz, hs) {
    const md = navigator.mediaDevices;
    if (!md?.getUserMedia) return;
    window.__plugged = false;
    window.__gum = [];
    const enumerate = md.enumerateDevices.bind(md);
    md.enumerateDevices = async () => {
      const list = await enumerate();
      if (!window.__plugged) return list;
      const fake = (kind, deviceId) => ({
        kind,
        deviceId,
        label: hs.label,
        groupId: hs.groupId,
        toJSON() {
          return this;
        },
      });
      return [...list, fake("audioinput", hs.id), fake("audiooutput", `${hs.id}-out`)];
    };
    window.__plug = (on) => {
      window.__plugged = on;
      md.dispatchEvent(new Event("devicechange"));
    };
    const orig = md.getUserMedia.bind(md);
    md.getUserMedia = async (c) => {
      let hz = laptopHz;
      if (c?.audio && typeof c.audio === "object" && c.audio.deviceId) {
        const want = c.audio.deviceId.exact || c.audio.deviceId;
        window.__gum.push(want);
        if (want === hs.id) {
          hz = headsetHz;
          const { deviceId: _drop, ...rest } = c.audio;
          c = { ...c, audio: Object.keys(rest).length ? rest : true };
        }
      } else if (c?.audio) window.__gum.push("");
      const s = await orig(c);
      if (c && c.audio) {
        const ac = new AudioContext();
        const o = ac.createOscillator();
        const g = ac.createGain();
        o.frequency.value = hz;
        g.gain.value = 0.5;
        const d = ac.createMediaStreamDestination();
        o.connect(g).connect(d);
        o.start();
        for (const t of s.getAudioTracks()) {
          s.removeTrack(t);
          t.stop();
        }
        s.addTrack(d.stream.getAudioTracks()[0]);
      }
      return s;
    };
    // Every offer or answer this page applies: a mic swap must add none.
    window.__sld = 0;
    const sld = RTCPeerConnection.prototype.setLocalDescription;
    RTCPeerConnection.prototype.setLocalDescription = function (...a) {
      window.__sld++;
      return sld.apply(this, a);
    };
  }})(${laptopHz}, ${headsetHz}, ${JSON.stringify(hs)});`;
}

// Alice's outgoing audio track ids, one per live connection.
const sending = (app) =>
  app.page.evaluate(() =>
    (window.__pcs || [])
      .filter((pc) => pc.connectionState !== "closed")
      .map((pc) => pc.getSenders().find((s) => s.track?.kind === "audio")?.track?.id || ""),
  );

test("a headset plugged in mid-call takes the mic by replaceTrack, with Undo", async ({ world, assert, step, shot }) => {
  const peers = await world.peers(2);
  const [alice] = peers;
  await world.guild({ name: "Calls", members: peers });
  await world.dm(peers[0], peers[1]);
  const a = await alice.open({ viewport: "laptop", watchMedia: true, init: aliceScript(TONES.Alice, TONES.Chen, HEADSET) });
  const b = await open(peers[1]);

  step("Alice calls Bashir; he hears her laptop mic");
  await startDMCall(a, "Bashir");
  await answer(b);
  await expectBar(a, /Voice connected/);
  await expectHeard(b, ["Alice"]);
  const before = await sending(a);
  const sld = await a.page.evaluate(() => window.__sld);
  const pcs = await a.page.evaluate(() => window.__pcs.length);

  step("A headset is plugged in: the call moves to it and says so");
  await a.page.evaluate(() => window.__plug(true));
  const toast = a.page.locator(".toast", { hasText: `Switched to ${HEADSET.label}` });
  await toast.waitFor({ timeout: 15000 });
  assert.ok(await toast.getByRole("button", { name: "Undo" }).isVisible(), "the toast offers Undo");
  await expectHeard(b, ["Chen"]); // Chen's tone is the headset's mic
  const gum = await a.page.evaluate(() => window.__gum);
  assert.ok(gum.includes(HEADSET.id), `the headset was opened by id (${JSON.stringify(gum)})`);
  const after = await sending(a);
  assert.notDeepEqual(after, before, "the outgoing track was replaced");
  assert.equal(await a.page.evaluate(() => window.__sld), sld, "no offer or answer: replaceTrack, not renegotiation");
  assert.equal(await a.page.evaluate(() => window.__pcs.length), pcs, "no new peer connection");
  await shot(a, "switched");

  step("Undo puts the laptop mic back, still without renegotiating");
  await toast.getByRole("button", { name: "Undo" }).click();
  await expectHeard(b, ["Alice"]);
  assert.equal(await a.page.evaluate(() => window.__sld), sld, "Undo did not renegotiate either");

  step("Voice & video lists devices by name, with no names button");
  const dlg = await a.openSettings("Voice & video");
  await sleep(500);
  const text = await dlg.innerText();
  assert.doesNotMatch(text, /Show device names|Allow microphone to choose devices/, "no names button after a grant");
  assert.doesNotMatch(text, /browser/i, "the panel never says browser");
  await dlg.getByRole("button", { name: /Microphone/ }).first().click();
  await waitFor(async () => (await a.page.getByRole("menuitem", { name: HEADSET.label }).count()) > 0, {
    timeout: 10000,
    message: "the headset to be listed by name",
  });
  await a.page.keyboard.press("Escape");

  step("Unplugging it while the panel is open updates the list live");
  await a.page.evaluate(() => window.__plug(false));
  await dlg.getByRole("button", { name: /Microphone/ }).first().click();
  await waitFor(async () => (await a.page.getByRole("menuitem", { name: HEADSET.label }).count()) === 0, {
    timeout: 10000,
    message: "the headset to leave the list",
  });
  await a.closeModals();

  await teardown([a, b], peers);
});
