// stageload.js — a picked file that is still being read.
//
// A phone's photo takes a moment to read, decode and size. The composer used
// to show nothing but a spinner for it, and a Send pressed meanwhile was held
// back until the tray was ready, so the message was neither in the box nor in
// the chat. Now the file has its place from the moment it is picked: the item
// carries its own `load`, and whoever holds the item (the tray, a parked tray,
// or the outbox once it is sent) can wait for it.
//
// Pure: what reads the file is passed in, so all of it is tested in node.

// makeLoad(read, release) is the reading of one picked file.
//   get()   the fields the read answered. Read once however many ask; a read
//           that failed is forgotten, so the next get() reads again (Retry).
//   drop()  nobody wants the file any more: what the read staged in the core
//           is let go of, now or when the read ends.
// release lets go of the file's preview. It runs once, after everybody
// waiting has had the chance to draw the picture itself in its place.
export function makeLoad(read, release = () => {}, later = (fn) => setTimeout(fn, 0)) {
  let reading = null;
  let dropped = false;
  let released = false;
  const letGo = () => {
    if (released) return;
    released = true;
    release();
  };
  return {
    get() {
      if (!reading) {
        reading = Promise.resolve()
          .then(read)
          .then(
            (got) => {
              if (dropped) got?.ls?.abort?.();
              later(letGo);
              return got;
            },
            (err) => {
              reading = null;
              throw err;
            },
          );
      }
      return reading;
    },
    drop() {
      if (dropped) return;
      dropped = true;
      reading?.then(
        (got) => got?.ls?.abort?.(),
        () => {},
      );
      letGo();
    },
  };
}

// withLoaded: the item with what its read answered in place. What the person
// set on it while it was still being read (a name, a description, spoiler)
// stays.
export function withLoaded(item, got) {
  return {
    ...item,
    ...got,
    name: item.name || got?.name || "",
    loading: false,
    loadErr: "",
    preview: "",
  };
}

// letGo: an item nobody will send. A large file's upload stops and what the
// core staged of it goes; one still being read is dropped when it is read.
export function letGoItem(item) {
  item?.load?.drop();
  item?.ls?.abort?.();
}

// The core forgets a staged file when it restarts.
const NOT_STAGED = /no longer staged/;

// needsRestage: this large file's upload failed, or the core no longer has
// it, and the file is still at hand to upload again.
export function needsRestage(item, lastError = "") {
  if (!item?.large || typeof item.restage !== "function") return false;
  return !!item.ls?.err || NOT_STAGED.test(String(lastError || ""));
}

// stageState: "loading", "failed" or "ready", for the tray's card and chip.
export function stageState(item) {
  if (item?.loadErr || (item?.large && item.ls?.err)) return "failed";
  return item?.loading ? "loading" : "ready";
}
