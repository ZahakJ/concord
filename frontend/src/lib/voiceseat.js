// The page's hold on a call seat (internal/bridge/voicelife.go): the beat that
// keeps it, and what to say when it is gone. Plain functions, no Svelte, so the
// tests can drive them with a fake clock.

// workerTicker calls fn every ms from a dedicated worker's timer, and returns
// a stop. A hidden page's own timers are not good enough: Chrome slows a page
// hidden for five minutes to one timer wake-up a minute unless it has a live
// peer connection — and somebody alone in a voice room has none — so a beat
// on setInterval stopped for a minute at a time and the core took the call
// away. A worker's timers are not throttled that way; a page that is truly
// frozen freezes its workers too, which is the case the beat is there to
// catch. Without workers — none at all, one a policy refuses outright, or one
// that fails to load after it was made (its script blocked or unreachable,
// which only its error event says) — it falls back to the page's own timer.
// The call's beat, from a worker: a hidden page's own timers are slowed to one
// wake-up a minute, a worker's are not. The page sends the period once.
const BEAT_WORKER = `let id = null;
onmessage = (e) => {
  if (id !== null) clearInterval(id);
  id = setInterval(() => postMessage(0), Number(e.data) || 3000);
};`;
let beatURL = "";

// Worker is a parameter only for the tests.
export function workerTicker(ms, fn, Worker = globalThis.Worker) {
  let w = null;
  let id = null;
  const pageTimer = () => {
    id = setInterval(fn, ms);
  };
  const dropWorker = () => {
    w?.terminate();
    w = null;
  };
  try {
    // Built from a Blob, never fetched: a script fetched from the core's port
    // would come from whatever holds the port when the call starts, and run
    // as this origin (lib/lazygate.js). The page's policy allows blob:
    // workers. It is told its period.
    beatURL ||= URL.createObjectURL(new Blob([BEAT_WORKER], { type: "text/javascript" }));
    w = new Worker(beatURL);
    w.onmessage = () => fn();
    w.postMessage?.(Number(ms) | 0);
    w.onerror = () => {
      if (!w) return; // already stopped
      dropWorker();
      pageTimer();
    };
  } catch {
    dropWorker();
    pageTimer();
  }
  return () => {
    dropWorker();
    if (id !== null) clearInterval(id);
    id = null;
  };
}

// holdSeat beats for the call on ch now and every `every` ms: beat() asks the
// core (VoiceBeat) and answers the rooms this page still holds, and lost(ch)
// runs when ch is not among them. It returns a stop. An answer that arrives
// after the stop is ignored — it was about the call this page had then, and
// acting on it could stand down the call it has now.
export function holdSeat(ch, { beat, lost, every = 3000, tick = workerTicker }) {
  let stopped = false;
  const once = () =>
    beat()
      .then((held) => {
        if (!stopped && Array.isArray(held) && !held.includes(ch)) lost(ch);
      })
      .catch(() => {});
  once();
  const stopTick = tick(every, once);
  return () => {
    stopped = true;
    stopTick();
  };
}

// standDownMessage says why this page no longer has its call, from the core's
// seat table ({channelId: clientId}): another page of this node has it, or
// nobody does and this page was away too long to keep it.
export function standDownMessage(seats, ch, me) {
  const holder = seats?.[ch];
  return holder && holder !== me ? "Your call moved to another window" : "This window was asleep and lost the call";
}
