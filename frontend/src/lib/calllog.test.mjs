// lib/calllog.js: what the page tells the local call log. Run: node --test
import { test } from "node:test";
import assert from "node:assert/strict";
import { netClass, candidateFields, errToken, throttled } from "./calllog.js";

test("an address becomes its class, never itself", () => {
  assert.equal(netClass("192.168.1.4", "host"), "private");
  assert.equal(netClass("10.2.3.4", "host"), "private");
  assert.equal(netClass("172.20.0.9", "srflx"), "private");
  assert.equal(netClass("100.72.1.1", "host"), "private");
  assert.equal(netClass("127.0.0.1", "host"), "loopback");
  assert.equal(netClass("::1", "host"), "loopback");
  assert.equal(netClass("fe80::1", "host"), "private");
  assert.equal(netClass("203.0.113.9", "srflx"), "public");
  assert.equal(netClass("2001:db8::1", "srflx"), "public");
  assert.equal(netClass("0f3e1c2a-1b2c-4d5e-8f90-1234567890ab.local", "host"), "mdns");
  assert.equal(netClass("192.0.2.4", "relay"), "relay");
  assert.equal(netClass("", "host"), "unknown");
  const f = candidateFields({ type: "srflx", protocol: "udp", address: "198.51.100.7", port: 4444 });
  assert.deepEqual(f, { cand: "srflx", proto: "udp", net: "public" });
  assert.ok(!JSON.stringify(f).includes("198.51"));
});

test("an error's name becomes a token", () => {
  assert.equal(errToken({ name: "InvalidStateError" }), "invalid-state-error");
  assert.equal(errToken(null), "error");
});

test("a storm of events is held to a burst a second", () => {
  let t = 0;
  const sent = [];
  const log = throttled((k) => sent.push(k), 3, () => t);
  for (let i = 0; i < 10; i++) log("pc.state", {});
  assert.equal(sent.length, 3);
  t = 1000;
  log("pc.state", {});
  assert.equal(sent.length, 4);
  // A burst of candidates does not use up the second's state changes.
  const seen = [];
  const log2 = throttled((k) => seen.push(k), 3, () => 5000);
  for (let i = 0; i < 10; i++) log2("ice.candidate", {});
  log2("ice.state", {});
  log2("pc.state", {});
  assert.deepEqual(seen, ["ice.candidate", "ice.candidate", "ice.candidate", "ice.state", "pc.state"]);
  // A send that throws or rejects never reaches the caller.
  const bad = throttled(() => {
    throw new Error("x");
  });
  bad("pc.state", {});
  throttled(() => Promise.reject(new Error("x")))("pc.state", {});
});
