// The page scripts themselves (page.mjs): what a person does on a page, what goes to the program, and what the page then
// says. Made-up data only.

import test from "node:test";
import assert from "node:assert/strict";
import { choose, flat, type } from "./dom.mjs";
import { labels, openPage, program, settled, until } from "./page.mjs";

// ---------- Messages ----------

const hasText = { Filter: { Builtin: { HasText: true } } };
const longEnough = { Filter: { Builtin: { MinTextLength: 20 } } };
const near = { Filter: { Builtin: { BelowDistanceNm: 50 } } };
const passed = (id) => ({ stepId: id, kind: "filter", module: "BuiltinFilter", result: "passed" });
const filtered = (id, option) => ({ stepId: id, kind: "filter", module: "BuiltinFilter", result: "filtered", option });
/** A record of a run that filtered the message at its second step. */
const record = (n, runId, trace = [passed("s1"), filtered("s2", "MinTextLength")]) => ({
  id: "m" + n, runId, seq: n, at: "2026-12-23T11:00:00Z", processedAt: "2026-12-23T11:00:00Z", source: "ACARS", tail: "N999ZZ", flight: "ZZ0001", label: "H1", text: "MADE UP", tookMs: 1,
  outcome: { state: "filtered", stepId: "s2" }, trace,
});
const names = (page) => page.document.querySelectorAll(".m-panel .ui-trace-name").map((x) => x.textContent + (x.tagName === "A" ? " -> " + x.getAttribute("href") : ""));
const mark = (page, id) => flat(page.document.querySelector('tr[data-id="' + id + '"] .ui-mark-wrap') || page.document.querySelector('tr[data-id="' + id + '"] .ui-mark'));

test("Messages: after an Apply that puts a step first, a message of the run before it names no step of the new list", async (t) => {
  const p = program({ Steps: [hasText, longEnough] });
  p.records = [record(2, 1)];
  const page = await openPage(p, "messages", "?msg=m2");
  t.after(page.close);
  assert.deepEqual(names(page), ["Has text -> /pipeline?step=s1", "Text length at least 20 -> /pipeline?step=s2"]);
  assert.match(mark(page, "m2"), /at step 2/);
  p.writeDraft((f) => f.Steps.unshift(near));
  p.runDraft();
  await until(() => /Filter conditions/.test(names(page).join()), "the names the program gave");
  assert.deepEqual(names(page), ["Filter conditions", "Filter conditions"], "no name and no link of the list that runs now");
  assert.doesNotMatch(mark(page, "m2"), /at step/);
  // A message of the new run is named by the new list.
  p.send("message", { ...record(3, 2, [passed("s1"), passed("s2"), filtered("s3", "MinTextLength")]), outcome: { state: "filtered", stepId: "s3" } });
  await until(() => mark(page, "m3"), "the new message");
  assert.match(mark(page, "m3"), /at step 3, Text length at least 20/);
  assert.deepEqual(page.errors, []);
});

// ---------- Pipeline: what is typed and not in the draft ----------

const running = { run: "2026-12-23T12:30:00Z" };
/** The job the program answers an Apply with. */
const started = () => ({ status: 202, body: { apply: { id: "j90", kind: "apply", state: "running", stage: 1, stages: ["a", "b", "c", "d"], lines: [], changes: 1, startedAt: running.run, stageStartedAt: running.run } } });
const applied = (p) => p.requests.filter((r) => r.path === "/api/apply").map((r) => r.body.rev);
const invalid = (page, key) => page.box(key).getAttribute("aria-invalid") === "true";
const press = async (page, text, root) => {
  page.button(text, root).click();
  await settled();
};

test("Pipeline: Apply waits for what is typed, and stops when another tab changed the draft meanwhile", async (t) => {
  const p = program({ Steps: [longEnough] });
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  type(page.box("MinTextLength"), "44");
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 9), true); // the other tab; its event is not here yet
  p.next("/api/apply", started);
  await press(page, "Apply draft");
  assert.deepEqual(applied(p), [], "nobody has seen the draft that is there now");
  assert.match(flat(page.barEl), /Step 1, Text at least \(characters\): Not saved yet/);
  assert.equal(page.box("MinTextLength").value, "44");
  await press(page, "Apply again");
  assert.deepEqual(p.ops(), ["MinTextLength=44", "MinTextLength=44"]);
  p.next("/api/apply", started);
  await press(page, "Apply draft");
  assert.deepEqual(applied(p), [p.draft.rev]);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: Apply is off while a new address waits for its secret, and the bar leads to the box", async (t) => {
  const p = program({ Steps: [longEnough, { Send: { Matrix: { Homeserver: "https://one.example.test", RoomID: "!room:example.test", AccessToken: "made-up" } } }] });
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "pipeline", "?step=s2");
  t.after(page.close);
  type(page.box("Homeserver"), "https://two.example.test");
  await settled();
  assert.match(flat(page.barEl), /Needs a value/);
  assert.equal(page.button("Apply draft", page.barEl).disabled, true);
  const link = page.barEl.querySelectorAll("a, button").find((x) => /Needs a value/.test(x.textContent));
  link.click();
  await settled();
  assert.equal(page.document.activeElement, page.box("AccessToken"));
  type(page.box("AccessToken"), "made-up-2");
  page.leave();
  await settled();
  assert.deepEqual(p.ops().map((x) => x.replace(/=.*?(,|$)/g, "$1")), ["Homeserver, AccessToken"]);
  assert.equal(page.button("Apply draft", page.barEl).disabled, false);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: an address that waits for its secret is not saved, nor the secret, after another tab's Apply", async (t) => {
  const p = program({ Steps: [{ Send: { Matrix: { Homeserver: "https://one.example.test", RoomID: "!room:example.test", AccessToken: "made-up" } } }] });
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  type(page.box("Homeserver"), "https://two.example.test");
  await settled();
  p.writeDraft((f) => (f.Steps[0].Send.Matrix.RoomID = "!other:example.test"));
  p.runDraft();
  await settled();
  const box = page.box("AccessToken");
  if (!box.hidden) type(box, "made-up-2");
  page.leave();
  await settled();
  assert.deepEqual(p.ops(), []);
  assert.match(flat(page.content.querySelector(".p-notes")), /was not saved: .*in step 1/);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a value that is not valid is in its box again when the person comes back to the step", async (t) => {
  const p = program({ Steps: [longEnough, hasText] });
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  type(page.box("MinTextLength"), "12a");
  page.leave();
  const row = (id) => page.content.querySelector('.p-list [data-step="' + id + '"]');
  row("s2").click();
  await settled();
  row("s1").click();
  await settled();
  assert.equal(page.box("MinTextLength").value, "12a");
  assert.ok(invalid(page, "MinTextLength"));
  type(page.box("MinTextLength"), "12");
  page.leave();
  await settled();
  assert.deepEqual(p.ops(), ["MinTextLength=12"]);
  assert.ok(!invalid(page, "MinTextLength"));
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a value the program refused stays in its box with the program's words, and Apply waits until it is changed", async (t) => {
  const p = program({ Steps: [longEnough, hasText] });
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  p.next("/api/draft/ops", () => ({ status: 422, body: { error: "op", index: 0, message: "Made up: too large." } }));
  type(page.box("MinTextLength"), "99999");
  page.leave();
  await settled();
  assert.match(flat(page.barEl), /Text at least \(characters\): Made up: too large\./);
  p.send("draft", { draft: { ...p.draftView(), rev: "d9" } }); // the editor is drawn again
  await settled();
  assert.equal(page.box("MinTextLength").value, "99999");
  assert.ok(invalid(page, "MinTextLength"));
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a step's YAML with an error keeps its text; the bar leads to it, and the saved text takes the error away", async (t) => {
  const p = program({ Steps: [longEnough, hasText] });
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  const mode = async (value) => {
    const radio = page.content.querySelector('input[type="radio"][value="' + value + '"]');
    radio.checked = true;
    radio.dispatchEvent(new Event("change", { bubbles: true }));
    await settled();
  };
  const area = () => page.content.querySelector(".ui-yaml textarea");
  await mode("yaml");
  const saved = area().value;
  p.next("/api/draft/ops", () => ({ status: 422, body: { error: "yaml", index: 0, line: 5, message: "Made up: bad indent." } }));
  type(area(), "a: [\nmy thirty lines");
  page.leave();
  await settled();
  assert.equal(area().value, "a: [\nmy thirty lines");
  assert.match(flat(page.content.querySelector(".ui-yaml .field-error")), /Line 5: Made up: bad indent\./);
  assert.match(flat(page.barEl), /Step 1, Step YAML: Line 5/);
  await mode("form");
  assert.equal(area(), null);
  page.barEl.querySelector("a.ui-problem-link").click();
  await settled();
  assert.equal(page.document.activeElement, area());
  type(area(), saved);
  page.leave();
  await settled();
  assert.equal(page.content.querySelector(".ui-yaml .field-error"), null);
  assert.equal(page.button("Apply draft", page.barEl).disabled, false);
  assert.equal(p.ops().length, 1, "the saved text is not a change");
  assert.deepEqual(page.errors, []);
});

// What was typed as a step's YAML is not a setting typed again: neither takes the other away without a word.

const refuseBusy = () => ({ status: 409, body: { error: "busy", message: "Made up: the program is busy." } });
const showMode = async (page, value) => {
  const radio = page.content.querySelector('input[type="radio"][value="' + value + '"]');
  radio.checked = true;
  radio.dispatchEvent(new Event("change", { bubbles: true }));
  await settled();
};
const yamlBox = (page) => page.content.querySelector(".ui-yaml textarea");
const yamlSays = (page) => flat(page.content.querySelector(".ui-yaml .field-error"));
const stepYaml = (min) => JSON.stringify({ Filter: { Builtin: { MinTextLength: min, Invert: false } } });
/** A page of one step whose draft differs from what runs, with the step's YAML open. */
async function yamlPage(t) {
  const p = program({ Steps: [{ Filter: { Builtin: { MinTextLength: 20, Invert: false } } }, hasText] });
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  await showMode(page, "yaml");
  return { p, page };
}
const applyOff = (page) => page.button("Apply draft", page.barEl).disabled;

for (const [name, refuse, says] of [
  ["refused because the program was busy", refuseBusy, /^Not saved yet\. The step was changed after this was typed/],
  ["that the program could not read", () => ({ status: 422, body: { error: "yaml", index: 0, line: 5, message: "Made up: bad indent." } }), /^Line 5: Made up: bad indent\. The step was changed after this was typed/],
]) {
  test("Pipeline: a step's YAML " + name + " is kept through a change in the form, and listed until it is saved or taken back", async (t) => {
    const { p, page } = await yamlPage(t);
    p.next("/api/draft/ops", refuse);
    type(yamlBox(page), stepYaml(44));
    page.leave();
    await settled();
    assert.equal(applyOff(page), true);
    await showMode(page, "form");
    type(page.box("MinTextLength"), "31");
    page.leave();
    await settled();
    assert.equal(p.draft.file.Steps[0].Filter.Builtin.MinTextLength, 31, "the change in the form is saved");
    assert.match(flat(page.barEl), /1 to fix: Step 1, Step YAML: (Not saved yet|Line 5)/);
    assert.equal(applyOff(page), true);
    page.barEl.querySelector("a.ui-problem-link").click();
    await settled();
    assert.equal(yamlBox(page).value, stepYaml(44));
    assert.match(yamlSays(page), says);
    const sent = p.ops().length;
    await press(page, labels.pipeline.yamlBack);
    assert.equal(yamlBox(page).value, stepYaml(31));
    assert.equal(yamlSays(page), "");
    assert.equal(page.button(labels.pipeline.yamlBack), null);
    assert.equal(p.ops().length, sent, "the saved text is not a change");
    assert.equal(applyOff(page), false);
    assert.deepEqual(page.errors, []);
  });
}

test("Pipeline: a step's YAML that would write to a file that is there already is kept, with the reason under it", async (t) => {
  const { p, page } = await yamlPage(t);
  p.next("/api/draft/ops", () => ({ status: 409, body: { error: "exists", index: 0, path: ["Steps", 0, "Send", "JSONLines", "Path"], message: "Made up: that file is there already." } }));
  const text = JSON.stringify({ Send: { JSONLines: { Path: "a.jsonl" } } });
  type(yamlBox(page), text);
  page.leave();
  await settled();
  await press(page, "Cancel", page.document.body); // no password: the text is not saved
  assert.equal(yamlBox(page).value, text);
  assert.match(yamlSays(page), /that file is there already/);
  assert.equal(applyOff(page), true);
  assert.deepEqual(page.errors, []);
});

/** A step's YAML that was not saved, passed by a change in the form: it is in its box, and goes out only by a press. */
async function keptYaml(t) {
  const { p, page } = await yamlPage(t);
  p.next("/api/draft/ops", refuseBusy);
  type(yamlBox(page), stepYaml(44));
  page.leave();
  await settled();
  await showMode(page, "form");
  type(page.box("MinTextLength"), "31");
  page.leave();
  await settled();
  await showMode(page, "yaml");
  assert.equal(yamlBox(page).value, stepYaml(44));
  return { p, page };
}

test("Pipeline: the bar's link to a kept YAML waits for the change of the form that the press itself saves", async (t) => {
  const { p, page } = await yamlPage(t);
  p.next("/api/draft/ops", refuseBusy);
  type(yamlBox(page), stepYaml(44));
  page.leave();
  await settled();
  await showMode(page, "form");
  type(page.box("MinTextLength"), "31");
  page.leave(); // the press on the link takes the focus, and the click follows at once
  page.barEl.querySelector("a.ui-problem-link").click();
  await settled();
  assert.equal(yamlBox(page).value, stepYaml(44));
  assert.match(yamlSays(page), /The step was changed after this was typed/);
  await press(page, labels.pipeline.yamlBack);
  assert.equal(yamlBox(page).value, stepYaml(31));
  assert.equal(p.draft.file.Steps[0].Filter.Builtin.MinTextLength, 31);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a step's YAML that was kept can be saved as it is, or put back; focus goes to its box", async (t) => {
  const { p, page } = await keptYaml(t);
  const sent = p.ops().length;
  page.button(labels.pipeline.yamlSave).focus();
  await press(page, labels.pipeline.yamlSave);
  assert.deepEqual(p.ops().slice(sent), ["setStepYAML"]);
  assert.equal(p.draft.file.Steps[0].Filter.Builtin.MinTextLength, 44);
  assert.equal(page.button(labels.pipeline.yamlSave), null, "it is saved: there is nothing to choose");
  assert.equal(yamlSays(page), "");
  assert.equal(page.document.activeElement, yamlBox(page));
  const { page: other } = await keptYaml(t);
  other.button(labels.pipeline.yamlBack).focus();
  await press(other, labels.pipeline.yamlBack);
  assert.equal(yamlBox(other).value, stepYaml(31));
  assert.equal(other.document.activeElement, yamlBox(other));
  assert.deepEqual([...page.errors, ...other.errors], []);
});

test("Pipeline: a step's YAML that was refused twice does not say that the step was changed meanwhile", async (t) => {
  const { p, page } = await yamlPage(t);
  const redraw = async () => {
    p.writeDraft((f) => (f.Steps[1].Filter.Builtin.HasText = !f.Steps[1].Filter.Builtin.HasText)); // another tab, another step
    await settled();
  };
  for (const min of [44, 45]) {
    p.next("/api/draft/ops", refuseBusy);
    type(yamlBox(page), stepYaml(min));
    page.leave();
    await settled();
  }
  await redraw();
  assert.equal(yamlBox(page).value, stepYaml(45));
  assert.equal(yamlSays(page), "Not saved yet.");
  // One is saved while the next is typed: that one is typed over the saved one.
  let answer;
  p.next("/api/draft/ops", () => new Promise((r) => (answer = r)));
  type(yamlBox(page), stepYaml(46));
  page.leave();
  await until(() => answer, "the request");
  type(yamlBox(page), stepYaml(47));
  p.next("/api/draft/ops", refuseBusy);
  page.leave();
  answer();
  await settled();
  await redraw();
  assert.equal(p.draft.file.Steps[0].Filter.Builtin.MinTextLength, 46);
  assert.equal(yamlBox(page).value, stepYaml(47));
  assert.equal(yamlSays(page), "Not saved yet.");
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a value that waits for 'Apply again' is not lost when the step's YAML is saved without it", async (t) => {
  const p = program({ Steps: [{ Filter: { Builtin: { MinTextLength: 20, Invert: false } } }, hasText] });
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  p.next("/api/draft/ops", refuseBusy);
  type(page.box("MinTextLength"), "44");
  page.leave();
  await settled();
  await showMode(page, "yaml");
  type(yamlBox(page), JSON.stringify({ Filter: { Builtin: { MinTextLength: 20, Invert: true } } }));
  page.leave();
  await settled();
  assert.equal(p.draft.file.Steps[0].Filter.Builtin.Invert, true);
  assert.match(flat(page.barEl), /Text at least \(characters\): Not saved yet/);
  await showMode(page, "form");
  assert.equal(page.box("MinTextLength").value, "44");
  await press(page, "Apply again");
  assert.deepEqual(p.draft.file.Steps[0].Filter.Builtin, { MinTextLength: 44, Invert: true });
  // Now the YAML changes the very setting that waits: the older value is given up, and named.
  p.next("/api/draft/ops", refuseBusy);
  type(page.box("MinTextLength"), "45");
  page.leave();
  await settled();
  await showMode(page, "yaml");
  type(yamlBox(page), stepYaml(50));
  page.leave();
  await settled();
  assert.match(flat(page.content.querySelector(".p-notes")), /not saved: Text at least \(characters\) in step 1/);
  assert.equal(p.draft.file.Steps[0].Filter.Builtin.MinTextLength, 50);
  assert.equal(applyOff(page), false);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a secret that waits is given up when the step's YAML sends it to another address", async (t) => {
  const matrix = (server) => ({ Send: { Matrix: { Homeserver: server, RoomID: "!made-up:example.test", AccessToken: "made-up-0" } } });
  for (const [server, sent, left] of [["https://one.example.test", ["AccessToken=made-up-1"], null], ["https://two.example.test", [], /not saved: Access token in step 1/]]) {
    const p = program({ Steps: [matrix("https://one.example.test"), hasText] });
    const page = await openPage(p, "pipeline");
    t.after(page.close);
    p.next("/api/draft/ops", refuseBusy);
    page.button("Replace Access token").click();
    type(page.box("AccessToken"), "made-up-1");
    page.leave();
    await until(() => page.button("Apply again"), "Apply again");
    await showMode(page, "yaml");
    type(yamlBox(page), JSON.stringify({ ...matrix(server), Filter: {} }));
    page.leave();
    await settled();
    const again = page.button("Apply again");
    if (again) await press(page, "Apply again");
    assert.deepEqual(p.ops().slice(2), sent, server);
    if (left) assert.match(flat(page.content.querySelector(".p-notes")), left);
    assert.deepEqual(page.errors, []);
  }
});

const apprise = (URLs) => ({ Send: { Apprise: { URL: "https://apprise.example.test/", URLs } } });

for (const [name, file, at] of [
  ["pipeline", (URLs) => ({ Steps: [apprise(URLs), hasText] }), (f) => f.Steps[0]],
  ["settings", (URLs) => ({ ACARSProcessorSettings: { Database: { Enabled: true } }, Digest: { Schedule: "daily", ...apprise(URLs) }, Steps: [longEnough] }), (f) => f.Digest],
]) {
  const open = async (t, URLs) => {
    const p = program(file(URLs));
    const page = await openPage(p, name);
    t.after(page.close);
    return { p, page, box: () => page.box("URLs"), says: () => flat(page.wrap("URLs")), press: (what) => press(page, what + " Notification addresses", page.wrap("URLs")), draft: () => p.draft && at(p.draft.file).Send.Apprise };
  };

  test(name + ": a list of stored addresses is not in a box; Replace takes new ones in place of all of them", async (t) => {
    const { p, page, box, says, press, draft } = await open(t, ["made-up://one", "made-up://two", "made-up://three"]);
    assert.equal(box().hidden, true);
    assert.equal(box().value, "");
    assert.match(says(), /3 stored/);
    assert.doesNotMatch(says(), /object|Set/);
    await press("Replace");
    assert.equal(box().hidden, false);
    assert.equal(box().value, "");
    await press("Cancel");
    assert.equal(box().hidden, true);
    assert.deepEqual(p.ops(), [], "Cancel leaves the stored ones alone");
    await press("Replace");
    type(box(), "made-up://fo");
    await settled();
    type(box(), " made-up://four \n\nmade-up://five");
    await settled();
    assert.deepEqual(p.ops(), [], "a part of an address is never sent");
    page.leave();
    await settled();
    assert.deepEqual(draft().URLs, ["made-up://four", "made-up://five"]);
    assert.equal(p.ops().length, 1);
    assert.deepEqual(page.errors, []);
  });

  test(name + ": a list of references is readable, and an empty list has its box at once", async (t) => {
    const refs = await open(t, ["${MADE_UP_ONE}", "file:/made/up"]);
    assert.match(refs.says(), /Stored: \$\{MADE_UP_ONE\}, file:\/made\/up/);
    const mixed = await open(t, ["${MADE_UP_ONE}", "made-up://two"]);
    assert.match(mixed.says(), /2 stored/);
    const none = await open(t, []);
    assert.equal(none.box().hidden, false);
    type(none.box(), "made-up://one");
    none.page.leave();
    await settled();
    assert.deepEqual(none.draft().URLs, ["made-up://one"]);
    for (const { page } of [refs, mixed, none]) assert.deepEqual(page.errors, []);
  });

  test(name + ": a list of stored addresses is entered again when the server they are sent to changes", async (t) => {
    const { p, page, box, says, draft } = await open(t, ["made-up://one", "made-up://two"]);
    type(page.box("URL"), "https://other.example.test/");
    page.leave();
    await settled();
    assert.match(says(), /Enter this again/);
    assert.deepEqual(p.ops(), []);
    type(box(), "made-up://one\nmade-up://two");
    page.leave();
    await settled();
    assert.deepEqual(draft(), { URL: "https://other.example.test/", URLs: ["made-up://one", "made-up://two"] });
    // The program asks for each address of the list: the list has one box for them.
    const list = [...(name === "pipeline" ? ["Steps", 0] : ["Digest"]), "Send", "Apprise"];
    p.next("/api/draft/ops", () => ({ status: 422, body: { error: "secret_needed", index: 0, paths: [[...list, "URLs", 0], [...list, "URLs", 1]], message: "Made up." } }));
    page.box("Public").focus();
    page.box("Public").checked = true;
    page.box("Public").dispatchEvent(new Event("change", { bubbles: true }));
    page.leave();
    await settled();
    assert.match(says(), /Enter this again/);
    type(box(), "made-up://six");
    page.leave();
    await settled();
    assert.deepEqual(draft(), { URL: "https://other.example.test/", URLs: ["made-up://six"], Public: true });
    assert.deepEqual(page.errors, []);
  });
}

test("Pipeline: the address that waits for its secret still waits after the step's YAML was opened", async (t) => {
  const p = program({ Steps: [{ Send: { Webhook: { URL: "https://old.example.test/", Method: "POST", Headers: [] } } }, hasText] });
  p.writeDraft((f) => (f.Steps[0].Send.Webhook.Method = "PUT"));
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  p.next("/api/draft/ops", () => ({ status: 422, body: { error: "secret_needed", index: 0, paths: [["Steps", 0, "Send", "Webhook", "URL"]], message: "Made up." } }));
  type(page.box("Method"), "PATCH");
  page.leave();
  await settled();
  const waits = flat(page.barEl);
  assert.match(waits, /1 to fix/);
  await showMode(page, "yaml");
  assert.equal(flat(page.barEl), waits);
  assert.equal(flat(page.content.querySelector(".p-notes")), "");
  assert.deepEqual(page.errors, []);
});

test("Pipeline: what is being typed as a step's YAML stays when another tab changes the draft, and is saved when the box is left", async (t) => {
  const { p, page } = await yamlPage(t);
  type(yamlBox(page), stepYaml(44));
  yamlBox(page).setSelectionRange(3, 5);
  p.writeDraft((f) => (f.Steps[1].Filter.Builtin.HasText = false));
  await settled();
  assert.equal(yamlBox(page).value, stepYaml(44));
  assert.equal(page.document.activeElement, yamlBox(page));
  assert.deepEqual([yamlBox(page).selectionStart, yamlBox(page).selectionEnd], [3, 5]);
  assert.equal(yamlSays(page), "", "the step itself is as it was");
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 9));
  await settled();
  assert.equal(yamlBox(page).value, stepYaml(44));
  assert.match(yamlSays(page), /The step was changed after this was typed/);
  page.leave();
  await settled();
  assert.deepEqual(p.ops(), ["setStepYAML"]);
  assert.equal(p.draft.file.Steps[0].Filter.Builtin.MinTextLength, 44);
  assert.equal(yamlSays(page), "");
  // Nothing typed: the box shows the draft as another tab left it.
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 8));
  await settled();
  assert.equal(yamlBox(page).value, stepYaml(8));
  assert.deepEqual(page.errors, []);
});

test("Pipeline: text being typed as a step's YAML is not put in the step that has its id after another tab's Apply", async (t) => {
  const { p, page } = await yamlPage(t);
  type(yamlBox(page), stepYaml(44));
  p.writeDraft((f) => f.Steps.unshift(near), true);
  p.runDraft();
  await until(() => /running config changed/.test(flat(page.content.querySelector(".p-notes"))), "the notice");
  assert.equal(yamlBox(page).value, stepYaml(44));
  page.leave();
  await settled();
  assert.deepEqual(p.ops(), []);
  assert.match(flat(page.content.querySelector(".p-notes")), /not saved: Step YAML in step 1/);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a move that waits for 'Apply again' is listed by the bar, and holds Apply back", async (t) => {
  const p = program({ Steps: [longEnough, hasText] });
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  p.next("/api/draft/ops", refuseBusy);
  page.content.querySelectorAll(".ui-editor-head button").find((b) => /^Move down/.test(b.textContent)).click();
  await settled();
  assert.match(flat(page.barEl), /1 to fix: Step 1, Move: Not saved yet/);
  assert.equal(applyOff(page), true);
  page.barEl.querySelector("a.ui-problem-link").click();
  await settled();
  assert.equal(page.document.activeElement, page.button("Apply again"));
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a refused change of the step list does not take 'Apply again' from the move that waits", async (t) => {
  const p = program({ Steps: [longEnough, hasText] });
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  p.next("/api/draft/ops", refuseBusy);
  page.content.querySelectorAll(".ui-editor-head button").find((b) => /^Move down/.test(b.textContent)).click();
  await settled();
  p.next("/api/draft/ops", () => ({ status: 422, body: { error: "op", index: 0, message: "Made up: that step cannot be added." } }));
  page.content.querySelector(".p-list").dispatchEvent(new CustomEvent("bap:add-step", { bubbles: true, detail: { kind: "Send", module: "Webhook" } }));
  await settled();
  assert.match(flat(page.content.querySelector(".p-notes")), /that step cannot be added/);
  assert.match(flat(page.barEl), /1 to fix: Step 1, Move: Not saved yet/);
  assert.equal(applyOff(page), true);
  await press(page, "Apply again");
  assert.equal(p.ops().at(-1), "moveStep");
  assert.equal(applyOff(page), false);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a step that the program refuses to add for the file it would write says why", async (t) => {
  const p = program({ Steps: [longEnough] });
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  const step = ["Steps", 1, "Send", "JSONLines", "Path"];
  p.next("/api/draft/ops", () => ({ status: 409, body: { error: "exists", index: 0, path: step, message: "Made up: that file is there already." } }));
  page.content.querySelector(".p-list").dispatchEvent(new CustomEvent("bap:add-step", { bubbles: true, detail: { kind: "Send", module: "JSONLines" } }));
  await settled();
  await press(page, "Cancel", page.document.body); // no password: the step is not added
  assert.match(flat(page.content.querySelector(".p-notes")), /that file is there already/);
  type(page.box("MinTextLength"), "21");
  page.leave();
  await settled();
  assert.equal(flat(page.content.querySelector(".p-notes")), "", "the sentence goes with the next write that goes through");
  assert.deepEqual(page.errors, []);
});

for (const [name, path, file, tag] of [
  ["Pipeline", ["Steps", 0, "Filter", "Geofence", "Zones"], (zones) => ({ Steps: [{ Filter: { Geofence: { Mode: "inside", Zones: zones } } }, hasText] }), "RadiusNm"],
  ["Settings", ["ACARSProcessorSettings", "ACARSHub", "Additional"], (rows) => ({ ACARSProcessorSettings: { ACARSHub: { Additional: rows } }, Steps: [hasText] }), "Port"],
]) {
  test(name + ": what is typed in a row and not saved stays in that row when another one is added, moved or deleted", async (t) => {
    const p = program(file([{ [tag]: 1 }, { [tag]: 2 }, { [tag]: 3 }]));
    p.writeDraft((f) => (f.ACARSProcessorSettings = { ...f.ACARSProcessorSettings, Timezone: "UTC" }));
    const page = await openPage(p, name.toLowerCase());
    t.after(page.close);
    const list = () => page.content.querySelector('.ui-rows[data-key="' + path.at(-1) + '"]');
    const boxes = () => list().querySelectorAll('.ui-field[data-key="' + tag + '"] input');
    const shown = () => boxes().map((x) => x.value + (x.getAttribute("aria-invalid") === "true" ? "!" : ""));
    const row = (i, word) => list().querySelectorAll(".ui-set-row")[i].querySelectorAll("button").find((b) => b.textContent.startsWith(word));
    const inDraft = () => path.reduce((at, k) => at[k], p.draft.file).map((x) => x[tag]);
    const act = async (button) => {
      button.click();
      page.leave();
      await settled();
    };
    type(boxes()[1], "2x");
    await settled();
    p.next("/api/draft/ops", () => ({ status: 422, body: { error: "op", index: 0, message: "Made up: too large." } }));
    type(boxes()[2], "33");
    page.leave();
    await settled();
    assert.deepEqual(shown(), ["1", "2x!", "33!"]);
    await act(list().querySelector(".ui-set-add"));
    assert.deepEqual(shown(), ["1", "2x!", "33!", ""]);
    await act(row(2, "Move up"));
    assert.deepEqual(shown(), ["1", "33!", "2x!", ""]);
    await act(row(0, "Delete"));
    assert.deepEqual(shown(), ["33!", "2x!", ""]);
    assert.deepEqual(inDraft(), [3, 2, undefined]);
    assert.match(flat(page.barEl), /2 problems/);
    type(boxes()[0], "4");
    type(boxes()[1], "5");
    page.leave();
    await settled();
    assert.deepEqual(inDraft(), [4, 5, undefined]);
    await act(row(1, "Delete"));
    assert.deepEqual(inDraft(), [4, undefined]);
    assert.deepEqual(page.errors, []);
  });
}

test("Pipeline: when Apply cannot save what is typed, it says that the draft was not applied and why", async (t) => {
  const p = program({ Steps: [longEnough, hasText] });
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  p.next("/api/draft/ops", refuseBusy);
  type(page.box("MinTextLength"), "44");
  await press(page, "Apply draft");
  assert.deepEqual(applied(p), []);
  const said = await until(page.said, "the words for a screen reader");
  assert.match(said, /The draft was not applied\. 1 to fix: Step 1, Text at least \(characters\): Not saved yet/);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: check boxes, rows, names of a map and a cleared box show what was typed after a redraw", async (t) => {
  const zones = [{ Name: "one", Center: "1,1", RadiusNm: 5 }];
  const p = program({ Steps: [
    { Filter: { Builtin: { Kinds: ["oooi"], MinTextLength: 20 } } },
    { Filter: { Geofence: { Mode: "inside", Zones: zones } } },
    { Annotate: { Airline: { Codes: { AAA: "Made up" } } } },
  ] });
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  const kinds = () => page.wrap("Kinds").querySelectorAll("input").filter((x) => x.checked).map((x) => x.value);
  const other = page.wrap("Kinds").querySelectorAll("input").find((x) => !x.checked);
  const redraw = async () => {
    p.writeDraft((f) => (f.ACARSProcessorSettings = { Timezone: "UTC", LLM: { MaxConcurrentCalls: p.requests.length } })); // another tab
    await settled();
  };
  const open = async (id) => {
    page.content.querySelector('.p-list [data-step="' + id + '"]').click();
    await settled();
  };
  p.next("/api/draft/ops", refuseBusy);
  other.checked = true;
  other.dispatchEvent(new Event("change", { bubbles: true }));
  type(page.box("MinTextLength"), "");
  page.leave();
  await settled();
  await redraw();
  assert.deepEqual(kinds().sort(), ["oooi", other.value].sort());
  assert.equal(page.box("MinTextLength").value, "", "a box that was cleared is still clear");
  page.barEl.querySelectorAll(".ui-problems a").find((a) => /Kind/.test(a.textContent)).click();
  assert.equal(page.document.activeElement, page.wrap("Kinds").querySelector("input"));
  page.leave();

  await open("s2");
  p.next("/api/draft/ops", refuseBusy);
  page.content.querySelector(".ui-set-add").click();
  const last = () => page.content.querySelectorAll(".ui-set-row").at(-1).querySelector('.ui-field[data-key="Name"] input');
  type(last(), "two");
  page.leave();
  await settled();
  await redraw();
  assert.deepEqual(page.content.querySelectorAll('.ui-set-row .ui-field[data-key="Name"] input').map((x) => x.value), ["one", "two"]);

  await open("s3");
  p.next("/api/draft/ops", refuseBusy);
  page.content.querySelector(".ui-set-add").click();
  const inputs = () => page.content.querySelectorAll(".ui-set-row").map((r) => r.querySelectorAll("input").map((x) => x.value).join("="));
  type(page.content.querySelectorAll(".ui-set-row").at(-1).querySelectorAll("input")[0], "BBB");
  type(page.content.querySelectorAll(".ui-set-row").at(-1).querySelectorAll("input")[1], "Second");
  page.leave();
  await settled();
  await redraw();
  assert.deepEqual(inputs(), ["AAA=Made up", "BBB=Second"]);

  // All of it goes out as it was typed.
  await press(page, "Apply again");
  assert.deepEqual(p.draft.file.Steps.map((s) => s.Filter && s.Filter.Builtin ? s.Filter.Builtin.Kinds.length + " " + s.Filter.Builtin.MinTextLength : s.Filter ? s.Filter.Geofence.Zones.map((z) => z.Name).join() : Object.keys(s.Annotate.Airline.Codes).join()), ["2 undefined", "one,two", "AAA,BBB"]);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a read that was on its way when the draft changed does not bring the older draft back", async (t) => {
  const p = program({ Steps: [longEnough, hasText] });
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  let answer;
  p.next("/api/config", () => new Promise((r) => (answer = r)));
  const old = p.config();
  p.send("resync", {});
  await until(() => answer, "the read on its way");
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 31));
  await settled();
  answer({ status: 200, body: old });
  await settled();
  assert.equal(page.box("MinTextLength").value, "31");
  assert.deepEqual(page.errors, []);
});

// ---------- Settings ----------

const place = { ACARSProcessorSettings: { Timezone: "UTC", LLM: { MaxConcurrentCalls: 2 } }, Steps: [longEnough] };

test("Settings: Apply right after typing saves what was typed first, and blames no other tab", async (t) => {
  const p = program(place);
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "settings");
  t.after(page.close);
  type(page.box("MaxConcurrentCalls"), "3");
  p.next("/api/apply", started);
  await press(page, "Apply draft");
  assert.deepEqual(p.ops(), ["MaxConcurrentCalls=3"]);
  assert.deepEqual(applied(p), [p.draft.rev]);
  assert.doesNotMatch(flat(page.barEl), /another tab/);
  assert.deepEqual(page.errors, []);
});

test("Settings: a value that is not valid is listed by the bar, which leads to its box, and holds Apply back", async (t) => {
  const p = program(place);
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "settings");
  t.after(page.close);
  type(page.box("MaxConcurrentCalls"), "3x");
  page.leave();
  await settled();
  assert.equal(page.button("Apply draft", page.barEl).disabled, true);
  page.barEl.querySelector("a.ui-problem-link").click();
  assert.equal(page.document.activeElement, page.box("MaxConcurrentCalls"));
  type(page.box("MaxConcurrentCalls"), "3");
  page.leave();
  await settled();
  assert.equal(page.button("Apply draft", page.barEl).disabled, false);
  assert.deepEqual(page.errors, []);
});

test("Settings: a job that ends while the page writes does not leave it on an old revision", async (t) => {
  const p = program(place);
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "settings");
  t.after(page.close);
  let answer;
  p.next("/api/draft/ops", () => new Promise((r) => (answer = r)));
  type(page.box("MaxConcurrentCalls"), "3");
  page.leave();
  await until(() => answer, "the write on its way");
  p.runDraft(); // a phone applied the draft
  await settled();
  answer({ status: 409, body: { error: "rev", draft: null } });
  await settled();
  type(page.box("MaxConcurrentCalls"), "4");
  page.leave();
  await settled();
  assert.equal(p.draft && p.draft.file.ACARSProcessorSettings.LLM.MaxConcurrentCalls, 4);
  assert.doesNotMatch(flat(page.content.querySelector(".p-notes")), /another tab/);
  assert.deepEqual(page.errors, []);
});

test("Settings: a read that was on its way when the draft changed does not bring the older draft back", async (t) => {
  const p = program(place);
  p.writeDraft((f) => (f.ACARSProcessorSettings.LLM.MaxConcurrentCalls = 3));
  const page = await openPage(p, "settings");
  t.after(page.close);
  let answer;
  p.next("/api/config", () => new Promise((r) => (answer = r)));
  const old = p.config();
  p.send("resync", {});
  await until(() => answer, "the read on its way");
  p.writeDraft((f) => (f.ACARSProcessorSettings.LLM.MaxConcurrentCalls = 5));
  await settled();
  answer({ status: 200, body: old });
  await settled();
  assert.equal(page.box("MaxConcurrentCalls").value, "5");
  p.next("/api/apply", started);
  await press(page, "Apply draft");
  assert.deepEqual(applied(p), [p.draft.rev], "the bar has the newer draft too");
  assert.deepEqual(page.errors, []);
});

// The config is there first, and the page waits for the other thing it reads: a draft that comes then is the newer one.
test("Settings: a draft that comes while the access list is read is not replaced by the older one", async (t) => {
  const p = program(place);
  p.writeDraft((f) => (f.ACARSProcessorSettings.LLM.MaxConcurrentCalls = 3));
  const page = await openPage(p, "settings");
  t.after(page.close);
  let answer;
  p.next("/api/access", () => new Promise((r) => (answer = r)));
  p.send("resync", {});
  await until(() => answer, "the read of the access list on its way");
  p.writeDraft((f) => (f.ACARSProcessorSettings.LLM.MaxConcurrentCalls = 5));
  await settled();
  answer({ status: 200, body: {} });
  await settled();
  assert.equal(page.box("MaxConcurrentCalls").value, "5");
  p.next("/api/apply", started);
  await press(page, "Apply draft");
  assert.deepEqual(applied(p), [p.draft.rev], "the bar has the newer draft too");
  assert.deepEqual(page.errors, []);
});

test("Settings: a choice, a switch and a cleared box show what was chosen after a redraw", async (t) => {
  const p = program({ ACARSProcessorSettings: { Timezone: "UTC", ColorOutput: false, BlockPrivateAddresses: true, LLM: { MaxConcurrentCalls: 7 } }, Steps: [longEnough] });
  const page = await openPage(p, "settings");
  t.after(page.close);
  const color = () => page.wrap("ColorOutput").querySelector("select");
  p.next("/api/draft/ops", refuseBusy);
  choose(color(), "on");
  page.box("BlockPrivateAddresses").checked = false;
  page.box("BlockPrivateAddresses").dispatchEvent(new Event("change", { bubbles: true }));
  type(page.box("MaxConcurrentCalls"), "");
  page.leave();
  await settled();
  const cleared = page.box("MaxConcurrentCalls").value;
  p.status = { ...p.status, readOnly: { reason: "made up" } }; // the page is drawn again as a whole
  p.send("status", p.status);
  await settled();
  p.status = { ...p.status, readOnly: null };
  p.send("status", p.status);
  await until(() => !color().disabled, "the page drawn again");
  assert.equal(color().value, "on");
  assert.equal(page.box("BlockPrivateAddresses").checked, false);
  assert.notEqual(cleared, "7");
  assert.notEqual(page.box("MaxConcurrentCalls").value, "7");
  await press(page, "Apply again");
  const s = p.draft.file.ACARSProcessorSettings;
  assert.deepEqual([s.ColorOutput, s.BlockPrivateAddresses, s.LLM.MaxConcurrentCalls], [true, false, undefined]);
  assert.deepEqual(page.errors, []);
});

test("Settings: a receiver that the program refuses to add for the file it would write says why", async (t) => {
  const p = program({ ACARSProcessorSettings: { Timezone: "UTC" }, Digest: { At: "07:00", Send: { Webhook: { URL: "http://192.0.2.1/" } } }, Steps: [longEnough] });
  const page = await openPage(p, "settings");
  t.after(page.close);
  p.next("/api/draft/ops", () => ({ status: 409, body: { error: "exists", index: 0, path: ["Digest", "Send", "JSONLines", "Path"], message: "Made up: that file is there already." } }));
  page.content.querySelector(".ui-set-add").dispatchEvent(new CustomEvent("bap:receiver-add", { bubbles: true, detail: { module: "JSONLines" } }));
  await settled();
  await press(page, "Cancel", page.document.body);
  assert.match(flat(page.content.querySelector(".p-notes")), /that file is there already/);
  assert.deepEqual(page.errors, []);
});

test("Settings: a digest receiver's Post unredacted is off while the receiver is not public, as in a step", async (t) => {
  const p = program({ ACARSProcessorSettings: { Database: { Enabled: true } }, Digest: { Schedule: "daily", Send: { Apprise: { URL: "http://192.0.2.1/" } } }, Steps: [longEnough] });
  const page = await openPage(p, "settings");
  t.after(page.close);
  const box = () => page.box("AllowUnredactedPublic");
  const says = () => flat(page.wrap("AllowUnredactedPublic").querySelector(".hint"));
  const flip = async (on) => {
    page.box("Public").focus();
    page.box("Public").checked = on;
    page.box("Public").dispatchEvent(new Event("change", { bubbles: true }));
  };
  assert.equal(box().disabled, true);
  assert.match(says(), /^Only for a public receiver/);
  await flip(true);
  assert.equal(box().disabled, false, "at once");
  page.leave();
  await settled();
  assert.equal(p.draft.file.Digest.Send.Apprise.Public, true);
  assert.equal(box().disabled, false);
  assert.doesNotMatch(says(), /^Only for a public receiver/);
  p.send("status", { ...p.status, readOnly: { reason: "made up" } });
  await settled();
  assert.equal(box().disabled, true);
  assert.deepEqual(page.errors, []);
});

test("Settings: a refusal under another setting goes when the change it was about is made again, or the running config changes", async (t) => {
  const file = ["ACARSProcessorSettings", "Database", "SQLiteDatabasePath"];
  const refuse = () => ({ status: 409, body: { error: "exists", index: 0, path: file, message: "Made up: that file is there already." } });
  const base = { ACARSProcessorSettings: { Timezone: "UTC", Database: { Enabled: false, SQLiteDatabasePath: "a.db" } }, Steps: [longEnough] };
  const p = program(base);
  const page = await openPage(p, "settings");
  t.after(page.close);
  const enabled = () => page.content.querySelectorAll('.ui-field[data-key="Enabled"]').find((x) => /"Database"/.test(x.getAttribute("data-path"))).querySelector("input");
  const under = () => flat(page.wrap("SQLiteDatabasePath").querySelector(".field-error"));
  const flip = async (on) => {
    enabled().focus();
    enabled().checked = on;
    enabled().dispatchEvent(new Event("change", { bubbles: true }));
    page.leave();
    await settled();
  };
  const turnOn = async () => {
    p.next("/api/draft/ops", refuse);
    await flip(true);
    await press(page, "Cancel", page.document.body); // no password: the refusal stands
  };
  await turnOn();
  assert.match(under(), /that file is there already/);
  assert.equal(enabled().checked, false, "the switch goes back to what is saved");
  await flip(true); // this time the program takes it
  assert.equal(p.draft.file.ACARSProcessorSettings.Database.Enabled, true);
  assert.equal(under(), "");
  await flip(false);
  await turnOn();
  assert.match(under(), /that file is there already/);
  p.runDraft();
  await settled();
  assert.equal(under(), "");
  assert.deepEqual(page.errors, []);
});

test("Replay: a result that could not be read at the end of the run is read with the next status", async (t) => {
  const p = program({ Steps: [hasText] });
  const result = { source: { name: "Recording", lines: 50 }, ranAt: "2026-12-23T11:00:00Z", runningRev: "run1", draftRev: "", running: side({ s1: 40 }), draft: null, newly: 0, nolonger: 0, same: 50, stale: false };
  const job = (state) => ({ id: "p5", state, linesRead: 10, startedAt: "2026-12-23T12:00:00Z" });
  p.replay = { job: job("running"), result };
  const page = await openPage(p, "replay");
  t.after(page.close);
  p.replay = { job: job("done"), result: { ...result, running: side({ s1: 33 }) } };
  p.next("/api/replay", () => "offline");
  p.send("replay", { replay: job("done") });
  await settled();
  p.send("status", { ...p.status, replay: job("done") });
  await settled();
  assert.deepEqual(bySteps(page), ["Has text: 33"]);
  assert.deepEqual(page.errors, []);
});

test("Replay: a config that could not be read after an Apply is not shown as the one that runs", async (t) => {
  const p = program({ Steps: [hasText] });
  p.writeDraft((f) => f.Steps.unshift(near));
  const page = await openPage(p, "replay");
  t.after(page.close);
  await settled();
  p.next("/api/replay", () => "offline");
  p.runDraft();
  await settled();
  assert.match(flat(page.content), /The replay could not be read again\./);
  assert.deepEqual(page.errors, []);
});

// ---------- Redraws, presses and what a person is reading ----------

const rows = (page) => page.content.querySelectorAll("tr[data-id]").map((r) => r.dataset.id);

test("Messages: a press on a row opens it although messages arrive meanwhile, and they are listed after it", async (t) => {
  const p = program({ Steps: [hasText, longEnough] });
  p.records = [record(2, 1), record(1, 1)];
  const page = await openPage(p, "messages", "?msg=m2");
  t.after(page.close);
  const row = page.content.querySelector('tr[data-id="m1"]');
  const there = await page.press(row.querySelector(".ui-rowbtn"), async () => {
    for (let n = 3; n < 9; n++) p.send("message", record(n, 1));
    await settled();
  });
  assert.ok(there, "the row under the pointer is the one that was there");
  assert.equal(page.content.querySelector('tr[aria-current="true"]').dataset.id, "m1");
  await until(() => rows(page)[0] === "m8", "the messages that came during the press");
  assert.deepEqual(rows(page), ["m8", "m7", "m6", "m5", "m4", "m3", "m2", "m1"]);
  assert.deepEqual(page.errors, []);
});

test("Messages: the empty page follows the sources, and its button keeps the focus", async (t) => {
  const source = (state) => [{ name: "ACARS", type: "acars", state }];
  const p = program({ Steps: [hasText] }, { sources: source("connecting") });
  const page = await openPage(p, "messages");
  t.after(page.close);
  assert.match(flat(page.content), /No messages yet ?ACARS connecting\. Nothing has reached/);
  const go = page.button("Open Pipeline", page.content);
  go.focus();
  p.send("status", { ...p.status, sources: source("connected") });
  assert.match(flat(page.content), /ACARS connected\. Nothing has reached/);
  p.send("status", { ...p.status, run: { ...p.status.run, state: "failed" } });
  assert.match(flat(page.content), /The program is not running/);
  assert.equal(page.document.activeElement, go);
  assert.deepEqual(page.errors, []);
});

test("Messages: many events in one frame draw the list once", async (t) => {
  const p = program({ Steps: [hasText, longEnough] });
  p.records = [record(1, 1)];
  const page = await openPage(p, "messages");
  t.after(page.close);
  const results = page.content.querySelector(".m-results");
  let drawn = 0;
  const replace = results.replaceChildren.bind(results);
  results.replaceChildren = (...x) => (drawn++, replace(...x));
  for (let n = 2; n < 40; n++) p.send("message", record(n, 1));
  await until(() => rows(page).includes("m39"), "the messages");
  assert.equal(drawn, 1);
  assert.deepEqual(page.errors, []);
});

test("Messages: reading everything again leaves the message that is read alone, unless it changed", async (t) => {
  const p = program({ Steps: [hasText, longEnough] });
  p.records = [record(2, 1), record(1, 1)];
  const page = await openPage(p, "messages", "?msg=m2");
  t.after(page.close);
  const panel = page.content.querySelector(".m-panel");
  const reads = () => p.requests.filter((r) => r.path === "/api/messages").length;
  const again = async () => {
    const before = reads();
    p.send("preview", { preview: { state: "done" } });
    await until(() => reads() > before, "the messages read again");
    await settled();
  };
  const first = panel.children[0];
  panel.scrollTop = 120;
  await again();
  assert.equal(panel.children[0], first, "nothing was drawn under the reader");
  assert.equal(panel.scrollTop, 120);
  // The message now has what the draft would do with it: the panel gets its Draft part, and stays where it was scrolled to.
  p.records = [{ ...record(2, 1), draft: { outcome: { state: "passed" }, trace: [passed("s1"), passed("s2")] } }, record(1, 1)];
  await again();
  assert.notEqual(panel.children[0], first);
  assert.equal(panel.scrollTop, 120);
  page.content.querySelector('tr[data-id="m1"] .ui-rowbtn').click();
  await settled();
  assert.equal(panel.scrollTop, 0, "another message starts at its top");
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a press on a step opens it although the value of the box that was left is saved meanwhile", async (t) => {
  const p = program({ Steps: [longEnough, hasText] });
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  type(page.box("MinTextLength"), "44");
  const row = page.content.querySelector('.p-list [data-step="s2"]');
  const there = await page.press(row, async () => {
    row.focus(); // as a browser does: the box is left, and its value goes out
    await until(() => p.ops().length, "the write");
    await settled();
  });
  assert.ok(there);
  assert.deepEqual(p.ops(), ["MinTextLength=44"]);
  assert.ok(page.wrap("HasText"), "the second step is open");
  assert.deepEqual(page.errors, []);
});

test("Pipeline: coming back to the tab leaves typed YAML alone when nothing changed meanwhile", async (t) => {
  const p = program({ Steps: [longEnough, hasText] });
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  const radio = page.content.querySelector('input[type="radio"][value="yaml"]');
  radio.checked = true;
  radio.dispatchEvent(new Event("change", { bubbles: true }));
  await settled();
  const area = page.content.querySelector(".ui-yaml textarea");
  type(area, "half a line");
  const reads = p.requests.length;
  p.send("resync", {});
  await until(() => p.requests.length > reads, "the read");
  await settled();
  assert.equal(page.content.querySelector(".ui-yaml textarea"), area);
  assert.equal(area.value, "half a line");
  assert.deepEqual(page.errors, []);
});

test("Pipeline: an Apply this tab did not hear of drops what was typed for the old steps, and says so when it was not valid", async (t) => {
  const p = program({ Steps: [longEnough, hasText] });
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  type(page.box("MinTextLength"), "12a");
  page.leave();
  await settled();
  // The tab was hidden: another tab put a step first and applied it, and this one has no event of it.
  p.writeDraft((f) => f.Steps.unshift(near), true);
  p.running = { rev: "run9", file: p.draft.file };
  p.draft = null;
  p.status = { ...p.status, run: { ...p.status.run, id: 2 } };
  p.send("resync", {});
  await until(() => /running config changed/.test(flat(page.content.querySelector(".p-notes"))), "the notice");
  await press(page, labels.draftbar.loadNewConfig);
  assert.equal(page.content.querySelectorAll('.p-list [data-step]').length, 3);
  assert.equal(page.content.querySelector('[aria-invalid="true"]'), null, "step s1 is another step now");
  assert.deepEqual(page.errors, []);
});

/** The page with an added step whose value waits for "Apply again", and what that step is called in the list. */
async function addedPage(t, ids, first = hasText) {
  const p = program({ Steps: [first] });
  p.writeDraft((f) => f.Steps.push(longEnough));
  p.ids = ids;
  const page = await openPage(p, "pipeline", "?step=" + ids[1]);
  t.after(page.close);
  p.next("/api/draft/ops", () => ({ status: 409, body: { error: "busy", message: "Made up: busy." } }));
  type(page.box("MinTextLength"), "44");
  page.leave();
  await until(() => page.button("Apply again"), "Apply again");
  return { p, page };
}

test("Pipeline: a value that waits for an added step is not written to the step another tab added after Discard", async (t) => {
  const { p, page } = await addedPage(t, ["s1", "n1"]);
  // The tab was hidden: it hears of neither.
  p.draft = null;
  p.writeDraft((f) => f.Steps.push({ Filter: { Builtin: { MinTextLength: 3 } } }), true);
  p.ids = ["s1", "n2"];
  p.send("resync", {});
  await until(() => /is gone/.test(flat(page.content.querySelector(".p-notes"))), "the sentence");
  assert.match(flat(page.content.querySelector(".p-notes")), /The step is gone, so this was not saved: Text at least \(characters\) in step 2 \(44\)\./);
  assert.equal(page.button("Apply again"), null);
  assert.equal(p.ops().length, 1);
  assert.equal(p.draft.file.Steps[1].Filter.Builtin.MinTextLength, 3);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: what waits for an added step goes with it when the program was started again and numbers it anew", async (t) => {
  const { p, page } = await addedPage(t, ["s1", "n4"]);
  p.ids = ["s1", "n1"];
  p.send("resync", {});
  await until(() => page.content.querySelector('.p-list [data-step="n1"]'), "the step under its new id");
  assert.equal(page.box("MinTextLength").value, "44", "the step stays open, with what was typed");
  await press(page, "Apply again");
  assert.deepEqual(p.ops().slice(1), ["MinTextLength=44"]);
  assert.equal(p.draft.file.Steps[1].Filter.Builtin.MinTextLength, 44);
  assert.deepEqual(page.errors, []);
});

// ---------- What waits belongs to the place it was typed for ----------

const notesOf = (page) => flat(page.content.querySelector(".p-notes"));
const rowBoxes = (page, tag) => page.content.querySelectorAll('.ui-set-row .ui-field[data-key="' + tag + '"] input');
const rowButton = (page, i, word) => page.content.querySelectorAll(".ui-set-row")[i].querySelectorAll("button").find((b) => b.textContent.startsWith(word));
const zoned = () => ({ Steps: [{ Filter: { Geofence: { Mode: "inside", Zones: ["one", "two", "three"].map((Name, i) => ({ Name, Center: "1,1", RadiusNm: i + 1 })) } } }, hasText] });
const hooked = () => ({ Steps: [{ Send: { Webhook: { URL: "https://made-up.example.test/", Method: "POST", Headers: [{ Name: "X-A", Value: "a-secret" }, { Name: "X-B", Value: "b-secret" }] } } }, hasText] });
const headersOf = (p) => (p.draft || p.running).file.Steps[0].Send.Webhook.Headers.map((x) => x.Name + "=" + (typeof x.Value === "string" ? x.Value : "kept"));

test("Pipeline: a provider above one with an address of its own can be deleted: the address is asked for again, and Apply comes back", async (t) => {
  const providers = ["Steps", 0, "Annotate", "ADSBProviders", "Providers"];
  const p = program({ Steps: [{ Annotate: { ADSBProviders: { Providers: [{ Name: "adsb.lol" }, { Name: "tar1090", URL: "https://tar.example.test/" }] } } }, hasText] });
  p.writeDraft((f) => (f.Steps[1].Filter.Builtin.HasText = false));
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  p.next("/api/draft/ops", () => ({ status: 422, body: { error: "secret_needed", index: 0, paths: [[...providers, 0, "URL"]], message: "Made up." } }));
  rowButton(page, 0, "Delete").click();
  page.leave();
  await settled();
  assert.match(flat(page.barEl), /1 to fix/, "a box asks for it");
  assert.equal(applyOff(page), true);
  type(rowBoxes(page, "URL").at(-1), "https://tar.example.test/");
  page.leave();
  await settled();
  assert.deepEqual(p.ops().at(-1), "deleteItem Providers, URL=https://tar.example.test/");
  assert.deepEqual(p.draft.file.Steps[0].Annotate.ADSBProviders.Providers, [{ Name: "tar1090", URL: "https://tar.example.test/" }]);
  assert.equal(applyOff(page), false);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a row that was deleted, with the answer lost, is not taken out twice, and what is typed next goes into its own row", async (t) => {
  const p = program(zoned());
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  p.next("/api/draft/ops", p.lost);
  rowButton(page, 0, "Delete").click();
  page.leave();
  await settled();
  p.send("status", p.status);
  p.send("draft", { draft: p.draftView() });
  await settled();
  assert.deepEqual(rowBoxes(page, "Name").map((x) => x.value), ["two", "three"]);
  assert.match(notesOf(page), /may be in the draft already, so it was not sent again: Zones in step 1/);
  type(rowBoxes(page, "RadiusNm")[1], "44");
  page.leave();
  await settled();
  assert.deepEqual(p.draft.file.Steps[0].Filter.Geofence.Zones.map((z) => z.Name + " " + z.RadiusNm), ["two 2", "three 44"]);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: the secret of a header that waits does not go into the header that a saved YAML put in its place", async (t) => {
  const p = program(hooked());
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  p.next("/api/draft/ops", refuseBusy);
  type(rowBoxes(page, "Value")[1], "typed for X-B");
  page.leave();
  await until(() => page.button("Apply again"), "Apply again");
  await showMode(page, "yaml");
  const step = structuredClone(p.running.file.Steps[0]);
  step.Send.Webhook.Headers = [{ Name: "X-B", Value: "b-secret" }, { Name: "X-C", Value: "c-secret" }];
  type(yamlBox(page), JSON.stringify(step));
  page.leave();
  await settled();
  assert.equal(notesOf(page), "What this was typed for has changed, so it was not saved: Header value in step 1.", "a secret is named without what was typed");
  assert.equal(page.button("Apply again"), null);
  assert.deepEqual(headersOf(p), ["X-B=b-secret", "X-C=c-secret"]);
  assert.equal(applyOff(page), false);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a secret that waits is not sent to an address that another tab set", async (t) => {
  const p = program(hooked());
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  p.next("/api/draft/ops", refuseBusy);
  type(rowBoxes(page, "Value")[1], "typed for made-up");
  page.leave();
  await until(() => page.button("Apply again"), "Apply again");
  p.writeDraft((f) => (f.Steps[0].Send.Webhook.Method = "PUT"));
  await settled();
  assert.ok(page.button("Apply again"), "another setting is no reason");
  p.writeDraft((f) => (f.Steps[0].Send.Webhook.URL = "https://other.example.test/"));
  await settled();
  assert.match(notesOf(page), /has changed, so it was not saved: Header value in step 1\./);
  assert.equal(page.button("Apply again"), null);
  assert.equal(p.ops().length, 1);
  assert.deepEqual(page.errors, []);
});

for (const [name, tag, file, listOf] of [
  ["Pipeline", "RadiusNm", zoned(), (f) => f.Steps[0].Filter.Geofence.Zones],
  ["Settings", "Port", { ACARSProcessorSettings: { ACARSHub: { Additional: [{ Port: 1 }, { Port: 2 }, { Port: 3 }] } }, Steps: [hasText] }, (f) => f.ACARSProcessorSettings.ACARSHub.Additional],
]) {
  test(name + ": what is typed in a row stays through a change elsewhere, and is named when another tab changed the rows", async (t) => {
    const p = program(file);
    const page = await openPage(p, name.toLowerCase());
    t.after(page.close);
    const values = () => rowBoxes(page, tag).map((x) => x.value + (x.getAttribute("aria-invalid") === "true" ? "!" : ""));
    type(rowBoxes(page, tag)[0], "1x");
    p.next("/api/draft/ops", refuseBusy);
    type(rowBoxes(page, tag)[2], "33");
    page.leave();
    await until(() => page.button("Apply again"), "Apply again");
    p.writeDraft((f) => (f.ACARSProcessorSettings = { ...f.ACARSProcessorSettings, Timezone: "UTC" }));
    await settled();
    assert.deepEqual(values(), ["1x!", "2", "33"]);
    assert.ok(page.button("Apply again"));
    p.writeDraft((f) => listOf(f).splice(1, 1));
    await settled();
    assert.deepEqual(values(), ["1", "3"]);
    assert.match(notesOf(page), /has changed, so it was not saved: .*\(1x\).*\(33\)/);
    assert.equal(page.button("Apply again"), null);
    type(rowBoxes(page, tag)[1], "7");
    page.leave();
    await settled();
    assert.deepEqual(listOf(p.draft.file).map((x) => x[tag]), [1, 7]);
    assert.equal(notesOf(page), "");
    assert.deepEqual(page.errors, []);
  });
}

test("Settings: what is being typed in a list goes on when another tab changes another setting", async (t) => {
  const p = program({ ACARSProcessorSettings: { ACARSHub: { Additional: [{ Port: 1 }, { Port: 2 }] } }, Steps: [hasText] });
  const page = await openPage(p, "settings");
  t.after(page.close);
  type(rowBoxes(page, "Port")[1], "22");
  await settled();
  p.writeDraft((f) => (f.ACARSProcessorSettings.Timezone = "UTC"));
  await settled();
  type(rowBoxes(page, "Port")[1], "222");
  page.leave();
  await settled();
  assert.deepEqual(p.draft.file.ACARSProcessorSettings.ACARSHub.Additional.map((x) => x.Port), [1, 222]);
  assert.equal(notesOf(page), "");
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a change made after the program was started again, before the page heard of it, keeps what waits for an added step", async (t) => {
  const { p, page } = await addedPage(t, ["s1", "n1"], near);
  p.ids = ["s1", "n31000000"];
  page.content.querySelector('.p-list [data-step="s1"]').click();
  await settled();
  type(page.box("BelowDistanceNm"), "9");
  page.leave();
  await settled();
  await press(page, "Apply again");
  assert.deepEqual(p.ops(), ["MinTextLength=44", "BelowDistanceNm=9", "MinTextLength=44"]);
  assert.deepEqual(p.draft.file.Steps.map((s) => s.Filter.Builtin), [{ BelowDistanceNm: 9 }, { MinTextLength: 44 }]);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a revert that goes in with 'Apply again' is shown in its box", async (t) => {
  const p = program({ Steps: [longEnough, hasText] });
  p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  p.next("/api/draft/ops", refuseBusy);
  page.wrap("MinTextLength").querySelectorAll("button").find((b) => /^Revert/.test(b.textContent)).click();
  await until(() => page.button("Apply again"), "Apply again");
  assert.equal(page.box("MinTextLength").value, "30");
  page.box("MinTextLength").focus(); // in Safari a button that is pressed does not take the focus
  await press(page, "Apply again");
  assert.equal(p.draft.file.Steps[0].Filter.Builtin.MinTextLength, 20);
  assert.equal(page.box("MinTextLength").value, "20");
  assert.deepEqual(page.errors, []);
});

// ---------- Replay ----------

const side = (filtered) => ({ intakeTotal: 0, filtered, notChecked: {}, annotatorSkipped: [], wouldSend: {}, wouldSendTotal: 0, seconds: 0.2 });
const bySteps = (page) => page.content.querySelectorAll(".r-bystep tr").filter((r) => r.querySelector("[data-step]")).map((r) => flat(r.querySelector(".r-title")) + ": " + flat(r.querySelector('[data-col="run"]')));

test("Replay: the numbers of a result stay with the steps it was made for after the draft is applied", async (t) => {
  const p = program({ Steps: [hasText, longEnough] });
  p.writeDraft((f) => f.Steps.unshift(near));
  p.replay = { job: null, result: { source: { name: "Recording", lines: 50 }, ranAt: "2026-12-23T11:00:00Z", runningRev: "run1", draftRev: p.draft.rev, running: side({ s1: 40 }), draft: side({ s1: 4 }), newly: 0, nolonger: 0, same: 50, stale: false } };
  p.draftView = ((view) => () => p.draft && { ...view(), steps: [{ id: "n1", runningId: null }, { id: "s1", runningId: "s1" }, { id: "s2", runningId: "s2" }] })(p.draftView);
  const page = await openPage(p, "replay");
  t.after(page.close);
  assert.ok(bySteps(page).includes("Has text: 40"), bySteps(page).join(" | "));
  const before = bySteps(page);
  p.runDraft();
  await until(() => /Out of date/.test(flat(page.content)), "the page to say so");
  await settled();
  assert.deepEqual(bySteps(page), before);
  // A page opened now never had that config: it does not put the numbers beside the steps that run today.
  const later = await openPage(p, "replay");
  t.after(later.close);
  assert.deepEqual(bySteps(later), []);
  assert.match(flat(later.content), new RegExp(labels.replay.stepsUnknown));
  assert.deepEqual(page.errors, []);
});

test("Replay: a read that was on its way when the draft changed does not bring the older draft back", async (t) => {
  const p = program({ Steps: [hasText, longEnough] });
  p.writeDraft((f) => f.Steps.unshift(near));
  const page = await openPage(p, "replay");
  t.after(page.close);
  await settled(); // the bar reads the config by itself when the page is open
  const answers = []; // the page reads the config, and so does the bar
  for (let i = 0; i < 2; i++) p.next("/api/config", () => new Promise((r) => answers.push(r)));
  const old = p.config();
  p.replay = { job: null, result: { source: { name: "Recording", lines: 50 }, ranAt: "2026-12-23T11:00:00Z", runningRev: "run1", draftRev: "d2", running: side({ s1: 40 }), draft: side({ s1: 4 }), newly: 0, nolonger: 0, same: 50, stale: false } };
  p.send("resync", {});
  await until(() => answers.length === 2, "the reads on their way");
  p.writeDraft((f) => f.Steps.push(longEnough));
  for (const answer of answers) answer({ status: 200, body: old });
  await settled();
  await settled();
  assert.ok(bySteps(page).includes("Closer than 50 nm: 40"), "the result is on the page: " + flat(page.content));
  assert.doesNotMatch(flat(page.content), /Out of date/, "the result is of the draft that is there now");
  assert.deepEqual(page.errors, []);
});

test("Replay: a draft that comes while the result is read is not replaced by the older one", async (t) => {
  const p = program({ Steps: [hasText, longEnough] });
  p.writeDraft((f) => f.Steps.unshift(near));
  const page = await openPage(p, "replay");
  t.after(page.close);
  await settled();
  const result = { job: null, result: { source: { name: "Recording", lines: 50 }, ranAt: "2026-12-23T11:00:00Z", runningRev: "run1", draftRev: "d2", running: side({ s1: 40 }), draft: side({ s1: 4 }), newly: 0, nolonger: 0, same: 50, stale: false } };
  p.replay = result;
  let answer;
  p.next("/api/replay", () => new Promise((r) => (answer = r)));
  p.send("resync", {});
  await until(() => answer, "the read of the result on its way");
  await settled();
  p.writeDraft((f) => f.Steps.push(longEnough));
  await settled();
  answer({ status: 200, body: result });
  await settled();
  await settled();
  assert.ok(bySteps(page).includes("Closer than 50 nm: 40"), "the result is on the page: " + flat(page.content));
  assert.doesNotMatch(flat(page.content), /Out of date/, "the result is of the draft that is there now");
  assert.deepEqual(page.errors, []);
});

test("Replay: a step added to a new draft does not get the numbers of the step that had its id before Discard", async (t) => {
  const p = program({ Steps: [hasText, longEnough] });
  p.writeDraft((f) => f.Steps.unshift({ Filter: { Builtin: { OnlyPosition: true } } }));
  p.replay = { job: null, result: { source: { name: "Recording", lines: 50 }, ranAt: "2026-12-23T11:00:00Z", runningRev: "run1", draftRev: "d0", running: side({ s1: 40 }), draft: side({ n1: 33, s1: 4 }), newly: 0, nolonger: 0, same: 50, stale: false } };
  p.draftView = ((view) => () => p.draft && { ...view(), steps: [{ id: "n1", runningId: null }, { id: "s1", runningId: "s1" }, { id: "s2", runningId: "s2" }] })(p.draftView);
  const page = await openPage(p, "replay");
  t.after(page.close);
  const drafts = page.content.querySelectorAll(".r-bystep tr").filter((r) => r.querySelector("[data-step]")).map((r) => flat(r.querySelector(".r-title")) + ": " + flat(r.querySelector('[data-col="run"]')) + " / " + flat(r.querySelector('[data-col="draft"]')));
  assert.deepEqual(drafts.filter((x) => /33/.test(x)).map((x) => x.split(":")[0]), ["A step that has since changed"]);
  assert.ok(drafts.includes("Has text: 40 / 4"), drafts.join(" | "));
  assert.match(flat(page.content), /Out of date/);
  assert.deepEqual(page.errors, []);
});

test("Replay: coming back to the tab does not draw the result again when nothing changed", async (t) => {
  const p = program({ Steps: [hasText] });
  p.replay = { job: null, result: { source: { name: "Recording", lines: 50 }, ranAt: "2026-12-23T11:00:00Z", runningRev: "run1", draftRev: "", running: side({ s1: 40 }), draft: null, newly: 0, nolonger: 0, same: 50, stale: false } };
  const page = await openPage(p, "replay");
  t.after(page.close);
  const table = page.content.querySelector(".r-bystep");
  const reads = p.requests.length;
  p.send("resync", {});
  await until(() => p.requests.length >= reads + 2, "the reads");
  await settled();
  assert.equal(page.content.querySelector(".r-bystep"), table);
  assert.deepEqual(page.errors, []);
});

test("Settings: what the program warns of stands on the page while it is so", async (t) => {
  const p = program(place, { warnings: ["Made up: the config folder can be read by other users of this machine"] });
  const page = await openPage(p, "settings");
  t.after(page.close);
  const notice = () => page.content.querySelector(".s-warnings .notice");
  assert.match(flat(notice()), new RegExp(labels.settings.warnings + ".*Made up: the config folder can be read by other users"));
  const drawn = notice();
  p.send("status", { ...p.status, now: "2026-12-23T12:00:05Z" });
  assert.equal(notice(), drawn, "the same news is not drawn again");
  p.send("status", { ...p.status, warnings: [] });
  assert.equal(notice(), null);
  assert.deepEqual(page.errors, []);
});

test("Replay: a Stop that came too late says so when the end is told, although the stream was still at 'running'", async (t) => {
  const p = program({ Steps: [hasText] });
  const result = { source: { name: "Recording", lines: 50 }, ranAt: "2026-12-23T11:00:00Z", runningRev: "run1", draftRev: "", running: side({ s1: 40 }), draft: null, newly: 0, nolonger: 0, same: 50, stale: false };
  const job = (state, lines) => ({ id: "p5", state, linesRead: lines, startedAt: "2026-12-23T12:00:00Z" });
  p.replay = { job: job("running", 10), result };
  const page = await openPage(p, "replay");
  t.after(page.close);
  // The replay has ended; what the stream still has for this page is older than the answer to Stop.
  p.next("/api/replay", () => ({ status: 404, body: { error: "not_running" } }));
  await press(page, "Stop replay");
  p.send("replay", { replay: job("running", 40) });
  await settled();
  assert.equal(page.content.querySelector(".r-nostop"), null, "not while the page still shows it running");
  p.replay = { job: job("done", 50), result: { ...result, ranAt: "2026-12-23T12:00:01Z" } };
  p.send("replay", { replay: job("done", 50) });
  await until(() => page.content.querySelector(".r-nostop"), "the note");
  // The next replay is another job: the note is not about it.
  p.replay = { job: { ...job("done", 50), id: "p6" }, result: { ...result, ranAt: "2026-12-23T12:01:00Z" } };
  p.send("replay", { replay: { ...job("running", 0), id: "p6" } });
  p.send("replay", { replay: p.replay.job });
  await settled();
  assert.equal(page.content.querySelector(".r-nostop"), null);
  assert.deepEqual(page.errors, []);
});

// ---------- Another tab's Apply, and what this page hears late ----------

const rooms = () => ({ Steps: ["family", "public"].map((room) => ({ Send: { Matrix: { Homeserver: "https://one.example.test", RoomID: "!" + room + ":example.test", AccessToken: "of " + room } } })) });
const roomsOf = (side) => side.file.Steps.map((s) => s.Send.Matrix.RoomID + " " + s.Send.Matrix.AccessToken);
const swapped = (f) => f.Steps.reverse();
const replaceToken = (page) => page.button("Replace Access token").click();

test("Pipeline: a token is not put in another step when another tab applied the steps in another order and went on", async (t) => {
  const p = program(rooms());
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  replaceToken(page);
  type(page.box("AccessToken"), "typed for family");
  // The page has not heard of any of it yet.
  p.writeDraft(swapped, true);
  p.runDraft("apply", true);
  p.writeDraft((f) => (f.ACARSProcessorSettings = { Timezone: "UTC" }), true);
  page.leave();
  await settled();
  assert.equal(notesOf(page), "The running config changed, so this was not saved: Access token in step 1.");
  assert.equal(page.button("Apply again"), null);
  assert.deepEqual(roomsOf(p.draft), ["!public:example.test of public", "!family:example.test of family"]);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: what the page is told while it writes is read when its answer is in", async (t) => {
  const p = program(place);
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  let answer;
  p.next("/api/draft/ops", () => new Promise((r) => (answer = r)));
  type(page.box("MinTextLength"), "12");
  page.leave();
  await until(() => answer, "the write on its way");
  // The connection came back: another tab put a step first and applied it.
  p.writeDraft((f) => f.Steps.unshift(near), true);
  p.runDraft("apply", true);
  p.send("resync", {});
  await settled();
  answer({ status: 503, body: { error: "made_up", message: "Made up." } });
  await settled();
  assert.equal(page.content.querySelectorAll(".p-list [data-step]").length, 2);
  assert.match(notesOf(page), /The running config changed, so this was not saved: Text at least/);
  assert.equal(page.button("Apply again"), null);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: the buttons of an editor that is older than the running config do nothing to another step", async (t) => {
  const p = program({ Steps: [longEnough, hasText, near] });
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  type(page.box("MinTextLength"), "12a");
  page.leave();
  await settled();
  p.writeDraft(swapped);
  p.runDraft();
  await settled();
  assert.match(notesOf(page), /The running config changed while you were typing/);
  page.button("Delete step").click();
  await settled();
  assert.equal(p.draft, null);
  assert.equal(p.running.file.Steps.length, 3);
  assert.match(notesOf(page), /The running config changed, so this was not saved/);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a value that is not valid does not turn up in another step after another tab's Apply; it is named", async (t) => {
  const p = program({ Steps: [longEnough, { Filter: { Builtin: { MinTextLength: 40 } } }] });
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  type(page.box("MinTextLength"), "12a");
  page.leave();
  await settled();
  p.writeDraft(swapped);
  p.runDraft();
  await settled();
  assert.match(notesOf(page), /The running config changed while you were typing/);
  assert.equal(page.box("MinTextLength").value, "12a");
  page.content.querySelectorAll(".p-list [data-step]").at(-1).click();
  await settled();
  assert.equal(page.box("MinTextLength").value, "20", "the step it was typed in is the second one now");
  assert.equal(notesOf(page), "What this was typed for has changed, so it was not saved: Text at least (characters) in step 1 (12a).");
  page.content.querySelectorAll(".p-list [data-step]").at(0).click();
  await settled();
  assert.equal(page.box("MinTextLength").value, "40");
  assert.equal(page.content.querySelector('[aria-invalid="true"]'), null);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a secret that is being typed stays in its box when another tab changes something else, and is saved when the box is left", async (t) => {
  const p = program(rooms());
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  replaceToken(page);
  const old = page.box("AccessToken");
  type(old, "typed so f");
  old.setSelectionRange(3, 5);
  p.writeDraft((f) => (f.Steps[0].Send.Matrix.RoomID = "!other:example.test"));
  await settled();
  const box = page.box("AccessToken");
  assert.notEqual(box, old, "the editor was drawn again");
  assert.equal(page.box("RoomID").value, "!other:example.test");
  assert.deepEqual([box.value, box.hidden, page.document.activeElement === box, box.selectionStart, box.selectionEnd], ["typed so f", false, true, 3, 5]);
  assert.deepEqual(p.ops(), [], "part of a secret is not sent");
  assert.ok(page.button("Cancel Access token"));
  page.leave();
  await settled();
  assert.deepEqual(p.ops(), ["AccessToken=typed so f"]);
  assert.deepEqual(roomsOf(p.draft), ["!other:example.test typed so f", "!public:example.test of public"]);
  assert.equal(notesOf(page), "");
  assert.deepEqual(page.errors, []);
});

for (const [what, change, step] of [
  ["its address is another one", (f) => (f.Steps[0].Send.Matrix.Homeserver = "https://two.example.test"), 1],
  ["its step is gone", (f, p) => (f.Steps.shift(), (p.ids = ["s2"])), 1],
]) {
  test("Pipeline: a secret that is being typed is named when another tab saved a draft in which " + what, async (t) => {
    const p = program(rooms());
    const page = await openPage(p, "pipeline");
    t.after(page.close);
    replaceToken(page);
    type(page.box("AccessToken"), "typed so f");
    p.writeDraft((f) => change(f, p));
    await settled();
    assert.equal(notesOf(page), "What this was typed for has changed, so it was not saved: Access token in step " + step + ".");
    page.leave();
    await settled();
    assert.deepEqual(p.ops(), []);
    assert.deepEqual(page.errors, []);
  });
}

test("Pipeline: a secret that is being typed for a new address goes with that address, whatever address another tab saves", async (t) => {
  const p = program(rooms());
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  type(page.box("Homeserver"), "https://two.example.test");
  page.leave();
  await settled();
  type(page.box("AccessToken"), "typed so f");
  // The held address goes out again, and the program asks for the token again: the box stays as it is meanwhile.
  p.next("/api/draft/ops", () => ({ status: 422, body: { error: "secret_needed", index: 0, paths: [["Steps", 0, "Send", "Matrix", "AccessToken"]], message: "Made up." } }));
  p.writeDraft((f) => (f.Steps[0].Send.Matrix.Homeserver = "https://three.example.test"));
  await settled();
  assert.deepEqual([page.box("Homeserver").value, page.box("AccessToken").value, notesOf(page)], ["https://two.example.test", "typed so f", ""]);
  page.leave();
  await settled();
  assert.equal(p.ops().at(-1), "Homeserver=https://two.example.test, AccessToken=typed so f");
  assert.equal(p.ops().length, 2);
  assert.deepEqual(page.errors, []);
});

test("Pipeline: a secret that is being typed holds a new running config back, and is named when the box is left", async (t) => {
  const p = program(rooms());
  const page = await openPage(p, "pipeline");
  t.after(page.close);
  replaceToken(page);
  type(page.box("AccessToken"), "typed for family");
  p.writeDraft(swapped);
  p.runDraft();
  await settled();
  assert.match(notesOf(page), /The running config changed while you were typing/);
  assert.equal(page.box("AccessToken").value, "typed for family");
  page.leave();
  await settled();
  assert.equal(notesOf(page), "The running config changed, so this was not saved: Access token in step 1.");
  assert.equal(page.box("RoomID").value, "!public:example.test");
  assert.equal(p.draft, null);
  assert.deepEqual(page.errors, []);
});

const older = (p) => ({ ...p.draftView(), rev: "d0", savedAt: "2026-12-23T11:00:00.000Z", file: structuredClone(p.running.file) });
for (const [name, tag, file, listOf] of [
  ["Pipeline", "RadiusNm", zoned(), (f) => f.Steps[0].Filter.Geofence.Zones],
  ["Settings", "Port", { ACARSProcessorSettings: { ACARSHub: { Additional: [{ Port: 1 }, { Port: 2 }, { Port: 3 }] } }, Steps: [hasText] }, (f) => f.ACARSProcessorSettings.ACARSHub.Additional],
]) {
  test(name + ": a draft that is told of late does not give up what waits in a row of the newer one", async (t) => {
    const p = program(file);
    const page = await openPage(p, name.toLowerCase());
    t.after(page.close);
    const old = older({ ...p, draftView: () => ({ ...p.config().running, deletedSteps: [], changes: [], check: { ok: true, exit: 0, lines: [] } }) });
    rowButton(page, 0, "Delete").click();
    page.leave();
    await settled();
    p.next("/api/draft/ops", refuseBusy);
    type(rowBoxes(page, tag)[1], "44");
    page.leave();
    await until(() => page.button("Apply again"), "Apply again");
    p.send("draft", { draft: old });
    await settled();
    assert.equal(rowBoxes(page, tag).length, 2);
    assert.ok(page.button("Apply again"), "it still waits");
    await press(page, "Apply again");
    assert.deepEqual(listOf(p.draft.file).map((x) => x[tag]), [2, 44]);
    assert.equal(notesOf(page), "");
    assert.deepEqual(page.errors, []);
  });
}

test("Settings: Apply does not go on when the press itself gave up what was typed; the next press does", async (t) => {
  const p = program({ ACARSProcessorSettings: { ACARSHub: { Additional: [{ Port: 1 }, { Port: 2 }, { Port: 3 }] } }, Steps: [hasText] });
  const page = await openPage(p, "settings");
  t.after(page.close);
  p.writeDraft((f) => (f.ACARSProcessorSettings.Timezone = "UTC"));
  await settled();
  const box = rowBoxes(page, "Port")[2];
  type(box, "3x"); // not sent: it is not valid yet
  p.writeDraft((f) => f.ACARSProcessorSettings.ACARSHub.Additional.shift());
  await settled();
  type(box, "33");
  const applied = () => p.requests.filter((r) => r.path === "/api/apply").length;
  p.next("/api/apply", () => ({ status: 409, body: { error: "busy", message: "Made up." } }));
  await press(page, "Apply draft");
  assert.match(notesOf(page), /has changed, so it was not saved: .*33/);
  assert.equal(applied(), 0);
  await press(page, "Apply draft");
  assert.equal(applied(), 1);
  assert.deepEqual(page.errors, []);
});

for (const name of ["Pipeline", "Settings"]) {
  test(name + ": that another tab changed the draft before Apply is still said once the page hears of that change", async (t) => {
    const p = program(place);
    p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 30));
    const page = await openPage(p, name.toLowerCase());
    t.after(page.close);
    p.writeDraft((f) => (f.Steps[0].Filter.Builtin.MinTextLength = 31), true);
    p.next("/api/apply", () => ({ status: 409, body: { error: "rev", draft: p.draftView() } }));
    await press(page, "Apply draft");
    const says = flat(page.barEl);
    assert.match(says, new RegExp(labels.states.revconflict.title));
    p.send("draft", { draft: p.draftView() });
    await settled();
    assert.equal(flat(page.barEl), says);
    assert.deepEqual(page.errors, []);
  });
}
