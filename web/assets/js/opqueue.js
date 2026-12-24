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
//                   leaves what waits for "Apply again", and a refused request's other changes, as soon as one was made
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
//                   made under, and stops no draft event. The secret never goes out without the change it was entered for

import { ApiError } from "./api.js";
import { becauseOf } from "./format.js";

export const FLUSH_MS = 400;

const pathKey = (p) => JSON.stringify(p);
const isValueOp = (op) => (op.op === "set" || op.op === "unset") && Array.isArray(op.path);
const isYAMLOp = (op) => op.op === "setStepYAML"; // all of a step's settings at once
// The ops that say what a setting is from now on, whatever was asked for before.
const settles = (op) => isValueOp(op) || isYAMLOp(op) || (op.op === "revert" && Array.isArray(op.path));
const isStepPath = (op) => Array.isArray(op.path) && op.path[0] === "Steps" && typeof op.path[1] === "number";
const clamp = (n, lo, hi) => Math.max(lo, Math.min(hi, n));

/** Does the op address a step by its number in the list? Then it carries the step's id. */
export function addressesStep(op) {
  return isStepPath(op) || op.op === "moveStep" || op.op === "deleteStep" || op.op === "setStepYAML";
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
 *                            (a switch refused for the file it would write to)
 *   yamlError(stepId, { line, message }, op)   the program could not read a step's YAML; op holds the text
 *   hold(paths, on, stepId)  show or take away "Enter this again" on the settings of a held change (the page shows it
 *                            when it draws that step, from heldPaths)
 *   say(key, vars)           a sentence from labels.json (notAnswering, readonly, busy, saveFailed, stepGone, reference,
 *                            secretAgain, othersNotSaved, baseChanged)
 *   revconflict()            { title, text } of the revision conflict notice
 *   onConflict()             after a revision conflict: the page draws the new draft (what was typed is shown again from unsent)
 *   demandable(paths, stepId)  the paths of a secret_needed answer that the page can demand again
 *   log(err)                 a callback that threw (default console.error)
 *   refreshStatus()          asks the program for its status again
 *   timers { set, clear }    for a test
 */
export function createWriter(d) {
  const timers = d.timers || { set: (f, ms) => setTimeout(f, ms), clear: (t) => clearTimeout(t) };
  let pending = []; // [{ op, step, base, n (its number: a change made later has a higher one), secretFor? (releaseHold) }]
  let made = 0;
  let chain = Promise.resolve(true);
  let timer = null;
  let busy = 0;
  let flying = []; // the entries of the request that is on its way: not in the draft until its answer is in
  let handed = []; // batches taken from the queue whose request has not begun: behind another request, about to start, or behind the password dialog
  let refused = []; // entries that did not go out and can go out again
  let failure = null; // { title?, text, reapply? }
  const holds = new Map(); // step id ("" for none) -> { step, entries: Map(key -> entry), needed: Map(key -> path inside the step) }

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
  const setFailure = (f) => {
    failure = f;
    changed();
  };

  // ---------- Which change of a setting is the newest ----------

  const heldEntries = () => [...holds.values()].flatMap((h) => [...h.entries.values()]);

  /** Is `older` out of date because of `newer`: a later change of the same setting, or of the object it is in? A step's YAML has all of its settings, so it and a change of the step replace each other. */
  function replaces(newer, older) {
    if (newer.n <= older.n || (newer.step || "") !== (older.step || "") || !settles(newer.op)) return false;
    if (isYAMLOp(newer.op) || isYAMLOp(older.op)) return isYAMLOp(older.op) || isValueOp(older.op);
    if (!isValueOp(older.op)) return false;
    const at = innerPath(newer.step, newer.op.path);
    const inside = innerPath(older.step, older.op.path);
    return at.length <= inside.length && at.every((k, i) => k === inside[i]);
  }

  const outdated = (e, among = []) => [...handed.flat(), ...pending, ...refused, ...heldEntries(), ...among].some((w) => replaces(w, e));

  /** The entries that may still go out: none that a newer change replaces, and no secret without the change it was entered for. */
  function current(entries) {
    const left = entries.filter((e) => !outdated(e, entries));
    return left.filter((e) => !e.secretFor || e.secretFor.every((x) => left.includes(x)));
  }

  /** What waits for "Apply again", with these entries added: the notice goes with the last of them. */
  function keepRefused(entries = []) {
    // An entry is in refused at most once (by identity): Apply again would send it twice.
    const had = refused.length;
    refused = current(refused.concat(entries.filter((e) => !refused.includes(e)))).sort((a, b) => a.n - b.n);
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
    return ops.map((op) => ({ op, step: step && addressesStep(op) ? step : null, base, n: ++made }));
  }

  /** The words for entries that were made under another running config: nothing of them is sent. */
  function staleWords(entries) {
    const what = [...new Set(entries.map((e) => String(call(d.describe, e.op, e.step) || "")).filter(Boolean))];
    return d.say("baseChanged", { what: what.join(", ") });
  }

  /** Puts ops in the queue. false when they cannot be sent now: the program cannot write, or does not answer. */
  function edit(ops, o = {}) {
    const entries = entriesFor(ops, o.step, o.base);
    const reason = d.readonly();
    if (reason) {
      setFailure({ text: d.say("readonly", { reason: becauseOf(reason) }) });
      return false;
    }
    if (d.offline()) {
      refuse(entries, { text: d.say("notAnswering") });
      return false;
    }
    queue(entries, !!o.immediate);
    return true;
  }

  function refuse(entries, f) {
    keepRefused(entries);
    // Every one of them was typed over since: what is newer goes out by itself, and there is nothing to apply again.
    if (entries.some((e) => refused.includes(e))) setFailure({ ...f, reapply: true });
    else changed();
  }

  /** Changes that were dropped (a step that is gone, a running config that changed). Refused changes still wait: their notice keeps Apply again and says both. */
  // keep: a notice that is on screen belongs to this batch (a request that failed): the sentence is added to it. Else it replaces it.
  function noteGone(gone, keep = refused.length > 0) {
    // The refusal's own words are kept apart, so a second batch that is gone does not say it twice.
    const base = failure && (failure.base !== undefined ? failure.base : failure.text);
    if (keep && base) setFailure({ ...failure, base, text: base + " " + gone, reapply: refused.length > 0 ? true : failure.reapply });
    else setFailure({ text: gone });
  }

  /**
   * What waits for "Apply again", or for a secret, and was made under another running config will never be sent: it is
   * dropped now, and the page says which setting was not saved. A button left on screen would promise what the page will
   * not do, and a secret asked for a change that is not sent would be saved without it.
   */
  function sweep() {
    const stale = refused.filter((e) => !fresh(e));
    refused = refused.filter(fresh);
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

  /** o.keepalive: the request may outlive the page (the person is leaving). */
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

  // Never rejects: a request that went wrong is a notice, not a chain that stays broken.
  // password: for this one request only, from a retry (below). ask: the question that retry answers.
  async function post(sent, o, password, ask) {
    if (d.offline()) {
      refuse(sent, { text: d.say("notAnswering") });
      return false;
    }
    // An entry made under another running config is never sent: the step ids and numbers it holds may name another step.
    const stale = sent.filter((e) => !fresh(e));
    const entries = stale.length ? sent.filter(fresh) : sent;
    const { ops, from, skipped } = resolveBatch(entries, d.view());
    const dropped = [stale.length ? staleWords(stale) : "", skipped ? d.say("stepGone", { n: skipped }) : ""].filter(Boolean).join(" ");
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
      answer = await d.api(d.rev(), ops, Object.keys(opts).length ? opts : undefined);
    } catch (err) {
      done();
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
    // The write went through. What the page does with the answer is its own business: a drawing error is logged, and
    // never makes a write that the program applied look failed (the person would apply it again).
    call(d.onDraft, answer ? answer.draft : null);
    call(prune);
    call(d.onWritten, ops);
    if (dropped) noteGone(dropped);
    else if (!refused.length) failure = null; // changes that did not go out are still waiting: their notice stays
    changed();
    return true;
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
    // A value that was typed over since is not in its box any more: nothing is said about it.
    if (!outdated(bad)) {
      if (path) call(d.fieldError, bad.step, path, text, bad.op);
      else setFailure({ text });
    }
    // The other changes of the request are not at fault: the ones that stand alone go out again.
    const rest = current(entries.filter((e) => e !== bad));
    if (rest.length && rest.every((e) => isValueOp(e.op))) queue(rest, true);
    else if (rest.length) refuse(rest, { text: d.say("othersNotSaved") });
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
    const asking = !asked && d.confirm && !(o && o.keepalive) && (err.code === "reference" || err.code === "exists");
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
      case "rev":
        // The draft changed under the page. Take the new one; what was typed stays in its box and goes out again with "Apply again".
        if (err.draft !== undefined) call(d.onDraft, err.draft);
        // With no draft the next request goes on the running config's rev, and the draft that is gone may be the running config now.
        if (!err.draft) await callAsync(d.reload);
        call(prune);
        refuse(entries, d.revconflict());
        // The reload may have brought another running config: what was made under the old one does not wait for Apply again.
        sweep();
        call(d.onConflict);
        return;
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
        if (bad && bad.step) call(d.yamlError, bad.step, { line: err.line, message: err.message }, bad.op);
        else setFailure({ text: err.message });
        return;
      case "secret_needed": {
        const step = (named && bad && bad.step) || (entries.find((e) => e.step) || {}).step || null;
        const known = call(d.demandable, err.paths || [], step) || [];
        if (!known.length) {
          setFailure({ text: d.say("secretAgain") });
          return;
        }
        startHold(entries, known, step);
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
  const keyOf = (step, p) => stepKey(step) + "|" + pathKey(innerPath(step, p));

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
    for (const inner of h.needed.values()) {
      if (!h.step) out.push(inner);
      else {
        const i = indexOf(h.step);
        if (i >= 0) out.push(["Steps", i, ...inner]);
      }
    }
    return out;
  }

  function startHold(entries, paths, step) {
    const id = step || (entries.find((e) => e.step) || {}).step || null;
    const waiting = current(entries);
    if (!waiting.length) return; // each was typed over since: the newer change is asked about by itself
    let h = holds.get(stepKey(id));
    if (!h) {
      h = { step: id, entries: new Map(), needed: new Map() };
      holds.set(stepKey(id), h);
    }
    waiting.forEach((e, i) => h.entries.set(e.op.path ? keyOf(e.step || id, e.op.path) : "op" + i, e));
    for (const p of paths) h.needed.set(keyOf(id, p), innerPath(id, p));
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

  /** Drops the hold of a step (all holds without an id): its change is not sent. */
  function dropHold(step) {
    if (step === undefined) {
      for (const h of [...holds.values()]) drop(h);
      return;
    }
    const h = holds.get(stepKey(step));
    if (h) drop(h);
  }

  /** The person deleted or reverted a step: nothing that waits for it goes out any more. */
  function forget(step) {
    dropHold(step);
    const had = refused.length;
    refused = refused.filter((e) => e.step !== step);
    if (had && !refused.length && failure && failure.reapply) failure = null;
    changed();
  }

  /** A step that is gone from the draft has nothing to wait for. */
  function prune() {
    for (const h of [...holds.values()]) if (h.step && indexOf(h.step) < 0) drop(h);
  }

  /** All of a held change goes, or none of it: a secret entered for a new address is never saved beside the old one. */
  function releaseHold(h) {
    const entries = [...h.entries.values()];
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
    const key = keyOf(step, f.path || []);
    const entry = entriesFor(ops, step, o.base)[0];
    const h = holds.get(stepKey(step));
    if (h) {
      // A secret entered again joins the held change; a new change to the address replaces the held one.
      if (o.secret) {
        h.entries.set(key, entry);
        if ([...h.needed.keys()].every((k) => h.entries.has(k))) releaseHold(h);
        return true;
      }
      if (f.sendsto) {
        if (!f.moved) drop(h);
        else h.entries.set(key, entry);
        keepRefused();
        changed();
        if (!holds.has(stepKey(step))) return edit(ops, { step, base: o.base });
        return true;
      }
    } else if (f.sendsto && f.moved && f.stored && f.stored.length) {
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

  /** Sends what waits, and answers whether the draft has every change now: none was refused, and none waits for a secret. */
  async function settle() {
    let went = true;
    while (busy > 0 || pending.length || handed.length) went = (await (pending.length ? flush() : chain)) && went;
    return went && !refused.length && !holds.size;
  }

  /** "Apply again": the refused ops go out on top of the draft the page has now. */
  function reapply() {
    const entries = refused;
    refused = [];
    failure = null;
    changed();
    if (!entries.length) return Promise.resolve(true);
    const reason = d.readonly();
    if (reason || d.offline()) {
      refuse(entries, reason ? { text: d.say("readonly", { reason: becauseOf(reason) }) } : { text: d.say("notAnswering") });
      return Promise.resolve(false);
    }
    queue(entries, true);
    return flush();
  }

  /**
   * The page is closing: what waits goes out now, with keepalive, so the browser does not cancel it with the page.
   * It does not wait for a request that is on its way: the page's script is gone before that one answers, and the
   * batch behind it would never be sent. It goes on the revision the page holds; when the request ahead of it changed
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
    const sent = post(entries, { keepalive: true });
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
    forget,
    prune,
    /** The settings of a step that wait for a secret, numbered as the steps are now. */
    heldPaths(step) {
      const h = holds.get(stepKey(step));
      return h ? pathsOf(h) : [];
    },
    /**
     * The changes of a step that are not in the draft (on their way, queued, refused, held), as set and setStepYAML ops numbered as the steps are now:
     * the page shows them in the boxes again after it draws the step.
     */
    unsent(step) {
      const entries = [...flying, ...handed.flat(), ...pending, ...refused, ...heldEntries()].filter((e) => e.step === step && (e.op.op === "set" || isYAMLOp(e.op)) && fresh(e));
      return resolveBatch(entries, d.view()).ops;
    },
    /** The changes of a step's settings that wait for "Apply again", numbered as the steps are now. */
    refusedOf(step) {
      return resolveBatch(refused.filter((e) => e.step === step && settles(e.op)), d.view()).ops;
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
