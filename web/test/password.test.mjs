// The password dialog over a stand-in for the document. Made-up words and a made-up password only.
import test from "node:test";
import assert from "node:assert/strict";
import { installDom, type, visibleText } from "./dom.mjs";

const words = { title: "Enter your password", label: "Password", save: "Save", cancel: "Cancel", empty: "Enter your password." };
const PW = "made-up-password";

const { askPassword } = await import("../assets/js/ui/password.js");

function open(o = {}) {
  installDom("http://127.0.0.1:15580/pipeline");
  const opener = document.createElement("input");
  opener.id = "typed";
  document.body.append(opener);
  opener.focus();
  const answer = askPassword({ text: "That file exists already.", setting: "Path in step 2 (Send to JSON lines)", words, ...o });
  const dlg = document.querySelector("dialog.ui-password");
  const submit = () => dlg.querySelector("form").dispatchEvent(new Event("submit", { cancelable: true }));
  return { answer, dlg, box: dlg.querySelector("input[type=password]"), opener, submit, save: dlg.querySelector("button[type=submit]"), cancel: dlg.querySelector("button[type=button]") };
}

test("the dialog says what the program says, then the setting, with one box and two buttons", async () => {
  const d = open();
  assert.equal(d.dlg.open, true);
  assert.match(d.dlg.className, /overlay/);
  const text = visibleText(d.dlg);
  assert.ok(text.indexOf("Enter your password") < text.indexOf("That file exists already.") && text.indexOf("That file exists already.") < text.indexOf("Path in step 2"));
  assert.equal(d.box.getAttribute("autocomplete"), "current-password");
  assert.equal(document.activeElement, d.box, "focus is in the box");
  const label = d.dlg.querySelector("label");
  assert.equal(label.textContent, "Password");
  assert.equal(label.getAttribute("for"), d.box.getAttribute("id"));
  assert.deepEqual([d.cancel.textContent, d.save.textContent], ["Cancel", "Save"]);
  // A user name for a password manager, out of sight.
  const account = d.dlg.querySelector("input[autocomplete=username]");
  assert.ok(account && account.getAttribute("tabindex") === "-1" && account.getAttribute("aria-hidden") === "true");
  d.cancel.click();
  await d.answer;
});

test("Save hands the password over, empties the box and gives focus back", async () => {
  const d = open();
  d.box.value = PW;
  d.submit();
  assert.equal(await d.answer, PW);
  assert.equal(d.box.value, "", "the box is emptied");
  assert.equal(document.querySelector("dialog.ui-password"), null, "the dialog is gone");
  assert.equal(document.activeElement, d.opener);
});

test("Cancel and Escape answer null", async () => {
  const a = open();
  a.box.value = PW;
  a.cancel.click();
  assert.equal(await a.answer, null);
  assert.equal(a.box.value, "");
  const b = open();
  b.box.value = PW;
  b.dlg.close(); // Escape closes the dialog without a value
  assert.equal(await b.answer, null);
  assert.equal(document.activeElement, b.opener);
});

test("an empty box does not save, and says so under the box", async () => {
  const d = open();
  d.submit();
  assert.equal(d.dlg.open, true);
  const error = d.dlg.querySelector(".field-error");
  assert.equal(error.hidden, false);
  assert.equal(error.textContent, "Enter your password.");
  assert.equal(d.box.getAttribute("aria-invalid"), "true");
  assert.match(d.box.getAttribute("aria-describedby"), new RegExp(error.getAttribute("id")));
  d.box.dispatchEvent(new Event("input"));
  assert.equal(error.hidden, true, "typing takes the sentence away");
  d.cancel.click();
  await d.answer;
});

test("a refused password is told under the box when the dialog is asked again", async () => {
  const d = open({ wrong: "That is not the password." });
  const error = d.dlg.querySelector(".field-error");
  assert.equal(error.textContent, "That is not the password.");
  assert.equal(d.box.getAttribute("aria-invalid"), "true");
  d.cancel.click();
  await d.answer;
});

test("one dialog at a time", async () => {
  const d = open();
  assert.equal(await askPassword({ text: "x", words }), null);
  assert.equal(document.querySelectorAll("dialog").length, 1);
  d.cancel.click();
  await d.answer;
});

test("the password is in no attribute and no text of the page", async () => {
  const d = open();
  const written = () => [document.body, ...document.querySelectorAll("*")].flatMap((e) => [e.textContent, ...e.getAttributeNames().map((k) => e.getAttribute(k))]).filter((text) => text.includes(PW));
  type(d.box, PW);
  assert.equal(d.box.value, PW);
  assert.deepEqual(written(), []);
  d.submit();
  await d.answer;
  assert.deepEqual(written(), []);
});

test("the dialog is described by the sentence and the setting", async () => {
  const d = open();
  const ids = d.dlg.getAttribute("aria-describedby").split(" ");
  assert.equal(ids.length, 2);
  const texts = ids.map((id) => document.getElementById(id).textContent);
  assert.deepEqual(texts, ["That file exists already.", "Path in step 2 (Send to JSON lines)"]);
  d.cancel.click();
  await d.answer;
});
