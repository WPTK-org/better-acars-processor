// The frame every page shares: the top bar with the sources line, the navigation, the phone tab bar, the place where
// the draft bar mounts, and the states that belong to the whole page (loading, program not answering, not running).
// A page script imports { ready } and draws into the content host once the shell is up.
// No HTML sinks anywhere: text goes in through textContent or append(string), icons are built node by node.

import { loginUrl } from "./api.js";
import { num } from "./format.js";
import { conditions, createStore, sourceDown, sourceLabel, sourceUp, sourceWords, topStatus } from "./store.js";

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
/** Says something to a screen reader without moving focus. */
export function announce(text) {
  if (!liveRegion) {
    liveRegion = h("div", { class: "visually-hidden", "aria-live": "polite", id: "ui-live" });
    document.body.append(liveRegion);
  }
  liveRegion.textContent = "";
  setTimeout(() => {
    liveRegion.textContent = text;
  }, 60);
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

/** The sources line of the Pipeline page: each source with where it listens or connects, its state and its count. */
export function sourcesRow(status) {
  const sources = status.sources || [];
  const counts = status.counts || {};
  const intake = counts.intake || [];
  const list = h(
    "ul",
    { class: "ui-sources-list" },
    sources.map((s) => {
      const up = sourceUp(s);
      const down = sourceDown(s);
      return h(
        "li",
        null,
        h("span", { class: "ui-sources-name" }, sourceLabel(s)),
        h("span", { class: "ui-key" }, (s.host || "") + ":" + s.port),
        h("span", { class: "ui-sources-state" + (down ? " ui-bad" : "") }, icon(up ? "check" : down ? "alert" : "minus"), sourceWords(s)),
      );
    }),
  );
  const dropped = h(
    "details",
    { class: "ui-intake" },
    h("summary", null, "Dropped at intake: " + num(counts.intakeTotal != null ? counts.intakeTotal : intake.reduce((a, r) => a + r.count, 0))),
    h("ul", null, intake.map((r) => h("li", null, h("span", null, r.reason), h("span", { class: "num" }, num(r.count))))),
  );
  return h(
    "div",
    { class: "ui-sources" },
    h(
      "div",
      { class: "ui-sources-grid" },
      h("span"),
      h("span", { class: "ui-iconcell" }, icon("source")),
      h("div", { class: "ui-sources-main" }, h("span", { class: "ui-sources-title" }, "Sources"), list, intake.length || counts.intakeTotal ? dropped : null),
      h("span", { class: "ui-sources-count" }, num(counts.received || 0) + " received"),
    ),
  );
}

// ---------- The page's own states ----------

function notice(kind, title, text, action) {
  const critical = kind === "critical";
  return h(
    "div",
    { class: "notice" + (critical ? " notice-critical" : ""), role: critical ? "alert" : null },
    icon(critical ? "alert" : "info"),
    h("div", null, h("p", { class: "label" }, title), text ? h("p", null, text) : null),
    action,
  );
}

/** The banner for the whole page, or null when there is nothing to say. */
function pageBanner(c, state, tryNow) {
  if (c.offline) {
    return notice(
      "critical",
      "The program is not answering",
      "Check that it is running. This page tries again by itself and comes back when the program does.",
      h("button", { type: "button", class: "btn", onclick: tryNow }, "Try now"),
    );
  }
  if (c.norestart && state.status) {
    const lines = (state.status.run && state.status.run.lines) || [];
    return notice(
      "critical",
      "The program is not running",
      lines.length ? h("div", null, lines.map((line) => h("p", { class: "ui-key" }, line))) : "It started with a config it could not use. Fix the config, then reload.",
    );
  }
  return null;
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
  main.replaceChildren(h("div", { class: "a-head" }, h("h1", null, TITLES[page] || "")), banner, sources, wait, content);
  document.body.prepend(top);
  const phone = phoneBar(page);
  const docked = h("div", { class: "a-draftmount", id: "draftbar-docked" });
  document.body.append(docked, phone.bar);
  Object.assign(shell, { store, top, main, content, draftDocked: docked, draftPhone: phone.draft, page });

  let wasOffline = false;
  let loginSent = false;
  const draw = (state) => {
    if (state.session && state.session !== "in" && !loginSent) {
      // Not logged in (or no password yet): the login page asks, and brings the person back here.
      loginSent = true;
      globalThis.location.assign(loginUrl(globalThis.location));
      return;
    }
    const c = conditions(state);
    top.setStatus(topStatus(state));
    const note = pageBanner(c, state, () => store.refreshStatus({ timeoutMs: 4000 }));
    banner.replaceChildren(...(note ? [note] : []));
    wait.hidden = !c.loading;
    if (sources) {
      if (state.status && state.status.sources) sources.replaceChildren(sourcesRow(state.status));
    }
    if (c.offline !== wasOffline) {
      wasOffline = c.offline;
      announce(c.offline ? "The program is not answering." : "The program is answering again.");
    }
  };
  store.subscribe(draw);
  draw(store.getState());
  const result = store.start();
  resolveReady(shell);
  return result;
}

// A page script of the interface sets data-page on <body>; the login page has its own script and no shell.
const page = typeof document !== "undefined" && document.body ? document.body.dataset.page : null;
if (page && TITLES[page]) mount(page);
