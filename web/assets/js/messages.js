// The Messages page: the recent messages the program keeps on the left, the selected one on the right (its head, its
// text, then its trace). Query: msg=<id>  q=<search>  outcome=<state>. On a phone the list and the message take the
// screen one at a time, with Back (pushState; popstate restores the view, the scroll and the focus).
// Radio text, tails and flights reach the page only through textContent.

import { api } from "./api.js";
import { timeParts } from "./format.js";
import { matches, messagesView, outcomeOptions, recordRow, stepTables, upsert, RECENT_CAP, differs } from "./model.js";
import { ready } from "./shell.js";
import { loadLabels, sourcesSentence } from "./store.js";
import { announce, backButton, empty, filterCount, h, isPhone, notice, num, pager, selectRow, setParams, setZone, skeletonRows, skeletonText, table, timeEl, word, mk } from "./ui/core.js";
import { aircraft, changeMark, firstLine, messageHead, outcomeMark, setStepTables, strip, traces } from "./ui/message.js";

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
  cap.textContent = view.rows.length ? "Showing " + num(view.rows.length) + " kept of " + num(view.total) + " processed since start" : "";
}

// ---------- States ----------

function drawLoading() {
  const l = h("div", { class: "a-wait a-list" }, skeletonRows(8));
  const r = h("div", { class: "a-wait a-detail" }, h("div", { class: "a-panel" }, skeletonText(6)));
  root.setAttribute("aria-busy", "true");
  root.replaceChildren(h("div", { class: "a-split m-layout", "data-view": "list" }, l, r));
}

function drawEmpty(note) {
  const status = store.getState().status;
  const down = status && status.run && status.run.state === "failed";
  const e = down
    ? empty({ title: "The program is not running", line: "It started with a config it could not use, so no messages arrive.", action: "Open Pipeline" })
    : empty({ title: "No messages yet", line: sourcesSentence(status) + " Nothing has reached step 1 since start.", action: "Open Pipeline" });
  e.addEventListener("bap:action", () => globalThis.location.assign("/pipeline"));
  root.removeAttribute("aria-busy");
  root.replaceChildren(...(note ? [notice({ text: note })] : []), e);
  ui = null;
}

function failedNotice(err) {
  const n = notice({ kind: "critical", text: err && err.message ? err.message : "The messages could not be read.", action: "Try again" });
  n.addEventListener("bap:action", () => load());
  return n;
}

// The first read failed: the page is the notice.
function drawFailed(err) {
  root.removeAttribute("aria-busy");
  root.replaceChildren(failedNotice(err));
  ui = null;
}

// A later read failed: the page keeps what it shows, with the notice above the list.
function refreshFailed(err) {
  ui.missingBox.replaceChildren(failedNotice(err));
  announce("The messages could not be read again.");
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
  // A redraw that waited for focus to leave the pager is done once it has.
  results.addEventListener("focusout", () => {
    setTimeout(() => {
      if (stale && ui && !inPager()) renderList();
    }, 0);
  });
  split.setAttribute("data-view", startDetail && isPhone() ? "detail" : "list");
}

/** The outcome filter, from every state some message has. Keeps the choice when it is still there. */
function fillOutcomes(choice) {
  const opts = outcomeOptions(view.rows);
  const keep = opts.some((o) => o.key === choice) ? choice : "all";
  const text = (o) => word(o.key) + " (" + num(o.count) + ")";
  const have = [...ui.outcome.options].map((o) => o.value);
  if (have.join() === opts.map((o) => o.key).join()) {
    // The same states: only the counts change, in place, so an open list is not closed.
    opts.forEach((o, i) => {
      if (ui.outcome.options[i].textContent !== text(o)) ui.outcome.options[i].textContent = text(o);
    });
  } else {
    ui.outcome.replaceChildren(...opts.map((o) => h("option", { value: o.key }, text(o))));
  }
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

/** Whether keyboard focus is on the pager's buttons, which a redraw of the list would destroy. */
const inPager = () => !!ui && !!ui.results.contains(document.activeElement) && !!document.activeElement.closest(".a-more");
let stale = false; // a redraw of the list waits for focus to leave the pager

function renderList() {
  if (inPager()) {
    // The count and the caption still move; the buttons stay until the user is done with them.
    stale = true;
    const shownNow = view.rows.filter((m) => matches(m, ui.search.value, ui.outcome.value)).length;
    ui.fc.update({ shown: shownNow, total: view.rows.length, on: !!ui.search.value.trim() || ui.outcome.value !== "all" });
    keptLine();
    return;
  }
  stale = false;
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
    // Nothing is listed, so no message is selected and the panel says so.
    if (sel) {
      sel = null;
      setParams({ msg: null });
      renderDetail();
    }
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
  // A selection that the filter or the cap took out of the list moves to the first row; one that is only on another
  // page stays, so a message arriving while the user pages does not change what they are reading.
  if (!shown.some((m) => m.id === sel) && !isPhone()) {
    sel = drawn[0].id;
    setParams({ msg: sel });
    renderDetail();
    selectRow(ui.table, sel);
  }
  if (focusId) focusRow(focusId);
}

function renderDetail() {
  const m = view.rows.find((x) => x.id === sel);
  if (!m) {
    ui.panel.removeAttribute("aria-labelledby");
    ui.panel.setAttribute("aria-label", "Message");
    ui.panel.replaceChildren(h("p", { class: "muted" }, "Select a message."));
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
  missing = null;
  ui.missingBox.replaceChildren();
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
  missing = null;
  ui.missingBox.replaceChildren();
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

let gen = 0; // the newest load; an older answer that arrives after it is dropped
let loading = false;
let queue = []; // records that arrived while a load was in flight, applied once it is done
let topN = 0; // the highest record number seen, so only a newer record adds to the total

async function load() {
  const mine = ++gen;
  loading = true;
  queue = [];
  const slow = setTimeout(() => {
    if (!loaded) drawLoading();
  }, WAIT_MS);
  try {
    if (!labels) labels = await loadLabels().catch(() => null);
    const answer = await api.messages();
    if (mine !== gen) return;
    // The places of the steps, for "at step N" and the trace rows. Without them the rows still show, by the running ids.
    setStepTables(stepTables(await api.config().catch(() => null)));
    if (mine !== gen) return;
    view = messagesView(answer, labels);
    topN = view.rows.reduce((a, r) => Math.max(a, r.n), 0);
    await resolveAsked();
    if (mine !== gen) return;
  } catch (err) {
    if (mine !== gen) return;
    loading = false;
    if (err && err.status === 401) return;
    if (loaded && ui) {
      drain(true);
      refreshFailed(err);
    } else drawFailed(err);
    return;
  } finally {
    clearTimeout(slow);
  }
  loading = false;
  loaded = true;
  drain(false);
  draw();
}

function draw() {
  setHeadCaption();
  // A notice for ?msg= is shown once; the address then drops it.
  // The notice for ?msg= stays until another message is selected or the filter is cleared; the address drops the id now.
  const note = missing;
  if (note) setParams({ msg: null });
  if (!view.rows.length) {
    drawEmpty(note);
    return;
  }
  if (!ui || !root.contains(ui.split)) build();
  fillOutcomes(ui.outcome.value || "all");
  ui.missingBox.replaceChildren(...(note ? [notice({ text: note })] : []));
  renderList();
  renderDetail();
}

/** One record into the list. */
function apply(rec, redraw) {
  const row = recordRow(rec, labels);
  const had = view.rows.some((r) => r.id === rec.id);
  view.rows = upsert(view.rows, row);
  if (!had && row.n > topN) view.total += 1;
  topN = Math.max(topN, row.n);
  if (!redraw) return;
  if (ui) {
    fillOutcomes(ui.outcome.value);
    setHeadCaption();
    renderList();
    if (rec.id === sel) renderDetail();
  } else {
    draw();
  }
}

function drain(redraw) {
  const q = queue;
  queue = [];
  for (const rec of q) apply(rec, redraw);
}

// An upsert of one record: it replaces its row, or comes in at the top. One that arrives during a load waits for it.
store.on("message", (rec) => {
  if (!rec || !isId(rec.id)) return;
  if (loading) queue.push(rec);
  else if (loaded) apply(rec, true);
});
// "Fetch everything again": sent on every connection and when the program dropped updates for this page.
store.on("resync", () => {
  if (loaded) load();
});

// The draft changed (another tab): its steps may have moved, so the places in the draft trace are read again.
store.on("draft", (data) => {
  if (loaded && data) load();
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
