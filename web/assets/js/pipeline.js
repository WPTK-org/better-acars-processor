// The Pipeline page: the steps a message goes through, in order, each with what it did since the program started, and
// the editor of the selected step (Form or YAML). Query: step=<step id> (s2, or n1 for a step added in the draft).
// On a phone the list and the editor take the screen one at a time, with Back.
//
// Every change goes to the program as ops on the draft (POST /api/draft/ops). A typed value that is not valid is kept in
// the box and never sent. Ops are sent one request at a time, a field's quick changes sent as one, and the answer's
// rev is the next request's rev. Step ids come from the program: running steps s<k>, steps added in the draft n<k>.

import { api } from "./api.js";
import { heldProblems } from "./draftmodel.js";
import { newStepValue, same, stepsView } from "./model.js";
import { createWriter } from "./opqueue.js";
import { ready } from "./shell.js";
import { conditions, fill, loadLabels } from "./store.js";
import { announce, backButton, empty, h, isPhone, notice, plural, setParams, skeletonRows, skeletonText } from "./ui/core.js";
import { addStepButton, deletedList, editor, stepList } from "./ui/steps.js";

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
// A typed value that is not valid (held, never sent) and a sentence from the program (fieldErrors), each kept by the step's
// id and the setting's place inside the step, so a move, a delete or a revert of another step does not shift them.
const held = new Map();
const fieldErrors = new Map();
let pageFailure = null; // a sentence for a read that failed while the page was already drawn

const isStepId = (v) => /^[sn][0-9]{1,6}$/.test(v || "");
const pathKey = (p) => JSON.stringify(p);
const markKey = (step, path) => step + "|" + pathKey(path.slice(2));
const mark = (map, step, path, text) => map.set(markKey(step, path), { step, rel: path.slice(2), text });
const unmark = (map, step, path) => map.delete(markKey(step, path));
const clearStep = (id) => {
  for (const map of [held, fieldErrors]) for (const [k, v] of map) if (v.step === id) map.delete(k);
  yamlErrors.delete(id);
};
const words = (group, key, vars) => fill(((labels && labels[group]) || {})[key] || key, vars || {});
const say = (key, vars) => words("writes", key, vars);
const pword = (key, vars) => words("pipeline", key, vars);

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
/**
 * Every button that writes is off while the program does not answer. Not while a request runs: a button switched off
 * between the press and the release of a click never gets the click, and the writer sends one request at a time anyway.
 */
const writesOff = () => offline();

function rebuildView() {
  view = stepsView(cfg, { schema, labels, counts: counts() });
}

// ---------- Writing ----------

let stale = false; // the editor's "Running" lines are older than the draft: it is drawn again when focus leaves it
let shownFailure = null;

const refreshStatus = () => store.refreshStatus({ timeoutMs: 4000 }).catch(() => {});

const writer = createWriter({
  api: (rev, ops) => api.draftOps(rev, ops),
  rev: currentRev,
  view: () => view,
  offline,
  readonly: readonlyReason,
  onDraft: noteDraft,
  reload: load,
  onWritten: afterWrite,
  onChange() {
    syncDisabled();
    if (writer.failure !== shownFailure) drawNotes();
  },
  fieldError(step, path, text) {
    if (!step) return;
    mark(fieldErrors, step, path, text);
    if (step === sel) markFieldError(path, text);
  },
  yamlError(step, e) {
    yamlErrors.set(step, e);
    redrawEditor();
  },
  hold(paths, on) {
    for (const p of paths) {
      const w = ui && ui.ed && ui.ed.fieldFor(p);
      if (w && (on ? w.demand : w.undemand)) (on ? w.demand : w.undemand)();
    }
  },
  demandable: (paths) => paths.filter((p) => ui && ui.ed && ui.ed.fieldFor(p) && ui.ed.fieldFor(p).demand),
  say,
  revconflict: () => (labels.states && labels.states.revconflict) || { text: "The draft changed somewhere else." },
  refreshStatus,
});

function noteDraft(draft) {
  cfg.draft = draft;
  rebuildView();
  bar.setDraft(draft);
}

function markFieldError(path, message) {
  if (!path || !ui || !ui.ed) return;
  const w = ui.ed.fieldFor(path);
  if (w && w.setError) w.setError(message);
}

/** After a write, the editor is drawn again only when its shape changed; a typed box is never redrawn under the cursor. */
function afterWrite(ops) {
  if (!ui) return;
  // A list draws its own rows (Add, Delete, Move), so a change to its items does not draw the editor again.
  const ITEM = ["insertItem", "deleteItem", "moveItem"];
  const structural = ops.some((op) => !(op.op === "set" || op.op === "unset" || op.op === "revert" || ITEM.includes(op.op)) || (op.path && op.path.length < 4));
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

/** The paths of the other settings of field f's object that hold a secret or a reference that is kept. */
function blockSecrets(f) {
  if (!ui || !ui.ed) return [];
  const prefix = f.path.slice(0, -1);
  const out = [];
  for (const [k, w] of ui.ed.wraps) {
    const p = JSON.parse(k);
    if (p.length === prefix.length + 1 && prefix.every((x, i) => x === p[i]) && w.stored && w.stored()) out.push(p);
  }
  return out;
}

// ---------- What the editor says ----------

const stepOfEvent = (e) => {
  const ed = e.target && e.target.closest ? e.target.closest(".ui-editor") : null;
  return (ed && ed.dataset.step) || sel;
};

function onOps(e) {
  const { field, ops, value, secret } = e.detail;
  e.stopPropagation();
  const step = stepOfEvent(e);
  unmark(held, step, field.path);
  unmark(fieldErrors, step, field.path);
  bar.refresh();
  if (!ops.length) return;
  const moved = !!field.sendsto && !same(value, field.value);
  // Only a secret or reference that is kept has to be entered again, and not the one being typed now.
  const stored = moved ? blockSecrets(field).filter((p) => pathKey(p) !== pathKey(field.path)) : [];
  writer.change(ops, { step, secret, field: { path: field.path, sendsto: !!field.sendsto, moved, stored } });
}

function onInvalid(e) {
  const { field, error } = e.detail;
  e.stopPropagation();
  mark(held, stepOfEvent(e), field.path, error);
  bar.refresh();
}

function onRevert(e) {
  e.stopPropagation();
  const f = e.detail.field;
  const step = stepOfEvent(e);
  unmark(fieldErrors, step, f.path);
  unmark(held, step, f.path);
  bar.refresh();
  writer.edit([{ op: "revert", path: f.path }], { step, immediate: true });
  writer.flush().then(redrawEditor);
}

function onSecret(e) {
  e.stopPropagation();
  const { field, filled, ops } = e.detail;
  if (filled) return;
  // A secret that was entered again for a held change never went out; one that did is taken back.
  if (!writer.secretCleared(field.path) && ops) writer.edit(ops, { step: stepOfEvent(e), immediate: true });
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
  const say_ = (state, kind, shown = lines) =>
    notice({ kind, text: h("div", null, h("p", { class: "label" }, state.title), h("p", null, state.text), shown.map((l) => h("p", { class: "ui-key" }, l))) });
  if (c.draftunparsed) nodes.push(say_(states.draftunparsed || {}, "critical"));
  else if (c.checkfailed && lines.length) nodes.push(say_(states.checkfailed || {}, "critical"));
  else if (lines.length) {
    // The draft passes, but the program has something to say (a setting it does not know is ignored). Its last line only
    // says where the draft is, which the person has no use for.
    const said = lines.filter((l) => !/can be used$/.test(l));
    if (said.length) nodes.push(say_(states.checkwarnings || {}, null, said));
  }
  ui.banner.replaceChildren(...nodes);
  drawNotes();
}

function drawNotes() {
  if (!ui) return;
  const nodes = [];
  const failure = writer.failure || (pageFailure ? { text: pageFailure } : null);
  shownFailure = writer.failure;
  if (failure) {
    const again = failure.reapply && writer.refused.length;
    nodes.push(notice({ kind: "critical", text: h("div", null, failure.title ? h("p", { class: "label" }, failure.title) : null, h("p", null, failure.text)), action: again ? say("reapply") : null }));
  }
  ui.notes.replaceChildren(...nodes);
}

/** After a revision conflict or a program that did not answer: send the changes that were refused again. */
function reapply() {
  pageFailure = null;
  return writer.reapply();
}

function drawList() {
  if (!ui) return;
  const problems = {};
  for (const v of held.values()) problems[v.step] = (problems[v.step] || 0) + 1;
  const total = view.steps.length;
  ui.split.toggleAttribute("data-single", !total);
  if (!total) {
    const none = (labels.pipeline || {}).noSteps || {};
    const e = empty({ title: none.title, line: none.line });
    ui.list.replaceChildren(e);
    ui.count.textContent = "";
    return;
  }
  // Every status the program sends draws the list again: a row that had focus keeps it.
  const focused = ui.list.contains(document.activeElement) ? document.activeElement.getAttribute("data-step") : "";
  ui.list.replaceChildren(stepList(view, { selected: sel, problems, offline: offline() }));
  if (focused) focusRow(focused);
  ui.count.textContent = pword("stepsInOrder", { count: plural(total, "step") });
}

function drawDeleted() {
  if (!ui) return;
  const el = deletedList(view, { disabled: writesOff() || !!readonlyReason() });
  ui.deleted.replaceChildren(...(el ? [el] : []));
}

function selected() {
  return view.byId[sel] || null;
}

let pressing = false; // a pointer is down: a button drawn again now would be gone before the click lands
let drawAfterPress = false;
globalThis.addEventListener("pointerdown", () => (pressing = true), true);
for (const name of ["pointerup", "pointercancel"]) {
  globalThis.addEventListener(
    name,
    () => {
      pressing = false;
      if (drawAfterPress) {
        drawAfterPress = false;
        setTimeout(() => !pressing && ui && redrawEditor(), 0); // after the click that the press makes
      }
    },
    true,
  );
}

function redrawEditor() {
  if (!ui) return;
  if (pressing) {
    drawAfterPress = true;
    return;
  }
  stale = false;
  // Focus inside a setting is put back on the same setting once the editor is drawn again.
  const active = document.activeElement;
  const holder = active && ui.panel.contains(active) && active.closest ? active.closest("[data-path]") : null;
  const keep = holder ? holder.getAttribute("data-path") : null;
  const step = selected();
  if (!step) {
    const none = (labels.pipeline || {}).selectStep || {};
    ui.panel.replaceChildren(empty({ title: none.title, line: none.line }));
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
  for (const v of [...held.values(), ...fieldErrors.values()]) {
    if (v.step !== step.id) continue;
    const w = ed.fieldFor(["Steps", step.index, ...v.rel]);
    if (w && w.setError) w.setError(v.text);
  }
  if (keep && !ui.panel.contains(document.activeElement)) {
    try {
      const w = ed.fieldFor(JSON.parse(keep));
      if (w && w.focusControl) w.focusControl();
    } catch {
      // a setting that is not there any more has nothing to focus
    }
  }
}

/** A write that changed only values: the boxes stay as typed, the lines that compare with running are redrawn. */
function patchEditor() {
  // The running lines and Revert buttons come from the draft; they are redrawn when focus has left the editor.
  const active = document.activeElement;
  if (ui.panel.contains(active) && active !== ui.panel) {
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
  const ro = readonlyReason();
  ui.panel.toggleAttribute("data-writing", writer.busy > 0);
  for (const b of root.querySelectorAll(".ui-editor-foot .btn, .ui-editor-head .ui-toolbar .btn, .ui-deleted .btn")) {
    b.disabled = off || !!ro || b.hasAttribute("data-fixed-off");
  }
  // The Add step button is always there; when it cannot act it says why.
  ui.add.disabled = off || !!ro;
  const why = ro ? say("readonly", { reason: ": " + ro + "." }) : off && writer.busy === 0 ? pword("addOff") : "";
  if (why) {
    ui.add.setAttribute("title", why);
    ui.add.setAttribute("aria-description", why);
  } else {
    ui.add.removeAttribute("title");
    ui.add.removeAttribute("aria-description");
  }
}

function build() {
  const split = h("div", { class: "a-split p-layout", "data-view": "list" });
  const count = h("p", { class: "caption" });
  const list = h("div", { class: "p-list" });
  const deleted = h("div", { class: "p-deleted" });
  const banner = h("div", { class: "p-banner" });
  const notes = h("div", { class: "p-notes", "aria-live": "polite" });
  const add = addStepButton({ schema, labels, disabled: writesOff() || !!readonlyReason() });
  const left = h("section", { class: "a-list", "aria-label": "Steps" }, banner, notes, h("div", { class: "p-listhead" }, count, add), list, deleted);
  const panel = h("section", { class: "a-panel p-panel" });
  const detail = h("div", { class: "a-detail p-detail" }, backButton("Steps", showList), panel);
  split.append(left, detail);
  root.removeAttribute("aria-busy");
  root.replaceChildren(split);
  ui = { split, count, list, deleted, banner, notes, panel, add, ed: null };

  notes.addEventListener("bap:action", () => reapply());
  split.addEventListener("bap:select", (e) => select(e.detail.stepId, true));
  split.addEventListener("bap:ops", onOps);
  split.addEventListener("bap:invalid", onInvalid);
  split.addEventListener("bap:revert", onRevert);
  split.addEventListener("bap:rows", onRows);
  split.addEventListener("bap:mode", (e) => {
    modes.set(e.detail.stepId, e.detail.mode);
    writer.flush().then(() => {
      if (!ui) return;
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
  split.addEventListener("bap:secret", onSecret);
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
  writer.flush();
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
// Each runs its ops after what waits, and goes on (selection, focus, the words for a screen reader) only when they went through.

function focusEditorButton(...names) {
  const buttons = [...ui.panel.querySelectorAll(".ui-editor-head .btn")];
  const b = names.map((n) => buttons.find((x) => x.textContent.startsWith(n) && !x.disabled)).find(Boolean) || ui.panel.querySelector(".ui-editor-head h2");
  if (b) b.focus();
}

async function moveStep(id, dir) {
  const s = view.byId[id];
  if (!s) return;
  const to = dir === "up" ? s.index - 1 : s.index + 1;
  if (to < 0 || to >= view.steps.length) return;
  if (!(await writer.run([{ op: "moveStep", from: s.index, to }], { step: id })) || !ui) return;
  const now = view.byId[id];
  announce(pword("moved", { pos: now ? now.pos : to + 1, total: view.steps.length }));
  focusEditorButton(...(dir === "up" ? ["Move up", "Move down"] : ["Move down", "Move up"]));
}

async function deleteStep(id) {
  const s = view.byId[id];
  if (!s) return;
  const next = view.steps[s.index + 1] || view.steps[s.index - 1];
  if (!(await writer.run([{ op: "deleteStep", index: s.index }], { step: id })) || !ui) return;
  clearStep(id);
  sel = next && view.byId[next.id] ? next.id : view.steps[0] ? view.steps[0].id : "";
  setParams({ step: sel || null });
  draw();
  announce(pword("deleted"));
  if (sel) focusRow(sel);
  else ui.add.focus();
}

async function revertStep(id) {
  // A changed or moved step goes back to what is running, a step added in the draft (n1) is taken out, and a deleted
  // one (listed by its running id) comes back.
  const target = view.byId[id];
  if (!(await writer.run([{ op: "revertStep", id: target ? target.runningId || target.id : id }], {})) || !ui) return;
  clearStep(id);
  const back = target ? null : view.byId[id] || view.byRunningId[id];
  if (back) {
    sel = back.id;
    setParams({ step: sel });
  } else if (!view.byId[sel]) sel = view.steps[0] ? view.steps[0].id : "";
  draw();
  announce(pword("reverted"));
  if (back) focusRow(back.id);
}

async function addStep(kind, module) {
  const index = view.steps.length;
  if (!(await writer.run([{ op: "insertStep", index, step: newStepValue(schema, labels, kind, module) }], {})) || !ui) return;
  const created = view.steps[index];
  if (created) {
    sel = created.id;
    modes.delete(sel);
    setParams({ step: sel });
  }
  draw();
  if (isPhone()) ui.split.setAttribute("data-view", "detail");
  const t = ui.panel.querySelector("h2");
  if (t) t.focus();
  announce(pword("added"));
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
  const prop = schema.$defs.BuiltinFilter.properties[key];
  if (!s || !prop) return;
  const part = unless ? "Unless" : "Builtin";
  if (!(await writer.run([{ op: "set", path: ["Steps", s.index, "Filter", part, key], value: startValue(prop) }], { step: stepId })) || !ui) return;
  redrawEditor();
  const now = view.byId[stepId];
  if (now && ui.ed) ui.ed.focusField(["Steps", now.index, "Filter", part, key]);
}

async function deleteCondition({ stepId, field }) {
  if (!view.byId[stepId]) return;
  if (!(await writer.run([{ op: "unset", path: field.path }], { step: stepId })) || !ui) return;
  redrawEditor();
  const b = ui.panel.querySelector(".ui-addcond");
  if (b) b.focus();
}

async function saveYaml({ stepId, text }) {
  const s = view.byId[stepId];
  if (!s || text === s.yaml) return;
  yamlErrors.delete(stepId);
  const ok = await writer.run([{ op: "setStepYAML", index: s.index, yaml: text }], { step: stepId });
  if (ok && ui && !yamlErrors.has(stepId)) redrawEditor();
}

// ---------- Loading ----------

/** Where focus is on the page, so that drawing it again does not lose it: "list", "panel" or "". */
function focusWhere() {
  if (!ui) return "";
  return ui.list.contains(document.activeElement) ? "list" : ui.panel.contains(document.activeElement) ? "panel" : "";
}

/** After the page was drawn again: focus goes back to the selected step's row, or to the heading of its editor. */
function restoreFocus(where) {
  if (!ui) return;
  if (where === "panel" && ui.ed) {
    const title = ui.panel.querySelector("h2");
    if (title) title.focus({ preventScroll: true });
  } else if (where === "list") focusRow(sel);
}

/**
 * Reads the config again. reloaded: a job finished (this tab's or another's), so what the editor holds from before it is
 * stale. Typed text that was not sent, or is held because it is not valid, is not thrown away: the editor is then not drawn
 * again and the page says so. Otherwise the held values go, and the editor is drawn again with focus kept where it was.
 */
async function load(reloaded = false) {
  const unsent = reloaded && loaded && (writer.working || held.size > 0);
  const where = focusWhere();
  try {
    if (!labels) labels = await loadLabels();
    if (!schema) schema = await api.schema();
    cfg = await api.config();
    rebuildView();
    bar.setConfig(cfg);
  } catch (err) {
    if (err && err.status === 401) return false;
    const text = err && err.message ? err.message : pword("loadFailed");
    if (ui && loaded) {
      // The page is drawn: it stays, and says so.
      pageFailure = text;
      drawNotes();
      return false;
    }
    const n = notice({ kind: "critical", text, action: pword("tryAgain") });
    n.addEventListener("bap:action", () => load());
    root.replaceChildren(n);
    ui = null;
    loaded = false; // nothing is drawn: the page is not loaded
    return false;
  }
  pageFailure = null;
  loaded = true;
  if (!isStepId(sel) || !view.byId[sel]) sel = view.steps[0] ? view.steps[0].id : "";
  if (unsent) {
    // Not drawn again, so that nothing typed is lost; the bar and the list know the new config.
    pageFailure = (labels.draftbar && labels.draftbar.configChanged) || "The running config changed while you were typing.";
    drawBanner();
    drawList();
    return true;
  }
  if (reloaded) {
    held.clear();
    fieldErrors.clear();
    yamlErrors.clear();
  }
  draw();
  if (reloaded) restoreFocus(where);
  if (isPhone() && params.get("step") && view.byId[params.get("step")]) ui.split.setAttribute("data-view", "detail");
  return true;
}

// A draft changed (another tab): take it unless it is what the page already has. While this page is writing, or holds
// changes back, it keeps its own: its next request goes out on the old rev, and the answer to that brings the new draft in.
store.on("draft", (data) => {
  if (!loaded || !data) return;
  const next = data.draft || null;
  const have = cfg.draft || null;
  if ((next && have && next.rev === have.rev) || (!next && !have)) return;
  if (writer.working) return;
  const where = focusWhere();
  noteDraft(next);
  if (!writer.refused.length) writer.clearFailure();
  draw();
  restoreFocus(where);
});
store.on("resync", () => {
  if (loaded && !writer.working) load();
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
  Promise.resolve(writer.flush()).then(() => {
    if (leaving && stale && ui && ui.ed && !writer.queued && !writer.busy && !ui.panel.contains(document.activeElement)) redrawEditor();
  });
});
globalThis.addEventListener("pagehide", () => {
  if (writer.queued) writer.flush();
});

/** A problem the bar lists: show its step and put focus in its box, keeping what was typed. */
function focusProblem(p) {
  if (!loaded || !p.stepId || !view.byId[p.stepId]) return;
  if (sel !== p.stepId || (isPhone() && ui.split.getAttribute("data-view") !== "detail")) select(p.stepId, true);
  if (ui && ui.ed) ui.ed.focusField(p.key);
}

/** The typed values the page holds, by their place in the config as the bar names them: ["Steps", index, ...setting]. */
function heldByPath() {
  const out = new Map();
  for (const v of held.values()) {
    const s = view.byId[v.step];
    if (s) out.set(pathKey(["Steps", s.index, ...v.rel]), v.text);
  }
  return out;
}

// The bar sends what is typed before it applies, writes Revert through this page's queue, lists the typed values that are
// not valid, and has the page read everything again after an Apply, Restore or Reload.
bar.attach({
  settle: () => writer.flush(),
  ops: async (ops) => {
    if (await writer.run(ops, {})) draw();
  },
  problems: () => (loaded ? heldProblems(heldByPath(), view, schema, labels) : []),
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
