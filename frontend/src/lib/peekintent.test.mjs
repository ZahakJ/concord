import assert from "node:assert/strict";
import { HoverIntent } from "./peekintent.js";

// 22. Hover intent: a sweep opens nothing, a rest opens, the card keeps it,
// leaving closes it.
function rig() {
  const log = [];
  const h = new HoverIntent({
    onOpen: (r) => log.push(`open ${r}`),
    onConnect: (r) => log.push(`connect ${r}`),
    onClose: (r) => log.push(`close ${r}`),
  });
  return { h, log };
}

// A sweep across ten rows (30 px each) in 600 ms starts nothing.
{
  const { h, log } = rig();
  for (let t = 0; t <= 600; t += 10) h.move(`row${Math.floor(t / 60)}`, 100, t / 2, t);
  h.leave(610);
  for (let t = 610; t < 2000; t += 50) h.tick(t);
  assert.deepEqual(log, [], "a sweep opened something");
}

// A slow drift through one row (fast for its last 100 ms) does not open.
{
  const { h, log } = rig();
  for (let t = 0; t <= 400; t += 10) h.move("r", 100 + (t > 300 ? (t - 300) * 3 : 0), 10, t);
  assert.deepEqual(log, [], "a pointer still moving fast opened the card");
}

// Resting 350 ms opens; the connection follows 100 ms later.
{
  const { h, log } = rig();
  h.move("r", 100, 10, 0);
  h.move("r", 101, 10, 20);
  h.tick(340);
  assert.deepEqual(log, []);
  h.tick(350);
  assert.deepEqual(log, ["open r"]);
  h.tick(440);
  assert.deepEqual(log, ["open r"], "the connection waits for the card");
  h.tick(450);
  assert.deepEqual(log, ["open r", "connect r"]);

  // Row -> card within 200 ms stays open.
  h.move(null, 260, 10, 500); // the gap between them
  h.tick(650);
  h.move("card", 300, 10, 680);
  h.tick(1000);
  assert.deepEqual(log, ["open r", "connect r"], "crossing to the card closed it");

  // Leaving both closes it, once the 200 ms allowance has passed.
  h.leave(1100);
  h.tick(1299);
  assert.equal(log.length, 2);
  h.tick(1300);
  assert.deepEqual(log, ["open r", "connect r", "close r"]);
}

// Another row closes the first before the second can open.
{
  const { h, log } = rig();
  h.move("a", 0, 0, 0);
  h.tick(350);
  h.tick(450);
  h.move("b", 0, 30, 500);
  assert.deepEqual(log, ["open a", "connect a", "close a"]);
  h.tick(849);
  assert.equal(log.length, 3);
  h.tick(850);
  assert.deepEqual(log.slice(3), ["open b"]);
}

// A drag or a menu cancels; the keyboard opens at once.
{
  const { h, log } = rig();
  h.move("a", 0, 0, 0);
  h.tick(350);
  h.tick(450);
  h.cancel();
  assert.deepEqual(log, ["open a", "connect a", "close a"]);
  h.openNow("k", 1000);
  h.tick(1100);
  assert.deepEqual(log.slice(3), ["open k", "connect k"]);
}
console.log("peekintent: ok");
