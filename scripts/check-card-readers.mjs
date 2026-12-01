#!/usr/bin/env node
// Who may read Concord's cards (jaybos CONTRACTS.md §1) is a list of signing
// certificates: @array/card_readers, which also feeds the READ_CARDS
// permission's knownCerts. The shared Android debug key proves nothing (eight
// of the owner's apps carry it), so it may appear only in a debug build.
// This fails when any resource outside src/debug names it, when src/main's list
// is empty, or (with --merged) when a release build's merged resources do.
// The same holds for @array/dm_clients, who may bind DmService and read the
// owner's direct messages (DM-SLICE §2): a list of its own, behind DM_CLIENT,
// so a card reader never gets words.
//
//   node scripts/check-card-readers.mjs <android app dir>
//   node scripts/check-card-readers.mjs --merged <android app dir>
import fs from "node:fs";
import path from "node:path";

export const DEBUG_CERT = "5a6ef046fc93fe8d30b032a80188a5455556b3e6ae2d229adca9d5a6fdee8cb8";

function* files(dir) {
  if (!fs.existsSync(dir)) return;
  for (const e of fs.readdirSync(dir, { withFileTypes: true })) {
    const p = path.join(dir, e.name);
    if (e.isDirectory()) yield* files(p);
    else if (e.name.endsWith(".xml")) yield p;
  }
}

export function problems(appDir, { merged = false } = {}) {
  const out = [];
  const src = path.join(appDir, "src");
  for (const f of files(src)) {
    const rel = path.relative(src, f);
    if (rel.split(path.sep)[0] === "debug") continue;
    if (fs.readFileSync(f, "utf8").toLowerCase().includes(DEBUG_CERT)) out.push(`the debug key is listed in src/${rel}`);
  }
  const listed = (file, name) => {
    const main = path.join(src, `main/res/values/${file}`);
    const xml = fs.existsSync(main) ? fs.readFileSync(main, "utf8").replace(/<!--[\s\S]*?-->/g, "") : "";
    const arr = (xml.match(new RegExp(`<string-array\\b[^>]*name="${name}"[^>]*>([\\s\\S]*?)</string-array>`)) || [])[1] || "";
    return /<item>\s*[0-9a-fA-F]{64}\s*<\/item>/.test(arr);
  };
  if (!listed("card_readers.xml", "card_readers")) out.push("src/main/res/values/card_readers.xml lists no reader");
  if (!listed("dm_clients.xml", "dm_clients")) out.push("src/main/res/values/dm_clients.xml lists no client");
  // The card provider and the open activity are guarded whole: android:permission covers query, observers,
  // notifyChange, insert, update and delete (review: readPermission alone left observers and writes to anyone).
  const mf = path.join(src, "main/AndroidManifest.xml");
  if (fs.existsSync(mf)) {
    const m = fs.readFileSync(mf, "utf8").replace(/<!--[\s\S]*?-->/g, "");
    for (const [tag, name, perm] of [
      ["provider", ".CardsProvider", "READ_CARDS"],
      ["activity", ".OpenConversationActivity", "OPEN_CONVERSATION"],
      ["service", ".DmService", "DM_CLIENT"],
      ["activity", ".DmGateActivity", "DM_CLIENT"],
    ]) {
      const el = (m.match(new RegExp(`<${tag}\\b[^>]*android:name="${name.replace(".", "\\.")}"[^>]*>`)) || [])[0];
      if (!el) { out.push(`the manifest has no ${name}`); continue; }
      if (!el.includes(`android:permission="app.concord.mobile.permission.${perm}"`)) out.push(`${name} is not guarded whole by ${perm} (android:permission)`);
      if (/android:(read|write)Permission=/.test(el)) out.push(`${name} has a read or write permission beside android:permission`);
    }
    // DM_CLIENT trusts its own list only: a card reader never gets words.
    const dmPerm = (m.match(/<permission\b[^>]*android:name="app\.concord\.mobile\.permission\.DM_CLIENT"[^>]*>/) || [])[0];
    if (!dmPerm) out.push("the manifest declares no DM_CLIENT permission");
    else {
      if (!dmPerm.includes('android:knownCerts="@array/dm_clients"')) out.push("DM_CLIENT does not trust @array/dm_clients");
      if (!/android:protectionLevel="signature\|knownSigner"/.test(dmPerm)) out.push("DM_CLIENT is not signature|knownSigner");
    }
    for (const p of m.match(/<permission\b[^>]*>/g) || []) {
      if (p.includes("@array/dm_clients") && !p.includes("permission.DM_CLIENT\"")) out.push("a permission other than DM_CLIENT trusts @array/dm_clients");
    }
    // The notification tap's activity is Concord's own: never exported.
    const tap = (m.match(/<activity\b[^>]*android:name="\.DmTapActivity"[^>]*>/) || [])[0];
    if (tap && !tap.includes('android:exported="false"')) out.push(".DmTapActivity is exported");
  }
  if (merged) {
    const dir = path.join(appDir, "build/intermediates");
    let seen = 0;
    for (const f of files(dir)) {
      if (!/release/i.test(f) || !/values/.test(f)) continue;
      seen++;
      if (fs.readFileSync(f, "utf8").toLowerCase().includes(DEBUG_CERT)) out.push(`a release build's resources list the debug key: ${path.relative(appDir, f)}`);
    }
    if (!seen) out.push("no merged release resources under app/build/intermediates");
  }
  return out;
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const merged = process.argv[2] === "--merged";
  const dir = process.argv[merged ? 3 : 2];
  if (!dir) {
    console.error("usage: check-card-readers.mjs [--merged] <android app dir>");
    process.exit(2);
  }
  const p = problems(dir, { merged });
  for (const x of p) console.error(`FAIL: ${x}`);
  if (p.length) process.exit(1);
  console.log("card readers: ok");
}
