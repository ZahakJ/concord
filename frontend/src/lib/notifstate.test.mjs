// The notification levels as the app reads and sets them: state.svelte.js on
// top of the pure rules (notifs.js, chatlist.js), compiled by vite and run in
// node with a bare window and document.
import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { createServer } from "vite";

globalThis.window = new EventTarget();
const style = { getPropertyValue: () => "", setProperty() {}, removeProperty() {} };
globalThis.document = Object.assign(new EventTarget(), { documentElement: { clientWidth: 1280, style, dataset: {} } });
globalThis.getComputedStyle = () => style;
globalThis.requestAnimationFrame = () => 0;
const vite = await createServer({
  root: fileURLToPath(new URL("../..", import.meta.url)),
  server: { middlewareMode: true, hmr: false, ws: false, watch: null },
  optimizeDeps: { noDiscovery: true },
  appType: "custom",
  logLevel: "error",
});
try {
  const { S, notifLevel, guildNotifLevel, setNotifDefault, setGuildNotifs, setChannelNotifs, setDirectNotifs, toggleMute } =
    await vite.ssrLoadModule("/src/lib/state.svelte.js");
  S.guilds = [
    { id: "G", channels: [{ id: "g1" }, { id: "g2" }] },
    { id: "D", kind: "dm", channels: [{ id: "d1" }] },
  ];
  assert.equal(notifLevel("g1"), "all", "no default chosen");

  // setNotifDefault reaches a guild without a kind, and a DM, each its own.
  setNotifDefault("guilds", "mentions");
  setNotifDefault("dms", "none");
  assert.equal(notifLevel("g1"), "mentions");
  assert.equal(notifLevel("d1", "D"), "none");

  // The kept id-to-kind map follows the guild list.
  assert.equal(notifLevel("d2", "D2"), "all", "not listed yet: it pings");
  S.guilds.push({ id: "D2", kind: "dm", channels: [{ id: "d2" }] });
  assert.equal(notifLevel("d2", "D2"), "none", "listed: it follows the default");

  // An archived guild is silent ahead of the default.
  S.chatPrefs = { "guild:G": { a: true } };
  assert.equal(guildNotifLevel("G"), "none");
  S.chatPrefs = {};

  // setGuildNotifs passes the level the guild falls back to.
  setGuildNotifs("G", "all");
  assert.deepEqual({ ...S.notifs.guilds }, { G: "all" }, "All messages is stored under a quieter default");
  setGuildNotifs("G", "mentions");
  assert.deepEqual({ ...S.notifs.guilds }, {}, "the default's own level is not");

  // setDirectNotifs: the default's own level is following it.
  setDirectNotifs("d1", "D", "all");
  assert.deepEqual({ ...S.notifs.channels }, { d1: "all" });
  setDirectNotifs("d1", "D", "none");
  assert.deepEqual({ ...S.notifs.channels }, {});

  // toggleMute: back to the guild, or to All where the guild is silent.
  toggleMute("g1");
  assert.equal(notifLevel("g1"), "none");
  toggleMute("g1");
  assert.equal(notifLevel("g1"), "mentions");
  setNotifDefault("guilds", "none");
  toggleMute("g1");
  assert.equal(notifLevel("g1"), "all");
  setChannelNotifs("g1", null);
  assert.equal(notifLevel("g1"), "none");
  console.log("notifstate: ok");
} catch (err) {
  console.error(err);
  process.exitCode = 1;
}
process.exit(); // vite and the app's own timers would keep node running
