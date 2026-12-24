// How one message is drawn: the aircraft, the first line of its text, its head, its text strip and its trace.
// It draws what model.js made (a record row), and puts every piece of radio text in through textContent.

import { fmtMs, tenths } from "../format.js";
import { differs, filteredAt, ofThisRun, positionOf, titleIn, uncheckedWords } from "../model.js";
import { h, icon, mk, num, plural, tableRoles, timeEl, timeHead, uid, vh } from "./core.js";

/** The tail and the flight, or "No tail". */
export function aircraft(m) {
  return h(
    "span",
    { class: "ui-aircraft" },
    m.tail ? h("span", { class: "ui-tail" }, m.tail) : h("span", { class: "ui-notail" }, "No tail"),
    m.flight ? h("span", { class: "ui-flight" }, m.flight) : null,
  );
}

/** The first line of the text, and how many more lines there are. */
export function firstLine(m) {
  if (!m.text) return h("span", { class: "ui-firstline" }, h("span", { class: "ui-notext" }, "No text"));
  const lines = m.text.split("\n");
  return h(
    "span",
    { class: "ui-firstline" },
    h("span", { class: "ui-firstline-text" }, lines[0]),
    lines.length > 1 ? h("span", { class: "caption" }, "+" + plural(lines.length - 1, "line")) : null,
  );
}

let tables = null; // the place of each step in the running and the draft list (model.stepTables)
/** The page says where the steps are, for "at step N" and the trace rows. */
export function setStepTables(t) {
  tables = t;
}
/** The step tables the marks are drawn from now. */
export const stepTablesNow = () => tables;

/**
 * The mark for a record's outcome. which is "running" or "draft"; o.at false leaves out "at step N" for a filtered
 * outcome (o.stepTitle shows the step's title after it where there is room: the detail panel; a table cell reads it out only). A filtered outcome names the step it was filtered at, and checks that were not made are said in brackets.
 * A message of an earlier run names none: the list of steps is another one now, and its trace says what filtered it.
 */
export function outcomeMark(m, which = "running", o = {}) {
  const out = which === "draft" ? (m.draft ? m.draft.outcome : null) : m.outcome;
  if (!out) return mk("notpreviewed");
  const el = mk(out.key);
  const pos = ofThisRun(tables, which, m.runId) ? filteredAt(out, which, tables) : 0;
  if (pos && o.at !== false) {
    el.classList.add("ui-mark-wrap");
    // The step's title, the one the Pipeline page gives it, is read out after the place and shown where there is room.
    const title = titleIn(tables, which, out.stepId);
    if (o.stepTitle) el.classList.add("ui-mark-titled");
    el.append(" ", h("span", { class: "ui-mark-at" }, h("span", { class: "ui-mark-step" }, "at step " + pos), title ? (o.stepTitle ? " \u00b7 " + title : vh(", " + title)) : null));
  }
  const words = uncheckedWords(out.unchecked);
  if (words) el.append(" ", h("span", { class: "ui-mark-unchecked" }, words));
  return el;
}

/** The "Newly sent" or "No longer sent" mark of a draft that changes this record's outcome. */
export function changeMark(m) {
  return m.change === "newly" || m.change === "nolonger" ? mk(m.change) : document.createDocumentFragment();
}

/** The direction in words, as it reads after "From". */
const direction = (m) => (m.from === "Ground station" ? "ground station" : "aircraft");

/** The head of the message panel: the aircraft as the heading, when it was received, and the facts. o.words is labels.json (for "Distance not known"). */
export function messageHead(m, o = {}) {
  const facts = [];
  if (m.label) facts.push(["Label ", h("span", { class: "ui-key" }, m.label), m.sublabel ? [" ", h("span", { class: "ui-key" }, m.sublabel)] : null]);
  if (m.from) facts.push("From " + direction(m));
  if (m.station) facts.push("Station " + m.station);
  if (m.link) facts.push(m.link);
  if (m.freq != null) facts.push(m.freq + " MHz");
  if (m.level != null) facts.push(tenths(m.level) + " dB");
  if (m.type) facts.push(m.type);
  if (m.operator) facts.push(m.operator);
  // No distance is not "no position": an aircraft with a position has none either until the step is told where the receiver is.
  if (m.dist != null) facts.push(tenths(m.dist) + " nm");
  else if (o.words && o.words.message) facts.push(o.words.message.distanceUnknown);
  return h(
    "header",
    { class: "ui-msghead" },
    h("h" + (o.level || 2), null, aircraft(m)),
    h("p", { class: "ui-facts-time" }, h("span", { class: "muted" }, "Received "), timeEl(m.at, { form: "full" })),
    h("p", { class: "caption ui-facts" }, facts.map((f) => h("span", { class: "ui-fact" }, f))),
  );
}

/** The lines the text strip shows before "Show all n lines". The one place; the stylesheet reads it from --strip-lines. */
export const STRIP_LINES = 8;

/** The text of a message without the blank lines at its end, which are not lines a person reads. */
export const stripText = (text) => (text || "").trimEnd();

/** The message text in a block, with "Show all n lines" when it is long. */
export function strip(m) {
  const text = stripText(m.text);
  const wrap = h("div", { class: "ui-strip" });
  if (!text) {
    wrap.append(h("p", { class: "ui-strip-empty" }, "No text"));
    return wrap;
  }
  const id = uid("strip");
  const pre = h("pre", { class: "strip", id });
  pre.textContent = text;
  pre.style.setProperty("--strip-lines", String(STRIP_LINES));
  wrap.append(pre);
  const n = text.split("\n").length;
  if (n > STRIP_LINES) {
    pre.setAttribute("data-clamped", "");
    const label = h("span", null, "Show all " + num(n) + " lines");
    const b = h("button", { type: "button", class: "btn btn-quiet", "aria-expanded": "false", "aria-controls": id }, icon("chev-down"), label);
    b.addEventListener("click", () => {
      const open = b.getAttribute("aria-expanded") !== "true";
      b.setAttribute("aria-expanded", String(open));
      pre.toggleAttribute("data-clamped", !open);
      label.textContent = open ? "Show fewer lines" : "Show all " + num(n) + " lines";
    });
    wrap.append(b);
  }
  return wrap;
}

/** The send tries of a send row: number, time, reply and how long it took. */
function triesTable(r) {
  const head = ["Try", null, "Reply", "Took"];
  const reply = (a) => {
    if (a.ok) return a.status != null ? String(a.status) : "Sent";
    const what = [a.status != null ? String(a.status) : "", a.error].filter(Boolean).join(" · ");
    // With a cause: the sentence is the main text and the program's line is muted detail under it.
    if (a.cause) return h("span", null, icon("alert"), a.cause, what ? h("span", { class: "ui-trace-detail ui-try-line" }, what) : null);
    return h("span", null, icon("alert"), what || "No reply");
  };
  const t = h(
    "table",
    { class: "table ui-stack ui-tries" },
    h("caption", { class: "visually-hidden" }, "Send tries, " + r.title),
    h(
      "thead",
      null,
      h(
        "tr",
        null,
        head.map((c, i) => h("th", { scope: "col", class: i === 1 ? "ui-col-time" : i === 3 ? "num" : i === 0 ? "num ui-col-try" : null }, c || timeHead())),
      ),
    ),
    h(
      "tbody",
      null,
      r.tries.map((a, i) =>
        h(
          "tr",
          null,
          h("td", { "data-label": "Try", class: "num ui-col-try" }, String(i + 1)),
          h("td", { "data-label": "Time", class: "ui-col-time" }, timeEl(a.at, { form: "cell" })),
          h("td", { "data-label": "Reply", class: a.ok ? null : "ui-fail" }, reply(a)),
          h("td", { "data-label": "Took", class: "num" }, fmtMs(a.ms)),
        ),
      ),
    ),
  );
  return tableRoles(t);
}

/** A link from an annotator: only web addresses become links. */
function linkEl(url) {
  let host = "";
  try {
    const u = new URL(url);
    if (u.protocol !== "http:" && u.protocol !== "https:") return null;
    host = u.host;
  } catch {
    return null;
  }
  return h("a", { href: url, target: "_blank", rel: "noopener noreferrer", class: "ui-trace-link" }, icon("external"), "Open on " + host, vh(" (opens in a new tab)"));
}

/** The "Annotate" result: "Added 3 fields", otherwise the plain mark. */
function resultMark(r) {
  if (r.markKey === "added") return mk("added", "Added " + plural(r.fields.length, "field"));
  return mk(r.markKey);
}

/**
 * The trace of a message: one list item per row (per block of each step). rows come from model.js. which is
 * "running" or "draft"; run is the run that made them (a record's runId).
 */
export function trace(rows, o = {}) {
  // The rows of an earlier run belong to a list of steps that is gone: they keep the names the program gave, and lead nowhere.
  const here = ofThisRun(tables, o.which, o.run);
  const ol = h("ol", { class: "ui-trace", "data-which": o.which === "draft" ? "draft" : "running" });
  for (const r of rows) {
    const pos = here ? positionOf(tables, o.which, r.stepId) : 0;
    // The step's name is what the Pipeline page calls it; a row whose step is no longer in the config keeps the program's.
    const nameEl = here
      ? h("a", { class: "ui-trace-name", href: "/pipeline?step=" + encodeURIComponent(r.stepId), "data-step": r.stepId }, titleIn(tables, o.which, r.stepId, r.title))
      : h("span", { class: "ui-trace-name" }, r.title);
    const body = h("div", { class: "ui-trace-body" });
    if (r.result !== "notreached") {
      if (r.kind === "filter") {
        if (r.label || r.reason) {
          body.append(h("p", { class: "ui-trace-detail" }, r.label ? [h("span", { class: "ui-trace-cond" }, r.label), r.reason ? " · " : null] : null, r.reason));
        }
        for (const note of r.notes) body.append(h("p", { class: "ui-trace-detail" }, note));
      } else if (r.kind === "annotate") {
        if (r.result === "failed") {
          body.append(h("p", { class: "ui-trace-detail" }, r.reason || "The lookup failed."));
        } else if (r.reason) {
          body.append(h("p", { class: "ui-trace-detail" }, r.reason));
        }
        if (r.result === "added" && r.fields.length) {
          body.append(
            h(
              "details",
              { class: "ui-trace-fields" },
              h("summary", null, "Show fields"),
              h("dl", { class: "ui-fields" }, r.fields.map(([k, v]) => [h("dt", null, k), h("dd", null, String(v))])),
            ),
          );
        }
        const links = r.links.map(linkEl).filter(Boolean);
        if (links.length) body.append(h("ul", { class: "ui-trace-links" }, links.map((a) => h("li", null, a))));
      } else if (r.kind === "send") {
        if (r.tries.length) body.append(triesTable(r));
      }
    }
    ol.append(
      h(
        "li",
        { "data-step": r.stepId, "data-result": r.result },
        h("span", { class: "ui-trace-pos" }, pos ? [vh("Step "), String(pos)] : null),
        h("div", { class: "ui-trace-head" }, nameEl, resultMark(r)),
        h("span", { class: "ui-trace-ms" }, fmtMs(r.ms)),
        body.childNodes.length ? body : null,
      ),
    );
  }
  return ol;
}

/**
 * The trace of one message. With a draft whose outcome differs, both traces, Running first: side by side from
 * 1100 px, and on a phone the running trace with the draft one behind "Show draft trace".
 */
export function traces(m, o = {}) {
  const both = !!o.draft && differs(m);
  const head = (title, which, cls) =>
    h(
      "div",
      { class: "a-tracehead" + (cls ? " " + cls : "") },
      h("h3", null, title),
      outcomeMark(m, which, { stepTitle: true }),
      which === "draft" ? changeMark(m) : null,
      which === "running" && m.tookMs != null ? h("span", { class: "caption" }, "Took " + fmtMs(m.tookMs)) : null,
    );
  const list = (which, rows, cls) => {
    const t = trace(rows, { which, run: m.runId });
    t.setAttribute("role", "list");
    if (cls) t.classList.add(cls);
    return t;
  };
  if (!both) return h("div", { class: "a-traces" }, head("Trace", "running"), list("running", m.rows));
  return h(
    "div",
    { class: "a-traces" },
    h(
      "div",
      { class: "ui-desktop-only a-traces-both" },
      head("Running trace", "running", "a-col-run"),
      list("running", m.rows, "a-col-run"),
      head("Draft trace", "draft", "a-col-draft"),
      list("draft", m.draft.rows, "a-col-draft"),
    ),
    h(
      "div",
      { class: "ui-phone-only a-traces-phone" },
      head("Running trace", "running"),
      list("running", m.rows),
      h(
        "details",
        { class: "a-other" },
        h("summary", null, h("span", { class: "a-other-label" }, "Show draft trace"), outcomeMark(m, "draft", { stepTitle: true }), changeMark(m)),
        head("Draft trace", "draft"),
        list("draft", m.draft.rows),
      ),
    ),
  );
}
