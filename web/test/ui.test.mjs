import test from "node:test";
import assert from "node:assert/strict";
import { accessibleName, installDom, visibleText } from "./dom.mjs";
import { h, pager, removeKeepingFocus, rowButton, selectRow, table } from "../assets/js/ui/core.js";
import { STRIP_LINES, messageHead, outcomeMark, setStepTables, stepTablesNow, strip, stripText, trace, traces } from "../assets/js/ui/message.js";
import { conditionItems, pickerSearchText, stepList, yamlDiff } from "../assets/js/ui/steps.js";
import { sameTables, stepTables, stepsView } from "../assets/js/model.js";
import { readFileSync } from "node:fs";

installDom("http://127.0.0.1:15580/");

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
const hasMore = (wrap) => wrap.querySelector("button") !== null;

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
  assert.equal(pre.style.getPropertyValue("--strip-lines"), String(STRIP_LINES));
});

test("a message of only blank lines says there is no text", () => {
  const wrap = strip({ text: "\n\n  \n" });
  assert.equal(wrap.children[0].textContent, "No text");
});

test("dismissing a notice moves focus to the fallback when focus was inside it, and leaves it alone otherwise", () => {
  const search = h("input");
  const shown = () => {
    const button = h("button", null, "Dismiss");
    const box = h("div", null, button);
    document.body.replaceChildren(search, box);
    return { button, box };
  };
  let n = shown();
  n.button.focus();
  removeKeepingFocus(n.box, search);
  assert.equal(n.box.isConnected, false);
  assert.equal(document.activeElement, search);
  n = shown();
  removeKeepingFocus(n.box, search);
  assert.equal(n.box.isConnected, false);
  assert.equal(document.activeElement, document.body, "the focus was somewhere else");
  // no fallback (the page has no list yet): nothing to focus, and no crash
  n = shown();
  n.button.focus();
  removeKeepingFocus(n.box, null);
  assert.equal(n.box.isConnected, false);
});

test("stripText is linear on a long text with many runs of spaces", () => {
  // So long that a search that starts again at each space takes most of a minute, on any machine; this takes milliseconds.
  const n = 200000;
  const long = "a" + " b".repeat(n) + " ".repeat(n) + "x" + " ".repeat(n);
  const t0 = Date.now();
  assert.equal(stripText(long).length, 1 + 2 * n + n + 1);
  assert.ok(Date.now() - t0 < 10000);
});

// ---------- Round 2 ----------

const schema = JSON.parse(readFileSync(new URL("../../schema.json", import.meta.url), "utf8"));
const labels = JSON.parse(readFileSync(new URL("../assets/labels.json", import.meta.url), "utf8"));
const config = {
  running: { rev: "r1", file: { Steps: [{ Filter: { Builtin: { HasText: true } } }, { Send: { Webhook: { URL: "http://x.test" } } }] }, effective: null, yaml: { steps: ["a", "b"] }, steps: [{ id: "s1" }, { id: "s2" }] },
  draft: { rev: "d1", file: { Steps: [{ Filter: { Builtin: { MinTextLength: 20 } } }, { Send: { Webhook: { URL: "http://x.test" } } }] }, effective: null, yaml: { steps: ["a", "b"] }, steps: [{ id: "s1", runningId: "s1", state: "changed" }, { id: "s2", runningId: "s2", state: "same" }], deletedSteps: [] },
  defaults: {},
};
const row = (stepId, title) => ({ stepId, kind: "filter", module: "BuiltinFilter", title, result: "passed", markKey: "passed", ms: 1, notes: [], label: "", reason: "", fields: [], links: [], tries: [] });

test("a trace row is named as the Pipeline list names its step, on the running and the draft side", () => {
  setStepTables(stepTables(config, { schema, labels }));
  const list = stepsView(config, { schema, labels, counts: {} });
  const running = trace([row("s1", "Filter conditions")], { which: "running" });
  const draft = trace([row("s1", "Filter conditions")], { which: "draft" });
  const name = (ol) => ol.children[0].children[1].children[0].textContent;
  assert.equal(name(running), "Has text");
  assert.equal(name(draft), "Text length at least 20");
  assert.equal(name(draft), list.byId.s1.title, "the list says the same");
  // a row whose step is gone keeps the name the program sent
  assert.equal(name(trace([row("s7", "Filter conditions")], { which: "running" })), "Filter conditions");
  setStepTables(null);
  assert.equal(name(trace([row("s1", "Filter conditions")], { which: "running" })), "Filter conditions");
});

test("the mark says where a message was filtered, with the step's title read out and shown on request", () => {
  setStepTables(stepTables(config, { schema, labels }));
  const m = { outcome: { key: "filtered", stepId: "s1", unchecked: 0 }, draft: { outcome: { key: "wouldfilter", stepId: "s1", unchecked: 0 } } };
  assert.equal(accessibleName(outcomeMark(m)), "Filtered at step 1, Has text");
  assert.equal(visibleText(outcomeMark(m)), "Filtered at step 1");
  assert.equal(visibleText(outcomeMark(m, "running", { stepTitle: true })), "Filtered at step 1 \u00b7 Has text");
  assert.match(visibleText(outcomeMark(m, "draft", { stepTitle: true })), /at step 1 \u00b7 Text length at least 20$/);
  setStepTables(null);
});

test("a step that waits for a secret says so in its row, and a step that does not, does not", () => {
  const view = stepsView(config, { schema, labels, counts: {} });
  const rows = (needs) => stepList(view, { selected: "s1", needs, needsText: "Needs a value" }).children.map((li) => visibleText(li));
  assert.ok(!rows(new Set()).some((t) => /Needs a value/.test(t)));
  const r = rows(new Set(["s2"]));
  assert.ok(!/Needs a value/.test(r[0]));
  assert.match(r[1], /Needs a value/);
});

test("the YAML diff marks the running lines that went and the draft lines that came, for a screen reader too", () => {
  const pre = yamlDiff("Send:\n  Webhook:\n    URL: a\n    Method: GET", "Send:\n  Webhook:\n    URL: b\n    Method: GET");
  const dels = pre.querySelectorAll("del");
  const inss = pre.querySelectorAll("ins");
  assert.equal(dels.length, 1);
  assert.equal(inss.length, 1);
  assert.equal(accessibleName(dels[0]), "Running:     URL: a\n");
  assert.equal(accessibleName(inss[0]), "Draft:     URL: b\n");
  assert.equal(pre.textContent.startsWith("Send:\n  Webhook:\n"), true);
  assert.equal(pre.textContent.endsWith("    Method: GET"), true, "no newline after the last line");
});

test("the detail panel's mark and the Show draft trace summary show the step's title, a table cell does not", () => {
  setStepTables(stepTables(config, { schema, labels }));
  const m = { outcome: { key: "filtered", stepId: "s1", unchecked: 0 }, draft: { outcome: { key: "wouldfilter", stepId: "s1", unchecked: 0 }, rows: [] }, rows: [], tookMs: null };
  const shown = visibleText(traces(m, { draft: false }));
  assert.match(shown, /at step 1 \u00b7 Has text/);
  const both = visibleText(traces({ ...m, change: "nolonger" }, { draft: true }));
  assert.match(both, /at step 1 \u00b7 Text length at least 20/);
  assert.doesNotMatch(visibleText(outcomeMark(m)), /Has text/, "the cell keeps the short form");
  setStepTables(null);
});

test("the open panel is drawn again only when a step's title or place changed", () => {
  const a = stepTables(config, { schema, labels });
  const b = stepTables(config, { schema, labels });
  assert.equal(sameTables(a, b), true);
  b.titles.running.s1 = "Another title";
  assert.equal(sameTables(a, b), false);
  const c = stepTables(config, { schema, labels });
  c.running.s1 = 2;
  assert.equal(sameTables(a, c), false);
  assert.equal(sameTables(null, null), true);
  assert.equal(sameTables(null, a), false);
  setStepTables(a);
  assert.equal(stepTablesNow(), a);
  setStepTables(null);
});

test("the login page and the change-password form carry the same hidden user name field", async () => {
  const { readFileSync } = await import("node:fs");
  const { ACCOUNT_NAME, accountAttrs } = await import("../assets/js/ui/core.js");
  const a = accountAttrs();
  assert.equal(a.value, ACCOUNT_NAME);
  assert.equal(a.autocomplete, "username");
  assert.equal(a.name, "username");
  assert.match(a.class, /visually-hidden/);
  assert.equal(a.hidden, undefined, "hidden by the class, as on the login page, so a password manager still finds it");
  for (const f of ["../assets/js/login.js", "../assets/js/ui/settings.js"]) {
    const text = readFileSync(new URL(f, import.meta.url), "utf8");
    assert.match(text, /h\("input", accountAttrs\(\)\)/, f + " builds its field from the one source");
    assert.doesNotMatch(text, /name: "username"/, f + " has no field of its own");
  }
});

// A stand-in for a button: what working() and setControlsOff() touch.
function fakeButton(text) {
  const attrs = new Map();
  return { textContent: text, disabled: false, setAttribute: (k, v) => attrs.set(k, v), getAttribute: (k) => (attrs.has(k) ? attrs.get(k) : null), removeAttribute: (k) => attrs.delete(k) };
}

test("a button that was busy when its group was switched off stays off, and one that was switched on meanwhile is not turned on early", async () => {
  const { working, setControlsOff } = await import("../assets/js/ui/settings.js");
  let off = false;
  let release;
  const gate = new Promise((r) => (release = r));
  const b = fakeButton("Save");
  const run = working(b, "Saving", () => gate, null, () => off);
  assert.equal(b.disabled, true);
  off = true;
  setControlsOff([b], true);
  off = false;
  setControlsOff([b], false);
  assert.equal(b.disabled, true, "still busy: switching the group on does not turn the button on");
  off = true;
  setControlsOff([b], true);
  release();
  await run;
  assert.equal(b.disabled, true, "the program does not answer: the button ends off");
  assert.equal(b.textContent, "Save");
  off = false;
  setControlsOff([b], false);
  assert.equal(b.disabled, false);
});

test("a button whose action ends while the group is on is on again", async () => {
  const { working } = await import("../assets/js/ui/settings.js");
  const b = fakeButton("Save");
  await working(b, "Saving", async () => {}, null, () => false);
  assert.equal(b.disabled, false);
  assert.equal(b.getAttribute("aria-busy"), null);
});

/** The icons an element draws, by name, and whether any element in it is of class cls. */
const marksOf = (el) => el.querySelectorAll("use").map((u) => u.getAttribute("href").split("#i-")[1]);
const hasClass = (el, cls) => el.classList.contains(cls) || el.querySelector("." + cls) !== null;

test("a connecting source is drawn with the neutral mark and never as down, on the Settings line and the top bar", async () => {
  const { sourceState } = await import("../assets/js/ui/settings.js");
  const { topbar } = await import("../assets/js/shell.js");
  const src = (state) => ({ key: "ACARS", name: "acars", state, received: 0 });
  const line = sourceState(src("connecting"));
  assert.equal(visibleText(line), "Connecting");
  assert.deepEqual(marksOf(line), ["minus"]);
  assert.ok(!hasClass(line, "ui-bad"), "connecting is not drawn as down");
  // The same words with the alert mark for a source that is down, so the check above can fail.
  const down = sourceState(src("disconnected"));
  assert.deepEqual(marksOf(down), ["alert"]);
  assert.ok(hasClass(down, "ui-bad"));

  const bar = topbar("pipeline");
  bar.setStatus({ kind: "sources", up: [], connecting: ["ACARS"], down: [] });
  const status = bar.querySelector(".ui-topbar-status");
  assert.equal(visibleText(status), "ACARS connecting");
  assert.deepEqual(marksOf(status), ["info"]);
  assert.ok(!hasClass(status, "ui-bad"), "connecting is not drawn as down in the bar");
  bar.setStatus({ kind: "sources", up: [], connecting: [], down: ["ACARS"] });
  assert.ok(hasClass(status, "ui-bad"));
  assert.deepEqual(marksOf(status), ["alert"]);
});

test("a failed send try reads as the cause's sentence with the program's line under it, and without a cause as before", () => {
  const send = (tries) => ({ ...row("s2", "Send to webhook"), kind: "send", module: "WebHookReceiver", result: "failed", tries });
  const at = "2026-12-22T13:14:19Z";
  const cells = (tries) => {
    const ol = trace([send(tries)], { which: "running" });
    return visibleText(ol);
  };
  const withCause = cells([{ at, ms: 5, ok: false, status: null, error: "Post: dial tcp 192.0.2.1:9: refused", cause: "The program cannot reach the address. Check it.", retryAfter: 0 }]);
  assert.ok(withCause.includes("The program cannot reach the address. Check it."), withCause);
  assert.ok(withCause.indexOf("The program cannot reach the address") < withCause.indexOf("dial tcp"), "the sentence first, the line under it");
  const without = cells([{ at, ms: 5, ok: false, status: 503, error: "service unavailable", cause: "", retryAfter: 0 }]);
  assert.ok(without.includes("503 · service unavailable"), without);
  assert.ok(!without.includes("The program cannot reach"), without);
});

test("the head of a message gives the signal level to one place, and says the distance is not known when it is not", () => {
  const m = { tail: "N00000", flight: "ZZ0000", at: "2026-12-22T13:14:19Z", label: "H1", from: "Aircraft", link: "VDL2", freq: 136.975, level: -14.900023, dist: null };
  const words = JSON.parse(readFileSync(new URL("../assets/labels.json", import.meta.url), "utf8"));
  const far = visibleText(messageHead(m, { words }));
  assert.match(far, /\u221214\.9 dB/);
  assert.doesNotMatch(far, /14\.900023/);
  assert.match(far, /Distance not known/);
  assert.doesNotMatch(visibleText(messageHead(m)), /Distance not known/, "the sentence is labels.json's: without them it is left out, not written in the code");
  assert.doesNotMatch(far, /No position/, "an aircraft with a position has no distance either until the receiver's position is set");
  assert.match(visibleText(messageHead({ ...m, dist: 27.46 })), /27\.5 nm/);
});

test("the condition picker finds the distance conditions by the word a person types", () => {
  const found = (q) => conditionItems(schema, labels, []).flatMap((g) => g.items.filter((it) => pickerSearchText(it, g.group).includes(q)).map((it) => it.key)).sort();
  // An expression can test a distance too, and says so in its example, so it is found beside them.
  assert.deepEqual(found("distance").filter((k) => /Distance/.test(k)), ["AboveDistanceMi", "AboveDistanceNm", "BelowDistanceMi", "BelowDistanceNm"]);
  assert.deepEqual(found("closer than"), ["BelowDistanceMi", "BelowDistanceNm"]);
  // The four sit in a group named for what they test, not "Position".
  const groups = conditionItems(schema, labels, []);
  assert.deepEqual(groups.filter((g) => g.items.some((it) => it.key === "AboveDistanceNm")).map((g) => g.group), ["Distance"]);
});

// ---------- Lists ----------

/** Draws list with a pager into the page, as the pages do, and tells what is shown. */
function paged(size, list, sel = -1) {
  const p = pager(size);
  const host = h("div");
  document.body.replaceChildren(host);
  const draw = (rows, top, foot) => host.replaceChildren(top, table({ columns: [{ key: "n", label: "Number" }], rows: rows.map((n) => ({ id: "r" + n, cells: { n: String(n) } })) }), foot);
  const button = (words) => host.querySelectorAll(".a-more button").find((b) => b.textContent === words);
  return {
    render: (l, i = -1) => p.render(l, i, draw),
    reset: () => p.reset(),
    first: p.render(list, sel, draw),
    shown: () => host.querySelectorAll("tbody > tr").map((tr) => tr.dataset.id.slice(1)).join(" "),
    says: () => host.querySelectorAll(".a-more p").map((x) => x.textContent).join(" "),
    press: (words) => {
      const b = button(words);
      assert.ok(b, words + " is there");
      b.focus();
      b.click();
      return document.activeElement.closest("tr")?.dataset.id;
    },
    buttons: () => host.querySelectorAll(".a-more button").map((b) => b.textContent),
  };
}
const numbers = (n) => Array.from({ length: n }, (_, i) => i + 1);

test("a long list grows a page at a time, and the focus goes to the first row that is new", () => {
  const p = paged(3, numbers(8));
  assert.equal(p.shown(), "1 2 3");
  assert.equal(p.says(), "3 of 8 shown");
  assert.equal(p.press("Show 3 more"), "r4");
  assert.equal(p.shown(), "1 2 3 4 5 6");
  assert.equal(p.press("Show 2 more"), "r7");
  assert.equal(p.shown(), "1 2 3 4 5 6 7 8");
  assert.deepEqual([p.says(), p.buttons()], ["", []]);
});

test("a list opens on the page of the selected row, grows both ways, and goes back to its top", () => {
  const p = paged(3, numbers(8), 4);
  assert.equal(p.shown(), "4 5 6");
  assert.equal(p.says(), "4 to 6 of 8 shown");
  assert.equal(p.press("Show 3 earlier"), "r1");
  assert.equal(p.shown(), "1 2 3 4 5 6");
  // A row that is shown already moves nothing.
  p.render(numbers(8), 5);
  assert.equal(p.shown(), "1 2 3 4 5 6");
  p.render(numbers(8), 7);
  assert.equal(p.shown(), "7 8");
  p.reset();
  p.render(numbers(8));
  assert.equal(p.shown(), "1 2 3");
  // A filter left fewer than where the window stood.
  p.render(numbers(8), 7);
  p.render(numbers(2));
  assert.equal(p.shown(), "1 2");
  assert.deepEqual([p.says(), p.buttons()], ["", []]);
});

test("a table keeps its roles when it is drawn as cards, and a row opens from its button and from anywhere in it, once", () => {
  const link = h("a", { href: "#x" }, "a link");
  const t = table({ caption: "Made up", columns: [{ key: "a", label: "A" }, { key: "b", label: "B", num: true }], rows: [{ id: "m1", cells: { a: "one", b: "1" } }, { id: "m2", selected: true, cells: { a: "two", b: link } }] });
  document.body.replaceChildren(t);
  const roles = (selector) => [...new Set(t.querySelectorAll(selector).map((e) => e.getAttribute("role")))];
  assert.equal(t.getAttribute("role"), "table");
  assert.deepEqual([roles("thead, tbody"), roles("tr"), roles("th"), roles("td")], [["rowgroup"], ["row"], ["columnheader"], ["cell"]]);
  assert.deepEqual(t.querySelectorAll("tbody td[data-col=b]").map((td) => [td.getAttribute("data-label"), td.className]), [["B", "num"], ["B", "num"]]);
  const opened = [];
  t.addEventListener("bap:open-row", (e) => opened.push(e.detail.id));
  t.querySelector("tr[data-id=m1] button").click();
  assert.deepEqual(opened.splice(0), ["m1"]);
  t.querySelector("tr[data-id=m2] td[data-col=chev]").click();
  assert.deepEqual(opened.splice(0), ["m2"]);
  link.click();
  assert.deepEqual(opened, [], "a link in a row does what it says");
});

test("one row is the current one, also when it is not in the table", () => {
  const t = table({ columns: [{ key: "a", label: "A" }], rows: [1, 2, 3].map((n) => ({ id: n, selected: n === 1, cells: { a: "x" } })) });
  const current = () => t.querySelectorAll("tr[aria-current=true]").map((tr) => tr.dataset.id);
  assert.deepEqual(current(), ["1"]);
  assert.equal(selectRow(t, 3).dataset.id, "3");
  assert.deepEqual(current(), ["3"]);
  assert.equal(selectRow(t, "gone"), null);
  assert.deepEqual(current(), []);
});
