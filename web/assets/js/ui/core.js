// The pieces every page draws with: element helper, icons, the live region, times, marks, tables, the pager, states
// and the skeleton. No HTML sinks anywhere: text goes in through textContent or append(string), icons are built node
// by node from the sprite. Nothing here touches the document until a function is called, so a test can import it.

import { dateLead, isoZ, num, plural, timeParts } from "../format.js";

export { num, plural };

// ---------- Small helpers ----------

/**
 * The one account name of the program, for a password manager: the login page and the change-password form of Settings
 * both carry it, so the entry saved at sign-in is the one a changed password updates (a second name would be a second entry).
 */
export const ACCOUNT_NAME = "better-acars-processor";

/** The attributes of the user name field both password forms carry: out of sight, out of the tab order, read only. */
export function accountAttrs() {
  return { type: "text", class: "visually-hidden", name: "username", autocomplete: "username", value: ACCOUNT_NAME, tabindex: "-1", "aria-hidden": "true", readonly: true };
}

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

/** Text only a screen reader reads. */
export const vh = (text) => h("span", { class: "visually-hidden" }, text);

let idCount = 0;
/** A fresh element id. */
export const uid = (prefix) => `${prefix || "ui"}-${++idCount}`;

/** Sends a bubbling custom event from an element. */
export const emit = (el, name, detail) => el.dispatchEvent(new CustomEvent(name, { bubbles: true, detail: detail || {} }));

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

/** True under 768 px, where the list and the detail show one at a time. */
export const isPhone = () => globalThis.matchMedia("(max-width: 767px)").matches;

/** Changes the query of the address (replaceState, or pushState when push). A value of null or "" removes the key. */
export function setParams(obj, push) {
  const u = new URL(globalThis.location.href);
  for (const [k, v] of Object.entries(obj)) {
    if (v == null || v === "") u.searchParams.delete(k);
    else u.searchParams.set(k, v);
  }
  globalThis.history[push ? "pushState" : "replaceState"](push ? {} : globalThis.history.state, "", u);
}

/** The phone Back button. */
export function backButton(label, onClick) {
  return h("button", { type: "button", class: "btn btn-quiet a-back", onclick: onClick }, icon("chev-left"), label);
}

// ---------- Time ----------

let zoneName = "UTC";
/** Sets the zone every time is shown in: the running config's (status.timezone). */
export function setZone(zone) {
  zoneName = zone || "UTC";
}
export const getZone = () => zoneName;

/**
 * A <time> element in the running zone with UTC in brackets. form: "cell" (the date only when it is not today),
 * "full" (adds the zone name and UTC) or "long" (always with the date).
 */
export function timeEl(iso, o = {}) {
  const form = o.form || "cell";
  const t = timeParts(iso, o.zone || zoneName);
  if (!t) return h("span", { class: "muted" }, "Unknown time");
  const el = h("time", { class: "ui-time", datetime: isoZ(iso), "data-form": form });
  const zs = (text) => h("span", { class: "ui-time-z" }, text);
  // Every form but "long" carries the date when the time is not from today in the zone; "long" always does.
  const lead = dateLead(iso, o.zone || zoneName);
  if (t.isUtc) {
    const date = form === "long" ? t.utcDate + " " + t.year + ", " : lead;
    el.append(h("span", { class: "ui-time-a" }, date + t.utc, zs(" UTC")));
    return el;
  }
  const nowZone = timeParts(new Date().toISOString(), o.zone || zoneName).zone;
  if (t.zone !== nowZone) el.setAttribute("data-zone-differs", "");
  const date = form === "long" ? t.localDate + " " + t.year + ", " : lead;
  el.append(
    h("span", { class: "ui-time-a" }, date + t.local, zs(" " + t.zone)),
    " ",
    h("span", { class: "ui-time-utc" }, "(" + (t.dateDiffers ? t.utcDate + ", " : "") + t.utc, zs(" UTC"), ")"),
  );
  return el;
}

/** The "Time" column head: the zone, linked to the Settings page. */
export function timeHead(o = {}) {
  const t = timeParts(new Date().toISOString(), o.zone || zoneName);
  const link = h("a", { class: "ui-zone-link", href: o.href || "/settings#set-time" }, t.isUtc ? "UTC" : t.zone, vh(", time zone setting"));
  return h("span", { class: "ui-timehead" }, "Time ", link, t.isUtc ? null : " (UTC)");
}

// ---------- Marks ----------

/**
 * Every state a record, a trace row or a replay can have, each with a word, an icon and a class: never colour alone.
 * The first group is what the API sends as an outcome state; the second the results of trace rows; the rest are
 * the page's own.
 */
export const MARKS = Object.freeze({
  // outcome.state
  sent: { word: "Sent", icon: "check", cls: "mark-sent" },
  filtered: { word: "Filtered", icon: "drop", cls: "mark-dropped" },
  failed: { word: "Failed", icon: "alert", cls: "mark-failed" },
  held: { word: "Held", icon: "clock", cls: "mark-held" },
  waiting: { word: "Waiting", icon: "clock", cls: "mark-held" },
  finished: { word: "Passed all steps", icon: "check", cls: "mark-dropped" },
  wouldsend: { word: "Would send", icon: "check", cls: "mark-sent" },
  // the same, for a draft or a replay
  wouldfilter: { word: "Would filter", icon: "drop", cls: "mark-dropped" },
  newly: { word: "Newly sent", icon: "plus", cls: "mark-change" },
  nolonger: { word: "No longer sent", icon: "minus", cls: "mark-change" },
  same: { word: "Same", icon: "check", cls: "mark-dropped" },
  all: { word: "All", icon: null, cls: "" },
  // trace row results
  passed: { word: "Passed", icon: "check", cls: "mark-sent" },
  added: { word: "Added", icon: "check", cls: "mark-sent" },
  nothing: { word: "Nothing added", icon: "minus", cls: "mark-dropped" },
  skipped: { word: "Skipped", icon: "minus", cls: "mark-dropped" },
  applied: { word: "Applied", icon: "check", cls: "mark-sent" },
  killed: { word: "Stopped by kill switch", icon: "x", cls: "mark-failed" },
  refused: { word: "Refused", icon: "lock", cls: "mark-failed" },
  notchecked: { word: "Check not made", icon: "minus", cls: "mark-dropped" },
  notreached: { word: "Not reached", icon: "minus", cls: "mark-dropped" },
  // a record the draft preview did not cover
  notpreviewed: { word: "Not previewed", icon: "minus", cls: "mark-dropped" },
});

/** The word for a mark key; the key itself when there is none. */
export const word = (key) => (MARKS[key] ? MARKS[key].word : key);

/** One mark: icon and word. text replaces the word. */
export function mk(key, text, ...extra) {
  const m = MARKS[key] || { icon: null, cls: "", word: key };
  return h("span", { class: "mark " + m.cls, "data-mark": key }, m.icon ? icon(m.icon) : null, text || m.word, ...extra);
}

// ---------- Tables ----------

/** Gives a table the ARIA roles a screen reader loses when the layout turns it into cards. */
export function tableRoles(t) {
  t.setAttribute("role", "table");
  for (const g of t.querySelectorAll(":scope > thead, :scope > tbody")) g.setAttribute("role", "rowgroup");
  for (const tr of t.querySelectorAll(":scope > thead > tr, :scope > tbody > tr")) tr.setAttribute("role", "row");
  for (const th of t.querySelectorAll(":scope > thead > tr > th")) th.setAttribute("role", "columnheader");
  for (const td of t.querySelectorAll(":scope > tbody > tr > td")) td.setAttribute("role", "cell");
  for (const th of t.querySelectorAll(":scope > tbody > tr > th")) th.setAttribute("role", "rowheader");
  return t;
}

/**
 * The button in a row's first cell. Its accessible name is the visible content, then the extra words in a visually
 * hidden span, so the name starts with what the cell shows (WCAG 2.5.3, Label in Name).
 */
export function rowButton(content, extra) {
  return h("button", { type: "button", class: "ui-rowbtn" }, content, extra ? vh(" " + extra) : null);
}

const chevron = () => h("td", { class: "ui-col-chev", "data-col": "chev", "aria-hidden": "true" }, icon("chev-right"));

/**
 * A table of rows. o: { caption, columns:[{key,label,time,num,head}], rows:[{id, selected, cells:{key:node}, label}] }.
 * The first cell of a row holds a button that sends "bap:open-row" { id }; the whole row opens it too.
 */
export function table(o) {
  const cols = o.columns;
  const cellClass = (c) => [c.time ? "ui-col-time" : null, c.num ? "num" : null].filter(Boolean).join(" ") || null;
  const t = h("table", { class: "table ui-table ui-cards ui-table-open" });
  if (o.caption) t.append(h("caption", { class: "visually-hidden" }, o.caption));
  t.append(
    h(
      "thead",
      null,
      h(
        "tr",
        null,
        cols.map((c) => h("th", { scope: "col", "data-col": c.key, class: cellClass(c) }, c.head || (c.time ? timeHead() : c.label))),
        h("th", { class: "ui-col-chev", "data-col": "chev" }, vh("Open")),
      ),
    ),
  );
  const tbody = h("tbody");
  for (const r of o.rows) {
    const tr = h("tr", { "data-id": r.id, "aria-current": r.selected ? "true" : null });
    cols.forEach((c, i) => {
      let v = r.cells[c.key];
      if (v == null) v = "";
      const td = h("td", { "data-col": c.key, "data-label": c.label || (c.time ? "Time" : c.key), class: cellClass(c) });
      if (i === 0) {
        const b = rowButton(v, r.label);
        b.addEventListener("click", (e) => {
          e.stopPropagation();
          emit(b, "bap:open-row", { id: r.id });
        });
        td.append(b);
      } else td.append(v);
      tr.append(td);
    });
    tr.append(chevron());
    tr.addEventListener("click", (e) => {
      if (e.target.closest("a, button, input, select, textarea, summary")) return;
      tr.querySelector(".ui-rowbtn").click();
    });
    tbody.append(tr);
  }
  t.append(tbody);
  // The sticky header's height in --ui-thead-h, so a row scrolled to the top shows whole under it.
  const head = t.querySelector(":scope > thead");
  if (head && globalThis.ResizeObserver) new ResizeObserver(() => t.style.setProperty("--ui-thead-h", head.getBoundingClientRect().height + "px")).observe(head);
  return tableRoles(t);
}

/** Marks one row of a table as the current one and scrolls it into view. Returns the row, or null. */
export function selectRow(t, id) {
  let found = null;
  for (const tr of t.querySelectorAll("tbody > tr[data-id]")) {
    if (tr.dataset.id === String(id)) {
      tr.setAttribute("aria-current", "true");
      found = tr;
    } else tr.removeAttribute("aria-current");
  }
  if (found) found.scrollIntoView({ block: "nearest" });
  return found;
}

/** "12 of 340" with a "Clear filter" button that shows while a filter is on. update({shown,total,on}) redraws it. */
export function filterCount(o) {
  const el = h("div", { class: "ui-filtercount" });
  const count = h("p", { class: "ui-filtercount-n", "aria-live": "polite" });
  const clear = h("button", { type: "button", class: "btn btn-quiet", onclick: (e) => emit(e.currentTarget, "bap:clear-filter") }, icon("x"), "Clear filter");
  el.append(count, clear);
  el.update = (u = {}) => {
    count.textContent = num(u.shown) + " of " + num(u.total);
    clear.hidden = !u.on;
  };
  el.update(o);
  return el;
}

/**
 * A long list a page at a time. pager(size).render(list, selIndex, draw) calls draw(rows, top, foot) with the window
 * of rows to show and two nodes for above and below the table. The window opens on the page holding the selected
 * row. reset() goes back to the top (a filter change).
 */
export function pager(size) {
  let start = 0;
  let end = size;
  let list = [];
  let draw = null;
  function build(selIndex, focusAt) {
    if (selIndex >= 0 && (selIndex < start || selIndex >= end)) {
      start = Math.floor(selIndex / size) * size;
      end = start + size;
    }
    if (start >= list.length) {
      start = 0;
      end = size;
    }
    end = Math.min(Math.max(end, start + size), list.length);
    const rows = list.slice(start, end);
    const top = h("div", { class: "a-more a-more-top" });
    const foot = h("div", { class: "a-more" });
    const btn = (label, fn) => h("button", { type: "button", class: "btn", onclick: fn }, label);
    if (start > 0) {
      top.append(
        btn("Show " + num(Math.min(size, start)) + " earlier", () => {
          start -= Math.min(size, start);
          build(-1, 0);
        }),
      );
    }
    if (rows.length < list.length) {
      foot.append(h("p", { class: "caption" }, (start ? num(start + 1) + " to " + num(end) : num(end)) + " of " + num(list.length) + " shown"));
      if (end < list.length) {
        foot.append(
          btn("Show " + num(Math.min(size, list.length - end)) + " more", () => {
            const first = end - start;
            end += size;
            build(-1, first);
          }),
        );
      }
    }
    draw(rows, top, foot);
    if (focusAt != null) {
      // Only the table this pager just drew, not another one on the page.
      const b = (top.parentNode || document).querySelectorAll("tbody > tr[data-id] .ui-rowbtn")[focusAt];
      if (b) b.focus();
      announce(num(rows.length) + " of " + num(list.length) + " shown.");
    }
  }
  return {
    render(l, selIndex, d) {
      list = l;
      draw = d;
      build(selIndex);
    },
    reset() {
      start = 0;
      end = size;
    },
  };
}

// ---------- States ----------

/** Removes an element; when keyboard focus was inside it, focus goes to `fallback` so the person keeps their place. */
export function removeKeepingFocus(el, fallback) {
  const had = el.contains(document.activeElement);
  el.remove();
  if (had && fallback) fallback.focus();
}

/** An empty state: a title, one line saying why, and at most one action (a button that sends "bap:action"). */
export function empty(o) {
  const el = h("div", { class: "empty" }, h("h2", null, o.title), o.line ? h("p", null, o.line) : null);
  if (o.action) {
    el.append(h("button", { type: "button", class: "btn" + (o.primary ? " btn-primary" : ""), onclick: (e) => emit(e.currentTarget, "bap:action", { action: o.action }) }, o.action));
  }
  return el;
}

/** A notice: an icon and a sentence, and optionally one action. kind "critical" is announced at once. */
export function notice(o) {
  const critical = o.kind === "critical";
  return h(
    "div",
    { class: "notice" + (critical ? " notice-critical" : ""), role: critical ? "alert" : null },
    icon(o.icon || (critical ? "alert" : "info")),
    h("div", null, o.text),
    o.action ? h("button", { type: "button", class: "btn", onclick: (e) => emit(e.currentTarget, "bap:action", { action: o.action }) }, o.action) : null,
  );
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
    box.append(h("div", null, skBar("50%"), skBar(null, "ui-skel-sq"), h("span", { class: "ui-skel-lines" }, skBar(55 - (i % 3) * 10 + "%"), skBar(35 + (i % 2) * 10 + "%")), skBar("100%")));
  }
  return box;
}

/** Blocks the shape of lines of text. */
export function skeletonText(lines) {
  const box = h("div", { class: "ui-skel-text", "aria-hidden": "true" });
  const widths = [72, 48, 90, 64, 80, 36, 58];
  for (let i = 0; i < lines; i++) box.append(skBar(widths[i % widths.length] + "%"));
  return box;
}
