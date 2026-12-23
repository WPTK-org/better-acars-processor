// The Messages page: the recent messages the program keeps on the left, the selected one on the right (its head, its
// text, then its trace). Query: msg=<id>  q=<search>  outcome=<state>. On a phone the list and the message take the
// screen one at a time, with Back (pushState; popstate restores the view, the scroll and the focus).
// Radio text, tails and flights reach the page only through textContent.

import { api } from "./api.js";
import { timeParts } from "./format.js";
import { matches, messagesView, outcomeOptions, recordRow, upsert, RECENT_CAP, differs } from "./model.js";
import { ready } from "./shell.js";
import { loadLabels } from "./store.js";
import { announce, backButton, empty, filterCount, h, isPhone, notice, num, pager, selectRow, setParams, setZone, skeletonRows, skeletonText, table, timeEl, word, mk } from "./ui/core.js";
import { aircraft, changeMark, firstLine, messageHead, outcomeMark, strip, traces } from "./ui/message.js";

const PAGE_SIZE = 50;
const WAIT_MS = 1000;

const shell = await ready;
const { store } = shell;
const root = shell.content;
const params = new URLSearchParams(globalThis.location.search);

let labels = null;
let view = { kept: 0, keptAttention: 0, attentionCap: 100, total: 0, since: null, rows: [] };
let loaded = false;
let sel = null; // the selected message's id
let asked = params.get("msg") || ""; // ?msg=, until the page has handled it
let jump = false;
let startDetail = false; // a phone arriving with ?msg= shows the message first
let missing = null; // a notice for a ?msg= that is not kept
let ui = null; // the page's pieces, once drawn

/** Only ids the program makes are matched, so a value from the address is never used as anything else. */
const isId = (v) => /^m[0-9]{1,18}$/.test(v || "");

function setHeadCaption() {
  const head = shell.main.querySelector(".a-head");
  if (!head) return;
  let cap = head.querySelector(".a-caption");
  if (!cap) {
    cap = h("p", { class: "caption a-caption" });
    head.append(cap);
  }
  cap.textContent = view.rows.length ? "Last " + num(view.rows.length) + " of " + num(view.total) + " processed since start" : "";
}

// ---------- States ----------

function drawLoading() {
  const l = h("div", { class: "a-wait a-list" }, skeletonRows(8));
  const r = h("div", { class: "a-wait a-detail" }, h("div", { class: "a-panel" }, skeletonText(6)));
  root.setAttribute("aria-busy", "true");
  root.replaceChildren(h("div", { class: "a-split m-layout", "data-view": "list" }, l, r));
}

function sourcesLine(status) {
  const sources = (status && status.sources) || [];
  const on = sources.filter((s) => s.state !== "off");
  if (!on.length) return "No source is on.";
  return on.map((s) => (s.name || s.key) + (s.state === "connected" || s.state === "listening" ? (s.state === "listening" ? " listening" : " connected") : " not connected")).join(", ") + ".";
}

function drawEmpty() {
  const status = store.getState().status;
  const down = status && status.run && status.run.state === "failed";
  const e = down
    ? empty({ title: "The program is not running", line: "It started with a config it could not use, so no messages arrive.", action: "Open Pipeline" })
    : empty({ title: "No messages yet", line: sourcesLine(status) + " Nothing has reached step 1 since start.", action: "Open Pipeline" });
  e.addEventListener("bap:action", () => globalThis.location.assign("/pipeline"));
  root.replaceChildren(e);
  ui = null;
}

function drawFailed(err) {
  const n = notice({ kind: "critical", text: err && err.message ? err.message : "The messages could not be read.", action: "Try again" });
  n.addEventListener("bap:action", () => load());
  root.replaceChildren(n);
  ui = null;
}

// ---------- The list and the message ----------

function hasDraftColumn() {
  return view.rows.some((r) => r.draft);
}

function build() {
  const rows = view.rows;
  const search = h("input", { class: "input", type: "search", id: "m-q", autocomplete: "off", spellcheck: "false", enterkeyhint: "search", "aria-describedby": "m-q-h" });
  const outcome = h("select", { class: "select", id: "m-out" });
  const fc = filterCount({ shown: rows.length, total: rows.length, on: false });
  const filters = h(
    "search",
    { class: "m-filters", "aria-label": "Filter messages" },
    h("div", { class: "field m-f-q" }, h("label", { for: "m-q" }, "Search"), search, h("p", { class: "hint", id: "m-q-h" }, "Tail, flight or text")),
    h("div", { class: "field m-f-out" }, h("label", { for: "m-out" }, "Outcome"), outcome),
    fc,
  );
  const kept = h("p", { class: "caption m-kept" });
  const split = h("div", { class: "a-split m-layout" });
  const list = h("section", { class: "a-list m-list", "aria-label": "Recent messages" });
  const panel = h("section", { class: "a-panel m-panel", "aria-label": "Message" });
  const detail = h("div", { class: "a-detail m-detail" }, backButton("Messages", showList), panel);
  const results = h("div", { class: "m-results" });
  const missingBox = h("div", { class: "m-missing" });
  list.append(filters, kept, missingBox, results);
  split.append(list, detail);
  root.removeAttribute("aria-busy");
  root.replaceChildren(split);
  ui = { search, outcome, fc, split, panel, results, missingBox, kept, pages: pager(PAGE_SIZE), table: null };
  search.value = params.get("q") || "";
  fillOutcomes(params.get("outcome") || "all");

  let typing = null;
  search.addEventListener("input", () => {
    clearTimeout(typing);
    typing = setTimeout(() => {
      ui.pages.reset();
      setParams({ q: search.value.trim() || null });
      renderList();
    }, 150);
  });
  outcome.addEventListener("change", () => {
    ui.pages.reset();
    setParams({ outcome: outcome.value === "all" ? null : outcome.value });
    renderList();
  });
  fc.addEventListener("bap:clear-filter", clearFilter);
  results.addEventListener("bap:open-row", (e) => open(e.detail.id));
  split.setAttribute("data-view", startDetail && isPhone() ? "detail" : "list");
}

/** The outcome filter, from every state some message has. Keeps the choice when it is still there. */
function fillOutcomes(choice) {
  const opts = outcomeOptions(view.rows);
  const keep = opts.some((o) => o.key === choice) ? choice : "all";
  ui.outcome.replaceChildren(...opts.map((o) => h("option", { value: o.key }, word(o.key) + " (" + num(o.count) + ")")));
  ui.outcome.value = keep;
}

function keptLine() {
  ui.kept.replaceChildren("Last " + num(view.attentionCap) + " failed or held kept");
  if (view.since) ui.kept.append(", since ", timeEl(view.since, { form: "full" }));
}

function columns() {
  const c = [
    { key: "time", time: true },
    { key: "aircraft", label: "Aircraft" },
    { key: "label", label: "Label" },
    { key: "text", label: "Text" },
    { key: "running", label: "Running" },
  ];
  if (hasDraftColumn()) c.push({ key: "draft", label: "Draft" });
  return c;
}

function rowOf(m) {
  const cells = {
    time: timeEl(m.at),
    aircraft: aircraft(m),
    label: m.label ? h("span", { class: "ui-key" }, m.label) : h("span", { class: "muted" }, "None"),
    text: firstLine(m),
    running: outcomeMark(m),
  };
  if (hasDraftColumn()) {
    // The draft outcome is always written out; an unchanged one carries a quiet "Same" beside it.
    cells.draft = m.draft
      ? h("span", { class: "m-draft" + (differs(m) ? "" : " m-unchanged") }, outcomeMark(m, "draft"), differs(m) ? changeMark(m) : h("span", { class: "m-same" }, word("same")))
      : h("span", { class: "m-draft m-unchanged" }, mk("notpreviewed"));
  }
  return {
    id: m.id,
    selected: m.id === sel,
    cells,
    label: [m.tail || "No tail", m.flight, timeParts(m.at, shellZone()).full, word(m.outcome.key)].filter(Boolean).join(", "),
  };
}

const shellZone = () => {
  const s = store.getState().status;
  return (s && s.timezone) || "UTC";
};

function renderList() {
  const q = ui.search.value;
  const want = ui.outcome.value;
  const shown = view.rows.filter((m) => matches(m, q, want));
  const on = !!q.trim() || want !== "all";
  // With nothing to show the empty state carries the one Clear filter; the slot keeps the count.
  ui.fc.update({ shown: shown.length, total: view.rows.length, on: on && shown.length > 0 });
  keptLine();
  const hadFocus = ui.results.contains(document.activeElement) && document.activeElement.closest("tr[data-id]");
  const focusId = hadFocus ? hadFocus.dataset.id : null;
  if (!shown.length) {
    const e = empty({ title: "No messages match", line: num(view.rows.length) + " hidden by the filter.", action: "Clear filter" });
    e.addEventListener("bap:action", clearFilter);
    ui.results.replaceChildren(e);
    ui.table = null;
    ui.split.setAttribute("data-single", "");
    return;
  }
  ui.split.removeAttribute("data-single");
  // Only a link to a message (?msg=) opens the list at that message's page; otherwise it starts at the top.
  const at = jump ? shown.findIndex((m) => m.id === sel) : -1;
  jump = false;
  let drawn = [];
  ui.pages.render(shown, at, (rows, top, foot) => {
    drawn = rows;
    ui.table = table({ caption: "Recent messages, newest first", columns: columns(), rows: rows.map(rowOf) });
    ui.table.classList.add("m-table");
    ui.results.replaceChildren(top, ui.table, foot);
  });
  if (!drawn.some((m) => m.id === sel) && !isPhone()) {
    sel = drawn[0].id;
    renderDetail();
    selectRow(ui.table, sel);
  }
  if (focusId) focusRow(focusId);
}

function renderDetail() {
  const m = view.rows.find((x) => x.id === sel);
  if (!m) {
    ui.panel.replaceChildren();
    return;
  }
  const mh = messageHead(m);
  const h2 = mh.querySelector("h2");
  if (h2) {
    h2.id = "m-detail-h";
    h2.setAttribute("tabindex", "-1");
    ui.panel.setAttribute("aria-labelledby", "m-detail-h");
    ui.panel.removeAttribute("aria-label");
  }
  ui.panel.replaceChildren(mh, strip(m), traces(m, { draft: hasDraftColumn() }));
  ui.panel.scrollTop = 0;
}

function clearFilter() {
  ui.search.value = "";
  ui.outcome.value = "all";
  ui.pages.reset();
  setParams({ q: null, outcome: null });
  renderList();
  renderDetail();
  announce("Filter cleared. " + num(view.rows.length) + " messages.");
  ui.search.focus();
}

// ---------- Selection and phone history ----------

function open(id) {
  sel = id;
  renderDetail();
  if (ui.table) selectRow(ui.table, id);
  if (isPhone()) {
    globalThis.history.replaceState({ view: "list", scroll: globalThis.scrollY, msg: id }, "", globalThis.location.href);
    setParams({ msg: id }, true);
    globalThis.history.replaceState({ view: "detail", msg: id, pushed: true }, "", globalThis.location.href);
    ui.split.setAttribute("data-view", "detail");
    globalThis.scrollTo(0, 0);
    const t = ui.panel.querySelector("h2");
    if (t) t.focus();
  } else {
    setParams({ msg: id });
  }
}

function focusRow(id) {
  const b = ui.table && [...ui.table.querySelectorAll("tbody > tr[data-id]")].find((tr) => tr.dataset.id === id);
  const btn = b && b.querySelector(".ui-rowbtn");
  if (btn) btn.focus({ preventScroll: true });
}

function showList() {
  const st = globalThis.history.state;
  if (st && st.pushed) {
    globalThis.history.back();
    return;
  }
  ui.split.setAttribute("data-view", "list");
  setParams({ msg: null });
  focusRow(sel);
}

globalThis.addEventListener("popstate", (e) => {
  if (!ui) return;
  const st = e.state || {};
  const id = new URLSearchParams(globalThis.location.search).get("msg");
  const m = isId(id) && view.rows.find((r) => r.id === id);
  if (m && st.view === "detail") {
    sel = m.id;
    renderDetail();
    ui.split.setAttribute("data-view", "detail");
    return;
  }
  ui.split.setAttribute("data-view", "list");
  globalThis.scrollTo(0, st.scroll || 0);
  focusRow(sel);
});

// ---------- Loading ----------

/** Handles ?msg= once the list is here: select it, or ask for it alone, or say it is no longer kept. */
async function resolveAsked() {
  if (!asked) return;
  const id = asked;
  asked = "";
  if (!isId(id)) {
    missing = "That is not a message id.";
  } else if (view.rows.some((r) => r.id === id)) {
    sel = id;
    jump = true;
    startDetail = true;
  } else {
    try {
      const rec = await api.message(id);
      view.rows = upsert(view.rows, recordRow(rec, labels));
      sel = id;
      jump = true;
      startDetail = true;
    } catch (err) {
      missing = err && err.code === "not_kept" ? "That message is no longer kept. The program keeps the last " + num(RECENT_CAP) + " messages and the last " + num(view.attentionCap) + " failed or held ones." : "That message could not be read.";
    }
  }
}

async function load() {
  const slow = setTimeout(() => {
    if (!loaded) drawLoading();
  }, WAIT_MS);
  try {
    if (!labels) labels = await loadLabels().catch(() => null);
    const answer = await api.messages();
    view = messagesView(answer, labels);
    await resolveAsked();
  } catch (err) {
    clearTimeout(slow);
    if (!(err && err.status === 401)) drawFailed(err);
    return;
  }
  clearTimeout(slow);
  loaded = true;
  draw();
}

function draw() {
  setHeadCaption();
  if (!view.rows.length) {
    drawEmpty();
    return;
  }
  if (!ui || !root.contains(ui.split)) build();
  fillOutcomes(ui.outcome.value || "all");
  ui.missingBox.replaceChildren(...(missing ? [notice({ text: missing })] : []));
  renderList();
  renderDetail();
}

// An upsert of one record: it replaces its row, or comes in at the top.
store.on("message", (rec) => {
  if (!rec || !isId(rec.id) || !loaded) return;
  const had = view.rows.some((r) => r.id === rec.id);
  view.rows = upsert(view.rows, recordRow(rec, labels));
  if (!had) view.total += 1;
  if (ui) {
    fillOutcomes(ui.outcome.value);
    setHeadCaption();
    renderList();
    if (rec.id === sel) renderDetail();
  } else {
    draw();
  }
});
// "Fetch everything again": sent on every connection and when the program dropped updates for this page.
store.on("resync", () => {
  if (loaded) load();
});

let lastZone = null;
store.subscribe((state) => {
  const zone = state.status && state.status.timezone;
  if (zone === lastZone) return;
  lastZone = zone;
  setZone(zone);
  if (loaded && ui) {
    renderList();
    renderDetail();
  }
});
setZone(shellZone());

load();
