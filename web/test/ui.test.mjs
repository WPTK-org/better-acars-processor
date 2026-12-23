import test from "node:test";
import assert from "node:assert/strict";
import { accessibleName, installFakeDom, visibleText } from "./fakedom.mjs";
import { h, removeKeepingFocus, rowButton } from "../assets/js/ui/core.js";
import { STRIP_LINES, strip, stripText } from "../assets/js/ui/message.js";

installFakeDom();

test("the name of a row's first cell starts with what the cell shows, and carries the extra words after it", () => {
  const b = rowButton(h("time", null, "13:14:19 UTC"), "N00001, XX0001, sent");
  assert.equal(b.getAttribute("aria-label"), null);
  const name = accessibleName(b);
  assert.ok(name.startsWith(visibleText(b)), name);
  assert.equal(visibleText(b), "13:14:19 UTC");
  assert.match(name, /N00001, XX0001, sent$/);
});

test("a row button without extra words is just its content", () => {
  const b = rowButton(h("time", null, "13:14:19 UTC"));
  assert.equal(accessibleName(b), "13:14:19 UTC");
});

const lines = (n) => Array.from({ length: n }, (_, i) => "LINE " + (i + 1)).join("\n");
const hasMore = (wrap) => wrap.children.some((c) => c.tagName === "button");

test("trailing blank lines are not lines", () => {
  assert.equal(stripText("A\nB\n\n\n"), "A\nB");
  assert.equal(stripText("A\r\nB\r\n \r\n"), "A\r\nB");
  assert.equal(stripText(null), "");
});

test("a short message ending in blank lines has no Show all control", () => {
  const wrap = strip({ text: lines(3) + "\n\n\n\n\n\n\n\n\n\n" });
  assert.equal(hasMore(wrap), false);
  assert.equal(wrap.children[0].textContent, lines(3));
});

test("a message of exactly the strip's lines has none, one more line has one that counts only real lines", () => {
  assert.equal(hasMore(strip({ text: lines(STRIP_LINES) + "\n\n" })), false);
  const wrap = strip({ text: lines(STRIP_LINES + 1) + "\n\n\n" });
  assert.equal(hasMore(wrap), true);
  assert.match(wrap.children[1].textContent, new RegExp("Show all " + (STRIP_LINES + 1) + " lines"));
});

test("the strip's clamp reaches the stylesheet from one place", () => {
  const pre = strip({ text: lines(2) }).children[0];
  assert.equal(pre.getAttribute("style:--strip-lines"), String(STRIP_LINES));
});

test("a message of only blank lines says there is no text", () => {
  const wrap = strip({ text: "\n\n  \n" });
  assert.equal(wrap.children[0].textContent, "No text");
});

test("dismissing a notice moves focus to the fallback when focus was inside it, and leaves it alone otherwise", () => {
  const log = [];
  const box = (inside) => ({ contains: (x) => x === inside, remove: () => log.push("remove") });
  const button = { name: "dismiss" };
  const search = { focus: () => log.push("focus") };
  globalThis.document.activeElement = button;
  removeKeepingFocus(box(button), search);
  assert.deepEqual(log, ["remove", "focus"]);
  log.length = 0;
  globalThis.document.activeElement = { name: "elsewhere" };
  removeKeepingFocus(box(button), search);
  assert.deepEqual(log, ["remove"]);
  // no fallback (the page has no list yet): nothing to focus, and no crash
  globalThis.document.activeElement = button;
  removeKeepingFocus(box(button), null);
});

test("stripText is linear on a long text with many runs of spaces", () => {
  const long = "a" + " b".repeat(50000) + " ".repeat(50000) + "x" + " ".repeat(50000);
  const t0 = Date.now();
  assert.equal(stripText(long).length, 1 + 100000 + 50000 + 1);
  assert.ok(Date.now() - t0 < 500);
});
