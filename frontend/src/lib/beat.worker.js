// The call's beat, from a worker: a hidden page's own timers are slowed to one
// wake-up a minute, a worker's are not (lib/voiceseat.js). A file of this
// origin, so the page's content policy needs no blob: worker. The page sends
// the period once.
let id = null;
onmessage = (e) => {
  if (id !== null) clearInterval(id);
  id = setInterval(() => postMessage(0), Number(e.data) || 3000);
};
