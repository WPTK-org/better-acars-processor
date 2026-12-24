import test from "node:test";
import assert from "node:assert/strict";
import { NAV, bannerModel, mount, regionKeys, shell, sourcesModel, sourcesRow } from "../assets/js/shell.js";
import { flat, installDom, visibleText } from "./dom.mjs";
import { conditions } from "../assets/js/store.js";
import { readFileSync } from "node:fs";
import { runInNewContext } from "node:vm";

const words = JSON.parse(readFileSync(new URL("../assets/labels.json", import.meta.url), "utf8"));

const source = (state, extra = {}) => ({ key: "ACARS", name: "acars", transport: "tcp", host: "127.0.0.1", port: 15550, state, since: null, received: 12, lastMessageAt: null, ...extra });
const statusOf = (over = {}) => ({
  version: "3.0.0", run: { id: 1, state: "running", lines: [] }, timezone: "America/New_York",
  sources: [source("connected"), source("disconnected", { key: "VDLM2", name: "vdlm2", port: 15555, received: 0 })],
  counts: { received: 12, intake: [{ reason: "duplicate", count: 3 }], intakeTotal: 3 }, apply: null, ...over,
});
const stateOf = (over = {}) => ({ session: "in", status: statusOf(), knownAt: "2026-12-22T13:14:19.000Z", answering: true, slow: false, streamLostAt: null, error: null, now: () => Date.parse("2026-12-22T13:20:00Z"), ...over });

test("a state that shows the same thing has the same keys, however often the store notifies", () => {
  const a = regionKeys(stateOf({ answering: false }));
  // Two seconds later: a new error object, a new time of asking, the same picture.
  const b = regionKeys(stateOf({ answering: false, error: new Error("again"), now: () => Date.parse("2026-12-22T13:20:02Z") }));
  assert.deepEqual(a, b);
  assert.deepEqual(regionKeys(stateOf()), regionKeys(stateOf({ error: new Error("x") })));
});

test("keys change when what is shown changes", () => {
  const up = regionKeys(stateOf());
  const down = regionKeys(stateOf({ answering: false }));
  assert.notEqual(up.top, down.top);
  assert.notEqual(up.banner, down.banner);
  assert.notEqual(up.sources, down.sources, "the marks go when the program stops answering");
  const more = regionKeys(stateOf({ status: statusOf({ counts: { received: 13, intake: [], intakeTotal: 0 } }) }));
  assert.notEqual(up.sources, more.sources);
  assert.equal(up.banner, more.banner);
  assert.equal(up.top, more.top);
});

test("the offline banner uses the plan's words and says when the page last knew", () => {
  const state = stateOf({ answering: false });
  const model = bannerModel(conditions(state), state);
  assert.equal(model.title, "The program is not answering");
  assert.deepEqual(model.lines, [
    "Check that it is running. This page tries again by itself.",
    "Showing what was known at 08:14:19 EST (13:14:19 UTC).",
  ]);
});

test("the button beside a sentence that says Try again reads Try again; beside the page's own retries it reads Try now", () => {
  const off = stateOf({ answering: false });
  assert.equal(bannerModel(conditions(off), off).action, "Try now");
  const refused = stateOf({ session: null, error: { status: 500, message: "from the program" } });
  const words = { errors: { refused: "Try again, or check the log.", tryAgain: "Try again", tryNow: "Try now" } };
  assert.equal(bannerModel(conditions(refused), refused, words).action, "Try again");
  assert.equal(bannerModel(conditions(refused), refused).action, "Try again", "without the words file the same");
});

test("the known-at line is left out when the page never had an answer, and the banner goes when the program is back", () => {
  const first = stateOf({ answering: false, status: null, knownAt: null });
  assert.deepEqual(bannerModel(conditions(first), first).lines, ["Check that it is running. This page tries again by itself."]);
  const back = stateOf();
  assert.equal(bannerModel(conditions(back), back), null);
});

test("the known-at time is in the set zone with UTC in brackets, and one time only when the zone is UTC", () => {
  const state = stateOf({ answering: false, status: statusOf({ timezone: "UTC" }) });
  assert.equal(bannerModel(conditions(state), state).lines[1], "Showing what was known at 13:14:19 UTC.");
});

test("the 'not running' banner blames the config only when the run failed", () => {
  const failed = stateOf({ status: statusOf({ run: { state: "failed", lines: [] } }) });
  assert.match(bannerModel(conditions(failed), failed).lines[0], /config it could not use/);
  const lines = stateOf({ status: statusOf({ run: { state: "failed", lines: ["bad key at line 4"] } }) });
  assert.deepEqual(bannerModel(conditions(lines), lines).log, ["bad key at line 4"]);
  // The restarting stage failed while the run is not marked failed: no blame on the config.
  const apply = stateOf({ status: statusOf({ apply: { state: "failed", stage: 4 } }) });
  const model = bannerModel(conditions(apply), apply);
  assert.equal(model.kind, "norestart");
  assert.doesNotMatch(model.lines.join(" "), /config/);
});

test("while the program is gone, no source shows a state mark, and what was known is named", () => {
  const live = sourcesModel(statusOf(), false);
  assert.equal(live.offline, false);
  assert.deepEqual(live.sources.map((s) => s.mark), ["check", "alert"]);
  const gone = sourcesModel(statusOf(), true);
  assert.equal(gone.offline, true);
  assert.deepEqual(gone.sources.map((s) => s.words), live.sources.map((s) => s.words), "the words stay");
});

test("a source with no host is shown as listening on every address", () => {
  const model = sourcesModel(statusOf({ sources: [source("listening", { host: "", port: 5550 })] }), false);
  assert.equal(model.sources[0].where, "0.0.0.0:5550");
});

test("the dropped-at-intake total is shown when there are reasons or a total", () => {
  assert.equal(sourcesModel(statusOf(), false).hasDropped, true);
  assert.equal(sourcesModel(statusOf({ counts: { received: 1 } }), false).hasDropped, false);
  assert.equal(sourcesModel(statusOf(), false).droppedTotal, 3);
});

test("a refused session question has its own banner: 421 says the name is not allowed, anything else says the program answered with an error", () => {
  const words = { errors: { refusedTitle: "The page cannot start", host: "This name is not allowed. Open the program by an address it allows (its IP, or 127.0.0.1 on the machine), then add this name under Settings, Login and access.", refused: "The program answered with an error." } };
  const refusal = (status) => stateOf({ session: null, status: null, error: Object.assign(new Error("from the program"), { status, unreachable: false }) });
  for (const [status, sentence] of [[421, words.errors.host], [500, words.errors.refused]]) {
    const state = refusal(status);
    const c = conditions(state);
    assert.equal(c.refused, true);
    assert.equal(c.loading, false);
    assert.equal(c.offline, false);
    const model = bannerModel(c, state, words);
    assert.equal(model.kind, "refused");
    assert.equal(model.title, "The page cannot start");
    assert.deepEqual(model.lines, [sentence]);
  }
  // Without the words (their fetch can be refused as well) the program's own sentence stands in.
  const state = refusal(421);
  assert.deepEqual(bannerModel(conditions(state), state).lines, ["from the program"]);
});

test("the login page and the shell take the 421 sentence from the same place", async () => {
  const { readFileSync } = await import("node:fs");
  const labels = JSON.parse(readFileSync(new URL("../assets/labels.json", import.meta.url), "utf8"));
  assert.ok(labels.errors.host && labels.errors.refused && labels.errors.refusedTitle);
  assert.equal(labels.login.errors.host, undefined, "worded once");
});

test("a page script is released for a session that is in and for a program that did not answer, never for a login or a setup", async () => {
  const { releases, whenReleased } = await import("../assets/js/shell.js");
  const offline = Object.assign(new Error("no answer"), { unreachable: true });
  const refused = Object.assign(new Error("421"), { status: 421, unreachable: false });
  assert.equal(releases({ session: "in", error: null }), true);
  assert.equal(releases({ session: null, error: offline }), true, "not answering: the page shows its own offline view");
  assert.equal(releases({ session: null, error: refused }), true, "refused: the page shows its own view too");
  assert.equal(releases({ session: null, error: null }), false, "the question is still on its way");
  for (const session of ["login", "setup", "setup_blocked"]) assert.equal(releases({ session, error: null }), false, session + ": the page is about to go to the login");
  const subs = new Set();
  let state = { session: null, error: null };
  const store = { getState: () => state, subscribe: (fn) => (subs.add(fn), () => subs.delete(fn)) };
  const set = (next) => {
    state = next;
    for (const fn of [...subs]) fn(state);
  };
  let got = null;
  const p = whenReleased(store, "shell").then((v) => (got = v));
  await Promise.resolve();
  set({ session: "login", error: null });
  await Promise.resolve();
  assert.equal(got, null, "a login state does not release the page");
  set({ session: null, error: offline });
  await p;
  assert.equal(got, "shell");
  assert.equal(subs.size, 0, "the wait stops listening once it is released");
  assert.equal(await whenReleased({ getState: () => ({ session: "in" }), subscribe: () => () => {} }, "again"), "again");
});

test("the shell has one gate for every page script, and Pipeline, Messages and Settings take it through ready", async () => {
  const { readFileSync } = await import("node:fs");
  const src = readFileSync(new URL("../assets/js/shell.js", import.meta.url), "utf8");
  assert.match(src, /whenReleased\(store, shell\)\.then\(resolveReady\)/);
  for (const page of ["pipeline", "messages", "settings", "replay"]) {
    const text = readFileSync(new URL("../assets/js/" + page + ".js", import.meta.url), "utf8");
    assert.match(text, /await ready;/, page + " waits for ready");
    assert.doesNotMatch(text, /signedIn|whenReleased/, page + " has no gate of its own");
    assert.doesNotMatch(text, /\.session\s*[!=]==/, page + " does not test the session itself");
  }
});

test("a page sends at once only when it closes; a hidden tab sends in turn", async () => {
  const { readFileSync } = await import("node:fs");
  for (const page of ["pipeline", "settings"]) {
    const text = readFileSync(new URL("../assets/js/" + page + ".js", import.meta.url), "utf8");
    const hidden = /addEventListener\("visibilitychange"[\s\S]{0,160}/.exec(text);
    assert.ok(hidden, page + " listens for the tab being hidden");
    assert.match(hidden[0], /flush\(\{ keepalive: true \}\)/, page + " flushes in turn when hidden");
    assert.doesNotMatch(hidden[0], /leave\(/, page + " does not send beside a request on its way when only hidden");
    assert.match(text, /addEventListener\("pagehide"[\s\S]{0,60}leave\(\)/, page + " sends at once when it closes");
  }
});

test("a connecting source has the neutral mark and is not down in the sources row", () => {
  const model = sourcesModel(statusOf({ sources: [source("connecting", { received: 0 })] }), false);
  assert.deepEqual(model.sources.map((s) => [s.mark, s.down, s.words]), [["minus", false, "Connecting"]]);
});

test("with no source set the Pipeline page says why nothing arrives and links to where one is set", () => {
  installDom("http://127.0.0.1:15580/pipeline");
  const none = sourcesRow(sourcesModel(statusOf({ sources: [], counts: { received: 0 } }), false, false, words));
  assert.match(visibleText(none), /No source is set, so no messages arrive\. Set a source/);
  assert.equal(none.querySelector("a").getAttribute("href"), "/settings#set-sources");
  const some = sourcesRow(sourcesModel(statusOf(), false, false, words));
  assert.doesNotMatch(visibleText(some), /No source is set/);
  // The sentences are labels.json's: without them (that fetch refused) none is drawn, and they appear when the words come.
  assert.equal(sourcesRow(sourcesModel(statusOf({ sources: [], counts: { received: 0 } }), false)).querySelector(".ui-sources-none"), null);
  assert.notEqual(regionKeys(stateOf({ status: statusOf({ sources: [] }) }), null, false).sources, regionKeys(stateOf({ status: statusOf({ sources: [] }) }), words, false).sources, "the line is drawn again when the words arrive");
  // The draft sets a source: the thing to do next is Apply draft, so the line says that and has no link.
  const drafted = sourcesRow(sourcesModel(statusOf({ sources: [], counts: { received: 0 } }), false, true, words));
  assert.match(visibleText(drafted), /No source is on yet\. The draft sets one: Apply draft starts it\./);
  assert.doesNotMatch(visibleText(drafted), /Set a source/);
  assert.notEqual(regionKeys(stateOf({ status: statusOf({ sources: [] }) }), words, true).sources, regionKeys(stateOf({ status: statusOf({ sources: [] }) }), words, false).sources, "the line is drawn again when the draft starts to set one");
  // Before the page that holds the draft has said (the config is not read yet), neither sentence is drawn.
  const unknown = sourcesRow(sourcesModel(statusOf({ sources: [], counts: { received: 0 } }), false, null, words));
  assert.doesNotMatch(visibleText(unknown), /No source is/);
  assert.equal(unknown.querySelector(".ui-sources-none"), null);
  assert.notEqual(regionKeys(stateOf({ status: statusOf({ sources: [] }) }), words, null).sources, regionKeys(stateOf({ status: statusOf({ sources: [] }) }), words, false).sources, "the line is drawn when the page says");
  // While the program does not answer, what is shown is what was known: no advice from old news.
  assert.doesNotMatch(visibleText(sourcesRow(sourcesModel(statusOf({ sources: [], counts: { received: 0 } }), true, false, words))), /No source is set/);
});

test("a page that gets no events because too many are open says so, in the program's words, and what to do", () => {
  const state = stateOf({ streamRefused: "too many pages are open on the event stream" });
  const model = bannerModel(conditions(state), state, words);
  assert.equal(model.title, words.errors.notLiveTitle);
  assert.deepEqual(model.lines, ["Too many pages are open on the event stream. " + words.errors.notLive]);
  assert.notEqual(regionKeys(state, words).banner, regionKeys(stateOf(), words).banner);
  const off = stateOf({ streamRefused: "too many pages are open on the event stream", answering: false });
  assert.equal(bannerModel(conditions(off), off, words).kind, "offline", "a program that does not answer is the bigger news");
});

test("the theme works in a browser that blocks storage", () => {
  const meta = { content: "" };
  const window = { matchMedia: () => ({ matches: true, addEventListener() {} }), addEventListener() {} };
  for (const store of ["localStorage", "sessionStorage"]) Object.defineProperty(window, store, { get() { throw new Error("blocked"); } });
  const document = { querySelector: () => meta, dispatchEvent() {} };
  const context = { window, document, location: { search: "?theme=light" }, CustomEvent: class {} };
  // In a browser the names of the window are there for every script.
  for (const store of ["localStorage", "sessionStorage"]) Object.defineProperty(context, store, { get: () => window[store] });
  runInNewContext(readFileSync(new URL("../assets/js/theme.js", import.meta.url), "utf8"), context);
  assert.equal(window.bapTheme.get(), "light");
  window.bapTheme.set("dark");
  assert.equal(window.bapTheme.system(), "dark");
});

// ---------- The shell as a page has it ----------

/** Draws the shell of a page over a stand-in for the store. The clock is the test's own. tell(state) is what the store does when something changed. */
async function shellOf(t, page, first, search = "") {
  t.mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  const { document } = installDom("http://127.0.0.1:15580/" + page + search);
  globalThis.window = globalThis;
  const main = document.createElement("main");
  main.id = "main";
  document.body.append(main);
  const went = [];
  location.assign = (url) => went.push(url);
  globalThis.fetch = async (url) => ({ ok: true, status: 200, json: async () => structuredClone(words), text: async () => JSON.stringify(url === "/api/config" ? { draft: null, steps: [] } : {}) });
  let state = first;
  const subs = new Set();
  const calls = [];
  const store = {
    getState: () => state,
    subscribe: (fn) => (subs.add(fn), () => subs.delete(fn)),
    on: () => () => {},
    refreshStatus: async () => {},
    start: () => calls.push("start"),
    tryNow: () => calls.push("tryNow"),
    setHidden: (hidden) => calls.push(hidden ? "hidden" : "shown"),
  };
  mount(page, { store });
  const settled = () => new Promise((r) => setImmediate(r));
  await settled();
  return {
    main, went, calls, settled,
    tell: async (next) => {
      state = next;
      for (const fn of [...subs]) fn(state);
      await settled();
    },
    said: () => {
      t.mock.timers.tick(100);
      return flat(document.getElementById("ui-live"));
    },
  };
}

test("each page has the four pages in both navigations, with itself marked, and its own heading", async (t) => {
  for (const { key, label } of NAV) {
    const p = await shellOf(t, key, stateOf());
    const navs = document.querySelectorAll("nav");
    assert.deepEqual(navs.map((nav) => nav.querySelectorAll("a").map((a) => a.getAttribute("href"))), [["/pipeline", "/replay", "/messages", "/settings"], ["/pipeline", "/replay", "/messages", "/settings"]]);
    for (const nav of navs) assert.deepEqual(nav.querySelectorAll("a[aria-current=page]").map(flat), [label]);
    assert.equal(flat(p.main.querySelector("h1")), label);
    assert.equal(document.querySelector("a.ui-skip").getAttribute("href"), "#" + p.main.id);
    assert.equal(!!document.getElementById("sources"), key === "pipeline");
    assert.deepEqual(p.calls, ["shown", "start"]);
    t.mock.timers.reset();
  }
});

test("a program that stops to answer is said once, with a button that asks at once and stays the same button", async (t) => {
  const asked = { session: null, status: null, error: null };
  const p = await shellOf(t, "messages", stateOf(asked));
  const wait = p.main.querySelector(".a-wait");
  assert.equal(wait.hidden, true, "an answer that comes soon needs no skeleton");
  await p.tell(stateOf({ ...asked, slow: true }));
  assert.equal(wait.hidden, false);
  await p.tell(stateOf());
  assert.equal(wait.hidden, true);
  const banner = document.getElementById("page-state");
  assert.equal(flat(banner), "");
  await p.tell(stateOf({ answering: false }));
  assert.match(flat(banner), /not answering/);
  assert.ok(banner.querySelector("[role=alert]"));
  assert.match(p.said(), /not answering/);
  const button = banner.querySelector("button");
  button.focus();
  button.click();
  assert.deepEqual(p.calls.slice(2), ["tryNow"]);
  await p.tell(stateOf({ answering: false, error: new Error("again") }));
  assert.equal(document.activeElement, button, "the next try that fails does not take the button away");
  await p.tell(stateOf());
  assert.equal(flat(banner), "");
  assert.match(p.said(), /answering again/);
});

test("a page with no session goes to the login once, and comes back to where it was", async (t) => {
  const p = await shellOf(t, "messages", stateOf({ session: "login" }), "?q=N00001");
  await p.tell(stateOf({ session: "login", slow: true }));
  assert.deepEqual(p.went, ["/login?next=" + encodeURIComponent("/messages?q=N00001")]);
});

test("the sources line that is drawn again keeps what the person opened, and where the focus is", async (t) => {
  const p = await shellOf(t, "pipeline", stateOf());
  const sources = document.getElementById("sources");
  const opened = sources.querySelector("details");
  opened.open = true;
  opened.querySelector("summary").focus();
  await p.tell(stateOf({ slow: true }));
  assert.equal(sources.querySelector("details"), opened, "nothing in it changed, so it was not drawn");
  await p.tell(stateOf({ status: statusOf({ counts: { received: 13, intake: [{ reason: "duplicate", count: 4 }], intakeTotal: 4 } }) }));
  const now = sources.querySelector("details");
  assert.notEqual(now, opened);
  assert.match(flat(sources), /13 received/);
  assert.equal(now.open, true);
  assert.equal(document.activeElement, now.querySelector("summary"));
  // What the page that holds the draft says is in the line at once.
  await p.tell(stateOf({ status: statusOf({ sources: [] }) }));
  shell.setDraftSources(false);
  assert.ok(flat(sources).includes(words.shell.noSource));
  shell.setDraftSources(true);
  assert.ok(flat(sources).includes(words.shell.noSourceYet));
});

test("the store is told when the tab is hidden and when it is shown again", async (t) => {
  const p = await shellOf(t, "replay", stateOf());
  for (const state of ["hidden", "visible"]) {
    document.visibilityState = state;
    document.dispatchEvent(new Event("visibilitychange"));
  }
  assert.deepEqual(p.calls, ["shown", "start", "hidden", "shown"]);
});
