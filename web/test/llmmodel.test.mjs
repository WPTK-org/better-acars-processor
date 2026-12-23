import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { ApiError, api } from "../assets/js/api.js";
import { fill } from "../assets/js/store.js";
import { SIGNIN_AUTH, blockOf, causeOf, entryFor, expired, finishNote, modelChoices, modelsRetry, newestOnly, reopenable, safeLink, savedPosition, signinError, signoutNote, splitTime, testError, testGate, testResult, testRev } from "../assets/js/llmmodel.js";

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
  const ok = { isNew: false, state: "same", position: 2, answering: true, waitLeft: 0 };
  assert.equal(testGate(ok, words).disabled, false);
  for (const bad of [{ isNew: true }, { state: "changed" }, { state: "moved" }, { state: "added" }, { position: 0 }]) {
    const g = testGate({ ...ok, ...bad }, words);
    assert.equal(g.disabled, true);
    assert.equal(g.reason, "Apply first: the test uses the saved config.");
  }
  assert.equal(testGate({ ...ok, answering: false }, words).reason, words.test.offline);
  const wait = testGate({ ...ok, waitLeft: 7 }, words);
  assert.deepEqual([wait.disabled, wait.kind], [true, "wait"]);
  // A test writes nothing, so a read-only page keeps it on, and there is no sentence for it.
  assert.equal(testGate({ ...ok, readonly: "the config is read-only" }, words).disabled, false);
  assert.equal(words.test.readonly, undefined);
  // An unsaved step wins over a wait: the first thing to do is shown.
  assert.equal(testGate({ ...ok, isNew: true, waitLeft: 7 }, words).kind, "apply");
});

test("a test's answer is Connected, or plain words for the known causes with the program's line as detail", () => {
  assert.deepEqual(testResult({ ok: true }, words), { ok: true, text: "Connected.", detail: "" });
  const line = (message) => testResult({ ok: false, message }, words);
  const cases = [
    ["LLM: Post \"http://127.0.0.1:9/v1/chat/completions\": dial tcp 127.0.0.1:9: connect: connection refused", "unreachable"],
    ["LLM: Post \"https://models.example.test/v1\": dial tcp: lookup models.example.test: no such host", "unreachable"],
    ["LLM: the service answered 401 Unauthorized", "refused"],
    ["LLM: the service answered 403", "refused"],
    ["LLM: the service answered 404: model not found", "model"],
    ["LLM: the model \"made-up\" does not exist", "model"],
    ["LLM: Post \"https://models.example.test/v1\": context deadline exceeded", "timeout"],
    ["LLM: request timed out", "timeout"],
  ];
  for (const [message, cause] of cases) {
    assert.equal(causeOf(message), cause, message);
    assert.deepEqual(line(message), { ok: false, text: words.test.causes[cause], detail: message });
  }
  // A line that matches no cause gets the generic sentence, with the line as detail; nothing at all gets no detail.
  assert.deepEqual(line("LLM: the reply was not JSON"), { ok: false, text: words.test.failed, detail: "LLM: the reply was not JSON" });
  assert.deepEqual(testResult({ ok: false }, words), { ok: false, text: words.test.failed, detail: "" });
  // The system words are never the main text.
  for (const [message] of cases) assert.doesNotMatch(line(message).text, /dial tcp|deadline|401|403|404/);
});

test("every error of POST /api/llm/test has words, and a 429 carries its wait", () => {
  const cases = [[400, "bad_block"], [404, "no_block"], [409, "busy"], [422, "config_invalid"], [500, "config_unreadable"], [503, "stopping"]];
  for (const [status, code] of cases) {
    const e = testError(err(status, code), words);
    assert.equal(e.text, words.test.errors[code], code);
    assert.equal(e.wait, undefined);
  }
  assert.deepEqual(testError(err(429, "slow_down", { retryAfter: 7 }), words), { text: words.test.errors.slow_down, detail: "", wait: 7 });
  assert.equal(testError(err(429, "slow_down", {}), words).wait, 10);
  assert.equal(testError(new ApiError(0, "timeout", "x"), words).text, words.test.errors.unreachable);
  // An answer this page does not know: a generic sentence, the program's line only as detail.
  assert.deepEqual(testError(err(502, "odd"), words), { text: words.test.errors.other, detail: "the program's sentence" });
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

test("a test result is tied to the saved config and the draft, so applying drops it", () => {
  assert.notEqual(testRev("r1", null), testRev("r2", null));
  assert.notEqual(testRev("r1", null), testRev("r1", "d1"));
  // The old rule (the draft's rev, null with no draft) gave the same value before and after an apply.
  assert.equal(testRev("r1", undefined), testRev("r1", null));
});

test("only the newest of two overlapping loads counts", async () => {
  const waits = [];
  const load = newestOnly(() => new Promise((resolve, reject) => waits.push({ resolve, reject })));
  const first = load();
  const second = load();
  waits[1].resolve("signed out");
  waits[0].resolve("signed in");
  assert.deepEqual(await first, { stale: true });
  assert.deepEqual(await second, { stale: false, ok: true, value: "signed out" });
  const third = load();
  const fourth = load();
  waits[3].reject(new Error("down"));
  waits[2].reject(new Error("older"));
  assert.deepEqual(await third, { stale: true });
  assert.equal((await fourth).ok, false);
});

test("a sign-out says our sentence; a service that did not confirm keeps the program's line as detail", () => {
  assert.deepEqual(signoutNote({ message: "Signed out." }, words), { text: words.signin.signedOutDone, detail: "" });
  assert.deepEqual(signoutNote({}, words), { text: words.signin.signedOutDone, detail: "" });
  const line = "Signed out here, but the service did not confirm it (Post \"https://x.test/revoke\": dial tcp: lookup x.test: no such host). Disconnect the app in ChatGPT's settings.";
  assert.deepEqual(signoutNote({ message: line }, words), { text: words.signin.signedOutUnconfirmed, detail: line });
  const key = "The key is deleted here. It still works until you delete it at https://openrouter.ai/settings/keys.";
  assert.deepEqual(signoutNote({ message: key }, words), { text: key, detail: "" });
});

test("after a sign-in: the models are choices, or a fixed sentence with the program's error as detail", () => {
  const ok = finishNote("chatgpt", { models: [{ slug: "a", name: "A" }] }, words, fill);
  assert.deepEqual(ok, { text: "Signed in to ChatGPT. " + words.signin.models, detail: "", models: true });
  const failed = finishNote("chatgpt", { message: "signed in, but the account's models could not be listed: Get \"https://x.test\": dial tcp: refused" }, words, fill);
  assert.equal(failed.text, "Signed in to ChatGPT. " + words.signin.modelsFailed);
  assert.equal(failed.detail, "Get \"https://x.test\": dial tcp: refused");
  assert.equal(failed.models, false);
  assert.deepEqual(finishNote("openrouter", {}, words, fill), { text: "Signed in to OpenRouter.", detail: "", models: false });
});

test("the ChatGPT notice is a fixed sentence that names the setting by its label, never its key", () => {
  const forms = JSON.parse(readFileSync(new URL("../assets/labels.json", import.meta.url), "utf8")).labels;
  const said = fill(words.signin.notice, { setting: forms["LLMSignIn.BackgroundUse"], group: forms["LLMFilter.SignIn"] });
  assert.match(said, /"Allow use in the background"/);
  assert.match(said, /"Sign-in made beforehand"/);
  assert.doesNotMatch(said, /BackgroundUse|SignIn|[{}]/);
  assert.doesNotMatch(words.signin.notice, /BackgroundUse|SignIn/);
});

test("a pending sign-in reopens only while it has not run out", () => {
  const now = Date.parse("2026-12-23T12:00:00Z");
  const pending = (expiresAt) => ({ pending: { id: "p1", expiresAt } });
  assert.equal(reopenable(pending("2026-12-23T12:10:00Z"), now).id, "p1");
  assert.equal(reopenable(pending("2026-12-23T11:59:00Z"), now), null);
  assert.equal(reopenable(pending("soon"), now), null);
  assert.equal(reopenable({ pending: null }, now), null);
  assert.equal(reopenable(null, now), null);
  assert.equal(SIGNIN_AUTH, "signin");
});

test("every error of the models route leaves the field with no choices and says when to ask again", () => {
  const cases = [[404, "not_signed_in", {}, 15000, true], [502, "list_failed", {}, 15000, false], [429, "slow_down", { retryAfter: 40 }, 40000, false], [429, "slow_down", {}, 15000, false], [400, "bad_provider", {}, 15000, false]];
  for (const [status, code, extra, afterMs, refresh] of cases) assert.deepEqual(modelsRetry(err(status, code, extra)), { afterMs, refresh }, code);
  assert.deepEqual(modelsRetry(new ApiError(0, "timeout", "x")), { afterMs: 15000, refresh: false });
});

test("the six routes ask for the times the plan gives, and the models route's errors reach the caller with their codes", async () => {
  const seen = [];
  const realTimeout = AbortSignal.timeout;
  AbortSignal.timeout = (ms) => {
    seen.push(ms);
    return realTimeout.call(AbortSignal, ms);
  };
  try {
    globalThis.fetch = async () => ({ status: 200, ok: true, text: async () => "{}" });
    await api.llmTest(1, "filter");
    await api.llmSignin();
    await api.llmSigninStart("chatgpt");
    await api.llmSigninFinish("id1", "x");
    await api.llmSignout("chatgpt");
    await api.llmModels("chatgpt");
  } finally {
    AbortSignal.timeout = realTimeout;
  }
  assert.deepEqual(seen.slice(-6), [65000, seen[seen.length - 5], 30000, 130000, 65000, 130000]);
  for (const [status, code] of [[404, "not_signed_in"], [502, "list_failed"], [429, "slow_down"], [400, "bad_provider"]]) {
    globalThis.fetch = async () => ({ status, ok: false, text: async () => JSON.stringify({ error: code, message: "m", retryAfter: 5 }) });
    await assert.rejects(api.llmModels("chatgpt"), (e) => e instanceof ApiError && e.code === code && e.status === status);
  }
});

test("Test connection sits under the key file, which ends the connection fields in the order the form uses", () => {
  const order = JSON.parse(readFileSync(new URL("../assets/labels.json", import.meta.url), "utf8")).order;
  for (const kind of ["Filter.LLM", "Annotate.LLM"]) {
    assert.deepEqual(order[kind].slice(0, 7), ["URL", "Model", "Provider", "Auth", "API", "APIKey", "APIKeyFile"], kind);
    assert.ok(order[kind].indexOf("APIKeyFile") < order[kind].indexOf("UserPrompt"), kind);
  }
});
