// The Pipeline page: the steps a message goes through, in order, each with what it did since the program started, and
// the editor of the selected step (Form or YAML). Query: step=<step id> (s2, or n1 for a step added in the draft).
// On a phone the list and the editor take the screen one at a time, with Back.
//
// Every change goes to the program as ops on the draft (POST /api/draft/ops). A typed value that is not valid is kept in
// the box and never sent. Ops are sent one request at a time, a field's quick changes sent as one, and the answer's
// rev is the next request's rev. Step ids come from the program: running steps s<k>, steps added in the draft n<k>.

import { ApiError, api } from "./api.js";
import { heldProblems } from "./draftmodel.js";
import { newStepValue, same, stepsView } from "./model.js";
import { ready } from "./shell.js";
import { loadLabels, conditions } from "./store.js";
import { announce, backButton, empty, h, isPhone, notice, setParams, skeletonRows, skeletonText } from "./ui/core.js";
import { addStepButton, deletedList, editor, stepList } from "./ui/steps.js";

const FLUSH_MS = 400;

const shell = await ready;
const { store } = shell;
const bar = shell.draftbar; // the draft bar the shell draws: this page hands it the draft (see attach below)
const root = shell.content;
const params = new URLSearchParams(globalThis.location.search);

let labels = null;
let schema = null;
let cfg = null; // the answer of /api/config
let view = null; // stepsView of cfg
let loaded = false;
let sel = params.get("step") || "";
const modes = new Map(); // step id -> "form" | "yaml"
let ui = null;
const yamlErrors = new Map(); // step id -> { line, message }
const held = new Map(); // field path key -> sentence: a typed value that is not valid, never sent
const fieldErrors = new Map(); // field path key -> sentence from the program
let refused = []; // the ops a revision conflict refused, for Reapply
let failure = null; // a sentence for the last write that failed in a way no field owns

const isStepId = (v) => /^[sn][0-9]{1,6}$/.test(v || "");
const pathKey = (p) => JSON.stringify(p);

// ---------- What the page knows about the program ----------

const status = () => store.getState().status;
const offline = () => !store.getState().answering;
const readonlyReason = () => {
  const s = status();
  return s && s.readOnly ? s.readOnly.reason || "the program cannot change its config" : "";
};
const counts = () => {
  const s = status();
  return s && s.counts && s.counts.steps ? s.counts.steps : {};
};
const currentRev = () => (cfg.draft ? cfg.draft.rev : cfg.running.rev);
/** Every button that writes is off while the program does not answer, a write runs, or the config is read-only. */
const writesOff = () => offline() || busy > 0;

function rebuildView() {
  view = stepsView(cfg, { schema, labels, counts: counts() });
}

// ---------- Writing ----------

let busy = 0; // requests in flight
let stale = false; // the editor's "Running" lines are older than the draft: it is drawn again when focus leaves it
let chain = Promise.resolve();
let pending = new Map(); // key -> op, in order
let timer = null;
let seq = 0;
let hold = null; // { ops: Map, needed: Set(pathKey of secret), have: Set } ops waiting for secrets to be entered again

function enqueue(ops, opts = {}) {
  for (const op of ops) {
    const coalesce = (op.op === "set" || op.op === "unset") && op.path;
    const key = coalesce ? pathKey(op.path) : "op" + ++seq;
    pending.delete(key);
    pending.set(key, op);
  }
  clearTimeout(timer);
  timer = setTimeout(flush, opts.immediate ? 0 : FLUSH_MS);
}

function flush() {
  clearTimeout(timer);
  timer = null;
  if (!pending.size) return chain;
  const ops = [...pending.values()];
  pending = new Map();
  chain = chain.then(() => post(ops));
  return chain;
}

function noteDraft(draft) {
  cfg.draft = draft;
  rebuildView();
  bar.setDraft(draft);
}

async function post(ops) {
  if (offline()) {
    failure = { text: "The program is not answering, so this change was not saved. Try again when it is back." };
    drawNotes();
    return;
  }
  busy++;
  syncDisabled();
  try {
    const answer = await api.draftOps(currentRev(), ops);
    failure = null;
    noteDraft(answer ? answer.draft : null);
    afterWrite(ops);
  } catch (err) {
    await onWriteError(err, ops);
  } finally {
    busy--;
    syncDisabled();
  }
}

async function onWriteError(err, ops) {
  if (!(err instanceof ApiError)) throw err;
  if (err.code === "rev") {
    // The draft changed under the page. Take the new one; what was typed stays in its box and goes out again with "Apply again".
    if (err.draft !== undefined) noteDraft(err.draft);
    else await load();
    failure = { ...((labels.states && labels.states.revconflict) || { text: "The draft changed somewhere else." }), reapply: true };
    refused = ops;
    drawNotes();
    return;
  }
  if (err.code === "op" || err.code === "outside_folder") {
    const op = ops[err.index || 0];
    if (op && op.path) fieldErrors.set(pathKey(op.path), err.message);
    else failure = { text: err.message };
    drawNotes();
    markFieldError(op && op.path, err.message);
    return;
  }
  if (err.code === "yaml") {
    const op = ops[err.index || 0];
    const step = op && view.steps[op.index];
    if (step) {
      yamlErrors.set(step.id, { line: err.line, message: err.message });
      redrawEditor();
    } else failure = { text: err.message };
    return;
  }
  if (err.code === "secret_needed") {
    demand(err.paths || [], ops);
    return;
  }
  if (err.code === "readonly") {
    failure = { text: "Editing is off" + (err.reason ? ": " + err.reason + "." : ".") };
    drawNotes();
    await refreshStatus();
    return;
  }
  failure = { text: err.unreachable ? "The program is not answering, so this change was not saved. Try again when it is back." : err.message };
  drawNotes();
}

const refreshStatus = () => store.refreshStatus({ timeoutMs: 4000 }).catch(() => {});

function markFieldError(path, message) {
  if (!path || !ui || !ui.ed) return;
  const w = ui.ed.fieldFor(path);
  if (w && w.setError) w.setError(message);
}

/** After a write, the editor is drawn again only when its shape changed; a typed box is never redrawn under the cursor. */
function afterWrite(ops) {
  const structural = ops.some((op) => !(op.op === "set" || op.op === "unset" || op.op === "revert") || (op.path && op.path.length < 4));
  const ids = view.steps.map((s) => s.id);
  if (!view.byId[sel] && sel) {
    sel = ids[0] || "";
    setParams({ step: sel || null });
  }
  drawList();
  drawDeleted();
  drawBanner();
  if (structural || !ui.ed) redrawEditor();
  else patchEditor();
}

// ---------- Secrets that must be entered again (x-sendsto) ----------

/** The secrets of the block that holds field f. */
function blockSecrets(f) {
  if (!ui || !ui.ed) return [];
  const prefix = f.path.slice(0, -1);
  const out = [];
  for (const [k, w] of ui.ed.wraps) {
    const p = JSON.parse(k);
    if (p.length === prefix.length + 1 && prefix.every((x, i) => x === p[i]) && w.demand) out.push(p);
  }
  return out;
}

function startHold(ops, secretPaths) {
  hold = { ops: new Map(ops.map((op, i) => [pathKey(op.path || ["op" + i]), op])), needed: new Set(secretPaths.map(pathKey)) };
  for (const p of secretPaths) {
    const w = ui.ed.fieldFor(p);
    if (w && w.demand) w.demand();
  }
  drawNotes();
}

function demand(paths, ops) {
  const known = (paths || []).filter((p) => ui && ui.ed && ui.ed.fieldFor(p));
  if (!known.length) {
    failure = { text: "A secret has to be entered again before this change can be saved." };
    drawNotes();
    return;
  }
  startHold(ops, known);
}

function releaseHold() {
  if (!hold) return;
  const { ops } = hold;
  for (const p of hold.needed) {
    const w = ui.ed && ui.ed.fieldFor(JSON.parse(p));
    if (w && w.undemand) w.undemand();
  }
  hold = null;
  enqueue([...ops.values()], { immediate: true });
}

function dropHold() {
  if (!hold) return;
  for (const p of hold.needed) {
    const w = ui.ed && ui.ed.fieldFor(JSON.parse(p));
    if (w && w.undemand) w.undemand();
  }
  hold = null;
}

// ---------- What the editor says ----------

function onOps(e) {
  const { field, ops, value, secret } = e.detail;
  e.stopPropagation();
  if (offline() || readonlyReason()) return;
  const key = pathKey(field.path);
  held.delete(key);
  fieldErrors.delete(key);
  bar.refresh();
  if (hold) {
    // A secret entered again joins the held change; a new change to the address replaces the held one.
    if (secret) {
      hold.ops.set(key, ops[0]);
      if ([...hold.needed].every((k) => hold.ops.has(k))) releaseHold();
      return;
    }
    if (field.sendsto) {
      if (same(value, field.value)) dropHold();
      else hold.ops.set(key, ops[0]);
      if (!hold) enqueue(ops, {});
      return;
    }
  } else if (field.sendsto && !same(value, field.value)) {
    // Only a secret that is stored (shown as "Set") has to be entered again, and not the one being typed now.
    const stored = blockSecrets(field).filter((p) => {
      const w = ui.ed.fieldFor(p);
      return pathKey(p) !== key && w && w.demand && !w.hasAttribute("data-demanded") && w.querySelector(".ui-secret-state");
    });
    if (stored.length) {
      startHold(ops, stored);
      return;
    }
  }
  enqueue(ops, {});
}

function onInvalid(e) {
  const { field, error } = e.detail;
  e.stopPropagation();
  held.set(pathKey(field.path), error);
  bar.refresh();
}

function onRevert(e) {
  e.stopPropagation();
  const f = e.detail.field;
  fieldErrors.delete(pathKey(f.path));
  held.delete(pathKey(f.path));
  bar.refresh();
  enqueue([{ op: "revert", path: f.path }], { immediate: true });
  flush().then(redrawEditor);
}

function onRows(e) {
  e.stopPropagation();
}

// ---------- Drawing ----------

function drawBanner() {
  if (!ui) return;
  const nodes = [];
  const c = conditions(store.getState(), cfg);
  const states = labels.states || {};
  const lines = cfg.draft && cfg.draft.check && Array.isArray(cfg.draft.check.lines) ? cfg.draft.check.lines : [];
  const say = (state, kind, shown = lines) =>
    notice({ kind, text: h("div", null, h("p", { class: "label" }, state.title), h("p", null, state.text), shown.map((l) => h("p", { class: "ui-key" }, l))) });
  if (c.draftunparsed) nodes.push(say(states.draftunparsed || {}, "critical"));
  else if (c.checkfailed && lines.length) nodes.push(say(states.checkfailed || {}, "critical"));
  else if (lines.length) {
    // The draft passes, but the program has something to say (a setting it does not know is ignored). Its last line only
    // says where the draft is, which the person has no use for.
    const said = lines.filter((l) => !/can be used$/.test(l));
    if (said.length) nodes.push(say(states.checkwarnings || {}, null, said));
  }
  ui.banner.replaceChildren(...nodes);
  drawNotes();
}

function drawNotes() {
  if (!ui) return;
  const nodes = [];
  if (failure) {
    const n = notice({ kind: "critical", text: h("div", null, failure.title ? h("p", { class: "label" }, failure.title) : null, h("p", null, failure.text)), action: refused.length && failure.reapply ? "Reapply" : null });
    n.addEventListener("bap:action", reapply);
    nodes.push(n);
  }
  ui.notes.replaceChildren(...nodes);
}

/** After a revision conflict: send the changes that were refused again, on top of the new draft. */
function reapply() {
  const ops = refused;
  refused = [];
  failure = null;
  drawNotes();
  if (ops.length) enqueue(ops, { immediate: true });
}

function drawList() {
  if (!ui) return;
  const problems = {};
  for (const k of held.keys()) {
    const p = JSON.parse(k);
    const step = view.steps[p[1]];
    if (step) problems[step.id] = (problems[step.id] || 0) + 1;
  }
  const total = view.steps.length;
  ui.split.toggleAttribute("data-single", !total);
  if (!total) {
    const e = empty({ title: "No steps yet", line: "Without a step the program sends nothing. Add a step to begin." });
    ui.list.replaceChildren(e);
    ui.count.textContent = "";
    return;
  }
  ui.list.replaceChildren(stepList(view, { selected: sel, problems, offline: offline() }));
  ui.count.textContent = total ? total + (total === 1 ? " step" : " steps") + " in order" : "";
}

function drawDeleted() {
  if (!ui) return;
  const el = deletedList(view, { disabled: writesOff() || !!readonlyReason() });
  ui.deleted.replaceChildren(...(el ? [el] : []));
}

function selected() {
  return view.byId[sel] || null;
}

function redrawEditor() {
  if (!ui) return;
  stale = false;
  const step = selected();
  if (!step) {
    ui.panel.replaceChildren(empty({ title: "Select a step", line: "Its options show here." }));
    ui.ed = null;
    return;
  }
  const ro = readonlyReason();
  const ed = editor(step, {
    schema,
    labels,
    mode: modes.get(step.id) || "form",
    total: view.steps.length,
    disabled: writesOff(),
    readonly: ro || null,
    yamlError: yamlErrors.get(step.id) || null,
  });
  ui.ed = ed;
  ui.panel.replaceChildren(ed);
  for (const [k, msg] of [...held, ...fieldErrors]) {
    const w = ed.fieldFor(JSON.parse(k));
    if (w && w.setError) w.setError(msg);
  }
}

/** A write that changed only values: the boxes stay as typed, the lines that compare with running are redrawn. */
function patchEditor() {
  // The running lines and Revert buttons come from the draft; they are redrawn when focus is not in a box.
  const active = document.activeElement;
  if (ui.panel.contains(active) && /^(INPUT|TEXTAREA|SELECT)$/.test(active.tagName)) {
    const title = ui.panel.querySelector(".ui-editor-head h2");
    const step = selected();
    if (title && step) title.textContent = step.title;
    stale = true;
    return;
  }
  redrawEditor();
}

function syncDisabled() {
  if (!ui) return;
  const off = writesOff();
  ui.panel.toggleAttribute("data-writing", busy > 0);
  for (const b of root.querySelectorAll(".ui-addstep, .ui-editor-foot .btn, .ui-editor-head .ui-toolbar .btn, .ui-deleted .btn")) {
    b.disabled = off || !!readonlyReason() || b.hasAttribute("data-fixed-off");
  }
  if (ui.add) ui.add.disabled = off || !!readonlyReason();
}

function build() {
  const split = h("div", { class: "a-split p-layout", "data-view": "list" });
  const count = h("p", { class: "caption" });
  const list = h("div", { class: "p-list" });
  const deleted = h("div", { class: "p-deleted" });
  const banner = h("div", { class: "p-banner" });
  const notes = h("div", { class: "p-notes", "aria-live": "polite" });
  const add = addStepButton({ schema, labels, disabled: writesOff() || !!readonlyReason() });
  const left = h("section", { class: "a-list", "aria-label": "Steps" }, banner, notes, h("div", { class: "p-listhead" }, count, readonlyReason() ? null : add), list, deleted);
  const panel = h("section", { class: "a-panel p-panel" });
  const detail = h("div", { class: "a-detail p-detail" }, backButton("Steps", showList), panel);
  split.append(left, detail);
  root.removeAttribute("aria-busy");
  root.replaceChildren(split);
  ui = { split, count, list, deleted, banner, notes, panel, add, ed: null };

  split.addEventListener("bap:select", (e) => select(e.detail.stepId, true));
  split.addEventListener("bap:ops", onOps);
  split.addEventListener("bap:invalid", onInvalid);
  split.addEventListener("bap:revert", onRevert);
  split.addEventListener("bap:rows", onRows);
  split.addEventListener("bap:mode", (e) => {
    modes.set(e.detail.stepId, e.detail.mode);
    flush().then(() => {
      redrawEditor();
      const t = ui.panel.querySelector('input[name][value="' + e.detail.mode + '"]');
      if (t) t.focus();
    });
  });
  split.addEventListener("bap:move", (e) => moveStep(e.detail.stepId, e.detail.dir));
  split.addEventListener("bap:delete", (e) => deleteStep(e.detail.stepId));
  split.addEventListener("bap:revert-step", (e) => revertStep(e.detail.stepId));
  split.addEventListener("bap:yaml", (e) => saveYaml(e.detail));
  split.addEventListener("bap:add-step", (e) => addStep(e.detail.kind, e.detail.module));
  split.addEventListener("bap:add-condition", (e) => addCondition(e.detail));
  split.addEventListener("bap:delete-condition", (e) => deleteCondition(e.detail));
  split.addEventListener("bap:secret", (e) => {
    e.stopPropagation();
    const { field, filled } = e.detail;
    if (hold && !filled) hold.ops.delete(pathKey(field.path));
  });
}

function draw() {
  if (!ui || !root.contains(ui.split)) build();
  if (!selected()) sel = view.steps[0] ? view.steps[0].id : "";
  drawBanner();
  drawList();
  drawDeleted();
  redrawEditor();
  syncDisabled();
}

// ---------- Selection and phone history ----------

function select(id, user) {
  if (id === sel && !user) return;
  flush();
  sel = id;
  drawList();
  redrawEditor();
  if (isPhone() && user) {
    globalThis.history.replaceState({ view: "list", scroll: globalThis.scrollY, step: id }, "", globalThis.location.href);
    setParams({ step: id }, true);
    globalThis.history.replaceState({ view: "detail", step: id, pushed: true }, "", globalThis.location.href);
    ui.split.setAttribute("data-view", "detail");
    globalThis.scrollTo(0, 0);
    const t = ui.panel.querySelector("h2");
    if (t) t.focus();
  } else setParams({ step: id });
}

function focusRow(id) {
  const b = ui && ui.list.querySelector('[data-step="' + id + '"]');
  if (b) b.focus({ preventScroll: true });
}

function showList() {
  const st = globalThis.history.state;
  if (st && st.pushed) {
    globalThis.history.back();
    return;
  }
  ui.split.setAttribute("data-view", "list");
  setParams({ step: null });
  focusRow(sel);
}

globalThis.addEventListener("popstate", (e) => {
  if (!ui) return;
  const st = e.state || {};
  const id = new URLSearchParams(globalThis.location.search).get("step");
  if (id && view.byId[id] && st.view === "detail") {
    sel = id;
    drawList();
    redrawEditor();
    ui.split.setAttribute("data-view", "detail");
    return;
  }
  ui.split.setAttribute("data-view", "list");
  globalThis.scrollTo(0, st.scroll || 0);
  focusRow(sel);
});

// ---------- Step actions ----------

async function structural(ops, after) {
  await flush();
  enqueue(ops, { immediate: true });
  await flush();
  if (after) after();
}

async function moveStep(id, dir) {
  const s = view.byId[id];
  if (!s) return;
  const to = dir === "up" ? s.index - 1 : s.index + 1;
  if (to < 0 || to >= view.steps.length) return;
  await structural([{ op: "moveStep", from: s.index, to }]);
  announce("Moved to step " + (to + 1) + " of " + view.steps.length + ".");
  focusBtn(dir === "up" ? "Move up" : "Move down");
}

function focusBtn(text) {
  const b = [...ui.panel.querySelectorAll(".ui-editor-head .btn")].find((x) => x.textContent.startsWith(text) && !x.disabled) || ui.panel.querySelector(".ui-editor-head h2");
  if (b) b.focus();
}

async function deleteStep(id) {
  const s = view.byId[id];
  if (!s) return;
  const next = view.steps[s.index + 1] || view.steps[s.index - 1];
  await structural([{ op: "deleteStep", index: s.index }]);
  sel = next && view.byId[next.id] ? next.id : view.steps[0] ? view.steps[0].id : "";
  setParams({ step: sel || null });
  draw();
  announce("Step deleted. Revert puts it back.");
  if (ui) focusRow(sel);
}

async function revertStep(id) {
  // A changed or moved step goes back to what is running, a step added in the draft (n1) is taken out, and a deleted
  // one (listed by its running id) comes back.
  const target = view.byId[id];
  await structural([{ op: "revertStep", id: target ? target.runningId || target.id : id }]);
  if (!view.byId[sel]) sel = view.steps[0] ? view.steps[0].id : "";
  draw();
}

async function addStep(kind, module) {
  const index = view.steps.length;
  await structural([{ op: "insertStep", index, step: newStepValue(schema, labels, kind, module) }]);
  const created = view.steps[index];
  if (created) {
    sel = created.id;
    modes.delete(sel);
    setParams({ step: sel });
  }
  draw();
  if (ui) {
    if (isPhone()) ui.split.setAttribute("data-view", "detail");
    const t = ui.panel.querySelector("h2");
    if (t) t.focus();
  }
  announce("Step added at the end.");
}

/** The value a new condition starts with: on for a yes or no, else the field's default or the smallest value it takes. */
function startValue(prop) {
  if (prop.type === "boolean") return true;
  if (prop.default !== undefined) return prop.default;
  if (prop.type === "integer" || prop.type === "number") return prop.minimum != null ? prop.minimum : prop.exclusiveMinimum != null ? prop.exclusiveMinimum + 1 : 1;
  if (prop.type === "array") return [];
  if (prop.type === "string") return "";
  return {};
}

async function addCondition({ stepId, key, unless }) {
  const s = view.byId[stepId];
  if (!s) return;
  const prop = schema.$defs.BuiltinFilter.properties[key];
  const path = ["Steps", s.index, "Filter", unless ? "Unless" : "Builtin", key];
  await structural([{ op: "set", path, value: startValue(prop) }]);
  redrawEditor();
  if (ui.ed) ui.ed.focusField(key);
}

async function deleteCondition({ stepId, field }) {
  const s = view.byId[stepId];
  if (!s) return;
  await structural([{ op: "unset", path: field.path }]);
  redrawEditor();
  const b = ui.panel.querySelector(".ui-addcond");
  if (b) b.focus();
}

async function saveYaml({ stepId, index, text }) {
  const s = view.byId[stepId];
  if (!s || text === s.yaml) return;
  yamlErrors.delete(stepId);
  await structural([{ op: "setStepYAML", index, yaml: text }]);
  if (!yamlErrors.has(stepId)) redrawEditor();
}

// ---------- Loading ----------

/**
 * Reads the config again. reloaded: a job finished (this tab's or another's), so what the editor holds from before it is
 * stale. Typed text that was not sent, or is held because it is not valid, is not thrown away: the editor is then not drawn
 * again and the page says so. Otherwise the held values go, and the editor is drawn again with focus kept where it was.
 */
async function load(reloaded = false) {
  const unsent = reloaded && loaded && (pending.size > 0 || held.size > 0 || !!hold);
  const inList = !!ui && ui.list.contains(document.activeElement);
  const inPanel = !!ui && ui.panel.contains(document.activeElement);
  try {
    if (!labels) labels = await loadLabels();
    if (!schema) schema = await api.schema();
    cfg = await api.config();
    rebuildView();
    bar.setConfig(cfg);
  } catch (err) {
    loaded = false;
    if (err && err.status === 401) return;
    const n = notice({ kind: "critical", text: err && err.message ? err.message : "The config could not be read.", action: "Try again" });
    n.addEventListener("bap:action", () => load());
    root.replaceChildren(n);
    ui = null;
    return;
  }
  loaded = true;
  if (!isStepId(sel) || !view.byId[sel]) sel = view.steps[0] ? view.steps[0].id : "";
  if (unsent) {
    failure = { text: (labels.draftbar && labels.draftbar.configChanged) || "The running config changed while you were typing." };
    drawBanner();
    drawList();
    drawNotes();
    return;
  }
  if (reloaded) {
    held.clear();
    fieldErrors.clear();
    yamlErrors.clear();
    failure = null;
  }
  draw();
  if (reloaded) {
    if (inPanel && ui.ed) {
      const title = ui.panel.querySelector("h2");
      if (title) title.focus({ preventScroll: true });
    } else if (inList) focusRow(sel);
  }
  if (isPhone() && params.get("step") && view.byId[params.get("step")]) ui.split.setAttribute("data-view", "detail");
}

// A draft changed (this page's own write, or another tab): take it unless it is what the page already has.
store.on("draft", (data) => {
  if (!loaded || !data) return;
  const next = data.draft || null;
  const have = cfg.draft || null;
  if ((next && have && next.rev === have.rev) || (!next && !have)) return;
  noteDraft(next);
  if (busy || pending.size || hold) return; // this page is writing: its own answer follows
  failure = null;
  draw();
});
store.on("resync", () => {
  if (loaded && !busy && !pending.size) load();
});
store.subscribe(() => {
  if (!loaded || !ui) return;
  rebuildView();
  drawList();
  syncDisabled();
});

// Leaving a box sends what was typed in it. When focus goes out of the editor altogether, the editor is drawn again
// once the answer is in, so its "Running" lines and Revert buttons are there; with focus still inside it, a redraw
// would take the next control from under the pointer.
root.addEventListener("focusout", (e) => {
  const next = e.relatedTarget;
  const leaving = !next || !ui || !ui.panel.contains(next);
  if (!ui || !ui.panel.contains(e.target)) return;
  Promise.resolve(flush()).then(() => {
    if (leaving && stale && ui && ui.ed && !pending.size && !busy && !ui.panel.contains(document.activeElement)) redrawEditor();
  });
});
globalThis.addEventListener("pagehide", () => {
  if (pending.size) flush();
});

/** A problem the bar lists: show its step and put focus in its box, keeping what was typed. */
function focusProblem(p) {
  if (!loaded || !p.stepId || !view.byId[p.stepId]) return;
  if (sel !== p.stepId || (isPhone() && ui.split.getAttribute("data-view") !== "detail")) select(p.stepId, true);
  if (ui && ui.ed) ui.ed.focusField(p.key);
}

// The bar sends what is typed before it applies, writes Revert through this page's queue, lists the typed values that are
// not valid, and has the page read everything again after an Apply, Restore or Reload.
bar.attach({
  settle: () => flush(),
  ops: async (ops) => {
    await structural(ops);
    draw();
  },
  problems: () => (loaded ? heldProblems(held, view, schema, labels) : []),
  focus: focusProblem,
  reload: () => load(true),
});

root.setAttribute("aria-busy", "true");
root.replaceChildren(h("div", { class: "a-split p-layout" }, h("div", { class: "a-wait a-list" }, skeletonRows(4)), h("div", { class: "a-wait a-detail" }, h("div", { class: "a-panel" }, skeletonText(6)))));
// Not before the session is known: a page that is on its way to the login page asks the API for nothing.
if (store.getState().session === "in") load();
else {
  const off = store.subscribe((state) => {
    if (state.session !== "in") return;
    off();
    load();
  });
}

