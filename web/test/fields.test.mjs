import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { installFakeDom, visibleText } from "./fakedom.mjs";
import { fieldEl } from "../assets/js/ui/fields.js";
import { yamlLines } from "../assets/js/ui/steps.js";
import { applyOpIn, fieldsFor, mapDiff, opsForChange, pluralOf, secretBox, stepsView, trackWrites, validators, valueText } from "../assets/js/model.js";

const schema = JSON.parse(readFileSync(new URL("../../schema.json", import.meta.url), "utf8"));
const labels = JSON.parse(readFileSync(new URL("../assets/labels.json", import.meta.url), "utf8"));

const textField = (over) => ({ key: "Name", path: ["Steps", 0, "Send", "Webhook", "Name"], control: "text", prop: { type: "string" }, written: false, ...over });

test("a box typed in and then cleared unsets the setting, without leaving the box in between", () => {
  const t = trackWrites(textField(), labels);
  const typed = t.change("hello");
  assert.deepEqual(typed.ops, [{ op: "set", path: ["Steps", 0, "Send", "Webhook", "Name"], value: "hello" }]);
  assert.equal(t.written, true);
  const cleared = t.change("");
  assert.deepEqual(cleared.ops, [{ op: "unset", path: ["Steps", 0, "Send", "Webhook", "Name"] }]);
  assert.equal(t.written, false);
  assert.deepEqual(t.change("").ops, [], "clearing a setting the file does not write sends nothing");
});

test("Reset after a change unsets it, and Reset on a setting the file does not write sets the default", () => {
  const written = trackWrites(textField({ written: false, default: "d" }), labels);
  written.change("x");
  assert.deepEqual(written.reset().ops, [{ op: "unset", path: ["Steps", 0, "Send", "Webhook", "Name"] }]);
  const fresh = trackWrites(textField({ written: false, default: "d" }), labels);
  assert.deepEqual(fresh.reset().ops, [{ op: "set", path: ["Steps", 0, "Send", "Webhook", "Name"], value: "d" }]);
  assert.equal(fresh.written, true);
});

test("a number box takes a plain decimal number only", () => {
  const f = { key: "N", path: ["N"], control: "number", prop: { type: "integer", minimum: 0 }, written: false };
  assert.ok(opsForChange(f, "0x10", labels).error);
  assert.ok(opsForChange(f, "1e3", labels).error);
  assert.ok(opsForChange(f, "1_000", labels).error);
  assert.equal(opsForChange(f, "16", labels).value, 16);
  assert.equal(opsForChange({ ...f, prop: { type: "number" } }, "1.5", labels).value, 1.5);
  assert.equal(opsForChange({ ...f, prop: { type: "number" } }, " .5", labels).value, 0.5);
});

test("a whole number with only a maximum says whole number", () => {
  const say = validators({ type: "integer", maximum: 5 }, labels)(9);
  assert.equal(say, "Enter a whole number, 5 or less.");
});

test("a secret box sends nothing while it is typed in, once when it is left, and takes it back when emptied", () => {
  const path = ["Steps", 0, "Send", "Webhook", "Token"];
  const stored = secretBox(true, path);
  assert.deepEqual(stored.clear().ops, [], "nothing went out, nothing to take back");
  assert.deepEqual(stored.leave("abc").ops, [{ op: "set", path, value: "abc" }]);
  assert.deepEqual(stored.leave("").ops, [{ op: "revert", path }], "a stored secret returns");
  const none = secretBox(false, path);
  none.leave("abc");
  assert.deepEqual(none.clear().ops, [{ op: "unset", path }], "a secret that was not stored is taken out");
  assert.equal(none.sent, false);
});

test("a row edited and then another row added: the first row keeps what was typed", () => {
  const f = ["Steps", 0, "Send", "Webhook", "Headers"];
  let rows = [{ Name: "A", Value: "1" }, { Name: "B", Value: "2" }];
  // the row's own setting says its place inside the list: [..., 1, "Value"]
  rows[1] = applyOpIn(rows[1], ["Value"], { op: "set", path: [...f, 1, "Value"], value: "typed" });
  rows = [...rows, {}];
  assert.equal(rows[1].Value, "typed");
  assert.equal(rows[0].Value, "1", "another row is not changed");
  assert.deepEqual(applyOpIn({ A: 1, B: 2 }, ["A"], { op: "unset" }), { B: 2 });
  assert.deepEqual(applyOpIn({ L: [1, 2, 3] }, ["L"], { op: "deleteItem", index: 1 }), { L: [1, 3] });
  assert.deepEqual(applyOpIn({ L: [1, 2, 3] }, ["L"], { op: "moveItem", from: 0, to: 2 }), { L: [2, 3, 1] });
  assert.deepEqual(applyOpIn({ L: [1] }, ["L"], { op: "insertItem", index: 1, value: 9 }), { L: [1, 9] });
});

test("map rows with one name: a second row with it is a duplicate, never sent, and deleting one leaves the name", () => {
  const path = ["Map"];
  let r = mapDiff(path, { a: "1" }, [{ k: "a", v: "1" }, { k: "a", v: "2" }]);
  assert.deepEqual(r.ops, []);
  assert.deepEqual(r.duplicates, [1]);
  // the first row is deleted: the name stays, with the value the second row shows
  r = mapDiff(path, r.sent, [{ k: "a", v: "2" }]);
  assert.deepEqual(r.ops, [{ op: "set", path: ["Map", "a"], value: "2" }]);
  // the row is renamed: the old name goes only when no other row holds it
  r = mapDiff(path, { a: "1" }, [{ k: "a", v: "1" }, { k: "b", v: "x" }]);
  assert.deepEqual(r.ops, [{ op: "set", path: ["Map", "b"], value: "x" }]);
  r = mapDiff(path, r.sent, [{ k: "a2", v: "1" }, { k: "b", v: "x" }]);
  assert.deepEqual(r.ops, [{ op: "unset", path: ["Map", "a"] }, { op: "set", path: ["Map", "a2"], value: "1" }]);
});

test("a group that the file does not write has children that are not written either", () => {
  const def = schema.$defs.LLMFilter;
  const fields = fieldsFor({ schema, labels, def, prefix: "LLMFilter", path: ["Steps", 0, "Filter", "LLM"], file: {}, effective: { Anthropic: { Model: "made-up-model" } }, running: undefined, hasRunning: false, only: ["Anthropic"], hide: [], moduleKey: "Filter.LLM" });
  const group = fields.find((f) => f.key === "Anthropic");
  assert.equal(group.control, "group");
  assert.ok(group.fields.length > 0);
  assert.ok(group.fields.every((f) => f.written === false), "no child is marked written");
});

test("a setting that labels.json hides is listed when the caller says so", () => {
  const def = schema.$defs.AirlineAnnotator;
  const base = { schema, labels, def, prefix: "AirlineAnnotator", path: ["Steps", 0, "Annotate", "Airline"], file: { Enabled: false }, effective: undefined, running: undefined, hasRunning: false, only: null, hide: [], moduleKey: "Annotate.Airline" };
  assert.equal(fieldsFor(base).some((f) => f.key === "Enabled"), false);
  assert.equal(fieldsFor({ ...base, unhide: ["Enabled"] }).some((f) => f.key === "Enabled"), true);
});

test("a running config with no YAML does not stop the step list", () => {
  const config = { running: { rev: "r", file: { Steps: [{ Send: { Webhook: { URL: "http://example.invalid/" } } }] }, steps: [{ id: "s1" }] }, draft: null, defaults: { modules: {} } };
  const view = stepsView(config, { schema, labels, counts: {} });
  assert.equal(view.steps[0].runningYaml, "");
  assert.equal(view.steps[0].yaml, "");
});

test("one inserted line marks that line only", () => {
  const d = yamlLines("a\nb\nc\nd", "a\nb\nNEW\nc\nd");
  assert.deepEqual(d, { head: ["a", "b"], del: [], ins: ["NEW"], tail: ["c", "d"] });
  const e = yamlLines("a\nb\nc", "a\nB\nc");
  assert.deepEqual([e.del, e.ins], [["b"], ["B"]]);
});

test("a list of things is named in the plural from labels.json, and with an s when it has none", () => {
  assert.equal(pluralOf(labels, "match"), "matches");
  assert.equal(pluralOf(labels, "zone"), "zones");
  assert.equal(valueText(labels, "GeofenceFilter", "Zones", { type: "array" }, [{}, {}, {}]), "3 zones");
});

test("after a Revert a field is written only when the running config writes it, so the next clear unsets nothing that is not there", () => {
  const path = ["Steps", 0, "Send", "Webhook", "Name"];
  const notRunning = trackWrites(textField({ written: false, runningWritten: false }), labels);
  notRunning.change("typed");
  assert.equal(notRunning.written, true);
  notRunning.reverted(false);
  assert.equal(notRunning.written, false);
  assert.deepEqual(notRunning.change("").ops, [], "clearing sends nothing for a setting the file does not write");
  const running = trackWrites(textField({ written: true, runningWritten: true }), labels);
  running.change("typed");
  running.reverted(true);
  assert.equal(running.written, true);
  assert.deepEqual(running.change("").ops, [{ op: "unset", path }]);
});

test("a field says whether the running config writes it", () => {
  const def = { properties: { Name: { type: "string" }, Other: { type: "string" } } };
  const base = { schema, labels, def, prefix: "WebHookReceiver", path: ["Steps", 0, "Send", "Webhook"], effective: undefined, only: null, hide: [], moduleKey: "" };
  const [name, other] = fieldsFor({ ...base, file: { Name: "b" }, running: { Name: "a" }, hasRunning: true });
  assert.equal(name.runningWritten, true);
  assert.equal(other.runningWritten, false);
});

test("a refused Revert leaves the field written, so clearing the box still sends an unset", () => {
  const path = ["Steps", 0, "Send", "Webhook", "Name"];
  const t = trackWrites(textField({ written: true, runningWritten: false }), labels);
  const settle = t.revert(false);
  assert.equal(t.written, true, "nothing changes while the request is on its way");
  settle(false);
  assert.equal(t.written, true);
  assert.deepEqual(t.change("").ops, [{ op: "unset", path }]);
});

test("an acknowledged Revert makes the field written only when the running config writes it", () => {
  const t = trackWrites(textField({ written: true, runningWritten: false }), labels);
  t.revert(false)(true);
  assert.equal(t.written, false);
  assert.deepEqual(t.change("").ops, []);
});

test("a value shown again from the queue is not written, yet clearing the box takes it back", () => {
  const path = ["Steps", 0, "Send", "Webhook", "Name"];
  const t = trackWrites(textField({ written: false }), labels);
  t.pending();
  assert.equal(t.written, false, "the draft does not have the value");
  assert.deepEqual(t.change("").ops, [{ op: "unset", path }]);
  assert.deepEqual(t.change("").ops, [], "the mark is used once");
});

test("a number in a summary shows every digit that was typed", () => {
  const show = (v) => valueText(labels, "BuiltinFilter", "Share", { type: "number" }, v);
  assert.equal(show(0.0004), "0.0004");
  assert.equal(show(0.12345), "0.12345");
  assert.equal(show(136.9625), "136.9625");
  assert.equal(show(100000), "100,000");
  assert.equal(show(1234567.5), "1,234,567.5");
  assert.equal(show(-1234.0625), "-1,234.0625");
  assert.equal(show(0.0000001), "0.0000001");
});

const parts = (el, tag, out = []) => {
  for (const c of el.children) if (c.nodeType === 1) (c.tagName === tag && out.push(c), parts(c, tag, out));
  return out;
};

test("a switch the file writes as a reference, or as what is not understood, says neither On nor Off until it is replaced", () => {
  installFakeDom();
  globalThis.CustomEvent ||= class { constructor(type, init) { Object.assign(this, { type }, init); } };
  for (const [value, says] of [["${SWITCH}", "${SWITCH}"], [{ $secret: "set" }, "Set"]]) {
    const fields = fieldsFor({ schema, labels, def: schema.$defs.BuiltinFilter, prefix: "BuiltinFilter", path: ["Steps", 0, "Filter", "Builtin"], file: { HasText: value }, effective: { HasText: value } });
    const f = fields.find((x) => x.key === "HasText");
    const el = fieldEl(f, { labels, schema });
    assert.equal(parts(el, "input").length, 0, "no switch is drawn");
    assert.ok(visibleText(el).includes("Stored: " + says), visibleText(el));
    assert.equal(el.current(), value);
    const sent = [];
    el.addEventListener("bap:ops", (e) => sent.push(e.detail.ops));
    parts(el, "button").find((b) => b.textContent.startsWith("Replace")).dispatchEvent({ type: "click" });
    assert.equal(parts(el, "input").length, 1);
    assert.equal(parts(el, "input")[0].checked, false);
    assert.deepEqual(sent, [[{ op: "set", path: ["Steps", 0, "Filter", "Builtin", "HasText"], value: false }]], "the draft says what the switch shows");
    assert.equal(el.current(), false);
  }
});

test("a number box shows no made-up text for a value that is not understood", () => {
  installFakeDom();
  const [f] = fieldsFor({ schema, labels, def: schema.$defs.LLMFilter, prefix: "LLMFilter", path: ["Steps", 0, "Filter", "LLM"], file: { Timeout: { $secret: "set" } }, effective: {} }).filter((x) => x.key === "Timeout");
  const el = fieldEl(f, { labels, schema });
  assert.equal(parts(el, "input").length, 0);
  parts(el, "button").find((b) => b.textContent.startsWith("Replace")).dispatchEvent({ type: "click" });
  assert.equal(parts(el, "input")[0].value, "");
});
