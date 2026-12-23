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

import { isReference, isSecret, lines, opsForChange, rowFields, same, valueNote } from "../model.js";
import { emit, h, icon, uid, vh } from "./core.js";

const cap = (t) => String(t).charAt(0).toUpperCase() + String(t).slice(1);
const pathKey = (path) => JSON.stringify(path);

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
  const ids = { hint: id + "-h", err: id + "-e", warn: id + "-w", note: id + "-n" };
  const disabled = !!(o.disabled || o.readonly);
  const wrap = h("div", { class: "field ui-field", "data-key": f.key, "data-type": f.control, "data-path": pathKey(f.path) });
  let control = null;
  let errEl = null;
  let showing = false;
  let lastInvalid = null;
  let current = f.value;
  let demanded = false;
  let lines_ = { defaultEl: null, runningEl: null };

  const hint = h("p", { class: "hint", id: ids.hint, hidden: f.hint ? null : true }, f.hint || "");
  const describe = (err) => describedBy(err ? ids.err : null, f.hint ? ids.hint : null, f.warning ? ids.warn : null, ids.note);

  function showError(msg) {
    if (!errEl) {
      errEl = h("p", { class: "field-error", id: ids.err });
      control.after(errEl);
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
        h("span", null, h("span", { class: "muted" }, "Default: "), showValue(f, f.default)),
        h("button", { type: "button", class: "btn btn-quiet ui-keep-on", onclick: reset }, icon("undo"), "Reset", vh(" " + f.label)),
      );
      (lines_.runningEl ? lines_.runningEl.before(lines_.defaultEl) : wrap.append(lines_.defaultEl));
    } else if (!showDefault && lines_.defaultEl) {
      lines_.defaultEl.remove();
      lines_.defaultEl = null;
    }
  };

  function setControl(v) {
    if (f.control === "bool") {
      control.checked = !!v;
      wordEl.textContent = v ? "On" : "Off";
    } else if (f.control === "select") {
      const i = f.options.findIndex((x) => same(x.value, v));
      if (i >= 0) control.selectedIndex = i;
    } else if (f.control === "list") {
      control.value = (v || []).join("\n");
      control.rows = Math.max(2, (v || []).length);
    } else control.value = v == null ? "" : String(v);
  }

  // A typed value is checked, and only a valid one goes out as an op.
  function typed(raw) {
    const r = opsForChange(f, raw, o.labels);
    if (r.error) {
      lastInvalid = r.error;
      emit(wrap, "bap:invalid", { field: f, raw, error: r.error });
      if (showing) showError(r.error);
      return;
    }
    lastInvalid = null;
    if (showing) clearError();
    current = r.value === undefined ? (f.control === "list" ? [] : f.control === "bool" ? false : "") : r.value;
    refreshNote();
    setLines();
    emit(wrap, "bap:ops", { field: f, ops: r.ops, value: r.value });
  }
  function reset() {
    setControl(f.default);
    if (f.written) {
      current = f.default;
      lastInvalid = null;
      if (showing) clearError();
      refreshNote();
      setLines();
      emit(wrap, "bap:ops", { field: f, ops: [{ op: "unset", path: f.path }], value: undefined });
    } else typed(f.default);
    if (control && !control.hidden) control.focus();
  }

  const common = { id, "aria-describedby": describe(false), disabled: disabled || null };
  let wordEl = null;
  if (f.control === "bool") {
    const nameId = id + "-name";
    wordEl = h("span", { class: "ui-switch-word", "aria-hidden": "true" }, f.value ? "On" : "Off");
    control = h("input", { type: "checkbox", role: "switch", "aria-labelledby": nameId, ...common });
    control.checked = !!f.value;
    control.addEventListener("change", () => {
      wordEl.textContent = control.checked ? "On" : "Off";
      typed(control.checked);
    });
    wrap.classList.add("ui-field-switch");
    wrap.append(h("label", { class: "switch ui-switch-row", for: id }, h("span", { class: "ui-switch-label", id: nameId }, f.label), h("span", { class: "ui-switch-ctl" }, control, wordEl)));
  } else {
    if (f.control === "number") {
      control = h("input", { class: "input ui-input-num", type: "text", inputmode: "decimal", autocomplete: "off", spellcheck: "false", ...common });
      control.value = f.value === "" || f.value == null ? "" : String(f.value);
      control.addEventListener("input", () => typed(control.value));
    } else if (f.control === "secret") {
      control = secretControl();
    } else if (f.control === "select") {
      control = h("select", { class: "select", ...common }, f.options.map((x) => h("option", { value: String(x.value) }, x.label)));
      const i = f.options.findIndex((x) => same(x.value, f.value));
      control.selectedIndex = i >= 0 ? i : 0;
      control.addEventListener("change", () => typed(f.options[control.selectedIndex].value));
    } else if (f.control === "list") {
      control = h("textarea", { class: "textarea", rows: String(Math.max(2, (f.value || []).length)), spellcheck: "false", ...common });
      control.value = (f.value || []).join("\n");
      control.addEventListener("input", () => typed(lines(control.value)));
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
    wrap.append(control);
  }

  // A secret is typed here and never shown. Stored: "Set" (or its reference), with Replace; none stored: the empty
  // input at once. An empty input keeps what is stored. "Enter this again" replaces "Set" when the address changed.
  function secretControl() {
    const had = isSecret(f.value) || (typeof f.value === "string" && f.value !== "");
    const input = h("input", { class: "input mono", type: "password", value: "", autocomplete: "new-password", spellcheck: "false", ...common });
    input.addEventListener("input", () => {
      if (input.value === "") {
        if (had && !demanded) {
          lastInvalid = null;
          emit(wrap, "bap:secret", { field: f, filled: false });
        }
        return;
      }
      current = input.value;
      emit(wrap, "bap:ops", { field: f, ops: [{ op: "set", path: f.path, value: input.value }], value: input.value, secret: true });
      emit(wrap, "bap:secret", { field: f, filled: true });
    });
    if (had) {
      const stateText = h("span", { class: isReference(f.value) ? "ui-key" : null }, isSecret(f.value) ? "Set" : String(f.value));
      const replace = disabled ? null : h("button", { type: "button", class: "btn btn-quiet", "aria-expanded": "false" }, "Replace", vh(" " + f.label));
      const state = h("p", { class: "ui-secret-state" }, h("span", { class: "muted" }, "Stored: "), stateText, replace);
      input.hidden = true;
      if (replace) {
        replace.addEventListener("click", () => {
          const open = input.hidden;
          input.hidden = !open;
          replace.setAttribute("aria-expanded", String(open));
          replace.replaceChildren(open ? "Cancel" : "Replace", vh(" " + f.label));
          if (open) input.focus();
          else if (input.value) {
            input.value = "";
            emit(wrap, "bap:secret", { field: f, filled: false });
          }
        });
      }
      wrap.secretState = state;
      wrap.demand = () => {
        // The address this secret goes to changed: the stored one stays out of it until it is entered again.
        demanded = true;
        state.replaceChildren(h("span", { class: "ui-warn-line" }, icon("alert"), "Enter this again: the address changed."));
        input.hidden = false;
        wrap.setAttribute("data-demanded", "");
      };
      wrap.undemand = () => {
        demanded = false;
        wrap.removeAttribute("data-demanded");
        state.replaceChildren(h("span", { class: "muted" }, "Stored: "), stateText, replace);
        input.hidden = true;
        input.value = "";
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
      h("span", null, h("span", { class: "muted" }, "Running: "), showValue(f, f.running)),
      o.disabled ? null : h("button", { type: "button", class: "btn btn-quiet ui-keep-on", onclick: (e) => emit(e.currentTarget, "bap:revert", { field: f }) }, icon("undo"), "Revert", vh(" " + f.label)),
    );
    wrap.append(lines_.runningEl);
  }
  setLines();
  refreshNote();

  wrap.refreshNote = refreshNote;
  wrap.current = () => current;
  wrap.focusControl = () => control && !control.hidden && control.focus();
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
  if (o.register) o.register(wrap, f);
  return wrap;
}

function checksField(f, o) {
  const id = uid("f");
  const hintId = id + "-h";
  const disabled = !!(o.disabled || o.readonly);
  const chosen = new Set(f.value || []);
  const fs = h("fieldset", { class: "ui-fs field ui-field ui-checks", "data-key": f.key, "data-type": "checks", "data-path": pathKey(f.path), disabled: disabled || null, "aria-describedby": f.hint ? hintId : null }, h("legend", { class: "label" }, f.label));
  const boxes = h("div", { class: "ui-checks-list" });
  for (const opt of f.options) {
    const cid = uid("chk");
    const input = h("input", { type: "checkbox", id: cid, value: opt.value, checked: chosen.has(opt.value) ? true : null });
    input.addEventListener("change", () => {
      const v = f.options.filter((x) => boxes.querySelector('input[value="' + CSS.escape(String(x.value)) + '"]').checked).map((x) => x.value);
      const r = opsForChange(f, v, o.labels);
      emit(fs, "bap:ops", { field: f, ops: r.ops, value: r.value });
    });
    boxes.append(h("label", { class: "ui-check", for: cid }, input, h("span", null, opt.label)));
  }
  fs.append(boxes);
  if (f.hint) fs.append(h("p", { class: "hint", id: hintId }, f.hint));
  fs.current = () => [...boxes.querySelectorAll("input")].filter((i) => i.checked).map((i) => i.value);
  fs.refreshNote = () => {};
  fs.setOff = (off) => {
    for (const c of fs.querySelectorAll("input")) c.disabled = !!(off || disabled);
    fs.toggleAttribute("data-off", !!off);
  };
  if (f.changed && f.hasRunning && !o.readonly && !o.disabled) {
    fs.append(h("p", { class: "ui-running" }, h("span", null, h("span", { class: "muted" }, "Running: "), showValue(f, f.running)), h("button", { type: "button", class: "btn btn-quiet ui-keep-on", onclick: (e) => emit(e.currentTarget, "bap:revert", { field: f }) }, icon("undo"), "Revert", vh(" " + f.label))));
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
 * it: set on one setting of a row, insertItem, deleteItem, moveItem.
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
  let rows = isMap ? Object.entries(f.value && typeof f.value === "object" ? f.value : {}).map(([k, v]) => ({ k, v })) : (f.rows || []).map((r) => r);
  const add = disabled ? null : h("button", { type: "button", class: "btn ui-set-add" }, icon("plus"), "Add " + noun);

  const send = (ops) => emit(fs, "bap:ops", { field: f, ops });
  function draw(focus) {
    list.replaceChildren(
      ...(rows.length
        ? rows.map((row, i) => {
            const rid = uid("row");
            const title = cap(noun) + " " + (i + 1);
            const body = isMap ? mapRow(row, i) : listRow(row, i);
            const tools = disabled
              ? []
              : [
                  !isMap ? h("button", { type: "button", class: "btn btn-quiet", disabled: i === 0 || null, onclick: () => move(i, i - 1) }, icon("up"), "Move up", vh(" " + (i + 1))) : null,
                  !isMap ? h("button", { type: "button", class: "btn btn-quiet", disabled: i === rows.length - 1 || null, onclick: () => move(i, i + 1) }, icon("down"), "Move down", vh(" " + (i + 1))) : null,
                  h("button", { type: "button", class: "btn btn-quiet ui-set-del", onclick: () => remove(i) }, icon("x"), "Delete " + noun, vh(" " + (i + 1))),
                ];
            return h("fieldset", { class: "ui-fs ui-set-row", "aria-labelledby": rid }, h("legend", { class: "visually-hidden" }, title), h("p", { class: "ui-set-row-head", id: rid, "aria-hidden": "true" }, title), body, h("div", { class: "ui-toolbar" }, tools));
          })
        : [h("p", { class: "muted ui-none" }, "No " + (noun.endsWith("y") ? noun.slice(0, -1) + "ie" : noun) + "s yet.")]),
    );
    if (focus != null) {
      const c = list.children[focus] && list.children[focus].querySelector("input, select, textarea");
      if (c) c.focus();
    }
  }
  function listRow(row, i) {
    const sub = rowFields(o, f, row, i);
    return sub.map((s) => fieldEl(s, { ...o, error: null }));
  }
  function mapRow(row, i) {
    const [kl, vl] = f.mapLabels;
    const key = h("input", { class: "input mono", type: "text", spellcheck: "false", autocomplete: "off", id: uid("k") });
    const val = h("input", { class: "input mono", type: "text", spellcheck: "false", autocomplete: "off", id: uid("v") });
    key.value = row.k;
    val.value = row.v == null ? "" : String(row.v);
    let was = row.k;
    key.addEventListener("input", () => {
      const next = key.value;
      if (next === was) return;
      const ops = [];
      if (was !== "") ops.push({ op: "unset", path: [...f.path, was] });
      if (next !== "" && !rows.some((r, j) => j !== i && r.k === next)) ops.push({ op: "set", path: [...f.path, next], value: row.v || "" });
      row.k = next;
      was = next;
      if (ops.length) send(ops);
    });
    val.addEventListener("input", () => {
      row.v = val.value;
      if (row.k !== "") send([{ op: "set", path: [...f.path, row.k], value: val.value }]);
    });
    return [h("div", { class: "field" }, h("label", { for: key.id }, kl), key), h("div", { class: "field" }, h("label", { for: val.id }, vl), val)];
  }
  // A row edit is a set on one setting of the row: its field already says the path (the row's index is in it).
  function remove(i) {
    const [gone] = rows.splice(i, 1);
    draw();
    if (isMap) {
      if (gone.k !== "") send([{ op: "unset", path: [...f.path, gone.k] }]);
    } else send([{ op: "deleteItem", path: f.path, index: i }]);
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
    fs.append(h("p", { class: "ui-running" }, h("span", null, h("span", { class: "muted" }, "Running: "), showValue(f, f.running)), h("button", { type: "button", class: "btn btn-quiet ui-keep-on", onclick: (e) => emit(e.currentTarget, "bap:revert", { field: f }) }, icon("undo"), "Revert", vh(" " + f.label))));
  }
  if (o.register) o.register(fs, f);
  return fs;
}
