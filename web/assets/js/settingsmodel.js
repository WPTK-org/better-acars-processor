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
import { zoneText } from "./format.js";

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

export { zoneText };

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
/**
 * The value a setting has in force, as the rest of the page reads it: a choice's word is mapped back to what it writes
 * (a "none" choice reads "" for nothing, a boolean choice true, false or undefined for automatic). One function for the
 * model that is built and for a change the person makes, so the two never differ.
 */
export function valueInForce(f, word = f.value) {
  if (!f.choice) return word;
  const v = choiceValue(f, word);
  return f.choice === "none" && v === undefined ? "" : v;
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

/** The receivers a Send block holds: the ones that are not null, or null when there are none (an empty block is none). */
function kept(send) {
  if (!isObject(send)) return null;
  const left = Object.entries(send).filter(([, v]) => v !== null && v !== undefined);
  return left.length ? Object.fromEntries(left) : null;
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
  return { rows, choices, running: runModules.map((m) => ((o.labels.modules || {})["Send." + m] || {}).label || m), changed: !same(kept(fileSend), kept(runSend)) };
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
  // One way to make an item, for the named groups and for Other settings: the time zone and the receivers keep their kinds.
  const itemFor = (dot, g) => {
    seen.add(dot);
    if (dot === TIMEZONE) {
      const zone = zoneOf(ctx);
      values.set(dot, zone.value);
      return { path: dot, kind: "zone", zone };
    }
    if (dot === RECEIVERS) {
      const receivers = receiversOf(ctx);
      values.set(dot, receivers.rows.map((r) => r.module));
      return { path: dot, kind: "receivers", receivers };
    }
    const field = leafField(ctx, dot);
    if (!field) return null;
    values.set(dot, valueInForce(field));
    return { path: dot, kind: "field", field, section: g.sub ? sectionOf(ctx, field.path.slice(0, -1)) : null };
  };
  const groups = groupList(o.labels).map((g) => ({ id: g.id, title: g.title, sub: g.sub, items: g.paths.map((dot) => itemFor(dot, g)).filter(Boolean) }));
  const other = settingLeaves(o.schema).filter((p) => !seen.has(p));
  if (other.length) {
    const rest = { sub: false };
    groups.push({ id: "other", title: o.labels.settings.other, sub: false, items: other.map((dot) => itemFor(dot, rest)).filter(Boolean) });
  }
  return { groups, values, other };
}

/**
 * The labels a field is checked with. A setting can have its own sentence for a typed value that is not valid: the time
 * of a digest says HH:MM where every other pattern says the general one.
 */
export function labelsFor(field, labels) {
  const words = labels.settings.validation;
  return field.path.join(".") === "Digest.Time" ? { ...labels, validation: { ...labels.validation, pattern: words.time } } : labels;
}

/**
 * Is the setting at `path` being edited, so that the page does not draw it again under the person? When focus is in it, a typed
 * value in it is not valid (`held`: dotted paths), or a change to it waits to go out or was refused (`ops`).
 */
export function itemEdited(path, { focused = false, held = [], ops = [] }) {
  if (focused) return true;
  const under = (p) => p === path || p.startsWith(path + ".");
  return held.some(under) || ops.some((op) => !!op.path && under(op.path.join(".")));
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
 * rule that switches a setting off decides its reason. A rule carries a `group` when it switches off the whole of that
 * group (the digest without a database): its reason is said once, under the group's heading, and not under every setting.
 * A rule with no group says its reason under the one setting it switches off.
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

/** The ops that choose a zone: exactly one set of the Timezone setting. */
export const zoneOps = (z, zone) => [{ op: "set", path: z.path, value: zone }];
/** The ops of Reset on the zone: the setting is left out of the file when the file writes it, else set to the default. */
export const zoneResetOps = (z) => (z.written ? [{ op: "unset", path: z.path }] : [{ op: "set", path: z.path, value: z.default }]);

/** "UTC+01:00", "UTC\u221205:00": the offset a zone has at the moment `at` (a Date or an ISO time), or "" for a zone that is not known. */
export function zoneOffset(zone, at_) {
  if (zone === "UTC") return "UTC+00:00";
  const when = at_ instanceof Date ? at_ : new Date(at_ || Date.now());
  try {
    const p = new Intl.DateTimeFormat("en-US", { timeZone: zone, timeZoneName: "longOffset" }).formatToParts(when).find((x) => x.type === "timeZoneName");
    const v = p ? p.value.replace("GMT", "") : "";
    return "UTC" + (v ? v.replace("-", "\u2212") : "+00:00");
  } catch {
    return ""; // a zone the browser does not know has no offset to show
  }
}

/**
 * The zones to choose from: UTC first, then every city zone the browser knows (Intl.supportedValuesOf), each with the
 * offset it has now. `current` is kept in the list even when the browser does not list it, so the choice in force shows.
 */
export function zoneChoices(supported, at_, current) {
  const names = (Array.isArray(supported) ? supported : []).filter((z) => z.includes("/")).sort((a, b) => a.localeCompare(b, "en"));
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

// ---------- Login and access ----------

/** The reason of a refusal as a clause: no full stop at its end, so a sentence that adds one does not say two. */
const plain = (reason) => String(reason || "").replace(/[.\s]+$/, "");

/**
 * The words for an error of Login and access (w is labels.settings.access, `name` the form it came from): the sentence of that
 * form for the program's code, else the shared one (readonly, failed, offline), else the program's own message.
 */
export function accessErrorText(w, name, err, extra) {
  const own = w[name] && typeof w[name] === "object" && w[name].errors ? w[name].errors : {};
  const shared = w.errors || {};
  const t = own[err.code] || shared[err.code];
  if (t) return fill(t, { ...extra, host: err.host || "", value: err.value || "", reason: plain(err.reason) });
  return err.unreachable ? shared.offline : err.message || shared.failed;
}

/**
 * What a new answer of GET /api/access does to a list box of Login and access (the allowed host names, the trusted proxies).
 * text: what the box holds; saved: the list it was filled from or last saved; next: the list the program has now; focused:
 * the person is in the box. "same": the program has what the box was filled from. "update": the box takes the new list.
 * "mark": the box is the person's (focused, or changed since its last save), so it is kept and marked "changed elsewhere".
 * "agree": the box holds the new list already, so there is nothing to mark and the text is left as the person has it.
 */
export function boxOutcome({ text, saved, next, focused }) {
  const a = (saved || []).map(String).join("\n");
  const b = (next || []).map(String).join("\n");
  if (a === b) return "same";
  const typed = String(text).split("\n").map((x) => x.trim()).filter(Boolean).join("\n");
  if (typed === b) return "agree";
  return focused || typed !== a ? "mark" : "update";
}

/**
 * The name this page is open at, when saving `lines` would take it off the list of allowed names (the program refuses that,
 * and the page says so before it asks). "" when the list keeps it, or when it was never on the list (a name that is always allowed).
 */
export function removesCurrentHost(view, lines, host) {
  const mine = String(host || "").toLowerCase();
  if (!mine) return "";
  const had = (view.allowedHosts || []).some((x) => String(x).toLowerCase() === mine);
  const keeps = lines.some((x) => String(x).toLowerCase() === mine) || (view.alwaysAllowed || []).some((x) => String(x).toLowerCase() === mine);
  return had && !keeps ? host : "";
}

/** The group a page address names (#set-sources), or "". The address is not decoded: a group id has no escape in it. */
export function addressedGroup(hash) {
  const id = String(hash || "").slice(1);
  return /^set-[a-z-]+$/.test(id) ? id : "";
}

/**
 * One read at a time. A read asked for while one is out is not the last word of the one on its way (it may have been
 * asked before whatever calls for this one), so one more follows it; every caller that asked meanwhile gets the
 * answer of that follow-up, not of the read that was out.
 */
export function serialReads(read) {
  let loading = null;
  let queued = null;
  function load() {
    if (!loading) {
      loading = read().finally(() => {
        loading = null;
      });
      return loading;
    }
    if (!queued) {
      queued = loading
        .catch(() => {})
        .then(() => {
          queued = null;
          return load();
        });
    }
    return queued;
  }
  load.busy = () => !!loading || !!queued;
  return load;
}
