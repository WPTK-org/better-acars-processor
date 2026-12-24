// The Replay page: the recorded decoder lines run through the running config and through the draft, with nothing sent
// or looked up. The source line, Run replay (or its progress and Stop), the sentence, the totals by step and the rows
// with a change filter; a row opens in place with both traces. Every state has its condition: recording off or empty,
// never replayed, running, finished, stopped, out of date, failed, no draft, and the program not answering.
// Radio text, tails and flights reach the page only through textContent.

import { api } from "./api.js";
import { timeParts } from "./format.js";
import { recordRow } from "./model.js";
import {
  CAPPED_WORDS, CHANGES, ROWS_PAGE, byStep, changeCounts, failedWords, initialChange, isRowId, jobState, opRev, progressDone, progressWords, ranSeconds,
  recordingOffNote, recordingView, recordingWaitsForApply, rowsQuery, sentenceParts, signed, sourceOf, sourceSpan, staleness, startError, stepsConfig, turnOnError, turnOnOp,
} from "./replaymodel.js";
import { ready } from "./shell.js";
import { readPast, serialReads } from "./serialreads.js";
import { loadLabels } from "./store.js";
import { announce, empty, filterCount, h, icon, mk, notice, num, plural, setParams, setZone, skeletonRows, skeletonText, table, timeEl, uid, word } from "./ui/core.js";
import { aircraft, changeMark, firstLine, messageHead, outcomeMark, strip, traces } from "./ui/message.js";

const WAIT_MS = 1000;
const STOP_UNSURE = "The replay may have stopped; the program did not answer.";

const shell = await ready;
const { store } = shell;
const root = shell.content;
const params = new URLSearchParams(globalThis.location.search);

let labels = null;
let config = null; // the answer of /api/config
let ranWith = null; // the config the shown result was made for, as long as the page has had it (stepsConfig)
let schema = null; // the answer of /api/schema, which names the steps as the Pipeline page does
let replay = null; // the answer of /api/replay: { job, result }
let loaded = false;
let runError = ""; // the sentence for a refused Run replay or Turn on recording, until the next try
let turnOnBusy = false;
let runBusy = false; // Run replay was sent and the program has not answered yet
let stopLate = null; // the id of the job Stop came too late for (answered "not running", or found done): said while that job is the one shown
let headWatch = null; // watches the height of the rows table's sticky header
let replaySeq = 0; // the newest read of /api/replay; an older answer that arrives after it is dropped
let ui = null; // the pieces of the page, once drawn
let signature = "";
let gen = 0; // the newest load; an older answer that arrives after it is dropped

const rows = { change: "all", list: [], total: 0, loading: false, error: "", moreError: "", gen: 0, open: null, resultKey: "" };
let askedShow = params.get("show"); // ?show= and ?msg=, used once, when the first result is drawn
let askedMsg = isRowId(params.get("msg")) ? params.get("msg") : "";

const answering = () => store.getState().answering !== false;
const status = () => store.getState().status;
const zone = () => (status() && status().timezone) || "UTC";

// ---------- Small pieces ----------

/** A mark with its icon while the program answers; with only its word while it does not (nothing may look live). */
function liveMark(key, text) {
  if (answering()) return mk(key, text);
  return h("span", { class: "mark", "data-mark": key }, text || word(key));
}

/** The progress block: a native progress element with the count in words, and Stop. */
function progressBlock(job) {
  const textId = uid("prog");
  // No live region here: the count moves every second. The start and the end are announced once each.
  const text = h("p", { id: textId, class: "ui-progress-text" });
  const bar = h("progress", { "aria-labelledby": textId });
  const stop = h("button", { type: "button", class: "btn", "data-fk": "stop", onclick: stopReplay }, icon("x"), "Stop replay");
  const el = h("div", { class: "ui-progress r-progress" });
  const set = (j) => {
    if (!answering()) {
      // Last known: the words only, no moving bar, and Stop cannot be sent.
      text.textContent = "Last known: " + progressWords(j, num);
      bar.hidden = true;
      stop.disabled = true;
      return;
    }
    text.textContent = progressWords(j, num);
    bar.hidden = false;
    stop.disabled = false;
    if (j && j.total) {
      bar.max = j.total;
      bar.value = Math.min(progressDone(j), j.total);
    } else bar.removeAttribute("value");
  };
  el.append(text, bar, stop);
  set(job);
  el.update = set;
  el.stop = stop;
  return el;
}

/** The old result under the caption "Previous result", dimmed while a run goes. */
const previousBox = (node, label) => h("div", { class: "ui-previous" }, h("p", { class: "caption ui-previous-label" }, label || "Previous result"), h("div", { class: "ui-previous-body" }, node));

// ---------- The by-step table ----------

function changeCell(d) {
  if (d == null) return h("span", { class: "muted" }, "");
  if (d === 0) return h("span", { class: "muted" }, "No change");
  return h("span", { class: "r-change" }, signed(d, num), " ", d > 0 ? "more" : "fewer");
}

function sideCell(c, kind) {
  if (c == null) return "";
  switch (c.kind) {
    case "absent":
      return h("span", { class: "muted" }, kind === "running" ? "Not in the running pipeline" : "Removed in the draft");
    case "annotate":
      return c.skipped ? liveMark("skipped", "Skipped for some") : h("span", { class: "muted" }, "From the recording");
    case "count": {
      const box = h("span", { class: "r-cellbox" }, h("span", { class: "r-n" }, num(c.n)));
      if (c.notChecked) box.append(liveMark("notchecked", num(c.notChecked) + " not checked"));
      return box;
    }
    default:
      return h("span", { class: "muted" }, "No count");
  }
}

function stepCell(r) {
  const unit = r.running && r.running.kind === "count" ? r.running.unit : r.draft && r.draft.kind === "count" ? r.draft.unit : "";
  const checked = (c) => c && c.kind === "count" && c.notChecked > 0;
  const skippedStep = (c) => c && c.kind === "annotate" && c.skipped;
  const main = h("span", { class: "r-stepmain" }, h("span", { class: "r-title" }, r.title));
  // The captions go in a row of their own under the step (see byStepTable), so the numbers cannot squeeze them.
  const caps = h("div", { class: "r-captions", id: uid("r-cap") });
  if (r.checks.length) caps.append(h("span", { class: "caption" }, r.checks.join(", ")));
  if (unit) caps.append(h("span", { class: "caption" }, word(unit)));
  if (r.draft && r.draft.kind !== "absent" && r.running && r.running.kind === "absent") caps.append(h("span", { class: "caption" }, "New in the draft"));
  else if (r.moved) caps.append(h("span", { class: "caption" }, "Was step " + r.moved + " in the running pipeline"));
  if (checked(r.running) || checked(r.draft)) {
    caps.append(h("span", { class: "caption r-why" }, "Not checked: the recording holds no lookup result for those messages, so this check could not be made."));
  }
  if (skippedStep(r.running) || skippedStep(r.draft)) {
    caps.append(h("span", { class: "caption r-why" }, "No recorded result matches this lookup's options, so it did not run for some messages."));
  }
  return { head: h("span", { class: "r-step" }, h("span", { class: "r-pos" }, r.pos ? String(r.pos) : ""), main), caps: caps.children.length ? caps : null };
}

function byStepTable(result) {
  if (!ranWith) return h("p", { class: "muted" }, labels ? labels.replay.stepsUnknown : "");
  const t = byStep(result, ranWith, labels, schema);
  const cols = [
    { key: "step", label: "Step" },
    { key: "run", label: "Running", num: true },
  ];
  if (t.hasDraft) cols.push({ key: "draft", label: "Draft", num: true }, { key: "change", label: "Change", num: true });
  const intake = h("th", { scope: "row", "data-col": "step", "data-label": "Step" }, h("span", { class: "r-step" }, h("span", { class: "r-pos" }), h("span", { class: "r-stepmain" }, h("span", { class: "r-title" }, "Dropped at intake"))));
  const line = (head, run, draft, change) => {
    const cells = [head, h("td", { class: "num", "data-col": "run", "data-label": "Running" }, run)];
    if (t.hasDraft) cells.push(h("td", { class: "num", "data-col": "draft", "data-label": "Draft" }, draft), h("td", { class: "num", "data-col": "change", "data-label": "Change" }, change));
    return h("tr", null, cells);
  };
  const body = h("tbody");
  if (t.intake) {
    const d = t.hasDraft ? t.intake.draft - t.intake.running : null;
    body.append(line(intake, num(t.intake.running), t.hasDraft ? num(t.intake.draft) : "", t.hasDraft ? changeCell(d) : ""));
  }
  for (const r of t.rows) {
    const cell = stepCell(r);
    const head = h("th", { scope: "row", "data-col": "step", "data-label": "Step", "data-step": r.id }, cell.head);
    const tr = line(head, sideCell(r.running, "running"), t.hasDraft ? sideCell(r.draft, "draft") : "", t.hasDraft ? changeCell(r.change) : "");
    body.append(tr);
    if (cell.caps) {
      // Same row group, spanning the table; the step's name cell is described by it for assistive technology.
      head.setAttribute("aria-describedby", cell.caps.id);
      tr.classList.add("r-hascap");
      body.append(h("tr", { class: "r-captionrow" }, h("td", { colspan: String(cols.length) }, cell.caps)));
    }
  }
  const el = h(
    "table",
    { class: "table ui-stack r-bystep" },
    h("caption", { class: "visually-hidden" }, "Totals by step"),
    h("thead", null, h("tr", null, cols.map((c) => h("th", { scope: "col", class: c.num ? "num" : null }, c.label)))),
    body,
  );
  // The roles a screen reader loses when the layout stacks the rows on a phone.
  el.setAttribute("role", "table");
  for (const g of el.querySelectorAll(":scope > thead, :scope > tbody")) g.setAttribute("role", "rowgroup");
  for (const tr of el.querySelectorAll("tr")) tr.setAttribute("role", "row");
  for (const th of el.querySelectorAll("th[scope=col]")) th.setAttribute("role", "columnheader");
  for (const th of el.querySelectorAll("th[scope=row]")) th.setAttribute("role", "rowheader");
  for (const td of el.querySelectorAll("td")) td.setAttribute("role", "cell");
  return el;
}

// ---------- The rows ----------

const hasDraftSide = (result) => !!(result && result.draft);

function columns(result) {
  const c = [
    { key: "time", time: true },
    { key: "aircraft", label: "Aircraft" },
    { key: "label", label: "Label" },
    { key: "text", label: "Text" },
    { key: "running", label: "Running" },
  ];
  if (hasDraftSide(result)) c.push({ key: "draft", label: "Draft" });
  return c;
}

function rowOf(m, result) {
  const cells = {
    time: timeEl(m.at),
    aircraft: aircraft(m),
    label: m.label ? h("span", { class: "ui-key" }, m.label) : h("span", { class: "muted" }, "None"),
    text: firstLine(m),
    running: outcomeMark(m),
  };
  if (hasDraftSide(result)) cells.draft = h("span", { class: "r-draft" }, outcomeMark(m, "draft"), changeMark(m));
  return { id: m.id, selected: m.id === rows.open, cells, label: [m.tail || "No tail", m.flight, timeParts(m.at, zone()).full].filter(Boolean).join(", ") };
}

function detailOf(m, result) {
  return h("div", { class: "r-detailbody a-traces-wide" }, messageHead(m, { level: 3, words: labels }), strip(m), traces(m, { draft: hasDraftSide(result) }));
}

/** Opens or closes a row in place: the table's own detail row follows it. */
function setOpen(id) {
  rows.open = rows.open === id ? null : id;
  if (!ui || !ui.table) return;
  paintOpen();
  setParams({ msg: rows.open });
}

function paintOpen() {
  const t = ui.table;
  for (const old of t.querySelectorAll(":scope > tbody > tr.ui-table-detail")) old.remove();
  const result = replay && replay.result;
  for (const tr of t.querySelectorAll(":scope > tbody > tr[data-id]")) {
    const open = tr.dataset.id === rows.open;
    tr.toggleAttribute("data-expanded", open);
    if (open) tr.setAttribute("aria-current", "true");
    else tr.removeAttribute("aria-current");
    const b = tr.querySelector(".ui-rowbtn");
    if (b) {
      b.setAttribute("aria-expanded", String(open));
      b.dataset.fk = "row-" + tr.dataset.id;
      b.removeAttribute("aria-controls");
    }
    if (open) {
      const m = rows.list.find((r) => r.id === tr.dataset.id);
      if (!m) continue;
      const cols = columns(result).length + 1;
      const td = h("td", { colspan: String(cols), role: "cell", id: "r-detail-" + tr.dataset.id }, detailOf(m, result));
      const detail = h("tr", { class: "ui-table-detail", role: "row" }, td);
      if (b) b.setAttribute("aria-controls", td.id);
      tr.after(detail);
      tr.scrollIntoView({ block: "nearest" });
    }
  }
}

async function loadRows(more, retry) {
  const mine = ++rows.gen;
  if (!more) {
    rows.list = [];
    rows.total = 0;
  }
  rows.loading = true;
  rows.error = "";
  rows.moreError = "";
  if (more && ui && ui.more) {
    // Only the button changes while more rows load: the table stays, and so does the focus.
    ui.more.disabled = true;
    ui.more.textContent = "Loading more rows";
    const old = ui.rowsHost.querySelector(".r-moreerr");
    if (old) old.remove();
    ui.more.removeAttribute("aria-describedby");
  } else drawRows();
  try {
    const answer = await api.replayRows(rowsQuery(rows.change, more ? rows.list.length : 0, ROWS_PAGE));
    if (mine !== rows.gen) return;
    const got = (answer.rows || []).map((r) => recordRow(r, labels));
    const first = rows.list.length;
    rows.list = more ? rows.list.concat(got) : got;
    rows.total = answer.total;
    rows.loading = false;
    if (askedMsg && rows.list.some((r) => r.id === askedMsg)) rows.open = askedMsg;
    askedMsg = "";
    drawRows();
    if (more && got.length) {
      const b = ui.table && ui.table.querySelectorAll("tbody > tr[data-id] .ui-rowbtn")[first];
      if (b) b.focus();
      announce(num(rows.list.length) + " of " + num(rows.total) + " shown.");
    }
  } catch (err) {
    if (mine !== rows.gen) return;
    rows.loading = false;
    const why = err && err.message ? err.message : "The rows could not be read.";
    if (more && rows.list.length && ui && ui.more) {
      // The rows already loaded stay in view; the notice goes below them.
      rows.moreError = why;
      ui.more.disabled = !answering();
      ui.more.textContent = moreLabel();
      const note = moreNotice();
      ui.rowsHost.append(note);
      // The reason is tied to Show more. The focus goes to the new Try again after a failed Try again, else to Show more
      // (which is on again).
      ui.more.setAttribute("aria-describedby", note.id);
      const again = retry && note.querySelector("button");
      (again || ui.more).focus();
      return;
    }
    rows.error = why;
    drawRows();
    // A failed Try again leaves the focus on the new Try again.
    if (retry && ui && ui.rowsHost) {
      const again = ui.rowsHost.querySelector(".r-rowserr button");
      if (again) again.focus();
    }
  }
}

const moreLabel = () => "Show " + num(Math.min(ROWS_PAGE, rows.total - rows.list.length)) + " more";

/** The notice under the table for rows that could not be added; Try again asks for the same rows. */
function moreNotice() {
  const n = notice({ kind: "critical", text: rows.moreError, action: "Try again" });
  n.classList.add("r-moreerr");
  n.id = uid("r-moreerr");
  n.addEventListener("bap:action", () => loadRows(true, true));
  return n;
}

function drawRows() {
  if (!ui || !ui.rowsHost) return;
  const result = replay && replay.result;
  const counts = changeCounts(result);
  ui.fc.update({ shown: rows.change === "all" ? counts.all : counts[rows.change], total: counts.all, on: rows.change !== "all" });
  if (rows.error) {
    const n = notice({ kind: "critical", text: rows.error, action: "Try again" });
    n.classList.add("r-rowserr");
    n.addEventListener("bap:action", () => loadRows(false, true));
    ui.rowsHost.replaceChildren(n);
    ui.table = null;
    ui.more = null;
    return;
  }
  if (rows.loading && !rows.list.length) {
    ui.rowsHost.replaceChildren(h("div", { class: "a-wait" }, skeletonRows(4)));
    ui.table = null;
    ui.more = null;
    return;
  }
  if (!rows.list.length) {
    ui.rowsHost.replaceChildren(h("p", { class: "muted r-none" }, "No messages are " + word(rows.change).toLowerCase() + " in this replay."));
    ui.table = null;
    ui.more = null;
    return;
  }
  const t = table({ caption: "Replay rows, newest first", columns: columns(result), rows: rows.list.map((m) => rowOf(m, result)) });
  t.classList.add("r-table");
  ui.table = t;
  // The sticky header's real height, for the region's scroll padding: a row or a control inside one that is scrolled
  // into view is never left under the header. One watcher at a time.
  const head = t.querySelector(":scope > thead");
  if (headWatch) headWatch.disconnect();
  headWatch = null;
  if (head && globalThis.ResizeObserver) {
    headWatch = new ResizeObserver(() => ui.rowsHost.style.setProperty("--r-head-h", head.getBoundingClientRect().height + "px"));
    headWatch.observe(head);
  }
  const foot = h("div", { class: "a-more" });
  ui.more = null;
  if (rows.list.length < rows.total) {
    ui.more = h("button", { type: "button", class: "btn", "data-fk": "more", disabled: rows.loading || !answering() ? true : null, onclick: () => loadRows(true) }, rows.loading ? "Loading more rows" : moreLabel());
    foot.append(h("p", { class: "caption" }, num(rows.list.length) + " of " + num(rows.total) + " shown"), ui.more);
  }
  // The program keeps some of the rows that did not change, not all of them.
  const wanted = rows.change === "all" ? counts.all : counts[rows.change];
  if (rows.total < wanted) foot.append(h("p", { class: "caption" }, "The program keeps " + num(rows.total) + " of these " + num(wanted) + " rows."));
  ui.rowsHost.replaceChildren(t, foot);
  if (rows.moreError) {
    const note = moreNotice();
    ui.rowsHost.append(note);
    if (ui.more) ui.more.setAttribute("aria-describedby", note.id);
  }
  paintOpen();
}

function setChange(change, push) {
  rows.change = change;
  rows.open = null;
  if (push !== false) setParams({ show: change === "all" ? null : change, msg: null });
  loadRows(false);
}

// ---------- The result ----------

function filterControl(counts) {
  const name = uid("r-show");
  const seg = h("div", { class: "seg r-seg", role: "radiogroup", "aria-label": "Show rows" });
  for (const k of CHANGES) {
    const input = h("input", { type: "radio", name, value: k, "data-fk": "seg-" + k, checked: k === rows.change ? true : null, disabled: answering() ? null : true });
    input.addEventListener("change", () => {
      setChange(k);
      announce(word(k) + ". " + ui.fc.textContent);
    });
    seg.append(h("label", null, input, word(k), h("span", { class: "r-segn" }, num(counts[k]))));
  }
  return seg;
}

function resultBox(result) {
  const counts = changeCounts(result);
  const sentence = h("p", { class: "r-sentence", tabindex: "-1" }, sentenceParts(result).map((p) => (p.strong ? h("strong", null, p.text) : p.text)));
  const fc = filterCount({ shown: 0, total: counts.all, on: false });
  fc.addEventListener("bap:clear-filter", () => {
    setChange("all");
    const all = ui.seg.querySelector('input[value="all"]');
    all.checked = true;
    all.focus();
  });
  const rowsHost = h("div", { class: "r-rows", role: "region", "aria-label": "Replay rows", tabindex: "0" });
  const hasDraft = hasDraftSide(result);
  const seg = hasDraft ? filterControl(counts) : null;
  const box = h(
    "div",
    { class: "r-result" },
    sentence,
    h(
      "div",
      { class: "r-cols" },
      h("section", { class: "r-col-steps", "aria-labelledby": "r-steps-h" }, h("h2", { id: "r-steps-h" }, "By step"), h("div", { class: "r-scroll", role: "region", "aria-label": "Totals by step", tabindex: "0" }, byStepTable(result))),
      h("section", { class: "r-col-rows", "aria-labelledby": "r-rows-h" }, h("h2", { id: "r-rows-h" }, "Messages"), h("div", { class: "r-filter" }, seg || "", hasDraft ? fc : ""), rowsHost),
    ),
  );
  return { box, sentence, fc, rowsHost, seg };
}

// ---------- The page ----------

function sourceLine(rec, result) {
  const src = sourceOf(rec, result);
  // The label is words, in the text face; the count and the times are data.
  const p = h("p", { class: "r-source" }, h("span", { class: "r-source-label" }, "Recording"), h("span", null, " \u00b7 " + plural(src.lines, "line")));
  // The span is the program's own (the status's or the result's), never worked out here: one time when both are the same moment.
  const span = sourceSpan(src);
  if (span && span.at) p.append(" \u00b7 at ", timeEl(span.at, { form: "full" }));
  else if (span) p.append(" \u00b7 from ", timeEl(span.from, { form: "full" }), " to ", timeEl(span.to, { form: "full" }));
  if (src.capped) p.append(h("span", { class: "r-capped" }, " \u00b7 " + CAPPED_WORDS));
  return p;
}

function runDisabledWhy(rec, js) {
  if (!answering()) return "The program is not answering.";
  if (runBusy) return "A replay is starting.";
  if (js.state === "running") return "A replay is running.";
  if (rec.traffic !== "ok") return "There is no recorded traffic to replay.";
  return "";
}

async function turnOnRecording() {
  if (turnOnBusy || !answering()) return;
  turnOnBusy = true;
  runError = "";
  render(true);
  let done = false;
  try {
    const answer = await api.draftOps(opRev(config), [turnOnOp()]);
    config = { ...config, draft: answer && answer.draft ? answer.draft : null };
    done = true;
    announce("Recording is turned on in the draft. It takes effect when the draft is applied.");
  } catch (err) {
    runError = turnOnError(err);
    if (err && err.code === "rev") {
      try {
        await refreshConfig();
      } catch {
        runError += " The draft could not be read again either.";
      }
    }
  } finally {
    turnOnBusy = false;
    render(true);
  }
  // The button that was pressed is gone after the redraw: focus its successor.
  const next = done ? ui.body.querySelector('a[href="/pipeline"]') : ui.body.querySelector("button.btn-primary");
  if (next) next.focus();
}

function drawNoTraffic(rec) {
  const waits = recordingWaitsForApply(config);
  const errEl = runError ? notice({ kind: "critical", text: runError }) : null;
  if (errEl) errEl.id = uid("r-err");
  let e;
  if (rec.traffic === "off" && waits) {
    e = empty({ title: "Recording is off", line: "Recording is turned on in the draft and takes effect when the draft is applied." });
    e.append(h("a", { class: "btn btn-primary", href: "/pipeline" }, "Open Pipeline"));
  } else if (rec.traffic === "off") {
    e = empty({ title: "Recording is off", line: "A replay reads recorded decoder lines, and nothing is recorded while recording is off.", action: "Turn on recording", primary: true });
    const b = e.querySelector("button");
    b.dataset.fk = "turnon";
    b.disabled = turnOnBusy || !answering();
    b.addEventListener("bap:action", turnOnRecording);
    // The reason it is off, or the refusal it just met: tied to the button, which is on again after a refusal.
    if (!answering()) b.setAttribute("aria-describedby", ui.offlineWhy.id);
    else if (errEl) b.setAttribute("aria-describedby", errEl.id);
  } else {
    const why = rec.paused ? "Recording is on but paused: " + rec.paused + "." : "Recording is on, and nothing has been recorded yet. Lines appear here as the program receives them.";
    e = empty({ title: "No recorded traffic yet", line: why, action: "Open Pipeline" });
    e.addEventListener("bap:action", () => globalThis.location.assign("/pipeline"));
  }
  ui.body.replaceChildren(...(errEl ? [errEl] : []), e);
}

function drawMain(rec, js, stale) {
  const result = replay && replay.result;
  const running = js.state === "running";
  const failed = js.state === "failed";
  const nothing = !result && js.state !== "running";
  const done = !!result && !stale.stale && !running && js.state !== "stopped" && !failed;
  // Run replay is the page's one primary action unless the result in view is current.
  const primary = !done && !running;
  const why = runDisabledWhy(rec, js);
  const whyEl = h("span", { id: uid("why"), class: "visually-hidden" }, why);
  // A refusal is tied to the button it came from, which is on again.
  const errEl = runError ? notice({ kind: "critical", text: runError }) : null;
  if (errEl) errEl.id = uid("r-err");
  const runBtn = h("button", { type: "button", class: "btn" + (primary ? " btn-primary" : ""), disabled: why ? true : null, "aria-busy": runBusy ? "true" : null, "aria-describedby": why ? whyEl.id : errEl ? errEl.id : null, "data-fk": "run", onclick: run }, icon("play"), "Run replay");
  const ran = h("p", { class: "caption r-ran" });
  if (result && !running) ran.append("Replayed ", timeEl(result.ranAt, { form: "full" }), ranSeconds(result.running && result.running.seconds));
  const controls = h("div", { class: "r-controls" }, runBtn, whyEl, ran);
  ui.runBtn = runBtn;

  const notes = [];
  const offNote = recordingOffNote(rec, recordingWaitsForApply(config), num);
  if (offNote) notes.push(h("p", { class: "r-note r-recoff" }, offNote));
  if (errEl) notes.push(errEl);
  if (failed) notes.push(notice({ kind: "critical", text: failedWords(js.job) + (result ? " The previous result is shown." : "") }));
  if (stopLate && js.state === "done" && js.job && js.job.id === stopLate) notes.push(h("p", { class: "r-note r-nostop" }, "The replay had already finished, so nothing was stopped. Its result is shown."));
  if (js.state === "stopped") notes.push(h("p", { class: "r-note" }, result ? "Stopped. The previous result is shown." : "Stopped before it finished, so there is no result yet."));
  if (!config || !config.draft) {
    notes.push(
      h("p", { class: "r-note caption" }, "There is no draft to compare. This replay shows what the running config does. ", h("a", { href: "/pipeline" }, "Change a step to start a draft")),
    );
  }
  if (stale.stale && result && !running) {
    notes.push(h("p", { class: "r-stale-line" }, h("strong", null, "Out of date."), " " + stale.words + " Run replay to update it."));
  }

  const host = h("div", { class: "r-resulthost" });
  ui.progress = null;
  ui.fc = null;
  let box = null;
  if (result) {
    box = resultBox(result);
    ui.fc = box.fc;
    ui.rowsHost = box.rowsHost;
    ui.seg = box.seg;
    ui.sentence = box.sentence;
  } else ui.rowsHost = null;
  const resultNode = box ? box.box : null;
  if (running) {
    ui.progress = progressBlock(js.job);
    host.append(ui.progress);
    if (resultNode) host.append(previousBox(resultNode));
  } else if (resultNode) {
    host.append(resultNode);
    if (stale.stale) host.classList.add("r-stale");
  } else if (nothing) {
    host.append(h("p", { class: "r-none" }, "Nothing has been replayed yet. Run replay reads " + plural(rec.lines, "recorded line") + (config && config.draft ? " through the running config and the draft." : " through the running config.")));
  }
  if (!answering() && resultNode) host.prepend(h("p", { class: "caption r-lastknown" }, "Last known"));
  ui.body.replaceChildren(sourceLine(rec, result), controls, ...notes, host);
  ui.table = null;
  if (box) {
    // The rows of the change in view: the address picks it for the first result, else the first that has any.
    const counts = changeCounts(result);
    let need = !rows.list.length && !rows.loading;
    if (rows.resultKey !== result.ranAt) {
      rows.resultKey = result.ranAt;
      rows.change = box.seg ? initialChange(askedShow, counts) : "all";
      askedShow = null;
      rows.list = [];
      rows.open = null;
      need = true;
    }
    if (box.seg) box.seg.querySelector('input[value="' + rows.change + '"]').checked = true;
    if (need) loadRows(false);
    else drawRows();
  }
}

/** Everything that decides what the page looks like, as one string: a change in it redraws the page. */
function signatureOf(js, rec, stale) {
  const result = replay && replay.result;
  return JSON.stringify([
    answering(), zone(), rec.traffic, rec.paused,
    // The count of recorded lines ticks while recording is on; it is drawn only where no result or progress is, so a
    // tick must not rebuild a page the person is working in.
    result || js.state === "running" ? null : rec.lines, js.state, js.job && js.job.id, js.job && js.job.error, js.previous, result && result.ranAt, stale.words, !!(config && config.draft), recordingWaitsForApply(config), turnOnBusy, runBusy, runError, stopLate, rec.enabled,
  ]);
}

function render(force) {
  if (!ui) build();
  const rec = recordingView(status());
  const js = jobState(replay);
  const stale = staleness(replay && replay.result, config);
  if (replay && replay.result) ranWith = stepsConfig(replay.result, config, ranWith);
  setZone(zone());
  root.classList.toggle("r-offline", !answering());
  const sig = signatureOf(js, rec, stale);
  if (!force && sig === signature) {
    // Only the count of a run that goes on moves.
    if (ui.progress && js.state === "running") ui.progress.update(js.job);
    return;
  }
  signature = sig;
  const hadFocus = ui.body.contains(document.activeElement) ? document.activeElement : null;
  const focusWas = hadFocus && hadFocus.dataset ? hadFocus.dataset.fk || null : null;
  ui.offlineWhy.textContent = answering() ? "" : "The program is not answering.";
  if (rec.traffic !== "ok" && !(replay && replay.result) && js.state !== "running") drawNoTraffic(rec);
  else drawMain(rec, js, stale);
  restoreFocus(focusWas, js);
}

/** Puts the focus back on the part that had it before a redraw, found by its stable key. */
function restoreFocus(key, js) {
  if (!key) return;
  const found = ui.body.querySelector('[data-fk="' + key + '"]');
  if (found && !found.disabled) {
    found.focus();
    return;
  }
  // Stop is gone when the run ended: the focus goes to Run replay.
  if (key === "stop" && js.state !== "running" && ui.runBtn && !ui.runBtn.disabled) ui.runBtn.focus();
}

function build() {
  const offlineWhy = h("span", { id: "r-offline-why", class: "visually-hidden" });
  const body = h("div", { class: "r-body" });
  root.removeAttribute("aria-busy");
  root.replaceChildren(body, offlineWhy);
  ui = { body, offlineWhy, progress: null, rowsHost: null, table: null, more: null, fc: null, seg: null, runBtn: null, sentence: null };
  body.addEventListener("bap:open-row", (e) => setOpen(e.detail.id));
}

// ---------- Actions ----------

async function run() {
  if (!answering() || runBusy) return;
  runBusy = true;
  runError = "";
  stopLate = null;
  // At once, so a second click cannot send a second request and the person sees the button is busy; the redraw
  // below replaces the button.
  if (ui && ui.runBtn) {
    ui.runBtn.disabled = true;
    ui.runBtn.setAttribute("aria-busy", "true");
  }
  try {
    const answer = await api.replayStart("all");
    replay = { ...(replay || {}), job: answer.replay };
    rows.list = [];
  } catch (err) {
    runError = startError(err);
    if (err && err.code === "no_recording") store.refreshStatus();
  } finally {
    runBusy = false;
  }
  render(true);
  if (ui.progress) {
    ui.progress.stop.focus();
    announce("Replay started.");
  } else if (ui.runBtn && !ui.runBtn.disabled) {
    // Refused: the focus is on the button that was pressed, which is on again, with the reason tied to it.
    ui.runBtn.focus();
  }
}

async function stopReplay() {
  // The job Stop is pressed for: a note that it came too late is about this job, and no other.
  const meant = replay && replay.job ? replay.job.id : null;
  stopLate = null;
  runError = "";
  try {
    await api.replayStop();
  } catch (err) {
    if (err && err.code === "not_running") stopLate = meant;
    else runError = err && err.message ? err.message : "The replay could not be stopped.";
  }
  try {
    await refreshReplay();
  } catch {
    // The progress block must not stay up with Stop on when nothing answered: say so and draw what is known, unless
    // the program already gave a more specific sentence.
    if (!runError) runError = STOP_UNSURE;
  }
  const js = jobState(replay);
  if (js.state === "stopped") announce("Replay stopped. The previous result is shown.");
  else if (js.state === "done") {
    // The replay ended by itself before Stop reached it (the program answered not running, or the stop lost the race):
    // the finished result is shown, and the page says nothing was stopped.
    stopLate = js.job ? js.job.id : meant;
    announce("The replay had already finished, so nothing was stopped.");
  }
  render(true);
  if (ui.runBtn && !ui.runBtn.disabled) ui.runBtn.focus();
}

// ---------- Loading ----------

async function refreshReplay() {
  const mine = ++replaySeq;
  const answer = await api.replay();
  if (mine === replaySeq) replay = answer;
}

// One read of the config at a time, so that a late answer is not the last word (as the Pipeline page reads it).
const readConfig = serialReads(() => api.config());
let drafts = 0; // how many drafts the page was told of: an answer that was on its way meanwhile may be older
async function refreshConfig() {
  config = await readPast(readConfig, () => drafts);
}

function drawLoading() {
  root.setAttribute("aria-busy", "true");
  root.replaceChildren(h("div", { class: "a-wait" }, skeletonText(2), skeletonRows(6)));
  ui = null;
}

async function load(retry) {
  const mine = ++gen;
  const slow = setTimeout(() => {
    if (!loaded) drawLoading();
  }, WAIT_MS);
  try {
    if (!labels) labels = await loadLabels().catch(() => null);
    const seq = ++replaySeq;
    const [c, r, sch] = await Promise.all([readPast(() => api.config(), () => drafts), api.replay(), schema ? Promise.resolve(schema) : api.schema().catch(() => null)]);
    if (mine !== gen) return;
    config = c;
    schema = sch;
    if (seq === replaySeq) replay = r;
    // Read again with nothing new to show (a tab that was hidden is shown): what the person has open stays as it is.
    const drawn = loaded && ui && !ui.body.querySelector(".r-reloaderr");
    loaded = true;
    clearTimeout(slow);
    render(!drawn);
  } catch (err) {
    clearTimeout(slow);
    if (mine !== gen || (err && err.status === 401)) return;
    if (loaded && ui) {
      // One notice, however often it fails: the one already there is replaced.
      const old = ui.body.querySelector(".r-reloaderr");
      if (old) old.remove();
      const again = notice({ kind: "critical", text: "The replay could not be read again." });
      again.classList.add("r-reloaderr");
      ui.body.prepend(again);
      announce("The replay could not be read again.");
      return;
    }
    const n = notice({ kind: "critical", text: err && err.message ? err.message : "The replay could not be read.", action: "Try again" });
    n.addEventListener("bap:action", () => load(true));
    root.removeAttribute("aria-busy");
    root.replaceChildren(n);
    ui = null;
    // A failed Try again leaves the focus on the new Try again, not on the body.
    if (retry) n.querySelector("button").focus();
  }
}

// ---------- Events ----------

async function onJob(job) {
  if (!job) return;
  const was = replay && replay.job;
  replay = { ...(replay || {}), job };
  if (job.state === "running") {
    render(false);
    return;
  }
  // The run ended: its result (or the one kept) is read again, with the rows.
  const finished = was && was.state === "running";
  try {
    await refreshReplay();
    // What the program says now settles an earlier "may have stopped".
    if (runError === STOP_UNSURE) runError = "";
  } catch {
    // The next status or resync reads it again.
  }
  render(true);
  if (finished && job.state === "done" && replay.result) {
    announce("Replay finished. " + sentenceParts(replay.result).map((p) => p.text).join(""));
    if (ui && ui.sentence) ui.sentence.focus();
  }
}

store.on("replay", (d) => {
  if (loaded) onJob(d && d.replay);
});
store.on("draft", (d) => {
  drafts++;
  if (!loaded || !d) return;
  config = { ...config, draft: d.draft || null };
  render(false);
});
store.on("apply", async (d) => {
  if (!loaded || !d || !d.apply || d.apply.state === "running") return;
  try {
    await Promise.all([refreshConfig(), refreshReplay()]);
  } catch {
    return;
  }
  render(false);
});
// "Fetch everything again": sent on every connection and when the program dropped updates for this page.
store.on("resync", () => load());
store.subscribe((state) => {
  if (!loaded || !state.status) return;
  // A run that another tab began, or one the page missed the end of.
  const job = state.status.replay;
  if (job && replay && (!replay.job || replay.job.id !== job.id || (replay.job.state === "running") !== (job.state === "running"))) {
    onJob(job);
    return;
  }
  if (ui) render(false);
});

setZone(zone());
load();
