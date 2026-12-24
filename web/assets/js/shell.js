// The frame every page shares: the top bar with the sources line, the navigation, the phone tab bar, the place where
// the draft bar mounts, and the states that belong to the whole page (loading, program not answering, not running).
// A page script imports { ready } and draws into the content host once the shell is up.
// No HTML sinks anywhere: text goes in through textContent or append(string), icons are built node by node.

import { loginUrl } from "./api.js";
import { bapTime, num } from "./format.js";
import { announce, h, icon, skeletonRows } from "./ui/core.js";
import { createPress } from "./press.js";
import { mountDraftBar } from "./ui/draftbar.js";
import { conditions, createStore, loadLabels, sourceDown, sourceLabel, sourceUp, sourceWords, topStatus } from "./store.js";

// ---------- Pages ----------

export const NAV = [
  { key: "pipeline", label: "Pipeline", href: "/pipeline" },
  { key: "replay", label: "Replay", href: "/replay" },
  { key: "messages", label: "Messages", href: "/messages" },
  { key: "settings", label: "Settings", href: "/settings" },
];

// ---------- Top bar ----------

function statusLine(top) {
  const ok = (iconName, text) => h("span", null, icon(iconName), text);
  const bad = (text) => h("span", { class: "ui-bad" }, icon("alert"), text);
  switch (top.kind) {
    case "offline":
      return [bad("Program not answering")];
    case "refused":
      return [bad("Cannot start")];
    case "notrunning":
      return [bad("Not running")];
    case "restarting":
      return [ok("clock", "Restarting")];
    case "loading":
      return [ok("clock", "Loading")];
    case "nosources":
      return [ok("info", "No sources on")];
    default: {
      const line = [];
      if (top.up.length) line.push(ok("check", top.up.join(", ") + " connected"));
      if (top.connecting.length) line.push(ok("info", top.connecting.join(", ") + " connecting"));
      for (const name of top.down) line.push(bad(name + " not connected"));
      return line;
    }
  }
}

/** The top bar: the name, the four pages and one line of status. setStatus(top) redraws the line. */
export function topbar(current) {
  const status = h("p", { class: "ui-topbar-status", role: "status" });
  const header = h(
    "header",
    { class: "ui-topbar" },
    h("a", { class: "btn ui-skip", href: "#main" }, "Skip to content"),
    h("span", { class: "ui-topbar-name" }, "better-acars-processor"),
    // Under 768 px the tab bar is the navigation.
    h(
      "nav",
      { "aria-label": "Main", class: "ui-topbar-pages" },
      h("ul", null, NAV.map((item) => h("li", null, h("a", { href: item.href, "aria-current": item.key === current ? "page" : null }, item.label)))),
    ),
    status,
  );
  header.setStatus = (top) => {
    status.replaceChildren(...statusLine(top));
    header.dataset.status = top.kind;
  };
  return header;
}

/** The bar at the foot of a phone: the draft row (mounted by the draft bar) above the four pages. */
export function phoneBar(current) {
  const draft = h("div", { class: "ui-draftmount", id: "draftbar-phone" });
  const tabs = h(
    "nav",
    { class: "ui-tabbar", "aria-label": "Main" },
    h("ul", null, NAV.map((item) => h("li", null, h("a", { href: item.href, "aria-current": item.key === current ? "page" : null }, item.label)))),
  );
  const bar = h("div", { class: "overlay ui-phonebar" }, draft, tabs);
  if (window.ResizeObserver) {
    // Keeps --ui-bottom-h equal to the bar's height, so a focused control is never hidden under it.
    new ResizeObserver(() => {
      if (!bar.isConnected || !bar.offsetHeight || getComputedStyle(bar).position !== "fixed") return;
      document.documentElement.style.setProperty("--ui-bottom-h", bar.offsetHeight + "px");
    }).observe(bar);
  }
  return { bar, draft };
}

// ---------- Sources ----------

/**
 * What the sources line shows, as plain data. The line is redrawn only when this changes, so a status that changes
 * nothing visible (every event of a busy program) leaves the page, its focus and an open "Dropped at intake" alone.
 */
export function sourcesModel(status, offline, draftSets = false, words = null) {
  const counts = status.counts || {};
  const intake = counts.intake || [];
  const w = (words && words.shell) || null; // labels.json's sentences; without them neither is drawn until they are here
  const none = !(status.sources || []).length && !offline && draftSets !== null && w;
  return {
    // No source at all (a first start): why nothing arrives and where to change that. Once the draft sets one, the next
    // thing to do is the Apply draft button, not the link. Until the page that holds the draft has said, neither is drawn.
    none: !none ? null : draftSets ? { text: w.noSourceYet, link: null } : { text: w.noSource, link: w.setSource },
    offline: !!offline,
    draftSets: draftSets === null ? null : !!draftSets, // the draft turns a source on (the page that holds the draft says so); null: not known yet
    sources: (status.sources || []).map((s) => ({
      name: sourceLabel(s),
      where: (s.host || "0.0.0.0") + ":" + s.port,
      mark: sourceUp(s) ? "check" : sourceDown(s) ? "alert" : "minus",
      down: sourceDown(s),
      words: sourceWords(s),
    })),
    received: num(counts.received || 0),
    droppedTotal: counts.intakeTotal != null ? counts.intakeTotal : intake.reduce((a, r) => a + r.count, 0),
    intake: intake.map((r) => [r.reason, num(r.count)]),
    hasDropped: !!(intake.length || counts.intakeTotal),
  };
}

/**
 * The sources line of the Pipeline page: each source with where it listens or connects, its state and its count.
 * While the program is not answering nothing may look live: the state marks are left out, the words stay, and the
 * caption "Last known" says what they are.
 */
export function sourcesRow(model) {
  const list = h(
    "ul",
    { class: "ui-sources-list" },
    model.sources.map((s) =>
      h(
        "li",
        null,
        h("span", { class: "ui-sources-name" }, s.name),
        h("span", { class: "ui-key" }, s.where),
        h("span", { class: "ui-sources-state" + (s.down && !model.offline ? " ui-bad" : "") }, model.offline ? null : icon(s.mark), s.words),
      ),
    ),
  );
  const dropped = h(
    "details",
    { class: "ui-intake" },
    h("summary", null, "Dropped at intake: " + num(model.droppedTotal)),
    h("ul", null, model.intake.map(([reason, count]) => h("li", null, h("span", null, reason), h("span", { class: "num" }, count)))),
  );
  return h(
    "div",
    { class: "ui-sources" },
    h(
      "div",
      { class: "ui-sources-grid" },
      h("span"),
      h("span", { class: "ui-iconcell" }, icon("source")),
      h(
        "div",
        { class: "ui-sources-main" },
        // The total shares the heading's row at every width.
        h("div", { class: "ui-sources-head" }, h("span", { class: "ui-sources-title" }, "Sources"), h("span", { class: "ui-sources-count" }, model.received + " received")),
        model.offline ? h("p", { class: "caption ui-sources-known" }, "Last known") : null,
        model.none ? h("p", { class: "ui-sources-none" }, model.none.text, model.none.link ? [" ", h("a", { href: "/settings#set-sources" }, model.none.link)] : null) : null,
        list,
        model.hasDropped ? dropped : null,
      ),
    ),
  );
}

/** Replaces `host`'s content with `node`, keeping an open "Dropped at intake" open and focus where it was. */
function redraw(host, node) {
  const old = host.querySelector("details");
  const wasOpen = !!old && old.open;
  const hadFocus = !!old && !!old.querySelector("summary") && document.activeElement === old.querySelector("summary");
  host.replaceChildren(node);
  const fresh = host.querySelector("details");
  if (fresh && wasOpen) fresh.open = true;
  if (fresh && hadFocus) fresh.querySelector("summary").focus();
}

// ---------- The page's own states ----------

/** A notice: a title, then each line as its own paragraph (a line may be an element), then the action. */
function notice(critical, title, lines, action) {
  return h(
    "div",
    { class: "notice" + (critical ? " notice-critical" : ""), role: critical ? "alert" : null },
    icon(critical ? "alert" : "info"),
    h("div", null, h("p", { class: "label" }, title), lines.map((line) => (typeof line === "string" ? h("p", null, line) : line))),
    action,
  );
}

/**
 * What the page's banner says, as plain data, or null when there is nothing to say. The banner is drawn once for each
 * distinct answer, so it is not rebuilt (and its button does not lose focus) every time the store notifies.
 */
export function bannerModel(c, state, words = null) {
  if (c.offline) {
    const lines = ["Check that it is running. This page tries again by itself."];
    // The last good status is what the page is showing: say when it was.
    const known = state.status && state.knownAt ? bapTime(state.knownAt, state.status.timezone, "full") : "";
    if (known) lines.push("Showing what was known at " + known + ".");
    // The page tries again by itself, so the button asks at once: "Try now".
    return { kind: "offline", title: "The program is not answering", lines, action: (((words && words.errors) || {}).tryNow) || "Try now" };
  }
  if (c.refused) {
    // The words are labels.json's. Without them (that fetch can be refused too) the program's own sentence stands in.
    const e = (words && words.errors) || {};
    const blocked = state.error.status === 421;
    const line = (blocked ? e.host : e.refused) || state.error.message;
    // The sentence says "Try again", and nothing tries by itself: the button reads the same.
    return { kind: "refused", title: e.refusedTitle || "The page cannot start", lines: [line], action: e.tryAgain || "Try again" };
  }
  if (c.notlive) {
    const e = (words && words.errors) || {};
    const why = state.streamRefused.charAt(0).toUpperCase() + state.streamRefused.slice(1);
    return { kind: "notlive", title: e.notLiveTitle || "", lines: [why + ". " + (e.notLive || "")], log: [] };
  }
  if (c.norestart && state.status) {
    const run = state.status.run || {};
    const lines = run.lines || [];
    return {
      kind: "norestart",
      title: "The program is not running",
      lines: lines.length ? [] : [run.state === "failed" ? "It started with a config it could not use. Fix the config, then reload." : "It did not start again after the change. Check its log, then reload."],
      log: lines,
    };
  }
  return null;
}

function renderBanner(model, tryNow) {
  if (!model) return null;
  if (model.kind === "offline" || model.kind === "refused") {
    return notice(true, model.title, model.lines, h("button", { type: "button", class: "btn", onclick: tryNow }, model.action));
  }
  const log = model.log.length ? [h("div", null, model.log.map((line) => h("p", { class: "ui-key" }, line)))] : model.lines;
  return notice(model.kind !== "notlive", model.title, log);
}

/** The keys of the three regions the store's notifications redraw: a region is redrawn only when its key changes. */
export function regionKeys(state, words = null, draftSets = false) {
  const c = conditions(state);
  const banner = bannerModel(c, state, words);
  const hasSources = !!(state.status && state.status.sources);
  return {
    top: JSON.stringify(topStatus(state)),
    banner: JSON.stringify(banner),
    sources: hasSources ? JSON.stringify(sourcesModel(state.status, c.offline, draftSets, words)) : null,
  };
}

// ---------- Mounting ----------

export const shell = { store: null, top: null, main: null, content: null, draftDocked: null, draftPhone: null, draftbar: null, press: null, page: null, setDraftSources: () => {} };
let resolveReady;
/** Resolves with the shell once the page is drawn and the program has said a session is in, or has not answered (see releases). A page script waits for it, then draws into shell.content. */
export const ready = new Promise((resolve) => {
  resolveReady = resolve;
});

/**
 * Does a page script start now? Yes when a session is in, and also when the program gave no answer to the session question
 * (it is not answering, or it refused): the page then shows its own offline and refused views. Not while the question is
 * still on its way, and not when the program says a login or a setup is needed: the page is about to go there, and a request
 * it made first would only be refused and leave an error in the console.
 */
export function releases(state) {
  return !!state && (state.session === "in" || (state.session === null && !!state.error));
}

/** Resolves with `value` once the state releases a page script (see releases). Returns the promise and stops listening after. */
export function whenReleased(store, value) {
  return new Promise((resolve) => {
    let off = null;
    let done = false;
    const check = (state) => {
      if (done || !releases(state)) return;
      done = true;
      if (off) off();
      resolve(value);
    };
    off = store.subscribe(check);
    check(store.getState());
  });
}

const TITLES = { pipeline: "Pipeline", replay: "Replay", messages: "Messages", settings: "Settings" };

/** Draws the shell for `page` and starts the store. */
export function mount(page, options = {}) {
  const store = options.store || createStore();
  const top = topbar(page);
  const main = document.getElementById("main");
  main.classList.add("a-main");
  const banner = h("div", { class: "a-banner", id: "page-state" });
  const wait = h("div", { class: "a-wait", hidden: true }, skeletonRows(4));
  const sources = page === "pipeline" ? h("div", { id: "sources" }) : null;
  const content = h("div", { id: "page" });
  main.replaceChildren(h("div", { class: "a-head" }, h("h1", null, TITLES[page] || "")), banner, ...(sources ? [sources] : []), wait, content);
  document.body.prepend(top);
  const phone = phoneBar(page);
  const docked = h("div", { class: "a-draftmount", id: "draftbar-docked" });
  document.body.append(docked, phone.bar);
  // One pointer, one press: every part of the page that is drawn again by itself waits for its end (press.js).
  const press = createPress();
  press.attach(globalThis, document);
  // The draft bar is drawn on every page; a page that edits the draft attaches to shell.draftbar (ui/draftbar.js).
  const draftbar = mountDraftBar({ store, docked, phone: phone.draft, press });
  Object.assign(shell, { store, top, main, content, draftDocked: docked, draftPhone: phone.draft, draftbar, press, page });

  let wasOffline = false;
  let loginSent = false;
  const drawn = { top: null, banner: null, sources: null };
  const tryNow = () => store.tryNow();
  let words = null;
  let draftSets = null; // not known until the page that holds the draft says
  const draw = (state) => {
    if (state.session && state.session !== "in" && !loginSent) {
      // Not logged in (or no password yet): the login page asks, and brings the person back here.
      loginSent = true;
      globalThis.location.assign(loginUrl(globalThis.location));
      return;
    }
    const c = conditions(state);
    const keys = regionKeys(state, words, draftSets);
    if (keys.top !== drawn.top) {
      drawn.top = keys.top;
      top.setStatus(topStatus(state));
    }
    if (keys.banner !== drawn.banner) {
      drawn.banner = keys.banner;
      const note = renderBanner(bannerModel(c, state, words), tryNow);
      banner.replaceChildren(...(note ? [note] : []));
    }
    wait.hidden = !c.loading;
    if (sources && keys.sources !== null && keys.sources !== drawn.sources) {
      drawn.sources = keys.sources;
      redraw(sources, sourcesRow(sourcesModel(state.status, c.offline, draftSets, words)));
    }
    if (c.offline !== wasOffline) {
      wasOffline = c.offline;
      announce(c.offline ? "The program is not answering." : "The program is answering again.");
    }
  };
  store.subscribe(draw);
  draw(store.getState());
  // The page that holds the draft tells the sources line whether the draft turns a source on.
  shell.setDraftSources = (sets) => {
    if (draftSets !== null && !!sets === draftSets) return;
    draftSets = !!sets;
    draw(store.getState());
  };
  // The words of a refusal come from labels.json; the banner is drawn again once they are here.
  loadLabels().then((loaded) => {
    words = loaded;
    draw(store.getState());
  }, () => {});
  // One gate for every page script (the contract of `ready`): see releases.
  whenReleased(store, shell).then(resolveReady);
  const seen = () => store.setHidden(document.visibilityState === "hidden");
  document.addEventListener("visibilitychange", seen);
  seen();
  const result = store.start();
  return result;
}

// A page script of the interface sets data-page on <body>; the login page has its own script and no shell.
const page = typeof document !== "undefined" && document.body ? document.body.dataset.page : null;
if (page && TITLES[page]) mount(page);
