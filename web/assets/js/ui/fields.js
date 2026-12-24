// The controls of a form: one function per kind of setting (switch, number, text, secret, choice, list, boxes, rows of
// objects, a map, a group of parts). A field is described by model.js (fieldsFor); this file draws it and says what the
// person did. It never sends anything: it dispatches events that bubble from the field and the page decides.
//
//   bap:ops      { field, ops }        a valid change, as ops for the draft (set, unset, insertItem, deleteItem, moveItem)
//   bap:invalid  { field, raw, error } a typed value that is not valid: no op, the draft keeps its last valid value
//   bap:revert   { field }             "Revert" on a field that differs from the running config
//
// Every sentence a person reads comes from labels.json or from the field's own words. Text goes in through
// textContent only. A control carries its label, its hint, its note and its error in aria-describedby.

import { applyOpIn, isReference, isSecret, lines, mapDiff, pluralOf, rowFields, same, secretBox, storedText, trackWrites, valueNote } from "../model.js";
import { emit, h, icon, uid, vh } from "./core.js";
import { fill } from "../store.js";

const cap = (t) => String(t).charAt(0).toUpperCase() + String(t).slice(1);
const pathKey = (path) => JSON.stringify(path);
/** A sentence of the form from labels.json (words). */
const say = (labels, key, vars) => fill((labels && labels.words && labels.words[key]) || key, vars || {});

/** A value as the "Running:" and "Default:" lines say it. */
export function showValue(f, v) {
  if (isSecret(v)) return "Set";
  if (v === "" || v == null || (Array.isArray(v) && !v.length)) return "Empty";
  if (typeof v === "boolean") return v ? "On" : "Off";
  if (f.control === "select" || f.control === "checks") {
    const word = (x) => (f.options.find((o) => o.value === x) || { label: String(x) }).label;
    return Array.isArray(v) ? v.map(word).join(", ") : word(v);
  }
  if (Array.isArray(v)) return v.every((x) => typeof x !== "object") ? v.join(", ") : v.length + (v.length === 1 ? " entry" : " entries");
  if (typeof v === "object") return Object.keys(v).length + " entries";
  return String(v);
}

/**
 * Draws one field. o: { labels, disabled, readonly, sibling(name), register(wrap, f), error (held invalid text), raw }.
 * Returns the element, which has demand(), setOff(off), refreshNote(), current() and focusControl().
 */
export function fieldEl(f, o) {
  const el = builtField(f, o);
  // A form section may ask for one more control under a field (o.extra(f, el, o) returns an element or null).
  const extra = o.extra ? o.extra(f, el, o) : null;
  if (extra) el.append(extra);
  return el;
}

function builtField(f, o) {
  switch (f.control) {
    case "rows":
    case "map":
      return rowsField(f, o);
    case "group":
      return groupField(f, o);
    case "checks":
      return checksField(f, o);
    default:
      return simpleField(f, o);
  }
}

function describedBy(...ids) {
  return ids.filter(Boolean).join(" ") || null;
}

function simpleField(f, o) {
  const id = uid("f");
  const ids = { hint: id + "-h", err: id + "-e", warn: id + "-w", note: id + "-n", demand: id + "-d" };
  const disabled = !!(o.disabled || o.readonly);
  const wrap = h("div", { class: "field ui-field", "data-key": f.key, "data-type": f.control, "data-path": pathKey(f.path) });
  let control = null;
  let errEl = null;
  let showing = false;
  let lastInvalid = null;
  let current = f.value;
  let demanded = false;
  const tracker = trackWrites(f, o.labels);
  let lines_ = { defaultEl: null, runningEl: null };
  // What the file has in a switch or a number box that neither can show: a reference, or what the program cannot read.
  // It is shown as written, and the control only after Replace, so a switch never says On or Off for it.
  const unfit = f.control === "bool" ? f.value != null && f.value !== "" && typeof f.value !== "boolean" : f.control === "number" && isSecret(f.value);
  let unfitEl = null;
  // A value that is none of the choices stands first, as it is written ("Choose one" for none), and cannot be chosen again:
  // the first real choice would look like one that was made.
  const choices = f.control !== "select" || f.options.some((x) => same(x.value, f.value)) ? f.options : [{ value: f.value, label: f.value === "" || f.value == null ? say(o.labels, "chooseOne") : showValue(f, f.value), none: true }, ...f.options];

  const hint = h("p", { class: "hint", id: ids.hint, hidden: f.hint ? null : true }, f.hint || "");
  const describe = (err) => describedBy(err ? ids.err : null, f.hint ? ids.hint : null, f.warning ? ids.warn : null, demanded ? ids.demand : null, ids.note);

  function showError(msg) {
    if (!errEl) {
      errEl = h("p", { class: "field-error", id: ids.err });
      (unfitEl || control).after(errEl);
    }
    errEl.replaceChildren(icon("alert"), msg);
    wrap.setAttribute("data-invalid", "");
    control.setAttribute("aria-invalid", "true");
    control.setAttribute("aria-describedby", describe(true));
    showing = true;
  }
  function clearError() {
    if (errEl) {
      errEl.remove();
      errEl = null;
    }
    wrap.removeAttribute("data-invalid");
    control.removeAttribute("aria-invalid");
    control.setAttribute("aria-describedby", describe(false));
    showing = false;
  }

  // The note a chosen value carries (a warning, for one). Announced politely when it appears.
  const noteEl = h("p", { class: "ui-field-slot", id: ids.note, "aria-live": "polite" });
  function refreshNote() {
    const n = valueNote(o.labels, f.labelKey.slice(0, f.labelKey.lastIndexOf(".")), f.key, typeof current === "string" ? current : "", o.sibling || null);
    if (!n) {
      noteEl.replaceChildren();
      return;
    }
    const mark = n.kind === "warning" ? "alert" : "info";
    noteEl.replaceChildren(icon(mark), h("span", null, n.text));
  }

  const setLines = () => {
    const showDefault = f.hasDefault && f.control !== "secret" && !disabled && !o.readonly && !same(current, f.default) && !(f.control === "text" && current === "" && f.default === "");
    if (showDefault && !lines_.defaultEl) {
      lines_.defaultEl = h(
        "p",
        { class: "ui-running ui-default" },
        h("span", null, h("span", { class: "muted" }, say(o.labels, "default") + " "), showValue(f, f.default)),
        h("button", { type: "button", class: "btn btn-quiet ui-keep-on", onclick: reset }, icon("undo"), say(o.labels, "reset"), vh(" " + f.label)),
      );
      (lines_.runningEl ? lines_.runningEl.before(lines_.defaultEl) : wrap.append(lines_.defaultEl));
    } else if (!showDefault && lines_.defaultEl) {
      lines_.defaultEl.remove();
      lines_.defaultEl = null;
    }
  };

  function setControl(v) {
    showControl();
    if (f.control === "bool") {
      control.checked = v === true;
      wordEl.textContent = v === true ? "On" : "Off";
    } else if (f.control === "select") {
      const i = choices.findIndex((x) => same(x.value, v));
      if (i >= 0) control.selectedIndex = i;
    } else if (f.control === "list") {
      control.value = (v || []).join("\n");
      control.rows = Math.max(2, (v || []).length);
    } else control.value = v == null ? "" : String(v);
  }

  // A typed value is checked, and only a valid one goes out as an op.
  function apply(r, raw, shown) {
    if (r.error) {
      lastInvalid = r.error;
      emit(wrap, "bap:invalid", { field: f, raw, error: r.error });
      if (showing) showError(r.error);
      return;
    }
    lastInvalid = null;
    if (showing) clearError();
    current = shown;
    refreshNote();
    setLines();
    emit(wrap, "bap:ops", { field: f, ops: r.ops, value: r.value, secret: demanded || undefined });
  }
  function typed(raw) {
    // An address changed: what was stored is entered again, and a box not yet filled sends nothing.
    if (demanded && (raw === "" || raw == null)) return;
    const r = tracker.change(raw);
    apply(r, raw, r.value === undefined ? (f.control === "list" ? [] : f.control === "bool" ? false : "") : r.value);
  }
  // The setting is not written any more unless the running config writes it: the next change must not unset what is not there.
  function revert(btn) {
    emit(btn, "bap:revert", { field: f, settled: tracker.revert(f.runningWritten) });
  }
  function reset() {
    setControl(f.default);
    apply(tracker.reset(), f.default, f.default);
    if (control && !control.hidden) control.focus();
  }

  const common = { id, "aria-describedby": describe(false), disabled: disabled || null };
  let wordEl = null;
  let body = null; // the control with what is on its line
  const holder = unfit ? h("div") : null;
  function showControl() {
    if (!unfitEl) return;
    unfitEl = null;
    holder.replaceChildren(body);
  }
  if (f.control === "bool") {
    const nameId = id + "-name";
    wordEl = h("span", { class: "ui-switch-word", "aria-hidden": "true" }, f.value === true ? "On" : "Off");
    control = h("input", { type: "checkbox", role: "switch", "aria-labelledby": nameId, ...common });
    control.checked = f.value === true;
    control.addEventListener("change", () => {
      wordEl.textContent = control.checked ? "On" : "Off";
      typed(control.checked);
    });
    wrap.classList.add("ui-field-switch");
    body = h("label", { class: "switch ui-switch-row", for: id }, h("span", { class: "ui-switch-label", id: nameId }, f.label), h("span", { class: "ui-switch-ctl" }, control, wordEl));
    if (unfit) wrap.append(h("span", { class: "label" }, f.label));
  } else {
    if (f.control === "number") {
      control = h("input", { class: "input ui-input-num", type: "text", inputmode: "decimal", autocomplete: "off", spellcheck: "false", ...common });
      control.value = f.value === "" || f.value == null ? "" : String(f.value);
      control.addEventListener("input", () => typed(control.value));
    } else if (f.control === "secret") {
      control = secretControl();
    } else if (f.control === "select") {
      control = h("select", { class: "select", ...common }, choices.map((x) => h("option", { value: x.none ? "" : String(x.value), disabled: x.none || null }, x.label)));
      control.selectedIndex = choices.findIndex((x) => same(x.value, f.value));
      control.addEventListener("change", () => typed(choices[control.selectedIndex].value));
    } else if (f.control === "list") {
      control = h("textarea", { class: "textarea", rows: String(Math.max(2, (f.value || []).length)), spellcheck: "false", ...common });
      control.value = (f.value || []).join("\n");
      control.addEventListener("input", () => typed(lines(control.value, f.labelKey)));
    } else if (f.control === "longtext") {
      control = h("textarea", { class: "textarea ui-longtext", rows: "4", spellcheck: "true", ...common });
      control.value = f.value == null ? "" : String(f.value);
      control.addEventListener("input", () => typed(control.value));
    } else {
      control = h("input", { class: "input mono", type: "text", spellcheck: "false", autocomplete: "off", ...common });
      control.value = f.value == null ? "" : String(f.value);
      control.addEventListener("input", () => typed(control.value));
    }
    wrap.append(h("label", { for: id }, f.label));
    if (wrap.secretState) wrap.append(wrap.secretState);
    body = control;
  }
  wrap.append(holder || body);
  if (unfit) {
    // A switch that is replaced is off, in the draft as well.
    const replace = disabled ? null : h("button", { type: "button", class: "btn btn-quiet", onclick: () => {
      setControl(f.control === "bool" ? false : "");
      if (f.control === "bool") typed(false);
      control.focus();
    } }, say(o.labels, "replace"), vh(" " + f.label));
    unfitEl = h("p", { class: "ui-secret-state" }, h("span", { class: "muted" }, say(o.labels, "stored") + " "), h("span", { class: isSecret(f.value) ? null : "ui-key" }, isSecret(f.value) ? say(o.labels, "set") : String(f.value)), replace);
    holder.append(unfitEl);
  }

  // A secret is typed here and never shown. Stored: "Set" (or its reference), with Replace; none stored: the empty
  // input at once. An empty input keeps what is stored. "Enter this again" replaces "Set" when the address changed.
  // What is typed goes out once, when the box is left, and never while it is only part of a secret; emptying the box
  // or Cancel takes back what went out: the stored value returns when there was one, else the setting is taken out.
  // A list of secrets is the same with one box for all of them: how many are stored, and its lines in their place.
  function secretControl() {
    const values = [].concat(f.value ?? []).filter((v) => v !== "");
    const had = values.length > 0;
    const input = f.many
      ? h("textarea", { class: "textarea", rows: "2", autocomplete: "off", spellcheck: "false", ...common })
      : h("input", { class: "input mono", type: "password", value: "", autocomplete: "new-password", spellcheck: "false", ...common });
    const box = secretBox(had, f.path);
    let known = ""; // the text the page was told of
    let carried = false; // the text was typed in the box that stood here before: it has no change event of its own
    let gone = false; // another box stands here now
    function takeBack() {
      known = "";
      const r = box.clear();
      if (!r.takeBack) return;
      current = f.value;
      emit(wrap, "bap:secret", { field: f, filled: false, ops: r.ops });
    }
    // Typing over a refused value takes its error away at once, as in every other box.
    input.addEventListener("input", () => {
      if (!showing) return;
      lastInvalid = null;
      clearError();
    });
    function leave() {
      if (gone) return;
      known = input.value;
      carried = false;
      const entered = f.many ? lines(input.value, f.labelKey) : input.value;
      if (!entered.length) {
        takeBack();
        return;
      }
      current = entered;
      const r = box.leave(entered);
      emit(wrap, "bap:ops", { field: f, ops: r.ops, value: r.value, secret: true });
    }
    input.addEventListener("change", leave);
    // A window that loses focus is not a box that is left.
    input.addEventListener("blur", () => {
      if (carried && document.activeElement !== input) leave();
    });
    let show = (open) => (input.hidden = !open);
    /** Is there text in the box that the page was not told of? */
    wrap.typesSecret = () => !gone && input.value !== "" && input.value !== known;
    // The page draws the setting again: text that is still being typed goes along, and leaving this box tells nothing more.
    wrap.takeTyped = () => {
      if (!wrap.typesSecret()) return null;
      gone = true;
      return { text: input.value, start: input.selectionStart, end: input.selectionEnd };
    };
    /** Puts it in this box. false when nothing can be typed here. */
    wrap.giveTyped = (typed) => {
      if (disabled) return false;
      show(true);
      input.value = typed.text;
      carried = true;
      input.focus({ preventScroll: true });
      input.setSelectionRange(typed.start, typed.end);
      return true;
    };
    wrap.stored = () => had && !demanded && input.value === "";
    if (had) {
      const kept = values.some(isSecret);
      const counted = f.many && kept;
      const stateText = h("span", { class: kept ? null : "ui-key" }, counted ? say(o.labels, "storedCount", { n: values.length }) : kept ? storedText(f.value, say(o.labels, "set")) : values.join(", "));
      const replace = disabled ? null : h("button", { type: "button", class: "btn btn-quiet", "aria-expanded": "false" }, say(o.labels, "replace"), vh(" " + f.label));
      const stored = () => [counted ? null : h("span", { class: "muted" }, say(o.labels, "stored") + " "), stateText, replace];
      const state = h("p", { class: "ui-secret-state" }, stored());
      input.hidden = true;
      if (replace) {
        const closed = show;
        show = (open) => {
          closed(open);
          replace.setAttribute("aria-expanded", String(open));
          replace.replaceChildren(open ? say(o.labels, "cancel") : say(o.labels, "replace"), vh(" " + f.label));
        };
        replace.addEventListener("click", () => {
          const open = input.hidden;
          show(open);
          if (open) input.focus();
          else {
            input.value = "";
            takeBack();
          }
        });
      }
      wrap.secretState = state;
      wrap.demand = () => {
        // The address this secret goes to changed: the stored one stays out of it until it is entered again.
        demanded = true;
        state.replaceChildren(h("span", { class: "ui-warn-line", id: ids.demand }, icon("alert"), say(o.labels, "enterAgain")));
        input.hidden = false;
        input.setAttribute("aria-describedby", describe(false));
        wrap.setAttribute("data-demanded", "");
      };
      wrap.undemand = () => {
        demanded = false;
        box.forget();
        wrap.removeAttribute("data-demanded");
        state.replaceChildren(...stored().filter(Boolean));
        const typing = wrap.typesSecret(); // the person is still in the box: it stays, with its text
        if (!typing) input.value = known = "";
        show(typing);
        input.setAttribute("aria-describedby", describe(false));
      };
    }
    return input;
  }

  control.addEventListener("blur", () => {
    if (lastInvalid) showError(lastInvalid);
  });
  control.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && control.tagName === "INPUT" && lastInvalid) showError(lastInvalid);
  });
  wrap.append(hint);
  if (f.warning) wrap.append(h("p", { class: "ui-warn", id: ids.warn }, icon("alert"), h("span", null, f.warning)));
  wrap.append(noteEl);
  control.setAttribute("aria-describedby", describe(false));
  if (o.error) {
    lastInvalid = o.error;
    showError(o.error);
  }
  if (f.changed && f.hasRunning && !o.readonly) {
    lines_.runningEl = h(
      "p",
      { class: "ui-running" },
      h("span", null, h("span", { class: "muted" }, say(o.labels, "running") + " "), showValue(f, f.running)),
      o.disabled ? null : h("button", { type: "button", class: "btn btn-quiet ui-keep-on", onclick: (e) => revert(e.currentTarget) }, icon("undo"), say(o.labels, "revert"), vh(" " + f.label)),
    );
    wrap.append(lines_.runningEl);
  }
  setLines();
  refreshNote();

  wrap.refreshNote = refreshNote;
  wrap.current = () => current;
  wrap.focusControl = () => {
    const at = unfitEl ? unfitEl.querySelector("button") : control;
    if (at && !at.hidden) at.focus();
  };
  // The page shows a change that is not in the draft (queued, refused, held) in the box again after it draws the step.
  if (f.control !== "secret") {
    wrap.preset = (v = f.default ?? (f.control === "list" ? [] : "")) => {
      setControl(v);
      current = v;
      tracker.pending();
      refreshNote();
      setLines();
    };
  }
  wrap.setError = (text) => {
    if (text) {
      lastInvalid = text;
      showError(text);
    } else if (showing) {
      lastInvalid = null;
      clearError();
    }
  };
  wrap.setHint = (text) => {
    hint.textContent = text || "";
    hint.hidden = !text;
  };
  wrap.setOff = (off) => {
    for (const c of wrap.querySelectorAll("input, select, textarea, button:not(.ui-keep-on)")) c.disabled = !!(off || disabled);
    wrap.toggleAttribute("data-off", !!off);
  };
  // A value read from an environment variable or a file is shown as it is written and can be replaced by a plain value.
  // When the address it goes to changes, it has to be entered again, like a secret.
  if ((f.control === "text" || f.control === "longtext") && isReference(f.value)) {
    const warn = h("p", { class: "ui-warn-line", id: ids.demand }, icon("alert"), say(o.labels, "enterAgain"));
    wrap.stored = () => !demanded && isReference(current);
    wrap.demand = () => {
      demanded = true;
      control.value = "";
      current = "";
      control.before(warn);
      control.setAttribute("aria-describedby", describe(showing));
      wrap.setAttribute("data-demanded", "");
    };
    wrap.undemand = () => {
      demanded = false;
      control.value = String(f.value);
      current = f.value;
      warn.remove();
      control.setAttribute("aria-describedby", describe(showing));
      wrap.removeAttribute("data-demanded");
    };
  }
  if (o.register) o.register(wrap, f);
  return wrap;
}

/**
 * A setting that matters only beside another one (labels.dependsOn) is off, and says why, while that one has another
 * value. el and dep are the elements of the two; off: it is off anyway.
 */
export function syncOffUnless(f, el, dep, off = false) {
  const idle = !same(dep && dep.current ? dep.current() : undefined, f.offUnless.value);
  if (el.setOff) el.setOff(off || idle);
  if (el.setHint) el.setHint(idle ? f.offUnless.why : f.hint);
}

/**
 * Shows a change that is not in the draft (waiting, refused, held) in its place again, after the fields were drawn from
 * the draft: in the box of its setting, or in the list or map that the setting is a row of. fieldFor(path) gives the
 * element of a setting, or nothing.
 */
export function showUnsent(fieldFor, op) {
  const rows = op.path.map((_, i) => fieldFor(op.path.slice(0, i + 1))).find((w) => w && w.presetIn);
  const own = fieldFor(op.path);
  if (rows) rows.presetIn(op);
  else if (own && own.preset) own.preset(op.value); // an unset has none: the box is as the setting is when the file does not write it
}

function checksField(f, o) {
  const id = uid("f");
  const hintId = id + "-h";
  const disabled = !!(o.disabled || o.readonly);
  // The program compares kinds and emergency statuses without case. A value that has no box gets one, as it is written:
  // it is not dropped by a click on another.
  const folded = (v) => String(v).toLowerCase();
  const value = Array.isArray(f.value) ? f.value : [];
  const options = [...f.options, ...value.filter((v) => !f.options.some((x) => folded(x.value) === folded(v))).map((v) => ({ value: v, label: String(v) }))];
  const chosen = new Set(value.map(folded));
  const tracker = trackWrites(f, o.labels);
  const fs = h("fieldset", { class: "ui-fs field ui-field ui-checks", "data-key": f.key, "data-type": "checks", "data-path": pathKey(f.path), disabled: disabled || null, "aria-describedby": f.hint ? hintId : null }, h("legend", { class: "label" }, f.label));
  const boxes = h("div", { class: "ui-checks-list" });
  for (const opt of options) {
    const cid = uid("chk");
    const input = h("input", { type: "checkbox", id: cid, value: opt.value, checked: chosen.has(folded(opt.value)) ? true : null });
    input.addEventListener("change", () => {
      const v = options.filter((x) => boxes.querySelector('input[value="' + CSS.escape(String(x.value)) + '"]').checked).map((x) => x.value);
      const r = tracker.change(v);
      emit(fs, "bap:ops", { field: f, ops: r.ops, value: r.value });
    });
    boxes.append(h("label", { class: "ui-check", for: cid }, input, h("span", null, opt.label)));
  }
  fs.append(boxes);
  if (f.hint) fs.append(h("p", { class: "hint", id: hintId }, f.hint));
  fs.preset = (v = f.default ?? []) => {
    for (const i of boxes.querySelectorAll("input")) i.checked = v.some((x) => folded(x) === folded(i.value));
    tracker.pending();
  };
  fs.current = () => [...boxes.querySelectorAll("input")].filter((i) => i.checked).map((i) => i.value);
  fs.refreshNote = () => {};
  fs.setOff = (off) => {
    for (const c of fs.querySelectorAll("input")) c.disabled = !!(off || disabled);
    fs.toggleAttribute("data-off", !!off);
  };
  if (f.changed && f.hasRunning && !o.readonly && !o.disabled) {
    fs.append(h("p", { class: "ui-running" }, h("span", null, h("span", { class: "muted" }, say(o.labels, "running") + " "), showValue(f, f.running)), h("button", { type: "button", class: "btn btn-quiet ui-keep-on", onclick: (e) => emit(e.currentTarget, "bap:revert", { field: f, settled: tracker.revert(f.runningWritten) }) }, icon("undo"), say(o.labels, "revert"), vh(" " + f.label))));
  }
  if (o.register) o.register(fs, f);
  return fs;
}

/** A part of an object with named parts (a similarity check, a model's sign-in): its fields in one labelled group. */
function groupField(f, o) {
  const id = uid("f");
  const fs = h("fieldset", { class: "ui-fs ui-group field ui-field", "data-key": f.key, "data-type": "group", "data-path": pathKey(f.path), disabled: o.disabled || o.readonly || null, "aria-describedby": f.hint ? id + "-h" : null }, h("legend", { class: "label" }, f.label));
  if (f.hint) fs.append(h("p", { class: "hint", id: id + "-h" }, f.hint));
  for (const sub of f.fields) fs.append(fieldEl(sub, o));
  fs.current = () => null;
  fs.refreshNote = () => {};
  fs.setOff = (off) => {
    for (const c of fs.querySelectorAll("input, select, textarea, button:not(.ui-keep-on)")) c.disabled = !!(off || o.disabled || o.readonly);
    fs.toggleAttribute("data-off", !!off);
  };
  if (o.register) o.register(fs, f);
  return fs;
}

/**
 * A list of objects (rows of small forms) or a map of names to text (rows of two inputs). Each row has Delete and, in
 * a list, Move up and Move down: the single-pointer alternative to dragging. Every edit goes out as the ops that make
 * it: set on one setting of a row, insertItem, deleteItem, moveItem. The rows are kept as the draft has them: an edit
 * inside a row is written back to it, so a row drawn again shows what was typed.
 */
function rowsField(f, o) {
  const id = uid("rows");
  const hintId = id + "-h";
  const disabled = !!(o.disabled || o.readonly);
  const isMap = f.control === "map";
  const noun = f.noun || "entry";
  const fs = h("fieldset", { class: "ui-fs field ui-field ui-rows", "data-key": f.key, "data-type": f.control, "data-path": pathKey(f.path), disabled: disabled || null, "aria-describedby": f.hint ? hintId : null }, h("legend", { class: "label" }, f.label));
  if (f.hint) fs.append(h("p", { class: "hint", id: hintId }, f.hint));
  const list = h("div", { class: "ui-set-rows" });
  // A map keeps its rows here, so a row whose name is not typed yet can stay on the page without being in the draft.
  const start = f.value && typeof f.value === "object" ? f.value : {};
  let rows = isMap ? Object.entries(start).map(([k, v]) => ({ k, v })) : (f.rows || []).map((r) => JSON.parse(JSON.stringify(r)));
  let sent = isMap ? Object.fromEntries(Object.entries(start).map(([k, v]) => [k, v == null ? "" : v])) : {};
  let duplicates = [];
  const add = disabled ? null : h("button", { type: "button", class: "btn ui-set-add" }, icon("plus"), say(o.labels, "addRow", { noun }));

  const send = (ops) => {
    if (ops.length) emit(fs, "bap:ops", { field: f, ops });
  };
  /** A map: the ops that make the draft hold what the rows say, and the error on a row that repeats a name. */
  function reconcile() {
    const r = mapDiff(f.path, sent, rows);
    sent = r.sent;
    duplicates = r.duplicates;
    list.querySelectorAll(".ui-set-row").forEach((el, i) => markDuplicate(el, duplicates.includes(i)));
    send(r.ops);
  }
  function markDuplicate(el, dup) {
    const input = el.querySelector("input");
    let err = el.querySelector(".field-error");
    if (dup && input) {
      if (!err) {
        err = h("p", { class: "field-error", id: uid("dup") });
        input.after(err);
      }
      err.replaceChildren(icon("alert"), say(o.labels, "duplicateName"));
      input.setAttribute("aria-invalid", "true");
      input.setAttribute("aria-describedby", err.id);
    } else {
      if (err) err.remove();
      if (input) {
        input.removeAttribute("aria-invalid");
        input.removeAttribute("aria-describedby");
      }
    }
  }
  function draw(focus) {
    list.replaceChildren(
      ...(rows.length
        ? rows.map((row, i) => {
            const rid = uid("row");
            const title = cap(noun) + " " + (i + 1);
            const body = isMap ? mapRow(row) : listRow(row, i);
            const tools = disabled
              ? []
              : [
                  !isMap ? h("button", { type: "button", class: "btn btn-quiet", disabled: i === 0 || null, onclick: () => move(i, i - 1) }, icon("up"), "Move up", vh(" " + (i + 1))) : null,
                  !isMap ? h("button", { type: "button", class: "btn btn-quiet", disabled: i === rows.length - 1 || null, onclick: () => move(i, i + 1) }, icon("down"), "Move down", vh(" " + (i + 1))) : null,
                  h("button", { type: "button", class: "btn btn-quiet ui-set-del", onclick: () => remove(i) }, icon("x"), say(o.labels, "deleteRow", { noun }), vh(" " + (i + 1))),
                ];
            return h("fieldset", { class: "ui-fs ui-set-row", "aria-labelledby": rid }, h("legend", { class: "visually-hidden" }, title), h("p", { class: "ui-set-row-head", id: rid, "aria-hidden": "true" }, title), body, h("div", { class: "ui-toolbar" }, tools));
          })
        : [h("p", { class: "muted ui-none" }, say(o.labels, "noRows", { plural: pluralOf(o.labels, noun) }))]),
    );
    if (isMap) list.querySelectorAll(".ui-set-row").forEach((el, i) => markDuplicate(el, duplicates.includes(i)));
    if (focus != null) {
      const c = list.children[focus] && list.children[focus].querySelector("input, select, textarea");
      if (c) c.focus();
    }
  }
  function listRow(row, i) {
    const sub = rowFields(o, f, row, i);
    return sub.map((s) => fieldEl(s, { ...o, error: null }));
  }
  function mapRow(row) {
    const [kl, vl] = f.mapLabels;
    const key = h("input", { class: "input mono", type: "text", spellcheck: "false", autocomplete: "off", id: uid("k") });
    const val = h("input", { class: "input mono", type: "text", spellcheck: "false", autocomplete: "off", id: uid("v") });
    key.value = row.k;
    val.value = row.v == null ? "" : String(row.v);
    key.addEventListener("input", () => {
      row.k = key.value;
      reconcile();
    });
    val.addEventListener("input", () => {
      row.v = val.value;
      reconcile();
    });
    return [h("div", { class: "field" }, h("label", { for: key.id }, kl), key), h("div", { class: "field" }, h("label", { for: val.id }, vl), val)];
  }
  // A change inside a row is written back to it, so the row drawn again (after Add, Delete or Move) shows it.
  list.addEventListener("bap:ops", (e) => {
    if (isMap) return;
    const { ops } = e.detail;
    const base = f.path.length;
    for (const op of ops) {
      if (!op.path || op.path.length <= base + 1 || !same(op.path.slice(0, base), f.path) || typeof op.path[base] !== "number") continue;
      const i = op.path[base];
      if (rows[i] === undefined) continue;
      if (op.op === "set" || op.op === "unset" || op.op === "insertItem" || op.op === "deleteItem" || op.op === "moveItem") rows[i] = applyOpIn(rows[i], op.path.slice(base + 1), op);
    }
  });
  function remove(i) {
    rows.splice(i, 1);
    draw();
    if (isMap) reconcile();
    else send([{ op: "deleteItem", path: f.path, index: i }]);
    if (add) add.focus();
    emit(fs, "bap:rows", { field: f });
  }
  function move(i, j) {
    if (j < 0 || j >= rows.length) return;
    [rows[i], rows[j]] = [rows[j], rows[i]];
    draw(j);
    send([{ op: "moveItem", path: f.path, from: i, to: j }]);
    emit(fs, "bap:rows", { field: f });
    const b = [...list.children[j].querySelectorAll(".ui-toolbar .btn")].find((x) => !x.disabled && /Move/.test(x.textContent));
    if (b) b.focus();
  }
  if (add) {
    add.addEventListener("click", () => {
      if (isMap) {
        rows.push({ k: "", v: "" });
        draw(rows.length - 1);
        return;
      }
      rows.push({});
      draw(rows.length - 1);
      send([{ op: "insertItem", path: f.path, index: rows.length - 1, value: {} }]);
      emit(fs, "bap:rows", { field: f });
    });
  }
  // An op on the list or the map, or on what is in it, that is not in the draft: the rows are drawn as they are with it.
  fs.presetIn = (op) => {
    const rel = op.path.slice(f.path.length);
    if (isMap) {
      sent = applyOpIn(sent, rel, op);
      rows = Object.entries(sent).map(([k, v]) => ({ k, v }));
    } else rows = applyOpIn(rows, rel, op);
    draw();
  };
  draw();
  fs.append(list);
  if (add) fs.append(add);
  fs.current = () => (isMap ? Object.fromEntries(rows.filter((r) => r.k !== "").map((r) => [r.k, r.v])) : rows);
  fs.refreshNote = () => {};
  fs.setOff = (off) => {
    for (const c of fs.querySelectorAll("input, select, textarea, button:not(.ui-keep-on)")) c.disabled = !!(off || disabled);
    fs.toggleAttribute("data-off", !!off);
  };
  if (f.changed && f.hasRunning && !o.readonly && !o.disabled) {
    fs.append(h("p", { class: "ui-running" }, h("span", null, h("span", { class: "muted" }, say(o.labels, "running") + " "), showValue(f, f.running)), h("button", { type: "button", class: "btn btn-quiet ui-keep-on", onclick: (e) => emit(e.currentTarget, "bap:revert", { field: f }) }, icon("undo"), say(o.labels, "revert"), vh(" " + f.label))));
  }
  if (o.register) o.register(fs, f);
  return fs;
}
