<script>
  // Pick the microphone, speaker and camera calls use — and hear/see the
  import Segmented from "../Segmented.svelte";
  // choice before trusting it to a real call. Device-local, like the theme.
  //
  // Layering: the three pickers and the call volume are what anyone might touch,
  // so they're what you see. Boost, the noise gate, the capture filters and the
  // bitrate are for when something's actually wrong — they live behind
  // "Advanced", one click away, not stacked in front of everyone.
  //
  // The same rule applies to the words. Why a knob exists and when to reach for
  // it goes behind the ⓘ on its label; what stays printed is the one line you
  // need to use it, plus anything you'd regret not having read (a key that also
  // types, a share that will arrive silent). A column of paragraphs under every
  // slider is how this panel became the thing people scroll past.
  //
  // A change applies to the call in progress (the mesh swaps tracks live), and
  // is remembered for the next one.
  import { slide } from "svelte/transition";
  import RailShell from "./RailShell.svelte";
  import SpeakRingSetting from "./SpeakRingSetting.svelte";
  import Icon from "../Icon.svelte";
  import InfoDot from "./InfoDot.svelte";
  import Menu from "../Menu.svelte";
  import { onMount, onDestroy } from "svelte";
  import { S, setPref, setVideoStream, flash } from "../lib/state.svelte.js";
  import {
    PREF,
    PROCESSING,
    canPickOutput,
    canRouteAudio,
    unlockLabels,
    micStream,
    cameraStream,
    testTone,
    recordSelfTest,
  } from "../lib/devices.js";
  import {
    subscribeDevices,
    micPermission,
    namesState,
    NAMES_COPY,
    isVirtual,
    defaultOf,
  } from "../lib/audiodevices.js";
  import { media, mediaReady, MEDIA_OUTSIDE_NOTE, MEDIA_CAMERA_NOTE } from "../lib/mediasupport.svelte.js";
  import { NR_LEVELS, canDenoise } from "../lib/denoise.js";
  import { rangefill } from "../lib/rangefill.js";
  import Switch from "../Switch.svelte";
  import { bindLabel, makeRecorder, typesCharacter } from "../lib/keybind.js";
  import { keepsCallsInBackground } from "../lib/callbg.js";

  let { onClose } = $props();

  let devices = $state({ mic: [], speaker: [], camera: [], audioNamed: true, cameraNamed: true });
  let loading = $state(true);
  let advanced = $state(false);
  // "Keep calls going in the background" (lib/callbg.js). The shell reads it
  // at the start of each call, and App.svelte pushes a change to a live one.
  const nativeCalls = !!window.Capacitor?.Plugins?.ConcordCore?.startCallService;
  const callsBg = $derived(keepsCallsInBackground(S.prefs));
  function toggleCallsBg() {
    setPref("callsInBackground", !callsBg);
  }

  const chosen = (which) => S.prefs[PREF[which]] || "";
  const pct = (v) => `${Math.round(v * 100)}%`;

  // Each capture filter's description is two sentences: what it does, then when
  // you'd want it off. Print the first and keep the whole thing behind the dot —
  // three switches each trailing a paragraph of advice is the wall. Split here
  // rather than in devices.js so the copy stays one readable sentence pair for
  // anyone editing it.
  function lead(sub) {
    const i = sub.indexOf(". ");
    return i < 0 ? { line: sub, info: "" } : { line: sub.slice(0, i + 1), info: sub };
  }

  // The mic knobs the test meter has to honor, so what you see while dragging
  // is what the call is doing.
  const processing = () => ({
    echoCancel: S.prefs.echoCancel !== false,
    noiseSuppress: S.prefs.noiseSuppress !== false,
    autoGain: S.prefs.autoGain !== false,
  });

  // Opus targets. 32k is roughly what a browser negotiates on its own; the
  // ceiling is where extra bits stop being audible on a voice.
  const BITRATES = [
    { bps: 24000, label: "Low — 24 kbit/s" },
    { bps: 32000, label: "Standard — 32 kbit/s" },
    { bps: 64000, label: "High — 64 kbit/s" },
    { bps: 96000, label: "Very high — 96 kbit/s" },
    { bps: 128000, label: "Studio — 128 kbit/s" },
  ];

  // The gate's threshold, as a share of the meter's full width. Kept out of the
  // raw 0–0.25 RMS units the mesh wants, which mean nothing to anyone.
  const GATE_DEFAULT = 0.04;

  // The lists come from lib/audiodevices.js's one store, which re-reads the
  // hardware on every plug and unplug and whenever a microphone opens anywhere
  // in the app (this panel's own meter included) — so names appear the moment
  // the microphone is allowed, with nothing to press.
  //
  // This used to need several clicks of "Show device names". Three things
  // stacked: the panel listed devices at the same instant its meter asked for
  // the microphone, so the list was read nameless and never read again after
  // the grant; "named" was one flag over microphones, speakers AND cameras, so
  // a camera never allowed kept the button up after the microphone was; and
  // the button asked for the camera too, in one request that failed whole when
  // the camera was refused or busy. Each click could also lose a race between
  // two unordered enumerations. See audiodevices.test.mjs.
  let names = $state("ok"); // namesState(): "ok" | "quiet" | "ask"
  let quietTried = false;
  let lastMicIds = "";
  async function onDevices(snap) {
    devices = snap;
    loading = false;
    const st = namesState({ audioNamed: snap.audioNamed, permission: await micPermission() });
    if (destroyed) return;
    names = st;
    // Allowed already, names still hidden (an engine that shows them only
    // while a stream is open): open the mic once, silently, and they appear.
    if (st === "quiet" && !quietTried) {
      quietTried = true;
      unlockLabels();
    }
    // The meter follows the hardware too: a new default, or the chosen mic
    // pulled out, reopens it on whatever the call would use now.
    // Names appearing after a grant is not a change of hardware.
    const ids = snap.audioNamed ? snap.mic.map((d) => `${d.id}:${d.groupId}:${d.label}`).join("|") : "";
    const changed = !!lastMicIds && !!ids && ids !== lastMicIds;
    if (ids) lastMicIds = ids;
    if (changed && micTesting && !selfTest && (!chosen("mic") || !snap.mic.some((d) => d.id === chosen("mic")))) {
      startMicTest(autoTest);
    }
  }

  // Before the first grant: one button, which asks for the microphone once.
  let asking = $state(false);
  async function reveal() {
    asking = true;
    const ok = await unlockLabels();
    asking = false;
    if (!ok) flash(NAMES_COPY.denied, "error");
    else startMicTest(); // the meter could not open either until now
  }

  let stopWatching = () => {};
  // Every opener of a microphone or camera below awaits a permission prompt or
  // a device open, and the dialog can close during that wait. Each await is
  // followed by a look at this flag (and a generation number, for a newer
  // open that superseded it) so a stream that arrives late is stopped instead
  // of left running behind a dialog nobody can see.
  let destroyed = false;
  onMount(() => {
    // Plugging in a headset mid-dialog shows it without a reopen.
    stopWatching = subscribeDevices(onDevices);
    // "Is my microphone working" is the question that brings people to this
    // dialog, and the meter that answers it used to be hidden behind a Test
    // button you had to know to press — so the panel opened as a dropdown and
    // two buttons, and said nothing at all until you guessed. The meter runs
    // for as long as the dialog is open now, and the button is gone.
    startMicTest();
  });
  onDestroy(() => {
    destroyed = true;
    stopWatching();
    stopMicTest();
    stopCamTest();
    selfCtl?.cancel();
  });

  // ---- applying a choice ----

  async function pick(which, id) {
    setPref(PREF[which], id);
    const mesh = S.voice?.mesh;
    try {
      if (which === "mic") {
        if (micTesting) await startMicTest(); // re-open the meter on the new mic
        await mesh?.setInputDevice(id);
      } else if (which === "speaker") {
        await mesh?.setOutputDevice(id);
        testTone(id); // confirm it out loud, like auditioning a ringtone
      } else {
        if (camTesting) await startCamTest();
        const stream = await mesh?.setCameraDevice(id);
        // The camera restarts on a switch, so the self-preview tile needs the
        // new stream (null when the camera is off — nothing to preview).
        if (mesh) setVideoStream("self:camera", stream || null, { self: true, kind: "camera" });
      }
    } catch (err) {
      flash(err?.name === "NotAllowedError" ? "Permission denied" : err);
    }
  }

  // Sliders write through on every input event — you're listening while you drag.
  function knob(pref, v, apply) {
    setPref(pref, v);
    Promise.resolve(apply?.(v)).catch((err) => flash(err));
  }

  async function toggleProcessing(name) {
    const on = S.prefs[name] === false; // flipping a tri-state default of "on"
    setPref(name, on);
    try {
      await S.voice?.mesh.setProcessing(name, on);
    } catch (err) {
      flash(err);
    }
    if (micTesting) startMicTest(); // the test mic reopens with the new filter
  }

  // ---- noise gate ----
  //
  // On/off is a switch and the threshold is a slider, because they're two
  // different questions. (They used to be one slider where zero meant "off",
  // which reads as a bar that's somehow also a checkbox.) Turning it on starts
  // the meter, since a threshold you can't see against your own room noise is
  // a number you can only guess at.

  const gateOn = $derived((S.prefs.micGate ?? 0) > 0);
  async function toggleGate() {
    const next = gateOn ? 0 : GATE_DEFAULT;
    setPref("micGate", next);
    try {
      await S.voice?.mesh.setGate(next);
    } catch (err) {
      flash(err);
    }
    if (next && !micTesting) startMicTest(true);
    else if (!next && autoTest) stopMicTest();
  }

  // ---- push-to-talk ----
  //
  // The other answer to "when is my mic open". Picking it retires the noise
  // gate rather than stacking with it (the mesh parks the gate open), so the
  // gate block below hides itself here instead of offering a knob that does
  // nothing.

  const ptt = $derived(!!S.prefs.pushToTalk);
  const pttLabel = $derived(bindLabel(S.prefs.pttBind));

  function setActivation(on) {
    setPref("pushToTalk", on);
    S.voice?.mesh.setPushToTalk(on);
    S.talking = false; // the mesh just dropped the hold; keep the button honest
    if (on && !S.prefs.pttBind) recording = true; // no key yet: ask straight away
    else recording = false;
  }

  // Push-to-talk needs a physical key, so on a phone the pref is unsatisfiable:
  // the mic stays shut for the whole call and VoicePanel relabels its mic
  // button "Hold <key> to talk" over a key that does not exist. If the pref
  // arrives here anyway (set on a desktop, or carried in), turn it off — the
  // segmented control that would let you fix it is hidden below.
  $effect(() => {
    if (S.isMobile && S.prefs.pushToTalk) setActivation(false);
  });

  // Recording listens in the CAPTURE phase and stops the event dead, so the
  // key being bound doesn't also fire the global keymap on its way past (or,
  // worse, trigger push-to-talk itself). Escape cancels — the one key that
  // stays yours, which is also why keybind.js refuses to bind it.
  //
  // The decision of what a keypress means lives in keybind.js (makeRecorder) —
  // a modifier arms, a real key or a release settles it — so that logic is unit
  // tested rather than trapped in a component. Here we only route events to it.
  let recording = $state(false);
  let held = $state(null); // mirrors recorder.armed(), for the live preview
  let recorder = null;
  $effect(() => {
    if (!recording) {
      held = null;
      recorder = null;
      return;
    }
    recorder = makeRecorder();
    window.addEventListener("keydown", recordKey, true);
    window.addEventListener("keyup", recordRelease, true);
    // Losing focus mid-record (alt-tab is itself a modifier hold) would
    // otherwise leave the recorder armed against a key that's no longer down.
    window.addEventListener("blur", cancelRecording);
    return () => {
      window.removeEventListener("keydown", recordKey, true);
      window.removeEventListener("keyup", recordRelease, true);
      window.removeEventListener("blur", cancelRecording);
    };
  });

  const cancelRecording = () => (recording = false);

  function commit(bind) {
    setPref("pttBind", bind);
    recording = false;
  }

  function recordKey(e) {
    e.preventDefault();
    e.stopImmediatePropagation();
    if (e.code === "Escape") {
      recording = false;
      return;
    }
    const bind = recorder?.down(e);
    held = recorder?.armed() ?? null;
    if (bind) commit(bind);
  }

  function recordRelease(e) {
    if (!recorder?.armed()) return;
    const bind = recorder.up(e);
    if (!bind) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    held = null;
    commit(bind); // let go with nothing else pressed: bind the modifier itself
  }

  // What the button says while armed: the modifiers currently down, with a
  // trailing "…" standing in for the key that would complete them.
  const recLabel = $derived.by(() => {
    if (!held) return "Press any key…";
    const mods = [
      held.ctrl && "Ctrl",
      held.shift && "Shift",
      held.alt && "Alt",
      held.meta && "Meta",
    ].filter(Boolean);
    return `${mods.join(" + ")} + …`;
  });

  // ---- mic test: a live level meter off the selected input ----

  let micTesting = $state(false);
  let autoTest = false; // started by the gate rather than by the Test button
  let level = $state(0); // 0..1 RMS, smoothed
  let testStream = null;
  let testCtx = null;
  let testTimer = null;
  let micGen = 0; // bumped by every stop, so an open still in flight knows it lost

  async function startMicTest(auto = false) {
    stopMicTest();
    const gen = micGen;
    let stream;
    try {
      stream = await micStream(chosen("mic"), processing());
    } catch {
      if (gen === micGen && !destroyed) flash("Couldn't open that microphone", "error");
      return;
    }
    if (gen !== micGen || destroyed) {
      stream.getTracks().forEach((t) => t.stop());
      return;
    }
    testStream = stream;
    micTesting = true;
    autoTest = auto;
    try {
      testCtx = new (window.AudioContext || window.webkitAudioContext)();
      const analyser = testCtx.createAnalyser();
      analyser.fftSize = 512;
      testCtx.createMediaStreamSource(testStream).connect(analyser);
      const data = new Uint8Array(analyser.frequencyBinCount);
      testTimer = setInterval(() => {
        analyser.getByteTimeDomainData(data);
        let sum = 0;
        for (let i = 0; i < data.length; i++) {
          const v = (data[i] - 128) / 128;
          sum += v * v;
        }
        const rms = Math.sqrt(sum / data.length);
        // Scaled by the boost, so the bar shows what peers would hear and the
        // gate marker sits at a level that means something.
        // Fast attack, slow release — reads like a real meter instead of strobing.
        const next = Math.min(1, rms * (S.prefs.micGain ?? 1) * 4);
        level = next > level ? next : level * 0.8 + next * 0.2;
      }, 60);
    } catch {
      /* metering is best-effort; the mic still opened */
    }
  }

  function stopMicTest() {
    micGen++;
    micTesting = false;
    autoTest = false;
    level = 0;
    if (testTimer) clearInterval(testTimer);
    testTimer = null;
    testCtx?.close().catch(() => {});
    testCtx = null;
    testStream?.getTracks().forEach((t) => t.stop());
    testStream = null;
  }

  // ---- hear yourself ----
  //
  // The question every one of these knobs is really answering. Records a few
  // seconds through the same boost/gate a call would apply, then plays it back
  // out of the chosen speaker.
  let selfTest = $state(""); // "" | "recording" | "playing"
  let selfCtl = null;

  async function hearMyself() {
    if (selfTest) {
      // Mid-record: stop early and go straight to playback. Mid-playback: quit.
      if (selfTest === "recording") selfCtl?.stop();
      else selfCtl?.cancel();
      return;
    }
    stopMicTest(); // one mic at a time
    selfTest = "recording";
    try {
      selfCtl = recordSelfTest({
        deviceId: chosen("mic"),
        processing: processing(),
        gain: S.prefs.micGain ?? 1,
        gate: S.prefs.micGate ?? 0,
        nr: S.prefs.micNr || "",
        sinkId: chosen("speaker"),
      });
      selfCtl.onLevel((v) => (level = v));
      const playing = selfCtl.done;
      // Flip the label the moment recording ends; `done` covers both phases.
      setTimeout(() => selfTest === "recording" && (selfTest = "playing"), 5000);
      await playing;
    } catch {
      flash("Couldn't record from that microphone", "error");
    }
    selfTest = "";
    selfCtl = null;
    level = 0;
    // The dialog closed during the recording or the playback: there is no
    // meter left to hand the microphone back to, and reopening it here would
    // leave the mic live (and the browser's recording dot lit) with no UI.
    if (destroyed) return;
    // Hand the microphone back to the always-on meter. One mic at a time, so
    // "Hear myself" borrowed it; without this the bar stayed dead afterwards.
    startMicTest();
  }

  // ---- camera test: a small local preview ----

  let camTesting = $state(false);
  let camStream = $state(null);
  let camEl = $state(null);

  let camGen = 0;

  // The speaker test says why it is silent where it must not make a sound.
  async function testSpeaker() {
    if (!(await mediaReady()) && media.inline === false) {
      flash(MEDIA_OUTSIDE_NOTE, "error");
      return;
    }
    testTone(chosen("speaker"));
  }

  // Set when the engine must not be handed a <video> (lib/mediasupport.svelte.js):
  // the preview is replaced by the line saying why.
  let camBlocked = $state(false);

  async function startCamTest() {
    stopCamTest();
    const gen = camGen;
    if (!(await mediaReady())) {
      if (gen === camGen && !destroyed) {
        if (media.inline === false) camBlocked = true;
        else flash("Couldn't open that camera", "error");
      }
      return;
    }
    let stream;
    try {
      stream = await cameraStream(chosen("camera"));
    } catch {
      if (gen === camGen && !destroyed) flash("Couldn't open that camera", "error");
      return;
    }
    if (gen !== camGen || destroyed) {
      stream.getTracks().forEach((t) => t.stop());
      return;
    }
    camStream = stream;
    camTesting = true;
  }

  function stopCamTest() {
    camGen++;
    camTesting = false;
    camStream?.getTracks().forEach((t) => t.stop());
    camStream = null;
  }

  // Bind the preview stream once both the element and the stream exist.
  $effect(() => {
    if (camEl && camStream) camEl.srcObject = camStream;
  });

  // A saved device that isn't present right now (headset unplugged, pref from
  // another machine): still show it, marked, so the select doesn't quietly
  // read as some other device that we're not actually using.
  const LABELS = { mic: "Microphone", speaker: "Speaker", camera: "Camera" };
  function options(which) {
    // "Default"/"Communications" aliases are the System default row's job.
    const list = devices[which].filter((d) => !isVirtual(d.id));
    const id = chosen(which);
    const opts = list.map((d, i) => ({ id: d.id, label: d.label || `${LABELS[which]} ${i + 1}` }));
    if (id && !list.some((d) => d.id === id)) {
      opts.push({ id, label: "Saved device (not connected)" });
    }
    return opts;
  }

  // What the trigger says. The bare OS `<select>` this replaces showed the
  // device's name and nothing else — not whether it was the system default,
  // not whether it was the one carrying the call you are in right now.
  function currentLabel(which) {
    const id = chosen(which);
    if (!id) return "System default";
    return options(which).find((o) => o.id === id)?.label || "Saved device (not connected)";
  }
  // "In use" is a claim about right now, so it is only made while there is a
  // call to be carrying — and only about the row that is actually chosen, which
  // is the only device this app can honestly say is carrying anything.
  const inCall = $derived(!!S.voice);

  // The device the OS default points at right now, when the platform says.
  function defaultName(which) {
    if (which === "camera") return "";
    return defaultOf(devices[which])?.label || "";
  }
</script>

<!-- One picker, three times. Native `<select>`s sat in the middle of a
     carefully drawn sheet next to custom segmented controls and sliders,
     dropping OS chrome into it and refusing every per-row extra a device list
     wants: the current label, a "default" hint, a dot on the one in use. -->
{#snippet choose(label, value, opts, onPick)}
  <Menu {label} wide align="left">
    {#snippet trigger()}
      <span class="dev-pick" class:disabled={loading}>
        <span class="dev-pick-txt">
          <span class="dev-pick-name">{opts.find((o) => o.id === value)?.label || label}</span>
        </span>
        <span class="dev-pick-chev"><Icon name="chevron" size={13} /></span>
      </span>
    {/snippet}
    {#each opts as o (o.id)}
      <button class="menu-item" class:active={value === o.id} onclick={() => onPick(o.id)}>
        {o.label}
        {#if value === o.id}<span class="dev-tick" aria-hidden="true"><Icon name="check" size={13} /></span>{/if}
      </button>
    {/each}
  </Menu>
{/snippet}

{#snippet picker(which, label)}
  <Menu {label} wide align="left">
    {#snippet trigger()}
      <span class="dev-pick" class:disabled={loading}>
        <span class="dev-pick-txt">
          <span class="dev-pick-name">{currentLabel(which)}</span>
          {#if !chosen(which) && defaultName(which)}
            <span class="dev-pick-sub">now {defaultName(which)}</span>
          {/if}
        </span>
        <span class="dev-pick-chev"><Icon name="chevron" size={13} /></span>
      </span>
    {/snippet}
    <button class="menu-item" class:active={!chosen(which)} onclick={() => pick(which, "")}>
      {#if inCall && !chosen(which)}<span class="dev-live" title="Carrying the call you're in"></span>{/if}
      System default
      {#if !chosen(which)}<span class="dev-tick" aria-hidden="true"><Icon name="check" size={13} /></span>{/if}
    </button>
    {#each options(which) as o (o.id)}
      <button class="menu-item" class:active={chosen(which) === o.id} onclick={() => pick(which, o.id)}>
        {#if inCall && chosen(which) === o.id}
          <span class="dev-live" title="Carrying the call you're in"></span>
        {/if}
        {o.label}
        {#if chosen(which) === o.id}<span class="dev-tick" aria-hidden="true"><Icon name="check" size={13} /></span>{/if}
      </button>
    {/each}
  </Menu>
{/snippet}

<RailShell title="Voice &amp; video" here="devices" {onClose}>
  {#if !loading && names === "ask"}
    <button class="reveal" onclick={reveal} disabled={asking}>
      <Icon name="lock" size={15} />
      {asking ? "Waiting for permission…" : NAMES_COPY.button}
      <span class="reveal-sub">{NAMES_COPY.sub}</span>
    </button>
  {/if}

  <!-- MICROPHONE -->
  <section class="dev">
    <div class="dev-head">
      <span class="chip"><Icon name="mic" size={16} /></span>
      <span class="dev-title">Microphone</span>
      <button
        class="test"
        class:on={!!selfTest}
        onclick={hearMyself}
        title="Record a few seconds and play it straight back"
      >
        {selfTest === "recording" ? "Recording…" : selfTest === "playing" ? "Playing…" : "Hear myself"}
      </button>
    </div>
    {@render picker("mic", "Microphone")}
    <div>
      <div class="meter" role="presentation">
        <div class="fill" style="width:{Math.round(level * 100)}%"></div>
        {#if gateOn && !ptt}
          <div class="gate-mark" style="left:{Math.min(100, S.prefs.micGate * 400)}%"></div>
        {/if}
      </div>
      <!-- The meter moving is the hint; words only for the self-test and
           for a microphone that would not open. -->
      {#if selfTest || !micTesting}
        <span class="hint">
          {#if selfTest === "recording"}
            Say something — you'll hear it back in a moment, exactly as the call
            would send it. Click again to play it now.
          {:else if selfTest === "playing"}
            That's how you sound to everyone else.
          {:else}
            Couldn't open that microphone to listen to it.
          {/if}
        </span>
      {/if}
    </div>

    <!-- Touch only: the alternative is a keyboard chord, so offering the choice
         on a phone is offering a "Set a key" recorder that can never complete. -->
    {#if !S.isMobile}
    <div class="act">
      <span class="gate-title">Mic activation</span>
      <Segmented
        label="Mic activation"
        value={ptt ? "ptt" : "vad"}
        onChange={(v) => setActivation(v === "ptt")}
        options={[
          { value: "vad", label: "Voice activity" },
          { value: "ptt", label: "Push to talk" },
        ]}
      />
      {#if ptt}
        <div class="ptt" transition:slide={{ duration: 180 }}>
          <div class="knob">
            <span class="knob-label">
              Hold
              <InfoDot
                text="Concord doesn't reach outside its own process, so it can't claim a key from the whole desktop. Alt-tab away and the key goes back to whatever you switched to."
                label="Why? Push-to-talk key"
              />
            </span>
            <button class="rec" class:rec-on={recording} onclick={() => (recording = !recording)}>
              {recording ? recLabel : pttLabel || "Set a key"}
            </button>
          </div>
          <span class="hint">
            Your mic stays shut until you hold this, while Concord's window has focus.
          </span>
          {#if S.prefs.pttBind && typesCharacter(S.prefs.pttBind)}
            <span class="hint warn">
              {pttLabel} also types. It won't open your mic while you're writing
              a message — hold it with Ctrl or Alt, or pick a function key, to
              have it work everywhere.
            </span>
          {/if}
        </div>
      {/if}
    </div>
    {/if}
  </section>

  <!-- SPEAKER -->
  <section class="dev">
    <div class="dev-head">
      <span class="chip"><Icon name="speaker" size={16} /></span>
      <span class="dev-title">Speaker</span>
      <button class="test" onclick={testSpeaker} title="Play a short sound through this speaker">Test</button>
    </div>
    {#if canPickOutput}
      {@render picker("speaker", "Speaker")}
    {:else}
      <!-- Two different reasons the picker is absent, and only one of them is
           about a "window". On a phone setSinkId doesn't exist either, but
           telling someone holding a handset that their window can't route audio
           is nonsense — the phone routes calls itself, and the earpiece/speaker
           choice belongs to the OS until the native route plugin lands. -->
      <span class="hint">
        {#if S.isMobile && canRouteAudio()}
          A headset takes over as soon as you connect it. In a call, the
          audio button switches between phone, speaker, headset and Bluetooth.
        {:else if S.isMobile}
          Your phone decides where call audio goes — use its own speaker or
          Bluetooth control while you're in a call.
        {:else}
          This app's window can't route audio itself, so calls play through
          whatever your system has set as the output.
        {/if}
      </span>
    {/if}
    <div class="knob">
      <span class="knob-label">Volume</span>
      <input
        type="range"
        min="0"
        max="1"
        step="0.02"
        value={S.prefs.outputVolume ?? 1}
        oninput={(e) => knob("outputVolume", +e.target.value, (v) => S.voice?.mesh.setOutputVolume(v))}
        aria-label="Call volume"
        use:rangefill={S.prefs.outputVolume ?? 1}
      />
      <span class="knob-val">{pct(S.prefs.outputVolume ?? 1)}</span>
    </div>
  </section>

  <!-- CAMERA -->
  <section class="dev">
    <div class="dev-head">
      <span class="chip"><Icon name="camera" size={16} /></span>
      <span class="dev-title">Camera</span>
      <button class="test" class:on={camTesting} onclick={() => (camTesting ? stopCamTest() : startCamTest())}>
        {camTesting ? "Stop" : "Test"}
      </button>
    </div>
    {@render picker("camera", "Camera")}
    {#if camBlocked}
      <p class="muted cam-note">{MEDIA_CAMERA_NOTE}</p>
    {:else if camTesting && camStream}
      <!-- svelte-ignore a11y_media_has_caption -->
      <video class="preview" bind:this={camEl} autoplay playsinline muted transition:slide={{ duration: 180 }}
      ></video>
    {/if}
  </section>

  <!-- SPEAKING RING: how a speaker is marked, on your own screens. -->
  <SpeakRingSetting title="Speaking ring" />

  <!-- CALLS (Android): whether a call outlives the screen. -->
  {#if S.isMobile && nativeCalls}
    <section class="dev">
      <div class="dev-head">
        <span class="chip"><Icon name="phone" size={16} /></span>
        <span class="dev-title">Calls</span>
      </div>
      <button class="toggle" role="switch" aria-checked={callsBg} onclick={toggleCallsBg}>
        <span class="toggle-text">
          <span class="toggle-title">
            Keep calls going in the background
            <InfoDot
              text="While a call runs, a notification stays up with Mute and Hang up, and the call keeps your microphone. Turned off, leaving Concord ends the call."
              label="Why? Keep calls going in the background"
            />
          </span>
          <span class="hint">Keep talking in other apps or with the screen off</span>
        </span>
        <Switch on={callsBg} />
      </button>
    </section>
  {/if}

  <!-- ADVANCED: everything you only reach for when something's wrong. -->
  <button class="disclose" onclick={() => (advanced = !advanced)} aria-expanded={advanced}>
    <span class="disclose-chev" class:open={advanced}>›</span>
    Advanced audio
    <span class="disclose-sub">Boost, noise gate, filters &amp; quality</span>
  </button>

  {#if advanced}
    <div class="adv" transition:slide={{ duration: 220 }}>
      <section class="dev">
        <div class="dev-head">
          <span class="chip"><Icon name="mic" size={16} /></span>
          <span class="dev-title">Input</span>
        </div>
        <div class="knob">
          <span class="knob-label">
            Boost
            <InfoDot
              text="Turns a quiet mic up, or a hot one down, before it's sent. Watch the meter with Test on: if the bar reaches the warm tip when you talk normally, it's too high."
              label="Why? Boost"
            />
          </span>
          <input
            type="range"
            min="0.25"
            max="4"
            step="0.05"
            value={S.prefs.micGain ?? 1}
            oninput={(e) => knob("micGain", +e.target.value, (v) => S.voice?.mesh.setMicGain(v))}
            aria-label="Microphone boost"
            use:rangefill={S.prefs.micGain ?? 1}
          />
          <span class="knob-val">{pct(S.prefs.micGain ?? 1)}</span>
        </div>

        {#if canDenoise()}
          <div class="nr-block">
            <span class="gate-title">
              Noise reduction
              <InfoDot
                text="Learns the steady noise in your room — a fan, a hum, mic hiss — and pulls it out from under your voice, not just between sentences. Stronger settings can thin your voice, so use the least that works."
                label="Why? Noise reduction"
              />
            </span>
            <Segmented
              label="Noise reduction"
              value={S.prefs.micNr || ""}
              onChange={(v) => knob("micNr", v, (x) => S.voice?.mesh.setNoiseReduction(x))}
              options={NR_LEVELS.map((l) => ({ value: l.id, label: l.label, title: l.hint }))}
            />
          </div>
        {/if}

        <!-- Push-to-talk already answers "when is my mic open", so the gate is
             absent rather than present-and-ignored. -->
        <div class="gate-row">
          <span class="gate-text">
            <span class="gate-title">Noise gate</span>
            <span class="hint">
              {ptt ? "Not used — push to talk decides this instead" : "Stay silent between sentences, not just quiet"}
            </span>
          </span>
          {#if !ptt}
            <button class="sw-btn" role="switch" aria-checked={gateOn} aria-label="Noise gate" onclick={toggleGate}>
              <Switch on={gateOn} />
            </button>
          {/if}
        </div>
        {#if gateOn && !ptt}
          <div class="gate-body" transition:slide={{ duration: 180 }}>
            <div class="meter tall" role="presentation">
              <div class="fill" style="width:{Math.round(level * 100)}%"></div>
              <div class="gate-mark" style="left:{Math.min(100, S.prefs.micGate * 400)}%"></div>
            </div>
            <div class="knob">
              <span class="knob-label">
                Opens at
                <InfoDot
                  text="Set the line just above where the bar rests when you're not talking. Too high and it clips the start of quiet words."
                  label="Why? Gate threshold"
                />
              </span>
              <input
                type="range"
                min="0.005"
                max="0.25"
                step="0.005"
                value={S.prefs.micGate}
                oninput={(e) => knob("micGate", +e.target.value, (v) => S.voice?.mesh.setGate(v))}
                aria-label="Noise gate threshold"
                use:rangefill={S.prefs.micGate}
              />
              <span class="knob-val">{pct(S.prefs.micGate * 4)}</span>
            </div>
          </div>
        {/if}
      </section>

      <section class="dev">
        <div class="dev-head">
          <span class="chip"><Icon name="spark" size={16} /></span>
          <span class="dev-title">Voice processing</span>
        </div>
        {#each Object.entries(PROCESSING) as [name, p] (name)}
          <button
            class="toggle"
            role="switch"
            aria-checked={S.prefs[name] !== false}
            onclick={() => toggleProcessing(name)}
          >
            <span class="toggle-text">
              <span class="toggle-title">
                {p.title}
                {#if lead(p.sub).info}<InfoDot text={lead(p.sub).info} label="Why? {p.title}" />{/if}
              </span>
              <span class="hint">{lead(p.sub).line}</span>
            </span>
            <Switch on={S.prefs[name] !== false} />
          </button>
        {/each}
      </section>

      <section class="dev">
        <div class="dev-head">
          <span class="chip"><Icon name="screen" size={16} /></span>
          <span class="dev-title">
            Screen-share sound
            <InfoDot
              text="Chromium can share a tab's or window's sound if you tick the box in its picker. When your system won't — the Linux desktop app, or sharing a whole screen — pick an input here and Concord sends that alongside the picture. On Linux the one you want is called “Monitor of” your speakers: that device is literally what's coming out right now."
              label="About screen-share sound"
            />
          </span>
        </div>
        {@render choose(
          "Screen-share sound source",
          S.prefs.shareAudioId || "",
          [{ id: "", label: "Whatever the system shares (nothing extra)" }, ...options("mic")],
          (id) => knob("shareAudioId", id, (v) => S.voice?.mesh.setShareAudioDevice(v)),
        )}
        <!-- Kept in print: someone who shares a screen and is told nothing will
             believe the sound is broken rather than not asked for. -->
        <span class="hint">Only used when the share itself arrives silent.</span>
      </section>

      <section class="dev">
        <div class="dev-head">
          <span class="chip"><Icon name="poll" size={16} /></span>
          <span class="dev-title">
            Quality
            <InfoDot
              text="Left alone, a call settles at about 32 kbit/s. Higher is clearer and costs upload — on a call you send one copy per person, so a five-person room sends it five times. A screen share's own sound always goes stereo at a higher rate."
              label="About audio quality"
            />
          </span>
        </div>
        {@render choose(
          "Audio quality",
          S.prefs.voiceBitrate ?? 64000,
          BITRATES.map((b) => ({ id: b.bps, label: b.label })),
          (id) => knob("voiceBitrate", +id, (v) => S.voice?.mesh.setBitrate(v)),
        )}
      </section>
    </div>
  {/if}
</RailShell>

<style>
  /* A group, not a card: the device's label over its controls, groups told
     apart by air and a hairline (no boxed cards in a settings pane). */
  /* Each device is a card, the same card the other settings pages put their
     sections on (SettingsSection): one subject per card, so the page scans as
     microphone, speaker, camera rather than as one long column. */
  .dev {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding: var(--sp-4);
    background: color-mix(in srgb, var(--bg-3) 50%, var(--bg-elevated));
    border: 1px solid var(--hairline);
    border-radius: var(--radius-lg);
  }
  .dev + .dev {
    margin-top: var(--sp-1);
  }
  .dev-head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .chip {
    display: none;
  }
  .dev-title {
    font-size: var(--fs-ui);
    font-weight: 600;
    color: var(--text);
    margin-right: auto;
  }
  /* The sm quiet button. */
  .test {
    min-height: 28px;
    background: var(--bg-3);
    border: none;
    border-radius: var(--radius-sm);
    color: var(--text);
    font-size: var(--fs-small);
    padding: 0 10px;
    transition:
      color var(--dur-quick) ease,
      border-color var(--dur-quick) ease;
  }
  .test:hover:not(:disabled) {
    background: var(--border);
  }
  .test:disabled {
    opacity: 0.45;
  }
  .test.on {
    color: var(--accent-hover);
    background: var(--accent-soft);
  }
  /* The picker's face: what is chosen, why (when it's the system's choice), and
     a chevron. Same well, border and radius as every other field in the sheet,
     which is precisely what the OS widget it replaces would never be. */
  .dev-pick {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    width: 100%;
    background: var(--bg-input);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    color: var(--text);
    font-size: var(--fs-ui);
    padding: 8px 10px;
    min-height: var(--tap-min);
    box-sizing: border-box;
  }
  .dev-pick.disabled {
    opacity: 0.6;
  }
  :global(.trigger.own:hover) .dev-pick {
    border-color: color-mix(in srgb, var(--accent) 45%, var(--border));
  }
  .dev-pick-txt {
    display: flex;
    flex-direction: column;
    gap: 1px;
    min-width: 0;
    flex: 1;
    text-align: left;
  }
  .dev-pick-name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .dev-pick-sub {
    font-size: var(--fs-small);
    color: var(--text-muted);
  }
  .dev-pick-chev {
    flex: none;
    display: grid;
    place-items: center;
    color: var(--text-muted);
    transform: rotate(90deg); /* the shared chevron points right; a picker opens down */
  }
  .dev-tick {
    margin-left: auto;
    padding-left: var(--sp-2);
    color: var(--accent-hover);
  }
  /* This device is carrying the call you are in right now. */
  .dev-live {
    flex: none;
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--ok);
  }
  .hint {
    display: block;
    font-size: var(--fs-compact);
    line-height: 1.5;
    color: var(--text-muted);
  }
  /* Level meter: accent until it's loud enough that you'd clip, then a warm tip. */
  .meter {
    position: relative;
    height: 8px;
    margin-bottom: 6px;
    border-radius: 999px;
    background: var(--bg-3);
    overflow: hidden;
  }
  .meter.tall {
    height: 12px;
    margin-bottom: 2px;
  }
  .fill {
    height: 100%;
    border-radius: 999px;
    background: linear-gradient(90deg, var(--accent) 0%, var(--accent) 70%, var(--warn) 100%);
    /* A meter that follows a live level, like the composer's: it has to keep
       up with the input rather than ease into it. */
    transition: width 0.06s linear;
  }
  /* The gate threshold, drawn on the meter so it can be set by eye. */
  .gate-mark {
    position: absolute;
    top: -2px;
    bottom: -2px;
    width: 2px;
    background: var(--text);
    opacity: 0.7;
  }
  .cam-note {
    margin: 6px 0 0;
    font-size: var(--fs-small);
    line-height: 1.35;
  }
  .preview {
    width: 100%;
    max-height: 200px;
    object-fit: cover;
    border-radius: var(--radius-md);
    background: #000;
    /* Mirror it: a self-view that moves the other way is disorienting. */
    transform: scaleX(-1);
  }
  /* Sliders: label, track, live value — the value column is fixed-width so the
     track doesn't twitch as the number changes while you drag. */
  .knob {
    display: flex;
    align-items: center;
    gap: 10px;
  }
  /* The label is a fixed column so the sliders line up; the ⓘ has to sit on the
     same line as the word rather than pushing the track around. */
  .knob-label {
    font-size: var(--fs-compact);
    color: var(--text-muted);
    min-width: 76px;
    flex: none;
    white-space: nowrap;
  }
  .knob input[type="range"] {
    flex: 1;
    min-width: 0;
  }
  .knob-val {
    font-size: var(--fs-compact);
    font-variant-numeric: tabular-nums;
    color: var(--text);
    min-width: 42px;
    text-align: right;
  }
  /* At 360px the label (76) and value (42) columns leave the noise-gate track
     ~140px for a 50-stop range — under 3px per step against a ~20px thumb.
     Give the track the full width and let the label and value share a line. */
  @media (pointer: coarse), (max-width: 768px) {
    .knob {
      flex-wrap: wrap;
      row-gap: 2px;
    }
    .knob-label {
      min-width: 0;
      margin-right: auto;
    }
    .knob input[type="range"] {
      flex: 1 0 100%;
      order: 1;
    }
  }
  .nr-block {
    display: flex;
    flex-direction: column;
    gap: 6px;
    padding-top: var(--sp-2);
    border-top: 1px solid var(--border);
  }
  /* Two choices, not four — the NR strip's grid would leave half of it empty. */
  /* Mic activation: the mode picker plus, in push-to-talk, its key. */
  .act {
    display: flex;
    flex-direction: column;
    gap: 6px;
    padding-top: var(--sp-2);
    border-top: 1px solid var(--border);
  }
  .ptt {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .rec {
    flex: 1;
    padding: 6px 10px;
    background: var(--bg-input);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    color: var(--text);
    font-size: var(--fs-compact);
    font-weight: 600;
  }
  .rec:hover {
    border-color: var(--accent);
  }
  .rec-on {
    border-color: var(--accent);
    background: var(--accent-soft);
    color: var(--text);
  }
  .hint.warn {
    color: var(--warn-text);
  }
  /* The gate: a switch for whether, a slider for where. */
  .gate-row {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding-top: var(--sp-1);
    border-top: 1px solid var(--border);
  }
  .gate-text {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
    margin-right: auto;
  }
  .gate-title {
    font-size: var(--fs-ui);
    font-weight: 600;
  }
  .gate-body {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }
  /* Every switch in one column at the row's trailing edge: the text takes the
     slack, whatever its length. */
  .toggle {
    display: flex;
    align-items: center;
    gap: var(--sp-5);
    width: 100%;
    min-height: 58px;
    padding: 10px 0;
    background: transparent;
    color: var(--text);
    text-align: left;
  }
  .toggle + .toggle {
    border-top: 1px solid var(--hairline);
  }
  .toggle-text {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 3px;
  }
  .toggle-title {
    font-size: var(--fs-ui);
    font-weight: 500;
  }
  /* The button is the hit area and the accessible control; the switch inside
     it is the picture. app.css fills a bare button with the accent, so the
     wrapper has to hand its chrome back. */
  .sw-btn {
    flex-shrink: 0;
    margin-left: auto;
    padding: 0;
    background: transparent;
    border: none;
    border-radius: var(--radius-md);
    line-height: 0;
  }
  /* Advanced disclosure: quiet until you want it. */
  /* A row like every other settings row — a hairline above it, no box (the
     settings panes draw no cards). */
  .disclose {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    width: 100%;
    padding: var(--sp-3) 0;
    background: transparent;
    border: none;
    border-top: 1px solid var(--hairline);
    border-radius: 0;
    color: var(--text);
    font-size: var(--fs-ui);
    font-weight: 600;
    text-align: left;
    transition:
      border-color var(--dur-quick) ease,
      background var(--dur-quick) ease;
  }
  @media (pointer: fine) {
    .disclose:hover {
      background: color-mix(in srgb, var(--bg-3) 60%, transparent);
    }
  }
  .disclose-chev {
    color: var(--text-faint);
    font-size: var(--fs-title);
    line-height: 1;
    transition: transform var(--dur-calm) var(--ease-spring);
  }
  .disclose-chev.open {
    transform: rotate(90deg);
  }
  .disclose-sub {
    margin-left: auto;
    font-size: var(--fs-compact);
    font-weight: 400;
    color: var(--text-muted);
  }
  .adv {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
  }
  .reveal {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--sp-2);
    padding: 10px 12px;
    background: var(--bg-1);
    border: 1px dashed var(--border);
    border-radius: var(--radius-md);
    color: var(--text);
    font-size: var(--fs-ui);
    text-align: left;
  }
  .reveal:hover {
    border-color: var(--accent);
  }
  .reveal-sub {
    flex-basis: 100%;
    font-size: var(--fs-compact);
    color: var(--text-muted);
  }
  :global(:root[data-motion="reduced"]) .fill,
  :global(:root[data-motion="reduced"]) .disclose-chev {
    transition: none;
  }
</style>
