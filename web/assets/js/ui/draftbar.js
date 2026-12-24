// The draft bar, Review changes and the confirmation to discard, and the controller that runs them. The bar is drawn by
// the shell on every page: docked at the foot of the page from 768 px, and as the draft row of the phone bar under it.
// What state it is in is draftmodel.js; this file draws that state and sends what the person asks for to the API.
//
// No HTML sinks: text goes in through textContent or append(string). Every sentence is in labels.json under "draftbar".

import { ApiError, api as realApi } from "../api.js";
import { barState, changeRows, checkVerdict, newerJob, stageLine } from "../draftmodel.js";
import { plural } from "../format.js";
import { createPress } from "../press.js";
import { fill, loadLabels as realLoadLabels } from "../store.js";
import { announce, h, icon, isPhone, setZone, timeEl, uid, vh } from "./core.js";

// ---------- The words ----------

const words = (labels) => (labels && labels.draftbar) || {};
const say = (labels, key, values) => fill(words(labels)[key] || "", values || {});
const dialogWords = (labels) => words(labels).dialog || {};

// ---------- The bar ----------

/**
 * One draft bar. form is "desktop" or "phone". bar.update(model, ctx) draws a state of draftmodel.js; ctx is
 * { labels, on: { review, apply, anyway, restore, reload, discard, cancel, retry, focusProblem } }.
 */
export function draftBar(form) {
  // Only one of the two forms is shown at a width (the other is display: none), so the landmark is not exposed twice.
  const bar = h("section", { class: "ui-draftbar", "data-form": form, tabindex: "-1" });
  const body = h("div", { class: "ui-draftbar-body" });
  bar.append(body);
  bar.hidden = true;

  bar.update = (model, ctx) => {
    const { labels, on } = ctx;
    const w = words(labels);
    const off = model.off || {};
    const live = !model.offline; // nothing may look live while the program does not answer
    const mark = (name) => (live ? icon(name) : null);
    const whyId = uid("why");
    const why = (key) => (key ? (w.off || {})[key] || "" : "");
    // A button that is off points at the reason line, once there is one: it is set after the state is drawn, so an id
    // that no element has is never given.
    const described = [];
    const btn = (cls, text, onclick, o = {}) => {
      const b = h("button", { type: "button", class: "btn" + (cls ? " " + cls : ""), onclick, disabled: o.off ? true : null, "aria-busy": o.busy ? "true" : null }, text);
      if (o.off && o.describe) described.push(b);
      return b;
    };
    // The reason a button is off: kept so the phone row, which draws only its two sides, can show it too.
    let reasonEl = null;
    const reasonLine = (key) => {
      reasonEl = key ? h("p", { class: "caption ui-draftbar-why", id: whyId }, why(key)) : null;
      return reasonEl;
    };
    // Lines under the row on a phone: a note from the job, the file's difference.
    let noteEl = null;
    let diffEl = null;
    const savedAt = () =>
      model.draft ? h("span", { class: "caption ui-draftbar-file" }, h("span", { class: "ui-key" }, model.draftFile), w.written, timeEl(model.draft.savedAt, { form: "full" })) : null;
    const countText = () => fill(w.count, { changes: plural(model.changes, "change") });
    const applyButton = (text, primary) => btn(primary ? "btn-primary" : "", text, () => on.apply(model), { off: !!off.apply, describe: true });

    bar.setAttribute("aria-label", w.barLabel || "");
    bar.dataset.state = model.state;
    bar.setAttribute("aria-busy", model.state === "applying" ? "true" : "false");
    bar.hidden = false;
    const parts = [];
    let left = null;
    let right = [];

    const status = (text, o = {}) => h("p", { class: "ui-draftbar-status" + (o.bad ? " ui-bad" : ""), role: o.alert ? "alert" : null }, o.icon ? mark(o.icon) : null, text);
    // The program's lines under a headline: the check's lines as they are (a code block), or sentences of a failed job as
    // paragraphs ("... Nothing was changed.").
    const panel = (text, lines, sentences) =>
      h(
        "div",
        { class: "ui-draftbar-fail", role: "alert" },
        h("p", { class: "ui-bad" }, icon("alert"), text),
        lines && lines.length ? (sentences ? linesBox(lines, labels) : h("pre", { class: "code ui-checklines", tabindex: "0" }, lines.join("\n"))) : null,
      );
    const reviewButton = (primary) => btn("ui-review-btn" + (primary ? " btn-primary" : ""), w.review, () => on.review(model), { off: !!off.review });
    const problemsEl = () => problemList(model.problems, labels, on.focusProblem);
    const retryWords = { apply: w.applyAnyway, restore: w.restoreAnyway, reload: w.reloadAnyway };
    const since = (at, text) => status([text, at ? timeEl(at, { form: "full" }) : ""], { icon: "check" });

    switch (model.state) {
      case "nodraft": {
        const started = model.runStartedAt;
        const line = started ? status([w.running, timeEl(started, { form: "full" })]) : null;
        if (!line && !model.failure && !model.other) bar.hidden = true;
        parts.push(line);
        left = line;
        break;
      }
      case "draft":
      case "problem":
      case "checkfailed": {
        const summary = h("div", { class: "ui-draftbar-summary" }, h("span", { class: "ui-draftbar-count" }, countText()), savedAt(), reviewButton(false));
        const problems = problemsEl();
        // Problems and a failed check say their own reason beside the button; the others are said under it.
        const reason = off.apply === "problems" || off.apply === "check" ? "" : off.apply;
        const apply = applyButton(w.apply, model.state === "draft");
        parts.push(summary, h("div", { class: "ui-draftbar-actions" }, problems, apply), reasonLine(reason));
        if (model.state === "checkfailed") parts.push(panel(model.applyTried ? w.checkfailed : w.checkfailedLive, model.lines));
        left = problems || h("button", { type: "button", class: "btn btn-quiet ui-draftbar-open", onclick: () => on.review(model) }, model.state === "checkfailed" ? h("span", { class: "ui-bad" }, icon("alert"), w.checkFailedShort) : countText());
        right = [apply];
        break;
      }
      case "commentsonly": {
        const summary = h("div", { class: "ui-draftbar-summary" }, h("span", { class: "ui-draftbar-count" }, w.commentsOnly), savedAt());
        const discard = btn("", w.discard, () => on.discard(model), { off: !!off.discard });
        right = [discard, applyButton(w.apply, true)];
        parts.push(summary, h("div", { class: "ui-draftbar-actions" }, right), reasonLine(off.apply));
        left = h("p", { class: "ui-draftbar-status" }, w.commentsOnly);
        break;
      }
      case "draftunparsed": {
        const discard = btn("", w.discard, () => on.discard(model), { off: !!off.discard });
        right = [discard];
        parts.push(h("div", { class: "ui-draftbar-summary" }, h("span", { class: "ui-draftbar-count" }, w.draftWord), savedAt()), h("div", { class: "ui-draftbar-actions" }, right), panel(w.unparsed, model.lines));
        left = h("p", { class: "ui-draftbar-status ui-bad" }, icon("alert"), w.unparsedShort);
        break;
      }
      case "unusable": {
        const discard = btn("btn-primary", w.discard, () => on.discard(model), { off: !!off.discard });
        right = [discard];
        left = status(w.unusable, { icon: "alert", bad: true, alert: true });
        parts.push(left, h("div", { class: "ui-draftbar-actions" }, right), reasonLine(off.discard));
        break;
      }
      case "waiting": {
        const text = model.count === 1 ? w.waitingOne : fill(w.waitingMany, { n: model.count });
        const go = btn("btn-primary", retryWords[model.retry] || w.applyAnyway, () => on.anyway(model), { off: !!off[model.retry || "apply"], describe: true });
        right = [btn("", w.cancel, () => on.cancel(model)), go];
        left = status(text, { icon: "alert", alert: true });
        parts.push(left, h("div", { class: "ui-draftbar-actions" }, right), reasonLine(off[model.retry || "apply"]));
        break;
      }
      case "filechanged": {
        const file = model.file || "config.yaml";
        const load = btn("btn-primary", w.loadFile, () => on.reload(model), { off: !!off.reload, describe: true });
        right = [load];
        if (model.draft) right.push(btn("", w.applyAnyway, () => on.anyway(model), { off: !!off.apply, describe: true }));
        if (model.refused) right.unshift(btn("", w.cancel, () => on.cancel(model)));
        left = status(fill(w.filechanged, { file }), { icon: "alert", alert: true });
        parts.push(left, h("p", { class: "caption" }, w.filechangedLoad), h("div", { class: "ui-draftbar-actions" }, right), reasonLine(off.reload || off.apply));
        if (model.diff && model.diff.length) {
          diffEl = h("details", { class: "ui-diff" }, h("summary", null, w.diff), h("pre", { class: "code ui-checklines", tabindex: "0" }, model.diff.join("\n")));
          parts.push(diffEl);
        }
        break;
      }
      case "revconflict": {
        right = [btn("btn-primary", w.review, () => on.review(model), { off: !!off.review }), btn("", w.applyAgain, () => on.apply(model), { off: !!off.apply, describe: true }), btn("", w.cancel, () => on.cancel(model))];
        left = status(w.revconflict, { icon: "alert", alert: true });
        parts.push(left, h("div", { class: "ui-draftbar-actions" }, right), reasonLine(off.apply));
        break;
      }
      case "busy": {
        const replay = model.replayRunning;
        right = [btn("", w.cancel, () => on.cancel(model))];
        right.push(replay ? h("a", { class: "btn btn-primary", href: "/replay" }, w.openReplay) : btn("btn-primary", w.tryAgain, () => on.retry(model)));
        left = status(replay ? w.busyReplay : w.busyJob, { icon: "alert", alert: true });
        parts.push(left, h("div", { class: "ui-draftbar-actions" }, right));
        break;
      }
      case "applying": {
        const kind = model.job ? model.job.kind : "apply";
        const jobWords = { apply: w.jobApply, restore: w.jobRestore, reload: w.jobReload }[kind] || w.jobApply;
        const stageText = stageLine(model, (key, v) => fill(w[key], v));
        const stageEl = h("p", { class: "ui-draftbar-status", "aria-live": "polite" }, stageText);
        const go = btn("ui-apply", kind === "restore" ? w.restoring : w.applying, () => {}, { off: true, busy: true });
        left = stageEl;
        right = [go];
        if (kind === "apply") parts.push(h("div", { class: "ui-draftbar-summary" }, h("span", { class: "ui-draftbar-count" }, fill(w.count, { changes: plural(model.job.changes || model.changes, "change") })), savedAt(), reviewButton(false)));
        parts.push(h("div", { class: "ui-draftbar-actions" }, h("span", { class: "caption" }, jobWords), go), stageEl);
        break;
      }
      case "applied": {
        const kind = model.job ? model.job.kind : "apply";
        const text = kind === "restore" ? w.restored : kind === "reload" ? fill(w.reloaded, { file: model.file || "config.yaml" }) : fill(w.applied, { changes: plural(model.job ? model.job.changes : 0, "change") });
        left = since(model.at, text);
        const restore = kind === "apply" && model.canRestore ? btn("", w.restore, () => on.restore(model), { off: !!off.restore, describe: true }) : null;
        right = restore ? [restore] : [];
        // What the program said when it finished: how many waiting sends the restart dropped.
        noteEl = model.lines && model.lines.length ? h("p", { class: "caption ui-draftbar-note" }, model.lines.join(" ")) : null;
        parts.push(left, restore ? h("div", { class: "ui-draftbar-actions" }, restore) : null, noteEl, reasonLine(restore ? off.restore : ""));
        break;
      }
      case "applyfailed": {
        right = [btn("btn-primary", w.applyAgain, () => on.apply(model), { off: !!off.apply, describe: true })];
        left = h("p", { class: "ui-draftbar-status ui-bad" }, icon("alert"), w.applyfailed);
        parts.push(h("div", { class: "ui-draftbar-summary" }, h("span", { class: "ui-draftbar-count" }, countText()), savedAt(), reviewButton(false)), h("div", { class: "ui-draftbar-actions" }, right), panel(w.applyfailed, model.lines, true), reasonLine(off.apply));
        break;
      }
      case "norestart": {
        const text = model.job && (model.job.state === "failed" || model.job.state === "running") ? w.norestart : w.notstarted;
        left = h("p", { class: "ui-draftbar-status ui-bad", role: "alert" }, icon("alert"), text);
        const restore = model.canRestore ? btn("btn-primary", w.restore, () => on.restore(model), { off: !!off.restore, describe: true }) : null;
        const load = btn(restore ? "" : "btn-primary", w.loadFile, () => on.reload(model), { off: !!off.reload, describe: true });
        right = [restore, load].filter(Boolean);
        parts.push(left, h("div", { class: "ui-draftbar-actions" }, right), reasonLine(off.restore || off.reload));
        if (model.lines && model.lines.length) {
          noteEl = linesBox(model.lines, labels);
          parts.push(noteEl);
        }
        break;
      }
      case "readonly": {
        const text = model.reason ? fill(w.readonly, { reason: model.reason }) : w.readonlyShort;
        left = h("p", { class: "ui-draftbar-status" }, icon("lock"), form === "phone" ? w.readonlyShort : text);
        parts.push(left);
        break;
      }
      default:
        bar.hidden = true;
    }

    if (reasonEl) for (const b of described) b.setAttribute("aria-describedby", whyId);

    // A Restore or a load of the file that ended, beside the draft it left as it was.
    const other = model.other;
    const otherName = other && { file: model.file || "config.yaml" };
    const otherEl = !other
      ? null
      : other.done
        ? h("p", { class: "caption ui-draftbar-note" }, fill(other.kind === "restore" ? w.restored : w.reloaded, otherName), timeEl(other.at, { form: "full" }), other.lines.length ? ". " + other.lines.join(" ") : null)
        : panel(fill(other.kind === "restore" ? w.notRestored : w.notReloaded, otherName), other.lines, other.sentences);
    if (otherEl) parts.push(otherEl);

    // A refusal no state owns (a 400, 413, 422 or 500, a read-only answer): visible words, beside the announcement.
    const failureEl = model.failure
      ? h("div", { class: "ui-draftbar-fail", role: "alert" }, h("p", { class: "ui-bad" }, icon("alert"), model.failure), h("div", { class: "ui-draftbar-actions" }, btn("btn-quiet", w.dismiss, () => on.cancel(model))))
      : null;
    if (failureEl) parts.push(failureEl);
    if (form === "phone") {
      if (bar.hidden) {
        body.replaceChildren();
        return;
      }
      // The program's lines of a failure sit under the row, as they do on a desktop.
      if (!noteEl && model.lines && model.lines.length && ["applyfailed", "checkfailed", "draftunparsed"].includes(model.state)) {
        noteEl = linesBox(model.lines, labels);
      }
      const row = left || right.length ? h("div", { class: "ui-draftbar-row" }, left, h("div", { class: "ui-draftbar-actions" }, right)) : null;
      body.replaceChildren(...[row, reasonEl, noteEl, diffEl, otherEl, failureEl].filter(Boolean));
      return;
    }
    body.replaceChildren(...parts.filter(Boolean));
  };
  return bar;
}

/** The program's sentences of a failed job: a box that scrolls past a height (the style caps it) and can be reached by keyboard. */
const linesBox = (lines, labels) => h("div", { class: "ui-draftbar-lines", role: "group", tabindex: "0", "aria-label": words(labels).programLines || null }, lines.map((l) => h("p", null, l)));

/** The problems the page holds: one is a link to its field, several a list, as the mockup has them. */
const problemText = (p, labels) => (p.pos ? fill(words(labels).problemLine, { pos: p.pos, label: p.label }) : p.label) + (p.text ? ": " + p.text : "");

function problemList(problems, labels, onFocus) {
  if (!problems || !problems.length) return null;
  const text = (p) => problemText(p, labels);
  const link = (p, cls) =>
    h("a", { class: cls, href: "#", onclick: (e) => {
      e.preventDefault();
      onFocus(p);
    } }, text(p));
  if (problems.length === 1) return h("a", { class: "ui-problem ui-problem-link", href: "#", onclick: (e) => {
    e.preventDefault();
    onFocus(problems[0]);
  } }, icon("alert"), fill(words(labels).problems, { n: 1 }) + ": " + text(problems[0]));
  return h(
    "details",
    { class: "ui-problems" },
    h("summary", { class: "ui-problem" }, icon("alert"), plural(problems.length, "problem")),
    h("ul", { class: "overlay" }, problems.map((p) => h("li", null, link(p, "")))),
  );
}

// ---------- Review changes ----------

/** The dialog. Every change has its label, the running and the draft value side by side, and Revert. */
export function reviewDialog(model, groups, ctx) {
  const { labels, on } = ctx;
  const w = words(labels);
  const d = dialogWords(labels);
  const tid = uid("dlg");
  const dlg = h("dialog", { class: "overlay ui-dialog ui-review", "aria-labelledby": tid });
  const why = (key) => (key ? (w.off || {})[key] || "" : "");
  const body = h("div", { class: "ui-review-body" });

  // The check's verdict and the program's own lines come first: they decide whether the list below can be applied.
  if (model.check) {
    const v = checkVerdict(model.check, labels);
    body.append(h("h3", { class: v.ok ? null : "ui-bad" }, v.ok ? null : icon("alert"), v.text), v.lines.length ? h("pre", { class: "code ui-checklines" }, v.lines.join("\n")) : null);
  }
  if (model.problems && model.problems.length) {
    body.append(
      h("h3", null, plural(model.problems.length, "problem")),
      h("ul", { class: "ui-review-problems" }, model.problems.map((p) => h("li", { class: "ui-problem" }, icon("alert"), problemText(p, labels)))),
    );
  }
  for (const g of groups) {
    body.append(
      h("h3", null, g.heading),
      h(
        "ul",
        { class: "ui-change-list" },
        g.rows.map((r) => {
          const rowId = uid("chg");
          return h(
            "li",
            null,
            h(
              "div",
              { id: rowId },
              h("span", { class: "ui-change-label" }, r.label),
              h("span", { class: "ui-change-vals" }, h("span", { class: "muted" }, d.running), r.running, " ", h("span", { "aria-hidden": "true" }, d.arrow), vh(", "), " ", h("span", { class: "muted" }, d.draft), h("strong", null, r.draft)),
            ),
            h("button", { type: "button", class: "btn btn-quiet", disabled: model.off.revert ? true : null, "aria-describedby": rowId, title: why(model.off.revert) || null, onclick: () => on.revert(r) }, icon("undo"), w.revert),
          );
        }),
      ),
    );
  }
  if (!groups.length) body.append(h("p", { class: "muted" }, model.state === "commentsonly" ? d.onlyComments : d.noChanges));

  const applyOff = !!model.off.apply;
  dlg.append(
    h("div", { class: "ui-review-head" }, h("h2", { id: tid, tabindex: "-1" }, d.title), h("p", { class: "caption" }, h("span", { class: "ui-key" }, model.draftFile), d.written, model.draft ? timeEl(model.draft.savedAt, { form: "full" }) : "")),
    body,
    h(
      "div",
      { class: "ui-dialog-foot" },
      applyOff ? h("p", { class: "caption" }, why(model.off.apply)) : null,
      h(
        "div",
        { class: "ui-dialog-actions" },
        h("button", { type: "button", class: "btn", disabled: model.off.discard ? true : null, onclick: () => on.discard(model) }, w.discard),
        h("span", { class: "ui-toolbar-gap" }),
        h("button", { type: "button", class: "btn", onclick: () => dlg.close() }, w.close),
        h("button", { type: "button", class: "btn btn-primary", disabled: applyOff ? true : null, onclick: () => {
          dlg.close();
          on.apply(model);
        } }, w.apply),
      ),
    ),
  );
  return dlg;
}

/** "Discard draft?" with the way back first. unusable: the draft file cannot be read, so its changes are not counted. */
export function confirmDiscard(model, labels, done) {
  const w = words(labels);
  const d = dialogWords(labels);
  const tid = uid("dlg");
  const dlg = h("dialog", { class: "overlay ui-dialog", "aria-labelledby": tid });
  const text = model.state === "unusable" ? fill(d.discardUnusable, { file: model.draftFile || "config.draft.yaml" }) : fill(d.discardText, { changes: plural(model.changes, "change"), file: model.draftFile });
  const finish = (yes) => () => {
    dlg.close(yes ? "discard" : "keep");
  };
  dlg.append(
    h("h2", { id: tid }, d.discardTitle),
    h("p", null, text),
    h("div", { class: "ui-dialog-actions" }, h("button", { type: "button", class: "btn", onclick: finish(false) }, w.keep), h("button", { type: "button", class: "btn btn-danger", onclick: finish(true) }, w.discard)),
  );
  dlg.addEventListener("close", () => {
    const yes = dlg.returnValue === "discard";
    dlg.remove();
    done(yes);
  });
  return dlg;
}

// ---------- The controller ----------

/**
 * Draws the draft bar into its two mounts and keeps it right. deps: { store, docked, phone, press } and, for tests,
 * { api, loadLabels }. Returns what a page needs:
 *   attach({ settle, ops, problems, focus, reload })  a page that edits the draft hands over how it saves what is typed
 *                                             (settle() answers false when something could not be saved), how it writes
 *                                             (ops(ops, stepId) answers whether they went through), what is typed and not in
 *                                             the draft, how to focus a field, and how to read everything again after a job
 *                                             (reload(own): own is true for a job this tab started); it then owns the config and pushes it with setConfig
 *   setConfig(cfg), setDraft(draft), refresh()
 */
export function mountDraftBar(deps) {
  const { store, docked, phone } = deps;
  const api = deps.api || realApi;
  const loadLabels = deps.loadLabels || realLoadLabels;
  const press = deps.press || createPress();
  const desktop = draftBar("desktop");
  desktop.classList.add("a-draftbar");
  desktop.setAttribute("data-docked", "");
  const mobile = draftBar("phone");
  docked.append(desktop);
  phone.append(mobile);

  let labels = null;
  let schema = null;
  let cfg = null;
  let job = null; // the newest job this page has seen: the POST answer, an apply event or the status's
  let refusal = null;
  let owner = null; // the page that edits the draft, when there is one
  let submitting = null; // the stand-in job while its request is in flight: it is drawn, so it is set only once the request goes out
  let dialog = null;
  let dialogRev = ""; // the rev of the draft Review shows
  let writing = false; // Revert or Discard is under way: Review is drawn again when it is done
  let watched = ""; // the id of the job that was seen running: its end is said
  let reviewOpener = null; // what had focus when Review opened, so focus goes back there
  let lastKey = "";
  let lastState = "";
  let timer = null;
  let newest = 0; // the number of the newest request for the config, and whether it failed
  let newestFailed = false;
  let late = null; // { n, cfg }: an answer that came after a newer request was sent, kept until that one answers or fails
  let cfgFrom = 0; // the number of the request whose answer the bar holds: an answer to an older one never replaces it
  let cfgSeq = 0; // moves on with every answer the page gives and every request for the config, so a slow answer is dropped
  let started = false;
  let gone = false; // destroy() was called: nothing draws, sends or ticks any more
  /** The number of a job and its start: a program that was started again counts its jobs from 1. */
  const nameOf = (j) => j.id + " " + j.startedAt;
  const ownJobs = new Set(); // names of the jobs this tab started
  let inflight = false; // from the click of Apply, Restore or Reload until its request is answered and dealt with
  let posting = false; // the request is sent and not answered yet: whose job an event is about is not known until it is
  const ended = []; // names of the jobs that ended meanwhile
  /** Tells the page a job ended, and whether it was this tab's: only a job that the program gave this tab is. */
  const tellReload = (names) => {
    if (names.length && owner && owner.reload) owner.reload(names.every((n) => ownJobs.has(n)));
  };
  const undo = []; // what destroy() lets go of

  // A refusal that no state of the bar owns: visible words in the bar, and the announcement as a second channel.
  const failed = (kind, text) => {
    refusal = { kind, code: "failed", text };
    announce(text);
  };

  // The docked bar keeps --ui-bottom-h equal to its height from 768 px, so a focused control is never under it.
  if (globalThis.ResizeObserver) {
    const wide = globalThis.matchMedia("(min-width: 768px)");
    const measure = () => {
      if (!desktop.isConnected || !wide.matches) return;
      document.documentElement.style.setProperty("--ui-bottom-h", (desktop.hidden ? 0 : desktop.offsetHeight) + "px");
    };
    const watcher = new globalThis.ResizeObserver(measure);
    watcher.observe(desktop);
    wide.addEventListener("change", measure);
    undo.push(() => {
      watcher.disconnect();
      wide.removeEventListener("change", measure);
    });
  }

  const problems = () => (owner && owner.problems ? owner.problems() : []);
  const PRESSED = "j0"; // the id of the stand-in job between the click and the program's answer
  const draftRev = () => (cfg && cfg.draft ? cfg.draft.rev : "");
  const standIn = (kind) => {
    const names = ["Checking draft", "Keeping previous", "Replacing config", "Restarting"];
    const now = new Date(store.getState().now()).toISOString();
    return { id: PRESSED, kind, stage: 1, stages: names, startedAt: now, stageStartedAt: now, state: "running", lines: [], changes: cfg && cfg.draft ? cfg.draft.changes.length : 0 };
  };
  const model = () => barState({ state: store.getState(), config: cfg, job: newerJob(job, submitting), problems: problems(), refusal });
  const runStartedAt = () => {
    const s = store.getState().status;
    return s && s.run && s.run.startedAt ? s.run.startedAt : s ? s.hostStartedAt : null;
  };

  // ---- Drawing ----

  // Not under a pressed pointer: the write that leaving a box makes is often answered before the click on Apply lands.
  const render = () => press.whenIdle(paint, "bar");
  function paint() {
    if (gone) return;
    const state = store.getState();
    if (!labels || (!state.status && !cfg)) return;
    if (dialog && dialog.open && !writing && dialogRev !== draftRev()) reviewNewDraft();
    if (state.status && state.status.timezone) setZone(state.status.timezone);
    const m = model();
    m.runStartedAt = runStartedAt();
    const key = JSON.stringify([m.state, m.changes, m.draft && [m.draft.rev, m.draft.savedAt], m.job && [m.job.id, m.job.state, m.job.stage], m.stage === 4 ? m.seconds : 0, m.failure, m.off, m.problems, m.reason, m.count, m.diff, m.lines, m.offline, m.canRestore, m.runStartedAt, m.at, m.retry, m.replayRunning, m.file, m.other]);
    syncTimer(m);
    if (key === lastKey) return;
    lastKey = key;
    const inBar = desktop.contains(document.activeElement) || mobile.contains(document.activeElement);
    const ctx = { labels, on };
    desktop.update(m, ctx);
    mobile.update(m, ctx);
    if (inBar && !desktop.contains(document.activeElement) && !mobile.contains(document.activeElement)) {
      const target = isPhone() ? mobile : desktop;
      if (!target.hidden) target.focus({ preventScroll: true });
    }
    const ended = m.job && m.job.state !== "running" && m.job.id === watched;
    if (ended || (m.state === "norestart" && lastState === "applying")) {
      const said = words(labels).say || {};
      const good = { apply: said.applied, restore: said.restored, reload: said.reloaded };
      const bad = { apply: said.failed, restore: said.notRestored, reload: said.notReloaded };
      announce((ended && m.job.state === "done" ? good : bad)[m.kind]);
    }
    watched = m.job && m.job.state === "running" && m.job.id !== PRESSED ? m.job.id : "";
    lastState = m.state;
  }

  // A tick a second while a job runs: the Restarting stage shows how long it has been going, and a program that does not
  // come back for 30 s is noticed without anything else changing.
  function syncTimer(m) {
    if (m.state === "applying" && !timer) timer = setInterval(render, 1000);
    else if (m.state !== "applying" && timer) {
      clearInterval(timer);
      timer = null;
    }
  }

  // ---- Loading ----

  async function loadConfig() {
    const mine = ++cfgSeq;
    newest = mine;
    newestFailed = false;
    let next;
    try {
      next = await api.config();
    } catch {
      // The page says the program does not answer. An older answer that was held back for this one stands now.
      if (mine === newest) {
        newestFailed = true;
        if (late && mine === cfgSeq && late.n > cfgFrom) {
          cfg = late.cfg;
          cfgFrom = late.n;
          render();
        }
        if (mine === cfgSeq) late = null;
      }
      return;
    }
    if (mine !== cfgSeq) {
      // Something newer was said while this was on its way. A newer request will replace this answer; when it already failed
      // (and the page said nothing since), this one is the newest the bar has.
      if (mine < newest && !newestFailed) {
        if (!late || mine > late.n) late = { n: mine, cfg: next };
      } else if (newestFailed && newest === cfgSeq && mine > cfgFrom) {
        cfg = next;
        cfgFrom = mine;
        render();
      }
      return;
    }
    late = null;
    cfg = next;
    cfgFrom = mine;
    render();
  }

  async function ensureSchema() {
    if (!schema) schema = await api.schema();
    return schema;
  }

  // ---- What the person asks for ----

  /** The page saves what is typed. False when something could not be saved: the page shows what. */
  const settle = async () => !(owner && owner.settle) || (await owner.settle()) !== false;

  // rev: the draft the person looked at (Review); without it, the draft the bar has when the request goes out.
  async function run(kind, flags = {}, rev = "") {
    if (inflight || gone) return; // a second click or Enter while the first is on its way, or until its refusal was dealt with
    inflight = true;
    try {
      const saved = await settle();
      if (gone) return;
      // Apply puts into force what is in the draft: not while something the person typed is missing from it. The bar lists
      // what that is, and the page has its notice; here it is said.
      const left = problems();
      if (kind === "apply" && (!saved || left.length)) {
        const w = words(labels);
        announce([(w.say || {}).failed, left.length ? fill(w.problems, { n: left.length }) + ": " + problemText(left[0], labels) : ""].filter(Boolean).join(" "));
        return;
      }
      if (kind === "apply" && !(cfg && cfg.draft)) {
        failed(kind, words(labels).sameAsRunning); // what was typed was saved just now, and took back the last change
        return;
      }
      refusal = null;
      submitting = standIn(kind);
      render();
      let answer;
      posting = true;
      try {
        answer = kind === "apply" ? await api.apply(rev || cfg.draft.rev, flags) : kind === "restore" ? await api.restore(flags) : await api.reload(flags);
        if (answer && answer.apply) ownJobs.add(nameOf(answer.apply));
      } finally {
        // A job that ended while the request was on its way is judged now, by its name: a refusal named none.
        posting = false;
        tellReload(ended.splice(0));
      }
      job = newerJob(job, answer && answer.apply);
      const w = words(labels);
      announce({ apply: (w.say || {}).applying, restore: w.jobRestore, reload: w.jobReload }[kind]);
    } catch (err) {
      submitting = null;
      if (!gone) await refused(kind, flags, err);
    } finally {
      submitting = null;
      inflight = false;
      render();
    }
  }

  async function refused(kind, flags, err) {
    if (!(err instanceof ApiError)) throw err;
    const w = words(labels);
    switch (err.code) {
      case "rev":
        // The draft changed in another tab: take the new one, and let the person look before applying it.
        if (err.draft !== undefined) setDraft(err.draft);
        else await loadConfig();
        refusal = { kind, code: "rev", flags };
        return;
      case "file_changed":
        refusal = { kind, code: "file_changed", diff: err.diff || [], flags };
        return;
      case "waiting":
        refusal = { kind, code: "waiting", count: err.count || 0, flags };
        return;
      case "busy":
        refusal = { kind, code: "busy", flags };
        await store.refreshStatus({ timeoutMs: 4000 });
        return;
      case "readonly": {
        await store.refreshStatus({ timeoutMs: 4000 });
        // The status says why editing is off, and the bar then shows it; if it does not, the program's sentence is shown.
        const st = store.getState().status;
        if (!st || !st.readOnly) failed(kind, fill(w.failed, { message: err.message }));
        return;
      }
      case "no_draft":
        await loadConfig();
        failed(kind, w.noDraft);
        return;
      case "no_previous":
        await store.refreshStatus({ timeoutMs: 4000 });
        failed(kind, w.noPrevious);
        return;
      default:
        failed(kind, fill(w.failed, { message: err.message }));
    }
  }

  const on = {
    review: () => review(document.activeElement),
    apply: () => run("apply"),
    anyway: (m) => {
      const kind = m.retry || "apply";
      const flags = { ...(refusal && refusal.flags), ...(m.state === "waiting" ? { dropWaiting: true } : {}), ...(m.state === "filechanged" && kind === "apply" ? { overwrite: true } : {}) };
      return run(kind, flags);
    },
    restore: () => run("restore"),
    reload: () => run("reload"),
    retry: (m) => run(m.retry || "apply", (refusal && refusal.flags) || {}),
    cancel: () => {
      refusal = null;
      render();
    },
    discard: (m) => discard(m),
    revert: (row) => revert(row),
    focusProblem: (p) => {
      if (owner && owner.focus) owner.focus(p);
      else if (p.stepId) globalThis.location.assign("/pipeline?step=" + encodeURIComponent(p.stepId));
      else review(document.activeElement); // a value outside any step has no page to go to: Review lists it
    },
  };

  // ---- Review, Revert and Discard ----

  async function review(opener) {
    await settle();
    try {
      await ensureSchema();
    } catch {
      return;
    }
    openReview(opener || desktop.querySelector(".ui-review-btn") || mobile.querySelector(".ui-draftbar-open"), false);
  }

  function openReview(opener, focusFirstRevert) {
    if (dialog) dialog.remove();
    reviewOpener = opener;
    const m = model();
    const groups = changeRows(cfg, { schema, labels });
    // Apply and Discard are for the draft that is listed here: another one is refused by the program as changed.
    const rev = draftRev();
    const dlg = reviewDialog(m, groups, { labels, on: { ...on, apply: () => run("apply", {}, rev), discard: () => discard(m, rev) } });
    dialog = dlg;
    dialogRev = rev;
    document.body.append(dlg);
    dlg.addEventListener("close", () => {
      dlg.remove();
      if (dialog !== dlg) return; // another dialog took its place: focus belongs to that one
      dialog = null;
      // The bar may have been drawn again while the dialog was open: its Review button is then another element.
      const again = opener && opener.isConnected ? opener : (isPhone() ? mobile.querySelector(".ui-draftbar-open") : desktop.querySelector(".ui-review-btn"));
      if (again && !again.disabled) again.focus();
      else {
        const target = isPhone() ? mobile : desktop;
        if (!target.hidden) target.focus({ preventScroll: true });
      }
    });
    dlg.showModal();
    const first = focusFirstRevert ? dlg.querySelector(".ui-change-list button") : null;
    (first || dlg.querySelector("h2")).focus();
    return dlg;
  }

  /** The draft changed while Review shows it: Review shows the new one, or closes when there is none. */
  function reviewNewDraft() {
    if (!cfg || !cfg.draft) {
      dialog.close();
      return;
    }
    announce(((labels.states || {}).revconflict || {}).title);
    openReview(reviewOpener, false);
  }

  async function revert(row) {
    writing = true;
    let went = false;
    try {
      went = owner && owner.ops ? await owner.ops([row.revert], row.stepId) : await writeOps([row.revert]);
    } finally {
      writing = false;
    }
    if (went) announce(dialogWords(labels).reverted);
    if (dialog) {
      // What went wrong is said on the page or in the bar: Review does not stay in front of it.
      if (went && cfg && cfg.draft && cfg.draft.changes.length) openReview(reviewOpener, true);
      else dialog.close();
    }
    render();
  }

  /** The write a page that does not edit the draft makes itself. Answers whether it went through. */
  async function writeOps(ops) {
    if (!cfg || !cfg.draft) return false;
    try {
      const answer = await api.draftOps(cfg.draft.rev, ops);
      setDraft(answer ? answer.draft : null);
      return true;
    } catch (err) {
      if (err instanceof ApiError && err.code === "rev") {
        if (err.draft !== undefined) setDraft(err.draft);
        refusal = { kind: "apply", code: "rev", flags: {} };
      } else if (!(err instanceof ApiError)) throw err;
      else {
        failed("apply", fill(words(labels).failed, { message: err.message }));
        render();
      }
      return false;
    }
  }

  // rev: as for run.
  function discard(m, rev = "") {
    writing = true;
    const dlg = confirmDiscard(m, labels, async (yes) => {
      try {
        if (yes) await dropDraft(rev);
      } finally {
        writing = false;
        render(); // back where it was: Review, if it is open
      }
    });
    document.body.append(dlg);
    dlg.showModal();
  }

  async function dropDraft(rev) {
    await settle();
    try {
      await api.draftDelete(rev || draftRev());
    } catch (err) {
      if (!(err instanceof ApiError)) throw err;
      if (err.code === "rev" && err.draft !== null) {
        // The draft in the file is a newer one than the page had: show it, and discard nothing. (None left is a draft
        // that is gone, which is what Discard wanted: it goes on as a success.)
        if (err.draft !== undefined) setDraft(err.draft);
        else await loadConfig();
        if (dialog) dialog.close();
        failed("discard", dialogWords(labels).discardConflict);
        render();
        return;
      }
      if (err.code !== "no_draft" && !(err.code === "rev" && err.draft === null)) {
        failed("discard", fill(words(labels).failed, { message: err.message }));
        render();
        return;
      }
    }
    setDraft(null);
    if (dialog) dialog.close();
    announce(dialogWords(labels).discarded);
    const target = document.getElementById("main");
    if (target) target.focus({ preventScroll: true });
    await store.refreshStatus({ timeoutMs: 4000 });
  }

  // ---- What the page tells the bar ----

  function setConfig(next) {
    cfgSeq++;
    late = null;
    // The page goes on changing its own object (noteDraft sets its draft); the bar keeps a copy, so a draft handed to
    // setDraft afterwards is seen as new.
    // That the draft was changed elsewhere is said until the person goes on, or another config runs: a read is no answer to it.
    if (refusal && refusal.code === "rev" && !(cfg && next && cfg.running.rev === next.running.rev)) refusal = null;
    cfg = next ? { ...next } : next;
    render();
  }

  function setDraft(draft) {
    if (!cfg) return;
    if ((draft && cfg.draft && draft.rev === cfg.draft.rev && draft.savedAt === cfg.draft.savedAt) || (!draft && !cfg.draft)) return;
    cfgSeq++;
    late = null;
    cfg = { ...cfg, draft: draft || null };
    // A refusal belongs to the draft it was made on.
    if (refusal && refusal.code !== "rev") refusal = null;
    render();
  }

  undo.push(store.subscribe(() => render()));
  undo.push(store.on("draft", (data) => {
    if (data) setDraft(data.draft || null);
  }));
  undo.push(store.on("apply", (data) => {
    if (!data || !data.apply) return;
    job = newerJob(job, data.apply);
    if (data.apply.state !== "running") {
      // The running config is another one now: the draft, its changes and the steps are read again.
      refusal = null;
      if (owner && owner.reload) {
        if (posting) ended.push(nameOf(data.apply));
        else tellReload([nameOf(data.apply)]);
      } else if (!owner) loadConfig();
      // The run, the sources and the files are not what they were before the job.
      store.refreshStatus({ timeoutMs: 4000 });
    }
    render();
  }));
  undo.push(store.on("resync", () => {
    if (!owner) loadConfig();
  }));
  loadLabels().then((l) => {
    if (gone) return;
    labels = l;
    render();
  });
  // The first config, for a page that does not edit the draft; a page that does attaches before the status is known. One
  // trigger: whichever of the two comes first.
  const begin = () => {
    if (started || owner || gone) return;
    started = true;
    loadConfig();
  };
  const first = store.subscribe((state) => {
    if (!state.status) return;
    first();
    begin();
  });
  undo.push(first);
  if (store.getState().status) setTimeout(begin, 0);

  return {
    attach(page) {
      owner = page;
    },
    setConfig,
    setDraft,
    refresh: render,
    /** Lets go of everything the bar holds: the subscriptions, the tick, the observers and its two elements. */
    destroy() {
      gone = true;
      cfgSeq++;
      late = null;
      clearInterval(timer);
      timer = null;
      for (const fn of undo.splice(0)) fn();
      desktop.remove();
      mobile.remove();
      if (dialog) dialog.remove();
      dialog = null;
    },
    get model() {
      return model();
    },
  };
}

