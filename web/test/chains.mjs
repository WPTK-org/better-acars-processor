// Random chains of what a person, the program and another tab do, run through the writer of opqueue.js and held against a
// model. The model knows what the page cannot see: which row, step and address each thing was typed for (_uid, _for, _addr).
// All of it is made up, and the same seed gives the same chain.

import { ApiError } from "../assets/js/api.js";
import { applyOpIn } from "../assets/js/model.js";
import { newIds, pathAfter } from "../assets/js/opqueue.js";
import { createNews, readPast, serialReads } from "../assets/js/serialreads.js";

/** Numbers from a seed (mulberry32). */
export function numbers(seed) {
  let a = seed >>> 0;
  const next = () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
  const below = (n) => Math.floor(next() * n);
  return { below, chance: (p) => next() < p, of: (list) => list[below(list.length)] };
}

const LISTS = ["Zones", "Providers"];
const isSecret = (v) => !!v && typeof v === "object" && "secret" in v;
const at = (file, path) => path.reduce((v, k) => (v == null ? undefined : v[k]), file);
/** What the page is shown: no uid, and of a secret only that it is set. */
function shown(v) {
  if (isSecret(v)) return { $secret: "set" };
  if (Array.isArray(v)) return v.map(shown);
  if (v && typeof v === "object") return Object.fromEntries(Object.entries(v).filter(([k]) => k[0] !== "_").map(([k, x]) => [k, shown(x)]));
  return v;
}
/** The objects of a part of the config that keep a secret for an address: the place of each. */
const sendersOf = (file) => [["Hook"], ...((file && file.Providers) || []).map((_, i) => ["Providers", i])].filter((p) => at(file, p));

/**
 * One chain of `length` steps. createWriter is the one of opqueue.js (or an older one). Answers what went wrong, a list of
 * sentences: none is what it should be.
 */
export async function chain(seed, createWriter, length = 30, log = null) {
  const r = numbers(seed);
  const wrong = [];
  let uids = 0;
  let typedN = 0;
  const uid = () => "u" + ++uids;
  const takenOut = new Set(); // the steps the person deleted: what is typed in one is gone with it
  const typed = new Map(); // token -> { n, reached, over, told }: what was typed
  typed.set("none", { told: true });
  const token = (what) => {
    const t = what + ++typedN;
    typed.set(t, { n: typedN });
    return t;
  };
  const say = (text) => {
    wrong.push(text);
    if (log) log("  WRONG " + text);
  };

  // ---------- The program ----------

  // Each row looks different: two lists that look the same to the page are the same to a person too.
  const newRow = () => ({ _uid: uid(), Name: uid() });
  const part = () => ({
    A: "a", B: "b",
    Hook: { URL: "https://" + uid(), Key: { secret: "old" } },
    Zones: [0, 1, 2].map(newRow),
    Providers: [0, 1].map(() => ({ _uid: uid(), URL: "https://" + uid(), Key: r.chance(0.5) ? { secret: "old" } : undefined })),
  });
  let running = { rev: "run1", steps: [0, 1].map((i) => ({ id: "s" + (i + 1), _uid: uid(), file: part() })), file: part() };
  let prog = { ...structuredClone(running), none: true }; // the draft; none: there is none, and it is the running config
  let revs = 0;
  let nextStep = 100; // no two runs of the program share a number (stepids.go)
  let mode = "";
  let answers = []; // answers that are held back
  /** No two answers come at one moment: what the first one sets going is done before the next one is there. */
  const soon = () => new Promise((go) => setImmediate(go));
  let stream = []; // what the program told, and the page has not heard yet
  const fileOf = (state, step) => (step === null ? state.file : (state.steps[step] || {}).file);

  /** Applies the ops to a copy, as internal/config does, and checks that each lands where it was typed for. */
  function apply(ops) {
    const next = structuredClone({ ...prog, none: undefined });
    const before = new Map();
    const note = (state, into) => {
      for (const s of [null, ...state.steps.keys()]) for (const p of sendersOf(fileOf(state, s))) into.set((s === null ? "" : state.steps[s].id) + "|" + p.join("."), { s, p, url: at(fileOf(state, s), p).URL });
      return into;
    };
    note(prog, before);
    const home = note(running, new Map());
    // An object that sends where the running config sends it needs nothing.
    const sameAs = (name, o) => before.get(name).url === o.url || (home.get(name) || {}).url === o.url;
    const fresh = new Set(); // what was typed in this request: the secrets, and the addresses
    const movedAt = new Map();
    const landed = [];
    const deleted = [];
    for (const [index, op] of ops.entries()) {
      const bad = (text) => landed.push(op.op + " " + (op._token || op._for || "") + " " + text);
      const known = (s) => op._step && next.steps[s] && next.steps[s]._uid !== op._step && bad("went to another step");
      if (op.op === "insertStep") {
        if (next.steps.some((s) => s._uid === op.step._uid)) bad("went in twice");
        next.steps.splice(op.index, 0, { id: "n" + nextStep++, _uid: op.step._uid, file: { ...part(), A: op.step.A } });
      } else if (op.op === "moveStep") {
        known(op.from);
        next.steps.splice(op.to, 0, ...next.steps.splice(op.from, 1));
      } else if (op.op === "deleteStep") {
        known(op.index);
        next.steps.splice(op.index, 1);
        deleted.push(op._step);
      } else if (op.op === "setStepYAML") {
        known(op.index);
        const was = next.steps[op.index].file;
        const file = JSON.parse(op.yaml);
        for (const p of sendersOf(file)) {
          const row = at(file, p);
          const old = p[0] === "Hook" ? was.Hook : was.Providers.find((x) => x._uid === row._uid);
          if (row.Key === "!kept") row.Key = old && old.Key;
        }
        next.steps[op.index].file = file;
      } else {
        const inStep = op.path[0] === "Steps";
        if (inStep) known(op.path[1]);
        const file = inStep ? (next.steps[op.path[1]] || {}).file : next.file;
        const rel = inStep ? op.path.slice(2) : op.path;
        if (!file) return { error: new ApiError(422, "op", "no such step", { index }) };
        if (op.op.endsWith("Item")) {
          const list = (file[rel[0]] ??= []);
          const i = op.op === "moveItem" ? op.from : op.index;
          if (op.op !== "insertItem" && !list[i]) return { error: new ApiError(422, "op", "no such row", { index }) };
          if (op.op !== "insertItem" && list[i]._uid !== op._for) bad("took another row");
          if (op.op === "insertItem" && list.some((x) => x._uid === op.value._uid)) bad("went in twice");
          if (op.op === "insertItem") list.splice(i, 0, structuredClone(op.value));
          else if (op.op === "deleteItem") list.splice(i, 1);
          else list.splice(op.to, 0, ...list.splice(i, 1));
          const to = op.op === "moveItem" ? op.to : i;
          if (op.op !== "deleteItem" && ((list[to - 1] || {})._uid || "") !== op._after) bad("landed beside another row");
        } else if (op.op === "revert") {
          const s = inStep ? running.steps.find((x) => x._uid === next.steps[op.path[1]]._uid) || next.steps[op.path[1]] : running;
          file[rel[0]] = structuredClone(s.file[rel[0]]);
        } else {
          const parent = at(file, rel.slice(0, -1));
          if (typeof rel[1] === "number" && !parent) return { error: new ApiError(422, "op", "no such row", { index }) };
          if (typeof rel[1] === "number" && parent._uid !== op._for) bad("went to another row");
          const into = parent || (file[rel[0]] = {});
          const key = rel.at(-1);
          into[key] = key === "Key" ? { secret: op.value, addr: op._addr } : op.value;
          if (key === "Key" || key === "URL") fresh.add(into[key]);
        }
      }
      for (const [name, o] of note(next, new Map())) if (before.has(name) && !sameAs(name, o) && !movedAt.has(name)) movedAt.set(name, index);
    }
    const needed = [];
    let first = ops.length;
    for (const [name, o] of note(next, new Map())) {
      if (!movedAt.has(name) || sameAs(name, o)) continue;
      // The address of a provider is a secret itself.
      for (const key of o.p[0] === "Providers" ? ["URL", "Key"] : ["Key"]) {
        const v = at(fileOf(next, o.s), o.p)[key];
        if (!v || fresh.has(v)) continue;
        needed.push([...(o.s === null ? [] : ["Steps", o.s]), ...o.p, key]);
        first = Math.min(first, movedAt.get(name));
      }
    }
    if (needed.length) return { error: new ApiError(422, "secret_needed", "again", { index: first, paths: needed }) };
    for (const text of landed) say(text);
    for (const s of deleted) takenOut.add(s);
    // A secret goes where it was typed for, or where the same person sent it afterwards.
    for (const s of [null, ...next.steps.keys()]) {
      for (const p of sendersOf(fileOf(next, s))) {
        const o = at(fileOf(next, s), p);
        if (!fresh.has(o.Key) || o.URL === o.Key.addr) continue;
        if (!(typed.has(o.URL) && typed.get(o.URL).n > typed.get(o.Key.secret).n)) say("the secret " + o.Key.secret + " typed for " + o.Key.addr + " went to " + o.URL);
      }
    }
    for (const op of ops) if (op._token) typed.get(op._token).reached = true;
    next.rev = "d" + ++revs;
    prog = next;
    stream.push(prog);
    return {};
  }

  // ---------- The page ----------

  let have = null; // the draft the page has: with the uids, which the writer is not given
  let ran = structuredClone(running); // the running config the page has
  let view = null;
  let form = null; // what is on the screen: the draft and the running config the forms were drawn from, and what was typed since
  let owed = false; // the forms are to be drawn again, and a pressed pointer keeps them
  let timer = null;
  const take = (state) => {
    have = structuredClone(state);
    const steps = have.steps.map((s, index) => ({ id: s.id, index, file: shown(s.file) }));
    view = { steps, byId: Object.fromEntries(steps.map((s) => [s.id, s])), byRunningId: {}, file: shown(have.file) };
  };
  const partAfter = (file, ops, step) => ops.reduce((f, op) => applyOpIn(f, step === null ? op.path : op.path.slice(2), op), file);
  function build() {
    return {
      rev: have.rev,
      base: ran.rev,
      steps: have.steps.map((s) => ({ id: s.id, _uid: s._uid, file: partAfter(s.file, w.unsent(s.id), s.id) })),
      file: partAfter(have.file, w.unsent(null), null),
    };
  }
  const drawForms = () => {
    owed = false;
    form = build();
  };
  const redraw = () => (r.chance(0.15) ? (owed = true) : drawForms());
  /** The same steps have other numbers now: what the page has for a step goes with it. */
  function renumbered(before) {
    const to = newIds(before, have.steps);
    if (!to) return false;
    w.renumber(to);
    if (form) for (const s of form.steps) s.id = to(s.id);
    return true;
  }
  let heard = 0; // how many drafts the page was told of
  const readConfig = serialReads(async () => {
    const early = structuredClone({ prog, running });
    await soon();
    if (r.chance(0.7)) return early;
    await new Promise((go) => answers.push(go));
    await soon();
    return r.chance(0.5) ? early : structuredClone({ prog, running });
  });
  /** The page reads the config again, as pipeline.js does. */
  async function load() {
    const next = await readPast(async () => {
      const answer = await readConfig();
      await w.answered();
      return answer;
    }, () => heard);
    const had = have;
    const other = next.running.rev !== ran.rev;
    ran = next.running;
    take(next.prog);
    if (log) log("  read " + have.rev + " on " + ran.rev);
    let moved = false;
    if (other) w.rebased();
    else {
      moved = had.rev === have.rev && renumbered(had.steps.map((s) => s.id));
      w.prune();
    }
    if (other || moved || had.rev !== have.rev) redraw();
  }
  const news = createNews({ have: () => (have.none ? null : have), busy: () => w.working, load });
  const rowsOf = (f) => JSON.stringify([...f.steps, f].map((s) => LISTS.map((l) => ((s.file || {})[l] || []).map((x) => x._uid))));

  const asked = new Map(); // step -> the paths that are asked for
  let shownText = "";
  const w = createWriter({
    timers: { set: (f) => (timer = f), clear: () => (timer = null) },
    api: async (rev, ops) => {
      const how = mode;
      mode = "";
      const process = () => {
        if (rev !== prog.rev) return { error: new ApiError(409, "rev", "changed", { draft: prog.none ? null : structuredClone(prog) }) };
        if (how === "busy") return { error: new ApiError(409, "busy", "busy") };
        const index = r.below(ops.length);
        if (how === "bad" && !ops[index].path) typed.get(ops[index]._token || "none").told = true;
        if (how === "bad") return { error: new ApiError(422, ops[index].op === "setStepYAML" ? "yaml" : "op", "not that", { index }) };
        const done = apply(ops);
        return done.error ? done : { draft: structuredClone(prog) };
      };
      const lost = { error: new ApiError(0, "timeout", "no answer") };
      let answer;
      if (how === "unheard") answer = lost;
      else if (how === "lost") {
        process();
        answer = lost;
      } else if (how === "late") {
        const early = r.chance(0.5) ? process() : null;
        await new Promise((go) => answers.push(go));
        answer = early || process();
        if (r.chance(0.2)) answer = lost;
      } else answer = process();
      await soon();
      if (log) log("  request " + ops.map((o) => o.op + (o.path ? " " + o.path.join(".") : "") + (o._token ? "=" + o._token : "")).join(", ") + " -> " + (answer.error ? answer.error.code : answer.draft.rev));
      if (answer.error) throw answer.error;
      return answer;
    },
    rev: () => have.rev,
    base: () => ran.rev,
    describe: (op) => "<" + (op._token || op.op + "/" + (op._for || (op.value && op.value._uid) || "")) + ">",
    view: () => view,
    offline: () => mode === "offline",
    readonly: () => "",
    onDraft: (draft, ops, order) => {
      heard++;
      take(draft || { ...ran, none: true });
      if (order) renumbered(order);
    },
    reload: () => load(),
    onWritten: (ops, rev) => {
      if (ops.some((o) => /Step|revert/.test(o.op))) redraw();
      else if (form && form.rev === rev) form.rev = have.rev;
    },
    onGivenUp: () => {
      if (form) form.rev = "";
      redraw();
    },
    onChange: () => {
      if (!w) return;
      news.look();
      if (!w.failure) return;
      if (log) log("    notice: " + w.failure.text);
      shownText += w.failure.text;
    },
    fieldError: (step, path, message, op) => {
      if (op && op._token) typed.get(op._token).told = true;
      form = null; // drawn again before anything else is typed
      return true;
    },
    yamlError: (step, said, op) => (typed.get(op._token).told = true),
    hold: (paths, on, step) => {
      // The box of a secret that is asked for is empty: what was typed in it before is to be typed again.
      const now = on && paths.length ? build() : null;
      const uidOf = (p) => (step ? now.steps[p[1]]._uid : null) + "|" + ((typeof p.at(-2) === "number" && at(step ? now.steps[p[1]].file : now.file, (step ? p.slice(2) : p).slice(0, -1))._uid) || "Hook") + "|" + p.at(-1);
      if (now) for (const p of paths) over((x) => x === uidOf(p));
      asked.set(step, on ? paths : []);
    },
    demandable: (paths) => paths,
    sentTo: (path) => (path.at(-1) === "Key" ? [[...path.slice(0, -1), "URL"]] : null),
    say: (key, vars) => key + ": " + ((vars && vars.what) || "") + ".",
    revconflict: () => ({ text: "conflict" }),
    onConflict: () => redraw(),
    refreshStatus: async () => {},
    log: (err) => say("threw " + (err && err.stack)),
  });
  take(prog);
  drawForms();

  const turn = async () => {
    for (let i = 0; i < 4; i++) await soon();
  };

  // ---------- What a person does ----------

  /** A part of the config that is on the screen: a step, or the settings that are in none. */
  const somewhere = () => {
    const i = r.below(form.steps.length + 1) - 1;
    if (i < 0) return { step: null, id: undefined, file: form.file, path: [], uid: null };
    const s = form.steps[i];
    const n = have.steps.findIndex((x) => x.id === s.id);
    return { step: s.id, id: s.id, file: s.file, path: ["Steps", Math.max(n, 0)], uid: s._uid, gone: n < 0, form: s };
  };
  const put = (place, op) => {
    const file = applyOpIn(place.file, place.step === null ? op.path : op.path.slice(2), op);
    if (place.step === null) form.file = file;
    else place.form.file = file;
  };
  const options = (place, more = {}) => ({ step: place.id, base: form.base, draft: form.rev, ...more });
  /** What was typed for the same setting before, or for what is in it, is typed over. */
  const over = (hit) => {
    for (const x of typed.values()) if (x.hit && hit(x.hit)) x.over = true;
  };
  function type(place, rel, what, field = {}) {
    const t = token(what);
    const row = typeof rel[1] === "number" ? at(place.file, rel.slice(0, 2)) : null;
    const hit = place.uid + "|" + (row ? row._uid : rel[0]) + "|" + rel.at(-1);
    over((x) => x === hit);
    typed.get(t).hit = hit;
    const secret = rel.at(-1) === "Key";
    const holder = at(place.file, rel.slice(0, -1)) || {};
    const op = { op: "set", path: [...place.path, ...rel], value: t, _token: t, _for: row ? row._uid : undefined, _step: place.uid, ...(secret ? { _addr: holder.URL } : {}) };
    const name = JSON.stringify(op.path);
    const isAsked = (w.heldPaths(place.step) || []).some((p) => JSON.stringify(p) === name);
    // The form shows a secret that is kept as set, and one that was typed as typed.
    const kept = rel.at(-1) === "URL" && isSecret(holder.Key) ? [[...op.path.slice(0, -1), "Key"]] : [];
    if (log) log("type " + name + "=" + t + (isAsked ? " (asked)" : ""));
    put(place, op);
    w.change([op], options(place, { secret: isAsked || undefined, field: { path: op.path, sendsto: rel.at(-1) === "URL", moved: rel.at(-1) === "URL", stored: kept, ...field } }));
  }
  function row(place, list) {
    const rows = place.file[list] || [];
    const path = [...place.path, list];
    const what = r.of(rows.length > 1 ? ["insertItem", "deleteItem", "moveItem"] : rows.length ? ["insertItem", "deleteItem"] : ["insertItem"]);
    const i = r.below(rows.length);
    let op;
    if (what === "insertItem") op = { op: what, path, index: rows.length, value: newRow(), _after: (rows.at(-1) || {})._uid || "" };
    else if (what === "deleteItem") op = { op: what, path, index: i, _for: rows[i]._uid };
    else {
      const to = i ? i - 1 : 1;
      const after = rows.filter((_, k) => k !== i)[to - 1];
      op = { op: what, path, from: i, to, _for: rows[i]._uid, _after: (after || {})._uid || "" };
    }
    op._step = place.uid;
    if (what === "deleteItem") over((x) => x.startsWith(place.uid + "|" + rows[i]._uid + "|"));
    if (log) log(what + " " + path.join(".") + " " + (op.index ?? op.from + "->" + op.to));
    put(place, op);
    w.change([op], options(place, { field: { path } }));
  }
  async function yaml(place) {
    const s = have.steps.find((x) => x.id === place.step && x._uid === place.uid);
    if (!s) return;
    const file = structuredClone(s.file);
    for (const p of sendersOf(file)) if (at(file, p).Key) at(file, p).Key = "!kept";
    const t = token("yaml");
    for (let i = r.below(3); i >= 0; i--) {
      const list = file[r.of(LISTS)];
      const what = r.below(4);
      if (what === 0 && list && list.length) list.splice(r.below(list.length), 1);
      else if (what === 1) file.Zones = [newRow(), ...(file.Zones || [])];
      else if (what === 2) file.A = t;
      else if (file.Hook) file.Hook = { URL: "https://" + uid(), Key: { secret: "in the text" } };
    }
    over((x) => x === place.uid + "|yaml");
    typed.get(t).hit = place.uid + "|yaml";
    if (log) log("yaml of " + place.step + " " + t + " " + JSON.stringify(shown(file)));
    const ok = await w.run([{ op: "setStepYAML", index: place.path[1], yaml: JSON.stringify(file), _token: t, _step: place.uid }], { ...options(place), from: "the text" });
    if (ok) redraw();
  }
  async function revert(place, what) {
    if (place.step && !ran.steps.some((s) => s._uid === place.uid)) return; // an added step has nothing to go back to
    over((x) => x.startsWith(place.uid + "|" + what + "|") || (at(place.file, [what]) || []).some?.((y) => x.startsWith(place.uid + "|" + y._uid + "|")));
    if (log) log("revert " + place.step + " " + what);
    w.edit([{ op: "revert", path: [...place.path, what], _step: place.uid }], options(place, { immediate: true }));
    await w.flush();
    redraw();
  }
  async function steps(place) {
    const what = r.below(3);
    if (what === 0 || place.step === null) {
      const t = token("step");
      if (log) log("insertStep " + t);
      await w.run([{ op: "insertStep", index: have.steps.length, step: { _uid: t, A: "a" }, _token: t }], {});
    } else if (what === 1) {
      const to = place.path[1] ? place.path[1] - 1 : 1;
      if (have.steps.length < 2) return;
      if (log) log("moveStep " + place.step);
      await w.run([{ op: "moveStep", from: place.path[1], to, _step: place.uid }], { step: place.id, base: form.base });
    } else if (have.steps.length > 1) {
      if (log) log("deleteStep " + place.step);
      if (!(await w.run([{ op: "deleteStep", index: place.path[1], _step: place.uid }], { step: place.id, base: form.base }))) return;
      w.forget(place.step);
      redraw();
    }
  }
  /** Another tab writes the draft. */
  function elsewhere() {
    const next = structuredClone({ ...prog, none: undefined });
    const s = r.of([next, ...next.steps]);
    const what = r.below(8);
    const list = s.file[r.of(LISTS)] || [];
    if (what === 0 && list.length) list.splice(r.below(list.length), 1);
    else if (what === 1) list.splice(r.below(list.length + 1), 0, newRow());
    else if (what === 2 && list.length > 1) list.push(list.shift());
    else if (what === 3 && s.file.Hook) s.file.Hook = { URL: "https://" + uid(), Key: { secret: "theirs" } };
    else if (what === 4) delete s.file.Hook;
    else if (what === 5) next.steps.push({ id: "n" + nextStep++, _uid: uid(), file: part() });
    else if (what === 6 && next.steps.length > 1) next.steps.splice(r.below(next.steps.length), 1);
    else s.file.B = uid();
    next.rev = "d" + ++revs;
    prog = next;
    stream.push(prog);
    if (log) log("another tab " + what + " -> " + prog.rev);
  }
  /** Another tab puts the draft into force, or discards it. An Apply numbers the steps anew, and the config that runs then is the draft's file. */
  function job() {
    if (prog.none) return;
    const what = r.of(["Apply", "Discard"]);
    if (what === "Apply") {
      running = structuredClone(prog);
      running.steps.forEach((s, i) => (s.id = "s" + (i + 1)));
    }
    prog = { ...structuredClone(running), none: true };
    stream.push(prog);
    if (what === "Apply") stream.push(null);
    if (log) log("another tab: " + what + " -> " + running.rev);
    if (r.chance(0.5)) elsewhere();
  }
  /** The page hears the next thing the program told: a draft, or null when a job ended or everything is to be read again. */
  function hear() {
    if (!stream.length) return;
    const draft = stream.shift();
    if (log) log("  told of " + (draft ? (draft.none ? "no draft" : draft.rev) : "everything"));
    if (!draft) {
      if (r.chance(0.5)) load();
      else news.everything();
      return;
    }
    heard++;
    news.draft(draft.none ? null : draft);
  }
  /** A press on the bar's Apply: it goes on only when the draft has everything and there is nothing the person was not told yet. */
  let read = "";
  async function press() {
    const good = await w.settle();
    const text = w.failure ? w.failure.text : "";
    if (good && text && !read.includes(text)) say("Apply goes on beside a sentence nobody saw: " + text);
    read = text;
  }
  /** The program is started again: the same draft, with other numbers for the added steps. */
  function restart() {
    for (const s of prog.steps) if (s.id[0] === "n") s.id = "n" + (nextStep += 1);
    nextStep += 1000;
    if (log) log("restart");
    stream = [null];
  }

  /** What has to hold whenever nothing is on its way. */
  function holds(where) {
    for (const [t, x] of typed) if (shownText.includes("<" + t + ">")) x.told = true;
    if (w.working) return;
    const waits = new Set([...w.refused, ...w.held].map((op) => op._token));
    for (const s of have.steps) {
      const y = w.yamlOf(s.id);
      if (y) for (const [t, x] of typed) if (x.hit === s._uid + "|yaml") waits.add(t);
    }
    for (const [t, x] of typed) if (!x.reached && !x.told && !x.over && !waits.has(t) && !x.lost && !(x.hit && takenOut.has(x.hit.split("|")[0]))) say((x.lost = t) + " is lost without a word" + where);
    if (!owed && form && form.rev === have.rev && form.base === ran.rev && rowsOf(form) !== rowsOf(build())) say("the page shows other rows than the draft and what waits" + where);
  }

  for (let i = 0; i < length && !wrong.length; i++) {
    if (!form || (owed && r.chance(0.6))) drawForms();
    const place = somewhere();
    const k = r.below(100);
    if (!place.gone) {
      if (k < 8) type(place, [r.of(["A", "B"])], "v");
      else if (k < 24) {
        const list = r.of(LISTS);
        const n = (place.file[list] || []).length;
        if (n) type(place, [list, r.below(n), "Name"], "v");
      } else if (k < 38) row(place, r.of(LISTS));
      else if (k < 44 && place.file.Hook) type(place, ["Hook", "URL"], "https://t");
      else if (k < 48 && (place.file.Providers || []).length) type(place, ["Providers", r.below(place.file.Providers.length), "URL"], "https://t");
      else if (k < 52 && place.file.Hook) type(place, ["Hook", "Key"], "k");
      else if (k < 55 && (place.file.Providers || []).length) type(place, ["Providers", r.below(place.file.Providers.length), "Key"], "k");
      else if (k < 58 && place.step !== null) yaml(place);
      else if (k < 60) revert(place, r.of([...LISTS, "A"]));
      else if (k < 63) steps(place);
    }
    if (k >= 63 && k < 70) {
      if (log) log("Apply again");
      w.reapply();
      if (r.chance(0.4)) w.reapply();
    } else if (k >= 70 && k < 76) elsewhere();
    else if (k >= 76 && k < 78) job();
    else if (k >= 78 && k < 80) restart();
    else if (k >= 80 && k < 90) {
      mode = r.of(["busy", "bad", "lost", "unheard", "late", "late", "offline"]);
      if (log) log("the program: " + mode);
    } else if (k >= 90 && k < 94) {
      const go = answers.shift();
      if (go) go();
    } else if (k >= 94 && mode === "offline") mode = "";
    while (stream.length && r.chance(0.4)) hear();
    if (r.chance(0.05)) {
      press();
      await soon();
    }
    // A secret that is asked for is entered now and then.
    if (r.chance(0.2)) enterAsked();
    if (r.chance(0.5) && timer) timer();
    if (r.chance(0.7)) await turn();
    if (!answers.length) holds("");
  }
  function enterAsked() {
    if (!form) return false;
    for (const s of [...form.steps, null]) {
      const paths = w.heldPaths(s && s.id);
      const n = s && have.steps.findIndex((x) => x.id === s.id);
      if (!paths.length || n < 0 || owed) continue;
      const file = s ? s.file : form.file;
      const rels = paths.map((p) => (s ? p.slice(2) : p));
      if (rels.some((p) => !at(file, p.slice(0, -1)))) {
        say("a secret is asked for a row that is not there: " + JSON.stringify(rels));
        continue;
      }
      const sent = w.unsent(s && s.id).map((op) => ({ ...op, path: s ? op.path.slice(2) : op.path }));
      const placeOf = (op, i) => sent.slice(i + 1).filter((x) => x.op.endsWith("Item")).reduce((p, x) => p && pathAfter(p, x), op.path);
      const typedThere = (p) => sent.some((op, i) => op.op === "set" && JSON.stringify(placeOf(op, i)) === JSON.stringify(p));
      const rel = rels.find((p) => !typedThere(p));
      if (!rel) continue;
      type({ step: s ? s.id : null, id: s ? s.id : undefined, file: s ? s.file : form.file, path: s ? ["Steps", n] : [], uid: s ? s._uid : null, form: s }, rel, rel.at(-1) === "URL" ? "https://t" : "k");
      return true;
    }
    return false;
  }

  // At the end the person does what the page asks for, and nothing is left: Apply is on.
  mode = "";
  for (let i = 0; i < 40 && !wrong.length; i++) {
    for (const go of answers.splice(0)) go();
    while (stream.length) hear();
    if (timer) timer();
    await turn();
    if (owed || !form) drawForms();
    if (w.working || readConfig.busy() || stream.length) continue;
    holds(" (end)");
    for (const s of have.steps) if ((w.yamlOf(s.id) || {}).waits) {
      for (const x of typed.values()) if (x.hit === s._uid + "|yaml") x.over = true;
      w.dropYAML(s.id);
    }
    if (enterAsked()) continue;
    if (w.refused.length) {
      if (log) log("Apply again (end)");
      w.reapply();
    } else break;
  }
  if (!wrong.length && (have.rev !== prog.rev || !have.none !== !prog.none || ran.rev !== running.rev)) say("the page has " + have.rev + " on " + ran.rev + " at the end, the program " + prog.rev + " on " + running.rev);
  const left = { working: w.working, refused: w.refused.length, holding: w.holding, yaml: have.steps.filter((s) => w.yamlOf(s.id)).length };
  if (!wrong.length && (Object.values(left).some(Boolean) || !((await w.settle()) || (await w.settle())))) say("something still waits at the end: Apply stays off " + JSON.stringify(left));
  return wrong;
}
