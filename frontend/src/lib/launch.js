// The browser build's launch-code trade (main.js, internal/httpapi/launch.go).
// The page is opened with ?c=<code>, a single-use code it trades once over
// POST /launch for the API token.
//
// When the page finds its code already redeemed, the server answers 409,
// changes the token and cancels any device-link offer, which cuts whatever
// redeemed it first off from further use. It cannot undo what was done
// before that. The page cannot get in either, and says so plainly rather
// than coming up signed out with no reason given, with what to check and how
// to get back in.

// tradeLaunchCode returns { token } for a live code; { spent: true, fresh }
// when someone redeemed this code before the page did, where fresh is the
// command that prints a new code ("" when the binary has no launch socket);
// and {} otherwise (a wrong or expired code: the caller falls back to the
// token it stored last time).
export async function tradeLaunchCode(code, fetchFn = fetch) {
  const r = await fetchFn("/launch", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ code }),
  });
  if (r.ok) return { token: (await r.json()).token || "" };
  if (r.status === 409) {
    let fresh = "";
    try {
      fresh = (await r.json()).fresh || "";
    } catch {
      /* an older binary answered in plain text */
    }
    return { spent: true, fresh };
  }
  return {};
}

export const SPENT_TITLE = "This window's one-time link was already used";
export const SPENT_TEXT =
  "Another tab or another program on this computer used this window's link " +
  "before the window could. In case that was not you, Concord has changed its " +
  "access key and cancelled any device-link offer that was open, so whatever " +
  "used the link can do nothing more. Every Concord tab that was open is " +
  "signed out too. This cannot undo anything done before the change: check " +
  "Settings → Your devices and remove any device you do not recognise.";
export const RESTART_TEXT = "To get back in, quit Concord and start it again.";
export const freshText = (origin) =>
  `To get back in, run the command below and open ${origin}/?c= followed by ` +
  "the code it prints (or quit Concord and start it again):";

// showLaunchSpent puts the explanation where the app would have mounted.
// Plain DOM and text only: nothing here is worth a framework, and nothing in
// it comes from the network.
export function showLaunchSpent(doc = document, fresh = "") {
  const root = doc.getElementById("app");
  if (!root) return;
  const box = doc.createElement("main");
  box.setAttribute("role", "alert");
  box.style.cssText =
    "max-width:34rem;margin:15vh auto 0;padding:0 16px;font:16px/1.5 system-ui,sans-serif;color:#eceeef";
  const h = doc.createElement("h1");
  h.style.cssText = "font-size:1.25rem;margin:0 0 0.75rem";
  h.textContent = SPENT_TITLE;
  const para = (text) => {
    const p = doc.createElement("p");
    p.style.margin = "0 0 0.75rem";
    p.textContent = text;
    return p;
  };
  const origin = doc.location?.origin || "";
  box.append(h, para(SPENT_TEXT), para(fresh ? freshText(origin) : RESTART_TEXT));
  if (fresh) {
    const pre = doc.createElement("pre");
    pre.style.cssText = "white-space:pre-wrap;word-break:break-all;font:14px/1.4 ui-monospace,monospace;margin:0";
    pre.textContent = fresh;
    box.append(pre);
  }
  doc.body.style.background = "#171a1c";
  root.replaceChildren(box);
}

// showKeyChanged replaces the app with a plain explanation when the core
// stopped taking this tab's key (lib/api.js staleKey): it was started again
// and made a new one. The tab reloads by itself once a newer key is stored,
// which is what opening Concord again does.
export const KEY_TITLE = "Concord restarted with a new key";
export const KEY_TEXT =
  "This tab's key no longer opens it. Open Concord again from your launcher " +
  "and this tab comes back by itself. Nothing was lost.";
// The same screen when the core now serves its own address
// (http://<label>.localhost:<port>/) and this tab is on the old one: the key
// does not move, so the way back is the launcher, which opens the new address.
// Also shown when the core changed its address because a page that was not
// Concord's had been served at the old one (internal/httpapi/host.go).
export const MOVED_TITLE = "Concord has moved to a new address";
export const MOVED_TEXT =
  "Concord now opens at an address of its own, which other programs on this " +
  "computer cannot take over. Open Concord again from your launcher, and " +
  "do not bookmark the address. You can close this tab; nothing was lost.";
// The screen a tab shows when it has stopped asking for a core that is not
// running (lib/api.js stopAsking). retry asks once and resolves true when
// something answered (the tab then reloads or shows another screen).
export const DOWN_TITLE = "Concord is not running";
export const DOWN_TEXT =
  "This tab has stopped looking for it, so that nothing else on this " +
  "computer learns its address meanwhile. Open Concord from your launcher " +
  "and this tab comes back by itself.";
export function showNotRunning(doc = document, retry = async () => false) {
  const root = doc.getElementById("app");
  if (!root) return;
  const box = doc.createElement("main");
  box.setAttribute("role", "alert");
  box.style.cssText =
    "max-width:34rem;margin:15vh auto 0;padding:0 16px;font:16px/1.5 system-ui,sans-serif;color:#eceeef";
  const h = doc.createElement("h1");
  h.style.cssText = "font-size:1.25rem;margin:0 0 0.75rem";
  h.textContent = DOWN_TITLE;
  const p = doc.createElement("p");
  p.style.margin = "0 0 0.75rem";
  p.textContent = DOWN_TEXT;
  const b = doc.createElement("button");
  b.type = "button";
  b.textContent = "Try again";
  b.style.cssText =
    "font:inherit;padding:6px 14px;border-radius:6px;border:1px solid #5a6166;background:#24292c;color:#eceeef;cursor:pointer";
  const note = doc.createElement("span");
  note.style.cssText = "margin-left:12px;color:#a7adb1";
  b.addEventListener("click", async () => {
    b.disabled = true;
    note.textContent = "";
    const answered = await retry().catch(() => false);
    b.disabled = false;
    if (!answered) note.textContent = "Still not running.";
  });
  box.append(h, p, b, note);
  doc.body.style.background = "#171a1c";
  root.replaceChildren(box);
}

export function showKeyChanged(doc = document, moved = false) {
  const root = doc.getElementById("app");
  if (!root) return;
  const box = doc.createElement("main");
  box.setAttribute("role", "alert");
  box.style.cssText =
    "max-width:34rem;margin:15vh auto 0;padding:0 16px;font:16px/1.5 system-ui,sans-serif;color:#eceeef";
  const h = doc.createElement("h1");
  h.style.cssText = "font-size:1.25rem;margin:0 0 0.75rem";
  h.textContent = moved ? MOVED_TITLE : KEY_TITLE;
  const p = doc.createElement("p");
  p.style.margin = "0 0 0.75rem";
  p.textContent = moved ? MOVED_TEXT : KEY_TEXT;
  box.append(h, p);
  doc.body.style.background = "#171a1c";
  root.replaceChildren(box);
}
