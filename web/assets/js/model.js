// The view model: what the pages draw, made from what the API sends. No DOM in here, so a test can feed it any answer.
// This file holds the records part (Messages); later pages add their own parts beside it.
//
// Where the API and the mockups' data differ, the API wins and this file maps it:
//   - step ids are "stepId" in a trace row and an outcome; the position the page shows is worked out from "s<k>"
//   - a record's distance is in nautical miles ("dist")
//   - a send row's "result" may be killed, refused or skipped (the receiver left the message out), and an annotate row's failed (with its text in "detail")
//   - an outcome's "unchecked" is a list of step ids, a filter row's "unchecked" a flag
//   - a record the draft preview did not cover has no "draft": it gets draftMark "notpreviewed"

import { exact, num } from "./format.js";
import { fill } from "./store.js";

/** The outcome states the API sends for a record on the Messages page, in the order the filter lists them. */
export const OUTCOME_STATES = Object.freeze(["sent", "filtered", "failed", "held", "waiting", "finished", "wouldsend"]);

/** Every state of a trace row the API sends, by kind. The page needs a word and an icon for each (MARKS). */
export const ROW_RESULTS = Object.freeze({
  filter: ["passed", "filtered", "notreached"],
  annotate: ["added", "nothing", "skipped", "failed", "notreached"],
  redact: ["applied", "notreached"],
  send: ["sent", "failed", "held", "waiting", "killed", "refused", "skipped", "wouldsend", "notreached"],
});

/** The records the program keeps: the newest this many, and the failed, held or waiting ones up to ATTENTION_CAP. */
export const RECENT_CAP = 200;
export const ATTENTION_CAP = 100;

// ---------- Words for modules and options ----------
// The words come from labels.json (modules, labels, reasons). humanize only covers a name that has none.

/** "MinTextLength" as "Min text length". Used only when labels.json has no words for a name. */
export function humanize(key) {
  const spaced = String(key)
    .replace(/([a-z0-9])([A-Z])/g, "$1 $2")
    .replace(/([A-Z]+)([A-Z][a-z])/g, "$1 $2");
  return spaced.charAt(0).toUpperCase() + spaced.slice(1).toLowerCase().replace(/\b(adsb|acars|vdl2|faa|llm|mqtt)\b/g, (m) => m.toUpperCase());
}

/** "BuiltinFilter" becomes "Builtin"; "WebHookReceiver" "WebHook". */
function bareModule(module) {
  return String(module || "").replace(/(Filter|Annotator|Receiver|Step)$/, "");
}

/** The labels.json entry of a module: kind "Filter", module name as a trace row names it ("BuiltinFilter", "WebHookReceiver"). */
export function moduleEntry(labels, kind, module) {
  const table = (labels && labels.modules) || {};
  const bare = bareModule(module).toLowerCase();
  const kindName = { filter: "Filter", annotate: "Annotate", redact: "Redact", send: "Send" }[kind] || kind;
  if (kindName === "Redact") return table.Redact || null;
  for (const [key, entry] of Object.entries(table)) {
    if (!key.startsWith(kindName + ".")) continue;
    const name = key.slice(kindName.length + 1).toLowerCase();
    if (name === bare || (entry.alias || []).some((a) => a.toLowerCase() === bare)) return entry;
  }
  return null;
}

/** The title of a trace row: "Filter conditions", "Annotate tar1090", "Send to webhook", "Redact". */
export function traceTitle(row, labels) {
  const bare = bareModule(row.module);
  const entry = moduleEntry(labels, row.kind, row.module);
  const name = entry && typeof entry.short === "string" ? entry.short : humanize(bare).toLowerCase();
  switch (row.kind) {
    case "filter":
      return "Filter " + name;
    case "annotate":
      return "Annotate " + name;
    case "redact":
      return "Redact";
    case "send":
      return "Send to " + name;
    default:
      return humanize(row.kind || "");
  }
}

/** The position of a step the page shows, from its id: "s3" is step 3. 0 for an id that is not a running step's. */
export function stepPosition(stepId) {
  const m = /^s(\d+)$/.exec(String(stepId || ""));
  return m ? Number(m[1]) : 0;
}

/** The step number (from 1) an op was made for, as the form the person typed in had it: from its path or its index. 0 for an op that is about no step. */
export function opStepNumber(op) {
  if (!op) return 0;
  if (Array.isArray(op.path) && op.path[0] === "Steps" && typeof op.path[1] === "number") return op.path[1] + 1;
  if (op.op === "moveStep" && typeof op.from === "number") return op.from + 1;
  return typeof op.index === "number" ? op.index + 1 : 0;
}

/**
 * The place and the title of each step in its own list, from /api/config:
 * { running: { s1: 1, ... }, draft: { n1: 3, s2: 1, ... }, titles: { running: { s1: "Has text" }, draft: { ... } } }.
 * A running row is placed by the running list and a draft row by the draft list, so a step added in the draft (n1) and a
 * step that moved both have a place, and the two columns can be compared. The titles are the Pipeline page's (stepTitle),
 * from the option of each side's own file; they are left out when o has no schema and labels. o.run is the id of the run
 * that uses the running list: a step id is a place in the list of one run, so the ids of another run's records name other
 * steps here (see ofThisRun).
 */
export function stepTables(config, o) {
  const side = (part) => {
    const metas = part && Array.isArray(part.steps) ? part.steps : [];
    const files = part && part.file && Array.isArray(part.file.Steps) ? part.file.Steps : [];
    const pos = {};
    const title = {};
    metas.forEach((m, i) => {
      pos[m.id] = i + 1;
      if (o && o.schema && o.labels && files[i]) title[m.id] = stepTitle(o.schema, o.labels, files[i]);
    });
    return { pos, title };
  };
  const run = side(config && config.running);
  const draft = side(config && config.draft);
  return { running: run.pos, draft: draft.pos, titles: { running: run.title, draft: draft.title }, run: o && o.run != null ? o.run : null };
}

/**
 * Do the step ids of a record name steps of these tables? On the running side only when the run that made the record is the
 * one the tables were read for: an Apply numbers the steps anew. The draft's side is always worked out on the draft there is.
 */
export function ofThisRun(tables, which, runId) {
  return which === "draft" || !tables || tables.run == null || runId == null || runId === tables.run;
}

/** Do two step tables (stepTables) hold the same places and titles, for the same run? Compared by value, not by key order. */
export function sameTables(a, b) {
  if (!a || !b) return a === b;
  const eq = (x, y) => {
    const kx = Object.keys(x || {});
    return kx.length === Object.keys(y || {}).length && kx.every((k) => has(y || {}, k) && x[k] === y[k]);
  };
  const ta = a.titles || {};
  const tb = b.titles || {};
  return a.run === b.run && eq(a.running, b.running) && eq(a.draft, b.draft) && eq(ta.running, tb.running) && eq(ta.draft, tb.draft);
}

/** The title of a step in the list of `which`, or `fallback` (the name the program sent) when that list does not have it. */
export function titleIn(tables, which, stepId, fallback = "") {
  const t = tables && tables.titles && tables.titles[which === "draft" ? "draft" : "running"];
  return (t && t[stepId]) || fallback;
}

/** The place of a step in the list of `which` ("running" or "draft"); 0 when that list does not have it. */
export function positionOf(tables, which, stepId) {
  const table = tables && tables[which === "draft" ? "draft" : "running"];
  if (table && table[stepId]) return table[stepId];
  return which === "draft" ? 0 : stepPosition(stepId);
}

/**
 * The step a mark says a record was filtered at, "at step N": its place in the list of its own side (the running list
 * for the running outcome, the draft list for a draft outcome). 0 when the list is not known.
 */
export function filteredAt(out, which, tables) {
  if (!out || (out.key !== "filtered" && out.key !== "wouldfilter")) return 0;
  return positionOf(tables, which, out.stepId);
}

const upperFirst = (s) => (s ? s.charAt(0).toUpperCase() + s.slice(1) : s);

/** The words of a built-in condition, from labels.json ("BuiltinFilter.<option>"). */
function labelOf(labels, option) {
  const entry = labels && labels.labels ? labels.labels["BuiltinFilter." + option] : null;
  return typeof entry === "string" ? entry : "";
}

/**
 * The reason a filter row gives: { label, reason }. The labels.json template for the option filled with the row's
 * detail when there is one; otherwise the condition's label (or its name in words) and the detail. It never shows the
 * option's key.
 */
export function filterReason(row, labels) {
  const detail = row.detail || "";
  // A check that could not be made has no reason in the condition's own words: there was nothing to compare.
  if (row.unchecked && labels && labels.uncheckedReason) return { label: row.option ? labelOf(labels, row.option) || humanize(row.option) : "", reason: labels.uncheckedReason };
  const tpl = labels && labels.reasons && row.option ? labels.reasons[row.option] : null;
  if (typeof tpl === "string" && tpl) {
    const text = fill(tpl, { detail });
    if (!/\{\w+\}/.test(text) && text.trim()) return { label: "", reason: upperFirst(text.trim()) };
  }
  const label = row.option ? labelOf(labels, row.option) || humanize(row.option) : "";
  return { label, reason: upperFirst(detail) };
}

// ---------- Trace ----------

/** One trace row as the page draws it. */
export function traceRow(row, labels) {
  const out = {
    stepId: row.stepId,
    pos: stepPosition(row.stepId),
    kind: row.kind,
    module: row.module,
    title: traceTitle(row, labels),
    result: row.result,
    markKey: row.result,
    ms: row.ms == null ? null : row.ms,
    notes: [],
    label: "",
    reason: "",
    fields: [],
    links: [],
    tries: [],
  };
  if (row.kind === "filter") {
    if (row.skipped) out.markKey = "skipped";
    else if (row.unchecked && row.result === "passed") out.markKey = "notchecked";
    if (row.result !== "notreached") {
      const r = filterReason(row, labels);
      out.label = r.label;
      out.reason = r.reason;
    }
    if (row.inverted) out.notes.push("The condition is inverted.");
    if (row.unchecked) out.notes.push("The check could not be made.");
    if (row.rescued) out.notes.push("An exception kept it.");
  } else if (row.kind === "annotate") {
    out.fields = Array.isArray(row.fields) ? row.fields : [];
    out.links = Array.isArray(row.links) ? row.links : [];
    if (row.result === "failed" || row.result === "skipped") out.reason = upperFirst(row.detail || "");
  } else if (row.kind === "send") {
    out.tries = (row.tries || []).map((t) => ({
      at: t.at,
      ms: t.ms == null ? null : t.ms,
      ok: !!t.ok,
      status: t.status == null ? null : t.status,
      error: t.error || "",
      // The plain sentence for the cause the program named, from labels.causes, or "".
      cause: (labels && labels.causes && t.cause && labels.causes[t.cause]) || "",
      retryAfter: t.retryAfter || 0,
    }));
  }
  return out;
}

export const traceRows = (trace, labels) => (Array.isArray(trace) ? trace : []).map((r) => traceRow(r, labels));

// ---------- Outcome ----------

/**
 * How a record ended, for a mark: { key, stepId, unchecked }. which "draft" (or a replay) says "Would filter" for a
 * filtered outcome, because nothing was filtered.
 */
export function outcomeView(outcome, which) {
  const o = outcome || { state: "" };
  let key = o.state;
  if (key === "filtered" && which === "draft") key = "wouldfilter";
  return { key, stepId: o.stepId || "", unchecked: Array.isArray(o.unchecked) ? o.unchecked.length : 0 };
}

/** The words after a mark when checks were not made: "(1 check not made)". Empty for none. */
export function uncheckedWords(n) {
  if (!n) return "";
  return "(" + num(n) + (n === 1 ? " check" : " checks") + " not made)";
}

// ---------- Records ----------

/** A record of /api/messages as the Messages page draws it. labels is labels.json (may be null). */
export function recordRow(rec, labels) {
  const row = {
    id: rec.id,
    n: idNumber(rec.id),
    runId: rec.runId == null ? null : rec.runId,
    at: rec.at,
    processedAt: rec.processedAt,
    source: rec.source || "",
    link: rec.link || "",
    freq: rec.freq == null ? null : rec.freq,
    level: rec.level == null ? null : rec.level,
    tail: rec.tail || "",
    flight: rec.flight || "",
    hex: rec.hex || "",
    label: rec.label || "",
    sublabel: rec.sublabel || "",
    from: rec.from || "",
    station: rec.station || "",
    type: rec.type || "",
    operator: rec.operator || "",
    text: rec.text || "",
    tookMs: rec.tookMs == null ? null : rec.tookMs,
    dist: rec.dist == null ? null : rec.dist,
    outcome: outcomeView(rec.outcome, "running"),
    rows: traceRows(rec.trace, labels),
    draft: null,
    draftMark: "",
    change: rec.change || "",
  };
  row.needsAttention = ["failed", "held", "waiting"].includes(row.outcome.key);
  if (rec.draft && rec.draft.outcome) {
    row.draft = { outcome: outcomeView(rec.draft.outcome, "draft"), rows: traceRows(rec.draft.trace, labels) };
  } else {
    row.draftMark = "notpreviewed";
  }
  return row;
}

/** The number of an id: "m12" is 12. */
export function idNumber(id) {
  const m = /^m(\d+)$/.exec(String(id || ""));
  return m ? Number(m[1]) : 0;
}

/** Whether a draft outcome differs from the running one, so the page draws both traces. */
export function differs(row) {
  if (!row.draft) return false;
  return (row.change && row.change !== "same") || row.outcome.key !== row.draft.outcome.key || row.outcome.stepId !== row.draft.outcome.stepId;
}

/** The kept records, newest first. */
export function messagesView(answer, labels) {
  const list = answer && Array.isArray(answer.messages) ? answer.messages : [];
  return {
    kept: answer ? answer.kept : 0,
    keptAttention: answer ? answer.keptAttention : 0,
    attentionCap: answer && answer.attentionCap ? answer.attentionCap : ATTENTION_CAP,
    total: answer ? answer.total : 0,
    since: answer ? answer.since : null,
    // When the preview was made. What came later is not in it.
    previewedAt: answer && answer.preview && answer.preview.state === "done" ? answer.preview.ranAt : null,
    rows: list.map((r) => recordRow(r, labels)).sort((a, b) => b.n - a.n),
  };
}

/**
 * Puts one record into the list (an SSE upsert), newest first, and keeps what the program keeps: the newest
 * RECENT_CAP records and the newest ATTENTION_CAP failed, held or waiting ones. An old held message therefore stays
 * listed however many newer ones arrive. Returns the new list.
 */
export function upsert(rows, row) {
  const list = rows.filter((r) => r.id !== row.id);
  list.push(row);
  list.sort((a, b) => b.n - a.n);
  const keep = new Set(list.slice(0, RECENT_CAP).map((r) => r.id));
  let attention = 0;
  for (const r of list) {
    if (r.needsAttention && attention < ATTENTION_CAP) {
      keep.add(r.id);
      attention++;
    }
  }
  return list.filter((r) => keep.has(r.id));
}

/** Whether a row passes the search and the outcome filter. q is matched in the tail, the flight and the text. */
export function matches(row, q, outcome) {
  if (outcome && outcome !== "all" && row.outcome.key !== outcome) return false;
  const needle = String(q || "").trim().toLowerCase();
  return !needle || [row.tail, row.flight, row.text].some((v) => v && v.toLowerCase().includes(needle));
}

/** The outcome filter's options: "all" and every state that some row has, with counts. */
export function outcomeOptions(rows) {
  const count = (k) => (k === "all" ? rows.length : rows.filter((r) => r.outcome.key === k).length);
  const present = rows.map((r) => r.outcome.key);
  const known = new Set(OUTCOME_STATES);
  const extra = [...new Set(present)].filter((k) => k && !known.has(k));
  return ["all", ...OUTCOME_STATES, ...extra].map((key) => ({ key, count: count(key) })).filter((o) => o.key === "all" || o.count > 0);
}

// =====================================================================================================================
// Steps part (the Pipeline page). A step is what the config file holds: { Filter: { Builtin: {...}, Unless: {...} } },
// { Send: { Webhook: {...} } }, { Redact: {...} }. Its blocks are the modules written in it. Every word comes from
// labels.json and every shape from the schema, so nothing here names a module or an option except the structure of a
// step itself (Filter, Annotate, Redact, Send; Builtin and Unless).
// =====================================================================================================================

export const KINDS = Object.freeze(["Filter", "Annotate", "Redact", "Send"]);
export const KIND_ICON = Object.freeze({ Filter: "filter", Annotate: "annotate", Redact: "redact", Send: "send" });

export const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);
const has = (o, k) => !!o && typeof o === "object" && Object.prototype.hasOwnProperty.call(o, k);
const isObject = (v) => !!v && typeof v === "object" && !Array.isArray(v);

/** A secret the program keeps: the API shows it as { "$secret": "set" }. */
export const isSecret = (v) => isObject(v) && v.$secret === "set";

/** What a stored secret is shown as: its scheme and host with a slash and an ellipsis for an address the program says the host of, else the word for Set. */
export const storedText = (v, set) => (isSecret(v) && typeof v.host === "string" && v.host ? v.host + "/…" : set);
/** A value written as a reference ("${NAME}" or "file:PATH") is text, not a literal secret. */
export const isReference = (v) => typeof v === "string" && (/\$\{[^}]*\}/.test(v) || /^file:/.test(v));

// ---------- The schema ----------

/** A setting that is a secret, or a list of them. */
export const holdsSecrets = (prop) => !!(prop && (prop["x-secret"] || (prop.items && prop.items["x-secret"])));

/** "#/$defs/BuiltinFilter" is "BuiltinFilter". */
export const refName = (node) => (node && node.$ref ? String(node.$ref).split("/").pop() : "");

/** { name, def } of a schema node that may be a $ref. */
export function deref(schema, node) {
  const name = refName(node);
  return name ? { name, def: (schema.$defs || {})[name] || {} } : { name: "", def: node || {} };
}

/** The modules a kind offers, in the schema's order. Redact has none: its options are the step's own. */
export function modulesOf(schema, kind) {
  const d = kindDef(schema, kind);
  return d && Array.isArray(d.def["x-modules"]) ? d.def["x-modules"] : [];
}

/** The definition of a kind of step ("FilterStep"), or null. */
export function kindDef(schema, kind) {
  const prop = ((schema.$defs || {}).ProcessingStep || { properties: {} }).properties[kind];
  return prop ? deref(schema, prop) : null;
}

/** { name, def } of a module, or of the Redact options. */
export function moduleDef(schema, kind, module) {
  const k = kindDef(schema, kind);
  if (!k) return null;
  if (k.def["x-options-only"]) return k;
  const prop = (k.def.properties || {})[module];
  return prop ? deref(schema, prop) : null;
}

/** "Filter.Builtin"; "Redact" for the Redact step. */
export const moduleKey = (kind, module) => (kind === "Redact" ? "Redact" : kind + "." + module);

/** The words of a module { label, about, short }. */
export function moduleWords(labels, kind, module) {
  const e = labels && labels.modules ? labels.modules[moduleKey(kind, module)] : null;
  return { label: (e && e.label) || humanize(module || kind), about: (e && e.about) || "", short: e && typeof e.short === "string" ? e.short : "" };
}

/** What a step is made of, from the file's own text: [{ kind, module, key, path, defName, def }]. */
export function stepBlocks(schema, fileStep) {
  const out = [];
  if (!isObject(fileStep)) return out;
  for (const kind of KINDS) {
    if (!has(fileStep, kind)) continue;
    const k = kindDef(schema, kind);
    if (!k) continue;
    if (k.def["x-options-only"]) {
      out.push({ kind, module: kind, key: kind, path: [kind], defName: k.name, def: k.def });
      continue;
    }
    const written = isObject(fileStep[kind]) ? fileStep[kind] : {};
    for (const module of modulesOf(schema, kind)) {
      if (!has(written, module)) continue;
      const m = moduleDef(schema, kind, module);
      if (m) out.push({ kind, module, key: moduleKey(kind, module), path: [kind, module], defName: m.name, def: m.def });
    }
  }
  return out;
}

/** The kinds a step holds, in order, once each. */
export const stepKinds = (blocks) => KINDS.filter((k) => blocks.some((b) => b.kind === k));

// ---------- Words for a setting ----------

const labelKey = (prefix, key) => prefix + "." + key;
export const labelFor = (labels, prefix, key) => (labels && labels.labels && labels.labels[labelKey(prefix, key)]) || humanize(key);
export const hintFor = (labels, prefix, key) => (labels && labels.hints && labels.hints[labelKey(prefix, key)]) || "";

// ---------- A note that is true only while a step above is missing ----------

/**
 * What an Annotate module adds that a condition below it can need, by the module's name in the schema. The argument is
 * the module's own settings in the file: two modules add the database flags only when told to. This is the one list;
 * it follows the fields the program says each annotator adds (docs/default_fields.md).
 */
const ADDED_BY = Object.freeze({
  Tar1090: (own) => ["position", "adsb", ...(own.DatabaseFlags === true ? ["flags"] : [])],
  ADSB: () => ["position", "adsb"],
  ADSBProviders: (own) => ["position", "adsb", ...(own.DatabaseFlags === true ? ["flags"] : [])],
  AircraftDB: () => ["flags"],
  Watchlist: () => ["watchlist"],
  LLM: () => ["llm"],
});
/** The annotators that add the aircraft's position (the Annotate step's module names in the schema). */
export const POSITION_ANNOTATORS = Object.freeze(Object.keys(ADDED_BY).filter((m) => ADDED_BY[m]({}).includes("position")));
/** What each condition needs from a step above. labels.json warnings says it in words, under the condition's own key. */
const NEEDS = Object.freeze({
  AboveDistanceMi: "position", BelowDistanceMi: "position", AboveDistanceNm: "position", BelowDistanceNm: "position",
  Emergency: "adsb", Squawks: "adsb", EmergencyStatus: "adsb",
  Military: "flags", Interesting: "flags",
  WatchlistHit: "watchlist", WatchlistCategories: "watchlist",
  LLMProcessedNumberAbove: "llm", LLMProcessedNumberBelow: "llm",
});

/**
 * What one step adds for the conditions of the steps below it: the names in ADDED_BY, for its Annotate modules that
 * are not switched off.
 * shortcut: a module that passes on only some of its fields (SelectedFields) counts as adding none of this, so the
 * warning stays where the field may have been left out. Upgrade when the schema says which fields each need reads.
 */
export function addedBy(schema, fileStep) {
  const out = new Set();
  for (const b of stepBlocks(schema, fileStep)) {
    if (b.kind !== "Annotate" || !ADDED_BY[b.module]) continue;
    const own = isObject(fileStep.Annotate[b.module]) ? fileStep.Annotate[b.module] : {};
    const onlySome = Array.isArray(own.SelectedFields) && own.SelectedFields.length > 0;
    if (own.Enabled !== false && !onlySome) for (const what of ADDED_BY[b.module](own)) out.add(what);
  }
  return [...out].sort();
}

/** Whether one step adds a position. */
export const addsPosition = (schema, fileStep) => addedBy(schema, fileStep).includes("position");

/**
 * The warning for a setting, from labels.json, or "" when there is none. A condition that needs something from a step
 * above ("Needs a position from an Annotate step above.") warns only while no step above adds it: addedAbove is what
 * the steps above add (addedBy). With it there, there is nothing to warn of.
 */
export function warningFor(labels, key, addedAbove) {
  const text = (labels && labels.warnings && labels.warnings[key]) || "";
  const need = key.startsWith("BuiltinFilter.") ? NEEDS[key.slice("BuiltinFilter.".length)] : undefined;
  return text && need && Array.isArray(addedAbove) && addedAbove.includes(need) ? "" : text;
}

const upper = (s) => (s ? s.charAt(0).toUpperCase() + s.slice(1) : s);
/** "Take out" is "take out" inside a sentence; "MQTT" and "N1, N2" stay as they are. */
export const lowerFirst = (s) => (/^[A-Z][a-z]/.test(s) ? s.charAt(0).toLowerCase() + s.slice(1) : s);

/** A list of plain values as people read it: "N1, N2 and 3 more". words maps a value to its label. */
export function listText(list, words) {
  const w = (x) => (words && words[String(x)] != null ? words[String(x)] : typeof x === "number" ? exact(x) : String(x));
  const head = list.slice(0, 2).map(w).join(", ");
  return list.length > 2 ? head + " and " + num(list.length - 2) + " more" : head;
}

/**
 * A value in words, for a summary: { text, word }. text is "" for nothing, never a secret. word says the text is the
 * words of a choice from labels.json (so a sentence may start it with a small letter); typed text, a path, an address, an
 * identifier or a number is never a word. prop is the schema's own node for the setting.
 */
export function valueParts(labels, prefix, key, prop, value) {
  const none = { text: "", word: false };
  if (value == null || value === "" || isSecret(value) || (prop && prop["x-secret"])) return none;
  const words = labels && labels.values ? labels.values[labelKey(prefix, key)] : null;
  const noun = () => (labels && labels.nouns && labels.nouns[labelKey(prefix, key)]) || "entry";
  const count = (n) => ({ text: num(n) + " " + (n === 1 ? noun() : pluralOf(labels, noun())), word: false });
  if (Array.isArray(value)) {
    if (!value.length) return none;
    if (value.every((x) => typeof x === "string" || typeof x === "number")) {
      const shown = value.slice(0, 2);
      return { text: listText(value, words), word: !!words && shown.every((x) => words[String(x)] != null) };
    }
    return count(value.length);
  }
  if (isObject(value)) {
    if (Array.isArray(value.Terms)) return { text: listText(value.Terms), word: false };
    const n = Object.keys(value).length;
    return n ? count(n) : none;
  }
  if (typeof value === "boolean") return { text: value ? "on" : "off", word: false };
  if (words && words[String(value)] != null) return { text: words[String(value)], word: true };
  return { text: typeof value === "number" ? exact(value) : String(value), word: false };
}

/** A value in words, for a summary: "" for nothing, never a secret. */
export const valueText = (labels, prefix, key, prop, value) => valueParts(labels, prefix, key, prop, value).text;

// ---------- Fields ----------

/**
 * The value of a setting in force, and whether the file writes it. file is the object as written, eff the same object
 * from the program's effective view (or the module's defaults when the draft does not load).
 */
export function inForce(prop, file, eff, key) {
  if (has(file, key) && file[key] !== null) return { value: file[key], written: true };
  const ev = eff ? eff[key] : undefined;
  if (isSecret(ev)) return { value: ev, written: false };
  const zero = ev === undefined || ev === null || ev === "" || ev === 0 || ev === false || (Array.isArray(ev) && !ev.length) || (isObject(ev) && !Object.keys(ev).length);
  if (!zero) return { value: ev, written: false };
  if (prop.default !== undefined) return { value: prop.default, written: false };
  return { value: zeroOf(prop), written: false };
}

function zeroOf(prop) {
  if (prop.$ref || prop.properties) return {};
  switch (prop.type) {
    case "boolean":
      return false;
    case "array":
      return [];
    case "object":
      return {};
    default:
      return "";
  }
}

const LONG = /GoTemplate$|Prompt$|^Expression$/;
const DECIMAL = /^[+-]?(\d+\.?\d*|\.\d+)$/;

/** What kind of control a setting needs. */
export function controlOf(schema, labels, prefix, key, prop) {
  if (prop.$ref || prop.properties) return "group";
  if (holdsSecrets(prop)) return "secret";
  const values = labels && labels.values ? labels.values[labelKey(prefix, key)] : null;
  switch (prop.type) {
    case "boolean":
      return "bool";
    case "integer":
    case "number":
      return "number";
    case "array": {
      const item = deref(schema, prop.items || {});
      if (item.def && item.def.properties) return "rows";
      return values ? "checks" : "list";
    }
    case "object":
      return prop.additionalProperties ? "map" : "group";
    default:
      if (Array.isArray(prop.enum)) return "select";
      return LONG.test(key) ? "longtext" : "text";
  }
}

/** The schema keyword checks of one setting. Returns a function: value -> sentence, or "" when the value is fine. */
export function validators(prop, labels) {
  const words = (labels && labels.validation) || {};
  const say = (kind) => fill(words[kind] || kind, { minimum: prop.minimum, maximum: prop.maximum, exclusiveMinimum: prop.exclusiveMinimum });
  const numeric = prop.type === "number" || prop.type === "integer";
  return (value) => {
    if (value === "" || value == null) return "";
    if (numeric) {
      // Number() takes 0x10 and 1e3: a box takes a plain decimal number only.
      const n = typeof value === "number" ? value : typeof value === "string" && DECIMAL.test(value.trim()) ? Number(value) : NaN;
      if (!Number.isFinite(n)) return say(prop.type === "integer" ? "integer" : "number");
      if (prop.type === "integer" && !Number.isInteger(n)) return say("integer");
      const lo = prop.minimum != null, hi = prop.maximum != null, xlo = prop.exclusiveMinimum != null;
      const ok = (!lo || n >= prop.minimum) && (!hi || n <= prop.maximum) && (!xlo || n > prop.exclusiveMinimum);
      if (ok) return "";
      if (xlo && hi) return say("exclusiveMinimumRange");
      if (xlo) return say("exclusiveMinimum");
      if (lo && hi) return say(prop.type === "integer" ? "integerRange" : "range");
      if (lo) return say(prop.type === "integer" ? "integerMinimum" : "minimum");
      return say(prop.type === "integer" ? "integerMaximum" : "maximum");
    }
    if (Array.isArray(prop.enum) && !prop.enum.includes(value)) return say("enum");
    if (typeof value === "string" && prop.pattern) {
      try {
        if (!new RegExp(prop.pattern).test(value)) return say("pattern");
      } catch {
        // a pattern JavaScript cannot read is the program's to check
      }
    }
    return "";
  };
}

/** The note a chosen value carries (labels.json valueNotes), or null. get(name) reads a sibling setting's value. */
export function valueNote(labels, prefix, key, value, get) {
  const table = labels && labels.valueNotes ? labels.valueNotes[labelKey(prefix, key)] : null;
  if (!table || typeof value !== "string") return null;
  for (const [match, note] of Object.entries(table)) {
    let hit;
    if (match.startsWith("^")) {
      // The patterns are written for the program's own regular expressions: a leading (?i) means "ignore case".
      const flags = /^\^\(\?i\)/.test(match) ? "i" : "";
      try {
        hit = new RegExp(match.replace(/^\^\(\?i\)/, "^"), flags).test(value.trim());
      } catch {
        hit = false;
      }
    } else hit = match === value;
    if (!hit) continue;
    const when = note.when || {};
    const ok = Object.entries(when).every(([name, want]) => {
      const v = get ? get(name) : undefined;
      return want === "unset" ? v == null || v === "" : v === want;
    });
    if (ok) return { kind: note.kind === "warning" ? "warning" : "note", text: note.text };
  }
  return null;
}

/**
 * The fields of one object of the config (a module's options, or a nested part). o:
 *   schema, labels, def (the object's schema), prefix (the labels.json prefix, usually the definition's name),
 *   path (config path of the object), file (as written, or undefined), effective (as the program sees it, or the
 *   module's defaults), running (as written in the running config, or undefined), only (keys to list, or null),
 *   hide (keys left out), unhide (keys shown although labels.json hides them), moduleKey (the key of labels.order/hide).
 * A field: { key, path, labelKey, label, hint, warning, control, value, written, running, changed, default, options,
 *   secret, many, secretSet, reference, sendsto, integer, prop, fields, itemDef, itemPrefix, noun, mapLabels, offUnless }.
 */
export function fieldsFor(o) {
  const { schema, labels, def, prefix, path } = o;
  const file = isObject(o.file) ? o.file : undefined;
  const eff = isObject(o.effective) ? o.effective : undefined;
  const run = isObject(o.running) ? o.running : undefined;
  const hide = new Set([...(o.hide || []), ...(((labels && labels.hide) || {})[o.moduleKey] || [])]);
  for (const key of o.unhide || []) hide.delete(key); // a setting labels.json hides, shown anyway (a switch that is off)
  const keys = Object.entries(def.properties || {})
    .filter(([key, prop]) => !prop["x-deprecated"] && !hide.has(key) && (!o.only || o.only.includes(key)))
    .map(([key]) => key);
  const order = (labels && labels.order && labels.order[o.moduleKey]) || [];
  const last = o.moduleKey && o.moduleKey.startsWith("Send.") ? (labels && labels.last) || [] : [];
  const rank = (key) => {
    if (key === "SelectedFields") return 900;
    const l = last.indexOf(key);
    if (l >= 0) return 1000 + l;
    const r = order.indexOf(key);
    return r >= 0 ? r : 500;
  };
  const sorted = keys.map((k, i) => [k, i]).sort((a, b) => rank(a[0]) - rank(b[0]) || a[1] - b[1]).map((x) => x[0]);
  return sorted.map((key) => fieldFor({ ...o, key, prop: def.properties[key], file, eff, run, prefix }));
}

function fieldFor(o) {
  const { schema, labels, key, prop, file, eff, run, prefix } = o;
  const lk = labelKey(prefix, key);
  const control = controlOf(schema, labels, prefix, key, prop);
  const fpath = [...o.path, key];
  const alias = (labels && labels.aliases && labels.aliases[lk]) || null; // a value that is another value's second name
  const now = inForce(prop, file, eff, key);
  const before = o.running === undefined && !o.hasRunning ? null : inForce(prop, run, null, key);
  if (alias) for (const x of [now, before]) if (x && has(alias, x.value)) x.value = alias[x.value];
  // The program sends a secret as its marker, never as text. If a plain one ever came, it is shown as set and kept nowhere.
  const hidden = (v) => (Array.isArray(v) ? v.map(hidden) : typeof v === "string" && v !== "" && !isReference(v) ? { $secret: "set" } : v);
  if (control === "secret") for (const x of [now, before]) if (x) x.value = hidden(x.value);
  const f = {
    key,
    path: fpath,
    labelKey: lk,
    label: labelFor(labels, prefix, key),
    hint: hintFor(labels, prefix, key),
    warning: warningFor(labels, lk, o.addedAbove),
    control,
    prop,
    value: now.value,
    written: now.written,
    default: prop.default,
    hasDefault: prop.default !== undefined,
    running: before ? before.value : undefined,
    hasRunning: !!before,
    runningWritten: !!before && before.written,
    secret: control === "secret",
    many: control === "secret" && prop.type === "array", // a list of secrets: they are stored, and replaced, together
    sendsto: !!prop["x-sendsto"],
    isPath: !!prop["x-path"],
    integer: prop.type === "integer",
    offUnless: (labels && labels.dependsOn && labels.dependsOn[lk]) || null,
    options: [],
  };
  f.changed = !!before && !same(now.value, before.value) && !(isSecret(now.value) && isSecret(before.value));
  f.secretSet = isSecret(now.value);
  f.reference = isReference(now.value);
  const words = labels && labels.values ? labels.values[lk] : null;
  if (control === "select") f.options = prop.enum.filter((v) => !(alias && has(alias, v))).map((v) => ({ value: v, label: words && words[v] != null ? words[v] : upper(String(v)) }));
  if (control === "checks") f.options = Object.entries(words).map(([value, label]) => ({ value, label }));
  if (control === "group") {
    const sub = deref(schema, prop);
    f.fields = fieldsFor({
      ...o, def: sub.def, prefix: sub.name || lk, path: fpath, file: now.written && isObject(now.value) ? now.value : undefined,
      effective: eff && isObject(eff[key]) ? eff[key] : undefined, running: run && isObject(run[key]) ? run[key] : undefined,
      hasRunning: !!before, only: null, hide: [], moduleKey: "",
    });
    f.written = now.written;
  }
  if (control === "rows") {
    const item = deref(schema, prop.items || {});
    f.itemDef = item.def;
    f.itemPrefix = item.name;
    f.noun = (labels && labels.nouns && labels.nouns[lk]) || "entry";
    f.rows = Array.isArray(now.value) ? now.value : [];
  }
  if (control === "map") {
    f.noun = (labels && labels.nouns && labels.nouns[lk]) || "entry";
    f.mapLabels = (labels && labels.mapLabels && labels.mapLabels[lk]) || ["Name", "Value"];
  }
  return f;
}

/** The fields of one row of a list of objects. */
export function rowFields(o, field, row, index) {
  return fieldsFor({
    schema: o.schema, labels: o.labels, def: field.itemDef, prefix: field.itemPrefix, path: [...field.path, index], file: row,
    effective: undefined, running: undefined, hasRunning: false, only: null, hide: [], moduleKey: "",
  });
}

// ---------- Changing a value: the op for it, or the sentence that says why not ----------

/** The lists whose lines the program looks for as they are written (terms, patterns, phrases): a space at an end counts. */
export const KEEPS_SPACES = new Set([
  "BuiltinFilter.RequireAllTerms", "BuiltinFilter.RequireTerms.Terms", "BuiltinFilter.RequireAllRegexMatches", "BuiltinFilter.RequireRegexMatches.Terms",
  "FieldCondition.Values", "RedactStep.Patterns", "WordAlert.Words", "WordAlert.Regexes", "WordAlert.ExcludePhrases",
]);

/** Splits the text box of a list into its values: one per line, none empty, trimmed unless the list keeps its spaces. labelKey says which list it is. */
export const lines = (text, labelKey) => String(text).split("\n").filter((x) => x.trim()).map((x) => (KEEPS_SPACES.has(labelKey) ? x : x.trim()));

/**
 * What a typed value becomes: { error } when it is not valid (and then no op is sent), { ops: [] } when nothing
 * changes, else { ops, value } with the op that sets it (unset when the box is empty and the file writes the setting).
 * raw is what the control gave: a string for text and numbers, a boolean, a list, or an object.
 */
export function opsForChange(field, raw, labels) {
  const prop = field.prop;
  let value = raw;
  if (field.control === "number") {
    const text = typeof raw === "string" ? raw.trim() : raw;
    const error = validators(prop, labels)(text);
    if (error) return { error };
    value = text === "" || text == null ? "" : Number(text);
  } else if (field.control === "select") {
    const error = validators(prop, labels)(raw);
    if (error) return { error };
  } else if (field.control === "text" || field.control === "longtext") {
    const error = validators(prop, labels)(raw);
    if (error) return { error };
  }
  const empty = value === "" || value == null || (Array.isArray(value) && !value.length) || (isObject(value) && !Object.keys(value).length);
  if (empty) return field.written ? { ops: [{ op: "unset", path: field.path }], value: undefined } : { ops: [], value: undefined };
  return { ops: [{ op: "set", path: field.path, value }], value };
}

/**
 * What a field has written so far. A field is drawn once and then edited many times, so whether the file holds its
 * setting changes with each op it sends: clearing a box unsets only what an earlier change set.
 */
export function trackWrites(field, labels) {
  let written = !!field.written; // the draft has the value
  let queued = false; // a change that is not in the draft yet (waiting, refused, held) is in the box
  const note = (ops) => {
    for (const op of ops) if (op.path && same(op.path, field.path)) written = op.op === "set";
  };
  return {
    get written() {
      return written;
    },
    /** opsForChange for the value now typed. */
    change(raw) {
      const r = opsForChange({ ...field, written: written || queued }, raw, labels);
      if (!r.error) {
        note(r.ops);
        queued = false; // this change goes after the waiting one
      }
      return r;
    },
    /** Back to the default: the setting is taken out of the file when the file writes it, else the default is set. */
    reset() {
      if (written || queued) {
        queued = false;
        const ops = [{ op: "unset", path: field.path }];
        note(ops);
        return { ops, value: undefined };
      }
      return this.change(field.default);
    },
    /** The field was reverted: it is written now only when the running config writes it. */
    reverted(runningWritten) {
      written = !!runningWritten;
      queued = false;
    },
    /** A revert was asked for. Returns settle(ok): the field counts as reverted once the program has taken the request. */
    revert(runningWritten) {
      return (ok) => {
        if (ok) this.reverted(runningWritten);
      };
    },
    /**
     * A change that is not in the draft is shown in the box again: the next change must take it back (an unset), but the
     * field does not count as written, so nothing shows a value the draft does not have. A later change clears the mark.
     */
    pending() {
      queued = true;
    },
    /** The ops of an outside change (a revert) are noted without being sent. */
    wrote(ops) {
      note(ops);
    },
  };
}

/**
 * What a secret box sends. Typing sends nothing: the secret goes out once, when the box is left with something in it, so
 * a part of a secret is never in the draft. Emptying the box, or Cancel, takes back what went out: the stored value
 * returns (revert) when there was one, else the setting is taken out (unset).
 */
export function secretBox(had, path) {
  let sent = false;
  return {
    get sent() {
      return sent;
    },
    /** The box was left with `text` in it. */
    leave(text) {
      if (text === "") return this.clear();
      sent = true;
      return { ops: [{ op: "set", path, value: text }], value: text };
    },
    /** The box was emptied, or Cancel was chosen. takeBack is true when something had gone out. */
    clear() {
      if (!sent) return { ops: [], takeBack: false };
      sent = false;
      return { ops: [had ? { op: "revert", path } : { op: "unset", path }], takeBack: true };
    },
    /** The change that was held was dropped: nothing went out. */
    forget() {
      sent = false;
    },
  };
}

/** The plural of a noun for a list of them: labels.json plurals, else the noun and "s". */
export function pluralOf(labels, noun) {
  const table = (labels && labels.plurals) || {};
  return table[noun] || noun + "s";
}

/** A copy of value with the op applied at the setting `rel` (a path inside value). set, unset, insertItem, deleteItem, moveItem. */
export function applyOpIn(value, rel, op) {
  const copy = (v) => (Array.isArray(v) ? v.slice() : isObject(v) ? { ...v } : v);
  const walk = (node, path) => {
    const out = copy(isObject(node) || Array.isArray(node) ? node : {});
    if (path.length === 0) {
      if (op.op === "insertItem") {
        const list = Array.isArray(node) ? node.slice() : [];
        list.splice(Math.min(op.index, list.length), 0, op.value);
        return list;
      }
      if (op.op === "deleteItem") {
        const list = Array.isArray(node) ? node.slice() : [];
        list.splice(op.index, 1);
        return list;
      }
      if (op.op === "moveItem") {
        const list = Array.isArray(node) ? node.slice() : [];
        const [x] = list.splice(op.from, 1);
        list.splice(op.to, 0, x);
        return list;
      }
      return node;
    }
    const [head, ...tail] = path;
    if (tail.length === 0 && (op.op === "set" || op.op === "unset")) {
      if (op.op === "set") out[head] = op.value;
      else if (Array.isArray(out)) out.splice(head, 1);
      else delete out[head];
      return out;
    }
    out[head] = walk(out[head], tail);
    return out;
  };
  return walk(value, rel);
}

/**
 * The ops that make the draft's map hold what its rows say. sent is { key: value } as the draft holds it now. The first
 * row with a name owns it: a later row with the same name is a duplicate, shown with an error and never sent, so
 * renaming or deleting one row never takes out the name another row still shows. Returns { ops, sent, duplicates }.
 */
export function mapDiff(path, sent, rows) {
  const want = {};
  const duplicates = [];
  rows.forEach((r, i) => {
    if (r.k === "") return;
    if (Object.prototype.hasOwnProperty.call(want, r.k)) duplicates.push(i);
    else want[r.k] = r.v == null ? "" : r.v;
  });
  const ops = [];
  for (const k of Object.keys(sent)) if (!has(want, k)) ops.push({ op: "unset", path: [...path, k] });
  for (const [k, v] of Object.entries(want)) if (!has(sent, k) || sent[k] !== v) ops.push({ op: "set", path: [...path, k], value: v });
  return { ops, sent: want, duplicates };
}

// ---------- Summaries and titles ----------

/** The conditions of a Builtin block that are written, in file order. The settings that say how they behave are not conditions. */
export const CONDITION_SETTINGS = Object.freeze(["Invert", "InvertResult", "FilterOnFailure"]);

export function writtenConditions(schema, fileBuiltin) {
  const props = ((schema.$defs || {}).BuiltinFilter || { properties: {} }).properties;
  return Object.keys(isObject(fileBuiltin) ? fileBuiltin : {}).filter((k) => has(props, k) && !props[k]["x-deprecated"] && !CONDITION_SETTINGS.includes(k) && fileBuiltin[k] !== null);
}

/** Conditions for which 0 is a value like any other. For every other number 0 means off. */
const ZERO_IS_A_VALUE = new Set(["AboveSignaldB", "BelowSignaldB", "MaximumDecodeErrors"]);

/** The written conditions that check something: a number at 0 is off. */
export const activeConditions = (schema, fileBuiltin) => writtenConditions(schema, fileBuiltin).filter((k) => fileBuiltin[k] !== 0 || ZERO_IS_A_VALUE.has(k));

/** "Inverted: " or "Result inverted: " before the words of a filter that is turned around, else "". */
function turnedAround(labels, options) {
  const w = (labels && labels.words) || {};
  const said = [options.Invert === true && w.inverted, options.InvertResult === true && w.resultInverted].filter(Boolean);
  return said.length ? said.map((x, i) => (i ? lowerFirst(x) : x)).join(", ") + ": " : "";
}

/** One condition in words: "Text at least 20 characters", "Has text", "Tail code is N1, N2 and 3 more". */
export function conditionSummary(schema, labels, name, value) {
  const props = ((schema.$defs || {}).BuiltinFilter || { properties: {} }).properties;
  const table = (labels && labels.summary) || {};
  const label = labelFor(labels, "BuiltinFilter", name);
  if (typeof value === "boolean") return table[value ? name : name + ":off"] || (value ? label : "Not: " + label.toLowerCase());
  const tpl = table[name];
  if (!tpl) return label;
  // The program reads a frequency of 1,000,000 or more as Hz.
  const shown = name === "Frequency" && value >= 1e6 ? value / 1e6 : value;
  const text = valueText(labels, "BuiltinFilter", name, props[name], shown);
  return fill(tpl, { value: text });
}

/** The title of a block: a condition and how many more conditions ("and 1 more condition"), or the module's own label. */
export function blockTitle(schema, labels, block, fileStep) {
  if (block.module === "Builtin" && block.kind === "Filter") {
    const b = fileStep.Filter.Builtin;
    const names = activeConditions(schema, b);
    if (!names.length) return (labels.whenEmpty && labels.whenEmpty["Filter.Builtin"]) || moduleWords(labels, "Filter", "Builtin").label;
    const first = conditionSummary(schema, labels, names[0], b[names[0]]);
    const text = first + (names.length > 1 ? " and " + num(names.length - 1) + (names.length === 2 ? " more condition" : " more conditions") : "");
    return turnedAround(labels, b) + text;
  }
  const options = (fileStep[block.kind] || {})[block.module];
  return (block.kind === "Filter" && isObject(options) ? turnedAround(labels, options) : "") + moduleWords(labels, block.kind, block.module).label;
}

/** The one-line description of a block, from its labels.json template. effective is the block's object in the effective view. */
export function blockSummary(schema, labels, block, fileStep, effective) {
  const obj = block.kind === "Redact" ? fileStep.Redact : (fileStep[block.kind] || {})[block.module];
  const empty = (labels.whenEmpty && labels.whenEmpty[block.key]) || "";
  if (block.key === "Filter.Builtin") {
    const names = activeConditions(schema, obj);
    return names.length ? turnedAround(labels, obj) + names.map((n) => conditionSummary(schema, labels, n, obj[n])).join(", ") : empty;
  }
  const tpl = labels.summary && labels.summary[block.key];
  if (!tpl) return empty || moduleWords(labels, block.kind, block.module).about;
  const props = block.def.properties || {};
  let missing = false;
  const text = tpl.replace(/\{(\w+)\}/g, (_, name, at) => {
    const prop = props[name] || {};
    const v = inForce(prop, isObject(obj) ? obj : {}, effective, name).value;
    // 0 in a count or a limit means off, which a summary does not say.
    const p = v === 0 ? { text: "", word: false } : valueParts(labels, block.defName, name, prop, v);
    if (!p.text) missing = true;
    // A choice is written with a capital ("Take out"); inside a sentence it starts with a small letter. What the person
    // typed (a prompt, a path, an address, an identifier) is shown as it is.
    const word = at > 0 && p.word ? lowerFirst(p.text) : p.text;
    return word.length > 60 ? word.slice(0, 57) + "..." : word;
  });
  if (missing) return empty || moduleWords(labels, block.kind, block.module).about;
  return (block.kind === "Filter" ? turnedAround(labels, obj) : "") + text;
}

const joinTitles = (schema, labels, blocks, fileStep) => blocks.map((b) => blockTitle(schema, labels, b, fileStep)).join(" · ");

/**
 * The title of a step: what its options say ("Has text", "Webhook"). The one place that names a step, for the Pipeline list
 * and editor, the Messages trace and its marks, on the running and on the draft side alike.
 */
export function stepTitle(schema, labels, fileStep) {
  const blocks = stepBlocks(schema, fileStep);
  return blocks.length ? joinTitles(schema, labels, blocks, fileStep) : (labels.whenEmpty && labels.whenEmpty.step) || "";
}

/** { title, summary } of a step as the file writes it. effective is the step in the effective view, or null. */
export function stepSummary(fileStep, o) {
  const { schema, labels } = o;
  const blocks = stepBlocks(schema, fileStep);
  if (!blocks.length) {
    const none = (labels.whenEmpty && labels.whenEmpty.step) || "";
    return { title: none, summary: none, blocks };
  }
  const eff = isObject(o.effective) ? o.effective : {};
  const title = joinTitles(schema, labels, blocks, fileStep);
  const summary = blocks
    .map((b) => blockSummary(schema, labels, b, fileStep, b.kind === "Redact" ? eff.Redact : (eff[b.kind] || {})[b.module]))
    .filter(Boolean)
    .join(" · ");
  return { title, summary, blocks };
}

// ---------- The step list ----------

/**
 * The steps as the page draws them. config is the answer of /api/config, status.counts.steps is `counts`.
 * The draft is shown when there is one; its steps carry their running id, so counts follow a moved step and a new
 * step has none. Steps deleted in the draft are listed apart.
 */
export function stepsView(config, o) {
  const { schema, labels } = o;
  const running = config.running || { file: {}, steps: [], yaml: { steps: [] } };
  const draft = config.draft || null;
  const view = draft || running;
  const counts = o.counts || {};
  const fileSteps = (view.file && Array.isArray(view.file.Steps) && view.file.Steps) || [];
  const runSteps = (running.file && Array.isArray(running.file.Steps) && running.file.Steps) || [];
  const effSteps = view.effective && view.effective.Steps ? view.effective.Steps : null;
  const defaults = (config.defaults && config.defaults.modules) || {};
  const runIndex = new Map((running.steps || []).map((s, i) => [s.id, i]));
  let addedAbove = []; // what the steps above the one being made add for its conditions (addedBy)
  const steps = fileSteps.map((file, i) => {
    const meta = (view.steps || [])[i] || { id: "s" + (i + 1) };
    const runningId = draft ? meta.runningId || null : meta.id;
    const ri = runningId ? runIndex.get(runningId) : undefined;
    const runningFile = ri === undefined ? undefined : runSteps[ri];
    const effective = effSteps ? effSteps[i] : null;
    const sum = stepSummary(file, { schema, labels, effective });
    const state = draft ? meta.state || "same" : "same";
    const above = addedAbove;
    addedAbove = [...new Set([...addedAbove, ...addedBy(schema, file)])].sort();
    return {
      addedAbove: above,
      id: meta.id,
      runningId,
      state,
      index: i,
      pos: i + 1,
      changed: state !== "same",
      isNew: draft ? !runningId : false,
      file,
      effective,
      runningFile,
      blocks: sum.blocks,
      kinds: stepKinds(sum.blocks),
      title: sum.title,
      summary: sum.summary,
      counts: runningId && counts[runningId] ? counts[runningId] : null,
      yaml: view.yaml && view.yaml.steps ? view.yaml.steps[i] : "",
      runningYaml: ri === undefined ? "" : ((running.yaml && running.yaml.steps) || [])[ri] || "",
      defaults,
    };
  });
  const deleted = ((draft && draft.deletedSteps) || []).map((id) => {
    const ri = runIndex.get(id);
    const file = ri === undefined ? {} : runSteps[ri];
    return { id, title: stepSummary(file, { schema, labels, effective: null }).title };
  });
  const byId = Object.fromEntries(steps.map((s) => [s.id, s]));
  const byRunningId = Object.fromEntries(steps.filter((s) => s.runningId).map((s) => [s.runningId, s]));
  return { hasDraft: !!draft, rev: view.rev, steps, deleted, byId, byRunningId, check: draft ? draft.check : null, unparsed: !!draft && draft.effective == null };
}

/** The name a trace row or a count gives a step in the draft order: "Step 1" for the step that was step 2 and moved up. */
export function stepName(view, stepId) {
  const s = view.byId[stepId] || view.byRunningId[stepId];
  return s ? { pos: s.pos, title: s.title } : { pos: stepPosition(stepId), title: "" };
}

/** The text of a step's counts, by kind: [{ text, mark }] where mark is a MARKS key for a count that needs a word. */
export function countsView(step) {
  const c = step.counts;
  if (!c || c.reached == null) return [];
  // shortcut: a step's counts are those of its first kind; the program counts a step once, as one kind. Count each kind if a step may hold two.
  const kind = step.kinds[0];
  const n = (x) => x || 0;
  if (kind === "Redact") return [];
  if (kind === "Filter") return [{ text: num(n(c.filtered)) + " filtered" }, { text: num(n(c.passed != null ? c.passed : c.reached - n(c.filtered))) + " passed", quiet: true }];
  if (kind === "Annotate") return [{ text: num(n(c.added)) + " added" }, ...(c.nothing ? [{ text: num(c.nothing) + " nothing added", quiet: true }] : [])];
  return [{ text: num(n(c.sent)) + " sent" }, ...(c.held ? [{ text: num(c.held) + " held", mark: "held" }] : []), ...(c.failed ? [{ text: num(c.failed) + " failed", mark: "failed" }] : [])];
}

// ---------- A new step ----------

/** The step object Add step inserts: one module, switched on when it has an Enabled switch that is hidden. */
export function newStepValue(schema, labels, kind, module) {
  if (kind === "Redact") return { Redact: { Enabled: true } };
  const hidden = ((labels && labels.hide) || {})[moduleKey(kind, module)] || [];
  const m = moduleDef(schema, kind, module);
  const obj = {};
  if (m && hidden.includes("Enabled") && m.def.properties && m.def.properties.Enabled) obj.Enabled = true;
  return { [kind]: { [module]: obj } };
}

/**
 * The value a new condition starts with: on for a yes or no, else the setting's default or the smallest number from 1 up
 * that it takes, as 0 turns most conditions off.
 */
export function newConditionValue(prop) {
  if (prop.type === "boolean") return true;
  if (prop.default !== undefined) return prop.default;
  if (prop.type === "integer" || prop.type === "number") return Math.max(1, prop.minimum || 0);
  if (prop.type === "array") return [];
  if (prop.type === "string") return "";
  return {};
}
