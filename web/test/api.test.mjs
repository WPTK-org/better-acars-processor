import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import { ApiError, api, events, loginUrl, request, safeNext } from "../assets/js/api.js";
import { buttonText, destination, errorText, pageTitle } from "../assets/js/login.js";

// A fetch that answers from a script, and remembers what it was asked.
function fakeFetch(...answers) {
  const calls = [];
  globalThis.fetch = async (url, init) => {
    calls.push({ url, init });
    const next = answers.shift();
    if (next instanceof Error) throw next;
    const { status = 200, body, raw } = next;
    const text = raw !== undefined ? raw : body === undefined ? "" : JSON.stringify(body);
    return { status, ok: status >= 200 && status < 300, text: async () => text };
  };
  return calls;
}

function fakeLocation(pathname, search = "") {
  const where = { pathname, search, assigned: [], assign(url) { this.assigned.push(url); } };
  globalThis.location = where;
  return where;
}

test.beforeEach(() => fakeLocation("/messages", "?q=N00001"));

test("a good answer is its JSON, and a 204 is null", async () => {
  fakeFetch({ body: { state: "login" } }, { status: 204 });
  assert.deepEqual(await api.session(), { state: "login" });
  assert.equal(await api.logout(), null);
});

test("requests carry the session, ask for JSON and send JSON on a write", async () => {
  const calls = fakeFetch({ status: 204 }, { body: {} });
  await api.logout();
  await api.status();
  const [write, read] = calls;
  assert.equal(write.url, "/api/logout");
  assert.equal(write.init.method, "POST");
  assert.equal(write.init.credentials, "same-origin");
  assert.equal(write.init.headers["Content-Type"], "application/json");
  assert.equal(write.init.body, "{}");
  assert.equal(read.init.method, "GET");
  assert.equal(read.init.body, undefined);
  assert.equal(read.init.headers["Content-Type"], undefined);
  assert.ok(write.init.signal, "a timeout is set");
});

/** The routes of the program, as its code registers them: "GET /api/messages/{id}". */
function programRoutes() {
  const dir = new URL("../../internal/app/", import.meta.url);
  const code = readdirSync(dir).filter((f) => f.endsWith(".go") && !f.endsWith("_test.go")).map((f) => readFileSync(new URL(f, dir), "utf8")).join("\n");
  return [...code.matchAll(/\.Handle(?:Func)?\("([A-Z]+ \/api\/[^"]*)"/g)].map((m) => m[1]).sort();
}

test("every route of the program has its function, with the right method and path", async () => {
  const cases = [
    [() => api.session(), "GET", "/api/session"],
    [() => api.setup("CODE", "pw"), "POST", "/api/setup", { code: "CODE", password: "pw" }],
    [() => api.login("pw"), "POST", "/api/login", { password: "pw" }],
    [() => api.logout(), "POST", "/api/logout"],
    [() => api.password("a", "b"), "POST", "/api/password", { current: "a", new: "b" }],
    [() => api.access(), "GET", "/api/access"],
    [() => api.setAccess({ metricsToken: "new" }), "POST", "/api/access", { metricsToken: "new" }],
    [() => api.status(), "GET", "/api/status"],
    [() => api.config(), "GET", "/api/config"],
    [() => api.schema(), "GET", "/api/schema"],
    [() => api.draftOps("r1", [{ op: "unset", path: ["A"] }]), "POST", "/api/draft/ops", { rev: "r1", ops: [{ op: "unset", path: ["A"] }] }],
    [() => api.draftDelete("r1"), "DELETE", "/api/draft"],
    [() => api.draftCheck(), "POST", "/api/draft/check"],
    [() => api.apply("r1", { dropWaiting: true }), "POST", "/api/apply", { rev: "r1", dropWaiting: true }],
    [() => api.restore(), "POST", "/api/restore", {}],
    [() => api.reload({ dropWaiting: true }), "POST", "/api/reload", { dropWaiting: true }],
    [() => api.messages(), "GET", "/api/messages"],
    [() => api.message("m12"), "GET", "/api/messages/m12"],
    [() => api.replayStart({ last: 50 }), "POST", "/api/replay", { range: { last: 50 } }],
    [() => api.replayStop(), "DELETE", "/api/replay"],
    [() => api.replay(), "GET", "/api/replay"],
    [() => api.replayRows({ change: "newly", offset: 0, limit: 50, q: "" }), "GET", "/api/replay/rows?change=newly&offset=0&limit=50"],
    [() => api.tracks(), "GET", "/api/tracks"],
    [() => api.track("N0000A"), "GET", "/api/tracks/N0000A"],
    [() => api.llmTest(2, "annotate"), "POST", "/api/llm/test", { step: 2, module: "annotate" }],
    [() => api.llmSignin(), "GET", "/api/llm/signin"],
    [() => api.llmSigninStart("chatgpt"), "POST", "/api/llm/signin/start", { provider: "chatgpt" }],
    [() => api.llmSigninFinish("id1", "pasted"), "POST", "/api/llm/signin/finish", { id: "id1", input: "pasted" }],
    [() => api.llmSignout("gemini"), "POST", "/api/llm/signout", { provider: "gemini" }],
    [() => api.llmModels("chatgpt"), "GET", "/api/llm/signin/models?provider=chatgpt"],
  ];
  // The event stream is opened by events(), which has tests of its own.
  const names = { m12: "{id}", N0000A: "{aircraft}" };
  const asked = cases.map(([, method, url]) => method + " " + url.split("?")[0].replace(/[^/]+$/, (last) => names[last] || last));
  assert.deepEqual([...asked, "GET /api/events"].sort(), programRoutes());
  for (const [call, method, url, body] of cases) {
    const calls = fakeFetch({ status: 204 });
    await call();
    assert.equal(calls[0].init.method, method, url);
    assert.equal(calls[0].url, url);
    // A write with no payload of its own sends {} (the edge refuses a write that does not say it is JSON); a read sends none.
    const expected = body !== undefined ? body : method === "GET" ? undefined : {};
    const sent = calls[0].init.body === undefined ? undefined : JSON.parse(calls[0].init.body);
    assert.deepEqual(sent, expected, method + " " + url);
    if (method !== "GET") assert.equal(calls[0].init.headers["Content-Type"], "application/json", url);
  }
  const calls = fakeFetch({ status: 204 });
  await api.draftDelete("rev-1");
  assert.equal(calls[0].init.headers["If-Match"], "rev-1");
});

test("an id in a path is encoded", async () => {
  const calls = fakeFetch({ status: 404, body: { error: "not_found" } });
  await assert.rejects(api.message("m1/../x"), { code: "not_found" });
  assert.equal(calls[0].url, "/api/messages/m1%2F..%2Fx");
});

test("an error answer becomes an ApiError with its code and extra fields", async () => {
  fakeFetch({ status: 409, body: { error: "rev", message: "The draft changed.", draft: { rev: "x" } } });
  await assert.rejects(api.draftOps("r", []), (err) => {
    assert.ok(err instanceof ApiError);
    assert.equal(err.status, 409);
    assert.equal(err.code, "rev");
    assert.equal(err.message, "The draft changed.");
    assert.deepEqual(err.draft, { rev: "x" });
    assert.equal(err.unreachable, false);
    return true;
  });
});

test("a wait is in retryAfter, and an answer with no sentence gets one", async () => {
  fakeFetch({ status: 429, body: { error: "slow_down", retryAfter: 30 } });
  await assert.rejects(api.login("x"), (err) => err.code === "slow_down" && err.retryAfter === 30 && /try/i.test(err.message));
});

test("an answer that is not JSON is still an error with the status", async () => {
  fakeFetch({ status: 502, raw: "<html>Bad gateway</html>" });
  await assert.rejects(api.status(), (err) => err.status === 502 && err.code === "http_502" && /502/.test(err.message));
});

test("no answer at all is status 0: offline, or timeout", async () => {
  fakeFetch(new TypeError("fetch failed"));
  await assert.rejects(api.status(), (err) => err.status === 0 && err.code === "offline" && err.unreachable);
  const timeout = new Error("The operation was aborted due to timeout");
  timeout.name = "TimeoutError";
  fakeFetch(timeout);
  await assert.rejects(api.status(), (err) => err.status === 0 && err.code === "timeout" && err.unreachable);
});

test("a request really gives up: the signal carries a timeout", { timeout: 10000 }, async () => {
  const calls = fakeFetch({ status: 204 });
  await request("GET", "/api/status", undefined, { timeoutMs: 5 });
  const signal = calls[0].init.signal;
  while (!signal.aborted) await new Promise((resolve) => setTimeout(resolve, 1));
  assert.equal(signal.reason.name, "TimeoutError");
});

test("the default limit is 10 seconds, and a caller can ask for less", async () => {
  const seen = [];
  const real = AbortSignal.timeout;
  AbortSignal.timeout = (ms) => (seen.push(ms), real.call(AbortSignal, ms));
  try {
    fakeFetch({ status: 204 }, { status: 204 });
    await api.status();
    await api.status({ timeoutMs: 4000 });
  } finally {
    AbortSignal.timeout = real;
  }
  assert.deepEqual(seen, [10000, 4000]);
});

test("a timeout while the body is being read is no answer, not an empty one", async () => {
  const timeout = new Error("The operation was aborted due to timeout");
  timeout.name = "TimeoutError";
  globalThis.fetch = async () => ({ status: 200, ok: true, text: async () => { throw timeout; } });
  await assert.rejects(api.status(), (err) => err instanceof ApiError && err.status === 0 && err.code === "timeout" && err.unreachable);
});

test("a good status with a body that is not JSON is an error, not null", async () => {
  fakeFetch({ status: 200, raw: "<html>proxy</html>" });
  await assert.rejects(api.status(), (err) => err instanceof ApiError && err.status === 200 && err.code === "bad_body");
  fakeFetch({ status: 200, raw: "" });
  assert.equal(await api.status(), null, "an empty body is still null");
});

test("a 401 whose code is not login does not leave the page", async () => {
  const where = fakeLocation("/settings", "");
  fakeFetch({ status: 401, body: { error: "wrong" } }, { status: 401, raw: "denied" });
  await assert.rejects(api.password("a", "b"), { code: "wrong" });
  await assert.rejects(api.status(), { status: 401, code: "http_401" });
  assert.deepEqual(where.assigned, []);
});

test("a 401 login sends the page to /login with where it was", async () => {
  const where = fakeLocation("/messages", "?q=N00001&outcome=failed");
  fakeFetch({ status: 401, body: { error: "login" } });
  await assert.rejects(api.messages(), { status: 401, code: "login" });
  assert.deepEqual(where.assigned, ["/login?next=" + encodeURIComponent("/messages?q=N00001&outcome=failed")]);
});

test("a wrong password is a 401 too, and does not leave the login page", async () => {
  const where = fakeLocation("/login", "?next=%2Fpipeline");
  fakeFetch({ status: 401, body: { error: "wrong" } }, { status: 401, body: { error: "login" } });
  await assert.rejects(api.login("x"), { code: "wrong" });
  await assert.rejects(api.status(), { code: "login" });
  assert.deepEqual(where.assigned, []);
});

test("loginUrl keeps the path and query, encoded", () => {
  assert.equal(loginUrl({ pathname: "/settings", search: "" }), "/login?next=%2Fsettings");
  assert.equal(loginUrl({ pathname: "/pipeline", search: "?step=s2" }), "/login?next=" + encodeURIComponent("/pipeline?step=s2"));
  // The part of the page comes back too: a link to one group of settings still lands on it after the login.
  assert.equal(loginUrl({ pathname: "/settings", search: "", hash: "#set-sources" }), "/login?next=" + encodeURIComponent("/settings#set-sources"));
  assert.equal(safeNext("/settings#set-sources"), "/settings#set-sources");
});

test("safeNext keeps a path of this site and nothing else", () => {
  // "/%2f/evil.example/.." is one path of this site (the browser does not decode %2f into a host): it is kept as it is.
  for (const ok of ["/pipeline", "/messages?msg=m12&q=a b", "/settings#top", "/a/b/c", "/", "/%2f/evil.example/.."]) assert.equal(safeNext(ok), ok);
  const bad = [
    "//evil.example", "//evil.example/pipeline", "/\\evil.example", "/\\/evil.example", "https://evil.example", "http://evil.example/x",
    "javascript:alert(1)", "evil.example", "pipeline", "", null, undefined, 42, {}, "\\\\evil.example", "/\t/evil.example", "/\n/evil.example",
    "/\r/evil.example", " /pipeline", "data:text/html,x", "/" + "a".repeat(3000),
  ];
  for (const b of bad) assert.equal(safeNext(b), "/pipeline", JSON.stringify(b));
});

test("after a login, next goes to /pipeline unless it is a path of this site", () => {
  assert.equal(destination("?next=//evil.example"), "/pipeline");
  assert.equal(destination("?next=https://evil.example"), "/pipeline");
  assert.equal(destination("?next=https%3A%2F%2Fevil.example"), "/pipeline");
  assert.equal(destination("?next=%2F%2Fevil.example"), "/pipeline");
  assert.equal(destination("?next=%2F%5Cevil.example"), "/pipeline");
  assert.equal(destination("?next=%2Fmessages%3Fmsg%3Dm3"), "/messages?msg=m3");
  assert.equal(destination(""), "/pipeline");
  assert.equal(destination("?next=%2Flogin%3Fnext%3D%2Fx"), "/pipeline", "never back to the login page");
});

test("login errors are said in plain words", () => {
  const words = {
    errors: {
      slow_down: "Too many tries. Try again in {wait}.", wrong: "That password is not right.", offline: "The program is not answering.",
      other: "Something went wrong ({status}).",
    },
  };
  assert.equal(errorText(words, new ApiError(429, "slow_down", "", { retryAfter: 21600 })), "Too many tries. Try again in about 6 hours.");
  assert.equal(errorText(words, new ApiError(429, "slow_down", "", { retryAfter: 30 })), "Too many tries. Try again in 30 seconds.");
  assert.equal(errorText(words, new ApiError(401, "wrong", "")), "That password is not right.");
  assert.equal(errorText(words, new ApiError(0, "weird", "")), "The program is not answering.");
  assert.equal(errorText(words, new ApiError(500, "internal", "")), "Something went wrong (500).");
});

// ---------- The event stream ----------

class FakeSource {
  static all = [];
  constructor(url) {
    this.url = url;
    this.readyState = 0;
    this.listeners = {};
    FakeSource.all.push(this);
  }
  addEventListener(name, fn) { (this.listeners[name] ||= []).push(fn); }
  close() { this.readyState = 2; this.closed = true; }
  send(name, data) { for (const fn of this.listeners[name] || []) fn({ data: typeof data === "string" ? data : JSON.stringify(data) }); }
}

function fakeTimers() {
  const queue = [];
  return { setTimeout: (fn, ms) => queue.push({ fn, ms }), clearTimeout() {}, queue };
}

test("events hands each event's data to its handler", () => {
  FakeSource.all = [];
  const seen = [];
  const t = fakeTimers();
  const stream = events(
    { resync: (d) => seen.push(["resync", d]), status: (d) => seen.push(["status", d]), message: (d) => seen.push(["message", d]), open: () => seen.push(["open"]) },
    { EventSource: FakeSource, ...t },
  );
  const [source] = FakeSource.all;
  assert.equal(source.url, "/api/events");
  source.onopen();
  source.send("resync", {});
  source.send("status", { run: { state: "running" } });
  source.send("message", { id: "m1" });
  source.send("message", "{broken");
  source.send("draft", {}); // no handler: ignored
  assert.deepEqual(seen, [["open"], ["resync", {}], ["status", { run: { state: "running" } }], ["message", { id: "m1" }]]);
  stream.close();
  assert.equal(source.closed, true);
});

test("when the browser gives up on the stream, a new one is opened, slower each time", () => {
  FakeSource.all = [];
  const errors = [];
  const t = fakeTimers();
  events({ error: () => errors.push(1) }, { EventSource: FakeSource, ...t });
  FakeSource.all[0].readyState = 2;
  FakeSource.all[0].onerror();
  assert.equal(t.queue.length, 1);
  assert.equal(t.queue[0].ms, 3000);
  t.queue.shift().fn();
  assert.equal(FakeSource.all.length, 2);
  FakeSource.all[1].readyState = 2;
  FakeSource.all[1].onerror();
  assert.equal(t.queue[0].ms, 6000);
  // A connection that opens starts the delay again.
  t.queue.shift().fn();
  FakeSource.all[2].onopen();
  FakeSource.all[2].readyState = 2;
  FakeSource.all[2].onerror();
  assert.equal(t.queue[0].ms, 3000);
  assert.equal(errors.length, 3);
});

test("while the browser is retrying by itself, nothing is opened twice", () => {
  FakeSource.all = [];
  const t = fakeTimers();
  events({}, { EventSource: FakeSource, ...t });
  FakeSource.all[0].readyState = 0; // CONNECTING: the browser's own retry
  FakeSource.all[0].onerror();
  assert.equal(t.queue.length, 0);
  assert.equal(FakeSource.all.length, 1);
});

test("after close, a late error opens nothing", () => {
  FakeSource.all = [];
  const t = fakeTimers();
  const stream = events({}, { EventSource: FakeSource, ...t });
  stream.close();
  FakeSource.all[0].onerror();
  assert.equal(t.queue.length, 0);
});

test("a stream the program refused is asked for once more to learn why, so a 401 sends the page to login", async () => {
  FakeSource.all = [];
  const where = fakeLocation("/pipeline", "");
  const calls = fakeFetch({ status: 401, body: { error: "login" } });
  const t = fakeTimers();
  events({}, { EventSource: FakeSource, ...t });
  FakeSource.all[0].readyState = 2;
  FakeSource.all[0].onerror();
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/api/events");
  assert.deepEqual(where.assigned, ["/login?next=%2Fpipeline"]);
  assert.equal(t.queue.length, 1, "and the retry is still scheduled");
});

test("why a stream was refused goes to the page in the program's words; a stream that is taken after all is let go at once", async () => {
  const refused = [];
  const t = fakeTimers();
  const refuse = async () => {
    FakeSource.all = [];
    events({ refused: (err) => refused.push([err.code, err.message]) }, { EventSource: FakeSource, ...t });
    FakeSource.all[0].readyState = 2;
    FakeSource.all[0].onerror();
    await new Promise((resolve) => setImmediate(resolve));
  };
  fakeFetch({ status: 503, body: { error: "too_many", message: "too many pages are open on the event stream" } });
  await refuse();
  assert.deepEqual(refused, [["too_many", "too many pages are open on the event stream"]]);
  let let_go = 0;
  globalThis.fetch = async () => ({ ok: true, status: 200, body: { cancel: async () => let_go++ }, text: () => new Promise(() => {}) });
  await refuse();
  assert.equal(let_go, 1, "a place on the stream is not held for nothing");
  assert.equal(refused.length, 1);
});

test("a stream the browser retries by itself asks nothing more", async () => {
  FakeSource.all = [];
  const calls = fakeFetch();
  events({}, { EventSource: FakeSource, ...fakeTimers() });
  FakeSource.all[0].readyState = 0;
  FakeSource.all[0].onerror();
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(calls.length, 0);
});

test("the login button always says something: its action, or 'Please wait' while a request is out", () => {
  const words = { buttons: { setup: "Set password", login: "Log in", busy: "Please wait" } };
  assert.equal(buttonText(words, "setup", false), "Set password");
  assert.equal(buttonText(words, "login", false), "Log in");
  assert.equal(buttonText(words, "login", true), "Please wait");
  assert.equal(buttonText(words, "setup", true), "Please wait");
});

test("a request can ask the browser to finish it after the page is gone", async () => {
  const calls = fakeFetch({ body: { draft: null } }, { body: { draft: null } });
  await api.draftOps("r1", [], { keepalive: true });
  await api.draftOps("r1", []);
  assert.equal(calls[0].init.keepalive, true);
  assert.equal(calls[1].init.keepalive, undefined);
});

test("the password goes in the body of a draft write only when given, and is not an option", async () => {
  const calls = fakeFetch({ body: { draft: null } }, { body: { draft: null } });
  await api.draftOps("r1", [], { password: "made-up-word", keepalive: true });
  await api.draftOps("r1", []);
  assert.deepEqual(JSON.parse(calls[0].init.body), { rev: "r1", ops: [], password: "made-up-word" });
  assert.equal(calls[0].init.keepalive, true);
  assert.deepEqual(JSON.parse(calls[1].init.body), { rev: "r1", ops: [] });
});

test("the tab's name follows the heading of the login page", () => {
  assert.equal(pageTitle("Log in · better-acars-processor", "Set a password"), "Set a password · better-acars-processor");
  assert.equal(pageTitle("Log in · better-acars-processor", "Log in"), "Log in · better-acars-processor");
  assert.equal(pageTitle("Log in", "Set a password"), "Set a password");
});
