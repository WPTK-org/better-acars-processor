import test from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../assets/js/api.js";
import { applyOpIn } from "../assets/js/model.js";
import { createWriter, pathAfter, resolveBatch } from "../assets/js/opqueue.js";
import { createNews } from "../assets/js/serialreads.js";

// All made up. A view is the list of steps as the page has it.
const makeView = (ids) => ({ steps: ids.map((id, i) => ({ id, index: i })), byId: Object.fromEntries(ids.map((id, i) => [id, { id, index: i }])), byRunningId: {} });

const WORDS = {
  notAnswering: "The program is not answering.",
  readonly: "Editing is off{reason}",
  busy: "busy",
  saveFailed: "The change could not be saved.",
  stepGone: "The step is gone: {what}.",
  reference: "Enter the value itself.",
  secretAgain: "Enter the secret again.",
  othersNotSaved: "Others not saved.",
  baseChanged: "The running config changed, so this was not saved: {what}.",
  placeChanged: "Its place changed: {what}.",
  yamlSecret: "Enter in the text: {what}.",
  maybeSaved: "It may be in the draft: {what}.",
};

/**
 * A writer over a fake program. answers: a list of what the next requests do (a draft, or an ApiError to throw; the draft of
 * a conflict is what the next read brings). The program takes a change on the rev it is at and no other, as the real one
 * does: that is what the page was told last (state.rev).
 */
function rig(ids = ["s1", "s2", "s3"], answers = [], over = {}) {
  const calls = [];
  const log = { drafts: [], fieldErrors: [], yamlErrors: [], holds: [], logged: [], written: [], busyAtWritten: [], reloads: 0 };
  const state = { rev: "r0", base: "b0", offline: false, readonly: "", view: makeView(ids) };
  const timers = { set: (f) => ({ f }), clear: () => {} };
  const w = createWriter({
    timers,
    api: async (rev, ops) => {
      calls.push({ rev, ops });
      const next = answers.shift();
      if (next instanceof Error && next.draft) state.read = next.draft;
      if (next instanceof Error) throw next;
      assert.equal(rev, state.rev, "the rev of the draft that the page has");
      const draft = next || { rev: "r" + calls.length };
      return { draft };
    },
    rev: () => state.rev,
    base: () => state.base,
    describe: (op, step) => op.path[op.path.length - 1] + " in step " + step,
    view: () => state.view,
    offline: () => state.offline,
    readonly: () => state.readonly,
    onDraft: (draft) => {
      log.drafts.push(draft);
      if (draft) state.rev = draft.rev;
    },
    reload: async () => {
      log.reloads++;
      if (state.read) state.rev = state.read.rev;
    },
    onWritten: (ops) => {
      log.written.push(ops);
      log.busyAtWritten.push(w.busy);
    },
    onChange: () => {},
    fieldError: (step, path, message) => log.fieldErrors.push({ step, path, message }),
    yamlError: (step, e) => log.yamlErrors.push({ step, ...e }),
    hold: (paths, on, step) => log.holds.push({ paths, on, step }),
    demandable: (paths) => paths,
    sentTo: (path) => ({ Key: [[...path.slice(0, -1), "URL"]], Token: [[...path.slice(0, -1), "URL"]], Value: [[...path.slice(0, -3), "URL"]] })[path.at(-1)] || null,
    say: (key, vars) => (WORDS[key] || key).replace(/\{(\w+)\}/g, (_, n) => (vars && vars[n] != null ? vars[n] : "")),
    revconflict: () => ({ title: "Changed elsewhere", text: "Apply again." }),
    log: (err) => log.logged.push(err),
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

test("a batch counts as work from the moment it is typed until its answer: the page is never told in between that nothing is unsent", async () => {
  const seen = [];
  const r = rig(["s1"], [], { onChange: () => seen.push(r.w.working) });
  r.w.edit([{ op: "set", path: ["Steps", 0, "A"], value: 1 }], { step: "s1" });
  const sent = r.w.flush();
  assert.equal(r.w.working, true, "handed over, its request not begun");
  assert.ok(seen.length >= 2, "typing and handing over each told the page");
  assert.deepEqual(seen, seen.map(() => true), "no notice before the request began saw nothing unsent");
  await sent;
  assert.equal(r.w.working, false, "answered");
  assert.equal(seen[seen.length - 1], false);
});

test("a change that is made again after a move goes out once, after the move, with the number its step has then", async () => {
  const { w, calls } = rig();
  w.edit([set(0, "A", "first")], { step: "s1" });
  w.edit([{ op: "moveStep", from: 0, to: 1 }], { step: "s1" });
  w.edit([set(0, "A", "second")], { step: "s1" });
  assert.equal(w.queued, 2);
  await w.flush();
  assert.deepEqual(calls[0].ops.map((o) => o.op), ["moveStep", "set"]);
  // s1 moved to place 1, so the second edit of it goes to place 1, not to the step that came to place 0
  assert.equal(calls[0].ops[1].path[1], 1);
  assert.equal(calls[0].ops[1].value, "second");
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
  assert.equal(w.failure.text, "The step is gone: A in step s2.");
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
  assert.equal(log.reloads, 1);
  assert.deepEqual(log.drafts, [], "a draft without its running config is not taken");
  assert.equal(w.failure.reapply, true);
  assert.equal(w.failure.title, "Changed elsewhere");
  // the draft now has the steps the other way round
  state.view = makeView(["s2", "s1"]);
  await w.reapply();
  assert.equal(calls[1].rev, "r9");
  assert.deepEqual(calls[1].ops[0].path, p(0, "A"));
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
  assert.deepEqual(log.holds[0], { paths: [token(0)], on: true, step: "s1" });
  await w.flush();
  assert.equal(calls.length, 0, "nothing goes out while the secret is missing");
  w.change([{ op: "set", path: token(0), value: "new" }], { step: "s1", field: { path: token(0) }, secret: true });
  assert.equal(w.holding, false);
  assert.deepEqual(log.holds[1], { paths: [token(0)], on: false, step: "s1" });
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
  const { w, calls } = rig(["s1"]);
  const key = p(0, "Key");
  const enter = (path, value) => w.change([{ op: "set", path, value }], { step: "s1", field: { path }, secret: true });
  w.change([{ op: "set", path: url(0), value: "http://a.invalid/x" }], { step: "s1", field: { path: url(0), sendsto: true, moved: true, stored: [token(0), key] } });
  enter(token(0), "made-up-1");
  assert.equal(w.secretCleared(token(0), "s1"), true);
  assert.equal(w.secretCleared(token(0), "s1"), false, "there is none any more");
  enter(key, "made-up-2");
  assert.equal(w.holding, true, "the first is not there");
  assert.equal(w.queued, 0);
  enter(token(0), "made-up-3");
  assert.equal(w.holding, false);
  await w.flush();
  assert.deepEqual(calls.map((c) => c.ops.map((o) => o.value)), [["http://a.invalid/x", "made-up-2", "made-up-3"]]);
});

test("secret_needed from the program starts a hold", async () => {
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

// ---------- Round 2: what the last review found ----------

test("a request that goes through does not take away the notice for changes that are still waiting", async () => {
  const { w, calls } = rig(["s1"], [new ApiError(0, "timeout", "no answer")]);
  w.edit([set(0, "A", "first")], { step: "s1" });
  await w.flush();
  assert.equal(w.refused.length, 1);
  w.edit([set(0, "B", "later")], { step: "s1" });
  await w.flush();
  assert.equal(calls.length, 2);
  assert.ok(w.failure && w.failure.reapply, "the Apply again notice stays while something is refused");
  assert.equal(w.refused.length, 1);
  await w.reapply();
  assert.equal(w.failure, null);
});

test("a readonly answer keeps the batch for Apply again, with its sentence", async () => {
  const { w, calls, state } = rig(["s1"], [new ApiError(409, "readonly", "no", { reason: "the draft cannot be written." })]);
  w.edit([set(0, "A", "x")], { step: "s1" });
  await w.flush();
  assert.equal(w.refused.length, 1);
  assert.equal(w.failure.reapply, true);
  assert.equal(w.failure.text, "Editing is off: the draft cannot be written.");
  state.readonly = "the draft cannot be written";
  await w.reapply();
  assert.equal(calls.length, 1, "nothing is sent while the program cannot write");
  assert.equal(w.refused.length, 1);
});

test("a drawing error after a write that went through is logged, and the write is not offered again", async () => {
  const boom = new Error("draw failed");
  const { w, log } = rig(["s1"], [], {
    onWritten: () => {
      throw boom;
    },
  });
  w.edit([set(0, "A", "x")], { step: "s1" });
  assert.equal(await w.flush(), true);
  assert.deepEqual(log.logged, [boom]);
  assert.equal(w.refused.length, 0);
  assert.equal(w.failure, null);
  assert.equal(w.busy, 0);
});

test("a refusal with no index is the whole request's: every change in it is kept", async () => {
  const { w, log } = rig(["s1"], [new ApiError(422, "op", "The request is not allowed.")]);
  w.edit([set(0, "A", "one")], { step: "s1" });
  w.edit([{ op: "moveStep", from: 0, to: 0 }], { step: "s1" });
  await w.flush();
  assert.equal(w.refused.length, 2);
  assert.equal(w.failure.text, "The request is not allowed.");
  assert.deepEqual(log.fieldErrors, [], "no setting is blamed");
});

test("a secret_needed answer for a step that is not shown is held, by the step's id, and follows a move", async () => {
  const asked = [];
  const { w, state, log } = rig(["s1", "s2"], [new ApiError(422, "secret_needed", "again", { index: 0, paths: [token(1)] })], {
    demandable: (paths, step) => {
      asked.push(step);
      return paths;
    },
  });
  w.edit([{ op: "set", path: url(1), value: "http://a.invalid/x" }], { step: "s2" });
  await w.flush();
  assert.deepEqual(asked, ["s2"]);
  assert.equal(w.holding, true);
  assert.deepEqual(w.heldSteps, ["s2"]);
  assert.deepEqual(w.heldPaths("s2"), [token(1)]);
  assert.deepEqual(w.heldPaths("s1"), []);
  state.view = makeView(["s2", "s1"]);
  assert.deepEqual(w.heldPaths("s2"), [token(0)], "numbered as the steps are now");
  assert.equal(log.holds[0].step, "s2");
});

test("a hold does not stop the page taking a draft, and a hold per step can wait at once", async () => {
  const { w } = rig(["s1", "s2"]);
  w.change([{ op: "set", path: url(0), value: "http://a.invalid/x" }], { step: "s1", field: { path: url(0), sendsto: true, moved: true, stored: [token(0)] } });
  w.change([{ op: "set", path: url(1), value: "http://b.invalid/x" }], { step: "s2", field: { path: url(1), sendsto: true, moved: true, stored: [token(1)] } });
  assert.equal(w.working, false);
  assert.deepEqual(w.heldSteps.sort(), ["s1", "s2"]);
  w.change([{ op: "set", path: token(1), value: "x" }], { step: "s2", field: { path: token(1) }, secret: true });
  assert.deepEqual(w.heldSteps, ["s1"], "entering the secret of one step releases only that step");
});

test("deleting or reverting a step drops its hold, and so does a draft that no longer has the step", async () => {
  const { w, calls, log, state } = rig(["s1", "s2"]);
  const hold = (i, id) => w.change([{ op: "set", path: url(i), value: "http://a.invalid/x" }], { step: id, field: { path: url(i), sendsto: true, moved: true, stored: [token(i)] } });
  hold(0, "s1");
  w.dropHold("s1");
  assert.equal(w.holding, false);
  assert.deepEqual(log.holds.map((h) => h.on), [true, false]);
  hold(1, "s2");
  state.view = makeView(["s1"]);
  w.prune();
  assert.equal(w.holding, false);
  await w.flush();
  assert.equal(calls.length, 0, "a dropped change is never sent");
});

test("what is not in the draft yet (queued, refused, held) is listed by step, as the steps are numbered now", async () => {
  const { w, state } = rig(["s1", "s2"], [new ApiError(0, "timeout", "no answer")]);
  w.edit([set(0, "A", "refused")], { step: "s1" });
  await w.flush();
  w.edit([set(1, "B", "queued")], { step: "s2" });
  w.change([{ op: "set", path: url(1), value: "http://a.invalid/x" }], { step: "s2", field: { path: url(1), sendsto: true, moved: true, stored: [token(1)] } });
  assert.deepEqual(w.unsent("s1").map((o) => o.value), ["refused"]);
  assert.deepEqual(w.unsent("s2").map((o) => o.value).sort(), ["http://a.invalid/x", "queued"]);
  state.view = makeView(["s2", "s1"]);
  assert.deepEqual(w.unsent("s1").map((o) => o.path[1]), [1]);
});

test("a revision conflict tells the page, so it draws the new draft; the typed text comes back from unsent", async () => {
  let drawn = 0;
  const { w } = rig(["s1"], [new ApiError(409, "rev", "changed", { draft: { rev: "r9" } })], { onConflict: () => drawn++ });
  w.edit([set(0, "A", "typed")], { step: "s1" });
  await w.flush();
  assert.equal(drawn, 1);
  assert.deepEqual(w.unsent("s1").map((o) => o.value), ["typed"]);
});

test("a request made while the page is closing asks for keepalive", async () => {
  const seen = [];
  const { w } = rig(["s1"], [], { api: async (rev, ops, opts) => (seen.push(opts), { draft: { rev: "r1" } }) });
  w.edit([set(0, "A", "x")], { step: "s1" });
  await w.flush({ keepalive: true });
  w.edit([set(0, "A", "y")], { step: "s1" });
  await w.flush();
  assert.deepEqual(seen, [{ keepalive: true }, undefined]);
});

test("a change that is on its way is listed as unsent until its answer is in", async () => {
  let release;
  const gate = new Promise((r) => (release = r));
  let seenWhileFlying = null;
  const { w } = rig(["s1"], [], {
    api: async () => {
      seenWhileFlying = w.unsent("s1").map((o) => o.value);
      await gate;
      return { draft: { rev: "r1" } };
    },
  });
  w.edit([set(0, "A", "typed")], { step: "s1" });
  const sent = w.flush();
  await Promise.resolve();
  release();
  await sent;
  assert.deepEqual(seenWhileFlying, ["typed"]);
  assert.deepEqual(w.unsent("s1"), []);
});

test("a conflict whose onConflict throws refuses every entry once, and the page's error is only logged", async () => {
  const boom = new Error("drawing broke");
  const { w, log } = rig(["s1"], [new ApiError(409, "rev", "changed", { draft: { rev: "r9" } })], {
    onConflict: () => {
      throw boom;
    },
  });
  w.edit([set(0, "A", "one"), set(0, "B", "two")], { step: "s1" });
  await w.flush();
  assert.equal(w.refused.length, 2);
  assert.deepEqual(log.logged, [boom]);
  assert.equal(w.failure.text, "Apply again.");
});

test("a conflict whose reload throws refuses every entry once", async () => {
  const boom = new Error("drawing broke");
  const { w, log } = rig(["s1"], [new ApiError(409, "rev", "changed", { draft: { rev: "r9" } })], {
    reload: () => {
      throw boom;
    },
  });
  w.edit([set(0, "A", "one"), set(0, "B", "two")], { step: "s1" });
  await w.flush();
  assert.equal(w.refused.length, 2);
  assert.deepEqual(log.logged, [boom]);
});

test("refusing the same entries twice keeps each once", async () => {
  const { w, calls } = rig(["s1"], [new ApiError(409, "busy", "busy"), new ApiError(409, "busy", "still busy")]);
  w.edit([set(0, "A", "one"), set(0, "B", "two")], { step: "s1" });
  await w.flush();
  assert.equal(w.refused.length, 2);
  assert.equal(await w.reapply(), false);
  assert.deepEqual(w.refused.map((o) => o.value), ["one", "two"]);
  assert.equal(w.failure.text, "still busy");
  assert.equal(await w.reapply(), true);
  assert.deepEqual(calls.map((c) => c.ops.map((o) => o.value)), [["one", "two"], ["one", "two"], ["one", "two"]]);
  assert.equal(w.failure, null);
});

test("a secret that the program wants and no box of the page takes is a sentence, and the change does not wait for it", async () => {
  const { w, calls, log } = rig(["s1"], [new ApiError(422, "secret_needed", "again", { index: 0, paths: [token(0)] })], { demandable: () => [] });
  w.edit([{ op: "set", path: url(0), value: "http://a.invalid/x" }, set(0, "A", "other")], { step: "s1" });
  assert.equal(await w.flush(), false);
  assert.equal(w.holding, false);
  assert.deepEqual(log.holds, []);
  assert.deepEqual([w.failure.text, w.failure.reapply], ["Enter the secret again.", false]);
  assert.equal(calls.length, 1);
});

test("a write after the session ended keeps the change for Apply again", async () => {
  const { w, calls } = rig(["s1"], [new ApiError(401, "login", "You are not logged in.")]);
  w.edit([set(0, "A", "one")], { step: "s1" });
  assert.equal(await w.flush(), false);
  assert.deepEqual([w.failure.text, w.failure.reapply], ["You are not logged in.", true]);
  assert.equal(w.working, false, "nothing asks again by itself");
  assert.equal(calls.length, 1);
  assert.equal(await w.reapply(), true);
  assert.equal(calls[1].ops[0].value, "one");
});

test("changes to a gone step do not drop the Apply again notice while edits are refused", async () => {
  const { w, state } = rig(["s1", "s2"], [new ApiError(409, "readonly", "no", { reason: "x" })]);
  w.edit([set(0, "A", "kept")], { step: "s1" });
  await w.flush();
  assert.equal(w.refused.length, 1);
  w.edit([set(1, "A", "lost")], { step: "s2" });
  state.view = makeView(["s1"]);
  await w.flush();
  assert.equal(w.refused.length, 1);
  assert.equal(w.failure.reapply, true);
  assert.match(w.failure.text, /Editing is off/);
  assert.match(w.failure.text, /The step is gone: A in step s2/);
});

test("a second gone batch while edits are refused says the step is gone once", async () => {
  const { w, state } = rig(["s1", "s2", "s3"], [new ApiError(409, "readonly", "no", { reason: "x" })]);
  w.edit([set(0, "A", "kept")], { step: "s1" });
  await w.flush();
  w.edit([set(1, "A", "lost")], { step: "s2" });
  state.view = makeView(["s1", "s3"]);
  await w.flush();
  w.edit([set(1, "A", "lost too")], { step: "s3" });
  state.view = makeView(["s1"]);
  await w.flush();
  assert.equal(w.failure.reapply, true);
  assert.match(w.failure.text, /Editing is off/);
  assert.equal(w.failure.text.match(/is gone/g).length, 1);
});

test("the gone-step notice alone has no Apply again when nothing is refused", async () => {
  const { w, state } = rig(["s1", "s2"]);
  w.edit([set(1, "A", "lost")], { step: "s2" });
  state.view = makeView(["s1"]);
  await w.flush();
  assert.equal(w.failure.text, "The step is gone: A in step s2.");
  assert.ok(!w.failure.reapply);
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

test("leave sends the waiting batch at once, with keepalive, while a request is still on its way", async () => {
  let release;
  const gate = new Promise((r) => (release = r));
  const seen = [];
  const { w } = rig(["s1"], [], {
    api: async (rev, ops, opts) => {
      seen.push({ rev, ops, opts });
      if (seen.length === 1) await gate;
      return { draft: { rev: "r" + seen.length } };
    },
  });
  w.edit([set(0, "A", "first")], { step: "s1" });
  const first = w.flush();
  await Promise.resolve();
  w.edit([set(0, "B", "second")], { step: "s1" });
  const left = w.leave();
  await Promise.resolve();
  await Promise.resolve();
  assert.equal(seen.length, 2, "the second batch did not wait for the first answer");
  assert.deepEqual(seen[1].opts, { keepalive: true });
  assert.equal(seen[1].ops[0].value, "second");
  assert.equal(seen[1].rev, "r0", "on the revision the page holds");
  release();
  await first;
  await left;
});

test("leave with nothing waiting sends nothing, and a write before it asks for no keepalive", async () => {
  const seen = [];
  const { w } = rig(["s1"], [], { api: async (rev, ops, opts) => (seen.push(opts), { draft: { rev: "r1" } }) });
  w.edit([set(0, "A", "x")], { step: "s1" });
  await w.flush();
  await w.leave();
  assert.deepEqual(seen, [undefined]);
});

// ---------- An edit from before the running config changed ----------

test("a change made before the running config changed is not sent, and the page says which setting", async () => {
  const { w, calls, state } = rig();
  w.edit([set(0, "A", 1)], { step: "s1" });
  state.base = "b1"; // another tab applied
  w.edit([set(1, "B", 2)], { step: "s2" }); // made under the new running config
  await w.flush();
  assert.equal(calls.length, 1);
  assert.deepEqual(calls[0].ops.map((o) => o.path[3]), ["B"], "only what was made under the running config goes out");
  assert.equal(w.failure.text, "The running config changed, so this was not saved: A in step s1.");
});

test("a batch made wholly before the change sends nothing and says it once", async () => {
  const { w, calls, state } = rig();
  w.edit([set(0, "A", 1)], { step: "s1" });
  w.edit([set(0, "C", 1)], { step: "s1" });
  state.base = "b1";
  await w.flush();
  assert.equal(calls.length, 0);
  assert.equal(w.failure.text, "The running config changed, so this was not saved: A in step s1, C in step s1.");
});

test("Apply again does not send a refused change made before the running config changed", async () => {
  const { w, calls, state } = rig(["s1", "s2"], [new ApiError(409, "rev", "changed", { draft: { rev: "r9" } })]);
  w.edit([set(0, "A", 1)], { step: "s1" });
  await w.flush();
  assert.equal(calls.length, 1);
  assert.equal(w.failure.reapply, true);
  state.base = "b1";
  await w.reapply();
  assert.equal(calls.length, 1, "nothing went out again");
  assert.match(w.failure.text, /^The running config changed, so this was not saved: A in step s1\./);
  assert.equal(w.refused.length, 0);
});

test("a held change released after the running config changed is not sent", async () => {
  const { w, calls, state } = rig();
  w.change([{ op: "set", path: ["Steps", 0, "Send", "Webhook", "URL"], value: "https://made-up.example.test/" }], {
    step: "s1",
    field: { path: ["Steps", 0, "Send", "Webhook", "URL"], sendsto: true, moved: true, stored: [["Steps", 0, "Send", "Webhook", "Key"]] },
  });
  assert.equal(w.holding, true);
  state.base = "b1";
  w.change([{ op: "set", path: ["Steps", 0, "Send", "Webhook", "Key"], value: "made-up-key" }], { step: "s1", secret: true, field: { path: ["Steps", 0, "Send", "Webhook", "Key"] } });
  await w.flush();
  const sent = calls.flatMap((c) => c.ops.map((o) => o.path[o.path.length - 1]));
  assert.ok(!sent.includes("URL"), "the held address was made under the old running config");
  assert.ok(!sent.includes("Key"), "a key entered for the new address is not saved beside the old one");
  assert.match(w.failure.text, /URL in step s1/);
});

test("leaving the page does not send a change made before the running config changed", async () => {
  const { w, calls, state } = rig();
  w.edit([set(0, "A", 1)], { step: "s1" });
  state.base = "b1";
  await w.leave();
  assert.equal(calls.length, 0);
  assert.match(w.failure.text, /A in step s1/);
});

test("a change made before the running config changed is not shown again in the boxes", async () => {
  const { w, state } = rig();
  w.edit([set(0, "A", 1)], { step: "s1" });
  assert.equal(w.unsent("s1").length, 1);
  state.base = "b1";
  assert.equal(w.unsent("s1").length, 0);
});

test("with no base() every change is current", async () => {
  const { w, calls } = rig(["s1"], [], { base: undefined });
  w.edit([set(0, "A", 1)], { step: "s1" });
  await w.flush();
  assert.equal(calls.length, 1);
});

// ---------- The password ----------

const refusal = (code, message, index) => new ApiError(422, code, message, index === undefined ? {} : { index });
const hook = (i, value) => ({ op: "set", path: ["Steps", i, "Send", "Webhook", "URL"], value });
const PW = "made-up-password";

/** A rig whose page answers the dialog with the next of `replies` and remembers what it was asked. */
function asking(replies, answers, ids) {
  const asked = [];
  const r = rig(ids, answers, {
    confirm: async (q) => {
      asked.push(q);
      return replies.shift();
    },
  });
  r.asked = asked;
  return r;
}

test("a refusal that wants the password asks, and the same batch goes out again with it", async () => {
  const r = asking([PW], [refusal("reference", "Program sentence.", 0)]);
  r.w.edit([hook(0, "${MADE_UP_NAME}")], { step: "s1" });
  assert.equal(await r.w.flush(), true);
  assert.equal(r.calls.length, 2);
  assert.deepEqual(r.calls[1].ops, r.calls[0].ops, "the same batch");
  assert.equal(r.asked.length, 1);
  assert.equal(r.asked[0].code, "reference");
  assert.equal(r.asked[0].message, "Enter the value itself.", "the page's own sentence for a reference");
  assert.equal(r.asked[0].step, "s1");
  assert.deepEqual(r.asked[0].path, ["Steps", 0, "Send", "Webhook", "URL"]);
  assert.equal(r.asked[0].wrong, "");
  assert.equal(r.log.written.length, 1);
  assert.equal(r.w.failure, null);
});

test("the password goes only in the options of the one request that carries it", async () => {
  const seen = [];
  const calls = [];
  const w = createWriter({
    timers: { set: (f) => ({ f }), clear: () => {} },
    api: async (rev, ops, opts) => {
      calls.push(opts);
      if (calls.length === 1) throw refusal("exists", "That file exists already.", 0);
      return { draft: { rev: "r2" } };
    },
    rev: () => "r1",
    view: () => makeView(["s1"]),
    offline: () => false,
    readonly: () => "",
    onDraft: () => {},
    confirm: async () => PW,
    say: (k) => k,
    log: (e) => seen.push(e),
  });
  w.edit([hook(0, "x")], { step: "s1" });
  await w.flush();
  w.edit([hook(0, "y")], { step: "s1" });
  await w.flush();
  assert.deepEqual(calls, [undefined, { password: PW }, undefined], "no later request carries it");
  assert.ok(!JSON.stringify([w.pending, w.refused, w.held, w.failure]).includes(PW), "it is in no entry, no notice");
  assert.deepEqual(seen, []);
});

test("no password: the refusal stands as it was, under its setting, and the other changes go out", async () => {
  const r = asking([null], [refusal("exists", "That file exists already.", 1)]);
  r.w.edit([set(0, "A", 1), hook(0, "x")], { step: "s1" });
  await r.w.flush();
  assert.equal(r.asked.length, 1);
  assert.deepEqual(r.log.fieldErrors, [{ step: "s1", path: ["Steps", 0, "Send", "Webhook", "URL"], message: "That file exists already." }]);
  await r.w.flush(); // the timer of the rig does not run: the other change is queued to go out
  assert.equal(r.calls.length, 2, "the other change went out again");
  assert.deepEqual(r.calls[1].ops.map((o) => o.path[3]), ["A"]);
});

test("a reference that is not given the password is refused with the page's sentence under the setting", async () => {
  const r = asking([null], [refusal("reference", "Program sentence.", 0)]);
  r.w.edit([hook(0, "${MADE_UP_NAME}")], { step: "s1" });
  await r.w.flush();
  assert.equal(r.log.fieldErrors[0].message, "Enter the value itself.");
  assert.equal(r.calls.length, 1);
});

test("a wrong password asks again with the program's words, and the right one saves", async () => {
  const r = asking(["not-it", PW], [refusal("exists", "That file exists already.", 0), new ApiError(403, "password", "That is not the password.")]);
  r.w.edit([hook(0, "x")], { step: "s1" });
  assert.equal(await r.w.flush(), true);
  assert.equal(r.calls.length, 3);
  assert.deepEqual(r.asked.map((q) => q.wrong), ["", "That is not the password."]);
  assert.equal(r.asked[1].message, "That file exists already.", "the same question");
});

test("a wrong password and then cancel leaves the refusal as it was", async () => {
  const r = asking(["not-it", null], [refusal("exists", "That file exists already.", 0), new ApiError(403, "password", "That is not the password.")]);
  r.w.edit([hook(0, "x")], { step: "s1" });
  assert.equal(await r.w.flush(), false);
  assert.equal(r.calls.length, 2);
  assert.equal(r.log.fieldErrors[0].message, "That file exists already.");
});

test("slow_down stops the asking: the batch is refused and waits for Apply again", async () => {
  const r = asking([PW, PW], [refusal("exists", "That file exists already.", 0), new ApiError(429, "slow_down", "Too many tries. Wait a little and try again.", { retryAfter: 5 })]);
  r.w.edit([hook(0, "x")], { step: "s1" });
  assert.equal(await r.w.flush(), false);
  assert.equal(r.asked.length, 1, "not asked again");
  assert.equal(r.w.failure.text, "Too many tries. Wait a little and try again.");
  assert.equal(r.w.failure.reapply, true);
  assert.equal(r.w.refused.length, 1);
});

test("a revision conflict on the resend is handled as for a first request", async () => {
  const r = asking([PW], [refusal("exists", "That file exists already.", 0), new ApiError(409, "rev", "changed", { draft: { rev: "r9" } })]);
  r.w.edit([hook(0, "x")], { step: "s1" });
  assert.equal(await r.w.flush(), false);
  assert.equal(r.asked.length, 1);
  assert.equal(r.w.failure.reapply, true);
  assert.equal(r.w.refused.length, 1);
  assert.equal(r.log.reloads, 1);
});

test("a field error on the resend is shown under its setting", async () => {
  const r = asking([PW], [refusal("reference", "x", 0), refusal("op", "That is not a web address.", 0)]);
  r.w.edit([hook(0, "${A}")], { step: "s1" });
  await r.w.flush();
  assert.equal(r.asked.length, 1);
  assert.equal(r.log.fieldErrors.at(-1).message, "That is not a web address.");
});

test("an unnamed refusal asks as well, and cancelled it refuses the whole batch", async () => {
  const r = asking([null], [refusal("exists", "That file exists already.")]);
  r.w.edit([hook(0, "x")], { step: "s1" });
  await r.w.flush();
  assert.equal(r.asked.length, 1);
  assert.equal(r.asked[0].path, undefined);
  assert.equal(r.w.failure.text, "That file exists already.");
  assert.equal(r.w.refused.length, 1);
});

test("without confirm a refusal behaves as before", async () => {
  const r = rig(["s1"], [refusal("reference", "Program sentence.", 0)]);
  r.w.edit([hook(0, "${A}")], { step: "s1" });
  await r.w.flush();
  assert.equal(r.calls.length, 1);
  assert.equal(r.log.fieldErrors[0].message, "Enter the value itself.");
});

test("a request of a page that is closing never asks", async () => {
  const r = asking([PW], [refusal("exists", "That file exists already.", 0)]);
  r.w.edit([hook(0, "x")], { step: "s1" });
  await r.w.leave();
  assert.equal(r.asked.length, 0);
  assert.equal(r.calls.length, 1);
  assert.equal(r.log.fieldErrors[0].message, "That file exists already.");
});

test("while the dialog is open the batch counts as work", async () => {
  let release;
  const gate = new Promise((res) => (release = res));
  let opened;
  const open = new Promise((res) => (opened = res));
  const seen = [];
  const r = rig(["s1"], [refusal("exists", "x", 0)], {
    confirm: async () => {
      seen.push(r.w.working);
      opened();
      return gate;
    },
  });
  r.w.edit([hook(0, "x")], { step: "s1" });
  const sent = r.w.flush();
  await open;
  assert.deepEqual(seen, [true]);
  release(PW);
  await sent;
  assert.equal(r.w.working, false);
});

test("a change made before the running config changed is not sent with the password either", async () => {
  let reply;
  const gate = new Promise((res) => (reply = res));
  let opened;
  const open = new Promise((res) => (opened = res));
  const r = rig(["s1"], [refusal("exists", "x", 0)], { confirm: () => (opened(), gate) });
  r.w.edit([hook(0, "x")], { step: "s1" });
  const sent = r.w.flush();
  await open;
  r.state.base = "b1"; // another tab applied while the dialog was open
  reply(PW);
  await sent;
  assert.equal(r.calls.length, 1, "the retry did not go out");
  assert.match(r.w.failure.text, /URL in step s1/);
});

test("a change typed into a form that is older than the page's config carries the form's rev, and is dropped", async () => {
  const { w, calls, state } = rig();
  state.base = "b1"; // the page took the new config; the form on screen was drawn from b0
  w.change([set(0, "A", 1)], { step: "s1", base: "b0", field: { path: p(0, "A") } });
  w.change([set(1, "B", 2)], { step: "s2", field: { path: p(1, "B") } }); // the step list: drawn from the new config
  await w.flush();
  assert.deepEqual(calls.map((c) => c.ops.map((o) => o.path[3])), [["B"]]);
  assert.match(w.failure.text, /A in step s1/);
});

// ---------- Review of the stale-edit rules ----------

test("a list item typed into before another tab applied is dropped, and the run says it did not go out", async () => {
  // A receiver is addressed by its place in a list: under the new running config the same place can be another row.
  const { w, calls, state } = rig([], [], { describe: (op) => op.path.join(".") });
  state.base = "b1";
  const typed = { op: "set", path: ["Digest", "Send", "Email", 1, "To"], value: "made-up@example.test" };
  assert.equal(await w.run([typed], { base: "b0" }), false);
  assert.equal(calls.length, 0, "nothing went out");
  assert.match(w.failure.text, /Digest\.Send\.Email\.1\.To/);
  // One drawn from the new config goes out.
  assert.equal(await w.run([typed], { base: "b1" }), true);
  assert.equal(calls.length, 1);
});

test("a step inserted from a stale page is not reported as written: the caller must not select it", async () => {
  const { w, calls, state } = rig(["s1"], [], { describe: (op) => "insert at " + op.index });
  state.base = "b1";
  assert.equal(await w.run([{ op: "insertStep", index: 1, step: {} }], { base: "b0" }), false);
  assert.equal(calls.length, 0);
  assert.equal(w.failure.text, "The running config changed, so this was not saved: insert at 1.");
});

test("a step that is gone makes the run report it did not go out", async () => {
  const { w } = rig(["s1"]);
  assert.equal(await w.run([set(0, "A", 1)], { step: "s9" }), false);
  assert.equal(w.failure.text, "The step is gone: A in step s9.");
});

test("what was left out as stale is said when the request with the fresh entries is refused as a conflict", async () => {
  const { w, calls, state } = rig(["s1", "s2"], [new ApiError(409, "rev", "changed", { draft: { rev: "r9" } })]);
  w.edit([set(0, "A", 1)], { step: "s1" });
  state.base = "b1";
  w.edit([set(1, "B", 2)], { step: "s2" });
  await w.flush();
  assert.equal(calls.length, 1);
  assert.deepEqual(calls[0].ops.map((o) => o.path[3]), ["B"]);
  assert.equal(w.failure.reapply, true, "the fresh change waits for Apply again");
  assert.match(w.failure.text, /Apply again\./);
  assert.match(w.failure.text, /The running config changed, so this was not saved: A in step s1\./);
});

test("what was left out as stale is said when the request with the fresh entries fails for another reason", async () => {
  const { w, state, log } = rig(["s1", "s2"], [new ApiError(422, "yaml", "Bad YAML", { index: 0 })]);
  w.edit([set(0, "A", 1)], { step: "s1" });
  state.base = "b1";
  w.edit([set(1, "B", 2)], { step: "s2" });
  await w.flush();
  assert.equal(log.yamlErrors[0].message, "Bad YAML");
  assert.match(w.failure.text, /A in step s1/);
});

test("what was left out as stale is said once the retry with the password went through too", async () => {
  const r = asking([PW], [refusal("exists", "That file exists already.", 0)], ["s1", "s2"]);
  r.state.base = "b0";
  r.w.edit([hook(0, "x")], { step: "s1" });
  r.state.base = "b1";
  r.w.edit([hook(1, "y")], { step: "s2" });
  await r.w.flush();
  assert.equal(r.calls.length, 2);
  assert.equal(r.w.failure.text, "The running config changed, so this was not saved: URL in step s1.");
});

test("a refusal that says which setting it is about is shown under that setting, not under the op that carried it", async () => {
  const named = ["Steps", 4, "Annotate", "Watchlist", "URL"];
  const err = new ApiError(422, "exists", "That file exists already.", { index: 0, path: named });
  const { w, log } = rig(["s1"], [err]);
  w.edit([set(0, "A", 1)], { step: "s1" });
  await w.flush();
  assert.deepEqual(log.fieldErrors, [{ step: "s1", path: named, message: "That file exists already." }]);
});

test("the dialog is asked about the setting the refusal names", async () => {
  const named = ["Steps", 4, "Annotate", "Watchlist", "URL"];
  const err = new ApiError(422, "exists", "That file exists already.", { index: 0, path: named });
  const asked = [];
  const { w } = rig(["s1"], [err], { confirm: (q) => (asked.push(q), null) });
  w.edit([set(0, "A", 1)], { step: "s1" });
  await w.flush();
  assert.deepEqual(asked[0].path, named);
});

test("what waits for Apply again under another running config is dropped when the page takes the new one, and the page says so", async () => {
  const { w, calls, state } = rig();
  state.offline = true;
  w.edit([set(0, "A", "typed")], { step: "s1" });
  assert.equal(w.failure.reapply, true, "the change waits for Apply again");
  state.offline = false;
  // The same running config: nothing is swept.
  assert.equal(w.rebased(), false);
  assert.equal(w.refused.length, 1);
  state.base = "b1"; // another tab applied, and the page has read the new config
  assert.equal(w.rebased(), true);
  assert.equal(w.refused.length, 0);
  assert.equal(w.failure.text, "The running config changed, so this was not saved: A in step s1.");
  assert.ok(!w.failure.reapply, "Apply again is not offered for a change that will never be sent");
  await w.reapply();
  assert.equal(calls.length, 0, "nothing of it is sent");
});

test("a change made under the running config the page has now still waits after the sweep, with its notice and the dropped one's sentence", async () => {
  const { w, state } = rig();
  state.offline = true;
  w.edit([set(0, "A", "old")], { step: "s1" });
  state.base = "b1";
  w.edit([set(1, "B", "new")], { step: "s2" });
  assert.equal(w.refused.length, 2);
  assert.equal(w.rebased(), true);
  assert.deepEqual(w.refused.map((op) => op.value), ["new"]);
  assert.equal(w.failure.reapply, true);
  assert.equal(w.failure.text, "The program is not answering. The running config changed, so this was not saved: A in step s1.");
});

test("a refusal that names another setting hands the page the refused change too", async () => {
  const seen = [];
  const named = ["ACARSProcessorSettings", "Database", "SQLiteDatabasePath"];
  const err = new ApiError(422, "exists", "That file exists already.", { index: 0, path: named });
  const { w } = rig(["s1"], [err], { confirm: () => null, fieldError: (step, path, message, op) => seen.push({ path, message, op }) });
  const turnedOn = { op: "set", path: ["ACARSProcessorSettings", "Database", "Enabled"], value: true };
  w.edit([turnedOn], {});
  await w.flush();
  assert.deepEqual(seen, [{ path: named, message: "That file exists already.", op: turnedOn }]);
});

// ---------- The newest change of a setting is the one that counts ----------

const urlAt = (i) => ["Steps", i, "Send", "Webhook", "URL"];
const keyAt = (i) => ["Steps", i, "Send", "Webhook", "Key"];
const setAt = (path, value) => ({ op: "set", path, value });
const conflict = (rev = "r9") => new ApiError(409, "rev", "changed", { draft: { rev } });
const valuesOf = (calls) => calls.map((c) => c.ops.map((o) => o.path[o.path.length - 1] + "=" + o.value).join(","));

test("a value typed after a refused one takes its place: Apply again never sends the older one", async () => {
  for (const [name, answer] of [["another tab changed the draft", conflict()], ["the program did not answer", new ApiError(0, "timeout", "no answer")]]) {
    const { w, calls } = rig(["s1"], [answer]);
    w.edit([set(0, "A", 20)], { step: "s1" });
    await w.flush();
    assert.equal(w.failure.reapply, true, name);
    w.edit([set(0, "A", 40)], { step: "s1" });
    assert.deepEqual(w.unsent("s1").map((o) => o.value), [40], name + ": the box shows the newest");
    assert.equal(w.failure, null, name + ": nothing is left to apply again, so nothing offers it");
    await w.flush();
    assert.deepEqual(w.unsent("s1"), [], name);
    await w.reapply();
    assert.deepEqual(valuesOf(calls), ["A=20", "A=40"], name);
  }
});

test("only the setting that was typed again leaves what waits for Apply again", async () => {
  const { w, calls } = rig(["s1", "s2"], [conflict()]);
  w.edit([set(0, "A", 1)], { step: "s1" });
  w.edit([set(0, "B", 2)], { step: "s1" });
  w.edit([set(1, "A", 3)], { step: "s2" });
  await w.flush();
  w.edit([set(0, "A", 9)], { step: "s1" });
  await w.flush();
  assert.equal(w.failure.reapply, true, "two changes still wait");
  await w.reapply();
  assert.deepEqual(valuesOf(calls), ["A=1,B=2,A=3", "A=9", "B=2,A=3"]);
});

test("a setting typed again after its step moved is still the same setting", async () => {
  const { w, calls, state } = rig(["s1", "s2"], [conflict()]);
  w.edit([set(1, "A", 20)], { step: "s2" });
  await w.flush();
  state.view = makeView(["s2", "s1"]);
  w.edit([set(0, "A", 40)], { step: "s2" });
  await w.flush();
  await w.reapply();
  assert.deepEqual(valuesOf(calls), ["A=20", "A=40"]);
});

test("a value typed while the request with the older one is refused for another setting stays the newest", async () => {
  let open;
  const gate = new Promise((r) => (open = r));
  const sent = [];
  let first = true;
  const { w, log } = rig(["s1"], [], {
    api: async (rev, ops) => {
      sent.push(ops.map((o) => o.path[3] + "=" + o.value).join(","));
      if (first) {
        first = false;
        await gate;
        throw new ApiError(422, "op", "Not allowed.", { index: 1 });
      }
      return { draft: { rev: "r" + sent.length } };
    },
  });
  w.edit([set(0, "A", 12)], { step: "s1" });
  w.edit([set(0, "B", "bad")], { step: "s1" });
  w.edit([set(0, "C", 5)], { step: "s1" });
  const one = w.flush();
  await Promise.resolve();
  w.edit([set(0, "A", 123)], { step: "s1" });
  const two = w.flush(); // it waits behind the request that is refused
  assert.deepEqual(w.unsent("s1").filter((o) => o.path[3] === "A").at(-1).value, 123, "it is still not in the draft");
  open();
  await one;
  await two;
  await w.flush();
  assert.deepEqual(sent, ["A=12,B=bad,C=5", "C=5", "A=123"], "the older value of A does not go out again");
  assert.deepEqual(log.fieldErrors.map((e) => e.path[3]), ["B"]);
});

test("a sentence about a value that was typed over since is not put under the newer one", async () => {
  let open;
  const gate = new Promise((r) => (open = r));
  const { w, log } = rig(["s1"], [], {
    api: async (rev, ops) => {
      if (ops[0].value === "bad") {
        await gate;
        throw new ApiError(422, "op", "Not allowed.", { index: 0 });
      }
      return { draft: { rev: "r1" } };
    },
  });
  w.edit([set(0, "A", "bad")], { step: "s1" });
  const one = w.flush();
  await Promise.resolve();
  w.edit([set(0, "A", "good")], { step: "s1" });
  open();
  await one;
  await w.flush();
  assert.deepEqual(log.fieldErrors, []);
  assert.equal(w.failure, null);
});

test("two requests that fail in turn wait in the order they were typed, each setting once", async () => {
  let open;
  const gate = new Promise((r) => (open = r));
  const sent = [];
  let offline = false;
  const { w } = rig(["s1"], [], {
    offline: () => offline,
    api: async (rev, ops) => {
      sent.push(ops.map((o) => o.path[3] + "=" + o.value).join(","));
      if (sent.length > 1) return { draft: { rev: "r" + sent.length } };
      await gate;
      throw new ApiError(0, "timeout", "no answer");
    },
  });
  w.edit([set(0, "B", 1)], { step: "s1" });
  w.edit([set(0, "A", 20)], { step: "s1" });
  const one = w.flush();
  await Promise.resolve();
  offline = true;
  w.edit([set(0, "A", 40)], { step: "s1" }); // refused at once: the program does not answer
  open();
  await one;
  offline = false;
  await w.reapply();
  assert.deepEqual(sent, ["B=1,A=20", "B=1,A=40"]);
});

test("a setting put back to the running value does not come back with Apply again", async () => {
  const { w, calls } = rig(["s1"], [conflict()]);
  w.edit([set(0, "A", 20)], { step: "s1" });
  await w.flush();
  assert.equal(await w.run([{ op: "revert", path: p(0, "A") }], { step: "s1" }), true);
  await w.reapply();
  assert.deepEqual(calls.map((c) => c.ops[0].op), ["set", "revert"]);
  assert.equal(w.failure, null);
});

// ---------- A changed address and the secret entered for it ----------

const hold = (w, value = "https://new.example.test/", i = 0, step = "s1") => w.change([setAt(urlAt(i), value)], { step, field: { path: urlAt(i), sendsto: true, moved: true, stored: [keyAt(i)] } });
const enter = (w, value = "made-up-key", i = 0, step = "s1") => w.change([setAt(keyAt(i), value)], { step, secret: true, field: { path: keyAt(i) } });

test("a held address from before the running config changed is dropped at once, its demand goes, and the page names it", async () => {
  const { w, calls, log, state } = rig(["s1", "s2"]);
  hold(w);
  state.base = "b1";
  w.rebased();
  assert.equal(w.holding, false);
  assert.deepEqual(log.holds.map((h) => h.on), [true, false], "the box no longer asks for the secret");
  assert.equal(w.failure.text, "The running config changed, so this was not saved: URL in step s1.");
  assert.deepEqual(w.unsent("s1"), []);
  // Both are typed again under the new running config: they go together.
  hold(w);
  enter(w);
  await w.flush();
  assert.deepEqual(valuesOf(calls), ["URL=https://new.example.test/,Key=made-up-key"]);
});

test("a held address made under the running config the page has still waits after the page read it again", () => {
  const { w } = rig(["s1"]);
  hold(w);
  w.rebased();
  assert.equal(w.holding, true);
  assert.equal(w.failure, null);
});

test("an address the program refuses does not leave its secret to go out alone", async () => {
  const { w, calls, log } = rig(["s1"], [new ApiError(422, "op", "Not an address.", { index: 0 })]);
  hold(w, "nonsense");
  enter(w);
  await w.flush();
  await w.flush();
  assert.equal(log.fieldErrors.length, 1);
  assert.deepEqual(valuesOf(calls), ["URL=nonsense,Key=made-up-key"], "the key was entered for the refused address");
  assert.equal(w.refused.length, 0);
});

test("an address typed over after both were refused takes the secret entered for the old one with it", async () => {
  const { w, calls } = rig(["s1"], [conflict()]);
  hold(w, "https://one.example.test/");
  enter(w, "key-one");
  await w.flush();
  assert.equal(w.refused.length, 2);
  hold(w, "https://two.example.test/");
  assert.equal(w.refused.length, 0, "the key for the first address does not wait to be sent beside another one");
  await w.reapply();
  enter(w, "key-two");
  await w.flush();
  assert.deepEqual(valuesOf(calls), ["URL=https://one.example.test/,Key=key-one", "URL=https://two.example.test/,Key=key-two"]);
});

test("a secret the program refuses is told under its own box, and its address asks for it again", async () => {
  const needed = new ApiError(409, "secret_needed", "Enter it again.", { index: 0, paths: [keyAt(0)] });
  const { w, calls, log } = rig(["s1"], [new ApiError(422, "op", "Not a key.", { index: 1 }), needed]);
  hold(w);
  enter(w, "bad");
  await w.flush();
  await w.flush();
  assert.deepEqual(log.fieldErrors.map((e) => e.path[4]), ["Key"]);
  assert.deepEqual(valuesOf(calls), ["URL=https://new.example.test/,Key=bad", "URL=https://new.example.test/"]);
  assert.equal(w.holding, true, "the program asked for the key of the new address, and the page asks again");
});

test("an address that needs its secret and was typed over meanwhile starts no hold of its own", async () => {
  let open;
  const gate = new Promise((r) => (open = r));
  const { w, log } = rig(["s1"], [], {
    api: async (rev, ops) => {
      if (ops[0].value !== "https://old.example.test/") {
        await gate;
        throw new ApiError(409, "secret_needed", "Enter it again.", { index: 0, paths: [keyAt(0)] });
      }
      return { draft: { rev: "r1" } };
    },
  });
  w.edit([setAt(urlAt(0), "https://new.example.test/")], { step: "s1" });
  const one = w.flush();
  await Promise.resolve();
  w.edit([setAt(urlAt(0), "https://old.example.test/")], { step: "s1" }); // put back
  open();
  await one;
  await w.flush();
  assert.equal(w.holding, false);
  assert.deepEqual(log.holds, []);
});

// ---------- Is everything that was typed in the draft? (Apply asks) ----------

test("settle sends what waits and says whether the draft has all of it", async () => {
  const { w, calls } = rig();
  w.edit([set(0, "A", 1)], { step: "s1" });
  assert.equal(await w.settle(), true);
  assert.equal(calls.length, 1);
  assert.equal(await w.settle(), true, "nothing waits");
});

test("settle says no after a request that was already on its way is refused, and as long as its change waits", async () => {
  const { w } = rig(["s1"], [new ApiError(409, "rev", "", { draft: { rev: "r9" } })]);
  w.edit([set(0, "A", 1)], { step: "s1" });
  w.flush(); // the pause after typing is over: the request is on its way when Apply is pressed
  assert.equal(await w.settle(), false);
  assert.equal(await w.settle(), false, "the change still waits for Apply again");
  await w.reapply();
  assert.equal(await w.settle(), true);
});

test("settle goes on to the other changes of a refused request, and still says no", async () => {
  const { w, calls } = rig(["s1"], [new ApiError(422, "op", "Not allowed.", { index: 0 })]);
  w.edit([set(0, "A", 1), set(0, "B", 2)], { step: "s1" });
  assert.equal(await w.settle(), false);
  assert.deepEqual(calls.map((c) => c.ops.map((o) => o.path[3])), [["A", "B"], ["B"]]);
  assert.equal(w.working, false);
});

test("settle says no while a change waits for a secret", async () => {
  const { w } = rig(["s1"]);
  hold(w);
  assert.equal(await w.settle(), false);
});

// ---------- The YAML of a step ----------

const yamlOp = (i, yaml) => ({ op: "setStepYAML", index: i, yaml });

/** The steps with a file and a YAML text, as the page has them: what the program answers is what the page takes. */
function withFiles(steps) {
  const s = { steps, busy: null, bad: null, sent: [] };
  const view = () => ({ steps: s.steps.map((x, index) => ({ ...x, index })), byId: Object.fromEntries(s.steps.map((x, index) => [x.id, { ...x, index }])), byRunningId: {} });
  const over = {
    view,
    api: async (rev, ops) => {
      s.sent.push(ops);
      if (s.busy) throw s.busy;
      const next = structuredClone(s.steps);
      ops.forEach((op, index) => {
        if (op.op === "setStepYAML") {
          if (op.yaml.includes("[")) throw new ApiError(422, "yaml", "bad indent", { index, line: 5 });
          next[op.index] = { ...next[op.index], yaml: op.yaml, file: { Filter: JSON.parse(op.yaml.split("#")[0]) } };
        } else {
          next[op.path[1]].file.Filter[op.path[3]] = op.value;
          next[op.path[1]].yaml = JSON.stringify(next[op.path[1]].file.Filter);
        }
      });
      return { draft: { rev: "r" + s.sent.length, next } };
    },
    onDraft: (draft) => (s.steps = draft.next),
  };
  return { s, over };
}
const oneStep = () => withFiles([{ id: "s1", yaml: '{"A":1,"B":1}', file: { Filter: { A: 1, B: 1 } } }]);
const busy = () => new ApiError(409, "busy", "The program is busy.");

test("a step's YAML that was not saved is kept when the step gets a newer change, and never goes out over it", async () => {
  const { s, over } = oneStep();
  const { w } = rig(["s1"], [], over);
  s.busy = busy();
  await w.run([yamlOp(0, '{"A":9,"B":1}')], { step: "s1", from: s.steps[0].yaml });
  assert.ok(w.failure.reapply);
  s.busy = null;
  w.edit([set(0, "B", 2)], { step: "s1" });
  await w.flush();
  const kept = w.yamlOf("s1");
  assert.deepEqual([kept.text, kept.waits, kept.from], ['{"A":9,"B":1}', true, '{"A":1,"B":1}']);
  assert.equal(await w.settle(), false, "the draft does not have all that was typed");
  await w.reapply();
  assert.deepEqual(s.steps[0].file.Filter, { A: 1, B: 2 }, "the older text took nothing back");
  await w.run([yamlOp(0, '{"A":9,"B":2}')], { step: "s1" });
  assert.equal(w.yamlOf("s1"), null, "a newer YAML of the step takes its place");
  assert.equal(await w.settle(), true);
});

test("a step's YAML with an error is kept through a newer change of the step, with the program's line", async () => {
  const { s, over } = oneStep();
  const { w, log } = rig(["s1"], [], over);
  await w.run([yamlOp(0, "a: [")], { step: "s1" });
  assert.deepEqual(log.yamlErrors, [{ step: "s1", line: 5, message: "bad indent" }]);
  w.edit([set(0, "B", 2)], { step: "s1" });
  await w.flush();
  const kept = w.yamlOf("s1");
  assert.deepEqual([kept.text, kept.line, kept.message, kept.waits], ["a: [", 5, "bad indent", true]);
  assert.equal(await w.settle(), false);
  w.dropYAML("s1");
  assert.equal(w.yamlOf("s1"), null);
  assert.equal(await w.settle(), true);
  assert.equal(s.sent.length, 2);
});

test("a value that waits for 'Apply again' still waits after the step's YAML was saved without it", async () => {
  const { s, over } = oneStep();
  const { w } = rig(["s1"], [], over);
  s.busy = busy();
  w.edit([set(0, "B", 7)], { step: "s1" });
  await w.flush();
  s.busy = null;
  await w.run([yamlOp(0, '{"A":1,"B":1}# a comment')], { step: "s1" });
  assert.deepEqual(w.refused, [set(0, "B", 7)]);
  assert.ok(w.failure.reapply);
  await w.reapply();
  assert.equal(s.steps[0].file.Filter.B, 7);
});

test("a value that waits is given up, and named, when the YAML that was saved changed that very setting", async () => {
  for (const [yaml, said] of [['{"A":1,"B":3}', /B in step s1/], ['{"A":1}', /B in step s1/], ['{"A":1,"B":7}', null]]) {
    const { s, over } = oneStep();
    const { w } = rig(["s1"], [], over);
    s.busy = busy();
    w.edit([set(0, "B", 7)], { step: "s1" });
    await w.flush();
    s.busy = null;
    await w.run([yamlOp(0, yaml)], { step: "s1" });
    assert.deepEqual(w.refused, [], yaml);
    if (said) assert.match(w.failure.text, said);
    else assert.equal(w.failure, null, "the draft has the value: nothing was given up");
  }
});

test("'Apply again' with a value and a newer YAML of its step loses neither", async () => {
  const { s, over } = oneStep();
  const { w } = rig(["s1"], [], over);
  s.busy = busy();
  w.edit([set(0, "B", 7)], { step: "s1" });
  await w.flush();
  await w.run([yamlOp(0, '{"A":4,"B":1}')], { step: "s1" });
  assert.equal(w.refused.length, 2);
  await w.reapply();
  assert.equal(w.refused.length, 2, "still busy: both go on waiting");
  s.busy = null;
  assert.equal(await w.reapply(), true);
  assert.deepEqual(s.steps[0].file.Filter, { A: 4, B: 7 });
  assert.equal(w.failure, null);
});

test("what 'Apply again' gives up is still named when the rest of it has gone out", async () => {
  const { s, over } = oneStep();
  const { w } = rig(["s1"], [], over);
  s.busy = busy();
  w.edit([set(0, "A", 5)], { step: "s1" });
  w.edit([set(0, "B", 7)], { step: "s1" });
  await w.flush();
  await w.run([yamlOp(0, '{"A":1,"B":3}')], { step: "s1" });
  s.busy = null;
  assert.equal(await w.reapply(), false);
  assert.deepEqual(s.steps[0].file.Filter, { A: 5, B: 3 });
  assert.equal(w.failure.text, "Its place changed: B in step s1.");
  assert.equal(await w.settle(), false, "it says so once");
  assert.equal(await w.settle(), true);
});

test("a step's YAML that fails while a newer change of the step waits is told, and settle says no", async () => {
  const { s, over } = oneStep();
  let open;
  const gate = new Promise((r) => (open = r));
  const { w } = rig(["s1"], [], { ...over, api: async (rev, ops) => {
    if (ops[0].op === "setStepYAML") {
      await gate;
      throw busy();
    }
    return over.api(rev, ops);
  } });
  const saving = w.run([yamlOp(0, '{"A":9,"B":1}')], { step: "s1" });
  await new Promise((r) => setImmediate(r));
  w.edit([set(0, "B", 2)], { step: "s1" });
  open();
  await saving;
  assert.match(w.failure.text, /busy/);
  assert.equal(await w.settle(), false);
  assert.equal(w.yamlOf("s1").text, '{"A":9,"B":1}');
  assert.equal(s.steps[0].file.Filter.B, 2);
});

test("a newer YAML of a step leaves the changes that wait for other steps alone", async () => {
  const { w, calls } = rig(["s1", "s2"], [conflict()]);
  w.edit([set(1, "A", 1)], { step: "s2" });
  await w.flush();
  await w.run([yamlOp(0, "new")], { step: "s1" });
  await w.reapply();
  assert.deepEqual(calls.at(-1).ops, [set(1, "A", 1)]);
});

test("what a refused YAML said comes with the refusal, and the text of one that waits can be read", async () => {
  const got = [];
  const { w } = rig(["s1"], [new ApiError(422, "yaml", "bad", { index: 0, line: 1 }), conflict()], { yamlError: (step, e, op) => got.push([step, e.line, op.yaml]) });
  await w.run([yamlOp(0, "a: [")], { step: "s1" });
  assert.deepEqual(got, [["s1", 1, "a: ["]]);
  await w.run([yamlOp(0, "a: 1")], { step: "s1" });
  assert.equal(w.yamlOf("s1").text, "a: 1");
  assert.equal(w.refused.length, 1);
});

test("the kept YAML of a step goes with the step, and with the running config it was typed under, which is said", async () => {
  const { w, state } = rig(["s1", "s2"], [new ApiError(422, "yaml", "bad", { index: 0 }), new ApiError(422, "yaml", "bad", { index: 0 }), new ApiError(422, "yaml", "bad", { index: 0 })], { describe: (op, step) => op.op + " of " + step });
  await w.run([yamlOp(0, "a: [")], { step: "s1" });
  w.forget("s1");
  assert.equal(w.yamlOf("s1"), null);
  assert.equal(w.failure, null, "the person took the step out: there is nothing to say");
  await w.run([yamlOp(0, "a: [")], { step: "s1" });
  state.view = makeView(["s2"]);
  w.prune();
  assert.match(w.failure.text, /gone/);
  await w.run([yamlOp(0, "a: [")], { step: "s2" });
  state.base = "b1";
  w.rebased();
  assert.match(w.failure.text, /setStepYAML of s2/);
  assert.equal(await w.settle(), false, "it says so once");
  assert.equal(await w.settle(), true);
});

// ---------- What waits for a secret, and newer changes ----------

const method = (value) => setAt(["Steps", 0, "Send", "Webhook", "Method"], value);

test("a step's YAML that needs a secret again is kept in its box, which names the secret: no box of the form waits for it", async () => {
  const { w, log } = rig(["s1"], [new ApiError(422, "secret_needed", "again", { index: 0, paths: [keyAt(0)] })]);
  await w.run([yamlOp(0, "URL: new")], { step: "s1" });
  assert.equal(w.holding, false);
  assert.deepEqual([w.yamlOf("s1").text, w.yamlOf("s1").message], ["URL: new", "Enter in the text: Key in step s1."]);
  assert.equal(log.yamlErrors.length, 1);
  assert.equal(await w.settle(), false);
});

test("an address, a YAML of its step and the secret of the address are not asked for again and again", async () => {
  const asked = [];
  const { w } = rig(["s1"], [], {
    api: async (rev, ops) => {
      asked.push(ops.map((o) => (o.path ? o.path.at(-1) : o.op)).join());
      assert.ok(asked.length < 10, "the same request over and over: " + asked[0]);
      if (asked.at(-1) === "URL") throw new ApiError(422, "secret_needed", "again", { index: 0, paths: [keyAt(0)] });
      return { draft: { rev: "r" + asked.length } };
    },
  });
  w.edit([setAt(urlAt(0), "https://new.example.test/")], { step: "s1" });
  w.edit([yamlOp(0, "a: 1")], { step: "s1" });
  w.edit([setAt(keyAt(0), "made-up-key")], { step: "s1" });
  await w.settle();
  assert.deepEqual(asked, ["URL", "setStepYAML", "URL,Key"]);
  assert.equal(await w.settle(), true);
});

test("a held change that was typed again since does not go out with the secret", async () => {
  const needed = new ApiError(409, "secret_needed", "Enter it again.", { index: 0, paths: [keyAt(0)] });
  const { w, calls } = rig(["s1"], [needed]);
  w.edit([setAt(urlAt(0), "https://new.example.test/")], { step: "s1" });
  w.edit([method("PUT")], { step: "s1" });
  await w.flush();
  assert.equal(w.held.length, 2);
  w.edit([method("PATCH")], { step: "s1" });
  await w.flush();
  assert.deepEqual(w.held.map((o) => o.value), ["https://new.example.test/"]);
  enter(w);
  await w.flush();
  assert.deepEqual(valuesOf(calls), ["URL=https://new.example.test/,Method=PUT", "Method=PATCH", "URL=https://new.example.test/,Key=made-up-key"]);
});

test("when the address is put back, what was held with it goes out and the secret is no longer asked for", async () => {
  const back = { op: "revert", path: urlAt(0) };
  for (const put of [(w) => w.change([setAt(urlAt(0), "https://old.example.test/")], { step: "s1", field: { path: urlAt(0), sendsto: true, moved: false } }), (w) => w.edit([back], { step: "s1" })]) {
    const { w, calls } = rig(["s1"], [new ApiError(409, "secret_needed", "Enter it again.", { index: 0, paths: [keyAt(0)] })]);
    w.edit([setAt(urlAt(0), "https://new.example.test/")], { step: "s1" });
    w.edit([method("PUT")], { step: "s1" });
    await w.flush();
    put(w);
    assert.equal(w.holding, false);
    await w.flush();
    assert.deepEqual(calls.at(-1).ops.map((o) => o.path[4]).sort(), ["Method", "URL"]);
    assert.equal(calls.length, 2);
  }
});

test("a secret that no box of the page can take: the change is named when it is given up", async () => {
  const words = { demandable: () => [], say: (key, vars) => key + ": " + (vars && vars.what) };
  const { w } = rig(["s1"], [new ApiError(409, "secret_needed", "Enter it again.", { index: 0, paths: [keyAt(0)] })], words);
  w.edit([setAt(urlAt(0), "https://new.example.test/")], { step: "s1" });
  await w.flush();
  assert.equal(w.failure.text, "secretAgain: URL in step s1");
});

test("changes of other steps do not wait for the secret one step needs, and are not dropped with it", async () => {
  const { w, calls } = rig(["s1", "s2"], [new ApiError(409, "secret_needed", "Enter it again.", { index: 0, paths: [keyAt(0)] })]);
  w.edit([setAt(urlAt(0), "https://new.example.test/")], { step: "s1" });
  w.edit([method("PUT")], { step: "s1" });
  w.edit([set(1, "A", 7)], { step: "s2" });
  await w.flush();
  assert.deepEqual(w.held.map((o) => o.path.at(-1)), ["URL", "Method"]);
  await w.flush();
  assert.deepEqual(valuesOf(calls).at(-1), "A=7");
  w.forget("s1");
  assert.equal(await w.settle(), true, "nothing of step 2 was lost");
});

test("a tab that is only hidden asks for the password when the program wants it", async () => {
  const seen = [];
  let answers = 0;
  const { w } = rig(["s1"], [], {
    api: async (rev, ops, opts) => {
      seen.push(opts);
      if (++answers === 1) throw new ApiError(422, "reference", "", { index: 0 });
      return { draft: { rev: "r1" } };
    },
    confirm: async () => "made-up-word",
  });
  w.edit([set(0, "A", "file:/made/up")], { step: "s1" });
  assert.equal(await w.flush({ keepalive: true }), true);
  assert.deepEqual(seen, [{ keepalive: true }, { keepalive: true, password: "made-up-word" }]);
});

test("a change that is not a setting's is told as waiting too, with its step", async () => {
  const move = { op: "moveStep", from: 1, to: 0 };
  const { w } = rig(["s1", "s2"], [conflict()]);
  await w.run([move], { step: "s2" });
  assert.deepEqual(w.waiting, [{ op: move, step: "s2" }]);
  assert.equal(await w.settle(), false);
});

for (const [what, answers, then] of [
  ["the program refuses", [new ApiError(422, "op", "That cannot be done.", { index: 0 })], () => {}],
  ["the program cannot take", [], (state) => (state.readonly = "the file is read-only")],
]) {
  test(`a change of the step list that ${what} leaves 'Apply again' for the one that waits`, async () => {
    const move = { op: "moveStep", from: 1, to: 0 };
    const { w, calls, state } = rig(["s1", "s2"], [conflict(), ...answers]);
    await w.run([move], { step: "s2" });
    then(state);
    await w.run([{ op: "insertStep", index: 0, step: {} }]);
    assert.deepEqual(w.waiting, [{ op: move, step: "s2" }]);
    assert.notEqual(w.failure.text, "Apply again.", "the notice is about the newer change");
    assert.equal(w.failure.reapply, true);
    state.readonly = "";
    assert.equal(await w.reapply(), true);
    assert.deepEqual(calls.at(-1).ops, [move]);
    assert.equal(await w.settle(), true);
  });
}

test("the changes of a step that are not in the draft are listed in the order they were made, taken-out ones and rows too", async () => {
  const zones = ["Steps", 0, "Filter", "Zones"];
  const { w } = rig(["s1"], [conflict()]);
  const ops = [{ op: "insertItem", path: zones, index: 0, value: {} }, { op: "set", path: [...zones, 0, "Lat"], value: 1 }, { op: "unset", path: p(0, "A") }];
  for (const op of ops) w.edit([op], { step: "s1" });
  await w.flush();
  w.edit([set(0, "B", 1)], { step: "s1" });
  assert.deepEqual(w.unsent("s1"), [...ops, set(0, "B", 1)]);
});

test("the program's reason for a refused change of the step list is not lost when the request had other changes", async () => {
  const insert = { op: "insertStep", index: 0, step: {} };
  for (const [other, asked] of [[set(0, "A", 1), 2], [{ op: "moveStep", from: 1, to: 0 }, 1]]) {
    const { w, calls } = rig(["s1", "s2"], [new ApiError(422, "op", "Made up: too many steps.", { index: 0 })]);
    w.edit([insert]);
    w.edit([other], { step: other.path ? "s1" : "s2" });
    await w.flush();
    await w.flush();
    assert.equal(calls.length, asked);
    assert.match(w.failure.text, /Made up: too many steps\./);
    assert.equal(w.failure.reapply, !other.path, "only a change that waits is offered again");
    if (w.failure.reapply) await w.reapply();
    w.edit([set(0, "B", 1)], { step: "s1" });
    await w.flush();
    assert.equal(w.failure, null, "it goes with the next write that goes through");
  }
});

// ---------- The rows of a list ----------

const zonesAt = ["Steps", 0, "Filter", "Zones"];
const zone = (i, value, key = "Name") => ({ op: "set", path: [...zonesAt, i, key], value });
const rowOp = (op, at) => ({ op: op + "Item", path: zonesAt, ...at });
const placesOf = (call) => call.ops.map((o) => (o.op === "set" ? o.path[4] + "=" + o.value : o.op));

test("a place in a list follows its row through a row added, moved or deleted", () => {
  const at = (i) => ["Zones", i, "Name"];
  const after = (i, op) => (pathAfter(at(i), { path: ["Zones"], ...op }) || [])[1];
  assert.deepEqual([0, 1, 2, 3].map((i) => after(i, { op: "deleteItem", index: 1 })), [0, undefined, 1, 2]);
  assert.deepEqual([0, 1, 2].map((i) => after(i, { op: "insertItem", index: 1 })), [0, 2, 3]);
  assert.deepEqual([0, 1, 2, 3].map((i) => after(i, { op: "moveItem", from: 0, to: 2 })), [2, 0, 1, 3]);
  assert.deepEqual([0, 1, 2, 3].map((i) => after(i, { op: "moveItem", from: 2, to: 0 })), [1, 2, 0, 3]);
  for (const other of [["Zones"], ["Other", 1, "Name"]]) assert.equal(pathAfter(other, { op: "deleteItem", path: ["Zones"], index: 0 }), other);
});

for (const [what, op, want] of [
  ["deleted above it", rowOp("delete", { index: 0 }), "2=typed,deleteItem"],
  ["added above it", rowOp("insert", { index: 0, value: {} }), "2=typed,insertItem"],
  ["moved", rowOp("move", { from: 2, to: 0 }), "2=typed,moveItem"],
  ["deleted itself", rowOp("delete", { index: 2 }), "2=typed,deleteItem"],
]) {
  test("a change of the rows of a list goes out after a value in it that waits for 'Apply again': " + what, async () => {
    const { w, calls } = rig(["s1"], [conflict()]);
    w.edit([zone(2, "typed")], { step: "s1" });
    await w.flush();
    w.edit([op], { step: "s1" });
    await w.flush();
    assert.equal(calls.length, 1, "it waits with the value");
    assert.equal(w.refused.length, 2);
    assert.equal(await w.reapply(), true);
    assert.deepEqual(placesOf(calls[1]).join(), want);
  });
}

test("a value refused while a row above it is being deleted is told under its row, and what waits goes out in the order it was made", async () => {
  for (const [answer, told, later] of [[new ApiError(422, "op", "Too long.", { index: 0 }), [1], ["deleteItem,2=another row's"]], [conflict(), [], []]]) {
    const { w, calls, log } = rig(["s1"], [answer]);
    w.edit([zone(2, "typed")], { step: "s1" });
    const first = w.flush();
    w.edit([rowOp("delete", { index: 0 })], { step: "s1" });
    w.edit([zone(2, "another row's")], { step: "s1" });
    await first;
    await w.flush();
    assert.deepEqual(log.fieldErrors.map((e) => e.path[4]), told);
    assert.deepEqual(calls.slice(1).map((c) => placesOf(c).join()), later);
    if (!later.length) await w.reapply();
    assert.deepEqual(placesOf(calls[1]).join(), later[0] || "2=typed,deleteItem,2=another row's");
  }
});

test("a change in a list whose deleted row waits for 'Apply again' waits with it, and goes out after it", async () => {
  const { w, calls } = rig(["s1"], [conflict()]);
  w.edit([rowOp("delete", { index: 0 })], { step: "s1" });
  await w.flush();
  w.edit([zone(1, "typed")], { step: "s1" });
  w.edit([set(0, "A", 1)], { step: "s1" });
  assert.equal(await w.flush(), false);
  assert.deepEqual(calls.slice(1).map((c) => c.ops), [[set(0, "A", 1)]], "a setting outside the list goes out");
  assert.ok(w.failure.reapply);
  assert.equal(await w.reapply(), true);
  assert.deepEqual(placesOf(calls[2]), ["deleteItem", "1=typed"]);
});

test("the list put back as it runs takes the rows that waited with it", async () => {
  const { w, calls } = rig(["s1"], [conflict()]);
  w.edit([rowOp("delete", { index: 0 })], { step: "s1" });
  await w.flush();
  w.edit([{ op: "revert", path: zonesAt }], { step: "s1" });
  assert.equal(await w.settle(), true);
  assert.deepEqual(calls[1].ops.map((o) => o.op), ["revert"]);
});

const providersAt = ["Steps", 0, "Annotate", "ADSB", "Providers"];
const inProvider = (i, key) => [...providersAt, i, key];
/** The address of provider i is changed: it is held until its key is entered again. */
const heldProvider = (r, i) => r.w.change([setAt(inProvider(i, "URL"), "https://new.example.test/")], { step: "s1", field: { path: inProvider(i, "URL"), sendsto: true, moved: true, stored: [inProvider(i, "Key")] } });
const deleteProvider = (w, index) => w.change([{ op: "deleteItem", path: providersAt, index }], { step: "s1", field: { path: providersAt } });

test("a row deleted above an address that waits for its secret goes out with it, and the program says again what it needs", async () => {
  const again = (i) => new ApiError(422, "secret_needed", "again", { index: 0, paths: [inProvider(i, "Key")] });
  const r = rig(["s1"], [again(0)]);
  heldProvider(r, 1);
  deleteProvider(r.w, 0);
  assert.deepEqual(r.w.heldPaths("s1"), [inProvider(0, "Key")], "the box that asks follows its row");
  await r.w.flush();
  assert.deepEqual(r.w.heldPaths("s1"), [inProvider(0, "Key")]);
  r.w.change([setAt(inProvider(0, "Key"), "made-up")], { step: "s1", secret: true, field: { path: inProvider(0, "Key") } });
  assert.equal(await r.w.settle(), true);
  assert.deepEqual(r.calls.at(-1).ops.map((o) => o.op + " " + o.path.slice(5).join(".")), ["set 1.URL", "deleteItem ", "set 0.Key"]);
});

test("an address goes out when the row whose secret it needed again is deleted", async () => {
  const r = rig(["s1"]);
  heldProvider(r, 1);
  deleteProvider(r.w, 1);
  assert.equal(await r.w.settle(), true, "nothing waits for the secret of a row that is not there");
  const headers = ["Steps", 0, "Send", "Webhook", "Headers"];
  const { w, calls } = rig(["s1"]);
  w.change([setAt(urlAt(0), "https://new.example.test/")], { step: "s1", field: { path: urlAt(0), sendsto: true, moved: true, stored: [[...headers, 0, "Value"]] } });
  w.change([{ op: "deleteItem", path: headers, index: 0 }], { step: "s1", field: { path: headers } });
  assert.equal(await w.settle(), true);
  assert.deepEqual(calls.flatMap((c) => c.ops).map((o) => o.op + " " + o.path.at(-1)), ["set URL", "deleteItem Headers"]);
});

/** A writer over a program that does what it is asked, with one step, s1. Its settings are `file`. */
function program(file) {
  const s = { rev: 1, steps: [{ id: "s1", file }], said: [] }; // said: what the next requests are answered with: an ApiError, or "lost" (it is done, and no answer comes)
  let page = null;
  const take = () => (page = structuredClone(s));
  take();
  const r = rig(["s1"], [], {
    rev: () => "r" + page.rev,
    view: () => ({ steps: page.steps, byId: Object.fromEntries(page.steps.map((x) => [x.id, x])), byRunningId: {} }),
    api: async (rev, ops) => {
      r.sent.push(ops);
      const how = s.said.shift();
      if (rev !== "r" + s.rev) throw new ApiError(409, "rev", "changed", { draft: {} });
      if (how instanceof Error) throw how;
      for (const op of ops) {
        const step = s.steps[op.path ? op.path[1] : op.index];
        step.file = op.op === "setStepYAML" ? JSON.parse(op.yaml) : applyOpIn(step.file, op.path.slice(2), op);
      }
      s.rev++;
      if (how === "lost") throw noAnswer();
      return { draft: {} };
    },
    onDraft: take,
    describe: (op, step) => (op.path ? op.path.slice(2).join(".") : op.op) + " in " + step,
  });
  r.sent = [];
  /** Another tab, or the program itself, writes the draft, and the page hears of it. */
  const elsewhere = (fn) => {
    fn(s);
    s.rev++;
    take();
    r.w.prune();
  };
  return { ...r, s, elsewhere, step: () => s.steps[0].file, type: (path, value) => r.w.edit([{ op: "set", path: ["Steps", 0, ...path], value }], { step: "s1" }), row: (path, op) => r.w.edit([{ path: ["Steps", 0, ...path], ...op }], { step: "s1" }) };
}
const secret = { $secret: "set" };

test("a row that was deleted, with its answer lost, is not shown as deleted twice, and the next value goes into its own row", async () => {
  const { w, s, elsewhere, step, type, row } = program({ Zones: [{ Name: "one" }, { Name: "two" }, { Name: "three" }] });
  s.said = ["lost"];
  row(["Zones"], { op: "deleteItem", index: 0 });
  await w.flush();
  assert.equal(w.unsent("s1").length, 1);
  elsewhere(() => {});
  assert.deepEqual(w.unsent("s1"), [], "the page draws the two rows that are left");
  assert.equal(w.failure.text, "It may be in the draft: Zones in s1.");
  type(["Zones", 1, "Name"], "44");
  assert.equal(await w.settle(), true);
  assert.deepEqual(step().Zones, [{ Name: "two" }, { Name: "44" }]);
});

test("'Apply again' while a change waits its turn sends both in the order they were made", async () => {
  const { w, s, step, type, row } = program({ A: 0, Zones: [{ Name: "one" }, { Name: "two" }, { Name: "three" }] });
  s.said = [busy()];
  row(["Zones"], { op: "deleteItem", index: 0 });
  await w.flush();
  type(["A"], 1);
  const first = w.flush();
  type(["Zones", 0, "Name"], "typed"); // in the row that was the second
  w.flush();
  const again = w.reapply();
  await first;
  await again;
  assert.equal(await w.settle(), true);
  assert.deepEqual(step(), { A: 1, Zones: [{ Name: "typed" }, { Name: "three" }] });
});

test("a value that waits in a list is given up, and named, when the YAML of the step or another tab changed its rows", async () => {
  const file = { Webhook: { URL: "https://made-up.example.test/", Headers: [{ Name: "X-A", Value: secret }, { Name: "X-B", Value: secret }] } };
  const other = { Webhook: { ...file.Webhook, Headers: [{ Name: "X-B", Value: secret }, { Name: "X-C", Value: secret }] } };
  for (const change of [(r) => r.w.run([{ op: "setStepYAML", index: 0, yaml: JSON.stringify(other) }], { step: "s1" }), (r) => r.elsewhere((s) => (s.steps[0].file = other))]) {
    const r = program(file);
    r.s.said = [busy()];
    r.type(["Webhook", "Headers", 1, "Value"], "the secret of X-B");
    await r.w.flush();
    await change(r);
    assert.deepEqual(r.w.refused, []);
    assert.equal(r.w.failure.text, "Its place changed: Webhook.Headers.1.Value in s1.");
    await r.w.reapply();
    assert.deepEqual(r.step().Webhook.Headers, other.Webhook.Headers);
  }
});

test("a secret that waits is given up, and named, when the address it was typed for is another one", async () => {
  const r = program({ Hook: { URL: "https://one.example.test/", Key: secret }, A: 0 });
  r.s.said = [busy()];
  r.type(["Hook", "Key"], "typed");
  await r.w.flush();
  r.elsewhere((s) => (s.steps[0].file.A = 1));
  assert.equal(r.w.refused.length, 1, "another setting is no reason");
  r.elsewhere((s) => (s.steps[0].file.Hook.URL = "https://two.example.test/"));
  assert.equal(r.w.failure.text, "Its place changed: Hook.Key in s1.");
  assert.equal(await r.w.reapply(), true);
  assert.equal(r.sent.length, 1);
  assert.equal(await r.w.settle(), true);
});

test("a secret typed for an address of one's own that is refused, or changed elsewhere before both went out, goes nowhere", async () => {
  const r = program({ Hook: { URL: "https://one.example.test/", Key: null } });
  r.s.said = [busy()];
  r.type(["Hook", "URL"], "https://mine.example.test/");
  r.type(["Hook", "Key"], "typed");
  await r.w.flush();
  r.elsewhere((s) => (s.steps[0].file.Hook.URL = "https://two.example.test/"));
  assert.equal(await r.w.reapply(), true, "the address goes under its own name, and the secret with it");
  assert.deepEqual(r.step().Hook, { URL: "https://mine.example.test/", Key: "typed" });
  r.s.said = [new ApiError(422, "op", "Not an address.", { index: 0 })];
  r.type(["Hook", "URL"], "nonsense");
  r.type(["Hook", "Key"], "for nonsense");
  await r.w.flush();
  assert.equal(r.step().Hook.Key, "typed");
  assert.equal(r.w.failure.text, "Its place changed: Hook.Key in s1.");
});

test("what waits for an added step is named when the step has another number after the program was started again", async () => {
  const r = program({ A: 0 });
  r.elsewhere((s) => s.steps.push({ id: "n1", file: { A: 0 } }));
  r.s.said = [busy()];
  r.w.edit([{ op: "set", path: ["Steps", 1, "A"], value: 7 }], { step: "n1" });
  await r.w.flush();
  r.s.steps[1].id = "n900"; // the stream has not told of it
  r.type(["A"], 1);
  await r.w.flush();
  assert.equal(r.w.failure.text, "The step is gone: A in n1.");
  assert.deepEqual(r.s.steps.map((x) => x.file.A), [1, 0]);
});

test("a change typed in a form that shows another draft goes nowhere when its place depends on it", async () => {
  const r = program({ A: 0, Zones: [{ Name: "one" }, { Name: "two" }] });
  const draft = "r1";
  r.elsewhere((s) => s.steps[0].file.Zones.shift());
  const edit = (path, value) => r.w.edit([{ op: "set", path: ["Steps", 0, ...path], value }], { step: "s1", draft });
  assert.equal(edit(["Zones", 0, "Name"], "typed"), false);
  assert.equal(r.w.failure.text, "Its place changed: Zones.0.Name in s1.");
  assert.equal(edit(["A"], 1), true, "a setting goes by its own name");
  assert.equal(await r.w.settle(), true);
  assert.deepEqual(r.step(), { A: 1, Zones: [{ Name: "two" }] });
});

test("the page is told which changes were given up, once, before it is told that something changed", async () => {
  const told = [];
  const r = rig(["s1", "s2"], [conflict()], { onGivenUp: (changes) => told.push(changes.map((c) => c.step)), onChange: () => told.push("change") });
  r.w.edit([set(0, "A", 1)], { step: "s1" });
  r.w.edit([set(1, "A", 1)], { step: "s2" });
  await r.w.flush();
  r.state.view = makeView(["s2"]);
  told.length = 0;
  r.w.prune();
  r.w.prune();
  assert.deepEqual(told, [["s1"], "change", "change"]);
});

test("a step that was deleted or reverted takes what waited for it along, and the notice with the last of it", async () => {
  const { w, calls } = rig(["s1", "s2"], [conflict()]);
  w.edit([set(0, "A", 1)], { step: "s1" });
  w.edit([set(1, "A", 1)], { step: "s2" });
  await w.flush();
  w.forget("s1");
  assert.deepEqual(w.refused, [set(1, "A", 1)]);
  assert.ok(w.failure);
  w.forget("s2");
  assert.equal(w.failure, null);
  assert.equal(await w.settle(), true);
  assert.equal(calls.length, 1);
});

test("a conflict that says the draft is gone reads the config again: the running one has another revision now", async () => {
  const { w, log, state } = rig(["s1"], [new ApiError(409, "rev", "", { draft: null })], {
    reload: async () => {
      log.reloads++;
      state.rev = "run2";
    },
  });
  w.edit([set(0, "A", 1)], { step: "s1" });
  await w.flush();
  assert.equal(log.reloads, 1);
  assert.equal(w.failure.text, "Apply again.");
});

// ---------- An answer that was lost ----------

const noAnswer = () => new ApiError(0, "timeout", "The program did not answer in time.");
const named = { describe: (op) => op.op + (op.path ? " " + op.path.slice(3).join(".") : "") };

test("a step or a row whose answer was lost does not go in twice", async () => {
  const insert = { op: "insertStep", index: 3, value: {} };
  const four = makeView(["s1", "s2", "s3", "n1"]);
  const { w, calls, state } = rig(undefined, [noAnswer()], named);
  await w.run([insert]);
  assert.equal(w.failure.reapply, true);
  state.view = four; // the draft event of the write that did go through
  w.prune();
  assert.equal(w.failure.text, "It may be in the draft: insertStep.");
  assert.equal(w.failure.reapply, false);
  assert.equal(await w.reapply(), true, "there is nothing to apply");
  assert.equal(calls.length, 1);

  // The page may not know yet: the program says so, and the step is not offered again.
  const late = rig(undefined, [noAnswer(), new ApiError(409, "rev", "changed", { draft: { rev: "r5" } })], { ...named, reload: async () => (late.state.view = four) });
  await late.w.run([insert]);
  await late.w.reapply();
  assert.equal(late.w.failure.text, "It may be in the draft: insertStep.");
  assert.equal(late.w.failure.reapply, false);

  // A value typed in the list after its row was added goes by the row's number; one of another setting goes in as often as you like.
  const list = program({ B: 0, Rows: [{ A: 0 }] });
  list.s.said = ["lost"];
  list.row(["Rows"], { op: "insertItem", index: 0, value: {} });
  list.type(["Rows", 1, "A"], 1);
  list.type(["B"], 2);
  await list.w.flush();
  list.elsewhere(() => {});
  assert.equal(list.w.failure.text, "The program is not answering. It may be in the draft: Rows in s1.", "what the draft has as it was typed needs no word");
  await list.w.reapply();
  assert.deepEqual(list.sent[1], [{ op: "set", path: ["Steps", 0, "B"], value: 2 }]);
  assert.deepEqual(list.step(), { B: 2, Rows: [{}, { A: 1 }] });
});

test("the reason a change was refused for is still said when the rest of its request is refused for another one", async () => {
  const { w, calls } = rig(["s1", "s2"], [new ApiError(422, "op", "Made up: too many steps.", { index: 0 }), busy()]);
  w.edit([{ op: "insertStep", index: 0, step: {} }]);
  w.edit([set(0, "A", 1)], { step: "s1" });
  await w.flush();
  assert.equal(calls.length, 2);
  assert.match(w.failure.text, /Made up: too many steps\. The program is busy\./);
  assert.equal(w.failure.reapply, true);
});

test("a step whose answer was lost goes out again while the draft is the same, or was when another change went in", async () => {
  const insert = { op: "insertStep", index: 3, value: {} };
  const same = rig(undefined, [noAnswer()], named);
  await same.w.run([insert]);
  assert.equal(await same.w.reapply(), true);
  assert.deepEqual(same.calls.map((c) => c.ops), [[insert], [insert]]);

  const { w, calls } = rig(undefined, [noAnswer()], named);
  await w.run([insert]);
  await w.run([set(0, "A", 1)], { step: "s1" });
  assert.equal(await w.reapply(), true);
  assert.deepEqual(calls.at(-1).ops, [insert]);
});

// ---------- A press, and what comes between it and its request ----------

/** Holds the answer of the next request back until the test lets it go. */
function held() {
  let go;
  const gate = new Promise((r) => (go = r));
  return { gate, go };
}

test("a step's button is about the step and the running config of the press, whatever a request before it brings", async () => {
  const { gate, go } = held();
  const sent = [];
  const { w, state } = rig(["s1", "s2"], [], {
    api: async (rev, ops) => {
      sent.push(ops.map((o) => o.op));
      await gate;
      throw new ApiError(409, "rev", "changed", { draft: { rev: "r9" } });
    },
    // Another tab put the steps the other way round and applied that: s1 is the other step now.
    reload: async () => Object.assign(state, { rev: "r9", base: "b1", view: makeView(["s1", "s2"]) }),
    describe: (op) => op.op,
  });
  w.edit([set(0, "A", "typed")], { step: "s1" });
  w.flush();
  const deleted = w.run([{ op: "deleteStep", index: 0 }], { step: "s1" });
  go();
  assert.equal(await deleted, false);
  assert.deepEqual(sent, [["set"]], "nothing goes out for the step that has the number now");
  assert.equal(w.failure.text, "The running config changed, so this was not saved: deleteStep, set.");
});

test("a sentence about what was given up stays when a button that was pressed before it goes through", async () => {
  const { gate, go } = held();
  let sent = 0;
  const { w } = rig(["s1", "s2"], [], {
    api: async () => {
      if (!sent++) await gate;
      return { draft: { rev: "r" + sent } };
    },
  });
  w.edit([set(0, "A", "typed")], { step: "s1" });
  w.flush();
  const moved = w.run([{ op: "moveStep", from: 0, to: 1 }], { step: "s1" });
  w.dropped([{ op: set(1, "B", 1), step: "s2" }]);
  go();
  assert.equal(await moved, true);
  assert.equal(w.failure.text, "Its place changed: B in step s2.");
  w.edit([set(0, "A", "again")], { step: "s1" });
  assert.equal(await w.flush(), true);
  assert.equal(w.failure, null, "a change made after it takes it away");
});

test("'Apply again' pressed twice is one: nothing goes out beside the YAML that goes first", async () => {
  const { s, over } = oneStep();
  const { w } = rig(["s1"], [], over);
  s.busy = busy();
  w.edit([set(0, "A", 5)], { step: "s1" });
  await w.flush();
  await w.run([yamlOp(0, '{"A":1,"B":3}')], { step: "s1" });
  s.busy = null;
  const presses = [w.reapply(), w.reapply()];
  assert.deepEqual(await Promise.all(presses), [true, true]);
  assert.deepEqual(s.steps[0].file.Filter, { A: 5, B: 3 });
  assert.equal(w.failure, null);
  assert.equal(await w.settle(), true);
});

test("Apply that is pressed right after 'Apply again' waits for what that sends", async () => {
  const { s, over } = oneStep();
  const { gate, go } = held();
  const api = async (rev, ops) => {
    const answer = await over.api(rev, ops);
    if (ops[0].path[3] === "A") await gate;
    return answer;
  };
  const { w } = rig(["s1"], [], { ...over, api });
  s.busy = busy();
  w.edit([set(0, "A", 5)], { step: "s1" });
  await w.flush();
  s.busy = null;
  w.reapply();
  let good = null;
  const settled = w.settle().then((ok) => (good = ok));
  await new Promise((r) => setImmediate(r));
  assert.equal(good, null, "the change is on its way");
  go();
  await settled;
  assert.equal(good, true);
});

test("Apply does not go on when the press itself gave something up; the next press does", async () => {
  const { w, state } = rig(["s1"]);
  // The box of a secret is left by the press: what was typed in it was typed for a draft the page does not have any more.
  w.edit([{ op: "set", path: token(0), value: "typed" }], { step: "s1", draft: "older" });
  assert.equal(w.failure.text, "Its place changed: Token in step s1.");
  assert.equal(await w.settle(), false);
  assert.equal(await w.settle(), true, "it was said");
  w.edit([{ op: "set", path: token(0), value: "typed" }], { step: "s1", draft: state.rev });
  assert.equal(await w.settle(), true);
});

test("a change that went on top of another tab's Apply does not bring a draft beside the old running config", async () => {
  // The Apply put the same draft into force: its revision is the one the page has. Its steps are numbered anew.
  const { w, calls, log, state } = rig(["s2", "s1"], [new ApiError(409, "busy", "A change is being applied."), { rev: "r5", steps: [{ id: "s2" }, { id: "s1" }] }], {
    reload: async () => {
      log.reloads++;
      Object.assign(state, { rev: "r5", base: "b1", view: makeView(["s2", "s1"]) });
    },
  });
  w.edit([{ op: "set", path: token(0), value: "typed for the first" }], { step: "s2" });
  await w.flush();
  assert.equal(await w.run([{ op: "moveStep", from: 1, to: 0 }], { step: "s1" }), true);
  assert.equal(log.reloads, 1);
  assert.deepEqual(log.drafts, []);
  assert.equal(w.failure.text, "The running config changed, so this was not saved: Token in step s2.");
  assert.equal(await w.reapply(), true);
  assert.equal(calls.length, 2);
});

test("a request that was out while the page read another running config does not bring its draft in either", async () => {
  const { gate, go } = held();
  const { w, log, state } = rig(["s1", "s2"], [], {
    api: async () => {
      await gate;
      return { draft: { rev: "r5" } };
    },
  });
  w.dropped([{ op: set(1, "B", 1), step: "s2" }]);
  w.edit([set(0, "A", "typed")], { step: "s1" });
  const sent = w.flush();
  await Promise.resolve();
  Object.assign(state, { rev: "r4", base: "b1" });
  w.rebased();
  go();
  assert.equal(await sent, true, "it is in the draft");
  assert.equal(log.reloads, 1, "which the page reads, with what runs: its forms did not show the change");
  assert.deepEqual([log.drafts, log.written], [[], []]);
  assert.equal(w.failure, null, "a change made after the sentence is in the draft");
});

test("a secret does not go to the old address when the new one it was typed for is asked for again", async () => {
  const { w, calls } = rig(["s1"], [busy(), new ApiError(422, "secret_needed", "again", { index: 0, paths: [urlAt(0)] })]);
  w.edit([setAt(urlAt(0), "https://two.invalid/")], { step: "s1" });
  w.edit([setAt(keyAt(0), "typed for two")], { step: "s1" });
  await w.flush();
  assert.equal(w.refused.length, 2);
  w.edit([method("PUT")], { step: "s1" });
  await w.flush();
  assert.deepEqual(w.heldPaths("s1"), [urlAt(0)]);
  assert.equal(w.refused.length, 0);
  assert.equal(w.failure.text, "Its place changed: Key in step s1.");
  assert.equal(calls.length, 2);
});

test("a YAML that goes in just after the program was started again is still one of the step that waits", async () => {
  const { s, over } = withFiles([{ id: "n1", yaml: "", file: { Filter: { A: 1, B: 1 } } }]);
  const { w } = rig(["n1"], [], {
    ...over,
    onDraft: (draft) => {
      s.steps = draft.next.map((x) => ({ ...x, id: "n900" }));
      w.renumber((id) => (id === "n1" ? "n900" : id));
    },
  });
  s.busy = busy();
  w.edit([set(0, "B", 7)], { step: "n1" });
  await w.flush();
  s.busy = null;
  await w.run([yamlOp(0, '{"A":1,"B":3}')], { step: "n1" });
  assert.deepEqual(w.refused, []);
  assert.equal(w.failure.text, "Its place changed: B in step n900.");
});

test("an older YAML of a step that comes back refused does not take the place of a newer text that is kept", async () => {
  const { gate, go } = held();
  const out = held();
  const { w, state } = rig(["s1"], [], {
    api: async (rev, ops) => {
      if (ops[0].op !== "setStepYAML") return { draft: { rev: "r9" } };
      out.go();
      await gate;
      throw new ApiError(422, "yaml", "bad", { index: 0 });
    },
  });
  const older = w.run([yamlOp(0, "older")], { step: "s1" });
  await out.gate;
  state.offline = true;
  const newer = w.run([yamlOp(0, "newer")], { step: "s1" });
  state.offline = false;
  w.edit([set(0, "A", 1)], { step: "s1" });
  go();
  assert.deepEqual([await older, await newer, await w.flush()], [false, false, true]);
  assert.equal(w.yamlOf("s1").text, "newer");
});

test("a page that hears of a draft reads the config again, once, and not while it writes", () => {
  let have = { rev: "d1" };
  let busy = false;
  let reads = 0;
  const news = createNews({ have: () => have, busy: () => busy, load: () => reads++ });
  news.draft({ rev: "d1" });
  assert.equal(reads, 0, "it is the one the page has");
  news.draft({ rev: "d0" });
  assert.equal(reads, 1, "an older one, or a newer one: the read says");
  news.look();
  assert.equal(reads, 1);
  busy = true;
  news.draft({ rev: "d2" });
  news.draft({ rev: "d3" });
  assert.equal(reads, 1);
  have = { rev: "d3" };
  busy = false;
  news.look();
  assert.equal(reads, 1, "the answer brought it");
  busy = true;
  news.everything();
  news.draft({ rev: "d3" });
  busy = false;
  news.look();
  assert.equal(reads, 2);
  news.draft(null);
  assert.equal(reads, 3);
  have = null;
  news.draft(null);
  assert.equal(reads, 3);
});
