// The Pipeline page: the steps a message goes through, in order, each with what it did since the program started, and
// the editor of the selected step (Form or YAML). Query: step=<step id> (s2, or n1 for a step added in the draft).
// On a phone the list and the editor take the screen one at a time, with Back.
//
// Every change goes to the program as ops on the draft (POST /api/draft/ops). A typed value that is not valid is kept in
// the box and never sent. Ops are sent one request at a time, a field's quick changes sent as one, and the answer's
// rev is the next request's rev. Step ids come from the program: running steps s<k>, steps added in the draft n<k>.

import { api } from "./api.js";
import { heldProblems, pathInfo, typedWords } from "./draftmodel.js";
import { becauseOf } from "./format.js";
import { choosesGroups, savedPosition, testRev } from "./llmmodel.js";
import { applyOpIn, newConditionValue, newStepValue, opStepNumber, same, stepsView } from "./model.js";
import { createWriter, isRowOp, newIds, pathAfter, placeIn, sameRows } from "./opqueue.js";
import { createNews, readPast, serialReads } from "./serialreads.js";
import { ready } from "./shell.js";
import { conditions, configHasSource, fill, loadLabels } from "./store.js";
import { announce, backButton, empty, h, isPhone, notice, plural, setParams, skeletonRows, skeletonText } from "./ui/core.js";
import { showUnsent } from "./ui/fields.js";
import { createLLM } from "./ui/llm.js";
import { askPassword } from "./ui/password.js";
import { addStepButton, deletedList, editor, stepList } from "./ui/steps.js";

const shell = await ready;
const { store, press } = shell; // press: nothing is drawn again under a pressed pointer (press.js)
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
// A typed value that is not valid (held, never sent) and one the program refused (fieldErrors), with its sentence and what
// is in the box (raw; never a secret), each kept by the step's id and the setting's place inside the step, so a move, a
// delete or a revert of another step does not shift them. about: the setting that was changed, when it is another one than
// the setting the sentence stands under.
const held = new Map();
const fieldErrors = new Map();
let touched = []; // the settings changed in the editor since it was drawn: a group that holds one of them stays shown
const showEnabled = new Set(); // step ids whose Enabled switch was shown: it stays while the editor of that step is open
let pageFailure = null; // a sentence for a read that failed while the page was already drawn
let staleConfig = false; // another tab's job changed the config while typed values were held or not yet sent: the editor is not drawn again

const isStepId = (v) => /^[sn][0-9]{1,9}$/.test(v || "");
const pathKey = (p) => JSON.stringify(p);
const markKey = (step, path) => step + "|" + pathKey(path.slice(2));
const mark = (map, step, path, text, more) => map.set(markKey(step, path), { step, at: path[1], rel: path.slice(2), text, ...more });
/** A value that is not valid, or was refused, as the change it would have been: for a sentence that names it. */
const asChange = (v) => ({ op: { op: "set", path: ["Steps", v.at, ...v.rel], value: v.raw }, step: v.step });
/** What the page holds for a setting, and for the settings inside it, is dropped: it has another value now. */
function unmark(step, path) {
  const rel = path.slice(2);
  const inside = (at) => !!at && rel.every((x, i) => x === at[i]);
  for (const map of [held, fieldErrors]) {
    for (const [k, v] of map) {
      if (v.step !== step || !(inside(v.rel) || inside(v.about))) continue;
      map.delete(k);
      if (!inside(v.rel) && step === sel) markFieldError(["Steps", path[1], ...v.rel], ""); // its sentence stands under a box that nobody typed in
    }
  }
}
/** A row of a list was added, moved or deleted (op): what the page holds in the list follows its row, and goes with a deleted one. */
function followRows(step, op) {
  const list = { ...op, path: op.path.slice(2) };
  for (const map of [held, fieldErrors]) {
    const inList = [...map].filter(([, v]) => v.step === step && list.path.every((k, i) => k === v.rel[i]));
    for (const [k] of inList) map.delete(k);
    for (const [, v] of inList) {
      const rel = v.rel.length > list.path.length && pathAfter(v.rel, list);
      if (rel) map.set(step + "|" + pathKey(rel), { ...v, rel });
    }
  }
}
const clearStep = (id) => {
  for (const map of [held, fieldErrors]) for (const [k, v] of map) if (v.step === id) map.delete(k);
  showEnabled.delete(id);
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
  shell.setDraftSources(!!cfg.draft && configHasSource(cfg.draft.effective));
}

// ---------- Writing ----------

let editorRev = ""; // the running config's rev the editor on screen was drawn from: what is typed in it was made under that rev
let formRev = ""; // the rev of the draft whose rows and addresses that editor shows; "" when it shows some that are not to be
let formStep = null; // that draft's step in that editor: null when the editor shows rows and addresses that are not to be
const drawnFrom = () => ({ base: editorRev, draft: formRev });
let drafts = 0; // how many drafts the page was told of: an answer that was on its way meanwhile may be older
let stale = false; // the editor's "Running" lines are older than the draft: it is drawn again when focus leaves it
let shownFailure = null;

const refreshStatus = () => store.refreshStatus({ timeoutMs: 4000 }).catch(() => {});

/** The setting a change is about, in the form's words and with its step's title: "Address in step 2 (Send to Webhook)". */
function settingWords(step, path) {
  const title = view.byId[step] ? view.byId[step].title : "";
  // The step's place in the page's own list: a step added in the draft (n1) or moved has a place there, and none in the running id.
  const n = view.byId[step] ? view.byId[step].index + 1 : opStepNumber({ path });
  return say("inStep", { setting: pathInfo(schema, labels, path).label, n }) + (title ? " (" + title + ")" : "");
}

/** One change that was not saved, in the form's words, with what was typed: "Name in step 2 (Boston)", or a step's title for a change to the step. */
function describeChange(op, step) {
  // The number the op was made for: the step id of an entry from an older form can name another step now.
  const n = opStepNumber(op);
  if (op.op === "setStepYAML") return say("inStep", { setting: pword("stepYaml"), n });
  if (!Array.isArray(op.path) || op.path[0] !== "Steps") {
    // A change that names its step by id (Revert of a step) has no number of its own: the step as the page lists it.
    const here = view.byId[step] || (n ? null : view.byId[op.id] || view.byRunningId[op.id]);
    if (!n) return (here && (here.title || say("step", { n: here.index + 1 }))) || say("aStep");
    return (here && here.index + 1 === n && here.title) || say("step", { n });
  }
  const info = pathInfo(schema, labels, op.path);
  return say("inStep", { setting: info.label, n }) + typedWords(op, info, labels);
}

const writer = createWriter({
  api: (rev, ops, opts) => api.draftOps(rev, ops, opts),
  rev: currentRev,
  base: () => cfg.running.rev,
  describe: describeChange,
  confirm: ({ message, step, path, wrong }) => askPassword({ text: message, setting: step && path ? settingWords(step, path) : "", wrong, words: (labels.writes || {}).password }),
  view: () => view,
  offline,
  readonly: readonlyReason,
  onDraft: noteDraft,
  reload: load,
  onWritten: afterWrite,
  onGivenUp(changes) {
    dropMarks(view, changes);
    if (!changes.some(({ step }) => step === sel)) return;
    formRev = "";
    formStep = null;
    redrawEditor();
  },
  onChange() {
    news.look();
    syncDisabled();
    settleStale();
    if (writer.failure !== shownFailure) drawNotes();
    bar.refresh();
  },
  fieldError(step, path, text, op) {
    if (!step) return false; // a step that was not added has no box for the sentence
    // own: the box has the refused value. Else the sentence stands under another setting than the one that was changed.
    const own = !op || same(op.path, path);
    const raw = own && op && op.op === "set" && !pathInfo(schema, labels, path).secret ? { raw: op.value } : {};
    mark(fieldErrors, step, path, text, own ? { own, ...raw } : { own, about: op.path.slice(2) });
    if (step === sel) markFieldError(path, text);
    return true;
  },
  yamlError() {
    redrawEditor(); // the text and what the program said of it are in writer.yamlOf
    bar.refresh();
  },
  hold(paths, on, step) {
    drawList();
    if (step && step !== sel) return; // it is demanded when that step is drawn (redrawEditor)
    for (const p of paths) {
      const w = ui && ui.ed && ui.ed.fieldFor(p);
      if (w && (on ? w.demand : w.undemand)) (on ? w.demand : w.undemand)();
    }
  },
  // A step that is not shown cannot be asked: the program names the settings, and they are demanded when it is drawn.
  demandable: (paths, step) => (!step || step === sel ? paths.filter((p) => ui && ui.ed && ui.ed.fieldFor(p) && ui.ed.fieldFor(p).demand) : paths),
  sentTo(path) {
    const info = pathInfo(schema, labels, path);
    return info.secret ? info.sentTo : null;
  },
  onConflict,
  say,
  revconflict: () => (labels.states && labels.states.revconflict) || { text: "The draft changed somewhere else." },
  refreshStatus,
});

/** The page takes the draft that these changes of its own made. */
function noteDraft(draft, ops, order) {
  const was = view;
  drafts++;
  cfg.draft = draft;
  rebuildView();
  // The program numbered the steps anew before this change went out. Where a reverted step came back is not in the order.
  if (!ops.some((op) => op.op === "revertStep")) renumbered(order);
  dropMarks(was, null, ops);
  bar.setDraft(draft);
}

/**
 * What the page holds for a row (a value that is not valid, or was refused) is dropped, and named, when the rows of its
 * list are not the ones it was typed for: was (the view before) has other ones than the draft, or changes of rows were
 * given up. What was typed in a step that is gone goes with it, and is named unless this page took the step out (ops).
 */
function dropMarks(was, changes, ops) {
  const known = ops && !ops.some((op) => op.op === "setStepYAML" || op.op.startsWith("revert"));
  const rowsGone = (v) => (changes || []).some(({ op, step }) => isRowOp(op) && step === v.step && op.path.slice(2).every((k, i) => k === v.rel[i]));
  const gone = [];
  for (const map of [held, fieldErrors]) {
    for (const [k, v] of map) {
      const before = was.byId[v.step];
      const now = view.byId[v.step];
      if (now && !rowsGone(v) && (known || !before || sameRows(before.file, now.file, v.rel))) continue;
      map.delete(k);
      if (before && (now || !ops) && !("about" in v)) gone.push(asChange({ ...v, at: before.index }));
    }
  }
  if (gone.length) writer.dropped(gone);
}

/**
 * before: the ids the page's steps had, in the order they stand in now. The program numbers added steps anew when it was
 * started again: what the page holds for a step then goes with it. Answers whether that was so.
 */
function renumbered(before) {
  const to = newIds(before, view.steps);
  if (!to) return false;
  writer.renumber(to);
  for (const map of [held, fieldErrors]) {
    const all = [...map.values()];
    map.clear();
    for (const v of all) mark(map, to(v.step), ["Steps", 0, ...v.rel], v.text, { ...v, step: to(v.step) });
  }
  const chosen = [...modes];
  modes.clear();
  for (const [id, mode] of chosen) modes.set(to(id), mode);
  if (ui.ed) ui.ed.dataset.step = to(ui.ed.dataset.step);
  sel = to(sel);
  return true;
}

/** The draft changed somewhere else: the list and the editor show the new draft, and what was typed is put back in its box. */
function onConflict() {
  if (!ui) return;
  if (sel && !view.byId[sel]) {
    sel = view.steps[0] ? view.steps[0].id : "";
    setParams({ step: sel || null });
  }
  drawList();
  drawDeleted();
  drawBanner();
  redrawEditor();
}

function markFieldError(path, message) {
  if (!path || !ui || !ui.ed) return;
  const w = ui.ed.fieldFor(path);
  if (w && w.setError) w.setError(message);
}

const STRUCTURAL = ["insertStep", "deleteStep", "moveStep", "revertStep", "setStepYAML"];

/** After a write (rev: of the draft it was made on), the editor is drawn again only when its shape changed; a typed box is never redrawn under the cursor. */
function afterWrite(ops, rev) {
  if (!ui) return;
  // The editor is drawn again only for an op that changes which steps there are or what a step is made of. A change to a
  // value (a setting of a step or of its module, an item of a list) never draws it under the cursor. What a revert put
  // back is not in the boxes.
  const structural = ops.some((op) => STRUCTURAL.includes(op.op) || op.op === "revert");
  for (const { op, index } of ops) {
    const s = op === "setStepYAML" && view.steps[index];
    if (s && ui.ed && ui.ed.savedYaml && ui.ed.dataset.step === s.id) ui.ed.savedYaml(s.yaml);
  }
  const ids = view.steps.map((s) => s.id);
  if (!view.byId[sel] && sel) {
    sel = ids[0] || "";
    setParams({ step: sel || null });
  }
  drawList();
  drawDeleted();
  drawBanner();
  // It shows what was typed in it.
  if (!structural && formRev === rev) {
    formRev = currentRev();
    formStep = selected();
  }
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
  const row = ops.find(isRowOp);
  if (row) followRows(step, row);
  else unmark(step, field.path);
  bar.refresh();
  if (ops.length) {
    const moved = !!field.sendsto && !same(value, field.value);
    // Only a secret or reference that is kept has to be entered again, and not the one being typed now.
    const stored = moved ? blockSecrets(field).filter((p) => pathKey(p) !== pathKey(field.path)) : [];
    writer.change(ops, { step, secret, ...drawnFrom(), field: { path: field.path, sendsto: !!field.sendsto, moved, stored } });
    if (step === sel) touched.push(field.path);
  }
  // The groups of a language model step follow what Provider and Sign in with show, also while the change waits (for a
  // secret, or its turn). They are shown or hidden in place: the editor is not drawn again, so no typed text is lost.
  if (choosesGroups(field.path) && step === sel && ui && ui.ed && selected()) ui.ed.arrange(heldPathsOf(selected()));
  if (row && step === sel && ui && ui.ed && selected()) putBack(ui.ed, selected()); // the list has drawn its rows again
  // After the value is queued: a redraw for another tab's job then waits until the value has been written.
  settleStale();
}

function onInvalid(e) {
  const { field, raw, error } = e.detail;
  e.stopPropagation();
  mark(held, stepOfEvent(e), field.path, error, field.control === "secret" ? {} : { raw });
  bar.refresh();
}

function onRevert(e) {
  e.stopPropagation();
  const f = e.detail.field;
  const step = stepOfEvent(e);
  unmark(step, f.path);
  bar.refresh();
  // The field counts as reverted once the program has taken the request; a refused one leaves it as it was.
  const settled = typeof e.detail.settled === "function" ? e.detail.settled : () => {};
  if (!writer.edit([{ op: "revert", path: f.path }], { step, immediate: true, ...drawnFrom() })) {
    settled(false);
    writer.flush().then(redrawEditor);
    return;
  }
  writer.flush().then((ok) => {
    settled(ok);
    redrawEditor();
  });
}

function onSecret(e) {
  e.stopPropagation();
  const { field, filled, ops } = e.detail;
  if (filled) return;
  // A secret that was entered again for a held change never went out; one that did is taken back.
  const step = stepOfEvent(e);
  if (!writer.secretCleared(field.path, step) && ops) writer.edit(ops, { step, immediate: true, ...drawnFrom() });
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
    notice({ kind, text: h("div", null, h("p", { class: "label" }, state.title), h("p", null, state.text), shown.map((l) => h("p", { class: "ui-key ui-checkline" }, l))) });
  if (c.unexpanded) nodes.push(say_(states.unexpanded || {}, "critical", []));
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

const drawNotes = () => press.whenIdle(paintNotes, "notes");
function paintNotes() {
  if (!ui) return;
  const nodes = [];
  const failure = writer.failure || (pageFailure ? { text: pageFailure } : null);
  shownFailure = writer.failure;
  if (failure) {
    const again = failure.reapply && writer.refused.length;
    const action = again ? say("reapply") : offersLoad() ? (labels.draftbar || {}).loadNewConfig : null;
    nodes.push(notice({ kind: "critical", text: h("div", null, failure.title ? h("p", { class: "label" }, failure.title) : null, h("p", null, failure.text)), action }));
  }
  ui.notes.replaceChildren(...nodes);
}

/** After a revision conflict or a program that did not answer: send the changes that were refused again. */
function reapply() {
  pageFailure = null;
  return writer.reapply();
}

const drawList = () => press.whenIdle(paintList, "list");
function paintList() {
  if (!ui) return;
  const problems = {};
  for (const v of held.values()) problems[v.step] = (problems[v.step] || 0) + 1;
  const total = view.steps.length;
  ui.split.toggleAttribute("data-single", !total);
  // With no step and no draft, Add step is the one thing to do on the page.
  ui.add.classList.toggle("btn-primary", !total && !cfg.draft);
  if (!total) {
    const none = (labels.pipeline || {})[conditions(store.getState(), cfg).unexpanded ? "stepsNotShown" : "noSteps"] || {};
    const e = empty({ title: none.title, line: readonlyReason() ? none.lineReadonly : none.line });
    ui.list.replaceChildren(e);
    ui.count.textContent = "";
    return;
  }
  // A step that waits for a secret and is not the one shown says so in its row, until it is drawn and asks for it.
  const needs = new Set(writer.heldSteps.filter((id) => id !== sel));
  // A list drawn again must not take focus from the row the person is on.
  const active = document.activeElement;
  const row = active && ui.list.contains(active) && active.closest ? active.closest("[data-step]") : null;
  ui.list.replaceChildren(stepList(view, { selected: sel, problems, needs, needsText: pword("needsValue"), offline: offline() }));
  if (row) focusRow(row.getAttribute("data-step"));
  ui.count.textContent = pword("stepsInOrder", { count: plural(total, "step") });
}

const drawDeleted = () => press.whenIdle(paintDeleted, "deleted");
function paintDeleted() {
  if (!ui) return;
  const el = deletedList(view, { disabled: writesOff() || !!readonlyReason() });
  ui.deleted.replaceChildren(...(el ? [el] : []));
}

function selected() {
  return view.byId[sel] || null;
}

// The language model controls of the step form (Test connection, sign-in, which groups are drawn). They ask the page what it
// knows of the step.
let llm = null;
function llmHook() {
  if (!llm) {
    llm = createLLM({
      words: labels.llm,
      labelOf: (key) => (labels.labels && labels.labels[key]) || "",
      order: (key) => (labels.order && labels.order[key]) || [],
      subscribe: (fn) => store.subscribe(fn),
      context(index) {
        const step = view && view.steps[index];
        if (!step) return null;
        const reason = readonlyReason();
        return {
          id: step.id,
          isNew: step.isNew,
          state: step.state,
          position: savedPosition(cfg.running.steps, step.runningId),
          answering: !offline(),
          rev: testRev(cfg.running.rev, cfg.draft ? cfg.draft.rev : null),
          // Sign in and Sign out write the token file: they stay off while the config folder cannot be written.
          readOnly: reason ? "Editing is off" + becauseOf(reason) : "",
        };
      },
    });
  }
  return llm;
}

/**
 * The places of the settings of a step that hold a value the draft did not hold when its editor was drawn: typed and
 * waiting, held invalid, refused, held for a secret, or changed in the editor since (touched).
 */
function heldPathsOf(step) {
  const paths = [...writer.unsent(step.id).filter((op) => op.path).map((op) => op.path), ...writer.heldPaths(step.id)];
  for (const v of [...held.values(), ...fieldErrors.values()]) if (v.step === step.id) paths.push(["Steps", step.index, ...v.rel]);
  if (step.id === sel) paths.push(...touched);
  return paths;
}

/** What the YAML box says of a text that the draft does not have: what the program said of it, and whether the step was changed since it was typed. */
function yamlWords(y, step) {
  const changed = y.from !== undefined && !y.from.includes(step.yaml) ? pword("yamlPassed") : "";
  const why = y.message || (y.waits ? say("notSaved") + "." : "");
  return why || changed ? { line: y.line, message: [why, changed].filter(Boolean).join(" ") } : null;
}

/**
 * What is typed and not valid, or refused, is in its box of the editor again with what is said of it, and the secrets that a
 * changed address needs are asked for again. Answers whether a secret is asked for that has no box here.
 */
function putBack(ed, step) {
  const marks = [...fieldErrors.values(), ...held.values()].filter((v) => v.step === step.id).map((v) => ({ ...v, path: ["Steps", step.index, ...v.rel] }));
  for (const v of marks) {
    const w = "raw" in v && ed.fieldFor(v.path);
    if (w && w.preset) w.preset(v.raw);
  }
  ed.arrange(heldPathsOf(step)); // a Provider or Sign in with that was put back in its box chooses the groups
  const asked = writer.heldPaths(step.id);
  const demanded = asked.filter((p) => ed.fieldFor(p) && ed.fieldFor(p).demand);
  demanded.forEach((p) => ed.fieldFor(p).demand());
  for (const v of marks) {
    const w = ed.fieldFor(v.path);
    if (w && w.setError) w.setError(v.text);
  }
  return asked.length > 0 && !demanded.length;
}

const redrawEditor = () => press.whenIdle(paintEditor, "editor");
function paintEditor() {
  if (!ui) return;
  stale = false;
  touched = []; // the editor is drawn from the draft: what it holds is in the fields again
  const step = selected();
  // Text that is being typed as this step's YAML stays in its box; under another running config the step can be another one.
  const open = ui.ed && ui.ed.takeYaml && step && ui.ed.dataset.step === step.id && editorRev === cfg.running.rev ? ui.ed.takeYaml() : null;
  // Focus inside a setting is put back on the same setting once the editor is drawn again.
  const active = document.activeElement;
  const holder = focusedField();
  const inYaml = !!(active && ui.panel.contains(active) && active.closest && active.closest(".ui-yaml"));
  const at = holder ? JSON.parse(holder.getAttribute("data-path")) : null;
  const keep = at && step && ["Steps", step.index, ...at.slice(2)];
  // A secret that is still being typed goes along to its box, which is one for the same address in the same step; else it is named.
  const typed = holder && holder.takeTyped && holder.takeTyped();
  const unsent = step ? writer.unsent(step.id) : [];
  const mine = typed && step && formStep && ui.ed.dataset.step === step.id && editorRev === cfg.running.rev && placeOf(formStep, at, unsent) === placeOf(step, at, unsent);
  const lost = typed ? [{ op: { op: "set", path: at }, step: ui.ed.dataset.step }] : [];
  if (editorRev !== cfg.running.rev) {
    // What is not valid, or was refused, was typed for steps of the running config that the editor was drawn from.
    lost.push(...[...held.values(), ...fieldErrors.values()].filter((v) => !("about" in v)).map(asChange));
    held.clear();
    fieldErrors.clear();
    if (staleConfig) pageFailure = null;
    staleConfig = false;
  }
  editorRev = cfg.running.rev;
  formRev = currentRev();
  formStep = step;
  if (!step) {
    const none = (labels.pipeline || {}).selectStep || {};
    ui.panel.replaceChildren(empty({ title: none.title, line: none.line }));
    ui.ed = null;
    if (lost.length) writer.dropped(lost);
    return;
  }
  const ro = readonlyReason();
  // The Enabled switch is shown while the file says off, and from then on while this step's editor stays open.
  if (step.blocks.some((b) => (b.kind === "Redact" ? step.file.Redact : (step.file[b.kind] || {})[b.module] || {}).Enabled === false)) showEnabled.add(step.id);
  const yaml = open || writer.yamlOf(step.id);
  const mode = modes.get(step.id) || "form";
  const ed = editor(step, {
    schema,
    labels,
    mode,
    total: view.steps.length,
    disabled: writesOff(),
    readonly: ro || null,
    keepEnabled: showEnabled.has(step.id),
    yamlError: yaml && yamlWords(yaml, step),
    yamlText: yaml && yaml.text,
    yamlFrom: yaml ? yaml.from : undefined,
    yamlOpen: !!open,
    extra: llmHook().extra,
    arrange: llmHook().arrange,
    heldPaths: heldPathsOf(step),
  });
  ui.ed = ed;
  ui.panel.replaceChildren(ed);
  // What is not in the draft yet (typed and waiting, not valid, refused, held for a secret) is in its box again, and the
  // secrets that a changed address needs are asked for again: a redraw, or coming back to this step, loses neither.
  for (const op of unsent) showUnsent(ed.fieldFor, op);
  // Nothing in this step's form can take the secret: the change is not kept waiting for one that can never be entered.
  if (putBack(ed, step) && mode === "form") writer.dropHold(step.id);
  const box = inYaml && ui.panel.querySelector(".ui-yaml textarea");
  if (box) {
    box.focus({ preventScroll: true });
    if (open) {
      box.setSelectionRange(open.start, open.end);
      box.scrollTop = open.scroll;
    }
  }
  const same = mine && [...ui.panel.querySelectorAll("[data-path]")].find((x) => x.giveTyped && x.getAttribute("data-path") === pathKey(keep));
  if (same && same.giveTyped(typed)) lost.shift();
  if (keep && !ui.panel.contains(document.activeElement)) {
    const w = ed.fieldFor(keep);
    if (w && w.focusControl) w.focusControl();
  }
  if (lost.length) writer.dropped(lost);
}
/** The setting that has the focus in the editor, or null. */
function focusedField() {
  const active = document.activeElement;
  return active && ui && ui.panel.contains(active) && active.closest ? active.closest("[data-path]") : null;
}
/** The place of the setting at `path` in a step as its editor shows it, with what is not in the draft yet: the rows it is among, and the address its secret goes to. */
function placeOf(step, path, unsent) {
  const file = unsent.reduce((f, op) => applyOpIn(f, op.path.slice(2), op), step.file);
  const to = pathInfo(schema, labels, ["Steps", step.index, ...path.slice(2)]).sentTo;
  return placeIn(file, path.slice(2), to && to.map((p) => p.slice(2)));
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
  const { unexpanded } = conditions(store.getState(), cfg);
  ui.panel.toggleAttribute("data-writing", writer.busy > 0);
  for (const b of root.querySelectorAll(".ui-editor-foot .btn, .ui-editor-head .ui-toolbar .btn, .ui-deleted .btn")) {
    b.disabled = off || !!ro || b.hasAttribute("data-fixed-off");
  }
  // The Add step button is always there; when it cannot act it says why.
  ui.add.disabled = off || !!ro || unexpanded;
  const why = ro ? say("readonly", { reason: becauseOf(ro) }) : unexpanded ? labels.states.unexpanded.title : off && writer.busy === 0 ? pword("addOff") : "";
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
  const left = h("section", { class: "a-list", "aria-label": "Steps" }, h("div", { class: "p-listhead" }, count, add), list, deleted);
  const panel = h("section", { class: "a-panel p-panel" });
  const detail = h("div", { class: "a-detail p-detail" }, backButton("Steps", showList), panel);
  split.append(left, detail);
  root.removeAttribute("aria-busy");
  // The draft's notices and what the page says about a write sit above both columns: on a phone one column is shown at a
  // time, and "Apply again" must be there whichever it is.
  root.replaceChildren(banner, notes, split);
  ui = { split, count, list, deleted, banner, notes, panel, add, ed: null };

  notes.addEventListener("bap:action", () => (offersLoad() ? showNewConfig() : reapply()));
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
  // The editor can be older than the page's config (staleConfig): its step is one of the running config it was drawn from.
  const shownBy = (e) => (panel.contains(e.target) ? { base: editorRev } : {});
  split.addEventListener("bap:move", (e) => moveStep(e.detail.stepId, e.detail.dir, shownBy(e)));
  split.addEventListener("bap:delete", (e) => deleteStep(e.detail.stepId, shownBy(e)));
  split.addEventListener("bap:revert-step", (e) => revertStep(e.detail.stepId, shownBy(e)));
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
  bar.refresh(); // what is typed and not in the draft may be another list now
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
  else if (ui && !view.steps.length) ui.add.focus(); // no step left: Add step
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

async function moveStep(id, dir, from) {
  const s = view.byId[id];
  if (!s) return;
  const to = dir === "up" ? s.index - 1 : s.index + 1;
  if (to < 0 || to >= view.steps.length) return;
  if (!(await writer.run([{ op: "moveStep", from: s.index, to }], { step: id, ...from })) || !ui) return;
  const now = view.byId[id];
  announce(pword("moved", { pos: now ? now.pos : to + 1, total: view.steps.length }));
  focusEditorButton(...(dir === "up" ? ["Move up", "Move down"] : ["Move down", "Move up"]));
}

async function deleteStep(id, from) {
  const s = view.byId[id];
  if (!s) return;
  const next = view.steps[s.index + 1] || view.steps[s.index - 1];
  if (!(await writer.run([{ op: "deleteStep", index: s.index }], { step: id, ...from })) || !ui) return;
  clearStep(id);
  writer.forget(id);
  sel = next && view.byId[next.id] ? next.id : view.steps[0] ? view.steps[0].id : "";
  setParams({ step: sel || null });
  draw();
  announce(pword("deleted"));
  // On a phone the editor of the deleted step is gone: the list is shown, with focus on the step that is selected now (or on
  // Add step when none is left).
  if (isPhone()) showList();
  else focusRow(sel);
}

async function revertStep(id, from) {
  // A changed or moved step goes back to what is running, a step added in the draft (n1) is taken out, and a deleted
  // one (listed by its running id) comes back.
  const target = view.byId[id];
  if (!(await writer.run([{ op: "revertStep", id: target ? target.runningId || target.id : id }], from)) || !ui) return;
  clearStep(id);
  writer.forget(id);
  const back = target ? null : view.byId[id] || view.byRunningId[id];
  if (back) {
    sel = back.id;
    setParams({ step: sel });
  } else if (!view.byId[sel]) sel = view.steps[0] ? view.steps[0].id : "";
  draw();
  announce(pword("reverted"));
  // The Revert button is gone: focus goes to the step's row (a step that came back), to the editor's heading (a step that
  // is still there) or, when the step was taken out, to the row that is selected now.
  if (back) focusRow(back.id);
  else if (sel && view.byId[sel] && ui.panel.querySelector("h2")) ui.panel.querySelector("h2").focus();
  else if (sel) focusRow(sel);
  else ui.add.focus();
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

async function addCondition({ stepId, key, unless }) {
  const s = view.byId[stepId];
  const prop = schema.$defs.BuiltinFilter.properties[key];
  if (!s || !prop) return;
  const part = unless ? "Unless" : "Builtin";
  if (!(await writer.run([{ op: "set", path: ["Steps", s.index, "Filter", part, key], value: newConditionValue(prop) }], { step: stepId, ...drawnFrom() })) || !ui) return;
  redrawEditor();
  const now = view.byId[stepId];
  if (now && ui.ed) ui.ed.focusField(["Steps", now.index, "Filter", part, key]);
}

async function deleteCondition({ stepId, field }) {
  if (!view.byId[stepId]) return;
  if (!(await writer.run([{ op: "unset", path: field.path }], { step: stepId, ...drawnFrom() })) || !ui) return;
  unmark(stepId, field.path);
  bar.refresh();
  redrawEditor();
  const b = ui.panel.querySelector(".ui-addcond");
  if (b) b.focus();
}

async function saveYaml({ stepId, text, from }) {
  const s = view.byId[stepId];
  if (!s) return;
  if (text === s.yaml && !writer.working) {
    // The saved text again: what was typed instead of it is taken back.
    const typed = writer.yamlOf(stepId);
    writer.dropYAML(stepId);
    if (typed) redrawEditor();
    return;
  }
  const typed = writer.yamlOf(stepId);
  if (typed && typed.text === text && !typed.waits) return; // it is on its way: the button was pressed right after the box was left
  const ok = await writer.run([{ op: "setStepYAML", index: s.index, yaml: text }], { step: stepId, ...drawnFrom(), from });
  if (ok && ui) redrawEditor();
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
    if (ui.panel.contains(document.activeElement)) return; // drawing put focus back on its setting
    const title = ui.panel.querySelector("h2");
    if (title) title.focus({ preventScroll: true });
  } else if (where === "list") focusRow(sel);
}

/** Typed text the page holds back: not yet sent, or not valid. */
const keepsTyped = () => writer.working || held.size > 0 || !!(ui && ui.ed && ui.ed.typesYaml && ui.ed.typesYaml()) || !!focusedField()?.typesSecret?.();

/** The sentence for another tab's job, and whether the notice on screen is that one (a failed read says something else). */
const staleText = () => (labels.draftbar && labels.draftbar.configChanged) || "The running config changed while you were typing.";
const offersLoad = () => staleConfig && !writer.failure && pageFailure === staleText();

/** Draws the editor from the config the page has, dropping what is held. Focus stays where it was. */
function showNewConfig() {
  staleConfig = false;
  pageFailure = null;
  held.clear();
  fieldErrors.clear();
  const where = focusWhere();
  draw();
  restoreFocus(where);
}

/** The notice for another tab's job goes by itself once nothing is held or unsent: the editor is then drawn again. */
function settleStale() {
  if (staleConfig && !keepsTyped()) showNewConfig();
}

// One read of the config at a time: a read held across an Apply answers late, and must not be the page's last word.
const readConfig = serialReads(() => api.config());

/**
 * Reads the config again. reloaded: a job finished, so what the editor holds from before it is stale. own: it is this
 * tab's job (Apply, Restore or Reload from the bar): held and unsent values are dropped and the editor is drawn again from
 * the new config. For another tab's job, typed text that was not sent, or is held because it is not valid, is not thrown
 * away: the editor is then not drawn again and the page says so, with one action to load the new config. A read that brings
 * another running config with no word of a job (this tab was hidden) is one of another tab's job. One that brings nothing
 * new leaves the editor alone: a hidden tab reads everything again when it is shown, and there may be text in a box.
 */
async function load(reloaded = false, own = true) {
  const typed = loaded && keepsTyped();
  const where = focusWhere();
  let had = null;
  let moved = false;
  try {
    if (!labels) labels = await loadLabels();
    if (!schema) schema = await api.schema();
    const before = cfg ? cfg.running.rev : "";
    const next = await readPast(async () => {
      const answer = await readConfig();
      await writer.answered(); // a request beside it may have made the draft that was read: its answer comes first
      return answer;
    }, () => drafts);
    had = ui && loaded ? { rev: currentRev(), view } : null;
    cfg = next;
    rebuildView();
    bar.setConfig(cfg);
    // Another running config: what waited for "Apply again" under the old one is dropped, and the page says so.
    if (before && before !== cfg.running.rev) {
      if (!reloaded) own = false;
      reloaded = true;
      writer.rebased();
    } else if (had) {
      moved = had.rev === currentRev() && renumbered(had.view.steps.map((s) => s.id));
      dropMarks(had.view);
      writer.prune();
    }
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
  if (!reloaded && !moved && had && currentRev() === had.rev) {
    if (!staleConfig) pageFailure = null;
    drawBanner();
    return true;
  }
  const unsent = reloaded && !own && typed;
  pageFailure = null;
  loaded = true;
  if (!isStepId(sel) || !view.byId[sel]) sel = view.steps[0] ? view.steps[0].id : "";
  if (unsent) {
    // Not drawn again, so that nothing typed is lost; the bar and the list know the new config.
    staleConfig = true;
    pageFailure = staleText();
    drawBanner();
    drawList();
    drawDeleted();
    return true;
  }
  staleConfig = false;
  if (reloaded) {
    held.clear();
    fieldErrors.clear();
  }
  draw();
  restoreFocus(where);
  if (isPhone() && params.get("step") && view.byId[params.get("step")]) ui.split.setAttribute("data-view", "detail");
  return true;
}

// A draft changed (another tab), or everything is to be read again. While this page is writing it keeps its own.
const news = createNews({ have: () => cfg.draft, busy: () => writer.working, load: () => load() });
store.on("draft", (data) => {
  drafts++;
  if (loaded && data) news.draft(data.draft);
});
store.on("resync", () => {
  if (loaded) news.everything();
});
store.subscribe(() => {
  if (!loaded || !ui) return;
  rebuildView();
  press.soon(paintList, "list");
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
    settleStale();
    if (leaving && stale && ui && ui.ed && !writer.queued && !writer.busy && !ui.panel.contains(document.activeElement)) redrawEditor();
  });
});
// What was typed just before the tab closes goes out at once, as a request the browser finishes after the page is gone.
// A tab that is only hidden lives on: there it goes out in its turn, behind a request on its way (sent beside it, it
// would be refused as a revision conflict on a page that is still open).
globalThis.addEventListener("pagehide", () => {
  writer.leave();
});
document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "hidden") writer.flush({ keepalive: true });
});

/** A problem the bar lists: show its step and put focus in its box, keeping what was typed. */
async function focusProblem(p) {
  if (loaded && ui && !p.path) {
    // A change of the list of steps has no box: the notice has its Apply again.
    const again = ui.notes.querySelector("button");
    ui.notes.scrollIntoView({ block: "nearest" });
    if (again) again.focus();
    return;
  }
  const yaml = !!p.path && p.path.length === 2;
  // The press on the bar left a box of the form: its change goes into the draft first, or the YAML would be shown without it.
  if (yaml) await writer.flush();
  const step = view && view.byId[p.stepId];
  if (!loaded || !step) return;
  const other = ((modes.get(step.id) || "form") === "yaml") !== yaml;
  modes.set(step.id, yaml ? "yaml" : "form");
  if (sel !== step.id || (isPhone() && ui.split.getAttribute("data-view") !== "detail")) select(step.id, true);
  else if (other) redrawEditor();
  if (!ui || !ui.ed) return;
  if (yaml) ui.ed.querySelector("textarea").focus();
  else ui.ed.focusField(["Steps", step.index, ...p.path.slice(2)]);
}

/** What is typed and is not in the draft, each with why, by its place in the config as the bar names it: ["Steps", index, ...setting]. */
function heldByPath() {
  const out = new Map();
  const at = (id, rel, text) => {
    const s = view.byId[id];
    if (s) out.set(pathKey(["Steps", s.index, ...rel]), text);
  };
  for (const { op, step } of writer.waiting) if (op.path && step) at(step, op.path.slice(2), say("notSaved"));
  for (const path of view.steps.flatMap((s) => writer.heldPaths(s.id))) out.set(pathKey(path), pword("needsValue"));
  for (const s of view.steps) {
    const y = writer.yamlOf(s.id);
    if (y && y.waits) at(s.id, [], y.message ? (y.line ? "Line " + y.line + ": " : "") + y.message : say("notSaved"));
  }
  for (const v of fieldErrors.values()) if (v.own) at(v.step, v.rel, v.text);
  for (const v of held.values()) at(v.step, v.rel, v.text);
  return out;
}

/** The changes of the list of steps that wait for "Apply again" (a move, a step added, deleted or reverted), for the bar. */
function waitingSteps() {
  const names = (labels.pipeline || {}).waits || {};
  return writer.waiting.filter(({ op }) => names[op.op]).map(({ op, step }) => {
    const s = view.byId[step] || view.byId[op.id] || view.byRunningId[op.id] || null;
    return { stepId: s && s.id, pos: s && s.pos, path: null, key: op.op, label: names[op.op], text: say("notSaved") };
  });
}

// The bar sends what is typed before it applies, writes Revert through this page's queue, lists what is typed and not in
// the draft, and has the page read everything again after an Apply, Restore or Reload.
bar.attach({
  settle: async () => {
    const saved = await writer.settle();
    if (!saved && ui) ui.notes.scrollIntoView({ block: "nearest" }); // it says why, and has Apply again
    return saved;
  },
  // The op goes with its step's id: the steps may stand in another order than when Review was drawn.
  ops: async (ops, stepId) => {
    const went = await writer.run(ops, { step: stepId });
    if (!went) return false;
    for (const op of ops) {
      if (op.path) unmark(stepId, op.path);
      else {
        clearStep(stepId);
        writer.forget(stepId);
      }
    }
    draw();
    return true;
  },
  problems: () => (loaded ? [...heldProblems(heldByPath(), view, schema, labels), ...waitingSteps()] : []),
  focus: focusProblem,
  reload: (own) => load(true, own),
});

root.setAttribute("aria-busy", "true");
root.replaceChildren(h("div", { class: "a-split p-layout" }, h("div", { class: "a-wait a-list" }, skeletonRows(4)), h("div", { class: "a-wait a-detail" }, h("div", { class: "a-panel" }, skeletonText(6)))));
load();

