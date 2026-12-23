// The Settings page: This device, every program setting by group, Set at start, and Login and access. A program
// setting is a draft change like a step edit (POST /api/draft/ops) and takes effect at Apply; Login and access is not
// part of the draft and takes effect at once. The theme is kept in this browser only.
//
// Every change goes to the program as ops on the draft. A typed value that is not valid is kept in its box and never
// sent. Ops go one request at a time, a field's quick changes as one, and the answer's rev is the next request's rev.

import { ApiError, api } from "./api.js";
import { buildSettings, choiceValue, crossChecks, dependencies, newReceiver, startRows } from "./settingsmodel.js";
import { ready } from "./shell.js";
import { conditions, fill, loadLabels } from "./store.js";
import { announce, h, icon, notice, setZone, skeletonRows, skeletonText } from "./ui/core.js";
import { accessGroup, group, programGroups, startGroup, themeChoice } from "./ui/settings.js";

const FLUSH_MS = 400;

const shell = await ready;
const { store } = shell;
const root = shell.content;

let labels = null;
let schema = null;
let cfg = null; // the answer of /api/config
let access = null; // the answer of /api/access, or null when it could not be read
let model = null;
let ui = null; // the page's pieces, once drawn
let loaded = false;
let failure = null; // a sentence for the last write that failed in a way no field owns
let refused = []; // the ops a revision conflict refused, for Reapply

const values = new Map(); // dotted path -> the value in force in the draft, for what depends on it
const written = new Map(); // dotted path -> whether the draft file writes it (a choice with no value needs it)
const wraps = new Map(); // dotted path -> the element of a field
const held = new Map(); // dotted path -> sentence: a typed value that is not valid, never sent
const fromProgram = new Map(); // dotted path -> sentence from the program for the last refused change
const shown = new Set(); // dotted paths that carry a sentence of a check across settings
const stale = new Set(); // dotted paths of items to draw again when focus leaves them

const dot = (path) => path.join(".");
const status = () => store.getState().status;
const offline = () => !store.getState().answering;
const readonlyReason = () => {
  const s = status();
  return s && s.readOnly ? s.readOnly.reason || "the program cannot change its config" : "";
};
const currentRev = () => (cfg.draft ? cfg.draft.rev : cfg.running.rev);
const W = () => labels.settings;

// ---------- Writing ----------

let busy = 0;
let chain = Promise.resolve();
let pending = new Map(); // key -> op, in order
let timer = null;
let seq = 0;
let hold = null; // { ops: Map, needed: Set(dotted path of a secret) } ops waiting for secrets to be entered again

function enqueue(ops, opts = {}) {
  for (const op of ops) {
    const coalesce = (op.op === "set" || op.op === "unset") && op.path;
    const key = coalesce ? dot(op.path) : "op" + ++seq;
    pending.delete(key);
    pending.set(key, op);
  }
  clearTimeout(timer);
  timer = setTimeout(flush, opts.immediate ? 0 : FLUSH_MS);
}

function flush() {
  clearTimeout(timer);
  timer = null;
  if (!pending.size) return chain;
  const ops = [...pending.values()];
  pending = new Map();
  chain = chain.then(() => post(ops));
  return chain;
}

async function post(ops) {
  if (offline()) {
    failure = { text: "The program is not answering, so this change was not saved. Try again when it is back." };
    drawNotes();
    return;
  }
  busy++;
  try {
    const answer = await api.draftOps(currentRev(), ops);
    failure = null;
    cfg.draft = answer ? answer.draft : null;
    afterWrite(ops);
  } catch (err) {
    await onWriteError(err, ops);
  } finally {
    busy--;
  }
}

async function onWriteError(err, ops) {
  if (!(err instanceof ApiError)) throw err;
  const op = ops[err.index || 0];
  const target = op && op.path ? dot(op.path) : "";
  if (err.code === "rev") {
    // The draft changed under the page. Take the new one; what was typed stays in its box and goes out again with "Apply again".
    if (err.draft !== undefined) cfg.draft = err.draft;
    else await load();
    failure = { ...((labels.states && labels.states.revconflict) || { text: "The draft changed somewhere else." }), reapply: true };
    refused = ops;
    drawNotes();
    return;
  }
  if (err.code === "op" || err.code === "outside_folder" || err.code === "reference") {
    if (target && wraps.has(target)) {
      fromProgram.set(target, err.message);
      wraps.get(target).setError?.(err.message);
    } else failure = { text: err.message };
    drawNotes();
    return;
  }
  if (err.code === "secret_needed") {
    demand(err.paths || [], ops);
    return;
  }
  if (err.code === "readonly") {
    failure = { text: "Editing is off" + (err.reason ? ": " + err.reason + "." : ".") };
    drawNotes();
    await store.refreshStatus({ timeoutMs: 4000 }).catch(() => {});
    return;
  }
  if (err.code === "busy") failure = { text: "The program is applying a change. Try again in a moment." };
  else failure = { text: err.unreachable ? "The program is not answering, so this change was not saved. Try again when it is back." : err.message };
  drawNotes();
}

// ---------- Secrets that must be entered again (a destination changed) ----------

function blockSecrets(f) {
  const prefix = dot(f.path.slice(0, -1)) + ".";
  return [...wraps].filter(([k, w]) => k.startsWith(prefix) && !k.slice(prefix.length).includes(".") && w.demand).map(([k]) => k);
}

function startHold(ops, secretPaths) {
  hold = { ops: new Map(ops.map((op, i) => [op.path ? dot(op.path) : "op" + i, op])), needed: new Set(secretPaths) };
  for (const p of secretPaths) wraps.get(p)?.demand();
  drawNotes();
}

function demand(paths, ops) {
  const known = paths.map(dot).filter((p) => wraps.has(p) && wraps.get(p).demand);
  if (!known.length) {
    failure = { text: "A secret has to be entered again before this change can be saved." };
    drawNotes();
    return;
  }
  startHold(ops, known);
}

function releaseHold() {
  if (!hold) return;
  const { ops } = hold;
  for (const p of hold.needed) wraps.get(p)?.undemand?.();
  hold = null;
  enqueue([...ops.values()], { immediate: true });
}

function dropHold() {
  if (!hold) return;
  for (const p of hold.needed) wraps.get(p)?.undemand?.();
  hold = null;
}

// ---------- What the fields say ----------

/** The item of the model that holds a path: the longest item path that starts it. */
function itemFor(path) {
  const key = dot(path);
  let best = null;
  for (const g of model.groups) for (const i of g.items) if ((key === i.path || key.startsWith(i.path + ".")) && (!best || i.path.length > best.path.length)) best = i;
  return best;
}

function onOps(e) {
  const { field, value, secret } = e.detail;
  let { ops } = e.detail;
  e.stopPropagation();
  if (offline() || readonlyReason()) return;
  const key = dot(field.path);
  held.delete(key);
  fromProgram.delete(key);
  let real = value;
  if (field.choice) {
    // A choice with a word for "nothing": that word writes nothing, the others write their value.
    real = choiceValue(field, value);
    ops = real === undefined ? (written.get(key) ? [{ op: "unset", path: field.path }] : []) : [{ op: "set", path: field.path, value: real }];
    written.set(key, real !== undefined);
    if (field.choice === "none") real = real === undefined ? "" : real;
  } else if (ops.length) written.set(key, ops[0].op === "set");
  if (real !== undefined || ops.length) values.set(key, real);
  applyDependencies();
  if (hold) {
    // A secret entered again joins the held change; a new change to the address replaces the held one.
    if (secret) {
      hold.ops.set(key, ops[0]);
      if ([...hold.needed].every((k) => hold.ops.has(k))) releaseHold();
      return;
    }
    if (field.sendsto) {
      if (JSON.stringify(value) === JSON.stringify(field.value)) dropHold();
      else if (ops.length) hold.ops.set(key, ops[0]);
      if (!hold && ops.length) enqueue(ops, {});
      return;
    }
  } else if (field.sendsto && ops.length && JSON.stringify(value) !== JSON.stringify(field.value)) {
    // Only a secret that is stored (shown as "Set") has to be entered again, and not the one being typed now.
    const stored = blockSecrets(field).filter((p) => p !== key && !wraps.get(p).hasAttribute("data-demanded") && wraps.get(p).querySelector(".ui-secret-state"));
    if (stored.length) {
      startHold(ops, stored);
      return;
    }
  }
  if (ops.length) enqueue(ops, {});
}

function onInvalid(e) {
  e.stopPropagation();
  held.set(dot(e.detail.field.path), e.detail.error);
}

function onRevert(e) {
  e.stopPropagation();
  const f = e.detail.field;
  held.delete(dot(f.path));
  fromProgram.delete(dot(f.path));
  enqueue([{ op: "revert", path: f.path }], { immediate: true });
  flush().then(() => {
    const item = itemFor(f.path);
    if (item) redrawItem(item, true);
    announce(f.label + " back to the running value.");
  });
}

function onReceiverAdd(e) {
  e.stopPropagation();
  enqueue([{ op: "set", path: ["Digest", "Send", e.detail.module], value: newReceiver(schema, labels, e.detail.module) }], { immediate: true });
  flush().then(() => {
    const item = itemFor(["Digest", "Send"]);
    if (item) redrawItem(item, true);
  });
}

function onReceiverDelete(e) {
  e.stopPropagation();
  enqueue([{ op: "unset", path: ["Digest", "Send", e.detail.module] }], { immediate: true });
  flush().then(() => {
    const item = itemFor(["Digest", "Send"]);
    if (item) redrawItem(item, true);
    announce("Receiver deleted. Revert puts it back.");
  });
}

// ---------- What the settings depend on ----------

/** The settings that matter only when another is set are off, each with its one reason; the checks across settings speak. */
function applyDependencies() {
  const dep = dependencies(labels, (p) => values.get(p));
  const ro = !!readonlyReason();
  for (const g of ui.groups) {
    const why = dep.groups.get(g.id) || "";
    g.reason.textContent = why;
    g.reason.hidden = !why;
  }
  for (const g of model.groups) {
    for (const item of g.items) {
      const wrap = wraps.get(item.path);
      if (!wrap || !wrap.setOff) continue;
      const entry = dep.off.get(item.path);
      wrap.setOff(!!entry || ro);
      if (item.kind === "field" && wrap.setHint) wrap.setHint(entry && !entry.group ? entry.why : item.field.hint);
      else if (item.kind === "field") wrap.toggleAttribute("data-off", !!entry);
    }
  }
  const said = crossChecks(labels, (p) => values.get(p));
  for (const p of [...shown]) {
    if (!(p in said)) {
      shown.delete(p);
      if (!held.has(p) && !fromProgram.has(p)) wraps.get(p)?.setError?.(null);
    }
  }
  for (const [p, sentence] of Object.entries(said)) {
    if (held.has(p) || fromProgram.has(p)) continue;
    shown.add(p);
    wraps.get(p)?.setError?.(sentence);
  }
}

// ---------- Drawing ----------

function drawBanner() {
  if (!ui) return;
  const nodes = [];
  const c = conditions(store.getState(), cfg);
  const states = labels.states || {};
  const lines = cfg.draft && cfg.draft.check && Array.isArray(cfg.draft.check.lines) ? cfg.draft.check.lines : [];
  const say = (state, kind, list) => notice({ kind, text: h("div", null, h("p", { class: "label" }, state.title), h("p", null, state.text), list.map((l) => h("p", { class: "ui-key" }, l))) });
  if (c.draftunparsed) nodes.push(say(states.draftunparsed || {}, "critical", lines));
  else if (c.checkfailed && lines.length) nodes.push(say(states.checkfailed || {}, "critical", lines));
  ui.banner.replaceChildren(...nodes);
}

function drawNotes() {
  if (!ui) return;
  const nodes = [];
  if (failure) {
    const n = notice({ kind: "critical", text: h("div", null, failure.title ? h("p", { class: "label" }, failure.title) : null, h("p", null, failure.text)), action: refused.length && failure.reapply ? "Reapply" : null });
    n.addEventListener("bap:action", reapply);
    nodes.push(n);
  }
  if (hold) nodes.push(notice({ icon: "info", text: "Enter the secret again: the address changed. The change is saved when you have." }));
  ui.notes.replaceChildren(...nodes);
}

/** After a revision conflict: send the changes that were refused again, on top of the new draft. */
function reapply() {
  const ops = refused;
  refused = [];
  failure = null;
  drawNotes();
  if (ops.length) enqueue(ops, { immediate: true });
}

function drawStatusLines() {
  if (!ui) return;
  const ro = readonlyReason();
  ui.state.replaceChildren(
    ...(ro ? [h("p", { class: "ui-readonly" }, icon("lock"), h("span", null, fill(W().readonly.text, { reason: ro })))] : []),
    ...(offline() ? [h("p", { class: "ui-readonly" }, icon("alert"), h("span", null, W().offline))] : []),
  );
  // Nothing is written while the program does not answer: the boxes stay as typed, and are off.
  ui.fields.disabled = offline();
}

/** The one place that makes the element of a setting. It also tells the page about the fields it holds. */
function register(key, wrap) {
  wraps.set(key, wrap);
}

function resetModel() {
  model = buildSettings({ schema, labels, config: cfg, status: status() });
  values.clear();
  written.clear();
  for (const [k, v] of model.values) values.set(k, v);
  for (const g of model.groups) for (const i of g.items) if (i.field) written.set(i.path, !!i.field.written);
}

function programOptions() {
  const s = status();
  return {
    labels,
    readonly: !!readonlyReason(),
    offline: offline(),
    lastKnown: W().sources.lastKnown,
    status: s,
    now: (s && s.now) || new Date().toISOString(),
    supported: typeof Intl.supportedValuesOf === "function" ? Intl.supportedValuesOf("timeZone") : [],
    hasDraft: !!cfg.draft,
    register,
  };
}

/** Draws one setting again from the model (after Revert, a receiver added, or a change the program refused). */
function redrawItem(item, focus) {
  const next = buildSettings({ schema, labels, config: cfg, status: status() });
  model = next;
  for (const [k, v] of next.values) if (k === item.path || k.startsWith(item.path + ".")) values.set(k, v);
  const fresh = next.groups.flatMap((g) => g.items).find((i) => i.path === item.path);
  const old = wraps.get(item.path);
  if (!fresh || !old) return;
  for (const k of [...wraps.keys()]) if (k === item.path || k.startsWith(item.path + ".")) wraps.delete(k);
  const part = programGroups({ groups: [{ id: "x", title: "", sub: false, items: [{ ...fresh, section: null }] }] }, programOptions());
  const el = [...part.groups[0].el.children].find((x) => !x.classList.contains("ui-set-why") && x.tagName !== "H2");
  if (!el) return;
  if (part.zone) ui.zone = part.zone;
  old.replaceWith(el);
  stale.delete(item.path);
  applyDependencies();
  if (focus) (el.focusControl ? el.focusControl() : el.querySelector("input:not(:disabled), select:not(:disabled), textarea:not(:disabled), button:not(:disabled)")?.focus());
}

/** After a write: the fields that changed show their Running and Default lines. A box with the cursor in it is drawn when it is left. */
function afterWrite(ops) {
  const items = new Map();
  for (const op of ops) {
    if (op.path) {
      const item = itemFor(op.path);
      if (item) items.set(item.path, item);
    }
  }
  for (const item of items.values()) {
    const wrap = wraps.get(item.path);
    if (wrap && item.kind !== "zone" && wrap.contains(document.activeElement)) {
      stale.add(item.path);
      // The values the model holds follow the draft at once, so what depends on them is right.
      model = buildSettings({ schema, labels, config: cfg, status: status() });
      continue;
    }
    redrawItem(item, item.kind === "zone");
  }
  drawBanner();
  drawNotes();
}

function build() {
  const w = W();
  const nav = h("nav", { class: "s-nav ui-desktop-only", "aria-label": w.nav });
  const host = h("div", { class: "s-host" });
  const banner = h("div", { class: "p-banner" });
  const notes = h("div", { class: "p-notes", "aria-live": "polite" });
  const state = h("div", { class: "s-state" });
  const fields = h("fieldset", { class: "ui-fs s-fields" });
  host.append(banner, notes, state, fields);
  root.removeAttribute("aria-busy");
  root.replaceChildren(h("div", { class: "s-layout" }, nav, host));
  ui = { nav, host, banner, notes, state, fields, groups: [], links: [] };
  host.addEventListener("bap:ops", onOps);
  host.addEventListener("bap:invalid", onInvalid);
  host.addEventListener("bap:revert", onRevert);
  host.addEventListener("bap:receiver-add", onReceiverAdd);
  host.addEventListener("bap:receiver-delete", onReceiverDelete);
  host.addEventListener("bap:rows", (e) => e.stopPropagation());
  host.addEventListener("bap:secret", (e) => {
    e.stopPropagation();
    const { field, filled } = e.detail;
    if (hold && !filled) hold.ops.delete(dot(field.path));
  });
  nav.addEventListener("click", (e) => {
    const a = e.target.closest("a");
    if (!a) return;
    const t = document.getElementById(a.dataset.target);
    if (!t) return;
    e.preventDefault();
    t.scrollIntoView({ block: "start", behavior: globalThis.matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth" });
    const head = t.querySelector("h2");
    if (head) {
      head.setAttribute("tabindex", "-1");
      head.focus({ preventScroll: true });
    }
    for (const x of ui.links) x.removeAttribute("aria-current");
    a.setAttribute("aria-current", "true");
  });
}

function draw() {
  if (!ui || !root.contains(ui.host)) build();
  resetModel();
  wraps.clear();
  const parts = [];
  const device = themeChoice(labels);
  if (device) parts.push({ id: "device", title: W().device.title, el: group("device", W().device.title, device) });
  const program = programGroups(model, programOptions());
  ui.groups = program.groups;
  parts.push(...program.groups);
  parts.push({ id: "start", title: W().start.title, el: startGroup(startRows(labels, status()), labels) });
  if (access) {
    parts.push({
      id: "access",
      title: W().access.title,
      el: accessGroup({ labels, api, view: access, disabled: offline(), readonly: readonlyReason(), onSignedOut: () => globalThis.location.assign("/login") }),
    });
  }
  ui.fields.replaceChildren(h("div", { class: "ui-settings" }, parts.map((p) => p.el)));
  ui.links = parts.map((p) => h("a", { href: "#set-" + p.id, "data-target": "set-" + p.id }, p.title));
  ui.nav.replaceChildren(h("ul", null, ui.links.map((a) => h("li", null, a))));
  ui.zone = program.zone;
  drawStatusLines();
  drawBanner();
  drawNotes();
  applyDependencies();
  for (const [k, msg] of [...held, ...fromProgram]) wraps.get(k)?.setError?.(msg);
  markCurrent();
}

// The group list marks the group in view: the last one whose heading has passed under the top bar.
function markCurrent() {
  if (!ui || !ui.links.length) return;
  const top = (parseFloat(getComputedStyle(document.documentElement).getPropertyValue("--ui-topbar-h")) || 48) + 24;
  let cur = ui.links[0];
  for (const a of ui.links) {
    const t = document.getElementById(a.dataset.target);
    if (t && t.getBoundingClientRect().top - top <= 1) cur = a;
  }
  // At the very end of the page the last group is the one in view, even when it is too short to reach the top.
  if (globalThis.innerHeight + globalThis.scrollY >= document.documentElement.scrollHeight - 2) cur = ui.links[ui.links.length - 1];
  for (const a of ui.links) {
    if (a === cur) a.setAttribute("aria-current", "true");
    else a.removeAttribute("aria-current");
  }
}
let ticking = false;
globalThis.addEventListener(
  "scroll",
  () => {
    if (ticking) return;
    ticking = true;
    requestAnimationFrame(() => {
      ticking = false;
      markCurrent();
    });
  },
  { passive: true },
);

// ---------- Loading ----------

async function load() {
  try {
    if (!labels) labels = await loadLabels();
    if (!schema) schema = await api.schema();
    cfg = await api.config();
    try {
      access = await api.access();
    } catch (err) {
      if (err && err.status === 401) return;
      access = null;
    }
  } catch (err) {
    if (err && err.status === 401) return;
    const n = notice({ kind: "critical", text: h("div", null, h("p", { class: "label" }, labels ? W().loadFailed.title : "The settings could not be read"), h("p", null, err && err.message ? err.message : "")), action: "Try again" });
    n.addEventListener("bap:action", () => load());
    root.replaceChildren(n);
    ui = null;
    return;
  }
  loaded = true;
  draw();
}

// The zone every time on the page is shown in is the running one; it moves when a draft that changes it is applied.
let lastRun = null;
let lastZone = null;
function onStatus() {
  const s = status();
  if (!s) return;
  if (s.timezone !== lastZone) {
    lastZone = s.timezone;
    setZone(s.timezone);
    if (loaded && ui) draw();
  }
  if (!loaded || !ui) return;
  // A new run (the draft was applied, restored or reloaded): what is running is a different config.
  const run = s.run ? s.run.id + ":" + s.run.state : "";
  if (run !== lastRun) {
    const first = lastRun === null;
    lastRun = run;
    if (!first && s.run.state === "running" && !busy && !pending.size) load();
  }
  if (ui.zone && ui.zone.setNow && s.now) ui.zone.setNow(s.now);
  drawStatusLines();
}

store.on("draft", (data) => {
  if (!loaded || !data) return;
  const next = data.draft || null;
  const have = cfg.draft || null;
  if ((next && have && next.rev === have.rev) || (!next && !have)) return;
  cfg.draft = next;
  if (busy || pending.size || hold) return; // this page is writing: its own answer follows
  failure = null;
  draw();
});
store.on("resync", () => {
  if (loaded && !busy && !pending.size) load();
});
store.on("apply", () => {
  if (loaded && !busy && !pending.size) load();
});
store.subscribe(onStatus);

// Leaving a box sends what was typed in it. When focus goes out of a setting that changed, it is drawn again once the
// answer is in, so its Running and Default lines are there.
root.addEventListener("focusout", (e) => {
  if (!ui || !ui.host.contains(e.target)) return;
  Promise.resolve(flush()).then(() => {
    if (!stale.size || pending.size || busy) return;
    for (const path of [...stale]) {
      const wrap = wraps.get(path);
      if (wrap && wrap.contains(document.activeElement)) continue;
      const item = model.groups.flatMap((g) => g.items).find((i) => i.path === path);
      if (item) redrawItem(item, false);
    }
  });
});
globalThis.addEventListener("pagehide", () => {
  if (pending.size) flush();
});

setZone(status() ? status().timezone : "UTC");
root.setAttribute("aria-busy", "true");
root.replaceChildren(h("div", { class: "s-layout" }, h("div", { class: "ui-desktop-only" }), h("div", { class: "a-wait s-host" }, skeletonRows(3), skeletonText(6))));
onStatus();
load();
