// The pieces of the Pipeline page: step rows with their counts, the step editor (Form and YAML), and the picker that
// adds a step or a condition. Like fields.js it sends nothing: the events that bubble say what the person did.
//
//   bap:select      { stepId }                 a row was chosen
//   bap:move        { stepId, dir }            Move up or Move down
//   bap:delete      { stepId }                 Delete step
//   bap:revert-step { stepId }                 Revert step (undo a step's change, move, or insertion)
//   bap:mode        { stepId, mode }           Form or YAML
//   bap:yaml        { stepId, index, text }    the step's YAML was edited
//   bap:add-step    { kind, module }           picked in Add step
//   bap:add-condition { stepId, block, key, unless }   picked in Add condition or Add exception
//   bap:delete-condition { stepId, field }     Delete condition / Delete exception
//
// Every word that is not data comes from labels.json (modules, labels, hints, groups) or is the interface's own.

import { KINDS, KIND_ICON, blockTitle, conditionSummary, countsView, deref, fieldsFor, moduleWords, modulesOf, same, writtenConditions, CONDITION_SETTINGS, labelFor, hintFor, humanize, warningFor } from "../model.js";
import { fieldEl } from "./fields.js";
import { becauseOf } from "../format.js";
import { emit, h, icon, mk, num, plural, uid, vh } from "./core.js";

const cap = (t) => String(t).charAt(0).toUpperCase() + String(t).slice(1);
const pathKey = (path) => JSON.stringify(path);

// ---------- Step rows ----------

const CHANGE_WORDS = { changed: "Changed", moved: "Moved", added: "New" };

/** What a step's counts say, in the list. Offline, the words stay and the marks go: nothing may look live. */
export function countsEl(step, o = {}) {
  const items = countsView(step);
  if (!items.length) return null;
  const box = h("span", { class: "ui-step-counts" });
  for (const it of items) {
    if (it.mark && !o.offline) box.append(mk(it.mark, it.text));
    else box.append(h("span", { class: it.quiet ? "caption" : null }, it.text));
  }
  return box;
}

export function problemEl(n) {
  return h("span", { class: "ui-problem" }, icon("alert"), plural(n, "problem"));
}

/** One row of the step list: its place, its kind, its title and what it does, its change word and its counts. */
export function stepRow(step, o = {}) {
  const word = CHANGE_WORDS[step.state];
  const btn = h(
    "button",
    { type: "button", class: "row ui-step-btn", "data-step": step.id, "aria-current": o.selected ? "true" : null },
    h("span", { class: "ui-step-pos" }, vh("Step "), String(step.pos)),
    h("span", { class: "ui-iconcell" }, icon(KIND_ICON[step.kinds[0]] || "filter")),
    h(
      "span",
      { class: "ui-step-main" },
      h("span", { class: "ui-step-line" }, h("span", { class: "ui-step-title" }, step.title), word ? h("span", { class: "ui-changed" }, word) : null),
      o.problem || o.needs ? h("span", { class: "ui-step-flags" }, o.problem ? problemEl(o.problem) : null, o.needs ? h("span", { class: "ui-problem ui-needs" }, icon("alert"), o.needs) : null) : null,
      step.summary && step.summary !== step.title ? h("span", { class: "ui-step-meta ui-step-desc" }, step.summary) : null,
    ),
    countsEl(step, o),
  );
  btn.addEventListener("click", () => emit(btn, "bap:select", { stepId: step.id }));
  return h("li", { class: "ui-step" }, btn);
}

/** The ordered list of steps. */
export function stepList(view, o = {}) {
  return h("ol", { class: "ui-steps", "aria-label": "Steps in order" }, view.steps.map((s) => stepRow(s, { selected: s.id === o.selected, problem: (o.problems || {})[s.id] || 0, needs: o.needs && o.needs.has(s.id) ? o.needsText || "Needs a value" : "", offline: o.offline })));
}

/** Steps the draft deleted, each with Revert: the person can take a deletion back without leaving the page. */
export function deletedList(view, o = {}) {
  if (!view.deleted.length) return null;
  return h(
    "section",
    { class: "ui-deleted", "aria-label": "Deleted steps" },
    h("h3", null, "Deleted in the draft"),
    h(
      "ul",
      null,
      view.deleted.map((d) =>
        h(
          "li",
          null,
          h("span", null, d.title),
          h("button", { type: "button", class: "btn btn-quiet", disabled: o.disabled || null, onclick: (e) => emit(e.currentTarget, "bap:revert-step", { stepId: d.id }) }, icon("undo"), "Revert", vh(" " + d.title)),
        ),
      ),
    ),
  );
}

// ---------- The editor ----------

function readonlyLine(reason) {
  return h("p", { class: "ui-readonly" }, icon("lock"), h("span", null, "Editing is off" + becauseOf(reason)));
}

/**
 * The lines of a step's YAML as a draft changed them: what both share, then the running lines that went (del) and the
 * draft lines that came (ins) where they differ. One inserted line marks that line only.
 */
export function yamlLines(a, b) {
  const run = a.split("\n");
  const dr = b.split("\n");
  let pre = 0;
  while (pre < run.length && pre < dr.length && run[pre] === dr[pre]) pre++;
  let suf = 0;
  while (suf < run.length - pre && suf < dr.length - pre && run[run.length - 1 - suf] === dr[dr.length - 1 - suf]) suf++;
  return {
    head: run.slice(0, pre),
    del: run.slice(pre, run.length - suf),
    ins: dr.slice(pre, dr.length - suf),
    tail: run.slice(run.length - suf),
  };
}

export function yamlDiff(a, b) {
  const d = yamlLines(a, b);
  const pre = h("pre", { class: "code" });
  const out = [...d.head.map((t) => t + "\n")];
  for (const t of out) pre.append(t);
  for (const t of d.del) pre.append(h("del", null, vh("Running: "), t + "\n"));
  for (const t of d.ins) pre.append(h("ins", null, vh("Draft: "), t + "\n"));
  d.tail.forEach((t, i) => pre.append(t + (i < d.tail.length - 1 ? "\n" : "")));
  return pre;
}

/**
 * The editor of one step. o: { schema, labels, mode, total, disabled (a write cannot be made now), readonly (reason),
 * held(f) (a typed value not yet valid), extra(f, el, opts) and arrange(block, fields, heldPaths, showing) (the language model
 * controls of ui/llm.js), heldPaths (the places of typed settings the draft does not hold), keepEnabled (the Enabled switch is shown
 * although the file does not turn it off), yamlText (the step's YAML as it was typed, when the draft does not have it) and
 * yamlFrom (the text it was typed over), yamlError {line, message}, yamlOpen (yamlText was still being typed) }.
 * The element has fieldFor(path), demand(path), focusField(key), arrange(heldPaths) and takeYaml(), for the page.
 */
export function editor(step, o) {
  const { schema, labels } = o;
  const titleId = uid("ed");
  const name = uid("mode");
  const sec = h("section", { class: "ui-editor", "data-step": step.id, "aria-labelledby": titleId });
  const wraps = new Map(); // pathKey -> field element
  const syncs = [];
  const disabled = !!(o.disabled || o.readonly);
  const stepPath = ["Steps", step.index];

  const arranged = []; // the blocks whose fields the page chooses from: { block, fields, els, note }
  const register = (wrap, f) => wraps.set(pathKey(f.path), wrap);
  const sibling = (f) => (name_) => {
    const w = wraps.get(pathKey([...f.path.slice(0, -1), name_]));
    return w && w.current ? w.current() : undefined;
  };
  const fieldOpts = (f) => ({ labels, disabled: o.disabled, readonly: !!o.readonly, sibling: sibling(f), register, held: o.held, extra: o.extra });
  const draw = (f) => {
    const el = fieldEl(f, fieldOpts(f));
    if (f.offUnless) {
      syncs.push(() => {
        const dep = wraps.get(pathKey([...f.path.slice(0, -1), f.offUnless.key]));
        const v = dep && dep.current ? dep.current() : undefined;
        const off = !same(v, f.offUnless.value);
        if (el.setOff) el.setOff(off);
        if (el.setHint) el.setHint(off ? f.offUnless.why : f.hint);
      });
    }
    return el;
  };
  const runSyncs = () => {
    for (const fn of syncs) fn();
    for (const w of wraps.values()) if (w.refreshNote) w.refreshNote();
  };
  sec.addEventListener("bap:ops", () => queueMicrotask(runSyncs));

  // ----- head
  const index = step.pos;
  const total = o.total;
  const seg = h(
    "div",
    { class: "seg", role: "radiogroup", "aria-label": "Edit as" },
    ["Form", "YAML"].map((label) => {
      const value = label.toLowerCase();
      const input = h("input", { type: "radio", name, value, checked: value === (o.mode === "yaml" ? "yaml" : "form") ? true : null, disabled: o.disabled || null });
      input.addEventListener("change", () => emit(sec, "bap:mode", { stepId: step.id, mode: value }));
      return h("label", null, input, label);
    }),
  );
  const toolbar = h("div", { class: "ui-toolbar" }, seg);
  if (!o.readonly) {
    const mv = (dir, label, ic, off) => h("button", { type: "button", class: "btn", disabled: off || o.disabled || null, "data-fixed-off": off ? "" : null, onclick: (e) => emit(e.currentTarget, "bap:move", { stepId: step.id, dir }) }, icon(ic), label);
    const up = mv("up", "Move up", "up", index <= 1);
    const down = mv("down", "Move down", "down", index >= total);
    toolbar.append(h("span", { class: "ui-toolbar-gap" }));
    // A button that cannot act says why, beside it.
    if ((up.disabled || down.disabled) && !o.disabled) {
      const id = uid("why");
      const why = h("span", { class: "caption p-move-why", id }, total <= 1 ? "Only step" : index <= 1 ? "First step" : "Last step");
      for (const b of [up, down]) if (b.disabled) b.setAttribute("aria-describedby", id);
      toolbar.append(...(up.disabled ? [why, up, down] : [up, down, why]));
    } else toolbar.append(up, down);
  }
  const kindWords = step.kinds.join(" + ");
  const caption = step.isNew ? "New step" : "Step " + index + " of " + total;
  sec.append(h("div", { class: "ui-editor-head" }, h("p", { class: "caption" }, caption + " · " + kindWords), h("h2", { id: titleId, tabindex: "-1" }, step.title), toolbar));
  if (o.readonly) sec.append(readonlyLine(o.readonly));

  const body = h("div", { class: "ui-editor-body" });
  sec.append(body);
  if (!o.readonly) {
    const foot = h("div", { class: "ui-editor-foot" });
    if (step.state !== "same") {
      foot.append(h("button", { type: "button", class: "btn btn-quiet", disabled: o.disabled || null, onclick: (e) => emit(e.currentTarget, "bap:revert-step", { stepId: step.id }) }, icon("undo"), "Revert step"));
    }
    foot.append(h("button", { type: "button", class: "btn btn-quiet ui-delete", disabled: o.disabled || null, onclick: (e) => emit(e.currentTarget, "bap:delete", { stepId: step.id }) }, icon("x"), "Delete step"));
    sec.append(foot);
  }

  // ----- form
  const region = (headId, heading, extra, kids, multi) =>
    h("section", { class: "ui-region", "aria-labelledby": headId }, h("div", { class: "ui-region-head" }, h(multi ? "h4" : "h3", { id: headId }, heading), extra ? h("span", { class: "caption" }, extra) : null), kids);

  function conditionFieldList(fields, noun) {
    const out = [];
    for (const f of fields) {
      const el = draw(f);
      out.push(el);
      if (!o.readonly) {
        const del = h("button", { type: "button", class: "btn btn-quiet ui-set-del ui-delcond", disabled: o.disabled || null, onclick: (e) => emit(e.currentTarget, "bap:delete-condition", { stepId: step.id, field: f, noun }) }, icon("x"), "Delete " + noun, vh(" " + f.label));
        out.push(del);
      }
    }
    return out;
  }
  function addConditionBtn(block, unless, used) {
    const btn = h("button", { type: "button", class: "btn ui-addcond" + (unless ? " ui-addexc" : ""), disabled: o.disabled || null, "aria-haspopup": "dialog" }, icon("plus"), unless ? "Add exception" : "Add condition");
    btn.addEventListener("click", () => picker({ kind: "condition", schema, labels, exclude: used, addedAbove: step.addedAbove, title: unless ? "Add exception" : "Add condition", noun: unless ? "exception" : "condition" }).openFrom(btn));
    btn.addEventListener("bap:pick", (e) => {
      if (e.detail.kind !== "condition") return;
      e.stopPropagation();
      emit(btn, "bap:add-condition", { stepId: step.id, block, key: e.detail.key, unless });
    });
    return btn;
  }
  function filterStepFields(path, fileFilter, only) {
    const d = deref(schema, schema.$defs.ProcessingStep.properties.Filter);
    return fieldsFor({ schema, labels, def: d.def, prefix: d.name, path, file: fileFilter, effective: step.effective ? step.effective.Filter : undefined, running: step.runningFile ? step.runningFile.Filter : undefined, hasRunning: !!step.runningFile, only, hide: [], moduleKey: "Filter" });
  }

  function builtinBlock(block, multi) {
    const fileFilter = step.file.Filter || {};
    const builtin = fileFilter.Builtin || {};
    const effFilter = step.effective ? step.effective.Filter : null;
    const bpath = [...stepPath, "Filter", "Builtin"];
    const conds = writtenConditions(schema, builtin);
    const base = { schema, labels, addedAbove: step.addedAbove, def: block.def, prefix: block.defName, hide: [], moduleKey: block.key, hasRunning: !!step.runningFile, running: step.runningFile && step.runningFile.Filter ? step.runningFile.Filter.Builtin : undefined };
    const condFields = fieldsFor({ ...base, path: bpath, file: builtin, effective: effFilter ? effFilter.Builtin : undefined, only: conds });
    const wholeFields = [
      ...fieldsFor({ ...base, path: bpath, file: builtin, effective: effFilter ? effFilter.Builtin : undefined, only: CONDITION_SETTINGS.filter((k) => block.def.properties[k]) }),
      ...filterStepFields([...stepPath, "Filter"], fileFilter, ["SkipRemainingFilters", "SelectedFields"]),
    ];
    const unless = fileFilter.Unless;
    const unlessConds = unless ? writtenConditions(schema, unless) : [];
    const excFields = fieldsFor({ ...base, path: [...stepPath, "Filter", "Unless"], file: unless, effective: undefined, running: step.runningFile && step.runningFile.Filter ? step.runningFile.Filter.Unless : undefined, only: unlessConds });
    const cId = uid("rg"), wId = uid("rg"), xId = uid("rg");
    return [
      region(cId, "Conditions", "A message must pass every condition.", [conds.length ? conditionFieldList(condFields, "condition") : h("p", { class: "muted ui-none" }, "No conditions yet."), o.readonly ? null : addConditionBtn(block, false, conds)], multi),
      wholeFields.length ? region(wId, "All conditions", null, wholeFields.map(draw), multi) : null,
      region(xId, "Exceptions", "A message these conditions would filter passes if it meets every exception.", [unlessConds.length ? conditionFieldList(excFields, "exception") : h("p", { class: "muted ui-none" }, "No exceptions."), o.readonly ? null : addConditionBtn(block, true, unlessConds)], multi),
    ];
  }

  function moduleBlock(block) {
    const obj = block.kind === "Redact" ? step.file.Redact : (step.file[block.kind] || {})[block.module];
    const eff = step.effective ? (block.kind === "Redact" ? step.effective.Redact : (step.effective[block.kind] || {})[block.module]) : undefined;
    const def = (step.defaults || {})[block.key];
    const running = step.runningFile ? (block.kind === "Redact" ? step.runningFile.Redact : (step.runningFile[block.kind] || {})[block.module]) : undefined;
    // An Enabled switch that is hidden is on and not shown, unless the file turned it off: then it must be reachable.
    // Once shown it stays while this editor is drawn again (o.keepEnabled): the person's focus may be on it.
    const unhide = (obj && obj.Enabled === false) || o.keepEnabled ? ["Enabled"] : [];
    const fields = fieldsFor({ schema, labels, def: block.def, prefix: block.defName, path: [...stepPath, ...block.path], file: obj, effective: eff || def, running, hasRunning: !!step.runningFile, only: null, hide: [], unhide, moduleKey: block.key });
    // Every field is drawn. The page may leave out groups of settings that do nothing for what was chosen (o.arrange): those
    // are hidden, not left undrawn, so another choice shows them without the form being drawn again (arrangeAll).
    const els = fields.map(draw);
    const out = [...els];
    if (o.arrange) arranged.push({ block, fields, els, note: null });
    if (block.kind === "Filter") {
      const extra = filterStepFields([...stepPath, "Filter"], step.file.Filter || {}, ["SkipRemainingFilters", "SelectedFields"]);
      if (extra.length && !step.blocks.some((b) => b.key === "Filter.Builtin") && step.blocks.filter((b) => b.kind === "Filter")[0] === block) {
        const id = uid("rg");
        out.push(region(id, "All filters", null, extra.map(draw), step.blocks.length > 1));
      }
    }
    return out.length ? out : [h("p", { class: "muted ui-none" }, "This step has no options.")];
  }

  function formView() {
    // A read-only page switches the controls off one by one, not through the fieldset: a control inside a disabled fieldset
    // cannot be switched on again, and Test connection (ui/llm.js) writes nothing, so it stays on. The sign-in button is
    // drawn by its own row, which keeps it off while the page is read-only.
    const fs = h("fieldset", { class: "ui-fs ui-form", disabled: o.disabled || null });
    fs.append(h("legend", { class: "visually-hidden" }, step.title));
    const multi = step.blocks.length > 1;
    step.blocks.forEach((b) => {
      const kids = (b.key === "Filter.Builtin" ? builtinBlock(b, multi) : moduleBlock(b)).filter(Boolean);
      if (!multi) fs.append(...kids);
      else {
        const id = uid("blk");
        const w = moduleWords(labels, b.kind, b.module);
        fs.append(h("section", { class: "ui-block", "aria-labelledby": id }, h("h3", { id, class: "ui-block-head" }, icon(KIND_ICON[b.kind] || "filter"), b.kind === w.label ? b.kind : b.kind + " · " + w.label), kids));
      }
    });
    if (!step.blocks.length) fs.append(h("p", { class: "muted ui-none" }, "This step has no options."));
    if (o.readonly && !o.disabled) for (const c of fs.querySelectorAll("input, select, textarea, button")) if (!c.classList.contains("ui-llm-test") && !c.classList.contains("ui-llm-signin")) c.disabled = true;
    return fs;
  }

  // ----- YAML
  function yamlView() {
    const id = uid("yaml");
    const errId = id + "-e";
    const hintId = id + "-h";
    const text = step.yaml || "";
    const kept = o.yamlText != null && o.yamlText !== text;
    const ta = h("textarea", { class: "textarea mono", id, spellcheck: "false", disabled: disabled || null, "aria-describedby": hintId });
    ta.value = kept ? o.yamlText : text;
    ta.rows = Math.min(40, ta.value.split("\n").length + 1);
    const field = h("div", { class: "field" }, h("label", { for: id }, labels.pipeline.stepYaml), ta, h("p", { class: "hint", id: hintId }, "Saved when you leave the box. A line that says !kept keeps the secret that is stored."));
    const box = h("div", { class: "ui-yaml" }, field);
    const show = (msg) => {
      let err = field.querySelector(".field-error");
      if (!err) {
        err = h("p", { class: "field-error", id: errId });
        ta.after(err);
      }
      err.replaceChildren(icon("alert"), msg);
      field.setAttribute("data-invalid", "");
      ta.setAttribute("aria-invalid", "true");
      ta.setAttribute("aria-describedby", errId + " " + hintId);
    };
    if (o.yamlError) show((o.yamlError.line ? "Line " + o.yamlError.line + ": " : "") + o.yamlError.message);
    let told = o.yamlOpen ? null : ta.value; // what the page knows of the text; null: it was put here while it was being typed
    const from = kept && o.yamlFrom !== undefined ? o.yamlFrom : [text]; // the texts of the draft that this one was typed over
    const tell = () => {
      if (ta.value === told) return;
      told = ta.value;
      emit(ta, "bap:yaml", { stepId: step.id, index: step.index, text: told, from });
    };
    ta.addEventListener("change", tell);
    // Text that was put here has no change event of its own. A window that loses focus is not a box that is left.
    ta.addEventListener("blur", () => {
      if (document.activeElement !== ta) tell();
    });
    /** This box's text was saved, and this is the draft's text now: what is typed here meanwhile is typed over it. */
    sec.savedYaml = (now) => from.push(now);
    /** Is there text in the box that the page was not told of? */
    sec.typesYaml = () => ta.value !== told;
    // The page draws the editor again: text that is still being typed goes along, and leaving this box tells nothing more.
    sec.takeYaml = () => {
      if (ta.value === told) return null;
      told = ta.value;
      return { text: told, from, focused: document.activeElement === ta, start: ta.selectionStart, end: ta.selectionEnd, scroll: ta.scrollTop };
    };
    if (kept && !disabled) {
      // Leaving the box saves only what was typed in it since: a kept text is saved as it is with a press. The text in the
      // draft cannot be typed from memory: the other button is the way back to it.
      const save = () => {
        told = null;
        tell();
      };
      const back = () => {
        ta.value = text;
        tell();
      };
      field.append(
        h("div", { class: "ui-yaml-acts" },
          h("button", { type: "button", class: "btn", onclick: save }, icon("check"), labels.pipeline.yamlSave),
          h("button", { type: "button", class: "btn btn-quiet", onclick: back }, icon("undo"), labels.pipeline.yamlBack)),
      );
    }
    ta.addEventListener("input", () => {
      field.removeAttribute("data-invalid");
      ta.removeAttribute("aria-invalid");
      const err = field.querySelector(".field-error");
      if (err) err.remove();
      ta.setAttribute("aria-describedby", hintId);
    });
    if (step.state !== "same" && step.runningYaml && !o.readonly) box.append(h("h3", null, "Changed from running"), yamlDiff(step.runningYaml, text));
    box.focusText = () => ta.focus();
    return box;
  }

  /**
   * Shows the fields the page chooses for what the controls show now, and hides the rest, with the page's one line about
   * what was left out. Nothing is drawn again: a box keeps what was typed in it, and focus stays where it is. heldPaths are
   * the places of the settings that hold a value the draft did not hold when this editor was drawn.
   */
  function arrangeAll(heldPaths) {
    for (const a of arranged) {
      const showing = {}; // config path as JSON -> what its control shows, saved or not
      for (const f of a.fields) {
        const w = wraps.get(pathKey(f.path));
        const v = w && w.current ? w.current() : undefined;
        if (typeof v === "string") showing[pathKey(f.path)] = v;
      }
      const shown = o.arrange(a.block, a.fields, heldPaths || [], showing);
      a.fields.forEach((f, i) => {
        a.els[i].hidden = !shown.fields.includes(f);
      });
      if (a.note) a.note.remove();
      a.note = null;
      if (!shown.note || !a.els.length) continue;
      a.note = h("p", { class: "muted ui-others" }, shown.note.text);
      // The line goes after the field it follows in the page's list, or before the first field.
      const before = shown.fields[shown.note.at - 1];
      if (before) a.els[a.fields.indexOf(before)].after(a.note);
      else a.els[0].before(a.note);
    }
  }

  body.replaceChildren(o.mode === "yaml" ? yamlView() : formView());
  runSyncs();
  arrangeAll(o.heldPaths);

  sec.arrange = arrangeAll;
  sec.fieldFor = (path) => wraps.get(pathKey(path)) || null;
  sec.wraps = wraps;
  sec.focusField = (path) => {
    // A name of a map, or a row that is not drawn, has no element of its own: the list it is in has.
    const w = path.map((_, i) => wraps.get(pathKey(path.slice(0, path.length - i)))).find(Boolean);
    if (!w) return false;
    if (w.focusControl) w.focusControl();
    else w.querySelector("input:not(:disabled), select:not(:disabled), textarea:not(:disabled), button:not(:disabled)")?.focus();
    w.scrollIntoView({ block: "nearest" });
    return true;
  };
  return sec;
}

// ---------- The picker ----------

const firstSentence = (t) => {
  const m = /^(.+?[.!?])(\s|$)/.exec(String(t || ""));
  return m ? m[1] : String(t || "");
};

function stepItems(schema, labels) {
  return KINDS.map((kind) => {
    const mods = kind === "Redact" ? [kind] : modulesOf(schema, kind);
    return {
      group: (labels.kinds && labels.kinds[kind]) || kind,
      items: mods.map((m) => {
        const w = moduleWords(labels, kind, m);
        return { key: kind + "." + m, module: { kind, name: m }, label: w.label, about: w.about };
      }),
    };
  }).filter((g) => g.items.length);
}

/** What the picker's filter box searches for one choice: its name, what it does and the heading it is under. */
export const pickerSearchText = (item, group) => (item.label + " " + (item.about || "") + " " + group).toLowerCase();

export function conditionItems(schema, labels, exclude, addedAbove) {
  const props = schema.$defs.BuiltinFilter.properties;
  const ex = new Set([...(exclude || []), ...CONDITION_SETTINGS]);
  const usable = Object.keys(props).filter((k) => !props[k]["x-deprecated"] && !ex.has(k));
  const groups = (labels.groups && labels.groups.conditions) || [];
  const named = new Set(groups.flatMap((g) => g[1]));
  return groups
    .map(([group, list], gi) => ({
      group,
      items: [...list, ...(gi === groups.length - 1 ? usable.filter((k) => !named.has(k)) : [])]
        .filter((k) => usable.includes(k))
        .map((k) => ({ key: k, label: labelFor(labels, "BuiltinFilter", k), about: hintFor(labels, "BuiltinFilter", k), note: warningFor(labels, "BuiltinFilter." + k, addedAbove) })),
    }))
    .filter((g) => g.items.length);
}

/** A modal list to choose from, with a filter box. o: { kind: "step"|"condition", schema, labels, exclude, title, noun }. */
export function picker(o) {
  const kind = o.kind === "step" ? "step" : "condition";
  const groups = kind === "step" ? stepItems(o.schema, o.labels) : conditionItems(o.schema, o.labels, o.exclude, o.addedAbove);
  const noun = o.noun || kind;
  const tid = uid("pick");
  const fid = uid("pickf");
  const dlg = h("dialog", { class: "overlay ui-picker", "aria-labelledby": tid, "data-kind": kind });
  let anchor = null;
  const input = h("input", { class: "input", id: fid, type: "search", enterkeyhint: "search", autocomplete: "off", spellcheck: "false" });
  const none = h("p", { class: "ui-picker-none muted", hidden: true });
  const list = h("div", { class: "ui-picker-list" });
  for (const gp of groups) {
    const gid = uid("pg");
    list.append(
      h(
        "section",
        { class: "ui-picker-group", "aria-labelledby": gid },
        h("h3", { id: gid }, gp.group),
        h(
          "ul",
          null,
          gp.items.map((it) =>
            h(
              "li",
              { "data-q": pickerSearchText(it, gp.group) },
              h("button", { type: "button", class: "ui-pick", onclick: () => pick(it) }, h("span", { class: "ui-pick-label" }, it.label), it.about ? h("span", { class: "ui-pick-about" }, firstSentence(it.about)) : null, it.note ? h("span", { class: "ui-pick-about" }, it.note) : null),
            ),
          ),
        ),
      ),
    );
  }
  input.addEventListener("input", () => {
    const q = input.value.trim().toLowerCase();
    let shown = 0;
    for (const sec of list.children) {
      let n = 0;
      for (const li of sec.querySelectorAll("li")) {
        const ok = !q || li.dataset.q.includes(q);
        li.hidden = !ok;
        if (ok) n++;
      }
      sec.hidden = !n;
      shown += n;
    }
    none.hidden = !!shown;
    none.textContent = shown ? "" : "No " + noun + " matches \u201c" + input.value.trim() + "\u201d.";
  });
  dlg.append(
    h("div", { class: "ui-picker-head" }, h("h2", { id: tid }, o.title || (kind === "step" ? "Add step" : "Add condition")), h("button", { type: "button", class: "btn btn-quiet", onclick: () => close() }, icon("x"), "Close")),
    h("div", { class: "field ui-picker-filter" }, h("label", { for: fid }, "Filter " + noun + "s"), input),
    none,
    list,
  );
  // The scrim is the dialog element itself, outside its box: a click there closes it.
  dlg.addEventListener("click", (e) => {
    if (e.target !== dlg) return;
    const r = dlg.getBoundingClientRect();
    if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) close();
  });
  function close(refocus) {
    if (dlg.open) dlg.close();
    if (refocus !== false && anchor) anchor.focus();
    if (dlg.dataset.temp) dlg.remove();
  }
  function pick(it) {
    const target = anchor || dlg;
    close();
    emit(target, "bap:pick", it.module ? { kind, module: it.module } : { kind, key: it.key });
  }
  dlg.addEventListener("keydown", (e) => {
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      close();
    }
  });
  dlg.addEventListener("cancel", (e) => {
    e.preventDefault();
    close();
  });
  dlg.openFrom = (btn) => {
    anchor = btn;
    if (!dlg.isConnected) {
      dlg.dataset.temp = "1";
      document.body.append(dlg);
    }
    dlg.showModal();
    input.focus();
  };
  return dlg;
}

/** The Add step button: opens the picker, then sends bap:add-step. */
export function addStepButton(o) {
  const btn = h("button", { type: "button", class: "btn ui-addstep", disabled: o.disabled || null, "aria-haspopup": "dialog" }, icon("plus"), "Add step");
  btn.addEventListener("click", () => picker({ kind: "step", schema: o.schema, labels: o.labels }).openFrom(btn));
  btn.addEventListener("bap:pick", (e) => {
    if (e.detail.kind !== "step") return;
    e.stopPropagation();
    emit(btn, "bap:add-step", { kind: e.detail.module.kind, module: e.detail.module.name });
  });
  return btn;
}

export { conditionSummary, blockTitle, humanize, num, cap };
