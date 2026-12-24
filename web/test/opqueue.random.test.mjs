import test from "node:test";
import assert from "node:assert/strict";
import { createWriter } from "../assets/js/opqueue.js";
import { chain } from "./chains.mjs";

// Chains of edits, row changes, YAML saves, secrets, "Apply again" and another tab, with answers that are fine, busy, refused,
// lost or late (chains.mjs). The seeds are fixed: a chain that fails here fails again. To look at one, give chain() a log.
const run = async (from, count, make, length) => {
  const bad = [];
  for (let seed = from; seed < from + count; seed++) {
    const wrong = await chain(seed, make, length);
    if (wrong.length) bad.push(seed + ": " + wrong[0]);
  }
  return bad;
};

test("random chains: everything that was typed is in the draft where it was typed for, or waits, or was named, and nothing goes twice", async () => {
  assert.deepEqual(await run(1, 200, createWriter, 30), []);
  assert.deepEqual(await run(5001, 100, createWriter, 60), []);
});

test("random chains find a queue that does not look at the place of a change", async () => {
  const blind = (d) =>
    createWriter({
      ...d,
      view() {
        const v = d.view();
        return { ...v, file: null, steps: v.steps.map((s) => ({ ...s, file: null })) };
      },
    });
  assert.notDeepEqual(await run(1, 60, blind, 30), []);
});
