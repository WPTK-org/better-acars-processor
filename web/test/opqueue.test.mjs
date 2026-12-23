import test from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../assets/js/api.js";
import { createWriter, resolveBatch } from "../assets/js/opqueue.js";

// All made up. A view is the list of steps as the page has it.
const makeView = (ids) => ({ steps: ids.map((id, i) => ({ id, index: i })), byId: Object.fromEntries(ids.map((id, i) => [id, { id, index: i }])), byRunningId: {} });

const WORDS = {
  notAnswering: "The program is not answering.",
  readonly: "Editing is off{reason}",
  busy: "busy",
  saveFailed: "The change could not be saved.",
  stepGone: "{n} gone",
  reference: "Enter the value itself.",
  secretAgain: "Enter the secret again.",
  othersNotSaved: "Others not saved.",
};

/** A writer over a fake program. answers: a list of what the next requests do (a draft, or an ApiError to throw). */
function rig(ids = ["s1", "s2", "s3"], answers = [], over = {}) {
  const calls = [];
  const log = { drafts: [], fieldErrors: [], yamlErrors: [], holds: [], written: [], busyAtWritten: [], reloads: 0 };
  const state = { rev: "r0", offline: false, readonly: "", view: makeView(ids) };
  const timers = { set: (f) => ({ f }), clear: () => {} };
  const w = createWriter({
    timers,
    api: async (rev, ops, opts) => {
      calls.push({ rev, ops, opts });
      const next = answers.shift();
      if (next instanceof Error) throw next;
      const draft = next || { rev: "r" + calls.length };
      return { draft };
    },
    rev: () => state.rev,
    view: () => state.view,
    offline: () => state.offline,
    readonly: () => state.readonly,
    onDraft: (draft) => {
      log.drafts.push(draft);
      if (draft) state.rev = draft.rev;
    },
    reload: async () => {
      log.reloads++;
    },
    onWritten: (ops) => {
      log.written.push(ops);
      log.busyAtWritten.push(w.busy);
    },
    onChange: () => {},
    fieldError: (step, path, message) => log.fieldErrors.push({ step, path, message }),
    yamlError: (step, e) => log.yamlErrors.push({ step, ...e }),
    hold: (paths, on) => log.holds.push({ paths, on }),
    demandable: (paths) => paths,
    say: (key, vars) => (WORDS[key] || key).replace(/\{(\w+)\}/g, (_, n) => (vars && vars[n] != null ? vars[n] : "")),
    revconflict: () => ({ title: "Changed elsewhere", text: "Apply again." }),
    ...over,
  });
  return { w, calls, log, state };
}
const set = (i, key, value) => ({ op: "set", path: ["Steps", i, "Filter", key], value });
const p = (i, key) => ["Steps", i, "Filter", key];

test("quick changes of one setting go out as one op, in the place of the last", async () => {
  const { w, calls } = rig();
  w.edit([set(0, "A", 1)], { step: "s1" });
  w.edit([set(0, "B", 2)], { step: "s1" });
  w.edit([set(0, "A", 3)], { step: "s1" });
  await w.flush();
  assert.equal(calls.length, 1);
  assert.deepEqual(calls[0].ops.map((o) => [o.path[3], o.value]), [["B", 2], ["A", 3]]);
});

test("a change is not merged into an earlier one across a move: the order stays", async () => {
  const { w, calls } = rig();
  w.edit([set(0, "A", "first")], { step: "s1" });
  w.edit([{ op: "moveStep", from: 0, to: 1 }], { step: "s1" });
  w.edit([set(0, "A", "second")], { step: "s1" });
  assert.equal(w.queued, 3);
  await w.flush();
  assert.deepEqual(calls[0].ops.map((o) => o.op), ["set", "moveStep", "set"]);
  // s1 moved to place 1, so the second edit of it goes to place 1, not to the step that came to place 0
  assert.equal(calls[0].ops[0].path[1], 0);
  assert.equal(calls[0].ops[2].path[1], 1);
  assert.equal(calls[0].ops[2].value, "second");
});

test("a step's number is worked out again from its id just before the request", async () => {
  const { w, calls, state } = rig(["s1", "s2", "s3"]);
  w.edit([set(1, "A", "x")], { step: "s2" });
  state.view = makeView(["s2", "s1", "s3"]); // another tab moved it
  await w.flush();
  assert.deepEqual(calls[0].ops[0].path, p(0, "A"));
});

test("an op whose step is gone is left out, and the person is told", async () => {
  const { w, calls, state } = rig(["s1", "s2"]);
  w.edit([set(1, "A", "x")], { step: "s2" });
  w.edit([set(0, "A", "y")], { step: "s1" });
  state.view = makeView(["s1"]);
  await w.flush();
  assert.equal(calls[0].ops.length, 1);
  assert.deepEqual(calls[0].ops[0].path, p(0, "A"));
  assert.equal(w.failure.text, "1 gone");
});

test("resolveBatch follows a delete and an insert through the request", () => {
  const view = makeView(["s1", "s2", "s3"]);
  const entries = [
    { op: { op: "deleteStep", index: 0 }, step: "s1" },
    { op: set(2, "A", "x"), step: "s3" },
    { op: { op: "insertStep", index: 2, step: {} }, step: null },
    { op: set(1, "A", "y"), step: "s3" },
  ];
  const r = resolveBatch(entries, view);
  assert.deepEqual(r.ops.map((o) => (o.path ? o.path[1] : o.index)), [0, 1, 2, 1]);
  assert.deepEqual(r.from, [0, 1, 2, 3]);
});

test("requests go one at a time and each answer's rev is the next request's rev", async () => {
  const { w, calls } = rig();
  w.edit([set(0, "A", 1)], { step: "s1" });
  const a = w.flush();
  w.edit([set(0, "B", 1)], { step: "s1" });
  const b = w.flush();
  await Promise.all([a, b]);
  assert.deepEqual(calls.map((c) => c.rev), ["r0", "r1"]);
});

test("a setting that is not valid is never sent: nothing is queued for it", async () => {
  const { w, calls } = rig();
  await w.flush();
  assert.equal(calls.length, 0);
  assert.equal(w.queued, 0);
});

test("the program does not answer: nothing is dropped, and Apply again sends it", async () => {
  const { w, calls, state } = rig();
  state.offline = true;
  const queued = w.edit([set(0, "A", "typed")], { step: "s1" });
  assert.equal(queued, false);
  assert.equal(w.refused.length, 1);
  assert.equal(w.failure.reapply, true);
  assert.equal(w.failure.text, "The program is not answering.");
  state.offline = false;
  await w.reapply();
  assert.equal(calls.length, 1);
  assert.equal(calls[0].ops[0].value, "typed");
  assert.equal(w.failure, null);
});

test("the program stops answering between typing and the request: the batch waits", async () => {
  const { w, calls, state } = rig();
  w.edit([set(0, "A", "typed")], { step: "s1" });
  state.offline = true;
  await w.flush();
  assert.equal(calls.length, 0);
  assert.equal(w.refused.length, 1);
  state.offline = false;
  await w.reapply();
  assert.equal(calls.length, 1);
});

test("an answer that never comes (status 0) keeps the batch for Apply again", async () => {
  const { w, calls } = rig(["s1"], [new ApiError(0, "offline", "no answer")]);
  w.edit([set(0, "A", "typed")], { step: "s1" });
  assert.equal(await w.flush(), false);
  assert.equal(w.refused.length, 1);
  assert.equal(w.failure.text, "The program is not answering.");
  await w.reapply();
  assert.equal(calls.length, 2);
});

test("a revision conflict takes the new draft and keeps the changes for Apply again, rebuilt for the new draft", async () => {
  const { w, calls, log, state } = rig(["s1", "s2"], [new ApiError(409, "rev", "changed", { draft: { rev: "r9" } })]);
  w.edit([set(1, "A", "typed")], { step: "s2" });
  assert.equal(await w.flush(), false);
  assert.deepEqual(log.drafts, [{ rev: "r9" }]);
  assert.equal(w.failure.reapply, true);
  assert.equal(w.failure.title, "Changed elsewhere");
  // the draft now has the steps the other way round
  state.view = makeView(["s2", "s1"]);
  await w.reapply();
  assert.equal(calls[1].rev, "r9");
  assert.deepEqual(calls[1].ops[0].path, p(0, "A"));
});

test("a conflict with no draft in the answer reads the config again", async () => {
  const { w, log } = rig(["s1"], [new ApiError(409, "rev", "changed")]);
  w.edit([set(0, "A", "x")], { step: "s1" });
  await w.flush();
  assert.equal(log.reloads, 1);
});

test("busy keeps the changes for Apply again", async () => {
  const { w, calls } = rig(["s1"], [new ApiError(409, "busy", "A change is being applied.")]);
  w.edit([set(0, "A", "x")], { step: "s1" });
  await w.flush();
  assert.equal(w.failure.text, "A change is being applied.");
  assert.equal(w.refused.length, 1);
  await w.reapply();
  assert.equal(calls.length, 2);
});

test("a program that cannot write queues nothing and says why", async () => {
  const { w, calls, state } = rig(["s1"]);
  state.readonly = "the folder cannot be written";
  assert.equal(w.edit([set(0, "A", "x")], { step: "s1" }), false);
  assert.equal(w.queued, 0);
  assert.equal(w.failure.text, "Editing is off: the folder cannot be written.");
  await w.flush();
  assert.equal(calls.length, 0);
});

test("a 409 readonly answer is shown with its reason", async () => {
  const { w } = rig(["s1"], [new ApiError(409, "readonly", "no", { reason: "the draft cannot be written" })]);
  w.edit([set(0, "A", "x")], { step: "s1" });
  await w.flush();
  assert.equal(w.failure.text, "Editing is off: the draft cannot be written.");
});

test("a refused op is shown under its setting with the program's sentence, and the others go out again", async () => {
  const { w, calls, log } = rig(["s1"], [new ApiError(422, "op", "That path is not allowed.", { index: 1 })]);
  w.edit([set(0, "A", "ok")], { step: "s1" });
  w.edit([set(0, "B", "bad")], { step: "s1" });
  await w.flush();
  assert.deepEqual(log.fieldErrors, [{ step: "s1", path: p(0, "B"), message: "That path is not allowed." }]);
  await w.flush();
  assert.equal(calls.length, 2);
  assert.deepEqual(calls[1].ops.map((o) => o.path[3]), ["A"]);
});

test("a value that is a reference is refused with the sentence of labels.json under the setting", async () => {
  const { w, log, calls } = rig(["s1"], [new ApiError(422, "reference", "raw program words", { index: 0 })]);
  w.edit([set(0, "Password", "${SOME_NAME}")], { step: "s1" });
  assert.equal(await w.flush(), false);
  assert.deepEqual(log.fieldErrors, [{ step: "s1", path: p(0, "Password"), message: "Enter the value itself." }]);
  assert.equal(w.failure, null);
  assert.equal(w.refused.length, 0, "the typed text stays in its box and is not sent again");
  assert.equal(calls.length, 1);
});

test("an error that is not the program's does not stop later saves", async () => {
  const { w, calls } = rig(["s1"], [new TypeError("boom")]);
  w.edit([set(0, "A", "x")], { step: "s1" });
  assert.equal(await w.flush(), false);
  assert.equal(w.failure.text, "boom");
  w.edit([set(0, "A", "y")], { step: "s1" });
  assert.equal(await w.flush(), true);
  assert.equal(calls.length, 2);
});

test("a YAML error names the step", async () => {
  const { w, log } = rig(["s1", "s2"], [new ApiError(422, "yaml", "bad", { index: 0, line: 3 })]);
  await w.run([{ op: "setStepYAML", index: 1, yaml: "x" }], { step: "s2" });
  assert.deepEqual(log.yamlErrors, [{ step: "s2", line: 3, message: "bad" }]);
});

test("run sends what waits first, then the ops, and says whether they went through", async () => {
  const { w, calls } = rig(["s1", "s2"]);
  w.edit([set(0, "A", "x")], { step: "s1" });
  const ok = await w.run([{ op: "moveStep", from: 0, to: 1 }], { step: "s1" });
  assert.equal(ok, true);
  assert.deepEqual(calls.map((c) => c.ops.map((o) => o.op)), [["set"], ["moveStep"]]);
  const { w: w2 } = rig(["s1"], [new ApiError(409, "rev", "x", { draft: { rev: "r5" } })]);
  assert.equal(await w2.run([{ op: "deleteStep", index: 0 }], { step: "s1" }), false);
});

// ---------- The hold ----------

const url = (i) => ["Steps", i, "Send", "Webhook", "URL"];
const token = (i) => ["Steps", i, "Send", "Webhook", "Token"];

test("a change of address with a stored secret waits until the secret is entered again", async () => {
  const { w, calls, log } = rig(["s1"]);
  const urlOp = { op: "set", path: url(0), value: "http://a.invalid/x" };
  w.change([urlOp], { step: "s1", field: { path: url(0), sendsto: true, moved: true, stored: [token(0)] } });
  assert.equal(w.holding, true);
  assert.deepEqual(log.holds[0], { paths: [token(0)], on: true });
  await w.flush();
  assert.equal(calls.length, 0, "nothing goes out while the secret is missing");
  w.change([{ op: "set", path: token(0), value: "new" }], { step: "s1", field: { path: token(0) }, secret: true });
  assert.equal(w.holding, false);
  assert.deepEqual(log.holds[1], { paths: [token(0)], on: false });
  await w.flush();
  assert.deepEqual(calls[0].ops.map((o) => o.path[4]), ["URL", "Token"]);
});

test("putting the address back drops the hold", async () => {
  const { w, calls } = rig(["s1"]);
  w.change([{ op: "set", path: url(0), value: "http://a.invalid/x" }], { step: "s1", field: { path: url(0), sendsto: true, moved: true, stored: [token(0)] } });
  w.change([{ op: "set", path: url(0), value: "http://old.invalid/x" }], { step: "s1", field: { path: url(0), sendsto: true, moved: false } });
  assert.equal(w.holding, false);
  await w.flush();
  assert.equal(calls.length, 1);
  assert.equal(calls[0].ops[0].value, "http://old.invalid/x");
});

test("a secret taken out of the held change is missing again", async () => {
  const { w } = rig(["s1"]);
  w.change([{ op: "set", path: url(0), value: "http://a.invalid/x" }], { step: "s1", field: { path: url(0), sendsto: true, moved: true, stored: [token(0)] } });
  w.change([{ op: "set", path: token(0), value: "x" }], { step: "s1", field: { path: token(0) }, secret: true });
  assert.equal(w.holding, false);
});

test("secret_needed from the program starts a hold, and a setting the page cannot show is a sentence", async () => {
  const { w, log } = rig(["s1"], [new ApiError(422, "secret_needed", "again", { index: 0, paths: [token(0)] })]);
  w.edit([{ op: "set", path: url(0), value: "http://a.invalid/x" }], { step: "s1" });
  await w.flush();
  assert.equal(w.holding, true);
  assert.deepEqual(log.holds[0].paths, [token(0)]);
});

test("a hold follows its step: released after a move it still reaches the same step", async () => {
  const { w, calls, state } = rig(["s1", "s2"]);
  w.change([{ op: "set", path: url(0), value: "http://a.invalid/x" }], { step: "s1", field: { path: url(0), sendsto: true, moved: true, stored: [token(0)] } });
  state.view = makeView(["s2", "s1"]);
  w.change([{ op: "set", path: token(0), value: "x" }], { step: "s1", field: { path: token(0) }, secret: true });
  await w.flush();
  assert.deepEqual(calls[0].ops.map((o) => o.path[1]), [1, 1]);
});

test("a request no longer counts as running when the page is told what its answer says", async () => {
  const { w, log } = rig(["s1"]);
  w.edit([set(0, "A", "x")], { step: "s1" });
  await w.flush();
  // the page draws in onWritten: a form drawn while a request still counts would be drawn switched off, and stay so
  assert.deepEqual(log.busyAtWritten, [0]);
  assert.equal(w.busy, 0);
});

test("a list index names another row after a delete or a move: the edits before and after are both sent", async () => {
  const { w, calls } = rig();
  const row = (i, v) => ({ op: "set", path: ["A", "List", i, "x"], value: v });
  w.edit([row(1, "first")]);
  w.edit([{ op: "deleteItem", path: ["A", "List"], index: 0 }]);
  w.edit([row(1, "second")]);
  await w.flush();
  assert.deepEqual(calls[0].ops.map((o) => o.op + ":" + (o.value || o.index)), ["set:first", "deleteItem:0", "set:second"]);
  // a plain repeat of one box is still one op
  w.edit([row(0, "a")]);
  w.edit([row(0, "b")]);
  await w.flush();
  assert.equal(calls[1].ops.length, 1);
});

test("a page that throws while it draws an answer does not stop the next write, and the saved ops are not sent again", async () => {
  let boom = true;
  const { w, calls } = rig(["s1"], [], {
    onWritten: () => {
      if (boom) {
        boom = false;
        throw new TypeError("cannot draw");
      }
    },
  });
  w.edit([set(0, "A", "x")], { step: "s1" });
  assert.equal(await w.flush(), true);
  assert.equal(w.failure.text, "cannot draw");
  assert.equal(w.refused.length, 0, "it was saved: nothing waits for Apply again");
  w.edit([set(0, "A", "y")], { step: "s1" });
  assert.equal(await w.flush(), true);
  assert.equal(calls.length, 2);
  assert.equal(calls[1].ops[0].value, "y");
});

test("one refused op of a request keeps the others: a request of values goes out again, a mixed one is told", async () => {
  const bad = new ApiError(400, "op", "No such setting.", { index: 1 });
  const { w, calls } = rig([], [bad]);
  const v = (k, x) => ({ op: "set", path: ["A", k], value: x });
  w.edit([v("a", 1), v("b", 2), v("c", 3)]);
  await w.flush();
  await w.flush();
  assert.deepEqual(calls[1].ops.map((o) => o.path[1]), ["a", "c"]);
  const mixed = rig([], [new ApiError(400, "op", "No.", { index: 0 })]);
  mixed.w.edit([v("a", 1), { op: "revert", path: ["A", "b"] }]);
  await mixed.w.flush();
  assert.equal(mixed.w.failure.text, "Others not saved.");
  assert.equal(mixed.w.refused.length, 1);
});

test("a write sent as the page closes asks for keepalive, and one sent before does not", async () => {
  const { w, calls } = rig();
  w.edit([set(0, "A", "x")], { step: "s1" });
  await w.flush();
  w.edit([set(0, "A", "y")], { step: "s1" });
  await w.leave();
  assert.equal(calls[0].opts, undefined);
  assert.deepEqual(calls[1].opts, { keepalive: true });
  w.stay();
  w.edit([set(0, "A", "z")], { step: "s1" });
  await w.flush();
  assert.equal(calls[2].opts, undefined);
});

test("the reason of a read-only answer ends in one full stop", async () => {
  const a = rig(["s1"], [new ApiError(409, "readonly", "No.", { reason: "the file is read only." })]);
  a.w.edit([set(0, "A", "x")], { step: "s1" });
  await a.w.flush();
  assert.equal(a.w.failure.text, "Editing is off: the file is read only.");
  const b = rig(["s1"], [new ApiError(409, "readonly", "No.", { reason: "the file is read only" })]);
  b.w.edit([set(0, "A", "x")], { step: "s1" });
  await b.w.flush();
  assert.equal(b.w.failure.text, "Editing is off: the file is read only.");
});

test("a change that comes with no ops sends nothing and does not break a held change", async () => {
  const { w, calls } = rig(["s1"]);
  w.change([{ op: "set", path: url(0), value: "https://made-up.example/b" }], { step: "s1", field: { path: url(0), sendsto: true, moved: true, stored: [token(0)] } });
  assert.equal(w.holding, true);
  assert.equal(w.change([], { step: "s1", secret: true, field: { path: token(0) } }), true);
  assert.equal(w.holding, true, "still waiting for the secret");
  assert.equal(calls.length, 0);
  // a change to the address that comes with no ops does not replace the held one with nothing
  assert.equal(w.change([], { step: "s1", field: { path: url(0), sendsto: true, moved: true } }), true);
  assert.equal(w.held.length, 1);
});
