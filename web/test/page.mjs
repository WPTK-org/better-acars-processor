// One page of the interface, run as the browser runs it: the page's own script, the real draft bar and store, a small
// document (dom.mjs), and a stand-in for the program that keeps a config and a draft. Nothing leaves this process: fetch
// answers from here and an address it does not know fails the test. All data in here is made up.

import { readFileSync } from "node:fs";
import { registerHooks } from "node:module";
import { installDom } from "./dom.mjs";

const read = (path) => JSON.parse(readFileSync(new URL(path, import.meta.url), "utf8"));
export const labels = read("../assets/labels.json");
export const schema = read("../../schema.json");

// The page scripts import the shell, which draws the frame of the whole page: here it is what openPage made.
let opened = 0;
let live = null; // what a screen reader is told: ui/core.js makes its region once, in the document of the page that spoke first
registerHooks({
  resolve(specifier, context, next) {
    if (specifier === "./shell.js" && /\/js\/(messages|pipeline|replay|settings)\.js\?/.test(context.parentURL || "")) {
      return { url: "data:text/javascript,export const ready = Promise.resolve(globalThis.testShell);//" + opened, shortCircuit: true };
    }
    return next(specifier, context);
  },
});

/** Waits until fn gives something, going round the event loop: a test never waits for a length of time. */
export async function until(fn, what = "what the test waits for") {
  const end = Date.now() + 5000;
  for (;;) {
    const got = fn();
    if (got) return got;
    if (Date.now() > end) throw new Error("never came: " + what);
    await new Promise((r) => setTimeout(r, 1));
  }
}
/**
 * Lets everything that is ready run: the answers on their way, and what the page puts off with a timer of no delay. Such
 * timers run in the order they were set, so one that is set here runs after those of the page. A timer that runs may set
 * another one, so this goes round a few times.
 */
export async function settled() {
  for (let round = 0; round < 3; round++) {
    await new Promise((r) => setTimeout(r, 0));
    for (let i = 0; i < 20; i++) await new Promise((r) => setImmediate(r));
  }
}

const SECRETS = new Set(["AccessToken", "APIKey", "Token", "URLs"]);
/** The file as the program shows it: a secret says only that it is set. */
function masked(v, key) {
  if (Array.isArray(v)) return v.map((x) => masked(x, key === "URLs" ? key : undefined)); // a list of secrets
  if (SECRETS.has(key)) return typeof v === "string" && /^(\$\{|file:)/.test(v) ? v : { $secret: "set" };
  if (v && typeof v === "object") return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, masked(x, k)]));
  return v;
}

/**
 * The program as far as the pages need it. file is the running config. It has:
 *   running, draft ({ rev, file } or null), status, records, replay   what it holds; a test may change them
 *   requests            every request it got: { method, path, body }
 *   ids                 the id of each step of the draft, when a test gives them (n1 for an added one) or a step was moved; else s1 to sn
 *   next(path, fn)      the next request for path is answered by fn: { status, body }, "offline", or nothing to go on as usual
 *   ops()               the ops of every draft request, as "Key=value" (or the op's name) per request
 *   writeDraft(change)  another tab writes the draft: change(file) edits it; the draft event is sent unless quiet
 *   runDraft()          a job puts the draft into force: a new run, a new revision, no draft, and the events of it unless quiet
 *   send(name, data)    an event of the stream
 */
export function program(file, over = {}) {
  let count = 0;
  let stream = null;
  const hooks = [];
  const p = {
    running: { rev: "run1", file },
    draft: null,
    changes: null, // the change list of the draft, when a test gives one
    ids: null,
    records: [],
    replay: { job: null, result: null },
    requests: [],
    status: {
      run: { id: 1, state: "running", startedAt: "2026-12-23T08:00:00Z", lines: [] },
      files: { config: "/data/config.yaml", draft: "/data/config.draft.yaml", previousExists: true, draftExists: true, changedOnDisk: false },
      sources: [], counts: {}, warnings: [], apply: null, replay: null, readOnly: null, recording: {}, timezone: "UTC", now: "2026-12-23T12:00:00Z", ...over,
    },
    next: (path, fn) => hooks.push({ path, fn }),
    /** For next: the program does what it is asked, and its answer is lost. */
    lost: (body) => (doOps(body), "offline"),
    ops: () => p.requests.filter((r) => r.path === "/api/draft/ops").map((r) => r.body.ops.map((o) => (o.op === "set" ? o.path.at(-1) + "=" + (typeof o.value === "object" ? JSON.stringify(o.value) : o.value) : o.op + (o.path ? " " + o.path.at(-1) : ""))).join(", ")),
    send: (name, data) => stream && stream[name] && stream[name](data),
    connect: (handlers) => ((stream = handlers), { close() {} }),
    config: () => ({ running: side(p.running, false), draft: p.draftView(), defaults: { settings: {}, modules: {} } }),
    draftView: () =>
      p.draft && {
        ...side(p.draft, true),
        savedAt: p.draft.savedAt,
        deletedSteps: [],
        check: p.draft.check || { ok: true, exit: 0, lines: [] },
        changes: p.changes || [{ kind: "set", path: ["Steps", 0, "Filter", "Builtin", "MinTextLength"], stepId: "s1", from: 5, to: 6 }],
      },
    writeDraft(change, quiet) {
      const next = structuredClone((p.draft || p.running).file);
      change(next);
      p.draft = { rev: "d" + ++count, savedAt: new Date(Date.parse("2026-12-23T12:00:00Z") + count * 1000).toISOString(), file: next };
      if (!quiet) p.send("draft", { draft: p.draftView() });
    },
    runDraft(kind = "apply", quiet) {
      const n = ++count;
      p.ids = null;
      if (p.draft && kind === "apply") {
        p.running = { file: p.draft.file };
        p.draft = null;
      }
      p.running = { ...p.running, rev: "run" + n + "x" };
      p.status = { ...p.status, run: { ...p.status.run, id: p.status.run.id + 1 } };
      p.status.apply = { id: "j" + n, kind, state: "done", stage: 4, stages: ["a", "b", "c", "d"], lines: [], changes: 1, startedAt: "2026-12-23T12:30:00Z", stageStartedAt: "2026-12-23T12:30:00Z", endedAt: "2026-12-23T12:30:02Z", runningSince: "2026-12-23T12:30:02Z" };
      if (quiet) return;
      p.send("status", p.status);
      if (kind === "apply") p.send("draft", { draft: null });
      p.send("apply", { apply: p.status.apply });
    },
  };
  const side = (f, isDraft) => ({
    rev: f.rev,
    file: masked(f.file),
    effective: masked(f.file),
    steps: (f.file.Steps || []).map((_, i) => {
      const id = (isDraft && p.ids && p.ids[i]) || "s" + (i + 1);
      return { id, ...(isDraft ? { runningId: id[0] === "s" ? id : null, state: id[0] === "s" ? "changed" : "added" } : {}) };
    }),
    yaml: { steps: (f.file.Steps || []).map((s) => JSON.stringify(masked(s))) },
  });
  function doOps({ rev, ops }) {
    if (rev !== (p.draft || p.running).rev) return { status: 409, body: { error: "rev", draft: p.draftView() } };
    p.writeDraft((f) => {
      for (const o of ops) {
        if (o.op === "setStepYAML") {
          f.Steps[o.index] = JSON.parse(o.yaml);
          continue;
        }
        if (o.op === "moveStep") {
          p.ids ||= f.Steps.map((_, i) => "s" + (i + 1));
          p.ids.splice(o.to, 0, ...p.ids.splice(o.from, 1));
          f.Steps.splice(o.to, 0, ...f.Steps.splice(o.from, 1));
          continue;
        }
        if (o.op.endsWith("Item")) {
          const list = o.path.reduce((at, k) => (at[k] ??= []), f);
          if (o.op === "insertItem") list.splice(o.index, 0, o.value);
          else if (o.op === "deleteItem") list.splice(o.index, 1);
          else list.splice(o.to, 0, ...list.splice(o.from, 1));
          continue;
        }
        const from = o.op === "revert" ? o.path.reduce((at, k) => (at == null ? at : at[k]), p.running.file) : o.value;
        const parent = o.path.slice(0, -1).reduce((at, k) => (at[k] ??= {}), f);
        if (from === undefined) delete parent[o.path.at(-1)];
        else parent[o.path.at(-1)] = from;
      }
    }, true);
    return { status: 200, body: { draft: p.draftView() } };
  }
  const routes = {
    "/api/schema": () => schema,
    "/api/config": () => p.config(),
    "/api/status": () => p.status,
    "/api/access": () => ({}),
    "/api/replay": () => p.replay,
    "/api/replay/rows": () => ({ total: 0, rows: [] }),
    "/api/messages": () => ({ kept: p.records.length, keptAttention: 0, attentionCap: 100, total: p.records.length, since: "2026-12-23T08:00:00Z", messages: p.records }),
    "/assets/labels.json": () => labels,
  };
  p.fetch = async (path, init = {}) => {
    const method = init.method || "GET";
    const body = init.body ? JSON.parse(init.body) : undefined;
    p.requests.push({ method, path, body });
    const at = hooks.findIndex((x) => x.path === path);
    let answer = at < 0 ? undefined : await hooks.splice(at, 1)[0].fn(body);
    if (answer === "offline") throw new TypeError("no answer");
    if (!answer && path === "/api/draft/ops") answer = doOps(body);
    const route = routes[path.split("?")[0]];
    if (!answer && route) answer = { status: 200, body: route() };
    if (!answer) throw new Error("the stand-in for the program does not know " + method + " " + path);
    const text = JSON.stringify(answer.body);
    return { ok: answer.status < 300, status: answer.status, text: async () => text, json: async () => JSON.parse(text) };
  };
  return p;
}

/**
 * Opens a page over the program p: name is "pipeline", "messages", "replay" or "settings". Returns { document, window, store, bar,
 * content, errors, box(key), wrap(key), said(), leave(), close() }. said is what a screen reader is told, box finds the control of the setting with that key, leave takes
 * focus out of every box, press(el, while) presses the pointer on el, runs while, and lets go, errors holds what the page wrote to the console.
 */
export async function openPage(p, name, query = "") {
  opened++;
  live ||= globalThis.document ? globalThis.document.getElementById("ui-live") : null;
  const { document, window } = installDom("http://127.0.0.1:15580/" + name + query);
  globalThis.fetch = p.fetch;
  const errors = [];
  console.error = (...a) => errors.push(a.map((x) => (x && x.stack) || String(x)).join(" "));
  const { createStore } = await import("../assets/js/store.js");
  const { mountDraftBar } = await import("../assets/js/ui/draftbar.js");
  const { createPress } = await import("../assets/js/press.js");
  const store = createStore({ api: { session: async () => ({ state: "in" }), status: async () => structuredClone(p.status) }, events: p.connect });
  const main = document.createElement("main");
  main.id = "main";
  const head = document.createElement("div");
  head.className = "a-head";
  const content = document.createElement("div");
  const docked = document.createElement("div");
  const phone = document.createElement("div");
  main.append(head, content);
  document.body.append(main, docked, phone);
  await store.start();
  const press = createPress();
  press.attach(window, document);
  const draftbar = mountDraftBar({ store, docked, phone, press });
  globalThis.testShell = { store, main, content, draftbar, press, setDraftSources() {} };
  await import("../assets/js/" + name + ".js?" + opened);
  await until(() => content.children.length && !content.hasAttribute("aria-busy"), "the page");
  const wrap = (key) => content.querySelector('.ui-field[data-key="' + key + '"]');
  return {
    document, window, store, bar: draftbar, barEl: docked, content, errors, wrap,
    box: (key) => wrap(key) && wrap(key).querySelector("input, textarea, select"),
    button: (name2, root = document) => root.querySelectorAll("button").find((b) => b.textContent.trim() === name2) || null,
    said: () => (live || document.getElementById("ui-live") || { textContent: "" }).textContent,
    leave: () => document.body.focus(),
    /** A press as a browser makes it: a click comes only when the element that was pressed is still on the page. */
    async press(el, meanwhile) {
      window.dispatchEvent(Object.assign(new Event("pointerdown"), { buttons: 1 }));
      await meanwhile();
      const there = document.body.contains(el);
      window.dispatchEvent(new Event("pointerup"));
      if (there) el.click();
      await settled();
      return there;
    },
    close() {
      store.stop();
      draftbar.destroy();
    },
  };
}
