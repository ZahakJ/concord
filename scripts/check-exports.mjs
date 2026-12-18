#!/usr/bin/env node
// What other apps can reach in Concord's Android app: MainActivity (the
// launcher entry, the share targets and the concord:// links) and nothing
// else of Concord's own. This check fails when a manifest exports any other
// component, declares a permission, or trusts another app's signing key
// (android:knownCerts).
//
//   node scripts/check-exports.mjs <AndroidManifest.xml>
//   node scripts/check-exports.mjs --merged <android project dir>
//
// It fails closed. A component is private only if its exported attribute is
// exactly "false", or if it has no exported attribute and no intent filter
// (a provider must always say "false"). Any other value, "TRUE", a resource
// (@bool/x), a placeholder (${x}), counts as exported. A tag the reader cannot
// take apart is a failure, not a pass.
//
// --merged reads every merged manifest under app/build (build first; none is
// a failure). There the libraries' components are present too, so two
// receivers are allowed, each only behind the permission it needs:
// Firebase's FirebaseInstanceIdReceiver (c2dm SEND, which only Google Play
// services holds) and AndroidX's ProfileInstallReceiver (DUMP, adb only); and
// one permission, AndroidX's signature-level
// <package>.DYNAMIC_RECEIVER_NOT_EXPORTED_PERMISSION.
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const KINDS = new Set(["activity", "activity-alias", "service", "receiver", "provider"]);
const PERMS = new Set(["permission", "permission-tree", "permission-group"]);
const MAIN = [".MainActivity", "app.concord.mobile.MainActivity"];
export const LIBRARY_RECEIVERS = {
  "com.google.firebase.iid.FirebaseInstanceIdReceiver": "com.google.android.c2dm.permission.SEND",
  "androidx.profileinstaller.ProfileInstallReceiver": "android.permission.DUMP",
};
const DYNAMIC = ".DYNAMIC_RECEIVER_NOT_EXPORTED_PERMISSION";

const ATTR = /\s+([^\s=/>"']+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+)))?/y;

// tags splits a manifest into its elements: {close, name, attrs, self}. A
// tag it cannot read becomes {bad}.
export function tags(xml) {
  const body = xml.replace(/<!--[\s\S]*?-->/g, "").replace(/<\?[\s\S]*?\?>/g, "");
  const out = [];
  let i = 0;
  for (;;) {
    const lt = body.indexOf("<", i);
    if (lt < 0) break;
    const m = /^<(\/?)([A-Za-z_][\w:.-]*)/.exec(body.slice(lt));
    if (!m) {
      out.push({ bad: body.slice(lt, lt + 40) });
      i = lt + 1;
      continue;
    }
    let j = lt + m[0].length;
    const attrs = [];
    ATTR.lastIndex = j;
    let a;
    while ((a = ATTR.exec(body))) {
      attrs.push([a[1], a[2] ?? a[3] ?? a[4] ?? null]);
      j = ATTR.lastIndex;
    }
    const end = /^\s*(\/?)>/.exec(body.slice(j));
    if (!end) {
      out.push({ bad: body.slice(lt, lt + 40) });
      i = j + 1;
      continue;
    }
    out.push({ close: m[1] === "/", name: m[2], attrs, self: end[1] === "/" });
    i = j + end[0].length;
  }
  return out;
}

// values of the attributes whose local name is [local], in any namespace.
function vals(t, local) {
  return t.attrs.filter(([k]) => k === local || k.endsWith(":" + local)).map(([, v]) => v);
}
function one(t, local) {
  const v = vals(t, local);
  return v.length === 1 ? v[0] : v.length === 0 ? undefined : null; // null: given twice
}

export function problems(xml, { merged = false } = {}) {
  const out = [];
  const comps = [];
  const stack = [];
  for (const t of tags(xml)) {
    if (t.bad !== undefined) {
      out.push(`a tag the check cannot read: ${JSON.stringify(t.bad)}`);
      continue;
    }
    if (t.attrs.some(([k]) => k === "knownCerts" || k.endsWith(":knownCerts"))) out.push(`<${t.name}> trusts another app's key (knownCerts)`);
    if (t.close) {
      const c = stack.pop();
      if (c) comps.push(c);
      continue;
    }
    if (t.name === "intent-filter") {
      const owner = stack.findLast((c) => c);
      if (owner) owner.filter = true;
    }
    if (PERMS.has(t.name)) {
      const name = one(t, "name") || "(unnamed)";
      const ok = merged && t.name === "permission" && name.startsWith("app.concord.mobile") && name.endsWith(DYNAMIC) && one(t, "protectionLevel") === "signature";
      if (!ok) out.push(`declares a permission: ${name}`);
    }
    if (KINDS.has(t.name)) {
      const c = { kind: t.name, tag: t, filter: false };
      if (t.self) comps.push(c);
      else stack.push(c);
    } else if (stack.length && !t.self) {
      stack.push(null); // a child element; its close pops this
    }
  }
  for (const c of comps.concat(stack)) {
    if (!c) continue;
    const name = one(c.tag, "name");
    const exported = one(c.tag, "exported");
    const priv = exported === "false" || (exported === undefined && !c.filter && c.kind !== "provider");
    if (priv) continue;
    const label = `${c.kind} ${name ?? "(name unreadable)"}`;
    if (MAIN.includes(name) && c.kind === "activity") continue;
    if (merged && c.kind === "receiver" && Object.hasOwn(LIBRARY_RECEIVERS, name) && one(c.tag, "permission") === LIBRARY_RECEIVERS[name]) continue;
    out.push(`${label} is exported (exported=${exported === undefined ? "unset" : JSON.stringify(exported)})`);
  }
  return out;
}

function mergedManifests(project) {
  const out = [];
  const walk = (dir) => {
    let entries;
    try { entries = fs.readdirSync(dir, { withFileTypes: true }); } catch { return; }
    for (const e of entries) {
      const p = path.join(dir, e.name);
      if (e.isDirectory()) walk(p);
      else if (e.name === "AndroidManifest.xml" && p.includes(`${path.sep}merged_manifest`)) out.push(p);
    }
  };
  walk(path.join(project, "app", "build"));
  return out;
}

function main(argv) {
  const found = [];
  if (argv[0] === "--merged") {
    const files = mergedManifests(argv[1] || ".");
    if (files.length === 0) {
      console.error(`check-exports: no merged manifest under ${argv[1]}/app/build; build first`);
      return 1;
    }
    for (const f of files) for (const p of problems(fs.readFileSync(f, "utf8"), { merged: true })) found.push(`${f}: ${p}`);
  } else if (argv.length === 1) {
    for (const p of problems(fs.readFileSync(argv[0], "utf8"))) found.push(`${argv[0]}: ${p}`);
  } else {
    console.error("usage: check-exports.mjs <AndroidManifest.xml> | --merged <android dir>");
    return 2;
  }
  for (const p of found) console.error(`check-exports: ${p}`);
  if (found.length === 0) console.log("check-exports: ok (only MainActivity exported; no permission of Concord's own)");
  return found.length ? 1 : 0;
}

if (process.argv[1] && fileURLToPath(import.meta.url) === path.resolve(process.argv[1])) {
  process.exit(main(process.argv.slice(2)));
}
