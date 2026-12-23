import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { ApiError, api } from "../assets/js/api.js";
import { blockOf, entryFor, expired, modelChoices, safeLink, savedPosition, signinError, splitTime, testError, testGate, testResult } from "../assets/js/llmmodel.js";

const words = JSON.parse(readFileSync(new URL("../assets/labels.json", import.meta.url), "utf8")).llm;
const err = (status, code, extra = {}) => new ApiError(status, code, "the program's sentence", extra);

// What GET /api/llm/signin answers, made up in the shape the Go tests show.
const providers = [
  { provider: "openrouter", signedIn: false, pending: null, auth: "signin", configProvider: "openrouter" },
  { provider: "chatgpt", signedIn: true, pending: null, auth: "signin", configProvider: "openai" },
  { provider: "gemini", signedIn: false, pending: { id: "p1", provider: "gemini", url: "https://example.test/x", expiresAt: "2026-12-23T13:00:00Z" }, auth: "signin", configProvider: "gemini", clientConfigured: false },
];

test("a step needs the entry whose auth and configProvider equal its settings, read from the answer", () => {
  assert.equal(entryFor(providers, "signin", "openai").provider, "chatgpt");
  assert.equal(entryFor(providers, "signin", "openrouter").provider, "openrouter");
  assert.equal(entryFor(providers, "apikey", "openai"), null);
  assert.equal(entryFor(providers, "signin", "anthropic"), null);
  assert.equal(entryFor(providers, "", ""), null);
  assert.equal(entryFor(null, "signin", "openai"), null);
  // The mapping is the program's: an answer that says otherwise is followed.
  assert.equal(entryFor([{ provider: "chatgpt", auth: "oauth", configProvider: "chatgpt" }], "oauth", "chatgpt").provider, "chatgpt");
});

test("a field of a language model block is told by its path", () => {
  assert.deepEqual(blockOf(["Steps", 2, "Filter", "LLM", "Auth"]), { module: "filter", index: 2, key: "Auth" });
  assert.deepEqual(blockOf(["Steps", 0, "Annotate", "LLM", "Model"]), { module: "annotate", index: 0, key: "Model" });
  assert.equal(blockOf(["Steps", 0, "Send", "Webhook", "URL"]), null);
  assert.equal(blockOf(["Steps", 0, "Filter", "LLM"]), null);
});

test("the saved position is the place in the running steps, from 1", () => {
  const running = [{ id: "s1" }, { id: "s2" }, { id: "s3" }];
  assert.equal(savedPosition(running, "s3"), 3);
  assert.equal(savedPosition(running, null), 0);
  assert.equal(savedPosition(running, "n1"), 0);
});

test("Test connection is off, with the reason, for a new step, a changed step, no answer and a wait", () => {
  const ok = { isNew: false, state: "same", position: 2, answering: true, waitLeft: 0, readonly: "" };
  assert.equal(testGate(ok, words).disabled, false);
  for (const bad of [{ isNew: true }, { state: "changed" }, { state: "moved" }, { state: "added" }, { position: 0 }]) {
    const g = testGate({ ...ok, ...bad }, words);
    assert.equal(g.disabled, true);
    assert.equal(g.reason, "Apply first: the test uses the saved config.");
  }
  assert.equal(testGate({ ...ok, answering: false }, words).reason, words.test.offline);
  const wait = testGate({ ...ok, waitLeft: 7 }, words);
  assert.deepEqual([wait.disabled, wait.kind], [true, "wait"]);
  assert.equal(testGate({ ...ok, readonly: "the config is read-only" }, words).kind, "readonly");
  // An unsaved step wins over a wait: the first thing to do is shown.
  assert.equal(testGate({ ...ok, isNew: true, waitLeft: 7 }, words).kind, "apply");
});

test("a test's answer is Connected, or the program's own message", () => {
  assert.deepEqual(testResult({ ok: true }, words), { ok: true, text: "Connected." });
  assert.deepEqual(testResult({ ok: false, message: "LLM: the service answered 401" }, words), { ok: false, text: "LLM: the service answered 401" });
  assert.deepEqual(testResult({ ok: false }, words), { ok: false, text: words.test.failed });
});

test("every error of POST /api/llm/test has words, and a 429 carries its wait", () => {
  const cases = [[400, "bad_block"], [404, "no_block"], [409, "busy"], [422, "config_invalid"], [500, "config_unreadable"], [503, "stopping"]];
  for (const [status, code] of cases) {
    const e = testError(err(status, code), words);
    assert.equal(e.text, words.test.errors[code], code);
    assert.equal(e.wait, undefined);
  }
  assert.deepEqual(testError(err(429, "slow_down", { retryAfter: 7 }), words), { text: words.test.errors.slow_down, wait: 7 });
  assert.equal(testError(err(429, "slow_down", {}), words).wait, 10);
  assert.equal(testError(new ApiError(0, "timeout", "x"), words).text, words.test.errors.unreachable);
  assert.equal(testError(err(502, "odd"), words).text, "the program's sentence");
});

test("every error of the sign-in routes has words; only a failed or ended sign-in offers Start again", () => {
  assert.deepEqual(signinError(err(422, "bad_input"), words), { text: "That did not work. Paste it again.", again: false, paste: true });
  assert.deepEqual(signinError(err(422, "signin_failed"), words), { text: "The sign-in did not go through.", again: true });
  assert.equal(signinError(err(404, "no_signin"), words).again, true);
  assert.match(signinError(err(422, "no_client"), words).text, /client ID/);
  for (const code of ["busy", "slow_down", "stopping"]) assert.equal(signinError(err(409, code), words).again, false, code);
  assert.equal(signinError(new ApiError(0, "offline", "x"), words).text, words.signin.errors.unreachable);
  // The program's sentence for these can name a setting, so it is never shown.
  for (const code of ["no_client", "signin_failed", "bad_input"]) assert.doesNotMatch(signinError(err(422, code), words).text, /program's sentence/);
});

test("only an https address becomes a link, and its host is given to show", () => {
  assert.deepEqual(safeLink("https://auth.example.test/login?x=1"), { href: "https://auth.example.test/login?x=1", host: "auth.example.test" });
  for (const bad of ["http://auth.example.test/", "javascript:alert(1)", "data:text/html,x", "//auth.example.test", "https://user:pw@auth.example.test/", "", null, "not a url"]) assert.equal(safeLink(bad), null, String(bad));
});

test("models become choices, once each, named by their slug when they have no name", () => {
  assert.deepEqual(modelChoices([{ slug: "a", name: "Alpha" }, { slug: "a", name: "Again" }, { slug: "b", name: "" }, { slug: "", name: "x" }, null]), [{ value: "a", label: "Alpha" }, { value: "b", label: "b" }]);
  assert.deepEqual(modelChoices(undefined), []);
});

test("an expiry that cannot be read counts as run out; the sentence splits around the time", () => {
  assert.equal(expired("2026-12-23T13:00:00Z", Date.parse("2026-12-23T12:59:59Z")), false);
  assert.equal(expired("2026-12-23T13:00:00Z", Date.parse("2026-12-23T13:00:00Z")), true);
  assert.equal(expired("soon", 0), true);
  assert.deepEqual(splitTime(words.signin.expires), ["This sign-in expires at ", "."]);
});

test("the six routes are asked the way the program takes them", async () => {
  const calls = [];
  globalThis.fetch = async (url, init) => {
    calls.push({ url, method: init.method, body: init.body });
    return { status: 200, ok: true, text: async () => "{}" };
  };
  await api.llmTest(2, "annotate");
  await api.llmSignin();
  await api.llmSigninStart("chatgpt");
  await api.llmSigninFinish("id1", "pasted");
  await api.llmSignout("gemini");
  await api.llmModels("chatgpt");
  assert.deepEqual(
    calls.map((c) => [c.method, c.url, c.body]),
    [
      ["POST", "/api/llm/test", '{"step":2,"module":"annotate"}'],
      ["GET", "/api/llm/signin", undefined],
      ["POST", "/api/llm/signin/start", '{"provider":"chatgpt"}'],
      ["POST", "/api/llm/signin/finish", '{"id":"id1","input":"pasted"}'],
      ["POST", "/api/llm/signout", '{"provider":"gemini"}'],
      ["GET", "/api/llm/signin/models?provider=chatgpt", undefined],
    ],
  );
});

test("every sentence the dialog needs is in labels.json, and none names a setting", () => {
  for (const p of ["openrouter", "chatgpt", "gemini"]) {
    assert.ok(words.providers[p] && words.signin.instructions[p] && words.signin.inputLabel[p], p);
  }
  const text = JSON.stringify(words);
  assert.doesNotMatch(text, /\b(SignIn|ClientID|ClientSecret|BackgroundUse|APIKey|Provider|Auth)\b/);
});
