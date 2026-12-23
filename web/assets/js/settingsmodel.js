// The data side of the Settings page: which setting sits in which group, the value in force of each, what is off and why,
// the time zone list, the receivers of the digest and the words of "Set at start". No DOM in here, so a test can feed it
// any answer. The page that draws it is ui/settings.js, and the page script that writes is settings.js.
//
// Groups and the sentences of the page are in labels.json: groups.settings (the groups and their settings, each by its
// dotted path from the config root), settings.rules (what is off, and the one reason), settings.why (an explanation
// under a setting). A setting that no group names is listed under "Other settings" so it can still be reached, and a Go
// test fails when that list is not empty.

import { deref, fieldsFor, humanize, moduleDef, moduleKey, modulesOf, newStepValue, same } from "./model.js";
import { fill } from "./store.js";

const isObject = (v) => !!v && typeof v === "object" && !Array.isArray(v);
const has = (o, k) => isObject(o) && Object.prototype.hasOwnProperty.call(o, k);
const at = (obj, path) => path.reduce((a, k) => (isObject(a) ? a[k] : undefined), obj);

/** The roots of the config that hold program settings: the settings block and the digest. */
export const ROOTS = Object.freeze(["ACARSProcessorSettings", "Digest"]);

/** The time of day a digest is sent at: HH:MM, 24-hour. */
export const TIME_PATTERN = "^([01]\\d|2[0-3]):[0-5]\\d$";

// ---------- The schema side ----------

/** The groups of labels.json, as { id, title, sub, paths }. */
export function groupList(labels) {
  const list = (labels && labels.groups && labels.groups.settings) || [];
  return list.map((g) => ({ id: g.id, title: g.title, sub: !!g.sub, paths: [...g.paths] }));
}

/** { path, parentPath, key, prop, parent: { name, def } } for a dotted path from the config root, or null. */
export function resolve(schema, dotPath) {
  const segs = String(dotPath).split(".");
  let cur = { name: "Config", def: (schema.$defs || {}).Config || {} };
  for (const s of segs.slice(0, -1)) {
    const prop = (cur.def.properties || {})[s];
    if (!prop) return null;
    cur = deref(schema, prop);
  }
  const key = segs[segs.length - 1];
  const prop = (cur.def.properties || {})[key];
  if (!prop) return null;
  return { path: segs, parentPath: segs.slice(0, -1), key, prop, parent: cur };
}

/**
 * Every setting a person can change that is not a step: the leaves under the program settings and the digest. A leaf is
 * a plain value, a list, or an object that is made of modules (the digest's receivers). Deprecated names are left out.
 */
export function settingLeaves(schema) {
  const out = [];
  const config = (schema.$defs || {}).Config || {};
  const walk = (path, node) => {
    const d = deref(schema, node);
    if (!d.def.properties || d.def["x-modules"]) {
      out.push(path.join("."));
      return;
    }
    for (const [key, prop] of Object.entries(d.def.properties)) if (!prop["x-deprecated"]) walk([...path, key], prop);
  };
  for (const root of ROOTS) if (config.properties && config.properties[root]) walk([root], config.properties[root]);
  return out;
}

// ---------- Value in force ----------

/** The text of the zone as a person reads it: "America/New_York" as "America/New York". */
export const zoneText = (z) => String(z || "UTC").replace(/_/g, " ");

const TIMEZONE = "ACARSProcessorSettings.Timezone";
const RECEIVERS = "Digest.Send";

/** What the config holds for one setting: the draft when there is one, else the running config. */
function viewOf(config) {
  const running = (config && config.running) || { file: {}, effective: {}, rev: "" };
  const draft = (config && config.draft) || null;
  return { running, view: draft || running, defaults: (config && config.defaults && config.defaults.settings) || null };
}

/**
 * A setting that has no value of its own to say "nothing" with is a choice with a word for it: a log colour that is on,
 * off or left to the program ("Automatic"), a digest that is daily, weekly or not sent. The control holds words (auto, on,
 * off, none) and choiceValue maps the word back to what is written: undefined means the setting is left out of the file.
 */
export function choiceValue(f, word) {
  if (f.choice === "boolean") return word === "on" ? true : word === "off" ? false : undefined;
  return word === "none" ? undefined : word;
}
const boolWord = (v) => (v === true ? "on" : v === false ? "off" : "auto");
const noneWord = (v) => (v === "" || v == null ? "none" : v);

function emptyChoice(f, labels, fileObj, runObj) {
  const written = (obj) => (has(obj, f.key) && obj[f.key] !== null ? obj[f.key] : null);
  const auto = labels && labels.whenEmpty ? labels.whenEmpty[f.labelKey] : null;
  const none = labels && labels.settings && labels.settings.noneWord ? labels.settings.noneWord[f.labelKey] : null;
  if (auto && f.prop.type === "boolean" && !f.hasDefault) {
    f.options = [
      { value: "auto", label: auto },
      { value: "on", label: "On" },
      { value: "off", label: "Off" },
    ];
    f.value = boolWord(written(fileObj));
    f.written = written(fileObj) !== null;
    f.running = boolWord(written(runObj));
    f.default = "auto";
    f.choice = "boolean";
  } else if (none && f.control === "select" && !f.hasDefault) {
    f.options = [{ value: "none", label: none }, ...f.options];
    f.value = noneWord(f.value);
    f.running = noneWord(f.running);
    f.default = "none";
    f.choice = "none";
  } else return f;
  f.control = "select";
  f.hasRunning = true;
  f.changed = f.value !== f.running;
  f.hasDefault = true;
  return f;
}

/** The field of one setting, made by model.js from the schema, the file, the effective values and the running config. */
function leafField(o, dot) {
  const r = resolve(o.schema, dot);
  if (!r) return null;
  const { view, running, defaults } = o.state;
  const fileObj = at(view.file, r.parentPath);
  const runObj = at(running.file, r.parentPath);
  let effective = view.effective ? at(view.effective, r.parentPath) : undefined;
  // A draft that does not load has no effective view: the file plus the program's own defaults stand in for it.
  if (!view.effective && defaults && r.parentPath[0] === ROOTS[0]) effective = at(defaults, r.parentPath.slice(1));
  const f = fieldsFor({
    schema: o.schema, labels: o.labels, def: r.parent.def, prefix: r.parent.name, path: r.parentPath, file: fileObj, effective, running: runObj,
    hasRunning: true, only: [r.key], hide: [], moduleKey: "",
  })[0];
  if (!f) return null;
  const why = o.labels.settings && o.labels.settings.why ? o.labels.settings.why[f.labelKey] || o.labels.settings.why[dot] : "";
  if (why) f.hint = why;
  if (dot === "Digest.Time") f.prop = { ...f.prop, pattern: TIME_PATTERN };
  return emptyChoice(f, o.labels, fileObj, runObj);
}

/** The receivers written under the digest: one per module, with the fields of that module. */
function receiversOf(o) {
  const { view, running } = o.state;
  const fileSend = at(view.file, ["Digest", "Send"]);
  const runSend = at(running.file, ["Digest", "Send"]);
  const effSend = view.effective ? at(view.effective, ["Digest", "Send"]) : undefined;
  const modules = modulesOf(o.schema, "Send");
  const rows = [];
  for (const module of modules) {
    if (!isObject(fileSend) || !has(fileSend, module) || fileSend[module] === null) continue;
    const m = moduleDef(o.schema, "Send", module);
    if (!m) continue;
    const words = (o.labels.modules || {})["Send." + module] || {};
    const run = isObject(runSend) && isObject(runSend[module]) ? runSend[module] : undefined;
    rows.push({
      module,
      label: words.label || module,
      fields: fieldsFor({
        schema: o.schema, labels: o.labels, def: m.def, prefix: m.name, path: ["Digest", "Send", module], file: isObject(fileSend[module]) ? fileSend[module] : {},
        effective: effSend && isObject(effSend[module]) ? effSend[module] : undefined, running: run, hasRunning: run !== undefined, only: null, hide: [],
        moduleKey: moduleKey("Send", module),
      }),
    });
  }
  const present = new Set(rows.map((r) => r.module));
  const choices = modules.filter((m) => !present.has(m)).map((m) => ({ value: m, label: ((o.labels.modules || {})["Send." + m] || {}).label || m }));
  const runModules = modules.filter((m) => isObject(runSend) && has(runSend, m) && runSend[m] !== null);
  return { rows, choices, running: runModules.map((m) => ((o.labels.modules || {})["Send." + m] || {}).label || m), changed: !same(fileSend === undefined ? null : fileSend, runSend === undefined ? null : runSend) };
}

/** The value of a new receiver, as Add receiver writes it. */
export function newReceiver(schema, labels, module) {
  return newStepValue(schema, labels, "Send", module).Send[module];
}

/** The part of a group a setting sits in, when it is more than two levels down: { key, label, last } or null. */
function sectionOf(o, parentPath) {
  if (parentPath.length < 3) return null;
  const r = resolve(o.schema, parentPath.join("."));
  if (!r) return null;
  const last = parentPath[parentPath.length - 1];
  return { key: parentPath.join("."), last, label: (o.labels.labels || {})[r.parent.name + "." + r.key] || humanize(last) };
}

/** The zone the draft holds and the one that is running. */
function zoneOf(o) {
  const { view, running } = o.state;
  const pick = (cfg) => {
    const file = at(cfg.file, ["ACARSProcessorSettings", "Timezone"]);
    const eff = cfg.effective ? at(cfg.effective, ["ACARSProcessorSettings", "Timezone"]) : undefined;
    return (typeof file === "string" && file) || (typeof eff === "string" && eff) || "UTC";
  };
  const draftZone = pick(view);
  const runZone = (o.status && o.status.timezone) || pick(running);
  const written = typeof at(view.file, ["ACARSProcessorSettings", "Timezone"]) === "string" && !!at(view.file, ["ACARSProcessorSettings", "Timezone"]);
  return { value: draftZone, running: runZone, changed: draftZone !== runZone, written, default: "UTC", labelKey: "ACARSProcessorSettings.Timezone", path: ["ACARSProcessorSettings", "Timezone"] };
}

/**
 * The settings as the page draws them. o: { schema, labels, config (the answer of /api/config), status }.
 * Returns { groups: [{ id, title, sub, items: [{ path, kind, field | zone | receivers }] }], values, other }.
 *   kind "field"     a control of fields.js (field)
 *   kind "zone"      the time zone list (zone)
 *   kind "receivers" the digest's receivers (receivers)
 * values holds the value in force of every setting by dotted path, for dependencies. other lists settings in no group.
 */
export function buildSettings(o) {
  const state = viewOf(o.config);
  const ctx = { schema: o.schema, labels: o.labels, state, status: o.status };
  const values = new Map();
  const seen = new Set();
  const groups = groupList(o.labels).map((g) => {
    const items = [];
    for (const dot of g.paths) {
      seen.add(dot);
      if (dot === TIMEZONE) {
        const zone = zoneOf(ctx);
        values.set(dot, zone.value);
        items.push({ path: dot, kind: "zone", zone });
      } else if (dot === RECEIVERS) {
        const receivers = receiversOf(ctx);
        values.set(dot, receivers.rows.map((r) => r.module));
        items.push({ path: dot, kind: "receivers", receivers });
      } else {
        const field = leafField(ctx, dot);
        if (!field) continue;
        values.set(dot, field.choice === "none" ? choiceValue(field, field.value) ?? "" : field.value);
        items.push({ path: dot, kind: "field", field, section: g.sub ? sectionOf(ctx, field.path.slice(0, -1)) : null });
      }
    }
    return { id: g.id, title: g.title, sub: g.sub, items };
  });
  const other = settingLeaves(o.schema).filter((p) => !seen.has(p));
  if (other.length) {
    groups.push({ id: "other", title: "Other settings", sub: false, items: other.map((dot) => ({ path: dot, kind: "field", field: leafField(ctx, dot), section: null })).filter((i) => i.field) });
    for (const i of groups[groups.length - 1].items) values.set(i.path, i.field.value);
  }
  return { groups, values, other };
}

// ---------- What is off, and why ----------

function active(rule, v) {
  if ("is" in rule) return typeof rule.is === "boolean" ? !!v === rule.is : v === rule.is;
  if ("not" in rule) return v !== rule.not;
  if ("notIn" in rule) return !rule.notIn.includes(v);
  if (rule.empty) return v == null || v === "" || (Array.isArray(v) && !v.length);
  return false;
}

/**
 * The settings that matter only when another is set are off, with their reason. valueOf(dottedPath) is the value in force
 * (the draft's). Returns { off: Map(path -> { why, group, id }), groups: Map(group id -> the group's one reason) }. The first
 * rule that switches a setting off decides its reason; a rule with a group says its reason once for the whole group.
 */
export function dependencies(labels, valueOf) {
  const rules = (labels && labels.settings && labels.settings.rules) || [];
  const off = new Map();
  const groups = new Map();
  for (const r of rules) {
    if (!active(r, valueOf(r.path))) continue;
    for (const p of r.off) if (!off.has(p)) off.set(p, { why: r.why, group: r.group || null, id: r.id });
    if (r.group && !groups.has(r.group)) groups.set(r.group, r.why);
  }
  return { off, groups };
}

/** A digest of a day needs two days kept; one of a week needs eight (the program's own check says the same). */
const KEEP_NEEDED = Object.freeze({ daily: 2, weekly: 8 });

/**
 * Sentences for settings that are wrong only together: a digest that counts more days than the database keeps.
 * Returns { dottedPath: sentence } for each setting the sentence belongs under.
 */
export function crossChecks(labels, valueOf) {
  const out = {};
  const words = (labels && labels.settings && labels.settings.validation) || {};
  const schedule = valueOf("Digest.Schedule");
  const need = KEEP_NEEDED[schedule];
  const days = Number(valueOf("ACARSProcessorSettings.Database.RetentionDays"));
  const on = !!valueOf("ACARSProcessorSettings.Database.Enabled");
  if (need && on && days !== 0 && Number.isFinite(days) && days < need) {
    const sentence = fill(words.retention || "", { schedule, need });
    out["Digest.Schedule"] = sentence;
    out["ACARSProcessorSettings.Database.RetentionDays"] = sentence;
  }
  return out;
}

// ---------- The time zone list ----------

/** "UTC+01:00", "UTC\u221205:00": the offset a zone has at the moment `at` (a Date or an ISO time). */
export function zoneOffset(zone, at_) {
  if (zone === "UTC") return "UTC+00:00";
  const when = at_ instanceof Date ? at_ : new Date(at_ || Date.now());
  try {
    const p = new Intl.DateTimeFormat("en-US", { timeZone: zone, timeZoneName: "longOffset" }).formatToParts(when).find((x) => x.type === "timeZoneName");
    const v = p ? p.value.replace("GMT", "") : "";
    return "UTC" + (v ? v.replace("-", "\u2212") : "+00:00");
  } catch {
    return "UTC+00:00";
  }
}

/**
 * The zones to choose from: UTC first, then every city zone the browser knows (Intl.supportedValuesOf), each with the
 * offset it has now. `current` is kept in the list even when the browser does not list it, so the choice in force shows.
 */
export function zoneChoices(supported, at_, current) {
  const names = (Array.isArray(supported) ? supported : []).filter((z) => z.includes("/"));
  const all = ["UTC", ...names];
  if (current && !all.includes(current)) all.push(current);
  return all.map((zone) => ({ zone, name: zoneText(zone), offset: zoneOffset(zone, at_), q: (zone + " " + zoneText(zone)).toLowerCase() }));
}

/** The zones that match what was typed in the filter. */
export function zoneMatches(choices, query) {
  const q = String(query || "").trim().toLowerCase();
  return q ? choices.filter((c) => c.q.includes(q)) : choices;
}

// ---------- Set at start ----------

/** The rows of "Set at start": what the program was told when it started, in words, from status.startOnly. */
export function startRows(labels, status) {
  const words = (labels && labels.settings && labels.settings.start) || {};
  return ((status && status.startOnly) || []).map((x) => ({
    key: x.key,
    label: (words.labels && words.labels[x.key]) || x.key,
    value: x.value,
    empty: !x.value,
    emptyText: (words.empty && (words.empty[x.key] || words.empty.default)) || "",
    setBy: (words.setBy && words.setBy[x.setBy]) || "",
    about: x.about || "",
  }));
}
