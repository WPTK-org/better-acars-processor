// The login page as a whole: its own script in a small document (dom.mjs), with a stand-in for the program. The clock
// is the test's own, so that no wait is waited for. All words but those of labels.json, and all passwords, are made up.
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { flat, installDom, type } from "./dom.mjs";

const labels = JSON.parse(readFileSync(new URL("../assets/labels.json", import.meta.url), "utf8"));
const words = labels.login;
const PW = "made-up-password";
let opened = 0;

/** Every promise that is ready, however long the chain: setImmediate is not on the test's clock. */
const settled = () => new Promise((r) => setImmediate(r));

/** Opens the page. answers has for each "METHOD path" what the program says next: [status, body], an error, or a promise of one. */
async function open(t, answers, search = "") {
  t.mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  const { document } = installDom("http://127.0.0.1:15580/login" + search);
  document.title = "Log in \u00b7 better-acars-processor";
  document.body.dataset.page = "login";
  const main = document.createElement("main");
  main.id = "main";
  document.body.append(main);
  const went = [];
  location.assign = (url) => went.push(url);
  const sent = [];
  globalThis.fetch = async (url, init = {}) => {
    if (url === "/assets/labels.json") return { ok: true, status: 200, json: async () => structuredClone(labels) };
    const route = (init.method || "GET") + " " + url;
    sent.push([route, init.body === undefined ? undefined : JSON.parse(init.body)]);
    const next = (answers[route] || []).shift();
    if (!next) throw new Error("the test has no answer for " + route);
    const got = await next;
    if (got instanceof Error) throw got;
    const [status, body] = got;
    return { ok: status < 300, status, text: async () => (body === undefined ? "" : JSON.stringify(body)) };
  };
  await import("../assets/js/login.js?" + ++opened);
  await settled();
  const p = {
    main,
    went,
    /** What was sent since the last look, without the questions for the session. */
    sent: () => sent.splice(0).filter(([route]) => route !== "GET /api/session"),
    box: (id) => document.getElementById(id),
    button: () => main.querySelector("button"),
    error: (id) => (document.getElementById(id + "-error").hidden ? "" : flat(document.getElementById(id + "-error"))),
    summary: () => flat(document.getElementById("summary")),
    heading: () => flat(document.getElementById("title")),
    async submit() {
      main.querySelector("form").dispatchEvent(new Event("submit", { cancelable: true }));
      await settled();
    },
    async pass(ms) {
      t.mock.timers.tick(ms);
      await settled();
    },
  };
  return p;
}

const session = (...states) => states.map((state) => [200, { state }]);
const login = () => ({ "GET /api/session": session("login") });

test("the right password goes to the page that was asked for, and only one request is out at a time", async (t) => {
  let answer;
  const p = await open(t, { ...login(), "POST /api/login": [new Promise((r) => (answer = r))] }, "?next=%2Fmessages%3Fq%3DN00001");
  assert.equal(p.heading(), words.title.login);
  assert.equal(p.button().textContent, words.buttons.login);
  type(p.box("password"), PW);
  await p.submit();
  assert.equal(p.button().textContent, words.buttons.busy);
  assert.equal(p.button().getAttribute("aria-disabled"), "true");
  assert.equal(p.button().disabled, false, "a button that is off this way keeps the focus");
  await p.submit();
  assert.deepEqual(p.sent(), [["POST /api/login", { password: PW }]]);
  assert.deepEqual(p.went, []);
  answer([204]);
  await settled();
  assert.deepEqual(p.went, ["/messages?q=N00001"]);
});

test("a wrong password is said under its box, which has the focus, and can be corrected", async (t) => {
  const p = await open(t, { ...login(), "POST /api/login": [[401, { error: "wrong" }], [204]] });
  await p.submit();
  assert.equal(p.error("password"), words.errors.password_missing);
  assert.deepEqual(p.sent(), [], "an empty box is not sent");
  type(p.box("password"), "another one");
  p.button().focus();
  await p.submit();
  assert.equal(p.error("password"), words.errors.wrong);
  assert.equal(p.box("password").getAttribute("aria-invalid"), "true");
  assert.equal(document.activeElement, p.box("password"));
  assert.equal(p.button().textContent, words.buttons.login);
  assert.deepEqual(p.went, []);
  type(p.box("password"), PW);
  await p.submit();
  assert.equal(p.error("password"), "");
  assert.deepEqual(p.sent().at(-1), ["POST /api/login", { password: PW }]);
  assert.deepEqual(p.went, ["/pipeline"]);
});

test("the first password is checked before it is sent: the code, the length in bytes, the repeat", async (t) => {
  const p = await open(t, { "GET /api/session": session("setup"), "POST /api/setup": [[401, { error: "bad_code" }], [204]] });
  assert.equal(p.heading(), words.title.setup);
  assert.equal(document.title, words.title.setup + " \u00b7 better-acars-processor");
  const fill = async (code, password, repeat = password) => {
    for (const [id, text] of [["code", code], ["password", password], ["repeat", repeat]]) type(p.box(id), text);
    await p.submit();
    return ["code", "password", "repeat"].map((id) => p.error(id));
  };
  assert.deepEqual(await fill("  ", PW), [words.errors.code_missing, "", ""]);
  assert.deepEqual(await fill("CODE", "\u00e9".repeat(5) + "a"), ["", words.errors.password_short, ""]);
  assert.deepEqual(await fill("CODE", "\u00e9".repeat(128) + "a"), ["", words.errors.password_long, ""]);
  assert.deepEqual(await fill("CODE", PW, PW + "x"), ["", "", words.errors.mismatch]);
  assert.deepEqual(p.sent(), []);
  // The two ends of what is allowed.
  assert.deepEqual(await fill(" CODE ", "\u00e9".repeat(6)), [words.errors.bad_code, "", ""]);
  assert.equal(document.activeElement, p.box("code"));
  assert.deepEqual(await fill("CODE", "\u00e9".repeat(128)), ["", "", ""]);
  assert.deepEqual(p.sent(), [["POST /api/setup", { code: "CODE", password: "\u00e9".repeat(6) }], ["POST /api/setup", { code: "CODE", password: "\u00e9".repeat(128) }]]);
  assert.deepEqual(p.went, ["/pipeline"]);
});

test("after too many tries the wait is counted down, nothing is sent, and then the button is on again", async (t) => {
  const p = await open(t, { ...login(), "POST /api/login": [[429, { error: "slow_down", retryAfter: 3 }], [204]] });
  type(p.box("password"), PW);
  await p.submit();
  p.sent();
  const said = [p.summary()];
  for (let i = 0; i < 2; i++) {
    await p.pass(1000);
    said.push(p.summary());
  }
  assert.deepEqual(said.map((text) => text.match(/\d+/)[0]), ["3", "2", "1"]);
  await p.submit();
  assert.deepEqual(p.sent(), []);
  await p.pass(1000);
  assert.equal(p.summary(), "");
  assert.equal(p.button().hasAttribute("aria-disabled"), false);
  await p.submit();
  assert.deepEqual(p.sent(), [["POST /api/login", { password: PW }]]);
});

test("a form that is for the other state says so and is drawn again for the right one", async (t) => {
  const p = await open(t, { "GET /api/session": session("setup", "login"), "POST /api/setup": [[409, { error: "already_set" }]] });
  for (const [id, text] of [["code", "CODE"], ["password", PW], ["repeat", PW]]) type(p.box(id), text);
  await p.submit();
  assert.equal(p.summary(), words.errors.already_set);
  assert.equal(p.button().getAttribute("aria-disabled"), "true", "nothing is typed for the wrong form in between");
  await p.pass(2500);
  assert.equal(p.heading(), words.title.login);
  assert.equal(p.box("code"), null);
});

test("a setup that is blocked has no form, whether the page finds out at first or later", async (t) => {
  const p = await open(t, { "GET /api/session": session("setup_blocked") });
  assert.equal(p.heading(), words.title.blocked);
  assert.equal(p.main.querySelector("form"), null);
  t.mock.timers.reset();
  const later = await open(t, { "GET /api/session": session("setup"), "POST /api/setup": [[403, { error: "setup_blocked" }]] });
  for (const [id, text] of [["code", "CODE"], ["password", PW], ["repeat", PW]]) type(later.box(id), text);
  await later.submit();
  assert.equal(later.heading(), words.title.blocked);
  assert.equal(later.main.querySelector("form"), null);
});

test("a program that does not answer is asked again by the button, and only the newest answer draws", async (t) => {
  const first = {};
  const second = {};
  const held = (o) => new Promise((r) => (o.answer = r));
  const p = await open(t, { "GET /api/session": [new TypeError("fetch failed"), held(first), held(second)] });
  assert.match(flat(p.main), new RegExp(words.errors.offline.slice(0, 20)));
  const retry = p.button();
  assert.equal(retry.textContent, words.buttons.retry);
  retry.click();
  retry.click();
  await settled();
  second.answer([200, { state: "login" }]);
  await settled();
  type(p.box("password"), PW);
  first.answer([200, { state: "setup" }]);
  await settled();
  assert.equal(p.heading(), words.title.login);
  assert.equal(p.box("password").value, PW, "what was typed is not wiped");
});

test("a person who is logged in goes on at once, and never to the login page or another site", async (t) => {
  for (const [search, to] of [["?next=%2Fsettings", "/settings"], ["?next=%2Flogin%3Fnext%3D%2Fx", "/pipeline"], ["?next=%2F%2Fexample.test%2F", "/pipeline"], ["", "/pipeline"]]) {
    const p = await open(t, { "GET /api/session": session("in") }, search);
    assert.deepEqual(p.went, [to], search);
    assert.equal(p.main.querySelector("form"), null);
    t.mock.timers.reset();
  }
});
