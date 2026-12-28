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

// makeLoad(read, release, learn) is the reading of one picked file.
//   get()   the fields the read answered. Read once however many ask; a read
//           that failed is forgotten, so the next get() reads again (Retry).
//   facts() what is only found out about the file once it is read, and takes
//           a while more (whether it goes with its stored details, a video's
//           still): learn(got)'s promises, each of some fields or nothing.
//           Asked once and kept, so a tray that was put away, or a read that
//           worked only the second time, still gets the answers. None before
//           the file is read.
//   drop()  nobody wants the file any more: what the read staged in the core
//           is let go of, now or when the read ends.
// release lets go of the file's preview. It runs once, after everybody
// waiting has had the chance to draw the picture itself in its place.
export function makeLoad(read, release = () => {}, learn = () => [], later = (fn) => setTimeout(fn, 0)) {
  let reading = null;
  let answer = null;
  let facts = null;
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
              answer = got;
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
    facts() {
      if (!answer) return [];
      return (facts ??= learn(answer));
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

// inTurns(n) runs at most n of the jobs given to it at once, in the order
// given. Ten photos picked together are not all held decoded at the same time,
// which is more than a phone may have room for.
export function inTurns(n) {
  let running = 0;
  const waiting = [];
  const next = () => {
    if (running >= n || !waiting.length) return;
    running++;
    waiting.shift()();
  };
  return async (job) => {
    await new Promise((go) => {
      waiting.push(go);
      next();
    });
    try {
      return await job();
    } finally {
      running--;
      next();
    }
  };
}

// followLoad keeps an item in the tray up to date with its file: read, failed,
// and what is learned of it afterwards. The tray may be put away meanwhile
// (another conversation is opened); an item that is not in it is left alone,
// and following it again when the tray is back catches up with everything.
//   tray.find(id)          the item as it is now, or undefined
//   tray.change(id, fn)    puts fn(item) in its place
//   tray.ready(item)       it was just read
//   tray.failed(id, err)   it could not be read
export function followLoad(item, tray) {
  const { id, load } = item;
  if (!item.loading) {
    for (const fact of load?.facts() || [])
      fact.then(
        (fields) => fields && tray.find(id) && tray.change(id, (p) => ({ ...p, ...fields })),
        () => {},
      );
    return undefined;
  }
  return load.get().then(
    (got) => {
      if (!tray.find(id)?.loading) return;
      tray.change(id, (p) => withLoaded(p, got));
      const now = tray.find(id);
      tray.ready?.(now);
      followLoad(now, tray);
    },
    (err) => {
      if (tray.find(id)) tray.failed?.(id, err);
    },
  );
}

// withLoaded: the item with what its read answered in place. What the person
// set on it while it was still being read (a name, a description, spoiler)
// stays. A picture that turns out to go as a plain file cannot carry a spoiler
// or a description: they come off, and `lost` names them until somebody has
// told the person (lostLine).
export function withLoaded(item, got) {
  const lost = item.isImage && got?.isImage === false ? [item.spoiler && "spoiler", item.desc && "description"].filter(Boolean) : [];
  return {
    ...item,
    ...got,
    ...(lost.length ? { spoiler: false, desc: "", lost } : {}),
    name: item.name || got?.name || "",
    loading: false,
    loadErr: "",
    preview: "",
  };
}

// lostLine: what the person is told about a picture that goes as a file
// without what they set on it, or "".
export function lostLine(item) {
  if (!item?.lost?.length) return "";
  return `${item.name || "That picture"} can't be shown as a picture, so it goes as a file, without its ${item.lost.join(" or ")}.`;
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

// stillUploading: a large file on its way to the core, which cannot send it
// before it has all of it.
export const stillUploading = (item) => !!item?.large && !!item.ls && !item.ls.err && !item.ls.stagedId;

// stageState: "loading", "failed" or "ready", for the tray's card and chip.
export function stageState(item) {
  if (item?.loadErr || (item?.large && item.ls?.err)) return "failed";
  return item?.loading ? "loading" : "ready";
}
