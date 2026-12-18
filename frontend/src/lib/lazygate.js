// Every dynamic import in the build runs through the gate below: vite.config.js
// rewrites `import(x)` into `globalThis.__concordLazyGate(() => import(x))`. A
// lazy chunk is fetched from whatever holds the core's port at the time and
// runs inside the page, next to the key; while the page cannot tell that the
// port is still its core's, api.js installs a check that waits for /hello to
// prove it, or refuses the chunk if the port is shown to be something else.
// No check, or a check that answers null, loads at once.
let check = null;

export function setLazyGate(fn) {
  check = fn;
}

globalThis.__concordLazyGate = (load) => {
  const wait = check?.();
  return wait ? wait.then(load) : load();
};
