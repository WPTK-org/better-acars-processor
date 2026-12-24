// The one place the page talks to the program: one function per route of the API, and the event stream.
// A route's answer is its JSON, or null for a 204. A failure throws ApiError. A 401 "login" (the session is gone or
// there never was one) also sends the page to /login, which brings it back here after the login.

const TIMEOUT_MS = 10000;

/** What went wrong with a request. status is 0 when the program gave no answer at all. */
export class ApiError extends Error {
  constructor(status, code, message, extra) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    Object.assign(this, extra);
  }
  /** The program did not answer (down, unreachable or too slow), as opposed to answering with a refusal. */
  get unreachable() {
    return this.status === 0;
  }
}

// Used only when the program's answer carries no sentence of its own.
function fallbackMessage(status, code) {
  if (status === 0) return code === "timeout" ? "The program did not answer in time." : "The program did not answer.";
  if (status === 401) return "You are not logged in.";
  if (status === 421) return "This name is not allowed. Open the program by an address it allows (its IP, or 127.0.0.1 on the machine), then add this name under Settings, Login and access.";
  if (status === 429) return "Too many tries. Wait a little and try again.";
  return "The program refused the request (" + status + ").";
}

/**
 * next is where to go after the login. It is used only when it is a path on this site: it starts with one "/", not
 * "//" or "/\", holds no control character (a browser drops a tab or line break, so "/<tab>/host" would become
 * "//host") and reads back as a path of this origin. Anything else gives "/pipeline".
 */
export function safeNext(next) {
  const fallback = "/pipeline";
  if (typeof next !== "string" || next.length === 0 || next.length > 2048) return fallback;
  if (next[0] !== "/" || next[1] === "/" || next[1] === "\\") return fallback;
  // eslint-disable-next-line no-control-regex
  if (/[\u0000-\u001f\u007f]/.test(next)) return fallback;
  try {
    const url = new URL(next, "http://bap.invalid");
    if (url.origin !== "http://bap.invalid") return fallback;
  } catch {
    return fallback;
  }
  return next;
}

/** The login page's address with the place to come back to: the path, its query and the part of the page (#set-sources). */
export function loginUrl(loc) {
  const here = (loc && loc.pathname ? loc.pathname : "/pipeline") + (loc && loc.search ? loc.search : "") + (loc && loc.hash ? loc.hash : "");
  return "/login?next=" + encodeURIComponent(safeNext(here));
}

const hooks = {
  // Called for a 401 "login". The default sends the page to the login; the login page itself stays where it is.
  login() {
    const loc = globalThis.location;
    if (!loc || loc.pathname === "/login") return;
    loc.assign(loginUrl(loc));
  },
};

/** Replaces what a 401 does (a test, or a page that handles it itself). Returns the old one. */
export function onLogin(fn) {
  const old = hooks.login;
  hooks.login = fn;
  return old;
}

/**
 * One request. method and path are as in the API contract. body is sent as JSON when given (a write with no body
 * sends {}). opts: { timeoutMs, headers, keepalive, refusalOnly (a good answer is let go unread, and is null) }.
 */
export async function request(method, path, body, opts = {}) {
  const init = {
    method,
    credentials: "same-origin",
    cache: "no-store",
    headers: { Accept: "application/json", ...(opts.headers || {}) },
    signal: AbortSignal.timeout(opts.timeoutMs || TIMEOUT_MS),
  };
  if (opts.keepalive) init.keepalive = true; // the browser finishes it after the page is gone
  if (method !== "GET" && method !== "HEAD") {
    init.headers["Content-Type"] = "application/json";
    init.body = JSON.stringify(body === undefined ? {} : body);
  }
  let res;
  try {
    res = await globalThis.fetch(path, init);
  } catch (err) {
    const timedOut = err && (err.name === "TimeoutError" || err.name === "AbortError");
    const code = timedOut ? "timeout" : "offline";
    throw new ApiError(0, code, fallbackMessage(0, code));
  }
  if (res.status === 204) return null;
  if (res.ok && opts.refusalOnly) {
    await res.body.cancel();
    return null;
  }
  let data = null;
  let parsed = true;
  try {
    const text = await res.text();
    data = text ? JSON.parse(text) : null;
  } catch (err) {
    // The timeout covers the body too: a body that stalls is "no answer", not an answer with nothing in it.
    if (err && (err.name === "TimeoutError" || err.name === "AbortError")) throw new ApiError(0, "timeout", fallbackMessage(0, "timeout"));
    data = null; // an answer that is not JSON (a proxy's page, say): the status tells enough
    parsed = false;
  }
  if (res.ok) {
    if (!parsed) throw new ApiError(res.status, "bad_body", "The program's answer could not be read.");
    return data;
  }
  const { error, message, ...extra } = data && typeof data === "object" ? data : {};
  const code = typeof error === "string" ? error : "http_" + res.status;
  const err = new ApiError(res.status, code, typeof message === "string" && message ? message : fallbackMessage(res.status, code), extra);
  if (res.status === 401 && code === "login") hooks.login();
  throw err;
}

const enc = encodeURIComponent;
const get = (path, opts) => request("GET", path, undefined, opts);
const post = (path, body, opts) => request("POST", path, body, opts);

function query(params) {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params || {})) if (v !== undefined && v !== null && v !== "") q.set(k, String(v));
  const s = q.toString();
  return s ? "?" + s : "";
}

/** One function per route. Each returns the parsed answer, or null for a 204. */
export const api = {
  // Session and access
  session: () => get("/api/session"),
  setup: (code, password) => post("/api/setup", { code, password }),
  login: (password) => post("/api/login", { password }),
  logout: () => post("/api/logout", {}),
  password: (current, next) => post("/api/password", { current, new: next }),
  access: () => get("/api/access"),
  setAccess: (change) => post("/api/access", change),
  // Status and config
  status: (opts) => get("/api/status", opts),
  config: () => get("/api/config"),
  schema: () => get("/api/schema"),
  // Draft
  // opts.password goes in the body (only when given, for this one request); the rest are the request's options.
  draftOps: (rev, ops, opts) => {
    const { password, ...rest } = opts || {};
    return post("/api/draft/ops", { rev, ops, ...(password ? { password } : {}) }, rest);
  },
  draftDelete: (rev) => request("DELETE", "/api/draft", undefined, { headers: { "If-Match": rev } }),
  draftCheck: () => post("/api/draft/check", {}),
  // Apply, restore and reload
  apply: (rev, flags) => post("/api/apply", { rev, ...(flags || {}) }),
  restore: (flags) => post("/api/restore", flags || {}),
  reload: (flags) => post("/api/reload", flags || {}),
  // Messages
  messages: () => get("/api/messages"),
  message: (id) => get("/api/messages/" + enc(id)),
  // Replay
  replayStart: (range) => post("/api/replay", { range }),
  replayStop: () => request("DELETE", "/api/replay"),
  replay: () => get("/api/replay"),
  replayRows: (params) => get("/api/replay/rows" + query(params)),
  // Language model: a test of the saved config (up to 60 s), and the browser sign-ins (a code is exchanged in up to 2 min)
  llmTest: (step, module) => post("/api/llm/test", { step, module }, { timeoutMs: 65000 }),
  llmSignin: () => get("/api/llm/signin"),
  llmSigninStart: (provider) => post("/api/llm/signin/start", { provider }, { timeoutMs: 30000 }),
  llmSigninFinish: (id, input) => post("/api/llm/signin/finish", { id, input }, { timeoutMs: 130000 }),
  llmSignout: (provider) => post("/api/llm/signout", { provider }, { timeoutMs: 65000 }),
  llmModels: (provider) => get("/api/llm/signin/models" + query({ provider }), { timeoutMs: 130000 }),
  // Tracks
  tracks: () => get("/api/tracks"),
  track: (aircraft) => get("/api/tracks/" + enc(aircraft)),
};

const EVENT_NAMES = ["status", "message", "draft", "apply", "replay", "preview", "resync"];

/**
 * Opens the event stream. handlers is { status, message, draft, apply, replay, preview, resync, open, error, refused }, each
 * called with the event's parsed data. The program sends "resync" first on every connection and whenever it dropped
 * updates for this client: the page fetches what it shows again. The browser reconnects by itself after a break; when
 * it gives up (the program refused the stream) this asks for the stream once more to learn why (a 401 sends the page
 * to /login; refused gets the ApiError of any other refusal), then tries again every few seconds, slower each time. Returns
 * { close() }. opts.EventSource and opts.setTimeout are for tests.
 */
export function events(handlers = {}, opts = {}) {
  const ES = opts.EventSource || globalThis.EventSource;
  const later = opts.setTimeout || globalThis.setTimeout.bind(globalThis);
  const stop = opts.clearTimeout || globalThis.clearTimeout.bind(globalThis);
  let source = null;
  let timer = null;
  let closed = false;
  let delay = 3000;
  // The browser does not tell why a stream was refused (401 after the session ended, 503 too many). The same request made
  // by fetch does, and its 401 runs the login hook.
  const why = () => request("GET", "/api/events", undefined, { timeoutMs: 4000, refusalOnly: true });

  function connect() {
    timer = null;
    source = new ES("/api/events");
    source.onopen = () => {
      delay = 3000;
      if (handlers.open) handlers.open();
    };
    for (const name of EVENT_NAMES) {
      source.addEventListener(name, (e) => {
        let data = null;
        try {
          data = e.data ? JSON.parse(e.data) : null;
        } catch {
          return; // a broken line is not worth stopping the stream for
        }
        if (handlers[name]) handlers[name](data, e);
      });
    }
    source.onerror = () => {
      if (closed) return;
      if (handlers.error) handlers.error();
      // CLOSED (2): the browser will not retry by itself.
      if (source.readyState === 2) {
        source.close();
        why().catch((err) => {
          if (!closed && !err.unreachable && handlers.refused) handlers.refused(err);
        });
        timer = later(connect, delay);
        delay = Math.min(delay * 2, 15000);
      }
    };
  }
  connect();
  return {
    close() {
      closed = true;
      if (timer !== null) stop(timer);
      if (source) source.close();
    },
  };
}
