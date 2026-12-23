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
//   one at a time   a request starts when the one before it has been answered; its answer's draft is the next request's rev
//   not answering   the program does not answer: nothing is dropped, the ops wait for "Apply again"
//   conflict (rev)  the draft changed elsewhere: the page takes the new draft, the refused ops wait for "Apply again"
//   busy            the program is applying: the same
//   readonly        the program cannot change its config: nothing is queued, the page says so
//   refusal         an op the program refuses (op, outside_folder, reference) is shown under its setting, the typed text
//                   stays, and the other ops of the request go out again
//   held            a change to where an object sends, while it keeps a secret, waits until the secret is entered again

import { ApiError } from "./api.js";

export const FLUSH_MS = 400;

const pathKey = (p) => JSON.stringify(p);
const isValueOp = (op) => (op.op === "set" || op.op === "unset") && Array.isArray(op.path);
const isStepPath = (op) => Array.isArray(op.path) && op.path[0] === "Steps" && typeof op.path[1] === "number";
/** ": the reason." for the {reason} of a sentence: one full stop, whether or not the program's reason ends in one. */
const because = (reason) => ": " + String(reason).replace(/[.\s]+$/, "") + ".";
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
 *   api(rev, ops, opts)      sends the request, answers { draft } or throws ApiError; opts is { keepalive: true } as the page closes
 *   rev()                    the draft's rev (the running config's when there is no draft)
 *   view()                   the steps as the page has them (model.stepsView)
 *   offline(), readonly()    the program is not answering; the reason it cannot write ("" when it can)
 *   onDraft(draft)           the page takes this draft (null: none)
 *   reload()                 the page reads the config again
 *   onWritten(ops)           a request went through
 *   onChange()               busy, the notice or the held state changed
 *   fieldError(stepId, path, message)   a refused op's sentence, to show under its setting
 *   yamlError(stepId, { line, message })
 *   hold(paths, on)          show or take away "Enter this again" on the settings of a held change
 *   say(key, vars)           a sentence from labels.json (notAnswering, readonly, busy, saveFailed, stepGone, reference,
 *                            secretAgain, othersNotSaved)
 *   revconflict()            { title, text } of the revision conflict notice
 *   demandable(paths)        the paths of a secret_needed answer that the page has a setting for
 *   refreshStatus()          asks the program for its status again
 *   timers { set, clear }    for a test
 */
export function createWriter(d) {
  const timers = d.timers || { set: (f, ms) => setTimeout(f, ms), clear: (t) => clearTimeout(t) };
  let pending = []; // [{ op, step }]
  let chain = Promise.resolve(true);
  let timer = null;
  let busy = 0;
  let leaving = false; // the page is closing: its requests are sent so that the browser finishes them
  let refused = []; // entries that did not go out and can go out again
  let failure = null; // { title?, text, reapply? }
  let hold = null; // { entries: Map(key -> entry), needed: Set(key) }

  const changed = () => d.onChange && d.onChange();
  const setFailure = (f) => {
    failure = f;
    changed();
  };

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
    timers.clear(timer);
    timer = timers.set(flush, immediate ? 0 : FLUSH_MS);
    changed();
  }

  function entriesFor(ops, step) {
    return ops.map((op) => ({ op, step: step && addressesStep(op) ? step : null }));
  }

  /** Puts ops in the queue. false when they cannot be sent now: the program cannot write, or does not answer. */
  function edit(ops, o = {}) {
    const entries = entriesFor(ops, o.step);
    const reason = d.readonly();
    if (reason) {
      setFailure({ text: d.say("readonly", { reason: because(reason) }) });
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
    refused = refused.concat(entries);
    setFailure({ ...f, reapply: true });
  }

  function flush() {
    timers.clear(timer);
    timer = null;
    if (!pending.length) return chain.then(() => true);
    const entries = pending;
    pending = [];
    chain = chain.then(() => post(entries));
    changed();
    return chain;
  }

  // Never rejects: a request that went wrong is a notice, not a chain that stays broken.
  async function post(entries) {
    if (d.offline()) {
      refuse(entries, { text: d.say("notAnswering") });
      return false;
    }
    const { ops, from, skipped } = resolveBatch(entries, d.view());
    if (!ops.length) {
      if (skipped) setFailure({ text: d.say("stepGone", { n: skipped }) });
      return true;
    }
    busy++;
    changed();
    // The request counts as running until its answer is in, and no longer while the page draws what the answer says: a
    // form drawn while a request counts would be drawn switched off, and stay so.
    let open = true;
    const done = () => {
      if (!open) return;
      open = false;
      busy--;
      changed();
    };
    try {
      const answer = await d.api(d.rev(), ops, leaving ? { keepalive: true } : undefined);
      done();
      failure = skipped ? { text: d.say("stepGone", { n: skipped }) } : null;
      // The change is saved. A page that fails to draw it is not a failed write: its ops are not sent again, and the
      // next write is not stopped.
      try {
        d.onDraft(answer ? answer.draft : null);
        d.onWritten(ops);
      } catch (inner) {
        setFailure({ text: inner && inner.message ? inner.message : d.say("saveFailed") });
      }
      return true;
    } catch (err) {
      done();
      try {
        await onError(err, entries, ops, from);
      } catch (inner) {
        refuse(entries, { text: inner && inner.message ? inner.message : d.say("saveFailed") });
      }
      return false;
    } finally {
      done();
    }
  }

  async function onError(err, entries, ops, from) {
    if (!(err instanceof ApiError)) {
      refuse(entries, { text: err && err.message ? err.message : d.say("saveFailed") });
      return;
    }
    const at = Math.min(Math.max(err.index || 0, 0), ops.length - 1);
    const bad = entries[from[at]];
    switch (err.code) {
      case "rev":
        // The draft changed under the page. Take the new one; what was typed stays in its box and goes out again with "Apply again".
        if (err.draft !== undefined) d.onDraft(err.draft);
        else await d.reload();
        refuse(entries, d.revconflict());
        return;
      case "busy":
        refuse(entries, { text: err.message || d.say("busy") });
        return;
      case "op":
      case "outside_folder":
      case "reference": {
        const text = err.code === "reference" ? d.say("reference") : err.message;
        const path = ops[at] && ops[at].path;
        if (path && bad) d.fieldError(bad.step, path, text);
        else setFailure({ text });
        // The other changes of the request are not at fault: the ones that stand alone go out again.
        const rest = entries.filter((e, i) => i !== from[at] && isValueOp(e.op));
        if (rest.length && rest.length === entries.length - 1) queue(rest, true);
        else if (entries.length > 1) refuse(entries.filter((e, i) => i !== from[at]), { text: d.say("othersNotSaved") });
        else changed();
        return;
      }
      case "yaml":
        if (bad && bad.step) d.yamlError(bad.step, { line: err.line, message: err.message });
        else setFailure({ text: err.message });
        return;
      case "secret_needed": {
        const known = d.demandable(err.paths || []);
        if (!known.length) {
          setFailure({ text: d.say("secretAgain") });
          return;
        }
        startHold(entries, known);
        return;
      }
      case "readonly":
        setFailure({ text: d.say("readonly", { reason: err.reason ? because(err.reason) : "." }) });
        if (d.refreshStatus) await d.refreshStatus();
        return;
      default:
        refuse(entries, { text: err.unreachable ? d.say("notAnswering") : err.message });
    }
  }

  // ---------- A change that waits for a secret ----------

  function startHold(entries, paths) {
    const map = new Map();
    entries.forEach((e, i) => map.set(e.op.path ? pathKey(e.op.path) : "op" + i, e));
    hold = { entries: map, needed: new Set(paths.map(pathKey)), step: (entries.find((e) => e.step) || {}).step || null };
    d.hold(paths, true);
    changed();
  }

  function dropHold() {
    if (!hold) return;
    d.hold([...hold.needed].map((k) => JSON.parse(k)), false);
    hold = null;
    changed();
  }

  function releaseHold() {
    const { entries } = hold;
    dropHold();
    queue([...entries.values()], true);
  }

  /**
   * A change to one setting. f: { path, sendsto, moved (the address is not what it was), stored (paths of the secrets
   * and references of its object that are kept and not entered now), secret (this is a secret entered again) }.
   */
  function change(ops, o = {}) {
    // Nothing to send is nothing to hold: a secret with no ops is a secret not filled.
    if (!ops.length) return true;
    const f = o.field || {};
    const key = pathKey(f.path || []);
    const entry = entriesFor(ops, o.step)[0];
    if (hold) {
      // A secret entered again joins the held change; a new change to the address replaces the held one.
      if (o.secret) {
        hold.entries.set(key, entry);
        if ([...hold.needed].every((k) => hold.entries.has(k))) releaseHold();
        return true;
      }
      if (f.sendsto) {
        if (!f.moved) dropHold();
        else hold.entries.set(key, entry);
        if (!hold) return edit(ops, { step: o.step });
        return true;
      }
    } else if (f.sendsto && f.moved && f.stored && f.stored.length) {
      if (d.readonly() || d.offline()) return edit(ops, { step: o.step });
      startHold(entriesFor(ops, o.step), f.stored);
      return true;
    }
    return edit(ops, { step: o.step });
  }

  /** A secret that was typed was taken out again. true when it was part of the held change (nothing went out). */
  function secretCleared(path) {
    return hold ? hold.entries.delete(pathKey(path)) : false;
  }

  /** Sends the ops now, after what waits, and says whether they went through. */
  async function run(ops, o = {}) {
    await flush();
    if (!edit(ops, { ...o, immediate: true })) return false;
    return flush();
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
      refuse(entries, reason ? { text: d.say("readonly", { reason: because(reason) }) } : { text: d.say("notAnswering") });
      return Promise.resolve(false);
    }
    queue(entries, true);
    return flush();
  }

  /** The page is closing: what waits is sent now, with keepalive, so the browser does not cancel it with the page. */
  function leave() {
    leaving = true;
    return flush();
  }

  return {
    edit,
    change,
    leave,
    stay() {
      leaving = false;
    },
    run,
    flush,
    reapply,
    secretCleared,
    dropHold,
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
      return !!hold;
    },
    get held() {
      return hold ? [...hold.entries.values()].map((e) => e.op) : [];
    },
    /** True while a request is on its way, waiting, or held: the page does not take a draft from elsewhere. */
    get working() {
      return busy > 0 || pending.length > 0 || !!hold;
    },
  };
}
