import test from "node:test";
import assert from "node:assert/strict";
import { ApiError, onLogin } from "../assets/js/api.js";
import {
  LOADING_AFTER_MS, NO_RESTART_MS, REFUSED_RETRY_MS, STREAM_LOST_MS, conditions, configHasSource, createStore, fill, loadLabels, sourceConnecting, sourceDown, sourceLabel, sourcesSentence, sourceUp, sourceWords, topStatus,
} from "../assets/js/store.js";

// ---------- Test doubles ----------

// A clock that moves only when told. Timers run in order of their time.
function fakeClock(start = Date.parse("2026-12-22T13:00:00Z")) {
  let now = start;
  let seq = 0;
  const timers = new Map();
  return {
    now: () => now,
    setTimeout(fn, ms) {
      const id = ++seq;
      timers.set(id, { at: now + ms, fn });
      return id;
    },
    clearTimeout: (id) => timers.delete(id),
    pending: () => timers.size,
    async advance(ms) {
      const end = now + ms;
      for (;;) {
        const due = [...timers].filter(([, t]) => t.at <= end).sort((a, b) => a[1].at - b[1].at)[0];
        if (!due) break;
        timers.delete(due[0]);
        now = Math.max(now, due[1].at);
        due[1].fn();
        await flush();
      }
      now = end;
      await flush();
    },
  };
}
const flush = async () => {
  for (let i = 0; i < 5; i++) await new Promise((resolve) => setImmediate(resolve));
};

const unreachable = () => new ApiError(0, "offline", "The program did not answer.");

const source = (state, extra = {}) => ({ key: "ACARS", name: "acars", transport: "tcp", host: "127.0.0.1", port: 15550, state, since: null, received: 1234, lastMessageAt: null, ...extra });
const statusOf = (over = {}) => ({
  version: "3.0.0", run: { id: 1, state: "running", startedAt: "2026-12-22T12:00:00Z", mode: "normal", lines: [] }, timezone: "UTC",
  sources: [source("connected")], files: { changedOnDisk: false }, readOnly: null, counts: { received: 5 },
  recording: { enabled: false, paused: null, lines: 0, bytes: 0, from: null, to: null }, apply: null, replay: null, preview: null, ...over,
});

// A store over a scripted api and event stream. api.status answers from `answers`; the stream's handlers are kept
// in `bus.handlers` for the test to fire.
function setup({ session = "in", answers = [statusOf()] } = {}) {
  const clock = fakeClock();
  const bus = { handlers: null, closed: false, opens: 0 };
  const calls = { session: 0, status: 0, timeouts: [] };
  const api = {
    async session() {
      calls.session++;
      if (session instanceof Error) throw session;
      return { state: session };
    },
    status(opts) {
      calls.status++;
      calls.timeouts.push(opts && opts.timeoutMs);
      const next = answers.length > 1 ? answers.shift() : answers[0];
      if (typeof next === "function") return next();
      return next instanceof Error ? Promise.reject(next) : Promise.resolve(next);
    },
  };
  const store = createStore({
    api, clock,
    events(handlers) {
      bus.handlers = handlers;
      bus.opens++;
      return { close: () => (bus.closed = true) };
    },
  });
  return { store, clock, bus, calls, api, answers };
}

// ---------- Sources ----------

test("sources words: connected, listening, not connected, off", () => {
  assert.equal(sourceWords(source("connected", { received: 12345 })), "Connected · 12,345 received");
  assert.equal(sourceWords(source("listening", { received: 0 })), "Listening · 0 received");
  assert.equal(sourceWords(source("disconnected")), "Not connected");
  assert.equal(sourceWords(source("off")), "Off");
});

test("listening counts as up in the top bar, off counts as neither", () => {
  assert.ok(sourceUp(source("connected")) && sourceUp(source("listening")));
  assert.ok(!sourceUp(source("disconnected")) && !sourceUp(source("off")));
  assert.ok(sourceDown(source("disconnected")));
  assert.ok(!sourceDown(source("off")) && !sourceDown(source("listening")));
  const sources = [
    source("listening", { key: "VDLM2", name: "vdlm2" }), source("connected"), source("off", { key: "Additional[0]", name: "Extra" }),
    source("disconnected", { key: "Additional[1]", name: "Feeder" }),
  ];
  const top = topStatus({ answering: true, status: statusOf({ sources }), now: Date.now });
  assert.deepEqual(top, { kind: "sources", up: ["VDL2", "ACARS"], connecting: [], down: ["Feeder"] });
});

test("a connecting source is neither up nor down: its words, the bar's data and the sentence", () => {
  assert.equal(sourceWords(source("connecting", { received: 0 })), "Connecting");
  assert.ok(sourceConnecting(source("connecting")) && !sourceConnecting(source("disconnected")));
  assert.ok(!sourceUp(source("connecting")) && !sourceDown(source("connecting")));
  const vdl2 = (state) => source(state, { key: "VDLM2", name: "vdlm2" });
  const top = (sources) => topStatus({ answering: true, status: statusOf({ sources }), now: Date.now });
  // All connecting: one kind, no one down, so the bar draws no alert.
  assert.deepEqual(top([source("connecting"), vdl2("connecting")]), { kind: "sources", up: [], connecting: ["ACARS", "VDL2"], down: [] });
  // Mixed: connected ones, then connecting ones; a source that is down is still listed apart.
  assert.deepEqual(top([source("connected"), vdl2("connecting")]), { kind: "sources", up: ["ACARS"], connecting: ["VDL2"], down: [] });
  assert.deepEqual(top([source("disconnected"), vdl2("connecting")]), { kind: "sources", up: [], connecting: ["VDL2"], down: ["ACARS"] });
  // Connecting is a source that is on: not the "no sources" kind.
  assert.equal(top([source("connecting"), vdl2("off")]).kind, "sources");
  const src = (key, name, state) => ({ key, name, state });
  assert.equal(sourcesSentence({ sources: [src("ACARS", "acars", "connecting"), src("VDLM2", "vdlm2", "connecting")] }), "ACARS, VDL2 connecting.");
  assert.equal(sourcesSentence({ sources: [src("ACARS", "acars", "connected"), src("VDLM2", "vdlm2", "connecting"), src("X", "feed two", "disconnected")] }), "ACARS connected. VDL2 connecting. feed two not connected.");
});

test("sources are named as people say them: ACARS and VDL2, then the tag", () => {
  assert.equal(sourceLabel(source("connected")), "ACARS");
  assert.equal(sourceLabel(source("connected", { key: "VDLM2", name: "vdlm2" })), "VDL2");
  assert.equal(sourceLabel(source("connected", { key: "Additional[0]", name: "IMSL" })), "IMSL");
});

test("all sources off is the empty state, with its own top bar line", () => {
  const state = { answering: true, status: statusOf({ sources: [source("off"), source("off", { name: "VDL2" })] }), now: Date.now };
  assert.equal(conditions(state).empty, true);
  assert.equal(topStatus(state).kind, "nosources");
  assert.equal(conditions({ ...state, status: statusOf() }).empty, false);
});

// ---------- Conditions ----------

const base = (over = {}) => ({ session: "in", status: statusOf(), answering: true, slow: false, now: () => Date.parse("2026-12-22T13:00:00Z"), ...over });

test("offline is the one condition that wins the top bar", () => {
  const c = conditions(base({ answering: false }));
  assert.equal(c.offline, true);
  assert.equal(topStatus(base({ answering: false })).kind, "offline");
  assert.equal(conditions(base()).offline, false);
});

test("loading needs a first request still pending, and a second gone", () => {
  assert.equal(conditions(base({ status: null, slow: false })).loading, false);
  assert.equal(conditions(base({ status: null, slow: true })).loading, true);
  assert.equal(conditions(base({ status: statusOf(), slow: true })).loading, false, "a status is no longer pending");
  assert.equal(conditions(base({ status: null, slow: true, answering: false })).loading, false, "no answer is offline, not loading");
  assert.equal(topStatus(base({ status: null })).kind, "loading");
});

test("login, setup and setup_blocked come from the session", () => {
  for (const name of ["login", "setup", "setup_blocked"]) {
    const c = conditions(base({ session: name, status: null }));
    assert.equal(c[name], true);
    for (const other of ["login", "setup", "setup_blocked"].filter((x) => x !== name)) assert.equal(c[other], false);
  }
  const c = conditions(base());
  assert.ok(!c.login && !c.setup && !c.setup_blocked);
});

test("read-only, file changed, apply and recording states come from the status", () => {
  assert.equal(conditions(base({ status: statusOf({ readOnly: { reason: "reading standard input" } }) })).readonly, true);
  assert.equal(conditions(base({ status: statusOf({ files: { changedOnDisk: true } }) })).filechanged, true);
  const apply = (state, extra = {}) => conditions(base({ status: statusOf({ apply: { kind: "apply", state, stage: 2, ...extra } }) }));
  assert.equal(apply("running").applying, true);
  assert.equal(apply("done").applied, true);
  assert.equal(apply("checkfailed").checkfailed, true);
  assert.equal(apply("checkfailed", { kind: "reload" }).checkfailed, false, "the check of the file on disk says nothing about the draft");
  assert.equal(apply("failed", { stage: 4 }).norestart, true);
  assert.equal(apply("failed", { stage: 2 }).norestart, false, "a failure before the restart leaves the old Run");
  assert.equal(conditions(base({ status: statusOf({ run: { state: "failed", lines: ["x"] } }) })).norestart, true);
  assert.equal(conditions(base({ status: statusOf({ replay: { state: "running" } }) })).replayRunning, true);
  assert.equal(conditions(base()).notraffic, true, "recording is off");
  const on = { enabled: true, paused: null, lines: 10, bytes: 1, from: null, to: null };
  assert.equal(conditions(base({ status: statusOf({ recording: on }) })).notraffic, false);
  assert.equal(conditions(base({ status: statusOf({ recording: { ...on, lines: 0 } }) })).notraffic, true);
});

test("no answer for 30 s after the Restarting stage began is 'did not come back'", () => {
  const apply = { state: "running", stage: 4, stageStartedAt: "2026-12-22T12:59:00Z" };
  const state = base({ answering: false, status: statusOf({ apply }) });
  assert.equal(conditions(state).norestart, true);
  const soon = { ...state, now: () => Date.parse("2026-12-22T12:59:20Z") };
  assert.equal(conditions(soon).norestart, false);
  assert.ok(NO_RESTART_MS === 30000);
  // The boundary: more than 30 s, not 30 s.
  const at = (ms) => conditions({ ...state, now: () => Date.parse("2026-12-22T12:59:00Z") + ms }).norestart;
  assert.equal(at(29999), false);
  assert.equal(at(30000), false);
  assert.equal(at(30001), true);
  // The draft bar reads the same rule through restartLost, so the two cannot disagree.
  const lost = (ms) => conditions({ ...state, now: () => Date.parse("2026-12-22T12:59:00Z") + ms }).restartLost;
  assert.equal(lost(30000), false);
  assert.equal(lost(30001), true);
  assert.equal(topStatus(base({ status: statusOf({ apply }) })).kind, "restarting");
});

test("a process that goes quiet before the Restarting stage never began to restart", () => {
  for (const stage of [1, 2, 3]) {
    const apply = { state: "running", stage, stageStartedAt: "2026-12-22T12:55:00Z" };
    const state = base({ answering: false, status: statusOf({ apply }) });
    assert.equal(conditions(state).norestart, false, "stage " + stage);
  }
});

test("the top bar says Restarting while the Run stops or starts, and Not running when it failed", () => {
  assert.equal(topStatus(base({ status: statusOf({ run: { state: "stopping" } }) })).kind, "restarting");
  assert.equal(topStatus(base({ status: statusOf({ run: { state: "starting" } }) })).kind, "restarting");
  assert.equal(topStatus(base({ status: statusOf({ run: { state: "failed", lines: [] } }) })).kind, "notrunning");
});

test("draft states come from the config", () => {
  const none = conditions(base(), { running: {}, draft: null });
  assert.equal(none.nodraft, true);
  assert.equal(none.draft, false);
  const draft = { rev: "d1", changes: [{}, {}, {}], effective: {}, check: { ok: true, exit: 0, lines: [] } };
  const some = conditions(base(), { draft });
  assert.equal(some.draft, true);
  assert.equal(some.draftChanges, 3);
  assert.equal(some.draftunparsed, false);
  assert.equal(some.unexpanded, false);
  assert.equal(conditions(base(), { running: { unexpanded: true }, draft: null }).unexpanded, true);
  assert.equal(conditions(base(), { running: { unexpanded: true }, draft }).unexpanded, false);
  assert.equal(conditions(base(), { draft: { ...draft, effective: null } }).draftunparsed, true);
  assert.equal(conditions(base(), { draft: { ...draft, check: { ok: false, exit: 78, lines: ["x"] } } }).checkfailed, true);
  // An Apply whose check failed says nothing of a draft that was written after it.
  const failed = base({ status: statusOf({ apply: { kind: "apply", state: "checkfailed", stage: 1, endedAt: "2026-12-23T12:00:00Z" } }) });
  assert.equal(conditions(failed, { draft: { ...draft, savedAt: "2026-12-23T11:59:00Z" } }).checkfailed, true);
  assert.equal(conditions(failed, { draft: { ...draft, savedAt: "2026-12-23T12:00:01Z" } }).checkfailed, false);
});

test("a replay is stale when its revs differ, and notreplayed when there is none", () => {
  const draft = { rev: "d2", changes: [], effective: {}, check: { ok: true, exit: 0 } };
  assert.equal(conditions(base(), { draft }, { job: null, result: null }).notreplayed, true);
  assert.equal(conditions(base(), { draft }, { result: { draftRev: "d2", stale: false } }).stale, false);
  assert.equal(conditions(base(), { draft }, { result: { draftRev: "d1", stale: false } }).stale, true);
  assert.equal(conditions(base(), { draft }, { result: { draftRev: "d2", stale: true } }).stale, true);
});

// ---------- The store ----------

test("start asks who is logged in, then loads the status and opens the stream", async () => {
  const t = setup();
  await t.store.start();
  assert.equal(t.store.state.session, "in");
  assert.equal(t.store.state.status.version, "3.0.0");
  assert.equal(t.bus.opens, 1);
  assert.equal(t.store.state.answering, true);
  t.store.stop();
  assert.equal(t.bus.closed, true);
});

test("the time that the program's times are compared with is the program's own", async () => {
  // The browser's clock is 40 s ahead of the program's, which began to restart two seconds ago.
  const from = (now) => statusOf({ now: new Date(now - 40000).toISOString(), apply: { state: "running", stage: 4, stageStartedAt: new Date(now - 42000).toISOString() } });
  const t = setup({ answers: [() => Promise.resolve(from(t.clock.now()))] });
  await t.store.start();
  assert.equal(t.store.state.now(), t.clock.now() - 40000);
  assert.equal(conditions({ ...t.store.state, answering: false }).norestart, false);
  await t.clock.advance(1000);
  assert.equal(t.store.state.now(), t.clock.now() - 40000);
  t.store.stop();
});

test("with no session, nothing else is asked and no stream is opened", async () => {
  for (const session of ["login", "setup", "setup_blocked"]) {
    const t = setup({ session });
    await t.store.start();
    assert.equal(t.store.state.session, session);
    assert.equal(t.calls.status, 0);
    assert.equal(t.bus.opens, 0);
    t.store.stop();
  }
});

test("loading shows when the first request is still pending after a second, and ends with the answer", async () => {
  let release;
  const t = setup({ answers: [() => new Promise((resolve) => (release = resolve))] });
  const seen = [];
  t.store.subscribe((s) => seen.push(conditions(s).loading));
  const started = t.store.start();
  await flush();
  await t.clock.advance(LOADING_AFTER_MS - 1);
  assert.equal(conditions(t.store.state).loading, false);
  await t.clock.advance(1);
  assert.equal(conditions(t.store.state).loading, true);
  release(statusOf());
  await started;
  assert.equal(conditions(t.store.state).loading, false);
  assert.ok(seen.includes(true));
  t.store.stop();
});

test("a fast first answer never shows loading", async () => {
  const t = setup();
  await t.store.start();
  await t.clock.advance(5000);
  assert.equal(t.store.state.slow, false);
  t.store.stop();
});

test("a status fetch that gets no answer is offline, and an answer brings it back", async () => {
  const t = setup({ answers: [statusOf(), unreachable(), statusOf()] });
  await t.store.start();
  assert.equal(conditions(t.store.state).offline, false);
  await t.store.refreshStatus();
  assert.equal(conditions(t.store.state).offline, true);
  await t.store.refreshStatus();
  assert.equal(conditions(t.store.state).offline, false);
  t.store.stop();
});

test("a refusal is an answer: it is not offline", async () => {
  const t = setup({ answers: [statusOf(), new ApiError(421, "host", "This name is not allowed.")] });
  await t.store.start();
  await t.store.refreshStatus();
  assert.equal(t.store.state.answering, true);
  assert.equal(t.store.state.error.code, "host");
  t.store.stop();
});

test("a program that was stopped shows 'not answering' at once: the lost stream asks, and the ask fails", async () => {
  const t = setup({ answers: [statusOf(), unreachable()] });
  await t.store.start();
  t.bus.handlers.error();
  await flush();
  assert.equal(conditions(t.store.state).offline, true);
  assert.equal(topStatus(t.store.state).kind, "offline");
  assert.equal(t.calls.timeouts.at(-1), 4000, "the ask is short, not the full ten seconds");
  t.store.stop();
});

test("a stream lost for 10 s is offline even when every fetch still works, and not before", async () => {
  const t = setup({ answers: [statusOf()] });
  await t.store.start();
  t.bus.handlers.error();
  await flush();
  assert.equal(t.store.state.answering, true, "the status answered, and the loss is young");
  await t.clock.advance(STREAM_LOST_MS - 1000);
  // The loss is 9 s old, under the limit: the status answering is enough.
  assert.equal(t.store.state.answering, true);
  assert.equal(conditions(t.store.state).offline, false);
  await t.clock.advance(1000);
  assert.ok(t.calls.status > 3, "the status kept answering");
  assert.equal(t.store.state.answering, false, "the limit is reached, whatever the status says");
  assert.equal(conditions(t.store.state).offline, true);
  t.store.stop();
});

test("at exactly the limit of a lost stream a good status does not turn the page on for a moment", async () => {
  // The first fetch after the loss fails, so the page is offline; the status that answers at the tick of exactly 10 s
  // must not turn it on again for the one millisecond before the loss timer would turn it off.
  const t = setup({ answers: [statusOf(), unreachable(), unreachable(), unreachable(), unreachable(), unreachable(), statusOf({ version: "at-the-limit" })] });
  await t.store.start();
  const seen = [];
  t.store.subscribe((state) => seen.push(state.answering));
  t.bus.handlers.error();
  await flush();
  await t.clock.advance(STREAM_LOST_MS + 4000);
  assert.equal(t.store.state.answering, false);
  const off = seen.indexOf(false);
  assert.ok(off >= 0, "it went offline");
  assert.equal(seen.slice(off).includes(true), false, "no good status turned it on again after it went off: " + seen);
  t.store.stop();
});

test("a stream lost for more than 10 s keeps the page offline until the stream opens, whatever the status says", async () => {
  const t = setup({ answers: [statusOf(), unreachable(), unreachable(), unreachable(), unreachable(), unreachable(), statusOf({ version: "after-the-limit" })] });
  await t.store.start();
  t.bus.handlers.error();
  await flush();
  await t.clock.advance(STREAM_LOST_MS + 2000);
  assert.equal(t.store.state.answering, false);
  assert.equal(t.store.state.status.version, "after-the-limit", "a good status arrived after the limit and was applied");
  assert.equal(t.store.state.answering, false, "the stream was lost more than 10 s ago and has not opened");
  t.bus.handlers.open();
  assert.equal(t.store.state.answering, true);
  t.store.stop();
});

test("a status fetch that began before a stream status does not overwrite it", async () => {
  let release;
  const slow = () => new Promise((resolve) => (release = () => resolve(statusOf({ version: "old" }))));
  const t = setup({ answers: [statusOf(), slow] });
  await t.store.start();
  const fetching = t.store.refreshStatus();
  await flush();
  t.bus.handlers.status(statusOf({ version: "new" }));
  release();
  await fetching;
  assert.equal(t.store.state.status.version, "new", "the slower, older answer is dropped");
  assert.equal(t.store.state.answering, true);
  // A fetch that begins after the stream status is applied as usual.
  t.answers.splice(0, 1, statusOf({ version: "later" }));
  await t.store.refreshStatus();
  assert.equal(t.store.state.status.version, "later");
  t.store.stop();
});

test("the time of the last good status is kept, and does not move while the program is gone", async () => {
  const t = setup({ answers: [statusOf(), unreachable()] });
  assert.equal(t.store.state.knownAt, null);
  await t.store.start();
  assert.equal(t.store.state.knownAt, "2026-12-22T13:00:00.000Z");
  t.bus.handlers.error();
  await flush();
  await t.clock.advance(6000);
  assert.equal(t.store.state.answering, false);
  assert.equal(t.store.state.knownAt, "2026-12-22T13:00:00.000Z");
  t.store.stop();
});

test("stop during the wait to ask again leaves nothing running: no call, no stream", async () => {
  const t = setup({ session: unreachable() });
  const started = t.store.start();
  await flush();
  const asked = t.calls.session;
  t.store.stop();
  t.api.session = async () => {
    t.calls.session++;
    return { state: "in" };
  };
  await t.clock.advance(60000);
  await started;
  assert.equal(t.calls.session, asked);
  assert.equal(t.calls.status, 0);
  assert.equal(t.bus.opens, 0);
});

test("a second start opens no second stream and asks nothing more", async () => {
  const t = setup();
  await t.store.start();
  await t.store.start();
  assert.equal(t.bus.opens, 1);
  assert.equal(t.calls.session, 1);
  t.store.stop();
});

test("a 401 from the status is an answer: the page is not offline, and the hook that sends the page to login is called", async () => {
  const realFetch = globalThis.fetch;
  const answers = [{ status: 200, body: { state: "in" } }, { status: 200, body: statusOf() }, { status: 401, body: { error: "login" } }];
  globalThis.fetch = async () => {
    const { status, body } = answers.shift();
    return { status, ok: status === 200, text: async () => JSON.stringify(body) };
  };
  const sentToLogin = [];
  const old = onLogin(() => sentToLogin.push("login"));
  try {
    const store = createStore({ events: () => ({ close() {} }) }); // the real api, over the fake fetch
    await store.start();
    assert.deepEqual(sentToLogin, []);
    assert.equal(await store.refreshStatus(), false);
    assert.equal(store.state.answering, true);
    assert.equal(store.state.error.status, 401);
    assert.deepEqual(sentToLogin, ["login"], "the hook was called with the 401");
    store.stop();
  } finally {
    onLogin(old);
    globalThis.fetch = realFetch;
  }
});

test("an answer other than 'unreachable' from the session is not 'program not answering', and is asked again slowly", async () => {
  const t = setup({ session: new ApiError(421, "host", "This name is not allowed.") });
  const started = t.store.start();
  await flush();
  assert.equal(t.store.state.answering, true);
  assert.equal(conditions(t.store.state).offline, false);
  assert.equal(t.store.state.error.status, 421);
  await t.clock.advance(2000);
  assert.equal(t.calls.session, 1, "not every 2 s");
  t.api.session = async () => ({ state: "in" });
  await t.clock.advance(REFUSED_RETRY_MS);
  await started;
  assert.equal(t.store.state.session, "in");
  t.store.stop();
});

test("a refused session question is its own condition: not loading, not offline, and it says which refusal", async () => {
  for (const status of [421, 500]) {
    const t = setup({ session: new ApiError(status, status === 421 ? "host" : "http_500", "refused") });
    const started = t.store.start();
    await flush();
    await t.clock.advance(LOADING_AFTER_MS + 500);
    const c = conditions(t.store.state);
    assert.equal(c.refused, true, String(status));
    assert.equal(c.loading, false, "no skeleton that never ends: " + status);
    assert.equal(c.offline, false);
    assert.equal(t.store.state.error.status, status);
    t.store.stop();
    await started;
  }
});

test("a good answer to the session question ends the refusal", async () => {
  const t = setup({ session: new ApiError(500, "http_500", "refused") });
  const started = t.store.start();
  await flush();
  assert.equal(conditions(t.store.state).refused, true);
  t.api.session = async () => ({ state: "in" });
  t.store.tryNow();
  await started;
  assert.equal(conditions(t.store.state).refused, false);
  assert.equal(t.store.state.session, "in");
  t.store.stop();
});

test("'Try now' on a refused session asks again at once, not after the long wait", async () => {
  const t = setup({ session: new ApiError(421, "host", "refused") });
  const started = t.store.start();
  await flush();
  assert.equal(t.calls.session, 1);
  t.store.tryNow();
  await flush();
  assert.equal(t.calls.session, 2, "asked again without waiting " + REFUSED_RETRY_MS + " ms");
  t.store.stop();
  await started;
});

test("stop clears the wait before the session question is asked again", async () => {
  const t = setup({ session: new ApiError(500, "http_500", "refused") });
  const started = t.store.start();
  await flush();
  t.store.stop();
  await started;
  assert.equal(t.clock.pending(), 0, "no timer is left alive");
});

test("before the first answer the top bar says Loading; with no answer it says offline", () => {
  assert.equal(topStatus(base({ status: null })).kind, "loading");
  assert.equal(topStatus(base({ status: null, answering: false })).kind, "offline");
  assert.equal(topStatus(base({ status: statusOf(), answering: false })).kind, "offline");
});

test("a refused session question is not Loading in the top bar", () => {
  const refused = base({ session: null, status: null, error: { status: 421, code: "host" } });
  assert.equal(conditions(refused).refused, true);
  assert.equal(topStatus(refused).kind, "refused");
  // An address that cannot be reached is offline, not refused.
  assert.equal(topStatus(base({ session: null, status: null, answering: false, error: { status: 0, unreachable: true } })).kind, "offline");
});

test("resync fetches the status again and tells the page to fetch what it shows", async () => {
  const t = setup({ answers: [statusOf(), statusOf({ version: "3.0.1" })] });
  const resyncs = [];
  t.store.on("resync", () => resyncs.push(t.store.state.status.version));
  await t.store.start();
  await t.bus.handlers.resync({});
  assert.deepEqual(resyncs, ["3.0.1"], "the page is told after the status is fresh");
  t.store.stop();
});

test("a status event replaces the status, and the other events go to the page", async () => {
  const t = setup();
  const got = [];
  for (const name of ["message", "draft", "apply", "replay", "preview"]) t.store.on(name, (d) => got.push([name, d]));
  await t.store.start();
  t.bus.handlers.status(statusOf({ version: "9" }));
  assert.equal(t.store.state.status.version, "9");
  t.bus.handlers.message({ id: "m1" });
  t.bus.handlers.draft({ rev: "x" });
  t.bus.handlers.apply({ state: "running" });
  t.bus.handlers.replay({});
  t.bus.handlers.preview({});
  assert.deepEqual(got.map((g) => g[0]), ["message", "draft", "apply", "replay", "preview"]);
  assert.deepEqual(got[0][1], { id: "m1" });
  t.store.stop();
});

test("if the program is down at the first request, the page says so and starts when it is back", async () => {
  const t = setup({ session: unreachable() });
  const started = t.store.start();
  await flush();
  assert.equal(conditions(t.store.state).offline, true);
  assert.equal(t.store.state.session, null);
  // The program comes up: the next ask works.
  t.api.session = async () => ({ state: "in" });
  await t.clock.advance(2000);
  await started;
  assert.equal(t.store.state.session, "in");
  assert.equal(t.store.state.answering, true);
  assert.equal(t.store.state.status.version, "3.0.0");
  t.store.stop();
});

test("subscribers are told of changes, and can stop", async () => {
  const t = setup();
  let n = 0;
  const off = t.store.subscribe(() => n++);
  await t.store.start();
  const seen = n;
  assert.ok(seen > 0);
  off();
  t.bus.handlers.status(statusOf());
  assert.equal(n, seen);
  t.store.stop();
});

// ---------- Words ----------

test("fill puts values into a sentence and leaves unknown holes alone", () => {
  assert.equal(fill("Try again in {wait}.", { wait: "5 minutes" }), "Try again in 5 minutes.");
  assert.equal(fill("{a} and {b}", { a: 1 }), "1 and {b}");
});

// The words are cached for the life of the module, so this one test goes through failure, success and the cache in order.
test("labels: a failed fetch is tried again, then they are fetched once", async () => {
  let n = 0;
  const flaky = async () => {
    n++;
    if (n === 1) return { ok: false, status: 503, json: async () => ({}) };
    return { ok: true, json: async () => ({ version: 2 }) };
  };
  await assert.rejects(loadLabels(flaky), /labels 503/);
  assert.deepEqual(await loadLabels(flaky), { version: 2 });
  assert.equal(n, 2, "the second call fetched again");
  assert.deepEqual(await loadLabels(flaky), { version: 2 });
  assert.equal(n, 2, "and the third came from the cache");
});

test("the empty state names sources as the top bar does", () => {
  const src = (key, name, state) => ({ key, name, state });
  assert.equal(sourcesSentence({ sources: [src("ACARS", "acars", "listening"), src("VDLM2", "vdlm2", "off")] }), "ACARS connected.");
  assert.equal(sourcesSentence({ sources: [src("ACARS", "acars", "connected"), src("VDLM2", "vdlm2", "connected"), src("X", "feed two", "disconnected")] }), "ACARS, VDL2 connected. feed two not connected.");
  assert.equal(sourcesSentence({ sources: [src("ACARS", "acars", "off")] }), "No source is on.");
  assert.equal(sourcesSentence({ sources: [] }), "No source is on.");
  assert.equal(sourcesSentence(null), "", "without a status nothing is known");
});

test("configHasSource follows the program's rule for a source that is on: a port, and an address or a listening transport", () => {
  const eff = (hub) => ({ ACARSProcessorSettings: { ACARSHub: hub } });
  const off = { Host: "", Port: 0, Transport: "" };
  assert.equal(configHasSource(null), false);
  assert.equal(configHasSource(eff({ ACARS: off, VDLM2: off, Additional: [] })), false);
  assert.equal(configHasSource(eff({ ACARS: { Host: "feeder.example.test", Port: 15550, Transport: "" }, VDLM2: off })), true);
  assert.equal(configHasSource(eff({ ACARS: { Host: "feeder.example.test", Port: 0, Transport: "tcp" }, VDLM2: off })), false, "no port, no source");
  assert.equal(configHasSource(eff({ ACARS: off, VDLM2: { Host: "", Port: 5555, Transport: "udp-listen" } })), true, "a listener needs no address");
  assert.equal(configHasSource(eff({ ACARS: off, VDLM2: { Host: "", Port: 5555, Transport: "tcp" } })), false, "a port alone does not connect");
  assert.equal(configHasSource(eff({ ACARS: off, VDLM2: off, Additional: [{ Tag: "IMSL", Host: "feeder.example.test", Port: 15557 }] })), true);
});

test("a hidden tab holds no event stream and does not call that a loss; shown again, it opens one", async () => {
  const t = setup();
  t.store.setHidden(true);
  await t.store.start();
  assert.equal(t.bus.opens, 0, "a tab opened in the background waits until it is shown");
  t.store.setHidden(false);
  assert.equal(t.bus.opens, 1);
  t.bus.handlers.open();
  t.bus.handlers.error(); // a short break, just before the tab is hidden
  await flush();
  t.store.setHidden(true);
  assert.equal(t.bus.closed, true);
  const asked = t.calls.status;
  await t.clock.advance(STREAM_LOST_MS * 10);
  assert.equal(t.store.state.answering, true);
  assert.equal(t.calls.status, asked, "and it does not go on asking");
  t.store.setHidden(false);
  assert.equal(t.bus.opens, 2);
  t.store.stop();
  t.store.setHidden(true);
  t.store.setHidden(false);
  assert.equal(t.bus.opens, 2, "a page that is gone opens nothing");
});

test("a stream refused because too many are open is not 'not answering': the page says the program's sentence, and asks for the status", async () => {
  const t = setup();
  await t.store.start();
  t.bus.handlers.error();
  t.bus.handlers.refused(new ApiError(503, "too_many", "too many pages are open on the event stream"));
  await flush();
  const asked = t.calls.status;
  await t.clock.advance(STREAM_LOST_MS * 2);
  assert.equal(t.store.state.answering, true);
  assert.ok(t.calls.status > asked + 3, "the status still moves");
  assert.equal(conditions(t.store.state).notlive, true);
  assert.equal(t.store.state.streamRefused, "too many pages are open on the event stream");
  t.bus.handlers.error(); // the next try, refused again
  t.bus.handlers.refused(new ApiError(503, "too_many", "too many pages are open on the event stream"));
  await t.clock.advance(STREAM_LOST_MS * 2);
  assert.equal(t.store.state.answering, true);
  t.bus.handlers.open();
  assert.equal(conditions(t.store.state).notlive, false);
  // Any other refusal is still a stream that is lost.
  t.bus.handlers.error();
  t.bus.handlers.refused(new ApiError(502, "http_502", "The program refused the request (502)."));
  await t.clock.advance(STREAM_LOST_MS);
  assert.equal(t.store.state.answering, false);
  t.store.stop();
});
