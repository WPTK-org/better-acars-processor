// The data side of the draft bar: what state the bar is in, and the rows of Review changes. No DOM in here, so a test
// can feed it any answer. The bar itself is ui/draftbar.js.
//
// Every state has a real condition from the API:
//   nodraft        no draft (config.draft is null) and nothing else to say
//   draft          a draft with changes
//   commentsonly   a draft whose change list is empty: only comments or layout differ
//   problem        a typed value the page holds because it is not valid (never sent)
//   checkfailed    the draft's own check failed (exit 78), or Apply was refused by the check
//   draftunparsed  the draft's YAML cannot be decoded (effective is null)
//   unusable       the draft file is too large or cannot be read: Discard is the one way out
//   waiting        409 waiting: delayed sends would be dropped
//   filechanged    status.files.changedOnDisk, or 409 file_changed
//   revconflict    409 rev: the draft changed in another tab
//   busy           409 busy: a replay or another job holds the program
//   applying       a job is running (the four stages)
//   applied        an Apply is done and no newer draft exists, or a Restore or a load of the file is and there is no draft
//   applyfailed    an Apply failed in stage 2 or 3; the files are as they were
//   norestart      the Restarting stage failed, the run failed, or no answer for 30 s after stage 4 began
//   readonly       status.readOnly

import { conditions, writtenSince } from "./store.js";
import { plural, zoneText } from "./format.js";
import { deref, holdsSecrets, humanize, isSecret, listText, stepsView } from "./model.js";

export const BAR_STATES = Object.freeze([
  "nodraft", "draft", "commentsonly", "problem", "checkfailed", "draftunparsed", "unusable", "waiting", "filechanged", "revconflict",
  "busy", "applying", "applied", "applyfailed", "norestart", "readonly",
]);

const isObject = (v) => !!v && typeof v === "object" && !Array.isArray(v);
const base = (path) => String(path || "").split(/[\\/]/).pop();

/** The draft's own check failed: the program's -check exit code 78. */
const checkFailed = (check) => !!check && (check.ok === false || check.exit === 78);
const checkFails = (draft) => !!draft && checkFailed(draft.check);

/** The sentence the program's status gives for a draft file it will not use (see Host.draftWarning). */
const UNUSABLE = /discard it to start again/;

// ---------- The latest job ----------

const idNumber = (job) => (job && /^j(\d+)$/.test(job.id) ? Number(job.id.slice(1)) : -1);

/** Which of two copies of the job is the newer: by its start (a program that was started again counts its jobs from 1), then by id, then a job that ended, then a later stage. */
export function newerJob(a, b) {
  if (!a) return b || null;
  if (!b) return a;
  const newer = (Date.parse(a.startedAt) || 0) - (Date.parse(b.startedAt) || 0) || idNumber(a) - idNumber(b);
  if (newer) return newer > 0 ? a : b;
  if (a.state !== b.state) return a.state === "running" ? b : a;
  return (b.stage || 0) >= (a.stage || 0) ? b : a;
}

const msSince = (iso, now) => {
  const t = Date.parse(iso || "");
  return Number.isFinite(t) ? Math.max(0, now - t) : 0;
};

// ---------- The state of the bar ----------

/**
 * What the bar shows, from the store's state and the page's own knowledge.
 *   o.state     the store's state (answering, status, now())
 *   o.config    the answer of /api/config, or null while it is not known
 *   o.job       the newest job the page has seen (the POST answer or an apply event); status.apply is used too
 *   o.problems  what is typed and is not in the draft (not valid, refused, waiting for a secret): [{ stepId, path, key, label, text }]
 *   o.refusal   the last refusal of Apply, Restore or Reload that has not been dealt with: { kind, code, ... }
 * Returns { state, changes, off, ... }: off says, for each button that writes, why it is off ("" when it is on). other is a
 * Restore or a load of the file that ended, for the bar to say beside the state: only an Apply uses the draft up.
 */
export function barState(o) {
  const st = o.state;
  const status = st.status || null;
  const config = o.config || null;
  const draft = config && config.draft ? config.draft : null;
  const job = newerJob(status && status.apply, o.job);
  // A job the page itself started counts before the first status has arrived.
  const merged = { ...st, status: status ? { ...status, apply: job } : job ? { apply: job } : null };
  const c = conditions(merged, config);
  const problems = o.problems || [];
  const refusal = o.refusal || null;
  const files = (status && status.files) || {};
  const changes = draft && Array.isArray(draft.changes) ? draft.changes.length : 0;
  const warnings = (status && status.warnings) || [];
  const replayRunning = c.replayRunning;
  const out = {
    state: "nodraft", changes, job, draft, problems, file: base(files.config), draftFile: base(files.draft), canRestore: !!files.previousExists, replayRunning,
    kind: job ? job.kind : null, stage: job ? job.stage : 0, seconds: 0, lines: [], offline: c.offline, reason: "", count: 0, diff: [],
    failure: refusal && refusal.code === "failed" ? refusal.text || "" : "",
    check: draft && draft.check ? draft.check : null, other: null, off: {},
  };

  // Why a button that writes is off. Reload writes nothing, so a folder that cannot be written does not stop it.
  const running = c.applying;
  // Draft edits (Discard, Revert) stay allowed while a replay runs: it works on copies of both configs.
  const why = (kind) => {
    if (c.offline) return "offline";
    if (running) return "job";
    if (replayRunning && (kind === "apply" || kind === "restore" || kind === "reload")) return "replay";
    if (c.readonly && kind !== "reload") return "readonly";
    return "";
  };
  const applyWhy = () => {
    const w = why("apply");
    if (w) return w;
    if (draft && draft.effective == null) return "unparsed";
    if (checkFails(draft)) return "check";
    if (problems.length) return "problems";
    return "";
  };
  out.off = { apply: applyWhy(), restore: why("restore"), reload: why("reload"), discard: why("discard"), revert: why("revert"), review: running ? "job" : "" };
  if (c.readonly) out.reason = status.readOnly.reason || "";

  const done = (state, extra) => Object.assign(out, extra, { state });

  if (!status && !config) return done("nodraft", { loading: true });

  // A job that runs. Offline for more than 30 s after stage 4 began is the program not coming back.
  // The one rule for "did not come back" is the store's (conditions.restartLost, norestart).
  if (running) {
    const ms = msSince(job.stageStartedAt, st.now());
    return done(c.restartLost ? "norestart" : "applying", { seconds: Math.floor(ms / 1000), lines: job.lines || [] });
  }

  // What the job's result says is old once the draft was written again.
  const draftAfterJob = writtenSince(draft, job);
  const jobCurrent = !!job && !draftAfterJob;
  // A job that failed in the Restarting stage is no news once a newer draft exists: the person may edit, Review and Apply
  // again. A run that is down stays news.
  const runFailed = !!(status && status.run && status.run.state === "failed");
  // The program not answering is a separate matter: why() already turns every button that writes off with the reason "offline".
  const staleStage4 = draftAfterJob && job.state === "failed" && job.stage === 4 && !runFailed;
  if (c.norestart && !staleStage4) return done("norestart", { lines: job && job.state === "failed" ? job.lines || [] : [] });

  if (refusal) {
    switch (refusal.code) {
      case "waiting":
        return done("waiting", { count: refusal.count || 0, retry: refusal.kind });
      case "file_changed":
        return done("filechanged", { diff: refusal.diff || [], retry: refusal.kind, refused: true });
      case "rev":
        return done("revconflict", { retry: refusal.kind });
      case "busy":
        return done("busy", { retry: refusal.kind });
      default:
    }
  }
  const ofDraft = jobCurrent && job.kind === "apply"; // what the job says is about this draft
  // The words of a job that is over and was not about the draft. A file that was not loaded is no news once it is as it was.
  if (jobCurrent && !ofDraft && (job.state === "done" ? !!draft : job.kind === "restore" || c.filechanged)) {
    out.other = { kind: job.kind, done: job.state === "done", at: job.runningSince || job.endedAt, lines: job.lines || [], sentences: job.state === "failed" };
  }
  if (c.readonly) return done("readonly");
  if (!draft && warnings.some((w) => UNUSABLE.test(w)) && files.draftExists) return done("unusable", { reason: warnings.find((w) => UNUSABLE.test(w)) });
  if (c.filechanged) return done("filechanged", { retry: "apply" });
  if (!draft) {
    if (job && job.state === "done" && c.applied) return done("applied", { at: job.runningSince || job.endedAt, lines: job.lines || [] });
    return done("nodraft");
  }
  // From here a draft exists. A finished Apply counts only while the draft is the one it worked on.
  if (ofDraft && job.state === "done") return done("applied", { at: job.runningSince || job.endedAt, lines: job.lines || [] });
  if (ofDraft && job.state === "failed") return done("applyfailed", { lines: job.lines || [] });
  if (draft.effective == null) return done("draftunparsed", { lines: draft.check ? draft.check.lines || [] : [] });
  const tried = ofDraft && job.state === "checkfailed";
  if (checkFails(draft) || tried) {
    const lines = tried && job.lines && job.lines.length ? job.lines : draft.check ? draft.check.lines || [] : [];
    return done("checkfailed", { lines, applyTried: tried });
  }
  if (problems.length) return done("problem");
  if (!changes) return done("commentsonly");
  return done("draft");
}

/** The words for the stage line: "Restarting · 4 of 4 · 12 seconds". */
export function stageLine(model, fillWords) {
  const job = model.job;
  if (!job) return "";
  const stage = Math.min(4, Math.max(1, job.stage || 1));
  const name = (job.stages && job.stages[stage - 1]) || "";
  return stage === 4 && model.seconds > 0
    ? fillWords("stageSeconds", { name, n: stage, seconds: plural(model.seconds, "second") })
    : fillWords("stage", { name, n: stage });
}

// ---------- Problems the page holds ----------

/**
 * The typed values the page holds because they are not valid, as the bar lists them. held maps a field path key (a JSON
 * path) to the sentence; view is stepsView of the config.
 */
export function heldProblems(held, view, schema, labels) {
  const out = [];
  for (const [k, text] of held) {
    let path;
    try {
      path = JSON.parse(k);
    } catch {
      continue;
    }
    const step = path[0] === "Steps" ? view.steps[path[1]] : null;
    if (path[0] === "Steps" && !step) continue;
    const info = pathInfo(schema, labels, path);
    const label = step && path.length === 2 ? (labels.pipeline || {}).stepYaml : info.label; // the step itself: its YAML
    out.push({ stepId: step ? step.id : null, pos: step ? step.pos : null, path, key: path[path.length - 1], label, text });
  }
  return out;
}

// ---------- Where a path leads in the schema ----------

/**
 * The words for a config path, walking the schema the way the forms do: the label key is the name of the definition
 * that holds the setting, then the setting ("BuiltinFilter.MaxDistance"), and a part inside a definition adds its own
 * name. Returns { label, key, lk, secret, sentTo, noun, context, list } where context is "Zones, item 3" for a setting
 * inside a list, list says the path ends at an item, and sentTo has the paths of the settings that say where a secret goes.
 */
export function pathInfo(schema, labels, path) {
  let cur = deref(schema, schema);
  let prefix = cur.name;
  let prop = null;
  let lk = "";
  let key = "";
  let context = "";
  let listLk = "";
  let list = false;
  let mapKey = null;
  const sentTo = [];
  for (const [i, seg] of (path || []).entries()) {
    list = false;
    if (typeof seg === "number") {
      if (prop && prop.type === "array") {
        const item = deref(schema, prop.items || {});
        cur = item;
        prefix = item.name || lk;
        listLk = lk;
        // The step list is what the page is built on: a step has its own heading, so it adds no context.
        if (lk !== "Config.Steps") context = (context ? context + " · " : "") + labelOf(labels, lk, key) + ", item " + (seg + 1);
        prop = null;
        list = true;
      }
      continue;
    }
    mapKey = null;
    for (const [k, x] of Object.entries((cur.def && cur.def.properties) || {})) if (x["x-sendsto"]) sentTo.push([...path.slice(0, i), k]);
    const p = cur.def && cur.def.properties ? cur.def.properties[seg] : null;
    if (p) {
      lk = prefix + "." + seg;
      key = seg;
      prop = p;
      if (p.$ref) {
        cur = deref(schema, p);
        prefix = cur.name;
      } else if (p.type === "array") {
        cur = { name: "", def: {} };
      } else if (p.properties) {
        cur = { name: "", def: p };
        prefix = lk;
      } else cur = { name: "", def: {} };
    } else {
      // An entry of a map (a header name, say): its own text is its name.
      mapKey = String(seg);
      prop = null;
      cur = { name: "", def: {} };
    }
  }
  const noun = (labels && labels.nouns && labels.nouns[list ? listLk : lk]) || "";
  const base = key ? labelOf(labels, lk, key) : "";
  const label = mapKey != null ? (base ? base + ": " : "") + mapKey : base;
  const secret = holdsSecrets(prop);
  return { label, key, lk, secret, sentTo: secret ? sentTo : [], noun, context, list, listLk, mapKey };
}

const labelOf = (labels, lk, key) => (labels && labels.labels && labels.labels[lk]) || humanize(key);

// ---------- Values in words ----------

const upperFirst = (s) => (s ? s.charAt(0).toUpperCase() + s.slice(1) : s);

/** The scalars inside a value, in order, with no names: a made-up zone is "North area, 12.5, 40". */
function leaves(v, out = []) {
  if (v == null || isSecret(v)) return out;
  if (Array.isArray(v)) v.forEach((x) => leaves(x, out));
  else if (isObject(v)) Object.values(v).forEach((x) => leaves(x, out));
  else if (v !== "") out.push(String(v));
  return out;
}

const TIMEZONE = "ACARSProcessorSettings.Timezone";

/** What a change set, for a sentence that names it: " (Boston)". Nothing for a secret, and for a value that is more than words. */
export function typedWords(op, info, labels) {
  const plain = (v) => v === null || typeof v !== "object";
  const known = op.op === "set" && !info.secret && (plain(op.value) || (Array.isArray(op.value) && op.value.every(plain)));
  const typed = known ? valueWords(op.value, info, labels) : "";
  return typed ? " (" + typed + ")" : "";
}

/** One value as people read it. The words for a setting's own values (labels.json values) are used when it has them. */
export function valueWords(v, info, labels) {
  const d = (labels && labels.draftbar && labels.draftbar.dialog) || {};
  if (v === null || v === undefined) return "";
  if (typeof v === "boolean") return v ? d.on || "On" : d.off || "Off";
  if (typeof v === "string") {
    if (v === "") return d.empty || "Empty";
    const words = labels && labels.values ? labels.values[info.lk] : null;
    if (words && words[v] != null) return words[v];
    // A zone reads here as it reads in the Settings page's list.
    return info.lk === TIMEZONE ? zoneText(v) : v;
  }
  if (typeof v === "number") return String(v);
  if (Array.isArray(v)) {
    if (!v.length) return d.empty || "Empty";
    if (v.every((x) => typeof x === "string" || typeof x === "number")) {
      const words = labels && labels.values ? labels.values[info.lk] : null;
      return listText(v, words);
    }
  }
  const all = leaves(v);
  if (!all.length) return d.empty || "Empty";
  return all.length > 3 ? all.slice(0, 3).join(", ") + " and " + (all.length - 3) + " more" : all.join(", ");
}

// ---------- Review changes ----------

/** A secret's value that is only the name of an environment variable: safe to show. */
const REFERENCE = /^\$\{[A-Za-z_][A-Za-z0-9_]*\}$/;

const words = (labels) => (labels && labels.draftbar && labels.draftbar.dialog) || {};
const fillText = (t, v) => String(t || "").replace(/\{(\w+)\}/g, (hole, k) => (k in v ? String(v[k]) : hole));

/** The op that reverts one change: a step through revertStep, anything else through revert of the setting or of its list. */
export function revertOp(change, view) {
  const step = change.stepId ? view.byId[change.stepId] : null;
  switch (change.kind) {
    case "stepAdded":
    case "stepDeleted":
    case "stepMoved":
      // A step added in the draft has only its draft id; a changed, moved or deleted one goes back by its running id.
      return { op: "revertStep", id: step ? step.runningId || step.id : change.stepId };
    case "itemAdded":
    case "itemDeleted":
    case "itemMoved":
      return { op: "revert", path: change.path.slice(0, -1) };
    default:
      return { op: "revert", path: change.path };
  }
}

/**
 * The rows of Review changes, grouped by step. config is the answer of /api/config. Each row has its label in words, the
 * running and the draft value as text ("None" for what an added item did not have), and the op that reverts it. A secret
 * never shows its value: a changed one reads "Changed", one that is set "Set".
 */
export function changeRows(config, o) {
  const { schema, labels } = o;
  const w = words(labels);
  const draft = config && config.draft ? config.draft : null;
  if (!draft) return [];
  const view = stepsView(config, { schema, labels, counts: {} });
  const none = w.none || "None";
  const groups = new Map();
  const group = (id, heading) => {
    if (!groups.has(id)) groups.set(id, { id, heading, rows: [] });
    return groups.get(id);
  };
  (draft.changes || []).forEach((c, i) => {
    const info = pathInfo(schema, labels, c.path);
    const step = c.stepId ? view.byId[c.stepId] : null;
    const gone = c.stepId ? view.deleted.find((d) => d.id === c.stepId) : null;
    let g;
    if (c.stepId && step) g = group(c.stepId, fillText(w.stepHeading || "Step {pos} · {title}", { pos: step.pos, title: step.title }));
    else if (c.stepId && gone) g = group(c.stepId, fillText(w.deletedHeading || "Deleted step · {title}", { title: gone.title }));
    else g = group("settings", w.settings || "Settings");
    const row = { id: "c" + i, kind: c.kind, stepId: c.stepId || null, path: c.path, revert: revertOp(c, view), label: "", running: "", draft: "" };
    const side = (v, missing) => {
      if (v === null || v === undefined) return missing;
      if (isSecret(v)) return w.set || "Set";
      return valueWords(v, info, labels);
    };
    switch (c.kind) {
      case "stepAdded":
        row.label = w.stepAdded || "Step added";
        row.running = none;
        row.draft = step ? step.summary || step.title : none;
        break;
      case "stepDeleted":
        row.label = w.stepDeleted || "Step deleted";
        row.running = gone ? gone.title : none;
        row.draft = none;
        break;
      case "stepMoved":
        row.label = w.stepMoved || "Step moved";
        row.running = fillText(w.stepPos || "Step {pos}", { pos: Number(c.from) + 1 });
        row.draft = fillText(w.stepPos || "Step {pos}", { pos: Number(c.to) + 1 });
        break;
      case "itemAdded":
      case "itemDeleted":
      case "itemMoved": {
        const noun = upperFirst(info.noun || w.item || "item");
        // The path ends at the item, so the context ends "..., item 3": the list's own name is what comes before it.
        row.label = [info.context.replace(/, item \d+$/, ""), fillText(w[c.kind] || "{noun}", { noun })].filter(Boolean).join(": ");
        if (c.kind === "itemAdded") {
          row.running = none;
          row.draft = side(c.to, none);
        } else if (c.kind === "itemDeleted") {
          row.running = side(c.from, none);
          row.draft = none;
        } else {
          row.running = fillText(w.itemPos || "Position {pos}", { pos: Number(c.from) + 1 });
          row.draft = fillText(w.itemPos || "Position {pos}", { pos: Number(c.to) + 1 });
        }
        break;
      }
      default: {
        row.label = (info.context ? info.context + " · " : "") + info.label;
        const kept = (v) => [].concat(v).some(isSecret); // a secret, or a list with one in it
        const secret = info.secret || kept(c.from) || kept(c.to);
        if (secret) {
          // Only a reference to an environment variable is shown as it is; anything else that is set reads Set.
          const shown = (v) => (v == null ? w.notSet || "Not set" : [].concat(v).every((x) => REFERENCE.test(x)) ? valueWords(v, info, labels) : w.set || "Set");
          row.running = shown(c.from);
          row.draft = kept(c.to) && kept(c.from) ? w.changed || "Changed" : shown(c.to);
        } else {
          row.running = side(c.from, w.notSet || "Not set");
          row.draft = side(c.to, w.notSet || "Not set");
        }
      }
    }
    g.rows.push(row);
  });
  return [...groups.values()];
}

/** The verdict above the check lines: "Check failed", or "Check passed" with how many warnings it carries. */
export function checkVerdict(check, labels) {
  const w = words(labels);
  const lines = check && Array.isArray(check.lines) ? check.lines : [];
  const warns = lines.filter((l) => /^warning/i.test(l)).length;
  const ok = !checkFailed(check);
  if (!check) return { ok: true, checked: false, warnings: 0, text: w.notChecked || "Not checked", lines };
  const text = !ok ? w.checkFailed || "Check failed" : warns ? fillText(w.checkPassedWarn || "Check passed, {warnings}", { warnings: plural(warns, "warning") }) : w.checkPassed || "Check passed";
  return { ok, checked: true, warnings: warns, text, lines };
}
