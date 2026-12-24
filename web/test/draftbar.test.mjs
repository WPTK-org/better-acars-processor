// The controller of the draft bar (mountDraftBar) over a stand-in for the document, the API and the store: what the
// person asks for, what the program answers, and what the bar then shows. Made-up data only.

import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { installFakeDom, visibleText } from "./fakedom.mjs";

installFakeDom();
globalThis.matchMedia = () => ({ matches: false });

const { mountDraftBar } = await import("../assets/js/ui/draftbar.js");
const { ApiError } = await import("../assets/js/api.js");
const { announce } = await import("../assets/js/ui/core.js");
const labels = JSON.parse(readFileSync(new URL("../assets/labels.json", import.meta.url), "utf8"));
const schema = JSON.parse(readFileSync(new URL("../../schema.json", import.meta.url), "utf8"));

// Everything that is said to a screen reader. core.js keeps one live region for its life: it is made here, in the first document.
announce("made up");
const region = document.getElementById("ui-live");
let heard = [];
Object.defineProperty(region, "textContent", { get: () => "", set: (text) => text && heard.push(text) });
/** Waits for the next thing that is said and answers all that was said since heard was emptied. */
async function said() {
  const end = Date.now() + 5000;
  while (!heard.length && Date.now() < end) await new Promise((r) => setTimeout(r, 1));
  return heard;
}

const T0 = Date.parse("2026-12-23T12:00:00Z");
const iso = (ms) => new Date(ms).toISOString();
const step = { Filter: { Builtin: { MinTextLength: 20 } } };
const draftOf = (rev, length = 40, savedAt = iso(T0 - 60000)) => ({
  rev, savedAt, file: { Steps: [{ Filter: { Builtin: { MinTextLength: length } } }] }, effective: { Steps: [{ Filter: { Builtin: { MinTextLength: length } } }] }, yaml: { steps: [""] },
  steps: [{ id: "s1", runningId: "s1", state: "changed" }], deletedSteps: [], check: { ok: true, exit: 0, lines: ["config.yaml can be used"] },
  changes: [{ path: ["Steps", 0, "Filter", "Builtin", "MinTextLength"], stepId: "s1", from: 20, to: length, kind: "set" }],
});
const configOf = (draft) => ({ running: { rev: "r1", file: { Steps: [step] }, effective: { Steps: [step] }, yaml: { steps: [""] }, steps: [{ id: "s1" }] }, draft, defaults: { settings: {}, modules: {} } });
const statusOf = (over = {}) => ({
  run: { id: 1, state: "running", startedAt: iso(T0 - 3600000), mode: "normal", lines: [] },
  files: { config: "/data/config.yaml", draft: "/data/config.draft.yaml", previousExists: true, draftExists: true, changedOnDisk: false },
  readOnly: null, warnings: [], sources: [], counts: {}, apply: null, replay: null, ...over,
});

/** A store with the few things the bar uses, and a way to send it an event. */
function fakeStore(status = statusOf()) {
  const state = { session: "in", answering: true, slow: false, status, now: () => T0 };
  const subs = new Set();
  const handlers = {};
  return {
    state,
    getState: () => state,
    subscribe: (fn) => (subs.add(fn), () => subs.delete(fn)),
    on: (name, fn) => ((handlers[name] ||= new Set()).add(fn), () => handlers[name].delete(fn)),
    refreshStatus: async () => {},
    emit: (name, data) => (handlers[name] || []).forEach((fn) => fn(data)),
    handlers,
    subs,
  };
}

const tick = () => new Promise((r) => setTimeout(r, 0));

/** Mounts a bar over a store and an API stand-in. */
async function mount({ config, status, api = {}, press }) {
  installFakeDom();
  const store = fakeStore(status);
  const docked = document.createElement("div");
  const phone = document.createElement("div");
  document.body.append(docked, phone);
  const calls = [];
  const fake = {
    config: async () => config,
    schema: async () => schema,
    ...api,
  };
  const bar = mountDraftBar({ store, docked, phone, api: fake, loadLabels: async () => labels, press });
  await tick();
  await tick();
  const desktop = docked.children[0];
  const text = () => visibleText(desktop);
  // The newest button of that name: a dialog opened over the bar comes after it.
  const button = (name) => {
    const found = [];
    const walk = (n) => n.children.forEach((c) => c.nodeType === 1 && (c.tagName === "button" && visibleText(c).trim() === name ? found.push(c) : walk(c)));
    walk(document.body);
    return found[found.length - 1] || null;
  };
  const click = async (name) => {
    const b = button(name);
    assert.ok(b, "a button named " + name);
    b.listeners.click[0]();
    await tick();
    await tick();
  };
  return { bar, store, desktop, phone, text, button, click, calls };
}

test("Discard that meets a newer draft shows the newer one and says nothing was discarded", async () => {
  const mine = draftOf("d1", 40);
  const newer = draftOf("d2", 60, iso(T0 - 1000));
  const m = await mount({
    config: configOf(mine),
    api: { draftDelete: async () => { throw new ApiError(409, "rev", "The draft changed.", { draft: newer }); } },
  });
  assert.equal(m.desktop.dataset.state, "draft");
  await m.click("Review changes");
  assert.ok(document.body.children.some((c) => c.tagName === "dialog" && c.open), "Review is open");
  await m.click("Discard draft"); // the confirmation opens
  await m.click("Discard draft"); // and is confirmed
  await tick();
  assert.equal(m.bar.model.draft.rev, "d2", "the newer draft is on the screen");
  assert.notEqual(m.desktop.dataset.state, "nodraft");
  assert.match(m.text(), /was not discarded/);
  assert.doesNotMatch(m.text(), /discarded\.$/);
  assert.equal(document.body.children.filter((c) => c.tagName === "dialog" && c.open).length, 0, "the dialogs are closed");
  m.bar.destroy();
});

test("Discard that fails for another reason keeps the draft and says why in the bar", async () => {
  const m = await mount({
    config: configOf(draftOf("d1")),
    api: { draftDelete: async () => { throw new ApiError(500, "internal", "made-up failure", {}); } },
  });
  await m.click("Review changes");
  await m.click("Discard draft");
  await m.click("Discard draft");
  assert.equal(m.bar.model.draft.rev, "d1");
  assert.match(m.text(), /made-up failure/, "visible, not only announced");
  m.bar.destroy();
});

test("a page that changes its own config object, then hands the bar the new draft, sees the bar redraw", async () => {
  const page = configOf(draftOf("d1", 40));
  const m = await mount({ config: page });
  m.bar.setConfig(page); // the page's own object, as pipeline.js passes it
  assert.match(m.text(), /1 change/);
  page.draft = { ...draftOf("d2", 60, iso(T0 - 500)), changes: [] }; // what noteDraft does: the page's object changes first
  m.bar.setDraft(page.draft);
  assert.equal(m.desktop.dataset.state, "commentsonly", "the bar did not stay on the old draft");
  m.bar.destroy();
});

test("a slow answer of the config does not overwrite a newer draft the page gave", async () => {
  let release;
  const slow = new Promise((r) => (release = r));
  const m = await mount({ config: configOf(draftOf("d1", 40)), api: { config: () => slow } });
  m.bar.setConfig(configOf(draftOf("d1", 40)));
  const next = draftOf("d2", 60, iso(T0 - 500));
  m.bar.setDraft(next);
  release(configOf(draftOf("d0", 30)));
  await tick();
  await tick();
  assert.equal(m.bar.model.draft.rev, "d2", "the slow, older answer was dropped");
  m.bar.destroy();
});

test("Apply twice in a row sends one request", async () => {
  let sent = 0;
  let release;
  const wait = new Promise((r) => (release = r));
  const m = await mount({ config: configOf(draftOf("d1")), api: { apply: async () => { sent++; await wait; return { apply: { id: "j1", kind: "apply", state: "running", stage: 1, stages: ["a", "b", "c", "d"], stageStartedAt: iso(T0), changes: 1, lines: [] } }; } } });
  const apply = m.button("Apply draft");
  apply.listeners.click[0]();
  apply.listeners.click[0]();
  await tick();
  release();
  await tick();
  await tick();
  assert.equal(sent, 1);
  m.bar.destroy();
});

test("an answer without the job is not a crash: the bar is drawn again and Apply works again", async () => {
  let sent = 0;
  const m = await mount({ config: configOf(draftOf("d1")), api: { apply: async () => { sent++; return {}; } } });
  await m.click("Apply draft");
  assert.equal(m.desktop.dataset.state, "draft");
  assert.equal(m.button("Apply draft").disabled, undefined, "Apply is not stuck off");
  await m.click("Apply draft");
  assert.equal(sent, 2);
  m.bar.destroy();
});

test("a refusal with no state of its own is shown in words in the bar", async () => {
  const m = await mount({ config: configOf(draftOf("d1")), api: { apply: async () => { throw new ApiError(422, "invalid", "made-up refusal", {}); } } });
  await m.click("Apply draft");
  assert.match(m.text(), /made-up refusal/);
  await m.click("Dismiss");
  assert.doesNotMatch(m.text(), /made-up refusal/);
  m.bar.destroy();
});

test("destroy lets go of the subscriptions, the tick and the two elements", async () => {
  const m = await mount({ config: configOf(draftOf("d1")) });
  const before = [...Object.values(m.store.handlers)].reduce((n, s) => n + s.size, 0) + m.store.subs.size;
  assert.ok(before > 0);
  m.bar.destroy();
  assert.equal([...Object.values(m.store.handlers)].reduce((n, s) => n + s.size, 0) + m.store.subs.size, 0);
  assert.equal(m.desktop.isConnected, false);
});

test("the phone row shows why a button is off, and its reason is what the button points at", async () => {
  const m = await mount({ config: configOf(draftOf("d1")), status: statusOf({ replay: { state: "running" } }) });
  const row = m.phone.children[0];
  const text = visibleText(row);
  assert.match(text, /A replay is running/);
  const describedBy = [];
  const walk = (n) => n.children.forEach((c) => c.nodeType === 1 && (c.getAttribute("aria-describedby") && describedBy.push(c.getAttribute("aria-describedby")), walk(c)));
  walk(row);
  assert.ok(describedBy.length > 0);
  for (const id of describedBy) assert.ok(document.getElementById(id), "the id " + id + " exists");
  m.bar.destroy();
});

test("a bar with no owner asks for the config once", async () => {
  let asked = 0;
  const m = await mount({ config: configOf(null), api: { config: async () => (asked++, configOf(null)) } });
  await tick();
  assert.equal(asked, 1);
  m.bar.destroy();
});

test("when the bar is drawn again under an open Review, closing it puts focus on the new Review button", async () => {
  const m = await mount({ config: configOf(draftOf("d1", 40)) });
  m.button("Review changes").focus();
  await m.click("Review changes");
  const opener = m.button("Review changes");
  m.bar.setDraft(draftOf("d2", 60, iso(T0 - 500))); // a write lands while the dialog is open
  assert.equal(opener.isConnected, false, "the old Review button is gone");
  const dlg = document.body.children.find((c) => c.tagName === "dialog" && c.open);
  dlg.close();
  await tick();
  assert.ok(document.activeElement && document.activeElement.className.includes("ui-review-btn"), "focus is on a Review button");
  assert.equal(document.activeElement.isConnected, true);
  m.bar.destroy();
});

const doneJob = (over = {}) => ({ id: "j1", kind: "apply", state: "done", stage: 4, stages: ["a", "b", "c", "d"], stageStartedAt: iso(T0 - 5000), changes: 1, lines: [], startedAt: iso(T0 - 6000), endedAt: iso(T0 - 2000), runningSince: iso(T0 - 2000), ...over });

test("a finished Apply shows the program's note, such as the waiting sends it dropped, on both forms", async () => {
  const m = await mount({ config: configOf(null), status: statusOf({ apply: doneJob({ lines: ["2 waiting sends were dropped."] }) }) });
  assert.equal(m.desktop.dataset.state, "applied");
  assert.match(m.text(), /2 waiting sends were dropped\./);
  assert.match(visibleText(m.phone), /2 waiting sends were dropped\./);
  m.bar.destroy();
});

test("a job that failed in stage 3 shows its sentences as the program gave them, on both forms", async () => {
  const failed = doneJob({ state: "failed", stage: 3, lines: ["config.yaml may be open in another program. Close it there and apply again. Nothing was changed."] });
  const m = await mount({ config: configOf(draftOf("d1")), status: statusOf({ apply: failed }) });
  assert.equal(m.desktop.dataset.state, "applyfailed");
  assert.match(m.text(), /Close it there and apply again\. Nothing was changed\./);
  assert.match(visibleText(m.phone), /Nothing was changed\./);
  m.bar.destroy();
});

test("a changed file shows what changed, or the one sentence that says it cannot be shown, on both forms", async () => {
  const files = { config: "/data/config.yaml", draft: "/data/config.draft.yaml", previousExists: true, draftExists: false, changedOnDisk: true };
  const m = await mount({ config: configOf(null), status: statusOf({ files }), api: { reload: async () => ({}) } });
  assert.equal(m.desktop.dataset.state, "filechanged");
  // A refusal of Apply carries the diff; here the one sentence of an unreadable file.
  const refused = await mount({
    config: configOf(draftOf("d1")),
    api: { apply: async () => { throw new ApiError(409, "file_changed", "changed", { diff: ["- Steps: []", "+ (this text cannot be shown)"] }); } },
  });
  await refused.click("Apply draft");
  assert.equal(refused.desktop.dataset.state, "filechanged");
  assert.match(refused.text(), /\(this text cannot be shown\)/);
  assert.match(visibleText(refused.phone), /\(this text cannot be shown\)/);
  m.bar.destroy();
  refused.bar.destroy();
});

// ---------- Defects found in review: the in-flight guard, a stale config, and the ends of a bar ----------

const runningJob = { id: "j1", kind: "apply", state: "running", stage: 1, stages: ["Checking draft", "Keeping previous", "Replacing config", "Restarting"], stageStartedAt: iso(T0), changes: 1, lines: [] };

test("a second Apply while the first one's refusal is still being dealt with sends nothing", async () => {
  let sent = 0;
  let release;
  const hold = new Promise((r) => (release = r));
  const m = await mount({ config: configOf(draftOf("d1")), api: { apply: async () => { sent++; throw new ApiError(409, "busy", "busy", {}); } } });
  m.store.refreshStatus = () => hold; // the refusal waits for the status
  const apply = m.button("Apply draft");
  apply.listeners.click[0]();
  await tick();
  apply.listeners.click[0]();
  await tick();
  assert.equal(sent, 1, "the guard stays shut until the refusal is dealt with");
  release();
  await tick();
  await tick();
  m.bar.destroy();
});

test("the stand-in job is drawn only once the request goes out, not while the bar still sends what was typed", async () => {
  let release;
  const hold = new Promise((r) => (release = r));
  let sent = 0;
  const m = await mount({ config: configOf(draftOf("d1")), api: { apply: async () => { sent++; return { apply: runningJob }; } } });
  m.bar.attach({ settle: () => hold });
  m.button("Apply draft").listeners.click[0]();
  await tick();
  m.bar.refresh();
  m.store.state.status = statusOf({ run: { id: 2, state: "running", startedAt: iso(T0 - 1000), mode: "normal", lines: [] } });
  m.store.subs.forEach((fn) => fn(m.store.state)); // a status tick while the settle is on its way
  assert.doesNotMatch(m.text(), /Checking draft/);
  assert.equal(m.desktop.dataset.state, "draft");
  assert.equal(sent, 0);
  release();
  await tick();
  await tick();
  assert.equal(sent, 1);
  m.bar.destroy();
});

test("the second Apply is shown while its request is out, as the first one is", async () => {
  let answer;
  const last = { ...runningJob, id: "j5", state: "done", stage: 4, startedAt: iso(T0 - 50000), endedAt: iso(T0 - 49000), runningSince: iso(T0 - 49000) };
  const m = await mount({ config: configOf(draftOf("d1", 40, iso(T0 - 1000))), status: statusOf({ apply: last }), api: { apply: () => new Promise((r) => (answer = r)) } });
  m.button("Apply draft").listeners.click[0]();
  await tick();
  assert.match(m.text(), /Checking draft/);
  assert.equal(m.desktop.dataset.state, "applying");
  answer({ apply: { ...runningJob, id: "j6", startedAt: iso(T0 + 100), stage: 2 } });
  await tick();
  await tick();
  assert.match(m.text(), /Keeping previous/);
  m.bar.destroy();
});

test("a job that ends while this tab's request is on its way is judged by the answer, not by the click", async () => {
  const ended = (id) => ({ apply: { ...runningJob, id, state: "done", stage: 4, endedAt: iso(T0), runningSince: iso(T0) } });
  // Refused as busy: the job that ended meanwhile is another tab's, and what is typed on the page is not dropped for it.
  let refuse;
  const held = new Promise((r) => (refuse = r));
  let m = await mount({ config: configOf(draftOf("d1")), api: { apply: () => held.then(() => { throw new ApiError(409, "busy", "busy", {}); }) } });
  let seen = [];
  m.bar.attach({ reload: (own) => seen.push(own) });
  m.button("Apply draft").listeners.click[0]();
  await tick();
  m.store.emit("apply", ended("j8"));
  assert.deepEqual(seen, [], "not judged while the request is on its way");
  refuse();
  await tick();
  await tick();
  assert.deepEqual(seen, [false], "the refusal named no job, so it was another tab's");
  m.bar.destroy();
  // The program's answer names the job whose end was told first: it is this tab's.
  let answer;
  const wait = new Promise((r) => (answer = r));
  m = await mount({ config: configOf(draftOf("d1")), api: { apply: () => wait } });
  seen = [];
  m.bar.attach({ reload: (own) => seen.push(own) });
  m.button("Apply draft").listeners.click[0]();
  await tick();
  m.store.emit("apply", ended("j7"));
  answer({ apply: { ...runningJob, id: "j7" } });
  await tick();
  await tick();
  assert.deepEqual(seen, [true]);
  // The program was started again and counts from 1: its job with that number is not this tab's.
  m.store.emit("apply", { apply: { ...ended("j7").apply, startedAt: iso(T0 + 60000) } });
  assert.deepEqual(seen, [true, false]);
  m.bar.destroy();
});

test("an answer to an older config request never replaces a newer one the bar holds", async () => {
  const waits = [];
  let calls = 0;
  const m = await mount({
    config: configOf(null),
    api: { config: () => (++calls === 1 ? Promise.resolve(configOf(null)) : new Promise((resolve, reject) => waits.push({ resolve, reject }))) },
  });
  m.store.emit("resync");
  m.store.emit("resync");
  m.store.emit("resync");
  assert.equal(waits.length, 3);
  waits[2].reject(new Error("no answer"));
  await tick();
  waits[1].resolve(configOf(draftOf("newer")));
  await tick();
  assert.equal(m.bar.model.draft && m.bar.model.draft.rev, "newer");
  waits[0].resolve(configOf(draftOf("older")));
  await tick();
  await tick();
  assert.equal(m.bar.model.draft && m.bar.model.draft.rev, "newer", "the oldest answer came last and is dropped");
  m.bar.destroy();
});

test("an older config answer stands when the newest request failed, and waits when it did not", async () => {
  for (const order of ["newest fails first", "older answers first"]) {
    const waits = [];
    let calls = 0;
    const m = await mount({
      config: configOf(null),
      api: { config: () => (++calls === 1 ? Promise.resolve(configOf(null)) : new Promise((resolve, reject) => waits.push({ resolve, reject }))) },
    });
    m.store.emit("resync");
    m.store.emit("resync");
    assert.equal(waits.length, 2);
    if (order === "newest fails first") {
      waits[1].reject(new Error("no answer"));
      await tick();
      waits[0].resolve(configOf(draftOf("d9")));
    } else {
      waits[0].resolve(configOf(draftOf("d9")));
      await tick();
      assert.equal(m.bar.model.draft, null, "not yet: a newer request is still on its way");
      waits[1].reject(new Error("no answer"));
    }
    await tick();
    await tick();
    assert.equal(m.bar.model.draft && m.bar.model.draft.rev, "d9", order);
    m.bar.destroy();
  }
});

test("Discard answered with a rev refusal and no draft left is a discard: the draft is gone", async () => {
  const m = await mount({
    config: configOf(draftOf("d1")),
    api: { draftDelete: async () => { throw new ApiError(409, "rev", "The draft changed.", { draft: null }); } },
  });
  await m.click("Review changes");
  await m.click("Discard draft");
  await m.click("Discard draft");
  await tick();
  assert.equal(m.bar.model.draft, null);
  assert.doesNotMatch(m.text(), /not discarded/);
  assert.notEqual(m.desktop.dataset.state, "draft");
  m.bar.destroy();
});

test("a read-only refusal that the status does not confirm shows the program's sentence; one it confirms shows the status", async () => {
  const refusal = { apply: async () => { throw new ApiError(409, "readonly", "Editing is off: made-up reason", {}); } };
  const unconfirmed = await mount({ config: configOf(draftOf("d1")), api: refusal });
  await unconfirmed.click("Apply draft");
  assert.match(unconfirmed.text(), /made-up reason/);
  unconfirmed.bar.destroy();
  const confirmed = await mount({ config: configOf(draftOf("d1")), api: refusal });
  confirmed.store.refreshStatus = async () => {
    confirmed.store.state.status = statusOf({ readOnly: { reason: "the folder cannot be written" } });
  };
  await confirmed.click("Apply draft");
  assert.equal(confirmed.desktop.dataset.state, "readonly");
  assert.doesNotMatch(confirmed.text(), /That did not work/);
  confirmed.bar.destroy();
});

test("a bar destroyed while its request is in flight draws nothing and starts no timer afterwards", async () => {
  const live = new Set();
  const realSet = globalThis.setInterval;
  const realClear = globalThis.clearInterval;
  globalThis.setInterval = (fn, ms) => {
    const id = realSet(fn, ms);
    live.add(id);
    return id;
  };
  globalThis.clearInterval = (id) => {
    live.delete(id);
    realClear(id);
  };
  try {
    let release;
    const hold = new Promise((r) => (release = r));
    const m = await mount({ config: configOf(draftOf("d1")), api: { apply: async () => { await hold; return { apply: runningJob }; } } });
    m.button("Apply draft").listeners.click[0]();
    await tick();
    m.bar.destroy();
    const kids = m.desktop.children.length;
    release();
    await tick();
    await tick();
    assert.equal(live.size, 0, "no timer is left running");
    assert.equal(m.desktop.children.length, kids, "the destroyed bar was not drawn again");
  } finally {
    globalThis.setInterval = realSet;
    globalThis.clearInterval = realClear;
  }
});

test("a button that is off points only at a reason line that is drawn, in the problem state too", async () => {
  const m = await mount({ config: configOf(draftOf("d1")) });
  const held = { stepId: "s1", pos: 1, key: "MinTextLength", label: "Minimum length", text: "Enter a whole number", path: ["Steps", 0, "Filter", "Builtin", "MinTextLength"] };
  m.bar.attach({ problems: () => [held] });
  m.bar.refresh();
  assert.equal(m.desktop.dataset.state, "problem");
  assert.equal(m.button("Apply draft").getAttribute("disabled"), "", "Apply is off");
  for (const root of [m.desktop, m.phone]) {
    const walk = (n) => n.children.forEach((c) => c.nodeType === 1 && (c.getAttribute("aria-describedby") && assert.ok(document.getElementById(c.getAttribute("aria-describedby")), "a reason element exists"), walk(c)));
    walk(root);
  }
  m.bar.destroy();
});

test("the sentences of a failed job sit in a box that scrolls and can be reached by keyboard, with a name", async () => {
  const failed = doneJob({ state: "failed", stage: 3, lines: ["A made-up sentence of the program."] });
  const m = await mount({ config: configOf(draftOf("d1")), status: statusOf({ apply: failed }) });
  const box = m.desktop.querySelector(".ui-draftbar-lines");
  assert.ok(box, "the sentences are in a capped box");
  assert.equal(box.getAttribute("tabindex"), "0");
  assert.ok(box.getAttribute("aria-label"));
  m.bar.destroy();
});

test("the page's reload hook is told whether the job that finished was this tab's", async () => {
  const m = await mount({ config: configOf(draftOf("d1")), api: { apply: async () => ({ apply: { ...runningJob, id: "j7" } }) } });
  const seen = [];
  m.bar.attach({ reload: (own) => seen.push(own) });
  await m.click("Apply draft");
  m.store.emit("apply", { apply: { ...runningJob, id: "j7", state: "done", stage: 4, endedAt: iso(T0), runningSince: iso(T0) } });
  m.store.emit("apply", { apply: { ...runningJob, id: "j8", state: "done", stage: 4, endedAt: iso(T0), runningSince: iso(T0) } });
  assert.deepEqual(seen, [true, false]);
  m.bar.destroy();
});

// ---------- Review and the draft it was drawn from ----------

const openDialogs = () => document.body.children.filter((c) => c.tagName === "dialog" && c.open);

test("a draft that changes while Review is open is drawn in it, and Apply sends the one that is shown", async () => {
  const sent = [];
  const m = await mount({ config: configOf(draftOf("d1", 40)), api: { apply: async (rev) => (sent.push(rev), { apply: runningJob }) } });
  await m.click("Review changes");
  assert.match(visibleText(openDialogs()[0]), /40/);
  heard = [];
  m.store.emit("draft", { draft: draftOf("d2", 999, iso(T0 - 1000)) });
  assert.equal(openDialogs().length, 1);
  assert.match(visibleText(openDialogs()[0]), /999/, "what Apply would put into force is on the screen");
  assert.deepEqual(await said(), [labels.states.revconflict.title]);
  await m.click("Apply draft");
  assert.deepEqual(sent, ["d2"]);
  m.bar.destroy();
});

test("Apply and Discard in Review act on the draft that Review shows, whatever the bar has learned since", async () => {
  const applied = [];
  const m = await mount({ config: configOf(draftOf("d1", 40)), api: { apply: async (rev) => (applied.push(rev), { apply: runningJob }) } });
  await m.click("Review changes");
  const button = m.button("Apply draft"); // pressed now, released after the other tab's draft came
  m.store.emit("draft", { draft: draftOf("d2", 999, iso(T0 - 1000)) });
  button.listeners.click[0]();
  await tick();
  assert.deepEqual(applied, ["d1"], "the program refuses it as a draft that changed");
  m.bar.destroy();

  const discarded = [];
  const n = await mount({ config: configOf(draftOf("d1", 40)), api: { draftDelete: async (rev) => (discarded.push(rev), null) } });
  await n.click("Review changes");
  await n.click("Discard draft"); // the question is on the screen
  n.store.emit("draft", { draft: draftOf("d2", 999, iso(T0 - 1000)) });
  await n.click("Discard draft");
  assert.deepEqual(discarded, ["d1"], "the question was asked about the draft that was shown");
  n.bar.destroy();
});

test("Review closes when the draft is gone", async () => {
  const m = await mount({ config: configOf(draftOf("d1", 40)) });
  await m.click("Review changes");
  m.store.emit("draft", { draft: null });
  await tick();
  assert.equal(openDialogs().length, 0);
  m.bar.destroy();
});

test("Revert in Review says which step it is for, so the page finds the step where it is now", async () => {
  const m = await mount({ config: configOf(draftOf("d1", 40)) });
  const asked = [];
  m.bar.attach({ ops: async (ops, stepId) => (asked.push({ ops, stepId }), true) });
  await m.click("Review changes");
  await m.click("Revert");
  assert.equal(asked[0].stepId, "s1");
  assert.equal(asked[0].ops[0].op, "revert");
  m.bar.destroy();
});

test("a Revert that did not go through is not said to be done, and its error is not left behind Review", async () => {
  // The bar's own write, on a page that does not edit the draft.
  const m = await mount({ config: configOf(draftOf("d1", 40)), api: { draftOps: async () => { throw new ApiError(500, "internal", "made-up failure", {}); } } });
  await m.click("Review changes");
  heard = [];
  await m.click("Revert");
  assert.equal(openDialogs().length, 0);
  assert.match(m.text(), /made-up failure/);
  assert.ok(!(await said()).includes(labels.draftbar.dialog.reverted), heard.join(" | "));
  m.bar.destroy();
  // A page's write.
  const n = await mount({ config: configOf(draftOf("d1", 40)) });
  n.bar.attach({ ops: async () => false });
  await n.click("Review changes");
  heard = [];
  await n.click("Revert");
  assert.equal(openDialogs().length, 0);
  announce("the end");
  assert.deepEqual(await said(), ["the end"]);
  n.bar.destroy();
});

test("a Revert that went through is said, and Review shows what is left", async () => {
  const left = { ...draftOf("d2", 60, iso(T0 - 1000)) };
  const m = await mount({ config: configOf(draftOf("d1", 40)), api: { draftOps: async () => ({ draft: left }) } });
  await m.click("Review changes");
  heard = [];
  await m.click("Revert");
  assert.deepEqual(await said(), [labels.draftbar.dialog.reverted]);
  assert.equal(openDialogs().length, 1);
  assert.match(visibleText(openDialogs()[0]), /60/);
  m.bar.destroy();
});

// ---------- Apply and what the page has not saved ----------

test("Apply stops when the page could not save what was typed; Restore does not wait for it", async () => {
  const sent = [];
  const m = await mount({ config: configOf(draftOf("d1", 40)), api: { apply: async () => (sent.push("apply"), { apply: runningJob }), restore: async () => (sent.push("restore"), { apply: { ...runningJob, kind: "restore" } }) } });
  let saved = false;
  m.bar.attach({ settle: async () => saved });
  await m.click("Apply draft");
  assert.deepEqual(sent, []);
  assert.equal(m.desktop.dataset.state, "draft", "the bar is as it was, and Apply can be pressed again");
  saved = true;
  await m.click("Apply draft");
  assert.deepEqual(sent, ["apply"]);
  m.bar.destroy();
  const done = await mount({ config: configOf(null), status: statusOf({ apply: doneJob() }), api: { restore: async () => (sent.push("restore"), { apply: { ...runningJob, id: "j2", kind: "restore" } }) } });
  done.bar.attach({ settle: async () => false });
  await done.click("Restore previous");
  assert.deepEqual(sent, ["apply", "restore"]);
  done.bar.destroy();
});

test("Apply stops when saving what was typed showed a problem", async () => {
  const sent = [];
  const m = await mount({ config: configOf(draftOf("d1", 40)), api: { apply: async () => (sent.push("apply"), { apply: runningJob }) } });
  const found = [];
  m.bar.attach({ settle: async () => (found.push({ stepId: "s1", pos: 1, key: "MinTextLength", label: "Minimum length", text: "Not allowed.", path: [] }), true), problems: () => found });
  await m.click("Apply draft");
  assert.deepEqual(sent, []);
  assert.equal(m.desktop.dataset.state, "problem");
  assert.match(m.text(), /Minimum length: Not allowed\./);
  m.bar.destroy();
});

test("Apply after the last change was taken back says that the draft is the same as the running config", async () => {
  const sent = [];
  const m = await mount({ config: configOf(draftOf("d1", 40)), api: { apply: async () => (sent.push("apply"), { apply: runningJob }) } });
  m.bar.attach({ settle: async () => (m.bar.setDraft(null), true) });
  await m.click("Apply draft");
  assert.deepEqual(sent, []);
  assert.match(m.text(), /There is nothing to apply: the draft is the same as the running config\./);
  m.bar.destroy();
});

// ---------- Load the file on disk, and Restore ----------

test("after the file on disk was loaded, a draft that is still there can be reviewed and applied", async () => {
  const draft = draftOf("d1", 40, iso(T0 - 9000));
  const m = await mount({ config: configOf(draft), status: statusOf({ apply: runningJob }) });
  heard = [];
  m.store.state.status = statusOf({ apply: doneJob({ kind: "reload" }) });
  m.bar.refresh();
  assert.equal(m.desktop.dataset.state, "draft");
  assert.match(m.text(), /Loaded config\.yaml/);
  assert.match(visibleText(m.phone), /Loaded config\.yaml/);
  assert.ok(m.button("Review changes") && m.button("Apply draft"));
  assert.deepEqual(await said(), [labels.draftbar.say.reloaded]);
  m.bar.destroy();
});

test("a load of the file that its check refused says so, with the program's lines, on both forms", async () => {
  const files = { config: "/data/config.yaml", draft: "", previousExists: true, draftExists: false, changedOnDisk: true };
  const refusedLoad = doneJob({ kind: "reload", state: "checkfailed", stage: 1, lines: ["error: line 3: made up"] });
  for (const draft of [null, draftOf("d1", 40, iso(T0 - 9000))]) {
    const m = await mount({ config: configOf(draft), status: statusOf({ files, apply: { ...runningJob, kind: "reload" } }) });
    heard = [];
    m.store.state.status = statusOf({ files, apply: refusedLoad });
    m.bar.refresh();
    assert.equal(m.desktop.dataset.state, "filechanged");
    for (const text of [m.text(), visibleText(m.phone)]) {
      assert.match(text, /was not loaded/);
      assert.match(text, /line 3: made up/);
    }
    assert.deepEqual(await said(), [labels.draftbar.say.notReloaded]);
    m.bar.destroy();
  }
});

test("a Restore that failed is not said to be a draft that was not applied", async () => {
  const failed = doneJob({ kind: "restore", state: "failed", stage: 3, lines: ["A made-up sentence."] });
  for (const draft of [null, draftOf("d1", 40, iso(T0 - 9000))]) {
    const m = await mount({ config: configOf(draft), status: statusOf({ apply: failed }) });
    assert.equal(m.desktop.dataset.state, draft ? "draft" : "nodraft");
    assert.match(m.text(), /previous config was not restored/);
    assert.match(m.text(), /A made-up sentence\./);
    assert.equal(m.button("Apply again"), null, "Apply again would apply the draft, which nobody asked for");
    m.bar.destroy();
  }
});

test("the bar says what it was asked to do: apply, restore or load", async () => {
  const cases = [["Restore previous", { apply: doneJob() }, configOf(null), labels.draftbar.jobRestore], ["Load the file on disk", { files: { ...statusOf().files, changedOnDisk: true } }, configOf(null), labels.draftbar.jobReload], ["Apply draft", {}, configOf(draftOf("d1")), labels.draftbar.say.applying]];
  for (const [button, over, config, words] of cases) {
    const answer = async () => ({ apply: { ...runningJob, id: "j5", kind: "restore" } });
    const m = await mount({ config, status: statusOf(over), api: { apply: answer, restore: answer, reload: answer } });
    heard = [];
    await m.click(button);
    assert.deepEqual(await said(), [words], button);
    m.bar.destroy();
  }
});

test("the bar is not drawn again under a pressed pointer: the click lands, and then it is drawn", async () => {
  const { createPress } = await import("../assets/js/press.js");
  const press = createPress((f) => f());
  const sent = [];
  const m = await mount({ config: configOf(draftOf("d1", 40)), press, api: { apply: async (rev) => (sent.push(rev), { apply: runningJob }) } });
  const button = m.button("Apply draft");
  press.event("pointerdown", { buttons: 1 }); // leaves the box that was typed in: its write is answered during the press
  m.store.emit("draft", { draft: { ...draftOf("d2", 60, iso(T0 - 1000)), changes: [] } });
  assert.equal(m.button("Apply draft"), button, "still the button the pointer is on");
  press.event("pointerup");
  assert.notEqual(m.button("Apply draft"), button);
  await m.click("Apply draft");
  assert.deepEqual(sent, ["d2"]);
  m.bar.destroy();
});
