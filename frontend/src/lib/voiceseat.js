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
// catch. Without workers (or a policy that refuses one) it falls back to the
// page's own timer.
export function workerTicker(ms, fn) {
  try {
    const src = `setInterval(() => postMessage(0), ${Number(ms) | 0});`;
    const url = URL.createObjectURL(new Blob([src], { type: "text/javascript" }));
    const w = new Worker(url);
    w.onmessage = () => fn();
    w.onerror = () => {};
    return () => {
      w.terminate();
      URL.revokeObjectURL(url);
    };
  } catch {
    const id = setInterval(fn, ms);
    return () => clearInterval(id);
  }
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
