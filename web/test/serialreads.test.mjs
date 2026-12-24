import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { serialReads } from "../assets/js/serialreads.js";

test("a read asked for while one is out resolves after the follow-up read, and one follow-up serves every asker", async () => {
  const outs = [];
  const load = serialReads(() => new Promise((resolve) => outs.push(resolve)));
  const first = load();
  assert.equal(load.busy(), true);
  const second = load();
  const third = load();
  assert.equal(outs.length, 1, "one read at a time");
  let secondDone = false;
  second.then(() => {
    secondDone = true;
  });
  outs[0]("stale");
  assert.equal(await first, "stale");
  await new Promise((r) => setImmediate(r));
  assert.equal(outs.length, 2, "the follow-up started");
  assert.equal(secondDone, false, "the asker does not resume on the stale read");
  outs[1]("fresh");
  assert.equal(await second, "fresh");
  assert.equal(await third, "fresh");
  await new Promise((r) => setImmediate(r));
  assert.equal(outs.length, 2, "no third read");
  assert.equal(load.busy(), false);
});

// The pattern of a page that reads the config after a write: a late answer from before the write is not its last word.
test("a page that reads through serialReads ends on the answer that was asked for last, whichever answer comes last", async () => {
  const outs = [];
  const read = serialReads(() => new Promise((resolve) => outs.push(resolve)));
  let config = null;
  const load = async () => {
    config = await read();
  };
  const before = load(); // asked before the Apply
  const after = load(); // asked after it
  outs[0]({ rev: "old" }); // the answer held across the Apply comes late
  await before;
  await new Promise((r) => setImmediate(r));
  outs[1]({ rev: "applied" });
  await after;
  assert.deepEqual(config, { rev: "applied" });
  // Without it the same two reads end on whichever answer comes last.
  const bare = [];
  let last = null;
  const plain = async () => {
    last = await new Promise((resolve) => bare.push(resolve));
  };
  const p1 = plain();
  const p2 = plain();
  bare[1]({ rev: "applied" });
  await p2;
  bare[0]({ rev: "old" });
  await p1;
  assert.deepEqual(last, { rev: "old" }, "this is the fault serialReads removes");
});

test("the pages that read the config through a write read it with serialReads, not with a bare await", () => {
  const text = (name) => readFileSync(new URL("../assets/js/" + name, import.meta.url), "utf8");
  for (const page of ["pipeline.js", "replay.js"]) {
    const src = text(page);
    assert.match(src, /serialReads\(\(\) => api\.config\(\)\)/, page + " reads through serialReads");
    assert.doesNotMatch(src.replace(/serialReads\([^\n]*\)/g, ""), /=\s*await api\.config\(\)/, page + " has no bare read of the config");
  }
  assert.match(text("settings.js"), /const load = serialReads\(/, "settings.js reads through it too (its read() is the one that calls the program)");
});
