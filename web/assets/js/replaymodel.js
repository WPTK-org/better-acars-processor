// The view model of the Replay page: what it draws, made from what the API sends (/api/status, /api/config,
// /api/replay). No DOM in here, so a test can feed it any answer. It sits beside model.js (the Messages part, which
// this file reuses for the words of a step) so that the pages that add to model.js and this one do not collide.
//
// Where the API and the mockups' data differ, the API wins and this file maps it:
//   - the totals of the running side are by running step id ("s3"), those of the draft side by the draft's step id
//     ("s3" or "n1"), so a moved step lines up and a new one has no running number
//   - "wouldSend" is by receiver name, "wouldSendTotal" counts messages, and the page's sentence reads the total
//   - "notChecked" and "annotatorSkipped" are by step id; a step that checked nothing says Not checked, a lookup the
//     recording holds nothing of says Skipped
//   - the source line is the recording (status.recording) until a result says what it replayed
//   - a replay that was stopped or failed keeps the result before it, which the page says is the previous one

import { activeConditions, labelFor, stepBlocks, stepTitle, traceTitle, valueText, writtenConditions } from "./model.js";

/** The filters of the rows, in the order the control shows them. */
export const CHANGES = Object.freeze(["newly", "nolonger", "same", "all"]);

/** How much the page asks the recording to keep when it turns it on: megabytes of raw lines. */
export const RECORDING_MEGABYTES = 100;

/** The rows a page asks for. */
export const ROWS_PAGE = 50;

/** The config path of the Recording setting that Turn on recording sets. */
export const RECORDING_PATH = Object.freeze(["ACARSProcessorSettings", "Recording", "KeepMegabytes"]);

/** The draft operation that turns recording on. */
export const turnOnOp = (megabytes = RECORDING_MEGABYTES) => ({ op: "set", path: [...RECORDING_PATH], value: megabytes });

/** The revision a draft operation is sent with: the draft's, or the running config's when there is no draft. */
export const opRev = (config) => (config && config.draft ? config.draft.rev : config && config.running ? config.running.rev : "");

const asNumber = (v) => (typeof v === "number" && Number.isFinite(v) ? v : 0);

// ---------- Recording ----------

/** The Recording setting of a config view (megabytes; 0 is off), from its effective settings or its file. */
export function recordingSetting(view) {
  if (!view) return 0;
  const from = (obj) => {
    const s = obj && obj.ACARSProcessorSettings;
    const r = s && s.Recording;
    return r && typeof r.KeepMegabytes === "number" ? r.KeepMegabytes : null;
  };
  const eff = from(view.effective);
  if (eff !== null) return eff;
  const file = from(view.file);
  return file === null ? 0 : file;
}

/** Whether the draft turns recording on while the running config has it off: the page then says it waits for Apply. */
export function recordingWaitsForApply(config) {
  if (!config || !config.draft) return false;
  return recordingSetting(config.draft) > 0 && recordingSetting(config.running) === 0;
}

/**
 * What the recording is, for the page, in three states: off with nothing kept (traffic "off": Turn on recording), off
 * with lines kept (traffic "ok", enabled false: Run replay is the action) and on (traffic "empty" until a line is kept,
 * then "ok"). paused is the program's reason when it cannot write.
 */
export function recordingView(status) {
  const r = status && status.recording;
  if (!r || (!r.enabled && !(r.lines > 0))) return { traffic: "off", enabled: false, paused: null, lines: 0, bytes: 0, from: null, to: null };
  return {
    // Recording off with lines kept is "ok" too: Run replay reads them. enabled says whether new lines are recorded.
    traffic: r.lines > 0 ? "ok" : "empty",
    enabled: !!r.enabled,
    paused: typeof r.paused === "string" && r.paused ? r.paused : null,
    lines: asNumber(r.lines),
    bytes: asNumber(r.bytes),
    from: r.from || null,
    to: r.to || null,
  };
}

/** The line under the source when recording is off but lines are kept, with how much is kept; "" in every other state. */
export function recordingOffNote(rec, waits, num = (n) => String(n)) {
  if (!rec || rec.enabled || rec.traffic !== "ok") return "";
  const kept = num(rec.lines) + (rec.lines === 1 ? " line is" : " lines are");
  return "Recording is off, so no new lines are recorded. " + kept + " kept from before, and Run replay reads them." + (waits ? " Recording is turned on in the draft and takes effect when the draft is applied." : "");
}

/** What the source line says: the lines, the span and whether the replay was capped (a result says what it replayed). */
export function sourceOf(rec, result) {
  const s = result && result.source ? result.source : rec;
  return { lines: asNumber(s && s.lines), from: (s && s.from) || null, to: (s && s.to) || null, capped: !!(result && result.source && result.source.capped) };
}

/**
 * The span of the source line: both times, or one when they are the same moment (a single line, or lines received in
 * the same second); null when the program gave no usable pair. The times are the program's, passed on unchanged.
 */
export function sourceSpan(src) {
  if (!src || !src.from || !src.to) return null;
  const a = Date.parse(src.from);
  const b = Date.parse(src.to);
  if (Number.isNaN(a) || Number.isNaN(b)) return null;
  return a === b ? { at: src.from } : { from: src.from, to: src.to };
}

/** The caption a capped replay carries on its source line. */
export const CAPPED_WORDS = "Capped: only the newest 100,000 lines were replayed";

/** " in 0.2 s" for the line under Run replay; "" when the program sent no usable time. */
export function ranSeconds(seconds) {
  // Only a number counts: "" and other text are no time (Number("") is 0, which would read as 0.1 s).
  const n = typeof seconds === "number" ? seconds : typeof seconds === "string" && seconds.trim() !== "" ? Number(seconds) : NaN;
  return Number.isFinite(n) ? " in " + Math.max(0.1, n).toFixed(1) + " s" : "";
}

// ---------- Out of date ----------

/**
 * Whether the result was made for other configs than the ones there are now, and which. A result with a draft is out
 * of date when the draft or the running config changed; one made with no draft, when a draft was begun since.
 * running and draft say what changed; words is the sentence for the page ("" when the result is current).
 */
export function staleness(result, config) {
  // No config read yet is not a change: nothing to compare the result with.
  if (!result || !config) return { stale: false, running: false, draft: false, words: "" };
  const runningRev = config && config.running ? config.running.rev : "";
  const draftRev = config && config.draft ? config.draft.rev : "";
  const running = !!runningRev && !!result.runningRev && runningRev !== result.runningRev;
  const draft = (draftRev || "") !== (result.draftRev || "");
  const server = !!result.stale;
  let words = "";
  if (running && draft) words = "The running config and the draft changed after this replay.";
  else if (running) words = "The running config changed after this replay.";
  else if (draft && !result.draftRev) words = "A draft was started after this replay.";
  else if (draft && !draftRev) words = "The draft was removed or applied after this replay.";
  else if (draft) words = "The draft changed after this replay.";
  else if (server) words = "The config changed after this replay.";
  return { stale: running || draft || server, running, draft, words };
}

// ---------- The page's state ----------

/** The last job and the result, as the page says them: never, running, done, stopped or failed. */
export function jobState(replay) {
  const job = replay && replay.job ? replay.job : null;
  const result = replay && replay.result ? replay.result : null;
  if (!job) return { state: result ? "done" : "never", job: null, previous: false };
  // A stopped or failed run keeps the result before it, which is older than the run.
  const older = !!result && Date.parse(result.ranAt) < Date.parse(job.startedAt);
  return { state: job.state, job, previous: (job.state === "stopped" || job.state === "failed" || job.state === "running") && older };
}

/**
 * The lines the progress element counts: the slower side's, when there is a draft side.
 * shortcut: while the draft's count is still 0 the running count stands in for it, so the bar can run ahead of the
 * draft for a moment; the program sends no "has a draft" flag in the job, add one there if that ever shows.
 */
export function progressDone(job) {
  if (!job || !job.done) return 0;
  const run = asNumber(job.done.running);
  const draft = asNumber(job.done.draft);
  return draft > 0 ? Math.min(run, draft) : run;
}

/** The words beside the progress element. */
export function progressWords(job, num = (n) => String(n)) {
  if (!job || !job.total) return "Starting the replay";
  return "Replaying " + num(Math.min(progressDone(job), job.total)) + " of " + num(job.total) + " lines";
}

/** The sentence for a failed job: the program's own reason, in a sentence. */
export function failedWords(job) {
  const why = job && typeof job.error === "string" && job.error ? job.error : "";
  if (!why) return "The replay did not finish.";
  const text = why.charAt(0).toUpperCase() + why.slice(1);
  return /[.!?]$/.test(text) ? text : text + ".";
}

// ---------- The sentence ----------

/** The pieces of "Draft would send 6 messages. Running would send 7 messages.": [{ text, strong }]. */
export function sentenceParts(result) {
  const say = (n) => [{ text: String(n), strong: true }, { text: n === 1 ? " message" : " messages" }];
  const running = asNumber(result && result.running ? result.running.wouldSendTotal : 0);
  if (!result || !result.draft) return [{ text: "Running would send " }, ...say(running), { text: "." }];
  return [{ text: "Draft would send " }, ...say(asNumber(result.draft.wouldSendTotal)), { text: ". Running would send " }, ...say(running), { text: "." }];
}

// ---------- By step ----------

const KINDS = ["Filter", "Annotate", "Redact", "Send"];

/** The modules a step names, in the file's order: the keys of its kind's block that are blocks themselves. */
function modulesOf(block) {
  if (!block || typeof block !== "object") return [];
  return Object.keys(block).filter((k) => block[k] && typeof block[k] === "object" && !Array.isArray(block[k]));
}

/** The settings a module's block sets, as [name, value] for the plain ones (no secret, no list, no block). */
function settingsOf(block, module) {
  const m = block && block[module];
  if (!m || typeof m !== "object") return [];
  return Object.entries(m).filter(([, v]) => ["number", "boolean"].includes(typeof v) || (typeof v === "string" && v.length < 40));
}

/**
 * One step of a config view as the table needs it: its kind, the modules, the title the Pipeline page gives the step
 * (model.js stepTitle) and, for a filter, what it checks, in the words of the form (a caption that tells two filters
 * apart). entry is one of file.Steps; schema is the program's schema, without which the title is the kind's.
 * shortcut: a step that holds more than one kind gets the numbers of its first kind; the Pipeline page makes
 * one-kind steps.
 */
export function stepInfo(entry, labels, schema) {
  const kind = KINDS.find((k) => entry && entry[k] && typeof entry[k] === "object") || "";
  const block = kind ? entry[kind] : null;
  const modules = modulesOf(block);
  const lower = kind.toLowerCase();
  const title = schema && entry ? stepTitle(schema, labels, entry) : traceTitle({ kind: lower, module: modules[0] || "" }, labels);
  const checks = [];
  if (lower === "filter" && schema) {
    for (const b of stepBlocks(schema, entry).filter((x) => x.kind === "Filter")) {
      // A built-in filter of one condition is titled by it ("Closer than 60 mi", "Inverted: ..."): the condition's own line,
      // Invert and InvertResult would say the same twice. FilterOnFailure the title does not say. A condition that is off
      // checks nothing.
      const builtin = b.module === "Builtin" ? entry.Filter.Builtin : null;
      const active = builtin ? activeConditions(schema, builtin) : [];
      const off = builtin ? writtenConditions(schema, builtin).filter((k) => !active.includes(k)) : [];
      const said = builtin && active.length <= 1 ? [...active, ...off, "Invert", "InvertResult"] : off;
      for (const [k, v] of settingsOf(entry.Filter, b.module)) {
        if (said.includes(k)) continue;
        const label = labelFor(labels, b.defName, k);
        checks.push(typeof v === "boolean" ? label + (v ? "" : ": off") : label + ": " + valueText(labels, b.defName, k, (b.def.properties || {})[k], v));
      }
    }
  }
  return { kind: lower, modules, title, checks };
}

/** The signed change in words and a sign: "+2", "\u22121" and 0 for none. */
export const signed = (d, num = (n) => String(n)) => (d > 0 ? "+" + num(d) : d < 0 ? "\u2212" + num(-d) : "0");

/** A cell of the by-step table for one side. */
function cell(info, totals, ids, runningSide) {
  if (!totals) return null;
  const run = runningSide;
  const id = run ? ids.running : ids.draft;
  if (!id) return { kind: "absent" };
  if (info.kind === "send") {
    // shortcut: a Send step's count is per receiver, so two steps that name the same receiver both show the receiver's
    // whole count; upgrade when the program counts sends by step id.
    const n = info.modules.reduce((sum, receiver) => sum + asNumber(totals.wouldSend ? totals.wouldSend[receiver] : 0), 0);
    return { kind: "count", n, unit: "wouldsend", notChecked: 0 };
  }
  if (info.kind === "annotate") return { kind: "annotate", skipped: (totals.annotatorSkipped || []).includes(id) };
  if (info.kind === "filter") return { kind: "count", n: asNumber(totals.filtered ? totals.filtered[id] : 0), unit: "filtered", notChecked: asNumber(totals.notChecked ? totals.notChecked[id] : 0) };
  return { kind: "none" };
}

/**
 * The config a result's step ids belong to. An Apply numbers the steps anew, so another running config must not be used:
 * its s1 can be another step. config is what is there now, kept the last one that the result was made for (or null). null
 * when neither can name the steps.
 */
export function stepsConfig(result, config, kept) {
  const made = (c) => !!c && !!c.running && c.running.rev === result.runningRev && ((c.draft && c.draft.rev) || "") === (result.draftRev || "");
  if (made(config)) return config;
  if (made(kept)) return kept;
  // With the running config it ran with, only the draft was edited since. A running step has the same id in every draft
  // of that config; one that was added has not (after Discard the numbers of new steps start again), so that draft names none.
  return config && config.running && config.running.rev === result.runningRev ? { ...config, draft: null } : null;
}

/**
 * The rows of the by-step table. Steps come from the config view (the draft's when the result has a draft side, else
 * the running one) and are matched to the totals by step id. A step in the totals that the config no longer has is
 * a row of its own, so no number is lost. Returns { intake, rows, hasDraft } where a row is
 * { id, pos, title, kind, checks, moved, running, draft, change }; running and draft are cells (or null for no
 * draft side) and change is the draft's count less the running one (null when either side has none).
 */
export function byStep(result, config, labels, schema) {
  if (!result) return { intake: null, rows: [], hasDraft: false };
  const hasDraft = !!result.draft;
  const runningSteps = config && config.running && config.running.file ? stepsOf(config.running) : [];
  const runPos = new Map(runningSteps.map((s, i) => [s.id, i + 1]));
  const draftView = hasDraft && config && config.draft ? config.draft : null;
  const rows = [];
  const seen = new Set();
  const add = (info, ids, pos) => {
    const running = cell(info, result.running, ids, true);
    const draft = hasDraft ? cell(info, result.draft, ids, false) : null;
    let change = null;
    if (running && draft && running.kind === "count" && draft.kind === "count") change = draft.n - running.n;
    const moved = ids.running && runPos.has(ids.running) && runPos.get(ids.running) !== pos ? runPos.get(ids.running) : 0;
    rows.push({ id: ids.draft || ids.running, pos, title: info.title, kind: info.kind, checks: info.checks, moved, running, draft, change });
    if (ids.running) seen.add(ids.running);
    if (ids.draft) seen.add(ids.draft);
  };
  if (draftView) {
    const entries = draftView.file && Array.isArray(draftView.file.Steps) ? draftView.file.Steps : [];
    (draftView.steps || []).forEach((s, i) => add(stepInfo(entries[i], labels, schema), { running: s.runningId || null, draft: s.id }, i + 1));
    for (const id of draftView.deletedSteps || []) {
      const at = runningSteps.findIndex((s) => s.id === id);
      add(stepInfo(at >= 0 ? config.running.file.Steps[at] : null, labels, schema), { running: id, draft: null }, 0);
    }
  } else {
    runningSteps.forEach((s, i) => add(stepInfo(config.running.file.Steps[i], labels, schema), { running: s.id, draft: hasDraft ? s.id : null }, i + 1));
  }
  // Numbers for a step the config does not have (it changed since): one row each, with no title but its place.
  const extra = new Set();
  for (const side of [result.running, result.draft]) {
    if (!side) continue;
    for (const id of [...Object.keys(side.filtered || {}), ...Object.keys(side.notChecked || {}), ...(side.annotatorSkipped || [])]) if (!seen.has(id)) extra.add(id);
  }
  // Step ids sort by their number ("s2" before "s10"), not as plain strings.
  for (const id of [...extra].sort((a, b) => a.localeCompare(b, "en", { numeric: true }))) {
    const info = { kind: "filter", modules: [], title: "A step that has since changed", checks: [] };
    add(info, { running: id, draft: hasDraft ? id : null }, 0);
  }
  return {
    intake: { running: asNumber(result.running.intakeTotal), draft: hasDraft ? asNumber(result.draft.intakeTotal) : null },
    rows,
    hasDraft,
  };
}

/** The running steps of a config view: [{ id }], in order. */
function stepsOf(view) {
  return Array.isArray(view.steps) ? view.steps : [];
}

// ---------- Rows ----------

/** The counts of the filters: Newly sent, No longer sent, Same and All, from the result. */
export function changeCounts(result) {
  const newly = asNumber(result && result.newly);
  const nolonger = asNumber(result && result.nolonger);
  const same = asNumber(result && result.same);
  return { newly, nolonger, same, all: newly + nolonger + same };
}

/** The filter the page opens on: the one in the address when it is one, else Newly sent, No longer sent or All. */
export function initialChange(asked, counts) {
  if (CHANGES.includes(asked)) return asked;
  if (counts.newly) return "newly";
  if (counts.nolonger) return "nolonger";
  return "all";
}

/** The query of one page of rows. */
export const rowsQuery = (change, offset, limit = ROWS_PAGE) => ({ change: CHANGES.includes(change) ? change : "all", offset, limit });

/** Whether a row id is one the program makes ("r12"), the only kind the page matches from its address. */
export const isRowId = (v) => /^r[0-9]{1,18}$/.test(v || "");

// ---------- Words for what went wrong ----------

/** The sentence for a refused Turn on recording (a draft operation). */
export function turnOnError(err) {
  const code = err && err.code;
  if (code === "readonly") return "The config cannot be changed here" + (err.reason ? " (" + err.reason + ")" : "") + ", so recording cannot be turned on from this page.";
  if (code === "busy") return "The program is busy with another job (Apply, Restore, Reload or a replay). Try again when it ends.";
  if (code === "rev") return "The draft was changed in another tab. Try again.";
  if (err && err.unreachable) return "The program did not answer, so recording was not turned on.";
  return err && err.message ? err.message : "Recording could not be turned on.";
}

/** The sentence for a refused Run replay. */
export function startError(err) {
  const code = err && err.code;
  if (code === "busy") return "The program is busy with another job (Apply, Restore, Reload or a replay). Try again when it ends.";
  if (code === "no_recording") return "There is no recording to replay yet.";
  if (err && err.unreachable) return "The program did not answer, so the replay did not start.";
  return err && err.message ? err.message : "The replay could not be started.";
}
