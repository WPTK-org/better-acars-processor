// The Settings page: This device, every program setting by group, Set at start, and Login and access. A program
// setting is a draft change like a step edit (POST /api/draft/ops) and takes effect at Apply; Login and access is not
// part of the draft and takes effect at once. The theme is kept in this browser only.
//
// Every change goes to the program as ops on the draft, through the writer of opqueue.js (the Pipeline page's writer):
// a typed value that is not valid is kept in its box and never sent, ops go one request at a time, a field's quick
// changes as one, and the answer's rev is the next request's rev. What the program refuses, or does not answer, is kept
// for "Apply again".

import { api } from "./api.js";
import { heldProblems, pathInfo, typedWords } from "./draftmodel.js";
import { createWriter, isRowOp, pathAfter, sameRows } from "./opqueue.js";
import { addressedGroup, buildSettings, choiceValue, choiceWord, crossChecks, dependencies, itemEdited, newReceiver, startRows, valueInForce, zoneText } from "./settingsmodel.js";
import { createNews, readPast, serialReads } from "./serialreads.js";
import { ready } from "./shell.js";
import { conditions, fill, loadLabels } from "./store.js";
import { announce, h, icon, notice, setZone, skeletonRows, skeletonText, timeEl } from "./ui/core.js";
import { showUnsent, syncOffUnless } from "./ui/fields.js";
import { askPassword } from "./ui/password.js";
import { accessGroup, group, programGroups, refreshSources, startGroup, themeChoice } from "./ui/settings.js";

const shell = await ready;
const { store } = shell;
const bar = shell.draftbar; // the draft bar the shell draws: this page hands it the draft (see attach below)
const root = shell.content;

root.setAttribute("aria-busy", "true");
root.replaceChildren(h("div", { class: "s-layout" }, h("div", { class: "ui-desktop-only" }), h("div", { class: "a-wait s-host" }, skeletonRows(3), skeletonText(6))));

const TIMEZONE = "ACARSProcessorSettings.Timezone";
const RECEIVERS = "Digest.Send";

let labels = null;
let schema = null;
let cfg = null; // the answer of /api/config
let access = null; // the answer of /api/access, or null when it could not be read
let accessProblem = ""; // the sentence for a read of /api/access that failed
let model = null;
let ui = null; // the page's pieces, once drawn
let loaded = false;
let firstFailed = false; // the first read failed: it is tried again when the program answers
let retry = false; // a read after the page was drawn failed: it is made again when a write ends, or with the next status
let pageFailure = ""; // a sentence for a read that failed while the page was drawn

const values = new Map(); // dotted path -> the value in force in the draft, for what depends on it
const written = new Map(); // dotted path -> whether the draft file writes it (a choice with no value needs it)
const wraps = new Map(); // dotted path -> the element of a field
const held = new Map(); // dotted path -> { path, text, raw }: a typed value that is not valid, never sent
// dotted path -> { path, text, own, raw, about }: the program's sentence for the last refused change. own: the setting has the
// refused value in its box (raw; never a secret). Else the sentence stands under another setting than the one that was changed (about).
const fromProgram = new Map();
const shown = new Set(); // dotted paths that carry a sentence of a check across settings
const stale = new Set(); // dotted paths of items to draw again when focus leaves them
// item path -> { base, draft }: the running config's rev the item's form was drawn from, and the rev of the draft whose rows and
// addresses it shows ("" when it shows some that are not to be). What is typed in it was made for these.
const drawnFrom = new Map();
let drafts = 0; // how many drafts the page was told of: an answer that was on its way meanwhile may be older
let owed = false; // the whole page is to be drawn again when the person is done typing
let drawnWith = { status: false, readonly: "" }; // what the page was drawn from, for what the program says about itself

const dot = (path) => path.join(".");
/** What the form of the setting at `path` was drawn from (a list item such as a receiver is addressed by its place in the list). */
const formOf = (path) => {
  const item = itemFor(path);
  return (item && drawnFrom.get(item.path)) || nowDrawn();
};
const nowDrawn = () => ({ base: cfg.running.rev, draft: currentRev() });
const fileNow = () => (cfg.draft || cfg.running).file;
const status = () => store.getState().status;
const offline = () => !store.getState().answering;
const readonlyReason = () => {
  const s = status();
  return s && s.readOnly ? s.readOnly.reason || "the program cannot change its config" : "";
};
const currentRev = () => (cfg.draft ? cfg.draft.rev : cfg.running.rev);
const W = () => labels.settings;
const say = (key, vars) => fill(((labels && labels.writes) || {})[key] || key, vars || {});

const inside = (key, path) => key === path || key.startsWith(path + ".");
/** What the page holds for a setting, and for the settings inside it, is dropped: it has another value now. */
function unmark(path) {
  for (const map of [held, fromProgram]) for (const k of [...map.keys()]) if (inside(k, dot(path))) map.delete(k);
  unmarkAbout(path);
  bar.refresh();
}
/** A row of a list was added, moved or deleted (op): what the page holds in the list follows its row, and goes with a deleted one. */
function followRows(op) {
  for (const map of [held, fromProgram]) {
    const inList = [...map].filter(([k]) => inside(k, dot(op.path)));
    for (const [k] of inList) map.delete(k);
    for (const [, v] of inList) {
      const path = v.path.length > op.path.length && pathAfter(v.path, op);
      if (path) map.set(dot(path), { ...v, path });
    }
  }
  bar.refresh();
}
/** A refusal of a change to `path` that stands under another setting is over: that change was made again. Without a path: all of them. */
function unmarkAbout(path) {
  for (const [k, v] of fromProgram) {
    if (v.own || (path && !inside(dot(v.about), dot(path)))) continue;
    fromProgram.delete(k);
    wraps.get(k)?.setError?.("");
  }
}
const waiting = () => [...writer.pending, ...writer.refused, ...writer.held];
/** The item is being edited (see itemEdited): it is not drawn again under the person. */
const touched = (item) => itemEdited(item.path, { focused: !!wraps.get(item.path) && wraps.get(item.path).contains(document.activeElement), held: [...held.keys()], ops: waiting() });
const typing = () => !!ui && (ui.fields.contains(document.activeElement) || held.size > 0 || writer.working);

// ---------- Writing ----------

const writer = createWriter({
  api: (rev, ops, opts) => api.draftOps(rev, ops, opts),
  rev: currentRev,
  base: () => cfg.running.rev,
  describe(op) {
    if (!Array.isArray(op.path)) return "";
    const info = pathInfo(schema, labels, op.path);
    return info.label + typedWords(op, info, labels);
  },
  confirm: ({ message, path, wrong }) => askPassword({ text: message, setting: path ? pathInfo(schema, labels, path).label : "", wrong, words: (labels.writes || {}).password }),
  view: () => ({ steps: [], byId: {}, byRunningId: {}, file: fileNow() }), // nothing here is addressed by a step's id
  offline,
  readonly: readonlyReason,
  sentTo(path) {
    const info = pathInfo(schema, labels, path);
    return info.secret ? info.sentTo : null;
  },
  onDraft(draft, ops) {
    drafts++;
    takeConfig({ ...cfg, draft }, ops);
    bar.setDraft(draft);
  },
  reload: () => load(),
  onWritten: afterWrite,
  onGivenUp(changes) {
    const items = new Set(changes.map(({ op }) => itemFor(op.path)).filter(Boolean));
    dropMarks(fileNow(), changes);
    for (const item of items) {
      drawnFrom.set(item.path, { ...formOf([item.path]), draft: "" });
      stale.add(item.path);
      redrawItem(item, true);
    }
  },
  onChange() {
    drawNotes();
    bar.refresh();
    news.look();
    if (writer.working) return;
    if (retry && store.getState().answering) load();
    if (owed || stale.size) setTimeout(settle, 0);
  },
  fieldError(step, path, text, op) {
    const own = !op || !Array.isArray(op.path) || dot(op.path) === dot(path);
    const raw = own && op && op.op === "set" && !pathInfo(schema, labels, path).secret ? { raw: op.value } : {};
    fromProgram.set(dot(path), { path, text, own, ...raw, ...(own ? {} : { about: op.path }) });
    wraps.get(dot(path))?.setError?.(text);
    // The sentence stands under another setting (the file a switch would write to). The control of the refused change
    // goes back to what is saved: left as the person set it, it would read as saved, and the next click would undo
    // a change that was never made.
    if (!own) {
      const item = itemFor(op.path);
      if (item) redrawItem(item, true);
    }
    // A receiver that was not added has no box for the sentence.
    if (wraps.has(dot(path))) return true;
    fromProgram.delete(dot(path));
    return false;
  },
  yamlError() {},
  hold(paths, on) {
    for (const p of paths) {
      const w = wraps.get(dot(p));
      if (w && (on ? w.demand : w.undemand)) (on ? w.demand : w.undemand)();
    }
  },
  demandable: (paths) => paths.filter((p) => wraps.has(dot(p)) && wraps.get(dot(p)).demand),
  say,
  revconflict() {
    // The draft changed under the page: what is not being edited shows the new draft; what was typed stays in its box.
    setTimeout(refresh, 0);
    return (labels.states && labels.states.revconflict) || { text: say("saveFailed") };
  },
  refreshStatus: () => store.refreshStatus({ timeoutMs: 4000 }).catch(() => {}),
});

/**
 * The page has another config: a form that shows the same rows and addresses as before is one of the new draft too. ops: the
 * changes of this page that made it (what a form shows was typed in it); without them it comes from elsewhere.
 */
function takeConfig(next, ops) {
  const was = { rev: currentRev(), file: fileNow() };
  cfg = next;
  const reverted = (path) => (ops || []).some((op) => op.op === "revert" && (inside(dot(op.path), path) || inside(path, dot(op.path))));
  const rows = (path, file) => JSON.stringify(path.split(".").reduce((v, k) => (v == null ? v : v[k]), file) ?? null);
  for (const [path, form] of drawnFrom) {
    if (form.draft !== was.rev) continue;
    if (ops ? !reverted(path) : rows(path, was.file) === rows(path, fileNow())) drawnFrom.set(path, { ...form, draft: currentRev() });
  }
  if (!ops) dropMarks(was.file);
}

/**
 * What the page holds for a row (a value that is not valid, or was refused) is dropped, and named, when the rows of its
 * list are not the ones it was typed for: was (the file before) has other ones than the draft, or changes of rows were given up.
 */
function dropMarks(was, changes) {
  const gone = [];
  for (const map of [held, fromProgram]) {
    for (const [k, v] of map) {
      if (sameRows(was, fileNow(), v.path) && !(changes || []).some(({ op }) => isRowOp(op) && inside(k, dot(op.path)))) continue;
      map.delete(k);
      if (!v.about) gone.push({ op: { op: "set", path: v.path, value: v.raw }, step: null });
    }
  }
  if (gone.length) writer.dropped(gone);
}

// ---------- Secrets that must be entered again (a destination changed) ----------

/** The paths of the other settings of field f's object that hold a secret or a reference that is kept. */
function blockSecrets(f) {
  const prefix = dot(f.path.slice(0, -1)) + ".";
  return [...wraps].filter(([k, w]) => k.startsWith(prefix) && !k.slice(prefix.length).includes(".") && w.stored && w.stored()).map(([k]) => k.split("."));
}

// ---------- What the fields say ----------

/** The item of the model that holds a path: the longest item path that starts it. */
function itemFor(path) {
  const key = dot(path);
  let best = null;
  for (const g of model.groups) for (const i of g.items) if ((key === i.path || key.startsWith(i.path + ".")) && (!best || i.path.length > best.path.length)) best = i;
  return best;
}

function onOps(e) {
  const { field, value, secret } = e.detail;
  let { ops } = e.detail;
  e.stopPropagation();
  const key = dot(field.path);
  const row = ops.find(isRowOp);
  if (row) followRows(row);
  else unmark(field.path);
  let real = value;
  if (field.choice) {
    // A choice with a word for "nothing": that word writes nothing, the others write their value.
    real = valueInForce(field, value);
    const v = choiceValue(field, value);
    ops = v === undefined ? (written.get(key) ? [{ op: "unset", path: field.path }] : []) : [{ op: "set", path: field.path, value: v }];
    written.set(key, v !== undefined);
  } else if (ops.length) written.set(key, ops[0].op === "set");
  if (real !== undefined || ops.length) values.set(key, real);
  applyDependencies();
  if (!ops.length) return;
  const moved = !!field.sendsto && JSON.stringify(value) !== JSON.stringify(field.value);
  // Only a secret that is stored (shown as "Set") has to be entered again, and not the one being typed now.
  const stored = moved ? blockSecrets(field).filter((p) => dot(p) !== key) : [];
  writer.change(ops, { secret, ...formOf(field.path), field: { path: field.path, sendsto: !!field.sendsto, moved, stored } });
  if (row) putMarks((p) => inside(dot(p), key)); // the list has drawn its rows again
}

/** Focus goes into a setting only when it was in it or nowhere: a person who moved on is not pulled back. */
function focusIn(wrap) {
  if (!wrap || (document.activeElement && document.activeElement !== document.body && !wrap.contains(document.activeElement))) return;
  if (wrap.focusControl) wrap.focusControl();
  else wrap.querySelector("input:not(:disabled), select:not(:disabled), textarea:not(:disabled), button:not(:disabled)")?.focus();
}

function onInvalid(e) {
  e.stopPropagation();
  const { field, raw, error } = e.detail;
  held.set(dot(field.path), { path: field.path, text: error, ...(field.control === "secret" ? {} : { raw }) });
  bar.refresh();
}

function onSecret(e) {
  e.stopPropagation();
  const { field, filled, ops } = e.detail;
  if (filled) return;
  // A secret that was entered again for a held change never went out; one that did is taken back.
  if (!writer.secretCleared(field.path) && ops) writer.edit(ops, { immediate: true, ...formOf(field.path) });
}

/**
 * Sends the ops now. When they went through, the setting is drawn from the draft (it was, unless the cursor was in it:
 * the button that was pressed is in it) and the words are said; when they did not, the box stays as it is and the notice speaks.
 */
async function runNow(ops, path, words) {
  const ok = await writer.run(ops, formOf(path));
  if (!ok || writer.failure) return;
  const item = itemFor(path);
  if (item && stale.has(item.path)) redrawItem(item, true);
  else if (item) focusIn(wraps.get(item.path));
  if (words) announce(words);
}

function onRevert(e) {
  e.stopPropagation();
  const f = e.detail.field;
  unmark(f.path);
  // The time zone says its own sentence when the draft answers.
  runNow([{ op: "revert", path: f.path }], f.path, dot(f.path) === TIMEZONE ? "" : fill(W().reverted, { name: f.label }));
}

function onReceiverAdd(e) {
  e.stopPropagation();
  const module = e.detail.module;
  runNow([{ op: "set", path: ["Digest", "Send", module], value: newReceiver(schema, labels, module) }], ["Digest", "Send"], "");
}

function onReceiverDelete(e) {
  e.stopPropagation();
  runNow([{ op: "unset", path: ["Digest", "Send", e.detail.module] }], ["Digest", "Send"], W().digest.deleted);
}

// ---------- What the settings depend on ----------

/** The settings that matter only when another is set are off, each with its one reason; the checks across settings speak. */
function applyDependencies() {
  const dep = dependencies(labels, (p) => values.get(p));
  const ro = !!readonlyReason();
  for (const g of ui.groups) {
    const why = dep.groups.get(g.id) || "";
    g.reason.textContent = why;
    g.reason.hidden = !why;
  }
  for (const g of model.groups) {
    for (const item of g.items) {
      const wrap = wraps.get(item.path);
      if (!wrap || !wrap.setOff) continue;
      const entry = dep.off.get(item.path);
      wrap.setOff(!!entry || ro);
      if (item.kind === "field" && wrap.setHint) wrap.setHint(entry && !entry.group ? entry.why : item.field.hint);
      else if (item.kind === "field") wrap.toggleAttribute("data-off", !!entry);
      if (item.kind !== "receivers") continue;
      for (const f of item.receivers.rows.flatMap((r) => r.fields)) {
        const el = f.offUnless && wraps.get(dot(f.path));
        if (el) syncOffUnless(f, el, wraps.get(dot([...f.path.slice(0, -1), f.offUnless.key])), !!entry || ro);
      }
    }
  }
  const said = crossChecks(labels, (p) => values.get(p));
  for (const p of [...shown]) {
    if (!(p in said)) {
      shown.delete(p);
      if (!held.has(p) && !fromProgram.has(p)) wraps.get(p)?.setError?.(null);
    }
  }
  for (const [p, sentence] of Object.entries(said)) {
    if (held.has(p) || fromProgram.has(p)) continue;
    shown.add(p);
    wraps.get(p)?.setError?.(sentence);
  }
}

// ---------- Drawing ----------

function drawBanner() {
  if (!ui) return;
  const nodes = [];
  const c = conditions(store.getState(), cfg);
  const states = labels.states || {};
  const lines = cfg.draft && cfg.draft.check && Array.isArray(cfg.draft.check.lines) ? cfg.draft.check.lines : [];
  const sayState = (state, kind, list) => notice({ kind, text: h("div", null, h("p", { class: "label" }, state.title), h("p", null, state.text), list.map((l) => h("p", { class: "ui-key" }, l))) });
  if (c.unexpanded) nodes.push(sayState(states.unexpanded || {}, "critical", []));
  if (c.draftunparsed) nodes.push(sayState(states.draftunparsed || {}, "critical", lines));
  else if (c.checkfailed && lines.length) nodes.push(sayState(states.checkfailed || {}, "critical", lines));
  ui.banner.replaceChildren(...nodes);
}

let warningsKey = "";
/** What the program warns of about itself (its folder, its config): news of every status, drawn when it changes. */
function drawWarnings() {
  const s = status();
  const lines = (s && s.warnings) || [];
  const key = JSON.stringify(lines);
  if (key === warningsKey) return;
  warningsKey = key;
  ui.warnings.replaceChildren(...(lines.length ? [notice({ text: h("div", null, h("p", { class: "label" }, W().warnings), lines.map((l) => h("p", null, l))) })] : []));
}

let notesKey = "";
function drawNotes() {
  if (!ui) return;
  const failure = writer.failure;
  const again = !!(failure && failure.reapply && writer.refused.length);
  // The same notice is not drawn twice: a live region would read it again.
  const key = JSON.stringify([failure && failure.title, failure && failure.text, again, writer.holding, pageFailure]);
  if (key === notesKey) return;
  notesKey = key;
  const nodes = [];
  if (failure) nodes.push(notice({ kind: "critical", text: h("div", null, failure.title ? h("p", { class: "label" }, failure.title) : null, h("p", null, failure.text)), action: again ? say("reapply") : null }));
  if (pageFailure) {
    const n = notice({ kind: "critical", text: h("div", null, h("p", { class: "label" }, W().loadFailed.title), h("p", null, pageFailure)), action: W().loadFailed.action });
    n.addEventListener("bap:action", () => load());
    nodes.push(n);
  }
  if (writer.holding) nodes.push(notice({ icon: "info", text: W().holdNotice }));
  ui.notes.replaceChildren(...nodes);
}

function drawStatusLines() {
  if (!ui) return;
  const ro = readonlyReason();
  ui.state.replaceChildren(
    ...(ro ? [h("p", { class: "ui-readonly" }, icon("lock"), h("span", null, fill(W().readonly.text, { reason: ro })))] : []),
    ...(offline() ? [h("p", { class: "ui-readonly" }, icon("alert"), h("span", null, W().offline))] : []),
  );
  // Nothing is written while the program does not answer: the boxes stay as typed, and are off.
  ui.fields.disabled = offline();
  drawWarnings();
  // What each source is doing is news of every status, not of the last read of the config.
  const s = status();
  if (s) refreshSources(ui.fields, s.sources, { offline: offline(), lastKnown: W().sources.lastKnown });
}

/** The one place that makes the element of a setting. It also tells the page about the fields it holds. */
function register(key, wrap) {
  wraps.set(key, wrap);
}

function setModel(next) {
  model = next;
  values.clear();
  written.clear();
  for (const [k, v] of model.values) values.set(k, v);
  for (const g of model.groups) for (const i of g.items) if (i.field) written.set(i.path, !!i.field.written);
}

/** The page takes a model built from the draft; what is being edited keeps the values it has until it is left. */
function useModel(next) {
  const keep = new Map(values);
  const keepWritten = new Map(written);
  setModel(next);
  for (const g of next.groups) {
    for (const item of g.items) {
      if (!touched(item)) continue;
      for (const [k, v] of keep) if (k === item.path || k.startsWith(item.path + ".")) values.set(k, v);
      for (const [k, v] of keepWritten) if (k === item.path || k.startsWith(item.path + ".")) written.set(k, v);
    }
  }
}

const makeModel = () => buildSettings({ schema, labels, config: cfg, status: status() });

function programOptions() {
  const s = status();
  return {
    labels,
    readonly: !!readonlyReason(),
    offline: offline(),
    lastKnown: W().sources.lastKnown,
    status: s,
    now: (s && s.now) || new Date().toISOString(),
    supported: typeof Intl.supportedValuesOf === "function" ? Intl.supportedValuesOf("timeZone") : [],
    hasDraft: !!cfg.draft,
    register,
  };
}

/**
 * Draws one setting again from the model (after Revert, a receiver added, or a draft that changed). `next` is a model
 * that was built from the draft just now. Focus goes to it only when focus was in the setting or nowhere.
 */
function redrawItem(item, focus, next) {
  const fresh0 = next || makeModel();
  if (!next) model = fresh0;
  for (const [k, v] of fresh0.values) if (k === item.path || k.startsWith(item.path + ".")) values.set(k, v);
  const fresh = fresh0.groups.flatMap((g) => g.items).find((i) => i.path === item.path);
  const old = wraps.get(item.path);
  if (!fresh || !old) return;
  const had = !document.activeElement || document.activeElement === document.body || old.contains(document.activeElement);
  for (const k of [...wraps.keys()]) if (inside(k, item.path)) wraps.delete(k);
  const part = programGroups({ groups: [{ id: "x", title: "", sub: false, items: [{ ...fresh, section: null }] }] }, programOptions());
  const el = [...part.groups[0].el.children].find((x) => !x.classList.contains("ui-set-why") && x.tagName !== "H2");
  if (!el) return;
  // A secret that is still being typed was typed for what the item showed: it is named.
  const box = old.contains(document.activeElement) && document.activeElement.closest("[data-path]");
  if (box && box.takeTyped && box.takeTyped()) writer.dropped([{ op: { op: "set", path: JSON.parse(box.getAttribute("data-path")) }, step: null }]);
  if (part.zone) ui.zone = part.zone;
  old.replaceWith(el);
  drawnFrom.set(item.path, nowDrawn());
  stale.delete(item.path);
  putBack(item.path);
  applyDependencies();
  if (focus && had) focusIn(el);
}

/**
 * What is not in the draft (waiting, not valid, refused, held for a secret) is in its box again after a setting was drawn
 * from the draft, and a secret that is asked for is asked for again. path: one item of the page, or "" for all of it.
 */
function putBack(path) {
  const here = (p) => !path || inside(dot(p), path);
  for (const map of [held, fromProgram]) for (const [k, v] of [...map]) if (here(v.path) && !wraps.has(k)) map.delete(k); // its setting is not there any more
  for (const op of writer.unsent(null)) {
    if (!here(op.path)) continue;
    const f = (itemFor(op.path) || {}).field;
    showUnsent((p) => wraps.get(dot(p)), f && f.choice ? { ...op, value: choiceWord(f, op.value) } : op);
  }
  putMarks(here);
}

/** What is typed and not valid, or refused, is in its box again with what is said of it, and a secret that is asked for is asked for again. */
function putMarks(here) {
  const marks = [...fromProgram.values(), ...held.values()].filter((v) => here(v.path));
  for (const v of marks) if ("raw" in v) wraps.get(dot(v.path))?.preset?.(v.raw);
  for (const p of writer.heldPaths(null)) if (here(p)) wraps.get(dot(p))?.demand?.();
  for (const v of marks) wraps.get(dot(v.path))?.setError?.(v.text);
}

/**
 * After a write: the fields that changed show their Running and Default lines. A setting that is being edited (the cursor
 * is in it, a typed value in it is not valid, a change to it waits) is not drawn under the person: it is drawn when it is left.
 */
function afterWrite(ops) {
  const next = makeModel();
  useModel(next);
  const items = new Map();
  for (const op of ops) {
    if (op.path) {
      const item = itemFor(op.path);
      if (item) items.set(item.path, item);
    }
  }
  for (const item of items.values()) {
    const wrap = wraps.get(item.path);
    const fresh = next.groups.flatMap((g) => g.items).find((i) => i.path === item.path);
    if (item.kind === "zone" && wrap && wrap.refreshState && fresh) {
      // The list keeps its place and its filter; only the lines that say draft and running are made again.
      wrap.refreshState(fresh.zone);
      drawnFrom.set(item.path, nowDrawn());
      announce(fresh.zone.changed ? fill(W().zone.announceDraft, { zone: zoneText(fresh.zone.value) }) : W().zone.announceBack);
      continue;
    }
    if (touched(item)) stale.add(item.path);
    else redrawItem(item, item.kind === "zone", next);
  }
  drawBanner();
  drawNotes();
}

/** The draft changed somewhere else, or the config was read again: what is not being edited shows it, what is stays as typed. */
function refresh() {
  if (!ui || !loaded) return;
  const next = makeModel();
  useModel(next);
  for (const g of next.groups) {
    for (const item of g.items) {
      const wrap = wraps.get(item.path);
      if (item.kind === "zone" && wrap && wrap.refreshState) {
        wrap.refreshState(item.zone); // the list keeps its place and its filter
        drawnFrom.set(item.path, nowDrawn());
      }
      else if (touched(item)) stale.add(item.path);
      else redrawItem(item, false, next);
    }
  }
  drawBanner();
  drawNotes();
  drawStatusLines();
  applyDependencies();
}

/** A step of the page that has to wait until the person is done: stale items are drawn, and a whole redraw that was owed. */
function settle() {
  if (!ui || writer.working) return;
  if (owed) {
    if (typing()) return;
    owed = false;
    draw();
    return;
  }
  for (const path of [...stale]) {
    const item = model.groups.flatMap((g) => g.items).find((i) => i.path === path);
    if (!item) stale.delete(path);
    else if (!touched(item)) redrawItem(item, false);
  }
}

function build() {
  const w = W();
  const nav = h("nav", { class: "s-nav ui-desktop-only", "aria-label": w.nav });
  // On a phone the same list of groups is one closed details, at the head of the page.
  const sectionList = h("ul");
  const sections = h("details", { class: "s-sections ui-phone-only" }, h("summary", null, w.sections), h("nav", { "aria-label": w.nav }, sectionList));
  const host = h("div", { class: "s-host" });
  const banner = h("div", { class: "p-banner" });
  const notes = h("div", { class: "p-notes", "aria-live": "polite" });
  const warnings = h("div", { class: "s-warnings" });
  const state = h("div", { class: "s-state" });
  const fields = h("fieldset", { class: "ui-fs s-fields" }, h("legend", { class: "visually-hidden" }, w.legend));
  host.append(sections, warnings, banner, notes, state, fields);
  root.removeAttribute("aria-busy");
  root.replaceChildren(h("div", { class: "s-layout" }, nav, host));
  notesKey = "";
  warningsKey = "";
  ui = { nav, sections, sectionList, host, warnings, banner, notes, state, fields, groups: [], links: [], body: null, access: null };
  host.addEventListener("bap:ops", onOps);
  host.addEventListener("bap:invalid", onInvalid);
  host.addEventListener("bap:revert", onRevert);
  host.addEventListener("bap:receiver-add", onReceiverAdd);
  host.addEventListener("bap:receiver-delete", onReceiverDelete);
  host.addEventListener("bap:rows", (e) => e.stopPropagation());
  host.addEventListener("bap:secret", onSecret);
  notes.addEventListener("bap:action", (e) => {
    // "Apply again" is the only action a write notice has; the notice of a failed read has its own.
    if (e.detail && e.detail.action === say("reapply")) writer.reapply();
  });
  const jump = (e) => {
    const a = e.target.closest("a");
    if (!a) return;
    if (!document.getElementById(a.dataset.target)) return;
    e.preventDefault();
    sections.open = false; // the list gives way before the page moves, so the heading is where it was scrolled to
    goTo(a.dataset.target, true);
  };
  nav.addEventListener("click", jump);
  sections.addEventListener("click", jump);
}

/** Moves the page to one group of settings: its heading takes focus and its link in the list is the current one. */
function goTo(id, gently) {
  const t = document.getElementById(id);
  if (!t || !ui) return false;
  const smooth = gently && !globalThis.matchMedia("(prefers-reduced-motion: reduce)").matches;
  t.scrollIntoView({ block: "start", behavior: smooth ? "smooth" : "auto" });
  const head = t.querySelector("h2");
  if (head) {
    head.setAttribute("tabindex", "-1");
    head.focus({ preventScroll: true });
  }
  for (const x of ui.links) x.removeAttribute("aria-current");
  const mine = ui.links.find((x) => x.dataset.target === id);
  if (mine) mine.setAttribute("aria-current", "true");
  return true;
}

/**
 * The group the address names (/settings#set-sources), from a link on another page or in the docs. The page is drawn by
 * this script after it has loaded, so the browser's own jump found nothing to go to: it is done here, once the groups
 * are there, and again when the address changes while the page is open.
 */
function goToAddressed() {
  const id = addressedGroup(globalThis.location.hash);
  if (id) goTo(id, false);
}
globalThis.addEventListener("hashchange", goToAddressed);

/** The group of Login and access: made once, so what is typed in it and the answers it has are not lost to a redraw of the others. */
function accessEl() {
  if (access) {
    if (!ui.access) {
      ui.access = accessGroup({
        labels,
        api,
        view: access,
        disabled: offline(),
        onView: (view) => {
          access = view;
        },
        onSignedOut: () => globalThis.location.replace("/login"),
      });
    }
    ui.access.setOff(offline());
    return ui.access;
  }
  ui.access = null;
  if (!accessProblem) return null;
  const n = notice({ kind: "critical", text: h("div", null, h("p", { class: "label" }, W().access.readFailed), h("p", null, accessProblem)), action: W().loadFailed.action });
  n.addEventListener("bap:action", () => load());
  return group("access", W().access.title, h("p", { class: "caption" }, W().access.caption), n);
}

function draw() {
  if (!ui || !root.contains(ui.host)) build();
  setModel(makeModel());
  wraps.clear();
  stale.clear();
  drawnFrom.clear();
  for (const g of model.groups) for (const i of g.items) drawnFrom.set(i.path, nowDrawn());
  const parts = [];
  const device = themeChoice(labels);
  if (device) parts.push({ id: "device", title: W().device.title, el: group("device", W().device.title, device) });
  // Of a file that no page can read there is nothing to show: a field would show its default as if it were set.
  const { unexpanded } = conditions(store.getState(), cfg);
  const program = programGroups(unexpanded ? { ...model, groups: [] } : model, programOptions());
  ui.groups = program.groups;
  parts.push(...program.groups);
  parts.push({ id: "start", title: W().start.title, el: startGroup(startRows(labels, status()), labels) });
  const acc = accessEl();
  if (acc) parts.push({ id: "access", title: W().access.title, el: acc });
  ui.fields.replaceChildren(h("div", { class: "ui-settings" }, parts.map((p) => p.el)));
  // One list of groups, made twice: beside the form from 768 px, in "Sections" below it.
  const groupLinks = () => parts.map((p) => h("a", { href: "#set-" + p.id, "data-target": "set-" + p.id }, p.title));
  ui.links = groupLinks();
  ui.nav.replaceChildren(h("ul", null, ui.links.map((a) => h("li", null, a))));
  ui.sectionList.replaceChildren(...groupLinks().map((a) => h("li", null, a)));
  ui.zone = program.zone;
  drawnWith = { status: !!status(), readonly: readonlyReason() };
  drawStatusLines();
  drawBanner();
  drawNotes();
  putBack("");
  applyDependencies();
  markCurrent();
}

// The group list marks the group in view: the last one whose heading has passed under the top bar.
function markCurrent() {
  if (!ui || !ui.links.length) return;
  const top = (parseFloat(getComputedStyle(document.documentElement).getPropertyValue("--ui-topbar-h")) || 48) + 24;
  let cur = ui.links[0];
  for (const a of ui.links) {
    const t = document.getElementById(a.dataset.target);
    if (t && t.getBoundingClientRect().top - top <= 1) cur = a;
  }
  // At the very end of the page the last group is the one in view, even when it is too short to reach the top.
  if (globalThis.innerHeight + globalThis.scrollY >= document.documentElement.scrollHeight - 2) cur = ui.links[ui.links.length - 1];
  for (const a of ui.links) {
    if (a === cur) a.setAttribute("aria-current", "true");
    else a.removeAttribute("aria-current");
  }
}
let ticking = false;
globalThis.addEventListener(
  "scroll",
  () => {
    if (ticking) return;
    ticking = true;
    requestAnimationFrame(() => {
      ticking = false;
      markCurrent();
    });
  },
  { passive: true },
);

// ---------- Loading ----------

/**
 * Reads the config (and the access list) from the program. The first read draws the page; a later one (after a resync,
 * an apply, a new run or a conflict) updates what is not being edited and never takes the page away: a read that fails
 * is a notice, and it is tried again with the next status. One read is on its way at a time, so answers come in the
 * order they were asked for.
 */
const load = serialReads(() => read());

async function read() {
  let next;
  let nextAccess;
  let problem = "";
  try {
    if (!labels) labels = await loadLabels();
    if (!schema) schema = await api.schema();
    [next, nextAccess] = await readPast(async () => {
      const config = await api.config();
      await writer.answered(); // a request beside it may have made the draft that was read: its answer comes first
      try {
        return [config, await api.access()];
      } catch (err) {
        if (err && err.status === 401) throw err;
        problem = err && err.message ? err.message : "";
        return [config, access];
      }
    }, () => drafts);
  } catch (err) {
    if (err && err.status === 401) return;
    const sentence = err && err.message ? err.message : "";
    if (loaded && ui) {
      pageFailure = sentence || W().loadFailed.title;
      retry = true;
      drawNotes();
      return;
    }
    firstFailed = !!(err && err.unreachable); // a refusal is not asked again by itself
    const n = notice({ kind: "critical", text: h("div", null, h("p", { class: "label" }, labels ? W().loadFailed.title : "The settings could not be read"), h("p", null, sentence)), action: labels ? W().loadFailed.action : "Try again" });
    n.addEventListener("bap:action", () => load());
    root.replaceChildren(n);
    ui = null;
    return;
  }
  pageFailure = "";
  retry = false;
  const rebased = !!cfg && cfg.running.rev !== next.running.rev;
  if (cfg) takeConfig(next);
  else cfg = next;
  bar.setConfig(cfg);
  // Another running config: what waited for "Apply again" under the old one is dropped, and the page says so.
  if (rebased) {
    writer.rebased();
    unmarkAbout();
  }
  writer.prune();
  access = nextAccess;
  accessProblem = access ? "" : problem;
  if (ui && ui.access && access) ui.access.update(access);
  if (!loaded) {
    loaded = true;
    draw();
    goToAddressed();
    return;
  }
  if (!ui) {
    draw();
    return;
  }
  // The page is there: the settings that are not being edited take what was read, and the rest wait.
  // Login and access could not be read and now can, or the other way round: the group is made again, when no one is typing.
  if (!!access !== !!ui.access) {
    owed = true;
    settle();
    if (!owed) return;
  }
  // After the writer's own bookkeeping (a conflict keeps what was refused before the page looks at what is being edited).
  setTimeout(refresh, 0);
}

// A draft from elsewhere is not taken from under a request; a job that ended, or a new run, not from under what is typed either.
const news = createNews({ have: () => cfg.draft, busy: (everything) => (everything ? writer.working : writer.busy > 0), load: () => load() });
const readAgain = () => loaded && news.everything();

/** Every <time> on the page, made again in the zone that is set now. */
function redrawTimes() {
  for (const t of root.querySelectorAll("time.ui-time")) t.replaceWith(timeEl(t.getAttribute("datetime"), { form: t.dataset.form || "cell" }));
}

// The zone every time on the page is shown in is the running one; it moves when a draft that changes it is applied.
let lastRun = null;
let lastZone = null;
function onStatus() {
  const s = status();
  if (!s) return;
  if (s.timezone !== lastZone) {
    lastZone = s.timezone;
    setZone(s.timezone);
    // Every time on the page is made again in the new zone, where it stands: nothing is rebuilt under a person who is typing.
    if (loaded && ui) redrawTimes();
  }
  if (!loaded && firstFailed && !load.busy() && store.getState().answering) {
    firstFailed = false;
    load();
  }
  if (!loaded || !ui) return;
  // The first status, or a change in whether the config can be written, is not on the page yet (Set at start, the sources,
  // what is off): the page is drawn again, not under a person who is typing.
  if (!drawnWith.status || drawnWith.readonly !== readonlyReason()) {
    owed = true;
    settle();
  }
  // A new run (the draft was applied, restored or reloaded): what is running is a different config.
  const run = s.run ? s.run.id + ":" + s.run.state : "";
  if (run !== lastRun) {
    const first = lastRun === null;
    lastRun = run;
    if (!first && s.run && s.run.state === "running") readAgain();
  } else if (retry && !writer.working && store.getState().answering) load();
  if (ui.zone && ui.zone.setNow && s.now) ui.zone.setNow(s.now);
  drawStatusLines();
}

store.on("draft", (data) => {
  drafts++;
  if (loaded && data) news.draft(data.draft);
});
store.on("resync", readAgain);
store.subscribe(onStatus);

// What is typed and is not in the draft, each with why, for the bar.
function problems() {
  if (!loaded) return [];
  const out = new Map();
  const add = (path, text) => out.set(JSON.stringify(path), text);
  for (const op of writer.refused) add(op.path, say("notSaved"));
  for (const p of writer.heldPaths(null)) add(p, labels.pipeline.needsValue);
  for (const v of fromProgram.values()) if (v.own) add(v.path, v.text);
  for (const v of held.values()) add(v.path, v.text);
  return heldProblems(out, { steps: [] }, schema, labels);
}

// The bar sends what is typed before it applies, lists what is typed and not in the draft, leads to its box, and has the
// page read everything again after an Apply, Restore or Reload. It writes a Revert itself: Review lists steps too, which
// this page does not write.
bar.attach({
  settle: async () => {
    const saved = await writer.settle();
    if (!saved && ui) ui.notes.scrollIntoView({ block: "nearest" }); // it says why, and has Apply again
    return saved;
  },
  problems,
  focus(p) {
    const item = itemFor(p.path);
    const wrap = wraps.get(dot(p.path)) || (item && wraps.get(item.path));
    if (!wrap) return;
    document.activeElement?.blur?.();
    focusIn(wrap);
    wrap.scrollIntoView({ block: "nearest" });
  },
  reload: readAgain,
});

// Leaving a box sends what was typed in it. When focus goes out of a setting that changed, it is drawn again once the
// answer is in and focus has settled, so its Running and Default lines are there and a click is not lost.
root.addEventListener("focusout", (e) => {
  if (!ui || !ui.host.contains(e.target)) return;
  Promise.resolve(writer.flush()).then(() => setTimeout(settle, 0));
});

// The page closes: what waits is sent at once with keepalive so the browser does not cancel it with the page. A tab that
// is only hidden lives on, so there what waits goes out in its turn, behind a request on its way: sent beside it, it
// would be refused as a revision conflict on a page that is still open.
globalThis.addEventListener("pagehide", () => {
  writer.leave();
});
document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "hidden") writer.flush({ keepalive: true });
});

setZone(status() ? status().timezone : "UTC");
onStatus();
load();
