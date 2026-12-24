// What goes to the program, and when. No page and no document in here, so a test can run every rule.
//
// A change is one or more ops on the draft. The writer keeps the ops that wait, sends them one request at a time in the
// order they were made, and merges quick changes of one setting into one op. Each op that belongs to a step carries that
// step's id, and the step's number in the list is worked out again just before the request, so an op never lands on
// another step after a move, a delete or a draft that changed under the page.
//
// The rules, each with a test in web/test/opqueue.test.mjs:
//   order           ops are sent in the order they were made; a change to a setting is merged into an earlier change of
//                   the same setting only when no other kind of op was queued in between
//   the newest      each entry is numbered as it is made. An older change of a setting never goes out after a newer one: it
//                   leaves what waits for "Apply again" or for a secret, and a refused request's other changes, as soon as
//                   one was made
//   rows of a list  a change in a row goes out with the row's number as it is then: one that waits follows its row through the
//                   rows added, moved and deleted since (pathAfter), and goes with a deleted one; a change made in a list whose
//                   own rows wait for "Apply again" waits with them
//   a step's YAML   it has all of the step's settings, and is still not one of them typed again. What was typed is kept:
//                   the text of a YAML that the program cannot read, or that a newer change of the step has passed, goes out
//                   only when the person saves it (yamlOf); a change that waited while a newer YAML was saved goes on
//                   waiting, unless that YAML changed the same setting, or the address a secret goes to: then it is given
//                   up, and the page says which
//   one at a time   a request starts when the one before it has been answered; its answer's draft is the next request's rev
//   not answering   the program does not answer: nothing is dropped, the ops wait for "Apply again"
//   conflict (rev)  the draft changed elsewhere: the page takes the new draft, the refused ops wait for "Apply again"
//   busy            the program is applying: the same
//   readonly        the program cannot change its config: nothing is queued, the page says so; a batch it refuses so waits
//                   for "Apply again" with the sentence
//   the page breaks the request's own callbacks (onDraft, onWritten) run apart from the request: a drawing error after a
//                   write that went through is logged and never makes the write look failed
//   no index        a refusal that names no op is the whole request's: every change in it is kept for "Apply again"
//   refusal         an op the program refuses (op, outside_folder, reference) is shown under its setting, the typed text
//                   stays, and the other ops of the request go out again
//   running changed an entry remembers the running config's rev it was made under (d.base()); one made under another
//                   rev is never sent, sent again or released: it is dropped, and the page says which setting was not
//                   saved, once for the batch (flush, Apply again, a released hold, leave); what waits for "Apply again"
//                   is dropped as soon as the page takes the new running config (rebased), so the button is not left
//                   on screen for a change that will never be sent
//   password        a refusal "reference" or "exists" asks for the password (d.confirm): the same batch goes out once more
//                   with it; a wrong one asks again; "slow_down" refuses the batch (it waits for "Apply again"); no password
//                   is the refusal as it was; the password is a local of that one retry, in no entry and in no later
//                   request; a request of a page that is closing never asks
//   held            a change to where an object sends, while it keeps a secret, waits until the secret is entered again;
//                   a hold belongs to its step (heldPaths), survives a redraw of the editor and a move of the step, is
//                   dropped with its step (delete, revert, a draft that no longer has it) and with the running config it was
//                   made under, and stops no draft event. The secret never goes out without the change it was entered for;
//                   when that one is put back, what was held with it goes out

import { ApiError } from "./api.js";
import { becauseOf } from "./format.js";

export const FLUSH_MS = 400;

const pathKey = (p) => JSON.stringify(p);
const isValueOp = (op) => (op.op === "set" || op.op === "unset") && Array.isArray(op.path);
const isYAMLOp = (op) => op.op === "setStepYAML"; // all of a step's settings at once
/** Does the op add, move or delete a row of a list (not: change what is in one)? */
export const isRowOp = (op) => ["insertItem", "deleteItem", "moveItem"].includes(op.op);
/** Is the op not the same when it goes in twice? The others say what is to be there. */
const doubles = (op) => isRowOp(op) || op.op === "insertStep" || op.op === "moveStep";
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
 * step is gone is left out. Returns { ops, from (index in entries of each op), skipped }.
 */
export function resolveBatch(entries, view) {
  let order = view.steps.map((s) => s.id);
  let blind = false; // a revertStep may put steps anywhere: after one, the numbers the page gave are all there is
  const ops = [];
  const from = [];
  let skipped = 0;
  entries.forEach((e, n) => {
    let op = e.op;
    if (e.step && !blind && addressesStep(op)) {
      const i = placeOf(order, e.step, view);
      if (i < 0) {
        skipped++;
        return;
      }
      op = withPlace(op, i);
    }
    if (op.op === "moveStep") {
      const [x] = order.splice(clamp(op.from, 0, order.length - 1), 1);
      order.splice(clamp(op.to, 0, order.length), 0, x);
      op = { ...op, to: clamp(op.to, 0, Math.max(0, order.length - 1)) };
    } else if (op.op === "deleteStep") order.splice(op.index, 1);
    else if (op.op === "insertStep") order.splice(clamp(op.index, 0, order.length), 0, null);
    else if (op.op === "revertStep") blind = true;
    ops.push(op);
    from.push(n);
  });
  return { ops, from, skipped };
}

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
 *   describe(op, step)       the words for one change that was not saved because the running config changed ("Address in
 *                            step 2"; for a step op the step's title)
 *   view()                   the steps as the page has them (model.stepsView)
 *   offline(), readonly()    the program is not answering; the reason it cannot write ("" when it can)
 *   onDraft(draft)           the page takes this draft (null: none)
 *   reload()                 the page reads the config again
 *   onWritten(ops)           a request went through
 *   onChange()               busy, the notice or the held state changed
 *   fieldError(stepId, path, message, op)   a refused op's sentence, to show under its setting. op is the refused change:
 *                            its own setting is another one than path when the program names the setting at fault itself
 *                            (a switch refused for the file it would write to). Answers false when the page has no place
 *                            for the sentence (a step that was not added): it is then the notice
 *   yamlError(stepId, { line?, message }, op)   the program refused a step's YAML; op holds the text, and yamlOf keeps it
 *   hold(paths, on, stepId)  show or take away "Enter this again" on the settings of a held change (the page shows it
 *                            when it draws that step, from heldPaths)
 *   say(key, vars)           a sentence from labels.json (notAnswering, readonly, busy, saveFailed, stepGone, reference,
 *                            secretAgain, othersNotSaved, baseChanged, yamlChanged, yamlSecret, maybeSaved)
 *   revconflict()            { title, text } of the revision conflict notice
 *   onConflict()             after a revision conflict: the page draws the new draft (what was typed is shown again from unsent)
 *   demandable(paths, stepId)  the paths of a secret_needed answer that the page can demand again
 *   sentTo(path)             the paths of the settings that say where the secret at path goes; none for another setting
 *   log(err)                 a callback that threw (default console.error)
 *   refreshStatus()          asks the program for its status again
 *   timers { set, clear }    for a test
 */
export function createWriter(d) {
  const timers = d.timers || { set: (f, ms) => setTimeout(f, ms), clear: (t) => clearTimeout(t) };
  // [{ op, step, base, n (its number: a change made later has a higher one), at? (see follow), from? (the text a step's YAML was typed over),
  //    secretFor? (releaseHold), over? (a YAML that was saved changed its setting: it is given up), beside? (it goes out again
  //    beside a change that was refused: its write does not take the notice of that one away), lost? (the draft's rev it went out
  //    on when no answer came: it may be in the draft) }]
  let pending = [];
  let made = 0;
  const rowOps = []; // [{ n, step, op }]: every row that was added, moved or deleted, its list's path inside the step
  let chain = Promise.resolve(true);
  let timer = null;
  let busy = 0;
  let flying = []; // the entries of the request that is on its way: not in the draft until its answer is in
  let handed = []; // batches taken from the queue whose request has not begun: behind another request, about to start, or behind the password dialog
  let refused = []; // entries that did not go out and can go out again
  let failure = null; // { title?, text, base?, reapply }
  // step id ("" for none) -> { step, entries: Map(key -> entry), needed: Map(key -> the setting of a secret, as an entry), asks:
  // Set(the keys of the entries that cannot go out without the secret) }: changes of that step only, each under its place inside the step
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
  const changed = () => call(d.onChange);
  /** Whatever the notice is about, it offers "Apply again" while something waits for that: there is no other way to it, and Apply is off. */
  const setFailure = (f) => {
    failure = { ...f, reapply: refused.length > 0 };
    changed();
  };

  // ---------- Rows that were added, moved or deleted ----------

  /** The place of a change among the others: its number, or just after the last row op it followed. */
  const order = (e) => e.at || e.n;
  /** The place of a change inside its step as the rows are now: null when its row was deleted since. */
  const placeNow = (e) => rowOps.reduce((path, r) => (path && r.step === e.step && r.n > order(e) ? pathAfter(path, r.op) : path), innerPath(e.step, e.op.path));

  /** A change that stays behind has its row's number from before the row ops made since: it follows its row. false when that row was deleted. */
  function follow(e) {
    if (!hasPath(e.op)) return true;
    const was = innerPath(e.step, e.op.path);
    const path = placeNow(e);
    if (!path) return false;
    if (pathKey(path) !== pathKey(was)) {
      e.op = { ...e.op, path: [...e.op.path.slice(0, e.op.path.length - was.length), ...path] };
      e.at = rowOps.at(-1).n + 0.5;
    }
    return true;
  }

  /** What is held for a secret, and the secrets it needs, follow their rows. */
  function followHold(h) {
    const asks = [...h.asks].map((k) => h.entries.get(k));
    const moved = (map) => new Map([...map].filter(([, e]) => follow(e)).map(([k, e]) => [hasPath(e.op) ? keyOf(h.step, e.op.path) : k, e]));
    h.needed = moved(h.needed);
    h.entries = moved(h.entries);
    h.asks = new Set([...h.entries].filter(([, e]) => asks.includes(e)).map(([k]) => k));
  }

  /** Is the change made in a list whose own rows wait (for "Apply again")? Its row's number is from after them. */
  const behindRows = (e, wait = refused) => hasPath(e.op) && wait.some((r) => isRowOp(r.op) && r.step === e.step && innerPath(r.step, r.op.path).every((k, i) => k === innerPath(e.step, e.op.path)[i]));

  // ---------- Which change of a setting is the newest ----------

  const heldEntries = () => [...holds.values()].flatMap((h) => [...h.entries.values()]);

  /** Is `older` out of date because of `newer`: a later change of the same setting, or of the object it is in, or a later YAML of the step for its YAML? */
  function replaces(newer, older) {
    if (newer.n <= older.n || (newer.step || "") !== (older.step || "")) return false;
    if (isYAMLOp(newer.op) || isYAMLOp(older.op)) return isYAMLOp(newer.op) && isYAMLOp(older.op);
    if (!settles(newer.op) || !(isValueOp(older.op) || isRowOp(older.op))) return false;
    const at = placeNow(newer);
    const inside = placeNow(older);
    return !!at && !!inside && at.length <= inside.length && at.every((k, i) => k === inside[i]);
  }

  const outdated = (e, among = []) => e.over || (hasPath(e.op) && !placeNow(e)) || [...handed.flat(), ...pending, ...refused, ...heldEntries(), ...among].some((w) => replaces(w, e));
  /** Does a newer change of the step go out before this YAML could? Sent after it, the older text would take the change back. */
  const passed = (e) => isYAMLOp(e.op) && [...handed.flat(), ...pending].some((w) => w.n > e.n && w.step === e.step && hasPath(w.op));

  /** The entries that may still go out: none that a newer change replaces, and no secret without the change it was entered for. */
  function current(entries) {
    const there = entries.filter(follow);
    const left = there.filter((e) => !outdated(e, there));
    return left.filter((e) => !e.secretFor || e.secretFor.every((x) => left.includes(x)));
  }

  /**
   * What waits, for "Apply again" (with these entries added) or for a secret, without what a newer change replaces: the
   * notice goes with the last that waits for "Apply again". A YAML that was passed is kept as a text.
   */
  function keepRefused(entries = []) {
    // An entry is in refused at most once (by identity): Apply again would send it twice.
    const had = refused.length;
    const all = current(refused.concat(entries.filter((e) => !refused.includes(e)))).sort((a, b) => order(a) - order(b));
    refused = all.filter((e) => !passed(e));
    for (const e of all) if (passed(e)) texts.set(e.step, { entry: e });
    for (const [step, t] of texts) if (outdated(t.entry)) texts.delete(step);
    for (const h of [...holds.values()]) {
      const missing = h.needed.size;
      followHold(h);
      for (const [k, e] of h.entries) if (outdated(e)) h.entries.delete(k);
      if ([...h.asks].some((k) => h.entries.has(k))) {
        if (h.needed.size < missing && complete(h)) releaseHold(h); // the row whose secret was missing is deleted
        continue;
      }
      // What needed the secret is put back: the secret has nothing to go with, and the other changes need none.
      const rest = [...h.entries].filter(([k]) => !h.needed.has(k)).map(([, e]) => e);
      drop(h);
      if (rest.length) {
        pending.push(...rest);
        if (!timer) timer = timers.set(flush, 0);
      }
    }
    if (had && !refused.length && failure && failure.reapply) failure = null;
  }

  function queue(entries, immediate) {
    for (const e of entries) {
      if (isValueOp(e.op)) {
        const key = pathKey(e.op.path) + "|" + (e.step || "");
        // A change to a setting replaces the earlier one only when nothing else was queued after it.
        let last = -1;
        for (let i = pending.length - 1; i >= 0; i--) {
          if (isValueOp(pending[i].op) && pathKey(pending[i].op.path) + "|" + (pending[i].step || "") === key) {
            last = i;
            break;
          }
        }
        if (last >= 0 && pending.slice(last + 1).every((p) => isValueOp(p.op))) pending.splice(last, 1);
      }
      pending.push(e);
    }
    keepRefused();
    timers.clear(timer);
    timer = timers.set(flush, immediate ? 0 : FLUSH_MS);
    changed();
  }

  // The running config's rev an entry was made under; undefined when the page does not tell (a test).
  const fresh = (e) => !d.base || e.base === d.base();

  // base: the running rev the form the person typed into was drawn from, when the page keeps a form that is older than its config.
  function entriesFor(ops, step, base = d.base ? d.base() : undefined) {
    const entries = ops.map((op) => ({ op, step: step && addressesStep(op) ? step : null, base, n: ++made }));
    for (const e of entries) if (isRowOp(e.op)) rowOps.push({ n: e.n, step: e.step, op: { ...e.op, path: innerPath(e.step, e.op.path) } });
    return entries;
  }

  /** The sentence `key` with the names of changes, for ones that are given up: nothing of them is sent. */
  function lostWords(key, entries) {
    const what = [...new Set(entries.map((e) => String(call(d.describe, e.op, e.step) || "")).filter(Boolean))];
    return d.say(key, { what: what.join(", ") });
  }
  /** ... because they were made under another running config. */
  const staleWords = (entries) => lostWords("baseChanged", entries);

  /** Puts ops in the queue. false when they cannot be sent now: the program cannot write, or does not answer. o.from: the text a step's YAML was typed over. */
  function edit(ops, o = {}) {
    const reason = d.readonly();
    if (reason) {
      setFailure({ text: d.say("readonly", { reason: becauseOf(reason) }) });
      return false;
    }
    const entries = entriesFor(ops, o.step, o.base);
    if (o.from !== undefined) for (const e of entries) e.from = o.from;
    if (d.offline()) {
      refuse(entries, { text: d.say("notAnswering") });
      return false;
    }
    queue(entries, !!o.immediate);
    return true;
  }

  function refuse(entries, f) {
    keepRefused(entries);
    const kept = (e) => refused.includes(e) || (texts.get(e.step) || {}).entry === e;
    // Every one of them was typed over since: what is newer goes out by itself, and there is nothing to say.
    if (entries.some(kept)) setFailure(f);
    else changed();
  }

  /** Changes that were dropped (a step that is gone, a running config that changed). Refused changes still wait: their notice keeps Apply again and says both. */
  // keep: a notice that is on screen belongs to this batch (a request that failed): the sentence is added to it. Else it replaces it.
  function noteGone(gone, keep = refused.length > 0) {
    // The refusal's own words are kept apart, so a second batch that is gone does not say it twice.
    const base = failure && (failure.base !== undefined ? failure.base : failure.text);
    if (keep && base) setFailure({ ...failure, base, text: base + " " + gone });
    else setFailure({ text: gone });
  }

  /**
   * What waits for "Apply again", or for a secret, and was made under another running config will never be sent: it is
   * dropped now, and the page says which setting was not saved. A button left on screen would promise what the page will
   * not do, and a secret asked for a change that is not sent would be saved without it. A step's kept YAML goes too: the
   * step with its id can be another one now.
   */
  function sweep() {
    const stale = refused.filter((e) => !fresh(e));
    refused = refused.filter(fresh);
    for (const [step, t] of texts) {
      if (fresh(t.entry)) continue;
      stale.push(t.entry);
      texts.delete(step);
    }
    for (const h of [...holds.values()]) {
      const waiting = [...h.entries.values()];
      if (waiting.every(fresh)) continue;
      stale.push(...waiting);
      drop(h);
    }
    if (!stale.length) return false;
    noteGone(staleWords(stale), refused.length > 0);
    return true;
  }

  /** o.keepalive: the request may outlive the page (the tab is hidden: it may be closed next, or shown again). */
  function flush(o) {
    timers.clear(timer);
    timer = null;
    if (!pending.length) return chain.then(() => true);
    const entries = pending;
    pending = [];
    // The batch is neither waiting nor on its way until its turn comes: it still counts as work, or the page would
    // be told in this moment that nothing of it is unsent.
    handed.push(entries);
    chain = chain.then(() => {
      handed = handed.filter((b) => b !== entries);
      return post(entries, o);
    });
    changed();
    return chain;
  }

  /** No answer came to these, and the draft is another one now: they may be in it, and a step or a row would be there twice. With them, the changes in the rows. */
  function maybeSaved(entries) {
    const twice = entries.filter((e) => fresh(e) && e.lost !== undefined && e.lost !== d.rev() && doubles(e.op));
    return entries.filter((e) => fresh(e) && (twice.includes(e) || behindRows(e, twice)));
  }

  // Never rejects: a request that went wrong is a notice, not a chain that stays broken.
  // password: for this one request only, from a retry (below). ask: the question that retry answers.
  async function post(batch, o, password, ask) {
    const behind = batch.filter((e) => !e.over && behindRows(e));
    if (behind.length) {
      refuse(behind, failure || { text: d.say("othersNotSaved") });
      const rest = batch.filter((e) => !behind.includes(e));
      if (rest.length) await post(rest, o, password, ask);
      return false;
    }
    const sent = batch.filter((e) => !e.over);
    if (d.offline()) {
      refuse(sent, { text: d.say("notAnswering") });
      return false;
    }
    // An entry made under another running config is never sent: the step ids and numbers it holds may name another step.
    const stale = sent.filter((e) => !fresh(e));
    const rev = d.rev();
    const unsure = maybeSaved(sent);
    const entries = sent.filter((e) => fresh(e) && !unsure.includes(e));
    const { ops, from, skipped } = resolveBatch(entries, d.view());
    const dropped = [stale.length ? staleWords(stale) : "", unsure.length ? lostWords("maybeSaved", unsure) : "", skipped ? lostWords("stepGone", entries.filter((_, i) => !from.includes(i))) : ""].filter(Boolean).join(" ");
    if (!ops.length) {
      // Nothing is left to send: what the caller wanted done was not done.
      if (dropped) noteGone(dropped);
      return !dropped;
    }
    busy++;
    flying = entries;
    changed();
    // The request counts as running until its answer is in, and no longer while the page draws what the answer says: a
    // form drawn while a request counts would be drawn switched off, and stay so.
    let open = true;
    const done = () => {
      if (!open) return;
      open = false;
      busy--;
      flying = [];
      changed();
    };
    let answer;
    try {
      const opts = { ...(o && o.keepalive ? { keepalive: true } : {}), ...(password ? { password } : {}) };
      answer = await d.api(rev, ops, Object.keys(opts).length ? opts : undefined);
    } catch (err) {
      done();
      if (err && err.unreachable) for (const e of entries) e.lost ??= rev;
      let went = false;
      try {
        // A retry with the password that went through is this batch's answer.
        went = (await onError(err, entries, ops, from, o, ask)) === true;
      } catch (inner) {
        refuse(entries, { text: inner && inner.message ? inner.message : d.say("saveFailed") });
      }
      // What was left out of this batch is said however the request ended.
      if (dropped) noteGone(dropped, true);
      return went;
    } finally {
      done();
    }
    for (const e of refused) if (e.lost === rev) delete e.lost; // the draft was still the one it went out on: it is not in it
    // The write went through. What the page does with the answer is its own business: a drawing error is logged, and
    // never makes a write that the program applied look failed (the person would apply it again).
    const waited = waitingUnder(entries).map((e) => [e, inDraft(e)]);
    call(d.onDraft, answer ? answer.draft : null);
    call(prune, true);
    const lost = giveUp(waited);
    call(d.onWritten, ops);
    if (dropped || lost) noteGone([dropped, lost].filter(Boolean).join(" "));
    else if (!refused.length && !entries.some((e) => e.beside)) failure = null; // changes that did not go out are still waiting: their notice stays
    changed();
    return true;
  }

  // ---------- A step's YAML that was saved, and the changes of the step that waited meanwhile ----------

  /** The changes that waited when the YAML among these entries was typed: they are not in its text. */
  function waitingUnder(entries) {
    const yaml = entries.filter((e) => isYAMLOp(e.op) && e.step);
    return yaml.length ? [...handed.flat(), ...pending, ...refused, ...heldEntries()].filter((e) => hasPath(e.op) && yaml.some((y) => y.step === e.step && y.n > e.n)) : [];
  }

  /** What the draft says of the setting of a change, as text: whether the object it is in is there, its value, and where a secret goes. */
  function inDraft(e) {
    const file = (d.view().steps[indexOf(e.step)] || {}).file;
    const read = (path) => path.reduce((at, k) => (at == null ? at : at[k]), file) ?? null;
    const rel = innerPath(e.step, e.op.path);
    return JSON.stringify([read(rel.slice(0, -1)) != null, read(rel), ...(call(d.sentTo, e.op.path) || []).map((p) => read(innerPath(e.step, p)))]);
  }

  /**
   * waited: [entry, what the draft said of its setting before]. Where the draft says something else now, the YAML has the
   * newer word: the change is given up. Answers the sentence that names them ("" for none); one that the draft now holds
   * just as it was typed is not lost.
   */
  function giveUp(waited) {
    const over = waited.filter(([e, was]) => inDraft(e) !== was).map(([e]) => e);
    if (!over.length) return "";
    for (const e of over) e.over = true;
    pending = pending.filter((e) => !e.over);
    keepRefused();
    const lost = over.filter((e) => e.op.op !== "set" || inDraft(e) !== JSON.stringify([true, e.op.value]));
    return lost.length ? lostWords("yamlChanged", lost) : "";
  }

  /**
   * Asks for the password and sends the batch once more with it. Answers whether it went through, or null when the
   * person gave none (the refusal then stands as it was). wrong: the program's words for a password it refused.
   */
  async function retry(entries, o, q, wrong) {
    // While the dialog is open the batch is still work that is on its way: its changes stay in their boxes, and the page
    // takes no draft from elsewhere under them.
    handed.push(entries);
    changed();
    let password;
    try {
      password = await callAsync(d.confirm, { code: q.code, message: q.message, step: q.bad ? q.bad.step : null, path: q.path, wrong });
    } finally {
      handed = handed.filter((b) => b !== entries);
    }
    if (typeof password !== "string" || !password) return null;
    return post(entries, o, password, q);
  }

  /** An op the program refuses, shown under its setting; the other changes of the request go out again. */
  function refusal(text, entries, bad, path) {
    // A step's YAML has one box for all of its settings: the text is kept there, with the sentence under it.
    if (isYAMLOp(bad.op) && bad.step) {
      badYAML(entries, bad, { message: text });
      return;
    }
    let said = "";
    // A value that was typed over since is not in its box any more: nothing is said about it.
    if (!outdated(bad)) {
      const place = path && { ...bad, op: { ...bad.op, path } };
      follow(bad);
      if (!path || !follow(place) || call(d.fieldError, bad.step, place.op.path, text, bad.op) === false) setFailure({ text: (said = text) });
    }
    sendRest(entries, bad, said);
  }

  /** A step's YAML the program refuses: the text is kept, with what the program says of it, and the other changes of the request go out again. */
  function badYAML(entries, bad, said) {
    if (!outdated(bad)) {
      texts.set(bad.step, { entry: bad, ...said });
      call(d.yamlError, bad.step, said, bad.op);
    }
    sendRest(entries, bad);
  }

  /** said: the notice that says why the bad one was refused, "" when that is said elsewhere. It stays. */
  function sendRest(entries, bad, said = "") {
    // The other changes of the request are not at fault: the ones that stand alone go out again.
    const rest = current(entries.filter((e) => e !== bad));
    if (rest.length && rest.every((e) => isValueOp(e.op))) {
      for (const e of rest) e.beside = !!said;
      queue(rest, true);
    } else if (rest.length) refuse(rest, { text: [said, d.say("othersNotSaved")].filter(Boolean).join(" ") });
    else changed();
  }

  // The setting a refusal is about: for "exists" the program names it (a database switched on or a step inserted is refused for its file name, not for the op that carries it).
  const pathOf = (err, op) => (err.code === "exists" && Array.isArray(err.path) ? err.path : op && op.path);

  async function onError(err, entries, ops, from, o, asked) {
    if (!(err instanceof ApiError)) {
      refuse(entries, { text: err && err.message ? err.message : d.say("saveFailed") });
      return;
    }
    // A refusal that names no op is the whole request's.
    const named = typeof err.index === "number";
    const at = Math.min(Math.max(err.index || 0, 0), ops.length - 1);
    const bad = entries[from[at]];
    // The program wants the password for this: ask once, and send the same batch again with it. A page that is closing
    // cannot ask. A refusal of the second request is handled like a first one, except a wrong password, which asks again.
    const asking = !asked && d.confirm && !(o && o.leaving) && (err.code === "reference" || err.code === "exists");
    if (asking || (asked && err.code === "password")) {
      const q = asking ? { code: err.code, message: err.code === "reference" ? d.say("reference") : err.message, bad: named ? bad : null, path: named ? pathOf(err, ops[at]) : undefined } : asked;
      const went = await retry(entries, o, q, asking ? "" : err.message || "");
      if (went !== null) return went;
      // No password: the refusal as it was, with the program's sentence.
      if (q.bad) refusal(q.message, entries, q.bad, q.path);
      else refuse(entries, { text: q.message || d.say("saveFailed") });
      return;
    }
    if (!named && ["op", "outside_folder", "reference", "yaml", "exists"].includes(err.code)) {
      refuse(entries, { text: err.code === "reference" ? d.say("reference") : err.message || d.say("saveFailed") });
      return;
    }
    switch (err.code) {
      case "rev": {
        // The draft changed under the page. Take the new one; what was typed stays in its box and goes out again with "Apply again".
        if (err.draft !== undefined) call(d.onDraft, err.draft);
        // With no draft the next request goes on the running config's rev, and the draft that is gone may be the running config now.
        if (!err.draft) await callAsync(d.reload);
        const unsure = maybeSaved(entries);
        refuse(entries.filter((e) => !unsure.includes(e)), d.revconflict());
        if (unsure.length) noteGone(lostWords("maybeSaved", unsure));
        call(prune);
        // The reload may have brought another running config: what was made under the old one does not wait for Apply again.
        sweep();
        call(d.onConflict);
        return;
      }
      case "busy":
        refuse(entries, { text: err.message || d.say("busy") });
        return;
      case "op":
      case "outside_folder":
      case "reference":
      case "exists":
        refusal(err.code === "reference" ? d.say("reference") : err.message, entries, bad, pathOf(err, ops[at]));
        return;
      case "yaml":
        if (bad && bad.step) badYAML(entries, bad, { line: err.line, message: err.message });
        else setFailure({ text: err.message });
        return;
      case "secret_needed": {
        if (named && bad && bad.step && isYAMLOp(bad.op)) {
          // The secret is entered where the address was changed: in the text. No box of the form waits for it.
          const asked = (err.paths || []).map((path) => ({ op: { op: "set", path }, step: bad.step }));
          badYAML(entries, bad, { message: lostWords("yamlSecret", asked) });
          return;
        }
        const step = (named && bad && bad.step) || (entries.find((e) => e.step) || {}).step || null;
        const known = call(d.demandable, err.paths || [], step) || [];
        if (!known.length) {
          noteGone(lostWords("secretAgain", entries));
          return;
        }
        startHold(entries, known, step, named ? bad : null);
        return;
      }
      case "readonly":
        // The batch is not lost: it waits for "Apply again", which is refused again for as long as the program cannot write.
        refuse(entries, { text: d.say("readonly", { reason: becauseOf(err.reason) }) });
        await callAsync(d.refreshStatus);
        return;
      default:
        refuse(entries, { text: err.unreachable ? d.say("notAnswering") : err.message });
    }
  }

  // ---------- A change that waits for a secret ----------

  const stepKey = (step) => step || "";
  /** The place of a setting inside its step (without "Steps", n), so the hold survives a move of the step. */
  const innerPath = (step, p) => (step && p[0] === "Steps" && typeof p[1] === "number" ? p.slice(2) : p);
  const keyOf = (step, p) => pathKey(innerPath(step, p));

  function indexOf(id) {
    const v = d.view();
    const i = v.steps.findIndex((s) => s.id === id);
    if (i >= 0) return i;
    const r = v.byRunningId && v.byRunningId[id];
    return r ? v.steps.findIndex((s) => s.id === r.id) : -1;
  }

  /** The paths a hold asks for, numbered as the steps are now. */
  function pathsOf(h) {
    const out = [];
    for (const { op } of h.needed.values()) {
      const inner = innerPath(h.step, op.path);
      if (!h.step) out.push(inner);
      else {
        const i = indexOf(h.step);
        if (i >= 0) out.push(["Steps", i, ...inner]);
      }
    }
    return out;
  }

  /** asking: the entry that cannot go out without the secret (without it: all of them). */
  function startHold(entries, paths, step, asking) {
    const id = step || (entries.find((e) => e.step) || {}).step || null;
    const since = Math.max(...entries.map(order)); // the paths have the rows as they are after all of these
    // What is not this step's needs no secret of it, and would be dropped with the step: it is not held. Nor are the rows
    // of a list: what is typed in the list next would go out before them.
    const own = entries.filter((e) => e.step === id && !isRowOp(e.op));
    const others = entries.filter((e) => !own.includes(e));
    if (others.length) sendRest(others);
    const waiting = current(own);
    if (asking && !waiting.includes(asking)) {
      // It was typed over since: the newer change is asked about by itself, and the others go out again.
      if (waiting.length) queue(waiting, true);
      return;
    }
    if (!waiting.length) return;
    let h = holds.get(stepKey(id));
    if (!h) {
      h = { step: id, entries: new Map(), needed: new Map(), asks: new Set() };
      holds.set(stepKey(id), h);
    }
    waiting.forEach((e, i) => {
      const key = e.op.path ? keyOf(id, e.op.path) : "op" + i;
      h.entries.set(key, e);
      if (!asking || e === asking) h.asks.add(key);
    });
    for (const path of paths) h.needed.set(keyOf(id, path), { op: { op: "set", path }, step: id, n: since });
    keepRefused();
    call(d.hold, pathsOf(h), true, id);
    changed();
  }

  function drop(h) {
    if (!holds.has(stepKey(h.step))) return;
    const shown = pathsOf(h);
    holds.delete(stepKey(h.step));
    call(d.hold, shown, false, h.step);
    changed();
  }

  /** No box of the page can take the secret a step's held change needs: the change is given up, and named. */
  function dropHold(step) {
    const h = holds.get(stepKey(step));
    if (!h) return;
    drop(h);
    noteGone(lostWords("secretAgain", [...h.entries.values()]));
  }

  /** Nothing that waits for a step goes out any more. */
  function forget(step) {
    const h = holds.get(stepKey(step));
    if (h) drop(h);
    const had = refused.length;
    refused = refused.filter((e) => e.step !== step);
    texts.delete(step);
    if (had && !refused.length && failure && failure.reapply) failure = null;
    changed();
  }

  /** A step that is gone from the draft has nothing to wait for: what waited for it is given up, and named. own: the person took it out here, so nothing is said. */
  function prune(own) {
    const gone = [...refused, ...[...texts.values()].map((t) => t.entry), ...heldEntries()].filter((e) => e.step && indexOf(e.step) < 0);
    for (const id of new Set(gone.map((e) => e.step))) forget(id);
    if (gone.length && !own) noteGone(lostWords("stepGone", gone));
  }

  /** The program was started again and numbered the steps of the same draft anew: what the page still has for a step goes with it. to(id): its id now. */
  function renumber(to) {
    const needed = [...holds.values()].flatMap((h) => [...h.needed.values()]);
    for (const e of new Set([...flying, ...handed.flat(), ...pending, ...refused, ...[...texts.values()].map((t) => t.entry), ...heldEntries(), ...needed, ...rowOps])) if (e.step) e.step = to(e.step);
    for (const map of [texts, holds]) {
      const all = [...map];
      map.clear();
      for (const [id, x] of all) {
        if (x.step) x.step = to(x.step);
        map.set(id && to(id), x);
      }
    }
  }

  /** Is every secret there that the held change needs? */
  const complete = (h) => [...h.needed.keys()].every((k) => h.entries.has(k));

  /** All of a held change goes, or none of it: a secret entered for a new address is never saved beside the old one. */
  function releaseHold(h) {
    const entries = [...h.entries.values()].sort((a, b) => order(a) - order(b));
    drop(h);
    if (!entries.every(fresh)) {
      noteGone(staleWords(entries));
      return;
    }
    const secrets = [...h.needed.keys()].map((k) => h.entries.get(k));
    for (const e of secrets) e.secretFor = entries.filter((x) => !secrets.includes(x));
    queue(entries, true);
  }

  /**
   * A change to one setting. f: { path, sendsto, moved (the address is not what it was), stored (paths of the secrets
   * and references of its object that are kept and not entered now), secret (this is a secret entered again) }.
   */
  function change(ops, o = {}) {
    // Nothing to send is nothing to hold: a secret with no ops is a secret not filled.
    if (!ops.length) return true;
    const f = o.field || {};
    const step = o.step || null;
    const h = holds.get(stepKey(step));
    if (h && (o.secret || (f.sendsto && f.moved))) {
      // A secret entered again joins the held change; a new change to the address replaces the held one.
      const key = keyOf(step, f.path || []);
      h.entries.set(key, entriesFor(ops, step, o.base)[0]);
      if (!o.secret) h.asks.add(key);
      keepRefused();
      if (o.secret && complete(h)) releaseHold(h);
      changed();
      return true;
    }
    if (!h && f.sendsto && f.moved && f.stored && f.stored.length) {
      if (d.readonly() || d.offline()) return edit(ops, { step, base: o.base });
      startHold(entriesFor(ops, step, o.base), f.stored, step);
      return true;
    }
    return edit(ops, { step, base: o.base });
  }

  /** A secret that was typed was taken out again. true when it was part of the held change (nothing went out). */
  function secretCleared(path, step) {
    const h = holds.get(stepKey(step || null)) || (step === undefined ? [...holds.values()][0] : null);
    return h ? h.entries.delete(keyOf(h.step, path)) : false;
  }

  /** Sends the ops now, after what waits, and says whether they went through. */
  async function run(ops, o = {}) {
    await flush();
    if (!edit(ops, { ...o, immediate: true })) return false;
    return flush();
  }

  /** Sends what waits, and answers whether the draft has every change now: none was refused, none waits for a secret, and no YAML is kept beside it. */
  async function settle() {
    let went = true;
    while (busy > 0 || pending.length || handed.length) went = (await (pending.length ? flush() : chain)) && went;
    return went && !refused.length && !holds.size && !texts.size;
  }

  /** The person took back the YAML of a step: what the draft has is what they want. */
  function dropYAML(step) {
    texts.delete(step);
    const had = refused.length;
    refused = refused.filter((e) => e.step !== step || !isYAMLOp(e.op));
    if (had && !refused.length && failure && failure.reapply) failure = null;
    changed();
  }

  /** "Apply again": the refused ops go out on top of the draft the page has now. */
  async function reapply() {
    let entries = refused;
    refused = [];
    failure = null;
    changed();
    if (!entries.length) return true;
    const reason = d.readonly();
    if (reason || d.offline()) {
      refuse(entries, reason ? { text: d.say("readonly", { reason: becauseOf(reason) }) } : { text: d.say("notAnswering") });
      return false;
    }
    // A step's YAML was typed without the changes that waited then. It goes first, by itself, and they go on waiting: what
    // the draft says then shows which of them it changed (giveUp).
    const yaml = entries.filter((e) => isYAMLOp(e.op));
    let went = true;
    if (yaml.length && yaml.length < entries.length) {
      refused = entries.filter((e) => !yaml.includes(e));
      queue(yaml, true);
      went = await flush();
      if (yaml.some((e) => refused.includes(e))) return false; // it did not go out, and waits with the others
      entries = refused;
      refused = [];
      if (!entries.length) return went;
    }
    const said = failure; // what was given up is still said when the others have gone out
    queue(entries, true);
    went = (await flush()) && went;
    if (said && !failure) setFailure({ text: said.text });
    return went;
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
    const sent = post(entries, { keepalive: true, leaving: true });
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
      const entries = [...flying, ...handed.flat(), ...pending, ...refused, ...heldEntries()].filter((e) => e.step === step && hasPath(e.op) && e.op.op !== "revert" && fresh(e));
      return resolveBatch(entries.sort((a, b) => order(a) - order(b)), d.view()).ops;
    },
    /**
     * The YAML of a step that was typed and is not in the draft, or null: { text, from (the text it was typed over), line,
     * message (what the program said of it), waits (it does not go out by itself: the person has to do something) }.
     */
    yamlOf(step) {
      const kept = texts.get(step);
      const e = kept ? kept.entry : [...flying, ...handed.flat(), ...pending, ...refused, ...heldEntries()].findLast((x) => x.step === step && isYAMLOp(x.op) && fresh(x));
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
    clearFailure() {
      failure = null;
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
      return busy > 0 || pending.length > 0 || handed.length > 0;
    },
  };
}
