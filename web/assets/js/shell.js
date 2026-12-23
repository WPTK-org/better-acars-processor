// The frame every page shares: the top bar with the sources line, the navigation, the phone tab bar, the place where
// the draft bar mounts, and the states that belong to the whole page (loading, program not answering, not running).
// A page script imports { ready } and draws into the content host once the shell is up.
// No HTML sinks anywhere: text goes in through textContent or append(string), icons are built node by node.

import { loginUrl } from "./api.js";
import { bapTime, num } from "./format.js";
import { conditions, createStore, loadLabels, sourceDown, sourceLabel, sourceUp, sourceWords, topStatus } from "./store.js";

// ---------- Small helpers (the pages' shared ones move to ui/core.js with the first page that needs more) ----------

/** Builds an element. attrs: class, text, on<event> functions, other names as attributes. No "style": use el.style. */
export function h(tag, attrs, ...kids) {
  const el = document.createElement(tag);
  if (attrs) {
    for (const [k, v] of Object.entries(attrs)) {
      if (v == null || v === false) continue;
      if (k === "style") throw new Error("a style attribute is blocked by the content security policy: use el.style.setProperty");
      if (k === "class") el.className = v;
      else if (k === "text") el.textContent = v;
      else if (k.startsWith("on") && typeof v === "function") el.addEventListener(k.slice(2), v);
      else el.setAttribute(k, v === true ? "" : v);
    }
  }
  for (const kid of kids.flat(Infinity)) {
    if (kid == null || kid === false || kid === "") continue;
    el.append(kid.nodeType ? kid : String(kid));
  }
  return el;
}

const SVG_NS = "http://www.w3.org/2000/svg";
/** An icon from /assets/icons.svg. Always put it beside a word. */
export function icon(name) {
  const svg = document.createElementNS(SVG_NS, "svg");
  svg.setAttribute("class", "i");
  svg.setAttribute("aria-hidden", "true");
  const use = document.createElementNS(SVG_NS, "use");
  use.setAttribute("href", "/assets/icons.svg#i-" + name);
  svg.append(use);
  return svg;
}

let liveRegion = null;
let liveTimer = null;
const LIVE_SAY_MS = 60; // the region is emptied first, so the same sentence said twice is read twice
const LIVE_CLEAR_MS = 4000; // a sentence is not left in the region once it has been read

/**
 * Says something to a screen reader without moving focus, then empties the region, so a sentence is never left behind
 * for a later reader (or a test) to find. announce("") empties it at once, for when the state it announced has ended.
 */
export function announce(text) {
  if (!liveRegion) {
    liveRegion = h("div", { class: "visually-hidden", "aria-live": "polite", id: "ui-live" });
    document.body.append(liveRegion);
  }
  if (liveTimer !== null) clearTimeout(liveTimer);
  liveRegion.textContent = "";
  if (!text) {
    liveTimer = null;
    return;
  }
  liveTimer = setTimeout(() => {
    liveRegion.textContent = text;
    liveTimer = setTimeout(() => {
      liveRegion.textContent = "";
      liveTimer = null;
    }, LIVE_CLEAR_MS);
  }, LIVE_SAY_MS);
}

/** A grey bar the shape of text. Its width is set through the style object, which the content security policy allows. */
function skBar(width, extra) {
  const bar = h("span", { class: "skel" + (extra ? " " + extra : "") });
  if (width) bar.style.setProperty("width", width);
  return bar;
}

/** Blocks the shape of a list of rows, for a page whose first request is slow. */
export function skeletonRows(n) {
  const box = h("div", { class: "ui-skel-rows", "aria-hidden": "true" });
  for (let i = 0; i < n; i++) {
    box.append(
      h("div", null, skBar("50%"), skBar(null, "ui-skel-sq"), h("span", { class: "ui-skel-lines" }, skBar(55 - (i % 3) * 10 + "%"), skBar(35 + (i % 2) * 10 + "%")), skBar("100%")),
    );
  }
  return box;
}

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
export function sourcesModel(status, offline) {
  const counts = status.counts || {};
  const intake = counts.intake || [];
  return {
    offline: !!offline,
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
 * distinct answer, so it is not rebuilt (and "Try now" does not lose focus) every time the store notifies.
 */
export function bannerModel(c, state, words = null) {
  if (c.offline) {
    const lines = ["Check that it is running. This page tries again by itself."];
    // The last good status is what the page is showing: say when it was.
    const known = state.status && state.knownAt ? bapTime(state.knownAt, state.status.timezone, "full") : "";
    if (known) lines.push("Showing what was known at " + known + ".");
    return { kind: "offline", title: "The program is not answering", lines };
  }
  if (c.refused) {
    // The words are labels.json's. Without them (that fetch can be refused too) the program's own sentence stands in.
    const e = (words && words.errors) || {};
    const blocked = state.error.status === 421;
    const line = (blocked ? e.host : e.refused) || state.error.message;
    return { kind: "refused", title: e.refusedTitle || "The page cannot start", lines: [line] };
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
    return notice(true, model.title, model.lines, h("button", { type: "button", class: "btn", onclick: tryNow }, "Try now"));
  }
  const log = model.log.length ? [h("div", null, model.log.map((line) => h("p", { class: "ui-key" }, line)))] : model.lines;
  return notice(true, model.title, log);
}

/** The keys of the three regions the store's notifications redraw: a region is redrawn only when its key changes. */
export function regionKeys(state, words = null) {
  const c = conditions(state);
  const banner = bannerModel(c, state, words);
  const hasSources = !!(state.status && state.status.sources);
  return {
    top: JSON.stringify(topStatus(state)),
    banner: JSON.stringify(banner),
    sources: hasSources ? JSON.stringify(sourcesModel(state.status, c.offline)) : null,
  };
}

// ---------- Mounting ----------

export const shell = { store: null, top: null, main: null, content: null, draftDocked: null, draftPhone: null, page: null };
let resolveReady;
/** Resolves with the shell once the page is drawn. A page script waits for it, then draws into shell.content. */
export const ready = new Promise((resolve) => {
  resolveReady = resolve;
});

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
  Object.assign(shell, { store, top, main, content, draftDocked: docked, draftPhone: phone.draft, page });

  let wasOffline = false;
  let loginSent = false;
  const drawn = { top: null, banner: null, sources: null };
  const tryNow = () => store.tryNow();
  let words = null;
  const draw = (state) => {
    if (state.session && state.session !== "in" && !loginSent) {
      // Not logged in (or no password yet): the login page asks, and brings the person back here.
      loginSent = true;
      globalThis.location.assign(loginUrl(globalThis.location));
      return;
    }
    const c = conditions(state);
    const keys = regionKeys(state, words);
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
      redraw(sources, sourcesRow(sourcesModel(state.status, c.offline)));
    }
    if (c.offline !== wasOffline) {
      wasOffline = c.offline;
      announce(c.offline ? "The program is not answering." : "The program is answering again.");
    }
  };
  store.subscribe(draw);
  draw(store.getState());
  // The words of a refusal come from labels.json; the banner is drawn again once they are here.
  loadLabels().then((loaded) => {
    words = loaded;
    draw(store.getState());
  }, () => {});
  const result = store.start();
  resolveReady(shell);
  return result;
}

// A page script of the interface sets data-page on <body>; the login page has its own script and no shell.
const page = typeof document !== "undefined" && document.body ? document.body.dataset.page : null;
if (page && TITLES[page]) mount(page);
