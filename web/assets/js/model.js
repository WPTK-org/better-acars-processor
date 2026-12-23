// The view model: what the pages draw, made from what the API sends. No DOM in here, so a test can feed it any answer.
// This file holds the records part (Messages); later pages add their own parts beside it.
//
// Where the API and the mockups' data differ, the API wins and this file maps it:
//   - step ids are "stepId" in a trace row and an outcome; the position the page shows is worked out from "s<k>"
//   - a record's distance is in nautical miles ("dist")
//   - a send row's "result" may be killed or refused, and an annotate row's failed (with its text in "detail")
//   - an outcome's "unchecked" is a list of step ids, a filter row's "unchecked" a flag
//   - a record the draft preview did not cover has no "draft": it gets draftMark "notpreviewed"

import { fill } from "./store.js";

/** The outcome states the API sends for a record on the Messages page, in the order the filter lists them. */
export const OUTCOME_STATES = Object.freeze(["sent", "filtered", "failed", "held", "waiting", "finished", "wouldsend"]);

/** Every state of a trace row the API sends, by kind. The page needs a word and an icon for each (MARKS). */
export const ROW_RESULTS = Object.freeze({
  filter: ["passed", "filtered", "notreached"],
  annotate: ["added", "nothing", "skipped", "failed", "notreached"],
  redact: ["applied", "notreached"],
  send: ["sent", "failed", "held", "waiting", "killed", "refused", "wouldsend", "notreached"],
});

/** The records the program keeps: the newest this many, and the failed, held or waiting ones up to ATTENTION_CAP. */
export const RECENT_CAP = 200;
export const ATTENTION_CAP = 100;

// ---------- Words for modules and options ----------
// shortcut: the module and option words are kept here for the Messages page; they move to labels.json (labels,
// reasons, steps) when the Pipeline page fills it, and this table then only supplies the fallback.

const MODULE_WORDS = {
  Builtin: "conditions",
  Cooldown: "cooldown",
  Geofence: "area",
  LLM: "language model",
  ADSBdb: "adsbdb",
  ADSBExchange: "ADS-B Exchange",
  ADSBProviders: "ADS-B providers",
  AircraftDB: "aircraft database",
  Tar1090: "tar1090",
  FAA: "FAA",
  GroundStation: "ground station",
  Redact: "",
  JSONLines: "JSON lines",
  WebHook: "webhook",
  MQTT: "MQTT",
  NewRelic: "New Relic",
};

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

/** The title of a trace row: "Filter conditions", "Annotate tar1090", "Send to webhook", "Redact". */
export function traceTitle(row) {
  const bare = bareModule(row.module);
  const name = bare in MODULE_WORDS ? MODULE_WORDS[bare] : humanize(bare).toLowerCase();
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

/**
 * The step a mark says a record was filtered at, "at step N": the running outcome's own step, and none for a draft
 * outcome (its step ids are the draft's, and a step that moved no longer sits at that position) or an "n<k>" id.
 */
export function filteredAt(out, which) {
  if (which === "draft" || !out || (out.key !== "filtered" && out.key !== "wouldfilter")) return 0;
  return stepPosition(out.stepId);
}

const upperFirst = (s) => (s ? s.charAt(0).toUpperCase() + s.slice(1) : s);

function labelOf(labels, option) {
  const entry = labels && labels.labels ? labels.labels[option] : null;
  if (typeof entry === "string") return entry;
  if (entry && typeof entry.label === "string") return entry.label;
  return "";
}

/**
 * The reason a filter row gives: { label, reason }. The labels.json template for the option filled with the row's
 * detail when there is one; otherwise the condition's label (or its name in words) and the detail. It never shows the
 * option's key.
 */
export function filterReason(row, labels) {
  const detail = row.detail || "";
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
    title: traceTitle(row),
    result: row.result,
    markKey: row.result,
    ms: row.ms == null ? null : row.ms,
    notes: [],
    label: "",
    reason: "",
    fields: [],
    links: [],
    receiver: row.receiver || "",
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
  return "(" + n + (n === 1 ? " check" : " checks") + " not made)";
}

// ---------- Records ----------

/** A record of /api/messages as the Messages page draws it. labels is labels.json (may be null). */
export function recordRow(rec, labels) {
  const row = {
    id: rec.id,
    n: idNumber(rec.id),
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
