// What the page knows about the program, and the real condition behind every state it can show.
// No DOM in here: a page subscribes and draws. The conditions are plain functions of the data, so a test can feed
// them any status and check which state comes out.

import { api as realApi, events as realEvents } from "./api.js";
import { num } from "./format.js";

// Timings from the plan's table of states, in milliseconds.
export const LOADING_AFTER_MS = 1000; // a first request still pending after this shows loading
export const STREAM_LOST_MS = 10000; // the event stream lost for longer than this means offline
export const NO_RESTART_MS = 30000; // no answer this long after the Restarting stage began means it did not come back
const PROBE_TIMEOUT_MS = 4000;
const TICK_MS = 2000;
export const REFUSED_RETRY_MS = 15000; // a refusal of the session question is asked again this often

// ---------- Sources ----------

/** The words for one source's state. Listening and connected both count as up; connecting is neither up nor down. */
export function sourceWords(source) {
  const n = num(source.received || 0);
  switch (source.state) {
    case "connected":
      return "Connected · " + n + " received";
    case "listening":
      return "Listening · " + n + " received";
    case "connecting":
      return "Connecting";
    case "disconnected":
      return "Not connected";
    default:
      return "Off";
  }
}

/**
 * The name of a source as people say it. The status's `name` is the log's name ("acars", "vdlm2", or the tag of an
 * additional source), so the two main sources get their usual names from their `key` and the rest keep `name`.
 */
export function sourceLabel(source) {
  if (source.key === "ACARS") return "ACARS";
  if (source.key === "VDLM2") return "VDL2";
  return source.name;
}

/**
 * Whether a config, as the program sees it (the effective view), turns a source on: a port, and either a listening
 * transport or an address to connect to. The same rule the program uses for a source.
 */
export function configHasSource(effective) {
  const hub = effective && effective.ACARSProcessorSettings ? effective.ACARSProcessorSettings.ACARSHub : null;
  if (!hub) return false;
  const used = (f) => !!f && Number(f.Port) > 0 && (f.Transport === "tcp-listen" || f.Transport === "udp-listen" || (typeof f.Host === "string" && f.Host !== ""));
  return used(hub.ACARS) || used(hub.VDLM2) || (Array.isArray(hub.Additional) && hub.Additional.some(used));
}

/** A source that is up: connected, or listening for a sender to connect. */
export const sourceUp = (s) => s.state === "connected" || s.state === "listening";
/** A source whose first attempt to connect is under way: it has not failed yet, so it is not down. */
export const sourceConnecting = (s) => s.state === "connecting";
/** A source that should be up and is not. A source that is off or connecting is neither. */
export const sourceDown = (s) => s.state === "disconnected";

/**
 * The sources as one sentence, in the top bar's words: "ACARS connected.", "ACARS, VDL2 connected. Feed 2 not
 * connected." or "No source is on.". Sources that are off are left out. "" while there is no status.
 */
export function sourcesSentence(status) {
  if (!status) return "";
  const sources = status.sources || [];
  const up = sources.filter(sourceUp).map(sourceLabel);
  const connecting = sources.filter(sourceConnecting).map(sourceLabel);
  const down = sources.filter(sourceDown).map(sourceLabel);
  const parts = [];
  if (up.length) parts.push(up.join(", ") + " connected");
  if (connecting.length) parts.push(connecting.join(", ") + " connecting");
  if (down.length) parts.push(down.join(", ") + " not connected");
  return parts.length ? parts.join(". ") + "." : "No source is on.";
}

/**
 * What the top bar's status line says, as data: { kind, up:[names], connecting:[names], down:[names] }. kind is, strongest first:
 * "offline" (the program gave no answer), "refused" (it refused the session question; the banner says why),
 * "notrunning" (it answers but its pipeline failed to start),
 * "restarting", "loading" (no status yet), "nosources" (every source is off) or "sources".
 */
export function topStatus(state) {
  const c = conditions(state);
  const status = state.status;
  if (c.offline) return { kind: "offline", up: [], connecting: [], down: [] };
  if (c.refused) return { kind: "refused", up: [], connecting: [], down: [] };
  if (!status) return { kind: "loading", up: [], connecting: [], down: [] };
  const run = status.run && status.run.state;
  if (c.applying && state.status.apply.stage === 4) return { kind: "restarting", up: [], connecting: [], down: [] };
  if (run === "starting" || run === "stopping") return { kind: "restarting", up: [], connecting: [], down: [] };
  if (run === "failed") return { kind: "notrunning", up: [], connecting: [], down: [] };
  const sources = status.sources || [];
  const up = sources.filter(sourceUp).map(sourceLabel);
  const connecting = sources.filter(sourceConnecting).map(sourceLabel);
  const down = sources.filter(sourceDown).map(sourceLabel);
  if (!up.length && !connecting.length && !down.length) return { kind: "nosources", up, connecting, down };
  return { kind: "sources", up, connecting, down };
}

// ---------- Conditions ----------

/** Was the draft written after the job ended? What the job says is about an older draft then. */
export const writtenSince = (draft, job) => !!(draft && job && job.endedAt && Date.parse(draft.savedAt) > Date.parse(job.endedAt));

/**
 * Every state of the plan's table that the data decides, as booleans. state is the store's state; config is the
 * answer of /api/config when the page has it (the draft states need it); replay is /api/replay's answer.
 * Conditions that only the page can know (a field held invalid, a 409 it just got) are the page's own.
 */
export function conditions(state, config = null, replay = null) {
  const status = state.status || null;
  const apply = status && status.apply ? status.apply : null;
  const sources = status ? status.sources || [] : [];
  const draft = config && config.draft ? config.draft : null;
  const result = replay && replay.result ? replay.result : null;
  // The program answered the session question with a refusal (421, 500): it is there, and it says no.
  const refused = state.session === null && !!state.error && !state.error.unreachable;
  const stageStarted = apply && apply.stageStartedAt ? Date.parse(apply.stageStartedAt) : NaN;
  const c = {
    offline: !state.answering,
    refused,
    loading: state.answering && !status && state.slow && !refused,
    login: state.session === "login",
    setup: state.session === "setup",
    setup_blocked: state.session === "setup_blocked",
    // Sources: all off (or none configured) is the empty state.
    empty: !!status && sources.every((s) => s.state === "off"),
    readonly: !!(status && status.readOnly),
    filechanged: !!(status && status.files && status.files.changedOnDisk),
    applying: !!apply && apply.state === "running",
    applied: !!apply && apply.state === "done",
    // The draft's check: a Restore or a load of the file is checked too, and its answer is not about the draft. Nor is one
    // from before the draft was written again.
    checkfailed: !!apply && apply.kind === "apply" && apply.state === "checkfailed" && !writtenSince(draft, apply),
    notlive: state.answering && !!state.streamRefused,
    notraffic: !!status && (!status.recording || !status.recording.enabled || status.recording.lines === 0),
    replayRunning: !!status && !!status.replay && status.replay.state === "running",
  };
  // The program did not come back: the Restarting stage failed, the Run is down, or nothing has answered for 30 s
  // since the Restarting stage (stage 4) began. A process that dies at an earlier stage never began to restart.
  c.restartLost = c.offline && c.applying && apply.stage === 4 && Number.isFinite(stageStarted) && state.now() - stageStarted > NO_RESTART_MS;
  c.norestart = (!!apply && apply.state === "failed" && apply.stage === 4) || (!!status && !!status.run && status.run.state === "failed") || c.restartLost;
  if (config) {
    c.draft = !!draft;
    c.nodraft = !draft;
    c.draftChanges = draft && Array.isArray(draft.changes) ? draft.changes.length : 0;
    c.draftunparsed = !!draft && draft.effective == null;
    // The file is YAML only with its variables filled in: the program runs it, and no page can show or edit it.
    c.unexpanded = !!((draft || config.running || {}).unexpanded);
    if (draft && draft.check && draft.check.exit === 78) c.checkfailed = true;
  }
  if (replay) {
    // No result, or a result made for other configs.
    c.notreplayed = !result;
    c.stale = !!result && (!!result.stale || (!!draft && result.draftRev !== draft.rev));
  }
  return c;
}

// ---------- The store ----------

/**
 * Keeps the session, the status and whether the program answers. Options (all for tests): api, events, and clock
 * { now, setTimeout, clearTimeout }.
 *
 * state: { session, status, knownAt, answering, slow, streamLostAt, streamRefused, error, now() }
 *   knownAt: when the last good status arrived (an ISO time), for "Showing what was known at ..."
 *   now(): the program's clock, as the last status gave it: the times it sends are compared with it
 *   session: null until /api/session answered, then "setup", "setup_blocked", "login" or "in"
 *   answering: false when a status fetch failed or timed out, or the event stream has been lost for 10 s
 *   slow: the first request has been pending for a second
 *   streamRefused: the program's sentence when it has no place for one more event stream, else ""
 */
export function createStore(options = {}) {
  const api = options.api || realApi;
  const openEvents = options.events || realEvents;
  const clock = options.clock || {
    now: () => Date.now(),
    setTimeout: (fn, ms) => globalThis.setTimeout(fn, ms),
    clearTimeout: (id) => globalThis.clearTimeout(id),
  };
  let ahead = 0; // how far the program's clock is ahead of the browser's, in milliseconds
  const state = {
    session: null,
    status: null,
    knownAt: null,
    answering: true,
    slow: false,
    streamLostAt: null,
    streamRefused: "",
    error: null,
    now: () => clock.now() + ahead,
  };
  const subscribers = new Set();
  const listeners = new Map(); // event name -> Set of functions
  let stream = null;
  let tick = null;
  let slowTimer = null;
  let lostTimer = null;
  let retryTimer = null; // the wait before the session question is asked again
  let wakeRetry = null; // ends that wait now
  let started = false;
  let stopped = false;
  let hidden = false; // the tab is not shown: it holds no stream (setHidden)
  let live = false; // someone is logged in and the first status was asked for: a stream may be opened
  let probing = false;
  let streamStatuses = 0; // statuses that arrived by the stream: a fetch that began before one is older than it

  const notify = () => {
    for (const fn of [...subscribers]) fn(state);
  };
  const emit = (name, data) => {
    for (const fn of [...(listeners.get(name) || [])]) fn(data);
  };

  function setAnswering(value) {
    if (state.answering === value) return;
    state.answering = value;
    notify();
  }

  function applyStatus(status) {
    state.status = status;
    state.knownAt = new Date(clock.now()).toISOString();
    ahead = (Date.parse(status.now) || clock.now()) - clock.now();
    state.error = null;
    state.slow = false;
    if (slowTimer !== null) {
      clock.clearTimeout(slowTimer);
      slowTimer = null;
    }
    notify();
  }

  // The stream's loss counts from when it began; a loss of 10 s or more means offline even if a fetch works. The tick,
  // the timer and a good status all ask this one question, so the boundary has one answer.
  const streamLostLong = () => state.streamLostAt !== null && clock.now() - state.streamLostAt >= STREAM_LOST_MS;
  function checkStream(fromTimer = false) {
    if (streamLostLong()) {
      setAnswering(false);
      return;
    }
    // A timer may fire a moment early. Wait out the rest, so the limit does not slip to the next tick.
    if (fromTimer && state.streamLostAt !== null) {
      lostTimer = clock.setTimeout(() => checkStream(true), Math.max(1, STREAM_LOST_MS - (clock.now() - state.streamLostAt)));
    }
  }

  function clearLost() {
    state.streamLostAt = null;
    if (lostTimer !== null) {
      clock.clearTimeout(lostTimer);
      lostTimer = null;
    }
  }

  /** Asks the program for its status. Returns true when it answered. */
  async function refreshStatus(opts) {
    const before = streamStatuses;
    try {
      const status = await api.status(opts);
      if (stopped) return false;
      // A status that came by the stream while this fetch was out is newer than the fetch's answer: keep it.
      if (streamStatuses === before) applyStatus(status);
      // A good answer clears "no answer" unless the stream is still lost beyond the limit.
      if (!streamLostLong()) setAnswering(true);
      return true;
    } catch (err) {
      if (stopped) return false;
      state.error = err;
      // Only "no answer" is offline. A refusal (401, 421) is an answer, and 401 already sent the page to log in.
      if (err && err.unreachable) setAnswering(false);
      else notify();
      return false;
    }
  }

  async function probe() {
    if (probing || stopped) return;
    probing = true;
    try {
      await refreshStatus({ timeoutMs: PROBE_TIMEOUT_MS });
    } finally {
      probing = false;
    }
  }

  function schedule() {
    tick = clock.setTimeout(async () => {
      tick = null;
      if (stopped) return;
      checkStream();
      // While the program is not answering or the stream is down, keep asking, so a return is noticed.
      if (!state.answering || state.streamLostAt !== null || state.streamRefused) await probe();
      if (!stopped) schedule();
    }, TICK_MS);
  }

  function connect() {
    if (stopped || stream || hidden || !live) return;
    stream = openEvents({
      open() {
        clearLost();
        state.streamRefused = "";
        setAnswering(true);
        notify();
      },
      refused(err) {
        // Too many pages hold a stream. The program answers, so this page asks it for the status, and says what is wrong.
        if (err.code !== "too_many") return;
        clearLost();
        state.streamRefused = err.message;
        notify();
      },
      error() {
        if (state.streamLostAt === null) {
          state.streamLostAt = clock.now();
          // Exactly when the loss reaches the limit, not at the next tick.
          lostTimer = clock.setTimeout(() => checkStream(true), STREAM_LOST_MS);
        }
        // Do not wait for the limit: if the program is gone, a status fetch fails at once.
        probe();
      },
      async resync() {
        await refreshStatus();
        emit("resync", null);
      },
      status(data) {
        if (data) {
          // An event arrived, so the stream is alive.
          streamStatuses++;
          clearLost();
          applyStatus(data);
          setAnswering(true);
        }
      },
      message: (d) => emit("message", d),
      draft: (d) => emit("draft", d),
      apply: (d) => emit("apply", d),
      replay: (d) => emit("replay", d),
      preview: (d) => emit("preview", d),
    });
  }

  return {
    state,
    getState: () => state,
    conditions: (config, replay) => conditions(state, config, replay),
    /** Calls fn(state) on every change. Returns a function that stops it. */
    subscribe(fn) {
      subscribers.add(fn);
      return () => subscribers.delete(fn);
    },
    /** Calls fn(data) for an event the pages handle themselves: message, draft, apply, replay, preview, resync. */
    on(name, fn) {
      if (!listeners.has(name)) listeners.set(name, new Set());
      listeners.get(name).add(fn);
      return () => listeners.get(name).delete(fn);
    },
    refreshStatus,
    /**
     * A tab that is not shown gives its stream back: a browser opens six connections to one address over plain HTTP, and the
     * program has a place for 20 streams. The resync of the next one covers what happened meanwhile.
     */
    setHidden(value) {
      hidden = value;
      if (!hidden) {
        connect();
        return;
      }
      if (stream) stream.close();
      stream = null;
      state.streamRefused = "";
      clearLost();
    },
    /** "Try now": asks the session question again at once when it was refused, otherwise the status. */
    tryNow() {
      if (wakeRetry) {
        wakeRetry();
        return Promise.resolve(false);
      }
      return refreshStatus({ timeoutMs: PROBE_TIMEOUT_MS });
    },
    /** Asks who is logged in, then (when someone is) loads the status and opens the stream. */
    async start() {
      if (started) return state;
      started = true;
      slowTimer = clock.setTimeout(() => {
        slowTimer = null;
        if (!state.status) {
          state.slow = true;
          notify();
        }
      }, LOADING_AFTER_MS);
      schedule();
      // The session first: without one, nothing else is asked.
      for (;;) {
        try {
          const session = await api.session();
          if (stopped) return state;
          state.session = session && session.state;
          state.error = null;
          setAnswering(true);
          notify();
          break;
        } catch (err) {
          if (stopped) return state;
          state.error = err;
          // Only "no answer" is offline: a 421 or a 500 means the program answered. It is asked again, slowly, since
          // asking faster will not change a refusal.
          if (err && err.unreachable) setAnswering(false);
          else notify();
          await new Promise((resolve) => {
            wakeRetry = () => {
              if (retryTimer !== null) clock.clearTimeout(retryTimer);
              retryTimer = wakeRetry = null;
              resolve();
            };
            retryTimer = clock.setTimeout(wakeRetry, err && err.unreachable ? TICK_MS : REFUSED_RETRY_MS);
          });
          if (stopped) return state;
        }
      }
      if (state.session !== "in") return state;
      await refreshStatus();
      live = true;
      connect();
      return state;
    },
    stop() {
      stopped = true;
      if (tick !== null) clock.clearTimeout(tick);
      if (slowTimer !== null) clock.clearTimeout(slowTimer);
      if (lostTimer !== null) clock.clearTimeout(lostTimer);
      if (wakeRetry) wakeRetry();
      if (stream) stream.close();
    },
  };
}

// ---------- Words ----------

let labelsPromise = null;
/**
 * The words of the interface (/assets/labels.json), fetched once. Every sentence a page shows that is not made of
 * data lives there, so one place holds the wording. A failed fetch is tried again at the next call.
 */
export function loadLabels(fetchFn = globalThis.fetch) {
  if (!labelsPromise) {
    labelsPromise = fetchFn("/assets/labels.json", { credentials: "same-origin" })
      .then((res) => {
        if (!res.ok) throw new Error("labels " + res.status);
        return res.json();
      })
      .catch((err) => {
        labelsPromise = null;
        throw err;
      });
  }
  return labelsPromise;
}

/** Fills "{name}" holes in a sentence from labels.json: fill("Try again in {wait}.", { wait: "5 minutes" }). */
export function fill(template, values) {
  return String(template).replace(/\{(\w+)\}/g, (hole, key) => (key in values ? String(values[key]) : hole));
}
