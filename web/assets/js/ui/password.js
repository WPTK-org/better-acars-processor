// The password dialog of the forms. The program asks for the account password when a change writes what a session may not
// write alone: a value read from an environment variable or a file, a key file, a file that exists already. The dialog
// is a native modal dialog, like the draft bar's: it holds focus, Escape closes it, and focus goes back to where it was.
//
// The password is read from the box when "Save" is pressed and handed to the one caller that asked. The box is emptied when
// the dialog closes. It is kept in no module variable, no storage and no log, and the dialog is removed with its box.

import { accountAttrs, h, icon, uid } from "./core.js";

/**
 * Asks for the password. o: { text (the program's own sentence), setting (the form's words for the setting it is
 * about, never a config key), wrong (the sentence for a password the program refused, shown under the box), words
 * (labels.writes.password: title, label, save, cancel, empty) }.
 * Answers the password, or null when the person cancelled or closed the dialog. One dialog at a time: asked while one is
 * open, it answers null at once.
 */
export function askPassword(o) {
  const w = o.words || {};
  if (document.querySelector("dialog.ui-password")) return Promise.resolve(null);
  const opener = document.activeElement;
  return new Promise((resolve) => {
    const tid = uid("pwdlg");
    const id = uid("pwbox");
    const input = h("input", { id, class: "input", type: "password", name: "password", autocomplete: "current-password", spellcheck: "false", autocapitalize: "none", "aria-describedby": id + "-error" });
    const error = h("p", { class: "field-error", id: id + "-error", "aria-live": "polite", hidden: true });
    const say = (text) => {
      error.replaceChildren();
      error.hidden = !text;
      if (text) {
        error.append(icon("alert"), text);
        input.setAttribute("aria-invalid", "true");
      } else input.removeAttribute("aria-invalid");
    };
    let result = null;
    const cancel = h("button", { type: "button", class: "btn" }, w.cancel);
    const save = h("button", { type: "submit", class: "btn btn-primary" }, w.save);
    // Not shown and not in the tab order: it tells a password manager which account the password belongs to.
    const account = h("input", accountAttrs());
    const form = h(
      "form",
      { novalidate: true },
      account,
      h("div", { class: "field" }, h("label", { for: id }, w.label), input, error),
      h("div", { class: "ui-dialog-actions" }, cancel, save),
    );
    // The sentence and the setting are what the dialog is about: a screen reader reads them with its title.
    const said = [h("p", { id: tid + "-text" }, o.text), o.setting ? h("p", { class: "muted", id: tid + "-setting" }, o.setting) : null].filter(Boolean);
    const dlg = h("dialog", { class: "overlay ui-dialog ui-password", "aria-labelledby": tid, "aria-describedby": said.map((n) => n.getAttribute("id")).join(" ") }, h("h2", { id: tid }, w.title), ...said, form);
    cancel.addEventListener("click", () => dlg.close("cancel"));
    input.addEventListener("input", () => say(""));
    form.addEventListener("submit", (event) => {
      event.preventDefault();
      if (!input.value) {
        say(w.empty);
        input.focus();
        return;
      }
      result = input.value;
      dlg.close("save");
    });
    dlg.addEventListener("close", () => {
      input.value = "";
      dlg.remove();
      // The control that had focus can have been drawn again while the dialog was open.
      const back = opener && (opener.isConnected ? opener : opener.id ? document.getElementById(opener.id) : null);
      if (back && back.focus) back.focus();
      resolve(result);
    });
    say(o.wrong || "");
    document.body.append(dlg);
    dlg.showModal();
    input.focus();
  });
}
