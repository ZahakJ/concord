import assert from "node:assert/strict";
import { plainSnippet } from "./snippet.js";
import { FALLBACK_LINE } from "./largefile.js";

// A large file's message: its v2 token, then the line for older builds. The
// preview is a paperclip and the caption, never that line.
const tok = `[file](concord://file/v2/${"a".repeat(64)}/${"A".repeat(43)}/104857600/${"b".repeat(64)}/dmlkZW8vbXA0/ZmlsbS5tcDQ/)`;
assert.equal(plainSnippet(`${tok}\n${FALLBACK_LINE}`), "File");
assert.equal(plainSnippet(`${tok}\n${FALLBACK_LINE}\nfrom the trip`), "File: from the trip");
console.log("snippet_large: ok");
