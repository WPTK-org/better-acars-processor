import test from "node:test";
import assert from "node:assert/strict";
import { createLoader } from "../assets/js/messagesload.js";

// Made-up rows in the shape the page keeps: id, number n and an outcome.
const row = (n) => ({ id: "m" + n, n, needsAttention: false });
const view = (ns, total) => ({ kept: ns.length, keptAttention: 0, attentionCap: 100, total, since: null, rows: ns.map(row).sort((a, b) => b.n - a.n) });
const rec = (n) => ({ id: "m" + n });

// A loader whose answers the test releases by hand, and which records what the page was told.
function setup() {
  const answers = [];
  const log = [];
  const l = createLoader({
    fetchView: () => new Promise((resolve, reject) => answers.push({ resolve, reject })),
    toRow: (r) => row(Number(r.id.slice(1))),
    start: () => {
      log.push("start");
      return () => log.push("end");
    },
    onLoaded: () => log.push("loaded"),
    onUpdate: (r) => log.push("update " + r.id),
    onFailed: (err, kept) => log.push("failed " + err.message + " " + kept),
  });
  return { l, answers, log, ids: () => l.view.rows.map((r) => r.id) };
}
const tick = () => new Promise((r) => setImmediate(r));

test("a record that arrives during the first load waits, then is in the list once and counted once", async () => {
  const { l, answers, log, ids } = setup();
  const p = l.load();
  l.push(rec(6)); // newer than the answer
  l.push(rec(5)); // already in the answer
  answers[0].resolve(view([3, 4, 5], 5));
  await p;
  assert.deepEqual(ids(), ["m6", "m5", "m4", "m3"]);
  assert.equal(l.view.total, 6);
  assert.equal(l.loaded, true);
  assert.deepEqual(log, ["start", "end", "loaded"]); // no update during the load: onLoaded draws everything
});

test("a record before the first load is finished is not an update", () => {
  const { l, log } = setup();
  l.push(rec(1));
  assert.deepEqual(log, []);
  assert.equal(l.loaded, false);
});

test("after the first load a record is applied at once, and a repeat of it changes nothing", async () => {
  const { l, answers, log, ids } = setup();
  const p = l.load();
  answers[0].resolve(view([1, 2], 2));
  await p;
  log.length = 0;
  l.push(rec(3));
  l.push(rec(3));
  l.push(rec(2));
  assert.deepEqual(ids(), ["m3", "m2", "m1"]);
  assert.equal(l.view.total, 3);
  assert.deepEqual(log, ["update m3", "update m3", "update m2"]);
});

test("records during a resync wait for it, and the new answer is not counted twice", async () => {
  const { l, answers, log, ids } = setup();
  let p = l.load();
  answers[0].resolve(view([1, 2], 2));
  await p;
  log.length = 0;
  p = l.load();
  l.push(rec(4)); // in the answer below
  l.push(rec(5)); // newer than it
  assert.deepEqual(ids(), ["m2", "m1"]); // the page keeps what it shows while the answer is on its way
  answers[1].resolve(view([1, 2, 3, 4], 4));
  await p;
  assert.deepEqual(ids(), ["m5", "m4", "m3", "m2", "m1"]);
  assert.equal(l.view.total, 5);
  assert.deepEqual(log, ["start", "end", "loaded"]);
});

test("two loads answered out of order: the older answer is dropped", async () => {
  const { l, answers, log, ids } = setup();
  let p = l.load();
  answers[0].resolve(view([1], 1));
  await p;
  log.length = 0;
  const older = l.load();
  const newer = l.load();
  answers[2].resolve(view([1, 2, 3], 3)); // the newer load is answered first
  await newer;
  answers[1].resolve(view([1], 1)); // the older answer comes late
  await older;
  assert.deepEqual(ids(), ["m3", "m2", "m1"]);
  assert.equal(l.view.total, 3);
  assert.equal(log.filter((x) => x === "loaded").length, 1);
});

test("a late failure of an older load does not show an error over a newer answer", async () => {
  const { l, answers, log } = setup();
  const older = l.load();
  const newer = l.load();
  answers[1].resolve(view([1], 1));
  await newer;
  answers[0].reject(new Error("late"));
  await older;
  assert.equal(log.some((x) => x.startsWith("failed")), false);
});

test("a failed first load reports that nothing was shown; a failed resync keeps the list and applies what waited", async () => {
  const { l, answers, log, ids } = setup();
  let p = l.load();
  answers[0].reject(new Error("down"));
  await p;
  assert.deepEqual(log, ["start", "failed down false", "end"]);
  p = l.load();
  answers[1].resolve(view([1, 2], 2));
  await p;
  log.length = 0;
  p = l.load();
  l.push(rec(3));
  answers[2].reject(new Error("again"));
  await p;
  assert.deepEqual(ids(), ["m3", "m2", "m1"]);
  assert.deepEqual(log, ["start", "update m3", "failed again true", "end"]);
});

test("what waited for a load is not lost when a newer load, begun meanwhile, fails", async () => {
  const { l, answers, ids } = setup();
  const first = l.load();
  answers[0].resolve(view([1], 1));
  await first;
  const older = l.load();
  l.push(rec(2));
  const newer = l.load();
  l.push(rec(3));
  answers[1].resolve(view([1, 2], 2)); // an older answer is not taken
  await older;
  answers[2].reject(new Error("down"));
  await newer;
  assert.deepEqual(ids(), ["m3", "m2", "m1"]);
});

test("an answer of 401 reports nothing; the sign-in page takes over", async () => {
  const { l, answers, log } = setup();
  const p = l.load();
  answers[0].reject(Object.assign(new Error("no"), { status: 401 }));
  await p;
  assert.equal(log.some((x) => x.startsWith("failed")), false);
});

test("afterLoad runs before the page is told, and a newer load that began meanwhile wins", async () => {
  const answers = [];
  const log = [];
  let release;
  const l = createLoader({
    fetchView: () => new Promise((resolve) => answers.push(resolve)),
    toRow: (r) => row(Number(r.id.slice(1))),
    afterLoad: (v) => {
      log.push("after " + v.total);
      return new Promise((resolve) => (release = resolve));
    },
    onLoaded: () => log.push("loaded " + l.view.total),
    onUpdate: () => {},
    onFailed: () => {},
  });
  const first = l.load();
  answers[0](view([1], 1));
  await tick();
  const second = l.load();
  release();
  await first; // dropped: it is no longer the newest
  answers[1](view([1, 2], 2));
  await tick();
  release();
  await second;
  assert.deepEqual(log, ["after 1", "after 2", "loaded 2"]);
});
