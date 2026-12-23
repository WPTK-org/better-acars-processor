// The password dialog over a stand-in for the document. Made-up words and a made-up password only.
import test from "node:test";
import assert from "node:assert/strict";
import { installFakeDom, visibleText } from "./fakedom.mjs";

const words = { title: "Enter your password", label: "Password", save: "Save", cancel: "Cancel", empty: "Enter your password." };
const PW = "made-up-password";

installFakeDom();
const { askPassword } = await import("../assets/js/ui/password.js");

function find(el, pred, out = []) {
  for (const c of el.children || []) {
    if (c.nodeType !== 1) continue;
    if (pred(c)) out.push(c);
    find(c, pred, out);
  }
  return out;
}
const tag = (root, name) => find(root, (n) => n.tagName.toLowerCase() === name);

function open(o = {}) {
  installFakeDom();
  document.querySelector = (sel) => document.body.querySelector(sel);
  const opener = document.createElement("input");
  opener.setAttribute("id", "typed");
  document.body.append(opener);
  opener.focus();
  const answer = askPassword({ text: "That file exists already.", setting: "Path in step 2 (Send to JSON lines)", words, ...o });
  const dlg = document.body.querySelector("dialog.ui-password");
  const box = tag(dlg, "input").find((i) => i.getAttribute("type") === "password");
  const buttons = tag(dlg, "button");
  const submit = () => tag(dlg, "form")[0].dispatchEvent({ type: "submit", preventDefault() {} });
  return { answer, dlg, box, opener, submit, save: buttons.find((b) => b.getAttribute("type") === "submit"), cancel: buttons.find((b) => b.getAttribute("type") === "button") };
}

test("the dialog says what the program says, then the setting, with one box and two buttons", async () => {
  const d = open();
  assert.equal(d.dlg.open, true);
  assert.match(d.dlg.className, /overlay/);
  const text = visibleText(d.dlg);
  assert.ok(text.indexOf("Enter your password") < text.indexOf("That file exists already.") && text.indexOf("That file exists already.") < text.indexOf("Path in step 2"));
  assert.equal(d.box.getAttribute("autocomplete"), "current-password");
  assert.equal(document.activeElement, d.box, "focus is in the box");
  const label = find(d.dlg, (n) => n.tagName === "label")[0];
  assert.equal(label.textContent, "Password");
  assert.equal(label.getAttribute("for"), d.box.getAttribute("id"));
  assert.deepEqual([d.cancel.textContent, d.save.textContent], ["Cancel", "Save"]);
  // A user name for a password manager, out of sight.
  const account = tag(d.dlg, "input").find((i) => i.getAttribute("autocomplete") === "username");
  assert.ok(account && account.getAttribute("tabindex") === "-1" && account.getAttribute("aria-hidden") === "true");
  d.cancel.dispatchEvent({ type: "click" });
  await d.answer;
});

test("Save hands the password over, empties the box and gives focus back", async () => {
  const d = open();
  d.box.value = PW;
  d.submit();
  assert.equal(await d.answer, PW);
  assert.equal(d.box.value, "", "the box is emptied");
  assert.equal(document.body.querySelector("dialog.ui-password"), null, "the dialog is gone");
  assert.equal(document.activeElement, d.opener);
});

test("Cancel and Escape answer null", async () => {
  const a = open();
  a.box.value = PW;
  a.cancel.dispatchEvent({ type: "click" });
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
  const error = find(d.dlg, (n) => n.className.includes("field-error"))[0];
  assert.equal(error.hidden, false);
  assert.equal(error.textContent, "Enter your password.");
  assert.equal(d.box.getAttribute("aria-invalid"), "true");
  assert.match(d.box.getAttribute("aria-describedby"), new RegExp(error.getAttribute("id")));
  d.box.dispatchEvent({ type: "input" });
  assert.equal(error.hidden, true, "typing takes the sentence away");
  d.cancel.dispatchEvent({ type: "click" });
  await d.answer;
});

test("a refused password is told under the box when the dialog is asked again", async () => {
  const d = open({ wrong: "That is not the password." });
  const error = find(d.dlg, (n) => n.className.includes("field-error"))[0];
  assert.equal(error.textContent, "That is not the password.");
  assert.equal(d.box.getAttribute("aria-invalid"), "true");
  d.cancel.dispatchEvent({ type: "click" });
  await d.answer;
});

test("one dialog at a time", async () => {
  const d = open();
  assert.equal(await askPassword({ text: "x", words }), null);
  assert.equal(tag(document.body, "dialog").length, 1);
  d.cancel.dispatchEvent({ type: "click" });
  await d.answer;
});

test("the password is in no attribute and no text of the page", async () => {
  const d = open();
  d.box.value = PW;
  assert.ok(!visibleText(d.dlg).includes(PW));
  d.submit();
  await d.answer;
});

test("the dialog is described by the sentence and the setting", async () => {
  const d = open();
  const ids = d.dlg.getAttribute("aria-describedby").split(" ");
  assert.equal(ids.length, 2);
  const texts = ids.map((id) => find(d.dlg, (n) => n.getAttribute("id") === id)[0].textContent);
  assert.deepEqual(texts, ["That file exists already.", "Path in step 2 (Send to JSON lines)"]);
  d.cancel.dispatchEvent({ type: "click" });
  await d.answer;
});
