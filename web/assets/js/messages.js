// The Messages page: the recent messages the program keeps on the left, the selected one on the right (its head, its
// text, then its trace). Query: msg=<id>  q=<search>  outcome=<state>. On a phone the list and the message take the
// screen one at a time, with Back (pushState; popstate restores the view, the scroll and the focus).
// Radio text, tails and flights reach the page only through textContent.

import { api } from "./api.js";
import { matches, messagesView, outcomeOptions, recordRow, sameTables, stepTables, upsert, RECENT_CAP, differs } from "./model.js";
import { createLoader } from "./messagesload.js";
import { ready } from "./shell.js";
import { loadLabels, sourcesSentence } from "./store.js";
import { announce, backButton, empty, filterCount, h, isPhone, notice, num, pager, removeKeepingFocus, selectRow, setParams, setZone, skeletonRows, skeletonText, table, timeEl, word, mk } from "./ui/core.js";
import { aircraft, changeMark, firstLine, messageHead, outcomeMark, setStepTables, stepTablesNow, strip, traces } from "./ui/message.js";

const PAGE_SIZE = 50;
const WAIT_MS = 1000;

const shell = await ready;
const { store, press } = shell; // press: nothing is drawn again under a pressed pointer (press.js)
const root = shell.content;
const params = new URLSearchParams(globalThis.location.search);

let labels = null;
let sel = null; // the selected message's id
let asked = params.get("msg") || ""; // ?msg=, until the page has handled it
let jump = false;
let startDetail = false; // a phone arriving with ?msg= shows the message first
let missing = null; // the notice for a ?msg= that is not kept, for as long as it is shown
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
  cap.textContent = feed.view.rows.length ? "Showing " + num(feed.view.rows.length) + " kept of " + num(feed.view.total) + " processed since start" : "";
}

// ---------- States ----------

function drawLoading() {
  const l = h("div", { class: "a-wait a-list" }, skeletonRows(8));
  const r = h("div", { class: "a-wait a-detail" }, h("div", { class: "a-panel" }, skeletonText(6)));
  root.setAttribute("aria-busy", "true");
  root.replaceChildren(h("div", { class: "a-split m-layout", "data-view": "list" }, l, r));
}

/** What the empty page says, from the status. */
function emptyWords() {
  const status = store.getState().status;
  const down = status && status.run && status.run.state === "failed";
  return down
    ? { title: "The program is not running", line: "It started with a config it could not use, so no messages arrive." }
    : { title: "No messages yet", line: (sourcesSentence(status) + " Nothing has reached step 1 since start.").trim() };
}

function drawEmpty(note) {
  const e = empty({ ...emptyWords(), action: "Open Pipeline" });
  e.addEventListener("bap:action", () => globalThis.location.assign("/pipeline"));
  root.removeAttribute("aria-busy");
  root.replaceChildren(...(note ? [noteBox(note)] : []), e);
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

/** The notice for a ?msg= that is not kept. It stays until the person opens another message, changes the filter or dismisses it. */
function noteBox(text) {
  const n = notice({ text, action: "Dismiss" });
  n.addEventListener("bap:action", () => {
    missing = null;
    removeKeepingFocus(n, ui && ui.search);
  });
  return n;
}

function dropNote() {
  missing = null;
  if (ui) ui.missingBox.replaceChildren();
}

// A later read failed: the page keeps what it shows (the list, or the empty state), with the notice above it.
function refreshFailed(err) {
  if (ui) ui.failBox.replaceChildren(failedNotice(err));
  else {
    root.querySelector(":scope > .m-fail")?.remove();
    root.prepend(h("div", { class: "m-fail" }, failedNotice(err)));
  }
  announce("The messages could not be read again.");
}

// ---------- The list and the message ----------

function hasDraftColumn() {
  return feed.view.rows.some((r) => r.draft);
}

function build() {
  const rows = feed.view.rows;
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
  // A region the keyboard can scroll, for the widths where the table has less room than it needs (see messages.css). It takes
  // a tab stop only while it scrolls (keyScroll).
  const results = h("div", { class: "m-results", role: "region", "aria-label": "Messages table" });
  if (globalThis.ResizeObserver) new ResizeObserver(() => keyScroll(results)).observe(results);
  const failBox = h("div", { class: "m-fail" });
  const missingBox = h("div", { class: "m-missing" });
  list.append(filters, kept, failBox, missingBox, results);
  split.append(list, detail);
  root.removeAttribute("aria-busy");
  root.replaceChildren(split);
  ui = { search, outcome, fc, split, panel, results, failBox, missingBox, kept, pages: pager(PAGE_SIZE), table: null };
  search.value = params.get("q") || "";
  fillOutcomes(params.get("outcome") || "all");

  let typing = null;
  search.addEventListener("input", () => {
    clearTimeout(typing);
    typing = setTimeout(() => {
      dropNote();
      ui.pages.reset();
      setParams({ q: search.value.trim() || null });
      drawSoon();
    }, 150);
  });
  outcome.addEventListener("change", () => {
    dropNote();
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
  const opts = outcomeOptions(feed.view.rows);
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
  ui.kept.replaceChildren("Last " + num(feed.view.attentionCap) + " failed or held kept");
  if (feed.view.since) ui.kept.append(", since ", timeEl(feed.view.since, { form: "full" }));
  if (feed.view.previewedAt && labels) ui.kept.append(". " + labels.message.previewed + " ", timeEl(feed.view.previewedAt, { form: "full" }));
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
    label: [m.tail || "No tail", m.flight, word(m.outcome.key)].filter(Boolean).join(", "),
  };
}

const shellZone = () => {
  const s = store.getState().status;
  return (s && s.timezone) || "UTC";
};

/** A region that scrolls is reachable by the keyboard; one that does not is not a stop for nothing. */
function keyScroll(region) {
  if (region.scrollWidth > region.clientWidth || region.scrollHeight > region.clientHeight) region.setAttribute("tabindex", "0");
  else region.removeAttribute("tabindex");
}

/** Whether keyboard focus is on the pager's buttons, which a redraw of the list would destroy. */
const inPager = () => !!ui && !!ui.results.contains(document.activeElement) && !!document.activeElement.closest(".a-more");
let stale = false; // a redraw of the list waits for focus to leave the pager

function renderList() {
  if (inPager()) {
    // The count and the caption still move; the buttons stay until the user is done with them.
    stale = true;
    const shownNow = feed.view.rows.filter((m) => matches(m, ui.search.value, ui.outcome.value)).length;
    ui.fc.update({ shown: shownNow, total: feed.view.rows.length, on: !!ui.search.value.trim() || ui.outcome.value !== "all" });
    keptLine();
    return;
  }
  stale = false;
  const q = ui.search.value;
  const want = ui.outcome.value;
  const shown = feed.view.rows.filter((m) => matches(m, q, want));
  const on = !!q.trim() || want !== "all";
  // With nothing to show the empty state carries the one Clear filter; the slot keeps the count.
  ui.fc.update({ shown: shown.length, total: feed.view.rows.length, on: on && shown.length > 0 });
  keptLine();
  const hadFocus = ui.results.contains(document.activeElement) && document.activeElement.closest("tr[data-id]");
  const focusId = hadFocus ? hadFocus.dataset.id : null;
  if (!shown.length) {
    const e = empty({ title: "No messages match", line: num(feed.view.rows.length) + " hidden by the filter.", action: "Clear filter" });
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
    keyScroll(ui.results);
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

const selectedRow = () => feed.view.rows.find((x) => x.id === sel) || null;
let read = {}; // what the panel shows: { id, tables, key }, for knowing whether a new read of it says anything else
const keyOf = (m) => JSON.stringify([m, hasDraftColumn(), lastZone]);

/** Draws the panel again when what it shows changed. A person who reads it keeps the scroll, the selection and the focus. */
function refreshDetail() {
  const m = selectedRow();
  if (!m || m.id !== read.id || keyOf(m) !== read.key || !sameTables(read.tables, stepTablesNow())) renderDetail();
}

function renderDetail() {
  const m = selectedRow();
  // The same message again: it is read on from where it was.
  const top = m && m.id === read.id ? ui.panel.scrollTop : 0;
  const focused = !!m && m.id === read.id && ui.panel.contains(document.activeElement);
  read = m ? { id: m.id, tables: stepTablesNow(), key: keyOf(m) } : {};
  if (!m) {
    ui.panel.removeAttribute("aria-labelledby");
    ui.panel.setAttribute("aria-label", "Message");
    ui.panel.replaceChildren(h("p", { class: "muted" }, "Select a message."));
    return;
  }
  const mh = messageHead(m, { words: labels });
  const h2 = mh.querySelector("h2");
  if (h2) {
    h2.id = "m-detail-h";
    h2.setAttribute("tabindex", "-1");
    ui.panel.setAttribute("aria-labelledby", "m-detail-h");
    ui.panel.removeAttribute("aria-label");
  }
  ui.panel.replaceChildren(mh, strip(m), traces(m, { draft: hasDraftColumn() }));
  ui.panel.scrollTop = top;
  if (focused && h2) h2.focus({ preventScroll: true });
}

/** What events change is drawn once a frame, and not under a pressed pointer. */
function drawSoon() {
  press.soon(() => {
    if (!ui) return;
    fillOutcomes(ui.outcome.value);
    setHeadCaption();
    renderList();
    refreshDetail();
  }, "messages");
}

function clearFilter() {
  dropNote();
  ui.search.value = "";
  ui.outcome.value = "all";
  ui.pages.reset();
  setParams({ q: null, outcome: null });
  renderList();
  renderDetail();
  announce("Filter cleared. " + num(feed.view.rows.length) + " messages.");
  ui.search.focus();
}

// ---------- Selection and phone history ----------

function open(id) {
  sel = id;
  dropNote();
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
  const m = isId(id) && feed.view.rows.find((r) => r.id === id);
  if (m && st.view === "detail") {
    dropNote();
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
  } else if (feed.view.rows.some((r) => r.id === id)) {
    sel = id;
    jump = true;
    startDetail = true;
  } else {
    try {
      const rec = await api.message(id);
      feed.view.rows = upsert(feed.view.rows, recordRow(rec, labels));
      sel = id;
      jump = true;
      startDetail = true;
    } catch (err) {
      missing = err && err.code === "not_kept" ? "That message is no longer kept. The program keeps the last " + num(RECENT_CAP) + " messages and the last " + num(feed.view.attentionCap) + " failed or held ones." : "That message could not be read.";
    }
  }
}

const feed = createLoader({
  fetchView: async () => {
    if (!labels) labels = await loadLabels().catch(() => null);
    const answer = await api.messages();
    // The places and titles of the steps, for "at step N" and the trace rows. Without them the rows still show, by the
    // running ids and the names the program sent. They are set in afterLoad, once this load is known to be the newest.
    const view = messagesView(answer, labels);
    view.tables = await readTables();
    return view;
  },
  afterLoad: (view) => {
    setStepTables(view.tables);
    return resolveAsked();
  },
  toRow: (rec) => recordRow(rec, labels),
  start: () => {
    const slow = setTimeout(() => {
      if (!feed.loaded) drawLoading();
    }, WAIT_MS);
    return () => clearTimeout(slow);
  },
  onLoaded: () => press.whenIdle(draw, "messages"),
  onUpdate: () => (ui ? drawSoon() : draw()),
  onFailed: (err, kept) => {
    if (kept) refreshFailed(err);
    else drawFailed(err);
  },
});
const load = () => feed.load();

let schema = null;
/** The step tables of the running and the draft list, with each step's title (the Pipeline page's). */
async function readTables() {
  const [config, sch] = await Promise.all([api.config().catch(() => null), schema ? Promise.resolve(schema) : api.schema().catch(() => null)]);
  schema = sch;
  return stepTables(config, { schema, labels, run: runNow() });
}
/** The id of the run the program is in, or null while no status has come. */
function runNow() {
  const s = store.getState().status;
  return s && s.run ? s.run.id : null;
}

function draw() {
  setHeadCaption();
  // The notice for ?msg= stays until the person opens another message, changes the filter or dismisses it (dropNote);
  // a draw that follows a resync leaves it as it is. The address drops the id now.
  const note = missing;
  if (note) setParams({ msg: null });
  if (!feed.view.rows.length) {
    drawEmpty(note);
    return;
  }
  if (!ui || !root.contains(ui.split)) build();
  ui.failBox.replaceChildren();
  ui.missingBox.replaceChildren(...(note ? [noteBox(note)] : []));
  fillOutcomes(ui.outcome.value || "all");
  renderList();
  refreshDetail();
}

// An upsert of one record: it replaces its row, or comes in at the top. One that arrives during a load waits for it.
store.on("message", (rec) => {
  if (rec && isId(rec.id)) feed.push(rec);
});
// "Fetch everything again": sent on every connection and when the program dropped updates for this page.
store.on("resync", () => {
  if (feed.loaded) load();
});

// The draft's preview was made, failed, or went with the draft. What the draft would do with each message comes with
// the messages, so they are read again: a page that was open before the preview was made gets its Draft column, and
// loses it with the draft. While a preview runs the list keeps what it shows.
store.on("preview", (data) => {
  const p = data && data.preview;
  if (feed.loaded && (!p || p.state !== "running")) load();
});

// The draft changed (another tab, or this one): its steps may have moved or been renamed, so the places and titles are
// read again, not the messages. A burst of changes is one read, and only the newest answer is used.
const DRAFT_WAIT_MS = 300;
let draftTimer = null;
let draftRead = 0;
function readTablesAgain() {
  clearTimeout(draftTimer);
  draftTimer = setTimeout(async () => {
    const mine = ++draftRead;
    const tables = await readTables();
    if (mine !== draftRead || !ui) return;
    setStepTables(tables);
    drawSoon();
  }, DRAFT_WAIT_MS);
}
store.on("draft", (data) => {
  if (feed.loaded && data) readTablesAgain();
});
// Another run (an Apply, a Restore, a reload) numbers the steps anew, with or without a change of the draft.
store.subscribe(() => {
  const now = stepTablesNow();
  if (feed.loaded && now && now.run !== null && now.run !== runNow()) readTablesAgain();
});

// The empty page follows the status, in place: its button may have the focus.
store.subscribe(() => {
  const e = !ui && root.querySelector(".empty");
  if (!e) return;
  const now = emptyWords();
  for (const [part, text] of [["h2", now.title], ["p", now.line]]) {
    const el = e.querySelector(part);
    if (el.textContent !== text) el.textContent = text;
  }
});

let lastZone = null;
store.subscribe((state) => {
  const zone = state.status && state.status.timezone;
  if (zone === lastZone) return;
  lastZone = zone;
  setZone(zone);
  if (feed.loaded && ui) drawSoon();
});
setZone(shellZone());

load();
