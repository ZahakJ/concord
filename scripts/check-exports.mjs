#!/usr/bin/env node
// What other apps can reach in Concord's Android app: MainActivity (the
// launcher entry, the share targets and the concord:// links) and nothing
// else. This check fails when the manifest exports any other component,
// declares a permission of its own, or trusts another app's signing key
// (android:knownCerts).
//
//   node scripts/check-exports.mjs <AndroidManifest.xml>
//
// A component with an intent filter and no android:exported is exported on old
// Android, so it counts unless it says exported="false".
import fs from "node:fs";
import { fileURLToPath } from "node:url";

const KINDS = ["activity", "activity-alias", "service", "receiver", "provider"];
export const ALLOWED = [".MainActivity"];

function attr(tag, name) {
  const m = tag.match(new RegExp(`\\bandroid:${name}\\s*=\\s*"([^"]*)"`));
  return m ? m[1] : null;
}

export function problems(xml) {
  const body = xml.replace(/<!--[\s\S]*?-->/g, "");
  const out = [];
  for (const kind of KINDS) {
    const re = new RegExp(`<${kind}\\b([^>]*?)(/>|>([\\s\\S]*?)</${kind}>)`, "g");
    for (const m of body.matchAll(re)) {
      const tag = m[1];
      const inner = m[3] || "";
      const name = attr(tag, "name") || "(unnamed)";
      const exported = attr(tag, "exported");
      const open = exported === "true" || (exported === null && /<intent-filter\b/.test(inner));
      if (open && !ALLOWED.includes(name)) out.push(`${kind} ${name} is exported`);
    }
  }
  for (const m of body.matchAll(/<permission\b[^>]*>/g)) out.push(`declares a permission: ${attr(m[0], "name") || "(unnamed)"}`);
  if (/\bandroid:knownCerts\s*=/.test(body)) out.push("trusts another app's key (android:knownCerts)");
  return out;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const file = process.argv[2];
  if (!file) {
    console.error("usage: check-exports.mjs <AndroidManifest.xml>");
    process.exit(2);
  }
  const p = problems(fs.readFileSync(file, "utf8"));
  if (p.length) {
    for (const x of p) console.error(`check-exports: ${x}`);
    process.exit(1);
  }
  console.log("check-exports: only MainActivity is exported; no permissions of its own");
}
