// What goes to the program, and when. No page and no document in here, so a test can run every rule.
//
// A change is one or more ops on the draft. The writer keeps the ops that wait, sends them one request at a time in the
// order they were made, and merges quick changes of one setting into one op. Each op that belongs to a step carries that
// step's id, and the step's number in the list is worked out again just before the request, so an op never lands on
// another step after a move, a delete or a draft that changed under the page.
//
// The rules, each with a test in web/test/opqueue.test.mjs (and all together in web/test/opqueue.random.test.mjs):
//   the place       a change goes to the place it was typed for, or nowhere. A place that is a row of a list, the object of a
//                   secret and the address it is sent to, or a step of the draft, can become another one: in a draft from
//                   another tab, by a YAML or a revert, by a restart of the program. What the draft said of the place is kept
//                   with the change (look), and compared with every draft the page takes and before every request (check). When it
//                   is not the same any more, the change is given up and named, whoever changed it. A value with a name of its
//                   own goes on waiting. What a form shows that is older than the draft says nothing of a place in it (o.draft)
//   order           two changes that depend on each other (a change of a list's rows and one in it, an address and its secret)
//                   go out in the order they were made: the later one waits with the earlier one for "Apply again", and goes
//                   along with it when a secret is entered. What was typed on top of a change that is given up goes with it
//   the newest      an older change of a setting never goes out after a newer one
//   one at a time   a request starts when the one before it has been answered; its answer's draft is the next request's rev
//   a step's YAML   it has all of the step's settings, and is still not one of them typed again. What was typed is kept:
//                   the text of a YAML that the program cannot read, or that a newer change of the step has passed, goes out
//                   only when the person saves it (yamlOf); a change that waited while a newer YAML was saved goes on
//                   waiting, unless that YAML changed the same setting or its place
//   not answering   the program does not answer: nothing is dropped, the ops wait for "Apply again"
//   a lost answer   the change may be in the draft: when the place of a row or a step is another one in the next draft, it is
//                   not sent again, and the page says so
//   conflict (rev)  the draft changed elsewhere: the page reads the config again, the refused ops wait for "Apply again".
//                   No draft of another running config is taken beside the one the page has: an Apply numbers the steps
//                   anew, and s1 can be another step then. The page reads both together, or takes neither
//   busy            the program is applying: the same
//   readonly        the program cannot change its config: nothing is queued, the page says so; a batch it refuses so waits
//                   for "Apply again" with the sentence
//   the page breaks the request's own callbacks (onDraft, onWritten) run apart from the request: a drawing error after a
//                   write that went through is logged and never makes the write look failed
//   no index        a refusal that names no op is the whole request's: every change in it is kept for "Apply again"
//   refusal         an op the program refuses (op, outside_folder, reference) is shown under its setting, the typed text
//                   stays, and the other ops of the request go out again
//   running changed an entry remembers the running config's rev it was made under (d.base()); one made under another
//                   rev is never sent: it is dropped and named, as soon as the page takes the new running config (rebased).
//                   A button is an entry from its press on (run), so it is about the step and the config of the press
//   password        a refusal "reference" or "exists" asks for the password (d.confirm): the same batch goes out once more
//                   with it; a wrong one asks again; "slow_down" refuses the batch (it waits for "Apply again"); no password
//                   is the refusal as it was; the password is a local of that one retry, in no entry and in no later
//                   request; a request of a page that is closing never asks
//   held            a change that needs a secret again waits until it is entered: a new address, or a change of rows that puts
//                   an address in another place. The hold belongs to its step (heldPaths), survives a redraw of the editor
//                   and a move of the step, and stops no draft event. The secret never goes out without the change it was
//                   entered for; when that one is put back, what was held with it goes out

import { ApiError } from "./api.js";
import { becauseOf } from "./format.js";

export const FLUSH_MS = 400;

const isValueOp = (op) => (op.op === "set" || op.op === "unset") && Array.isArray(op.path);
const isYAMLOp = (op) => op.op === "setStepYAML"; // all of a step's settings at once
/** Does the op add, move or delete a row of a list (not: change what is in one)? */
export const isRowOp = (op) => ["insertItem", "deleteItem", "moveItem"].includes(op.op);
const hasPath = (op) => Array.isArray(op.path);
// The ops that say what a setting is from now on, whatever was asked for before.
const settles = (op) => isValueOp(op) || (op.op === "revert" && hasPath(op));
const isStepPath = (op) => Array.isArray(op.path) && op.path[0] === "Steps" && typeof op.path[1] === "number";
const clamp = (n, lo, hi) => Math.max(lo, Math.min(hi, n));

/** Does the op address a step by its number in the list? Then it carries the step's id. */
export function addressesStep(op) {
  return isStepPath(op) || op.op === "moveStep" || op.op === "deleteStep" || op.op === "setStepYAML";
}

/** Where the setting at `path` is after a row of a list was added, moved or deleted (op): the same path, another row's number, or null when its row was deleted. */
export function pathAfter(path, op) {
  const at = op.path.length;
  if (path.length <= at || op.path.some((k, i) => k !== path[i])) return path;
  let i = path[at];
  if (op.op === "insertItem") i += i >= op.index ? 1 : 0;
  else if (op.op === "deleteItem") {
    if (i === op.index) return null;
    i -= i > op.index ? 1 : 0;
  } else if (i === op.from) i = op.to;
  else {
    i -= i > op.from ? 1 : 0;
    i += i >= op.to ? 1 : 0;
  }
  return i === path[at] ? path : [...path.slice(0, at), i, ...path.slice(at + 1)];
}

const starts = (a, b) => a.length <= b.length && a.every((k, i) => k === b[i]);
const samePath = (a, b) => a.length === b.length && starts(a, b);
const inRow = (path) => path.some((k) => typeof k === "number");
/** The outermost list that a row of the path is in; the path itself when it is in none. */
const listOf = (path) => (inRow(path) ? path.slice(0, path.findIndex((k) => typeof k === "number")) : path);
const valueAt = (file, path) => path.reduce((v, k) => (v == null ? v : v[k]), file) ?? null;
/** Does the row that a path is in stand in the same list, row for row, in both files? true for a path that is in no row. */
export const sameRows = (was, now, path) => !inRow(path) || JSON.stringify(valueAt(was, listOf(path))) === JSON.stringify(valueAt(now, listOf(path)));

/**
 * The place of the setting at `path` in a file, as text: the whole list a row of it is in (row: the change is one of the
 * rows themselves), and for a secret, whose address is at sentTo, the object it is in and that address. "" when nothing
 * but its own value can change under it.
 */
export function placeIn(file, path, sentTo, row = false) {
  const list = row || inRow(path) ? listOf(path) : null;
  const goes = sentTo && [valueAt(file, path.slice(0, -1)) !== null, ...sentTo.map((p) => valueAt(file, p))];
  return list || goes ? JSON.stringify([list && valueAt(file, list), goes]) : "";
}

/** The step an op is about, in the list `order` (ids, null for a step whose id is not known), or -1. */
function placeOf(order, id, view) {
  let i = order.indexOf(id);
  if (i < 0 && view && view.byRunningId && view.byRunningId[id]) i = order.indexOf(view.byRunningId[id].id);
  return i;
}

function withPlace(op, i) {
  if (isStepPath(op)) return { ...op, path: ["Steps", i, ...op.path.slice(2)] };
  if (op.op === "moveStep") return { ...op, from: i, to: op.to - op.from + i };
  if (op.op === "deleteStep" || op.op === "setStepYAML") return { ...op, index: i };
  return op;
}

/**
 * The ops of entries ({ op, step }) as the program must get them now: every step's number is looked up in view.steps (the
 * draft as the page has it) and followed through the moves, inserts and deletes earlier in the same request. An op whose
 * step is gone is left out. Returns { ops, from (index in entries of each op), order (the ids of the steps after them) }.
 */
export function resolveBatch(entries, view) {
  let order = view.steps.map((s) => s.id);
  const ops = [];
  const from = [];
  entries.forEach((e, n) => {
    let op = e.op;
    if (e.step && addressesStep(op)) {
      const i = placeOf(order, e.step, view);
      if (i < 0) return;
      op = withPlace(op, i);
    }
    if (op.op === "moveStep") {
      const [x] = order.splice(clamp(op.from, 0, order.length - 1), 1);
      order.splice(clamp(op.to, 0, order.length), 0, x);
      op = { ...op, to: clamp(op.to, 0, Math.max(0, order.length - 1)) };
    } else if (op.op === "deleteStep") order.splice(op.index, 1);
    else if (op.op === "insertStep") order.splice(clamp(op.index, 0, order.length), 0, null);
    ops.push(op);
    from.push(n);
  });
  return { ops, from, order };
}

/**
 * The program can number the steps of a list anew. before: the ids the steps had, in the order they stand in now (null for
 * one that had none); steps: the list now. Answers id -> its id now, or null when every step has the id it had.
 */
export function newIds(before, steps) {
  if (before.length !== steps.length) return null;
  const ids = new Map(before.map((id, i) => [id, steps[i].id]).filter(([id]) => id));
  return [...ids].some(([was, id]) => was !== id) ? (id) => ids.get(id) || id : null;
}
/** Did another tab put the draft into force before the change that made this one? A step (s2) is numbered by the running config then; a program that was only started again numbers the added ones (n1) anew. */
const onNewRun = (before, steps) => before.length === steps.length && before.some((id, i) => id && id !== steps[i].id && steps[i].id[0] === "s");

/**
 * The writer. d:
 *   api(rev, ops, opts)      sends the request, answers { draft } or throws ApiError (opts.keepalive: the page is closing;
 *                            opts.password: the password for this one request)
 *   confirm({ code, message, step, path, wrong })   optional: asks for the password; answers it, or null when the person
 *                            gives none. message is the program's sentence; wrong is set when the last password was refused
 *   rev()                    the draft's rev (the running config's when there is no draft)
 *   base()                   the running config's rev as the page has it (optional: without it no entry is ever stale). A change
 *                            carries the rev it was made under: o.base of edit and change when the form the person typed
 *                            into is older than the page's config, else base() at that moment
 *   describe(op, step)       the words for one change that was not saved ("Name in step 2 (Boston)"; for a step op the step's title)
 *   view()                   the steps as the page has them (model.stepsView), and file: the settings that are in no step
 *   offline(), readonly()    the program is not answering; the reason it cannot write ("" when it can)
 *   onDraft(draft, ops, order)   the page takes this draft (null: none), which the ops made. order: for newIds
 *   reload()                 the page reads the config again: the running one, and the draft
 *   onWritten(ops, rev)      a request went through, on the draft with this rev
 *   onGivenUp(changes)       the page still shows these ({ op, step }), and they are not waiting any more: it draws them as the draft
 *                            has them. Until then o.draft is no rev, so that nothing typed there goes by what it shows
 *   onChange()               busy, the notice or the held state changed
 *   fieldError(stepId, path, message, op)   a refused op's sentence, to show under its setting. op is the refused change:
 *                            its own setting is another one than path when the program names the setting at fault itself
 *                            (a switch refused for the file it would write to). Answers false when the page has no place
 *                            for the sentence (a step that was not added): it is then the notice
 *   yamlError(stepId, { line?, message }, op)   the program refused a step's YAML; op holds the text, and yamlOf keeps it
 *   hold(paths, on, stepId)  show or take away "Enter this again" on the settings of a held change (the page shows it
 *                            when it draws that step, from heldPaths)
 *   say(key, vars)           a sentence from labels.json (notAnswering, readonly, busy, saveFailed, stepGone, reference,
 *                            secretAgain, othersNotSaved, baseChanged, placeChanged, yamlSecret, maybeSaved)
 *   revconflict()            { title, text } of the revision conflict notice
 *   onConflict()             after a revision conflict: the page draws the new draft (what was typed is shown again from unsent)
 *   demandable(paths, stepId)  the paths of a secret_needed answer that the page can demand again
 *   sentTo(path)             the paths of the settings that say where the secret at path goes; null when it is no secret
 *   log(err)                 a callback that threw (default console.error)
 *   refreshStatus()          asks the program for its status again
 *   timers { set, clear }    for a test
 */
export function createWriter(d) {
  const timers = d.timers || { set: (f, ms) => setTimeout(f, ms), clear: (t) => clearTimeout(t) };
  // One change is an entry: { op, step (the id of its step, or null), base (the running config's rev it was made under), n
  //    (its number: a change made later has a higher one), seen (what the draft said of its place, see look), from? (the text a
  //    step's YAML was typed over), lost? (no answer came to it: it may be in the draft), over? (it was given up, or typed
  //    again: it goes nowhere any more), went? (it is in the draft) }
  let pending = []; // what goes out by itself, in the order it was made
  let made = 0;
  let chain = Promise.resolve();
  let timer = null;
  let busy = 0;
  let flying = []; // the entries of the request that is on its way, or behind the password dialog
  let refused = []; // entries that did not go out and can go out again
  let notes = []; // what the notice says: { title?, text } or { key, what (the names) }, with n (the last change made before it) and waits (it is about what waits for "Apply again")
  let failure = null; // the notice: { title?, text, reapply }
  let losses = 0; // how often something did not go into the draft (settle)
  let givenUp = []; // what the page still shows and is not to be: { op, step } of changes that were given up, and of rows that were typed over
  let flight = Promise.resolve(); // the last request: it is over when its answer is in
  let again = null; // an "Apply again" that is not done
  // step id ("" for none) -> { step, entries, asks: Set(the entries that cannot go out without a secret), needed: [the
  // settings of those secrets, each as an entry] }: changes of that step only
  const holds = new Map();
  const texts = new Map(); // step id -> { entry, line?, message? }: a YAML of the step that is not in the draft and does not go out by itself

  // Every call into the page runs apart: a drawing error is logged, and never refuses, retries or ends a request.
  const report = (err) => (d.log || ((e) => console.error(e)))(err);
  const call = (fn, ...args) => {
    try {
      return fn ? fn.apply(d, args) : undefined;
    } catch (err) {
      report(err);
      return undefined;
    }
  };
  const callAsync = async (fn, ...args) => {
    try {
      return fn ? await fn.apply(d, args) : undefined;
    } catch (err) {
      report(err);
      return undefined;
    }
  };
  const changed = () => {
    if (givenUp.length) call(d.onGivenUp, givenUp.splice(0).map(({ op, step }) => ({ op, step })));
    call(d.onChange);
  };

  const live = (e) => !e.over;
  const inOrder = (entries) => [...new Set(entries)].filter(live).sort((a, b) => a.n - b.n);
  const heldEntries = () => [...holds.values()].flatMap((h) => h.entries);
  /** Every change that is not in the draft yet, a kept YAML aside. */
  const unsent = () => [...flying, ...pending, ...refused, ...heldEntries()];
  // The running config's rev an entry was made under; undefined when the page does not tell (a test).
  const fresh = (e) => !d.base || e.base === d.base();

  // ---------- The place of a change ----------

  /** The place of a change inside its step (without "Steps", n), so it survives a move of the step. */
  const innerPath = (step, p) => (step && p[0] === "Steps" && typeof p[1] === "number" ? p.slice(2) : p);
  const at = (e) => innerPath(e.step, e.op.path);
  /** The settings, inside its step, that say where the secret of a change goes; null when it sets no secret. */
  function sentTo(e) {
    if (e.to === undefined) {
      const to = e.op.op === "set" && hasPath(e.op) && call(d.sentTo, e.op.path);
      e.to = to ? to.map((p) => innerPath(e.step, p)).filter((p) => !samePath(p, at(e))) : null;
    }
    return e.to;
  }

  /** A path inside a step as the change numbered `to` finds it: rows were added, moved or deleted since the change numbered `from`. null: its row is gone. */
  const follow = (step, path, from, to = Infinity) => inOrder(unsent()).filter((r) => isRowOp(r.op) && r.step === step && r.n > from && r.n < to).reduce((p, r) => p && pathAfter(p, { ...r.op, path: at(r) }), path);

  /** Does change g decide where change e lands: a row, a list or an object that e is in, or the address its secret goes to? */
  function moves(g, e) {
    if (g.step !== e.step || !hasPath(g.op) || !hasPath(e.op)) return false;
    // Both as the rows are numbered for the later one.
    const a = follow(e.step, at(g), g.n, e.n);
    const b = follow(e.step, at(e), e.n, g.n);
    if (!a || !b) return false;
    if (starts(a, b)) return a.length < b.length || isRowOp(e.op);
    return (sentTo(e) || []).some((p) => samePath(a, p));
  }
  /** Two changes that must reach the program in the order they were made. */
  const touch = (a, b) => moves(a, b) || moves(b, a);
  /** Was e typed on top of g? Without g its row's number, or the address its secret goes to, is not the one it was typed for. */
  const restsOn = (e, g) => g.n < e.n && moves(g, e);

  /**
   * What the page's draft says of the place of a change, as text. place: the whole list a row of it is in, and the object and
   * the address of a secret (not one that is typed and on its way too: see restsOn). value: the setting itself, and
   * whether the object it is in is there.
   */
  function look(e) {
    const view = d.view();
    // A step that was added or moved, with no answer, is in the draft when the list of steps is another one.
    if (!hasPath(e.op)) return { place: e.lost && ["insertStep", "moveStep"].includes(e.op.op) ? JSON.stringify(view.steps.map((s) => s.id)) : "", value: "" };
    const file = e.step ? (view.steps[indexOf(e.step)] || {}).file : view.file;
    const read = (path) => valueAt(file, path);
    const path = at(e);
    const to = sentTo(e);
    const place = placeIn(file, path, to && !unsent().some((g) => live(g) && restsOn(e, g)) ? to : null, isRowOp(e.op));
    return { place, value: JSON.stringify([read(path.slice(0, -1)) !== null, read(path)]) };
  }

  // ---------- What is given up, and what is said ----------

  const names = (entries) => entries.map((e) => String(call(d.describe, e.op, e.step) || "")).filter(Boolean);
  /** The sentence `key` with the names of changes. */
  const sayOf = (key, what) => d.say(key, { what: [...new Set(what)].join(", ") });

  /** Makes the notice from what is to be said: it offers "Apply again" while something waits for that. There is no other way to it, and Apply is off. */
  function draw() {
    if (!refused.length) notes = notes.filter((x) => !x.waits);
    const title = notes.map((x) => x.title).find(Boolean);
    const text = notes.map((x) => x.text || sayOf(x.key, x.what)).join(" ");
    const next = notes.length ? { ...(title ? { title } : {}), text, reapply: refused.length > 0 } : null;
    if (JSON.stringify(next) !== JSON.stringify(failure)) failure = next;
  }
  /** A sentence that stays until a change made after it is in the draft. */
  function tell(note) {
    losses++;
    const had = notes.find((x) => !x.waits && (note.key ? x.key === note.key : x.text === note.text));
    notes = [...notes.filter((x) => x !== had), { ...note, ...(note.key ? { what: [...(had ? had.what : []), ...note.what] } : {}), n: made }];
    draw();
  }

  /**
   * key: the sentence that names these changes, or "" when the person knows. told: says so in another way, once they are
   * over (the page draws what still waits). What was typed on top of one of them goes with it.
   */
  function giveUp(entries, key, told) {
    const gone = entries.filter(live);
    if (!gone.length) return;
    for (const e of gone) e.over = true;
    if (key) tell({ key, what: names(gone) });
    if (told) told();
    const more = unsent().filter((e) => live(e) && !e.out && gone.some((g) => restsOn(e, g)));
    givenUp.push(...gone.filter((e) => key || isRowOp(e.op)));
    if (more.length) giveUp(more, "placeChanged");
    else tidy();
  }

  /** Is `older` out of date because of `newer`: a later change of the same setting, or of the object it is in, or a later YAML of the step for its YAML? */
  function replaces(newer, older) {
    if (newer.n <= older.n || newer.step !== older.step) return false;
    if (isYAMLOp(newer.op) || isYAMLOp(older.op)) return isYAMLOp(newer.op) && isYAMLOp(older.op);
    const place = settles(newer.op) && hasPath(older.op) && follow(older.step, at(older), older.n, newer.n);
    return !!place && starts(at(newer), place);
  }

  /**
   * Takes out what was given up or typed again. A secret goes with the address it was typed for, and what was typed in a list
   * that was put back goes with the row change that numbered its row. A YAML that a newer change
   * of the step goes out before is kept as a text: sent after it, the older text would take the change back. What was held
   * goes out when nothing of it asks for a secret any more.
   */
  function tidy() {
    const all = unsent();
    // What is on its way can be in the draft in a moment, and the form shows it: it is looked at when its answer is in.
    const known = [...all, ...[...texts.values()].map((t) => t.entry)];
    const old = all.filter((e) => live(e) && !e.out && known.some((w) => live(w) && replaces(w, e)));
    // The form still shows the rows, or what was typed and is reverted now.
    givenUp.push(...old.filter((e) => isRowOp(e.op) || all.some((w) => live(w) && w.op.op === "revert" && replaces(w, e))));
    for (const e of old) e.over = true;
    const lost = all.filter((e) => live(e) && !e.out && old.some((g) => (isRowOp(g.op) || sentTo(e)) && restsOn(e, g)));
    if (lost.length) {
      giveUp(lost, "placeChanged");
      return;
    }
    flying = flying.filter(live);
    pending = inOrder(pending);
    refused = inOrder(refused);
    for (const e of refused) if (isYAMLOp(e.op) && pending.some((w) => w.n > e.n && w.step === e.step && hasPath(w.op))) texts.set(e.step, { entry: e });
    refused = refused.filter((e) => (texts.get(e.step) || {}).entry !== e);
    for (const [step, t] of texts) if (!live(t.entry) || all.some((w) => live(w) && replaces(w, t.entry))) texts.delete(step);
    for (const h of [...holds.values()]) {
      h.entries = inOrder(h.entries);
      if (!h.entries.some((e) => h.asks.has(e))) goAgain(h);
    }
    draw();
  }

  /**
   * The draft may be another one than the one the changes that wait were typed for: whoever changed it, a change whose place
   * is not the same any more is given up, and named. own: the entries that just went in. What they did to a list or an
   * address is known, so what was typed on top of them, or beside them, stays; what a YAML or a revert made of it is not.
   */
  function check(own = []) {
    const gone = [];
    const moved = [];
    const still = (e) => {
      const now = look(e);
      const same = now.place === e.seen.place || (own.length && !own.some((x) => rewrites(x, e)));
      if (!same || (now.value !== e.seen.value && own.some((x) => isYAMLOp(x.op) && x.step === e.step && x.n > e.n))) return false;
      e.seen = now;
      return true;
    };
    for (const e of [...unsent().filter((x) => !x.out), ...[...texts.values()].map((t) => t.entry)]) {
      if (!live(e) || !fresh(e)) continue;
      if (e.step && indexOf(e.step) < 0) gone.push(e);
      else if (!still(e)) moved.push(e);
    }
    const deleted = own.map((x) => (x.op.op === "deleteStep" ? x.step : x.op.op === "revertStep" ? x.op.id : null));
    giveUp(gone.filter((e) => deleted.includes(e.step) || e.op.op === "deleteStep"), "");
    giveUp(gone, "stepGone");
    const lost = moved.filter((e) => e.lost || moved.some((x) => x.lost && touch(x, e)));
    const typed = (e) => e.op.op === "set" && look(e).value === JSON.stringify([true, e.op.value]) && (e.lost || own.length);
    giveUp(lost.filter(typed), ""); // the draft has it just as it was typed
    giveUp(lost, "maybeSaved");
    giveUp(moved.filter(typed), "");
    giveUp(moved, "placeChanged");
    // The secrets that are asked for are in other places now: the program says again what it needs.
    for (const h of [...holds.values()]) if (!h.needed.every(still)) goAgain(h);
  }

  // ---------- Into the queue ----------

  function queue(entries, immediate) {
    pending = inOrder([...pending, ...entries]);
    tidy();
    timers.clear(timer);
    timer = timers.set(flush, immediate ? 0 : FLUSH_MS);
    changed();
  }

  /**
   * The entries of ops, or null when they cannot be sent now: the program cannot write, or does not answer. o: step; base:
   * the running rev the form the person typed into was drawn from, when the page keeps a form that is older than its config;
   * draft: the rev of the draft that form shows; from: the text a step's YAML was typed over; hold: they are not queued.
   */
  function enter(ops, o) {
    const reason = d.readonly();
    if (reason) {
      tell({ text: d.say("readonly", { reason: becauseOf(reason) }) });
      changed();
      return null;
    }
    const base = o.base === undefined && d.base ? d.base() : o.base;
    const entries = ops.map((op) => ({ op, step: o.step && addressesStep(op) ? o.step : null, base, n: ++made, ...(o.from === undefined ? {} : { from: o.from }) }));
    for (const e of entries) e.seen = look(e);
    if (o.draft !== undefined && o.draft !== d.rev()) giveUp(entries.filter((e) => fresh(e) && e.seen.place), "placeChanged");
    if (!entries.some(live)) {
      changed();
      return null;
    }
    if (o.hold) return entries;
    if (d.offline()) {
      refuse(entries, { text: d.say("notAnswering") });
      return null;
    }
    queue(entries, !!o.immediate);
    return entries;
  }

  /** Puts ops in the queue. false when they cannot be sent now. */
  const edit = (ops, o = {}) => !!enter(ops, o);

  /** These wait for "Apply again". note: { title?, text }, why; later: the notice that is there says it already. */
  function refuse(entries, note, later = false) {
    losses++;
    land(entries);
    refused = inOrder([...refused, ...entries]);
    const waited = notes.find((x) => x.waits);
    if (!later || !waited) notes = [...notes.filter((x) => x !== waited), { ...note, waits: true }];
    check();
    tidy();
    // A YAML that a newer change passed is kept beside: why it did not go out is still said.
    if (!refused.length && entries.some(live)) tell(note);
    changed();
  }

  /**
   * What waits for "Apply again", or for a secret, and was made under another running config will never be sent: it is
   * dropped now, and the page says which setting was not saved. A button left on screen would promise what the page will
   * not do, and a secret asked for a change that is not sent would be saved without it. A step's kept YAML goes too: the
   * step with its id can be another one now.
   */
  function sweep() {
    const held = [...holds.values()].filter((h) => !h.entries.every(fresh)).flatMap((h) => h.entries);
    const stale = [...pending, ...refused, ...[...texts.values()].map((t) => t.entry)].filter((e) => !fresh(e));
    if (!stale.length && !held.length) return false;
    giveUp([...stale, ...held], "baseChanged");
    changed();
    return true;
  }

  // ---------- Requests ----------

  /** Sends what is in the queue now, in its turn, and answers whether all of it is in the draft. o.keepalive: the request may outlive the page (the tab is hidden: it may be closed next, or shown again). */
  function flush(o) {
    timers.clear(timer);
    timer = null;
    const mine = pending;
    if (mine.length) {
      const last = made;
      chain = chain.then(() => turn(last, o));
      changed();
    }
    return chain.then(() => mine.every((e) => e.went));
  }

  /** One turn: everything up to the change numbered last. */
  async function turn(last, o) {
    for (;;) {
      const batch = pending.filter((e) => e.n <= last);
      if (!batch.length) return;
      pending = pending.filter((e) => !batch.includes(e));
      await send(batch, o);
    }
  }

  /** What makes something of the place of e that the page cannot work out. */
  const rewrites = (x, e) => x.op.op === "revertStep" || (isYAMLOp(x.op) && x.step === e.step && hasPath(e.op)) || (x.op.op === "revert" && moves(x, e));

  /** What of these changes cannot go in one request with the others: a YAML, what follows a YAML or a revert that made its place, and what depends on that. */
  function notYet(entries) {
    const later = [];
    const all = inOrder(entries);
    for (const [i, e] of all.entries()) if (all.slice(0, i).some((x) => rewrites(x, e) || (isYAMLOp(e.op) && x.step === e.step) || (later.includes(x) && touch(x, e)))) later.push(e);
    return later;
  }

  /**
   * What of a batch can go out now, in the order it was made. A change that touches what is held for a secret takes it along
   * (the program says again what it needs), one that touches what waits for "Apply again" waits with it, and nothing goes
   * out that was made under another running config or for a place that is not the same any more. A YAML goes in a
   * request of its own, and what follows it or a revert goes when what they made of its place is known.
   */
  function ready(batch) {
    // Only what can go in one request with what is held takes it along: else the program would be asked the same again.
    const joins = (h, b) => [...h.entries, ...h.needed].some((x) => x.n < b.n && touch(x, b)) && !notYet([...batch, ...h.entries]).includes(b);
    for (let more = batch; more.length; batch = [...batch, ...more]) {
      const h = [...holds.values()].find((x) => batch.some((b) => joins(x, b)));
      if (h) drop(h);
      // What was held can have been typed on top of a change that is not due yet.
      const last = Math.max(...batch.map((e) => e.n));
      more = h ? h.entries : pending.filter((e) => e.n < last);
      pending = pending.filter((e) => !more.includes(e));
    }
    const later = notYet(batch);
    batch = inOrder(batch).filter((e) => !later.includes(e));
    flying = inOrder([...flying, ...batch]);
    if (later.length) queue(later, true);
    const behind = [];
    for (const b of batch) if ([...refused, ...heldEntries(), ...behind].some((x) => x.n < b.n && touch(x, b))) behind.push(b);
    if (behind.length) {
      batch = batch.filter((e) => !behind.includes(e));
      refuse(behind, { text: d.say("othersNotSaved") }, true);
    }
    giveUp(batch.filter((e) => !fresh(e)), "baseChanged");
    check();
    return batch.filter(live);
  }

  /** These are not on their way any more. */
  const land = (entries) => (flying = flying.filter((e) => !entries.includes(e)));

  // Never rejects: a request that went wrong is a notice, not a chain that stays broken.
  // password: for this one request only, from a retry (below). ask: the question that retry answers.
  async function send(batch, o, password, ask) {
    batch = ready(batch);
    if (d.offline() && batch.length) {
      refuse(batch, { text: d.say("notAnswering") });
      return;
    }
    const { ops, from, order } = resolveBatch(batch, d.view());
    giveUp(batch.filter((_, i) => !from.includes(i)), "stepGone");
    batch = batch.filter(live);
    if (!batch.length) {
      changed();
      return;
    }
    busy++;
    for (const e of batch) e.out = true;
    changed();
    const rev = d.rev();
    let answer;
    let error = null;
    try {
      const opts = { ...(o && o.keepalive ? { keepalive: true } : {}), ...(password ? { password } : {}) };
      const request = d.api(rev, ops, Object.keys(opts).length ? opts : undefined);
      flight = request.then(() => {}, () => {});
      answer = await request;
    } catch (err) {
      error = err || {};
    }
    // The request counts as running until its answer is in, and no longer while the page draws what the answer says: a
    // form drawn while a request counts would be drawn switched off, and stay so.
    busy--;
    for (const e of batch) delete e.out;
    if (error) {
      tidy();
      if (error.unreachable) for (const e of batch) e.lost = true;
      for (const e of batch) if (e.lost) e.seen = look(e);
      try {
        await onError(error, batch, ops, order, o, ask);
      } catch (inner) {
        refuse(batch, { text: inner && inner.message ? inner.message : d.say("saveFailed") });
      }
      land(batch);
      changed();
      return;
    }
    // The write went through. What the page does with the answer is its own business: a drawing error is logged, and
    // never makes a write that the program applied look failed (the person would apply it again).
    for (const e of batch) e.went = true;
    for (const e of unsent()) delete e.lost; // the draft was still the one it went out on: it is not in it
    notes = notes.filter((x) => x.waits || x.n >= batch.at(-1).n);
    const draft = answer ? answer.draft : null;
    if (batch.some((e) => !fresh(e)) || (draft && draft.steps && onNewRun(order, draft.steps))) {
      // It is in the draft, and that draft is one of another running config than the page has, or had: the numbers of its
      // steps, or what the forms show, are not of this one. The page reads both, and shows the changes as unsent until then.
      await callAsync(d.reload);
      land(batch);
      sweep();
      draw();
      changed();
      return;
    }
    call(d.onDraft, draft, ops, order); // the page can number the steps anew: these changes are still among the writer's then
    land(batch);
    check(batch);
    draw();
    call(d.onWritten, ops, rev);
    changed();
  }

  /**
   * Asks for the password and sends the batch once more with it. Answers false when the person gave none (the refusal then
   * stands as it was). wrong: the program's words for a password it refused.
   */
  async function retry(batch, o, q, wrong) {
    // While the dialog is open the batch is still work that is on its way (flying): its changes stay in their boxes, and
    // the page takes no draft from elsewhere under them.
    changed();
    const password = await callAsync(d.confirm, { code: q.code, message: q.message, step: q.bad ? q.bad.step : null, path: q.path, wrong });
    if (typeof password !== "string" || !password) return false;
    await send(batch, o, password, q);
    return true;
  }

  /** The place on the page of a setting as the program names it: rows were added, moved or deleted since the change numbered n. null: its row is gone. */
  function placeNow(step, path, n) {
    const inner = innerPath(step, path);
    const now = follow(step, inner, n);
    return now && [...path.slice(0, path.length - inner.length), ...now];
  }

  /** An op the program refuses, shown under its setting; the other changes of the request go out again. */
  async function refusal(text, batch, bad, path, o) {
    // A step's YAML has one box for all of its settings: the text is kept there, with the sentence under it.
    if (isYAMLOp(bad.op) && bad.step) return badYAML(batch, bad, { message: text }, o);
    // A value that was typed over since is not in its box any more: nothing is said about it.
    if (live(bad)) {
      losses++;
      const place = path && placeNow(bad.step, path, bad.n);
      giveUp([bad], "", () => {
        if (!path || (place && call(d.fieldError, bad.step, place, text, bad.op) === false)) tell({ text });
      });
    }
    return goOn(batch, bad, o);
  }

  /** A step's YAML the program refuses: the text is kept, with what the program says of it, and the other changes of the request go out again. */
  async function badYAML(batch, bad, said, o) {
    if (live(bad)) {
      land([bad]);
      texts.set(bad.step, { entry: bad, ...said });
      call(d.yamlError, bad.step, said, bad.op);
    }
    return goOn(batch, bad, o);
  }

  /** The other changes of a request are not at fault: the ones that stand alone go out again. */
  async function goOn(batch, bad, o) {
    const rest = batch.filter((e) => e !== bad && live(e));
    if (rest.length && rest.every((e) => isValueOp(e.op))) await send(rest, o);
    else if (rest.length) refuse(rest, { text: d.say("othersNotSaved") });
    else changed();
  }

  // The setting a refusal is about: for "exists" the program names it (a database switched on or a step inserted is refused for its file name, not for the op that carries it).
  const pathOf = (err, op) => (err.code === "exists" && Array.isArray(err.path) ? err.path : op && op.path);

  async function onError(err, batch, ops, order, o, asked) {
    if (!(err instanceof ApiError)) {
      refuse(batch, { text: err.message || d.say("saveFailed") });
      return;
    }
    // A refusal that names no op is the whole request's.
    const named = typeof err.index === "number";
    const i = Math.min(Math.max(err.index || 0, 0), ops.length - 1);
    const bad = batch[i];
    // The program wants the password for this: ask once, and send the same batch again with it. A page that is closing
    // cannot ask. A refusal of the second request is handled like a first one, except a wrong password, which asks again.
    const asking = !asked && d.confirm && !(o && o.leaving) && (err.code === "reference" || err.code === "exists");
    if (asking || (asked && err.code === "password")) {
      const q = asking ? { code: err.code, message: err.code === "reference" ? d.say("reference") : err.message, bad: named ? bad : null, path: named ? pathOf(err, ops[i]) : undefined } : asked;
      if (await retry(batch, o, q, asking ? "" : err.message || "")) return;
      // No password: the refusal as it was, with the program's sentence.
      if (q.bad) await refusal(q.message, batch, q.bad, q.path, o);
      else refuse(batch, { text: q.message || d.say("saveFailed") });
      return;
    }
    if (!named && ["op", "outside_folder", "reference", "yaml", "exists"].includes(err.code)) {
      refuse(batch, { text: err.code === "reference" ? d.say("reference") : err.message || d.say("saveFailed") });
      return;
    }
    switch (err.code) {
      case "rev":
        // The draft changed under the page: what was typed stays in its box and goes out again with "Apply again". The draft in
        // the answer is not taken: it can be one of another running config, whose steps have the numbers of the old one.
        refuse(batch, d.revconflict());
        await callAsync(d.reload);
        // The reload may have brought another running config: what was made under the old one does not wait for Apply again.
        sweep();
        prune();
        call(d.onConflict);
        return;
      case "busy":
        refuse(batch, { text: err.message || d.say("busy") });
        return;
      case "op":
      case "outside_folder":
      case "reference":
      case "exists":
        await refusal(err.code === "reference" ? d.say("reference") : err.message, batch, bad, pathOf(err, ops[i]), o);
        return;
      case "yaml":
        if (bad.step) await badYAML(batch, bad, { line: err.line, message: err.message }, o);
        else await refusal(err.message, batch, bad, undefined, o);
        return;
      case "secret_needed": {
        // A list of secrets is one setting: it is entered again as a whole, whichever of them the program names.
        const asked = [...new Map((err.paths || []).map((p) => (typeof p.at(-1) === "number" ? p.slice(0, -1) : p)).map((p) => [JSON.stringify(p), p])).values()];
        if (named && bad.step && isYAMLOp(bad.op)) {
          // The secret is entered where the address was changed: in the text. No box of the form waits for it.
          const secrets = asked.map((path) => ({ op: { op: "set", path }, step: bad.step }));
          await badYAML(batch, bad, { message: sayOf("yamlSecret", names(secrets)) }, o);
          return;
        }
        const step = named ? bad.step : (batch.find((e) => e.step) || {}).step || null;
        const mine = asked.filter((p) => (isStepPath({ path: p }) ? order[p[1]] : null) === step).map((p) => (step ? ["Steps", indexOf(step), ...p.slice(2)] : p));
        const known = call(d.demandable, mine, step) || [];
        // What is not this step's needs no secret of it, and would be dropped with the step: it is not held.
        const own = batch.filter((e) => e.step === step);
        if (known.length) startHold(own, known, step, named ? [bad] : own);
        else giveUp(own, "secretAgain");
        await goOn(batch.filter((e) => !own.includes(e)), null, o);
        return;
      }
      case "readonly":
        // The batch is not lost: it waits for "Apply again", which is refused again for as long as the program cannot write.
        refuse(batch, { text: d.say("readonly", { reason: becauseOf(err.reason) }) });
        await callAsync(d.refreshStatus);
        return;
      default:
        refuse(batch, { text: err.unreachable ? d.say("notAnswering") : err.message });
    }
  }

  // ---------- A change that waits for a secret ----------

  const stepKey = (step) => step || "";

  function indexOf(id) {
    const v = d.view();
    const i = v.steps.findIndex((s) => s.id === id);
    if (i >= 0) return i;
    const r = v.byRunningId && v.byRunningId[id];
    return r ? v.steps.findIndex((s) => s.id === r.id) : -1;
  }

  /** The paths a hold asks for, numbered as the steps and the rows are now. */
  function pathsOf(h) {
    const i = h.step ? indexOf(h.step) : 0;
    if (i < 0) return [];
    return h.needed.map((x) => placeNow(h.step, x.op.path, x.n)).filter(Boolean).map((p) => (h.step ? ["Steps", i, ...innerPath(h.step, p)] : p));
  }

  /** paths: the secrets that are needed, numbered as everything that was typed until now leaves the rows. asking: the entries that cannot go out without them. */
  function startHold(entries, paths, step, asking) {
    const h = holds.get(stepKey(step)) || { step, entries: [], asks: new Set(), needed: [] };
    // The rows are numbered as these entries leave them. A row change that is not one of them, and waits, was made after what they did in that list.
    const needed = paths.map((path) => {
      const inner = innerPath(step, path);
      const near = entries.filter((e) => hasPath(e.op) && (starts(listOf(inner), at(e)) || starts(at(e), listOf(inner))));
      return { op: { op: "set", path }, step, base: entries[0].base, n: Math.max(...(near.length ? near : entries).map((e) => e.n)) };
    });
    // A secret that is asked for again is typed again: the one that was typed before is not enough, or was for another address.
    const again = (e) => needed.some((x) => e.n <= x.n && samePath(at(x), follow(step, at(e), e.n, x.n + 1) || []));
    const typed = unsent().filter((x) => x.op.op === "set" && x.step === step && again(x));
    land(entries);
    h.entries = inOrder([...h.entries, ...entries]);
    for (const e of asking) h.asks.add(e);
    h.needed = [...h.needed.filter((x) => !needed.some((y) => samePath(at(x), at(y)))), ...needed];
    holds.set(stepKey(step), h);
    for (const x of needed) x.seen = look(x);
    giveUp(typed, "");
    tidy();
    if (holds.get(stepKey(step)) === h) {
      h.shown = true;
      call(d.hold, pathsOf(h), true, step);
    }
    changed();
  }

  function drop(h) {
    if (!holds.has(stepKey(h.step))) return;
    const asked = pathsOf(h);
    holds.delete(stepKey(h.step));
    if (h.shown) call(d.hold, asked, false, h.step);
  }

  /** What was held goes out, all of it in one request: a secret entered for a new address is never saved beside the old one. */
  function goAgain(h) {
    drop(h);
    if (h.entries.some(live)) queue(h.entries, true);
  }

  /** No box of the page can take the secret a step's held change needs: the change is given up, and named. */
  function dropHold(step) {
    const h = holds.get(stepKey(step));
    if (!h) return;
    giveUp(h.entries, "secretAgain");
    changed();
  }

  /** Nothing that waits for a step goes out any more: the person took the step out, or put it back. */
  function forget(step) {
    giveUp([...refused, ...heldEntries(), ...[...texts.values()].map((t) => t.entry)].filter((e) => e.step === step), "");
    changed();
  }

  /** The page has taken a draft from elsewhere: what waited for a step or a place that is not there any more is given up, and named. The page calls it before it draws. */
  function prune() {
    check();
    changed();
  }

  /** The program was started again and numbered the steps of the same draft anew: what the page still has for a step goes with it. to(id): its id now. */
  function renumber(to) {
    const needed = [...holds.values()].flatMap((h) => h.needed);
    for (const e of new Set([...unsent(), ...[...texts.values()].map((t) => t.entry), ...needed])) {
      if (e.step) e.step = to(e.step);
      if (e.lost) e.seen = look(e);
    }
    for (const map of [texts, holds]) {
      const all = [...map];
      map.clear();
      for (const [id, x] of all) {
        if (x.step) x.step = to(x.step);
        map.set(id && to(id), x);
      }
    }
  }

  /**
   * A change to one setting. o.field: { path, sendsto, moved (the address is not what it was), stored (paths of the secrets
   * and references of its object that are kept and not entered now) }; o.secret: this is a secret entered again.
   */
  function change(ops, o = {}) {
    // Nothing to send is nothing to hold: a secret with no ops is a secret not filled.
    if (!ops.length) return true;
    const f = o.field || {};
    const step = o.step || null;
    const h = holds.get(stepKey(step));
    const asks = f.sendsto && f.moved && !!(h || (f.stored && f.stored.length));
    if (!asks && !(h && o.secret)) return edit(ops, o);
    if (!h && d.offline()) return edit(ops, o);
    const entries = enter(ops, { ...o, hold: true });
    if (!entries) return false;
    if (asks) startHold(entries, f.stored || [], step, entries);
    else {
      h.entries = [...h.entries, ...entries]; // a secret entered again joins the held change
      tidy();
    }
    // All of it goes when every secret is there. The address can be one of them.
    const now = holds.get(stepKey(step));
    if (now && now.needed.every((x) => now.entries.some((e) => e.op.op === "set" && e.n > x.n && samePath(at(e), follow(step, at(x), x.n, e.n) || [])))) goAgain(now);
    changed();
    return true;
  }

  /** A secret that was typed was taken out again. true when it was part of the held change (nothing went out). */
  function secretCleared(path, step) {
    const h = holds.get(stepKey(step || null)) || (step === undefined ? [...holds.values()][0] : null);
    const typed = h && h.entries.filter((e) => hasPath(e.op) && samePath(follow(h.step, at(e), e.n) || [], innerPath(h.step, path)));
    if (!typed || !typed.length) return false;
    giveUp(typed, "");
    return true;
  }

  /** Sends the ops now, after what waits, and says whether they went through. */
  async function run(ops, o = {}) {
    // They belong to the steps, the running config and the moment of the press, whatever the answers before them bring.
    const before = flush();
    const entries = enter(ops, { ...o, immediate: true });
    await before;
    if (!entries) return false;
    await flush();
    return entries.every((e) => e.went);
  }

  /** Waits until nothing is queued or on its way. */
  async function quiet() {
    while (busy > 0 || pending.length || flying.length) await flush();
  }

  /**
   * Sends what waits, and answers whether the draft has every change now: none was refused, none waits for a secret, and no
   * YAML is kept beside it. A sentence that nobody was stopped for yet counts once: what it names can have been given up by
   * the very press that asks.
   */
  async function settle() {
    const before = losses;
    await again; // what it sends again is to be in the draft too
    await quiet();
    const unread = notes.filter((x) => !x.read);
    for (const x of unread) x.read = true;
    return losses === before && !unread.length && !refused.length && !holds.size && !texts.size;
  }

  /** The person took back the YAML of a step: what the draft has is what they want. */
  function dropYAML(step) {
    giveUp([...refused, ...[...texts.values()].map((t) => t.entry)].filter((e) => e.step === step && isYAMLOp(e.op)), "");
    changed();
  }

  /** "Apply again": the refused ops go out on top of the draft the page has now. A second press while it runs is the same one. */
  const reapply = () => (again ||= reapplyNow().finally(() => (again = null)));
  async function reapplyNow() {
    notes = notes.filter((x) => x.waits); // they were read
    draw();
    changed();
    await quiet(); // what is on its way was typed later, and may be about to wait too
    const reason = d.readonly();
    if (reason || d.offline()) {
      if (refused.length) refuse([], { text: reason ? d.say("readonly", { reason: becauseOf(reason) }) : d.say("notAnswering") });
      return !refused.length;
    }
    const before = losses;
    // A step's YAML was typed without the changes that waited then. It goes first, by itself, and they go on waiting: what
    // the draft says then shows which of them it changed (check).
    const yaml = refused.filter((e) => isYAMLOp(e.op));
    if (yaml.length && yaml.length < refused.length) {
      refused = refused.filter((e) => !yaml.includes(e));
      queue(yaml, true);
      await flush();
      if (yaml.some((e) => refused.includes(e))) return false; // it did not go out, and waits with the others
    }
    const entries = refused;
    refused = [];
    if (entries.length) {
      queue(entries, true);
      await flush();
    }
    return losses === before;
  }

  /**
   * The page is closing: what waits goes out now, with keepalive, so the browser does not cancel it with the page.
   * It does not wait for a request that is on its way: the page's script is gone before that one answers, and the
   * batch behind it would never be sent. No password is asked for: nobody is there to give it. It goes on the revision the page holds; when the request ahead of it changed
   * the draft, the program refuses this one as a revision conflict and nothing is half-written (the change is lost
   * with the page, as any change typed in the last moment is).
   */
  function leave() {
    // shortcut: a batch that waits behind the password dialog (retry) is lost when the tab closes: the page cannot ask a
    // question while it is closing, and sending it without the password would be refused again. Upgrade if a closing page should keep it.
    timers.clear(timer);
    timer = null;
    if (!pending.length) return chain;
    const entries = pending;
    pending = [];
    const sent = send(entries, { keepalive: true, leaving: true });
    chain = chain.then(() => sent);
    changed();
    return sent;
  }

  return {
    edit,
    change,
    leave,
    run,
    flush,
    settle,
    reapply,
    /** The page has taken a new running config: what waits for "Apply again" from before it is dropped, and the page says so. */
    rebased: sweep,
    secretCleared,
    dropHold,
    dropYAML,
    forget,
    prune,
    renumber,
    /** The settings of a step that wait for a secret, numbered as the steps are now. */
    heldPaths(step) {
      const h = holds.get(stepKey(step));
      return h ? pathsOf(h) : [];
    },
    /**
     * The changes of a step's settings (null: of the settings that are in no step) that are not in the draft (on their way,
     * queued, refused, held), in the order they were made and numbered as the steps are now: the page shows them in the
     * boxes again after it draws them.
     */
    unsent(step) {
      return resolveBatch(inOrder(unsent()).filter((e) => e.step === step && hasPath(e.op) && e.op.op !== "revert" && fresh(e)), d.view()).ops;
    },
    /**
     * The YAML of a step that was typed and is not in the draft, or null: { text, from (the text it was typed over), line,
     * message (what the program said of it), waits (it does not go out by itself: the person has to do something) }.
     */
    yamlOf(step) {
      const kept = texts.get(step);
      const e = kept ? kept.entry : inOrder(unsent()).findLast((x) => x.step === step && isYAMLOp(x.op) && fresh(x));
      return e ? { text: e.op.yaml, from: e.from, line: kept && kept.line, message: kept && kept.message, waits: !!kept || refused.includes(e) } : null;
    },
    /** What waits for "Apply again", each as { op, step (its id, or null) }. */
    get waiting() {
      return refused.map(({ op, step }) => ({ op, step }));
    },
    /** The ids of the steps that wait for a secret. */
    get heldSteps() {
      return [...holds.values()].map((h) => h.step).filter(Boolean);
    },
    /** Is over when the request that is on its way has its answer: a config that was read meanwhile may have its changes already. */
    answered: () => flight,
    /** The page dropped these itself, because the place they were typed for is not the same any more: they are named. changes: [{ op, step }] */
    dropped(changes) {
      if (changes.length) tell({ key: "placeChanged", what: names(changes) });
      changed();
    },
    get busy() {
      return busy;
    },
    get pending() {
      return pending.map((e) => e.op);
    },
    get queued() {
      return pending.length;
    },
    get refused() {
      return refused.map((e) => e.op);
    },
    get failure() {
      return failure;
    },
    get holding() {
      return holds.size > 0;
    },
    get held() {
      return heldEntries().map((e) => e.op);
    },
    /** True while a request is on its way or waiting: the page does not take a draft from elsewhere. A hold does not count. */
    get working() {
      return busy > 0 || pending.length > 0 || flying.length > 0;
    },
  };
}
