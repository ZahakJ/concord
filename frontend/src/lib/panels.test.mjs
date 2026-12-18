// panels.test.mjs — the status panel card's pure half: grouping, release
// order, ETA wording, string cleaning, links and the anchor test.
import assert from "node:assert/strict";
import { groupItems, statusCounts, compareRelease, formatEta, cleanText, panelLink, isPanelAnchor, PANEL_MARKER, ago, mayCreatePanel, mayPinPanel, requestFirstItem, takeFirstItem, onFirstItem, linkedPictures, shippedLine, countsTitle, MAX_LINK_PICTURES } from "./panels.js";

const it = (t, st, extra = {}) => ({ author: extra.author || "A", slot: extra.slot || 16, item: { t, st, ...extra.item } });

// Release order: as versions, numbers numerically, empty last.
const rels = ["0.71", "", "0.70.x", "0.9", "0.70.2", "1.0", "0.70"];
assert.deepEqual([...rels].sort(compareRelease), ["0.9", "0.70", "0.70.2", "0.70.x", "0.71", "1.0", ""]);

// Grouping by status: the four in order, then Other; empty groups dropped;
// within a group by ord, then author, then slot.
const items = [
  it("b", "building", { item: { ord: 2 } }),
  it("a", "building", { item: { ord: 1 } }),
  it("s", "shipped"),
  it("z", "blocked"),
  it("q", "asked"),
  it("hidden", "asked", { item: { x: true } }),
  it("tie2", "review", { author: "B", slot: 16 }),
  it("tie1", "review", { author: "A", slot: 17 }),
];
const g = groupItems(items, "status");
assert.deepEqual(g.map((x) => x.key), ["asked", "building", "review", "shipped", "other"]);
assert.deepEqual(g[1].rows.map((r) => r.item.t), ["a", "b"]);
assert.deepEqual(g[2].rows.map((r) => r.item.t), ["tie1", "tie2"]);
assert.equal(g[0].rows.length, 1, "archived items are hidden");
assert.equal(groupItems(items, "status", true)[0].rows.length, 2, "and shown on request");
assert.equal(g[4].label, "Other");
assert.ok(g[3].done && !g[1].done);

// Grouping by release: version order, Unscheduled last; a release all
// shipped is done.
const byRel = groupItems(
  [it("x", "shipped", { item: { rel: "0.70" } }), it("y", "building", { item: { rel: "0.71" } }), it("w", "asked"), it("v", "shipped", { item: { rel: "0.70" } })],
  "release",
);
assert.deepEqual(byRel.map((x) => x.label), ["0.70", "0.71", "Unscheduled"]);
assert.ok(byRel[0].done && !byRel[1].done);

// Counts leave archived items out.
assert.deepEqual(statusCounts(items), { asked: 1, building: 2, review: 2, shipped: 1, other: 1, total: 7 });

// ETA wording.
const now = new Date(2026, 11, 15, 14, 0);
assert.deepEqual(formatEta("2026-12-15", "building", now), { text: "today", late: false });
assert.deepEqual(formatEta("2026-12-18", "building", now), { text: "3d", late: false });
assert.deepEqual(formatEta("2026-12-25", "building", now), { text: "Dec 25", late: false });
assert.deepEqual(formatEta("2026-12-10", "building", now), { text: "Dec 10", late: true });
assert.deepEqual(formatEta("2026-12-10", "shipped", now), { text: "Dec 10", late: false });
assert.deepEqual(formatEta("2027-01-02", "asked", now), { text: "Jan 2 ’27", late: false });
assert.deepEqual(formatEta("soon", "asked", now), { text: "", late: false });

// Cleaning: bidi overrides, zero-width and controls go; the cap holds.
assert.equal(cleanText("a‮b​c\u0007 "), "abc");
assert.equal(cleanText("x".repeat(130)).length, 120);
assert.equal(cleanText(7), "");

// Links: a message link or https, nothing else.
assert.deepEqual(panelLink("concord://msg/abc123/def456"), { kind: "msg", channelId: "abc123", messageId: "def456" });
assert.deepEqual(panelLink("https://example.org/x"), { kind: "url", href: "https://example.org/x" });
assert.equal(panelLink("javascript:alert(1)"), null);
assert.equal(panelLink("http://example.org"), null);
assert.equal(panelLink('https://e.org/"onmouseover=x'), null);
assert.equal(panelLink("https://" + "a".repeat(300)), null);

// The anchor test.
assert.ok(isPanelAnchor({ content: "Panel: P.\n" + PANEL_MARKER, kind: "" }));
assert.ok(!isPanelAnchor({ content: "Panel: P.\n" + PANEL_MARKER, kind: "system" }));
assert.ok(!isPanelAnchor({ content: PANEL_MARKER + " trailing", kind: "" }));
assert.ok(!isPanelAnchor({ content: "Panel\n" + PANEL_MARKER, deleted: true }));

assert.equal(ago(1000, 1000 + 59_000), "now");
assert.equal(ago(0, 3 * 3600_000), "3h");
assert.equal(ago(5000, 0), "now");

// Who is offered "New panel": the posting rule, never a bot.
const G = { id: "g", myPerms: 0 };
const C = { id: "c", type: "text" };
assert.equal(mayCreatePanel({ guild: G, channel: C }), true);
assert.equal(mayCreatePanel({ guild: G, channel: C, bot: true }), false);
assert.equal(mayCreatePanel({ guild: null, channel: C }), false);
assert.equal(mayCreatePanel({ guild: { ...G, evicted: "banned" }, channel: C }), false);
assert.equal(mayCreatePanel({ guild: G, channel: { ...C, readOnly: true } }), false);
assert.equal(mayCreatePanel({ guild: G, channel: { ...C, type: "forum" } }), false);
assert.equal(mayCreatePanel({ guild: G, channel: { ...C, type: "voice" } }), false);
assert.equal(mayCreatePanel({ guild: G, channel: { ...C, parent: "f", locked: true } }), false);
assert.equal(mayCreatePanel({ guild: G, channel: { ...C, parent: "f" } }), true);
assert.equal(mayCreatePanel({ guild: { ...G, myMutedUntil: 2000 }, channel: C, now: 1000 }), false);
assert.equal(mayCreatePanel({ guild: { ...G, myMutedUntil: 900 }, channel: C, now: 1000 }), true);
assert.equal(mayCreatePanel({ guild: G, channel: { ...C, type: "announcement" } }), false);
assert.equal(mayCreatePanel({ guild: { ...G, myPerms: 2 }, channel: { ...C, type: "announcement" } }), true);
assert.equal(mayCreatePanel({ guild: { ...G, isOwner: true }, channel: { ...C, type: "announcement" } }), true);
assert.equal(mayCreatePanel({ guild: G, channel: C, mirrorNote: "Mirrored" }), false);
assert.equal(mayPinPanel({ myPerms: 0 }), false);
assert.equal(mayPinPanel({ myPerms: 2 }), true);
assert.equal(mayPinPanel({ kind: "dm" }), true);
assert.equal(mayPinPanel(null), false);

// The first-item hand-off goes to the card in the right place, once.
requestFirstItem("p1", true);
assert.equal(takeFirstItem("p2", false), false);
assert.equal(takeFirstItem("p1", true), false, "a pinned panel's inline row does not take it");
assert.equal(takeFirstItem("p1", false), true);
assert.equal(takeFirstItem("p1", false), false, "taken once");
let heard = "";
const offFirst = onFirstItem((id) => (heard = id));
requestFirstItem("p3", false);
offFirst();
assert.equal(heard, "p3", "a card already loaded hears the hand-off");
assert.equal(takeFirstItem("p3", true), true);

// The pictures behind a row's message link, and the quiet cases.
{
  const imgs = [{ blobId: "a" }, { blobId: "b" }, { blobId: "c" }];
  const ok = linkedPictures({ known: true, found: true, msg: { id: "m" }, images: imgs });
  assert.equal(ok.state, "pictures");
  assert.deepEqual(ok.images.map((t) => t.blobId), ["a", "b"], "the first two");
  assert.equal(ok.images.length, MAX_LINK_PICTURES);
  assert.equal(ok.more, 1);
  assert.equal(linkedPictures({ known: true, found: true, msg: { id: "m" }, images: [] }).state, "none");
  assert.equal(linkedPictures({ known: true, found: true, msg: { id: "m" }, images: [] }).note, "", "a message with no pictures says nothing");
  assert.equal(linkedPictures({ known: false, found: false }).state, "noaccess");
  assert.equal(linkedPictures({ known: true, found: false }).state, "missing");
  assert.equal(linkedPictures({ known: true, found: true, msg: { id: "m", deleted: true }, images: imgs }).state, "deleted");
  assert.deepEqual(linkedPictures({ known: true, found: true, msg: { id: "m", deleted: true }, images: imgs }).images, [], "a deleted message shows no pictures");
  for (const st of ["noaccess", "missing", "deleted"]) {
    const r = linkedPictures({ known: st !== "noaccess", found: st === "deleted", msg: st === "deleted" ? { deleted: true } : null });
    assert.equal(r.state, st);
    assert.ok(r.note && !/error|fail/i.test(r.note), "a quiet sentence, not an error");
  }
}

// The header's summary in words.
assert.equal(shippedLine({ total: 0 }), "", "an empty panel leaves it to the body");
assert.equal(shippedLine({ total: 8, shipped: 2 }), "2 of 8 shipped");
assert.equal(shippedLine({ total: 3 }), "0 of 3 shipped");
assert.equal(countsTitle({ asked: 3, building: 2, review: 0, shipped: 2, other: 1, total: 8 }), "3 asked · 2 building · 2 shipped · 1 other");
assert.equal(countsTitle(null), "");

console.log("panels: ok");
