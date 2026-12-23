import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { ApiError, api } from "../assets/js/api.js";
import { fill } from "../assets/js/store.js";
import { SIGNIN_AUTH, blockOf, causeOf, choosesGroups, drawnFields, groupApplies, holdsValue, testAnchor, entryFor, expired, finishNote, modelChoices, modelsRetry, newestOnly, reopenable, safeLink, savedPosition, signinError, signoutNote, splitTime, testError, testGate, testResult, testRev } from "../assets/js/llmmodel.js";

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
    ["LLM: the service answered 404 for \"made-up:8b\"", "model", "made-up:8b"],
    ["LLM: Post \"https://models.example.test/v1/chat/completions\": the program is not signed in", "notSignedIn"],
    ["LLM: the model \"made-up\" does not exist", "model"],
    ["LLM: Post \"https://models.example.test/v1\": context deadline exceeded", "timeout"],
    ["LLM: request timed out", "timeout"],
  ];
  for (const [message, cause, model] of cases) {
    assert.equal(causeOf(message, model), cause, message);
    assert.deepEqual(testResult({ ok: false, message }, words, model), { ok: false, text: words.test.causes[cause], detail: message });
  }
  // A line that matches no cause gets the generic sentence, with the line as detail; nothing at all gets no detail.
  assert.deepEqual(line("LLM: the reply was not JSON"), { ok: false, text: words.test.failed, detail: "LLM: the reply was not JSON" });
  assert.deepEqual(testResult({ ok: false }, words), { ok: false, text: words.test.failed, detail: "" });
  // The system words are never the main text.
  for (const [message] of cases) assert.doesNotMatch(line(message).text, /dial tcp|deadline|401|403|404/);
});

test("a 404 names the model only when the line names it: a wrong base path is not told as an unknown model", () => {
  const wrongPath = "POST models.example.test: 404: check the model's name and that URL ends in the API's base, such as /v1";
  assert.equal(causeOf(wrongPath, "qwen3:8b"), "");
  assert.equal(causeOf("LLM: 404 page not found", "qwen3:8b"), "");
  assert.equal(causeOf("LLM: 404 page not found", ""), "");
  assert.deepEqual(testResult({ ok: false, message: wrongPath }, words, "qwen3:8b"), { ok: false, text: words.test.failed, detail: wrongPath });
  assert.equal(causeOf("LLM: 404: no model qwen3:8b here", "qwen3:8b"), "model");
  assert.equal(causeOf("LLM: 404: no model qwen3:8b here", "QWEN3:8B"), "model");
});

test("a program that is not signed in is told as that, not as a refused key", () => {
  const line = "LLM: unable to sign in: not signed in";
  assert.equal(causeOf(line), "notSignedIn");
  assert.equal(causeOf("LLM: the service answered 401 Unauthorized"), "refused");
  assert.equal(testResult({ ok: false, message: line }, words).text, "The program is not signed in to this service. Sign in first.");
});

test("every cause is two short sentences, the cause and then the way out", () => {
  for (const [cause, text] of Object.entries(words.test.causes)) assert.match(text, /^[^.]+\. [^.]+\.$/, cause);
  assert.deepEqual(Object.keys(words.test.causes).sort(), ["model", "notSignedIn", "refused", "timeout", "unreachable"]);
  assert.equal(words.test.failed, "The test failed.");
  assert.equal(words.test.causes.unreachable, "The program cannot reach the address of the model. Check the address, and that the service is running.");
  assert.equal(words.test.causes.refused, "The service refused the key or the sign-in. Enter the key again, or sign in again.");
  assert.equal(words.test.causes.model, "The service does not know this model. Choose another model.");
  assert.equal(words.test.causes.timeout, "The service did not answer in time. Try again, or raise the wait.");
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
  // The tables of which groups are drawn and which fields are the connection hold setting names as data; no sentence does.
  const { connection, groups, ...sentences } = words;
  const text = JSON.stringify(sentences);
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

const labelsFile = JSON.parse(readFileSync(new URL("../assets/labels.json", import.meta.url), "utf8"));
const schema = JSON.parse(readFileSync(new URL("../../schema.json", import.meta.url), "utf8"));
const BLOCKS = { "Filter.LLM": "LLMFilter", "Annotate.LLM": "LLMAnnotator" };

test("the form asks for the provider, then where, then which model, then how to sign in, and Test connection follows the last connection field", () => {
  const { order } = labelsFile;
  for (const kind of Object.keys(BLOCKS)) {
    assert.deepEqual(order[kind].slice(0, 7), ["Provider", "URL", "Model", "Auth", "APIKey", "APIKeyFile", "API"], kind);
    // The rule, not a name: the connection fields are marked, and the control goes after the last of them in this order.
    assert.equal(testAnchor(order[kind], words.connection), "APIKeyFile", kind);
    assert.deepEqual(order[kind].slice(0, words.connection.length), words.connection, kind + ": the marked fields are the first ones, in the order of the form");
    // Sign in with has its own row and the model its own choices: the control is never put on those.
    assert.ok(!["Auth", "Model"].includes(testAnchor(order[kind], words.connection)), kind);
    assert.ok(order[kind].indexOf("APIKeyFile") < order[kind].indexOf("UserPrompt"), kind);
  }
  assert.equal(testAnchor(["A", "B", "C"], ["A", "C", "Z"]), "C");
  assert.equal(testAnchor(["A"], ["B"]), null);
  assert.equal(testAnchor(undefined, undefined), null);
});

test("every group of a language model block has a rule for when it is drawn", () => {
  for (const [kind, def] of Object.entries(BLOCKS)) {
    const props = schema.$defs[def].properties;
    // A group is a setting that is an object of its own (a reference to LLMAnthropic, LLMAzure ...), not a plain value.
    const groupsOf = Object.keys(props).filter((k) => !props[k]["x-deprecated"] && /\/LLM[A-Z][A-Za-z]*$/.test(props[k].$ref || "") && !/\/LLM(Filter|Annotator)$/.test(props[k].$ref));
    assert.ok(groupsOf.length >= 6, kind + " has its groups: " + groupsOf.join(", "));
    for (const key of groupsOf) assert.ok(words.groups[key], key + " of " + kind + " has no rule: add it to llm.groups in web/assets/labels.json, with the providers and the Sign in with values that read it");
    assert.ok(Object.keys(words.groups).every((k) => groupsOf.includes(k)), "a rule for a group that " + kind + " does not have: " + Object.keys(words.groups).join(", "));
  }
});

test("the rules name values that the schema has", () => {
  const enumOf = (name, key) => schema.$defs[name].properties[key].enum;
  for (const def of ["LLMFilter", "LLMAnnotator"]) {
    for (const [group, rule] of Object.entries(words.groups)) {
      for (const p of rule.provider || []) assert.ok(enumOf(def, "Provider").includes(p), group + ": " + p);
      for (const a of rule.auth || []) assert.ok(enumOf(def, "Auth").includes(a), group + ": " + a);
    }
  }
});

// The fields of a block as the form builds them: { key, control, value, written, path, fields }.
const groupField = (key, children = []) => ({ key, control: "group", path: ["Steps", 0, "Filter", "LLM", key], written: false, runningWritten: false, fields: children, value: undefined });
const plain = (key, value = "") => ({ key, control: "text", path: ["Steps", 0, "Filter", "LLM", key], value, written: false, runningWritten: false });
const block = (provider, auth, extra = {}) => [plain("Provider", provider), plain("Auth", auth), plain("UserPrompt"), ...["Anthropic", "OpenAI", "Azure", "Google", "AWS", "SignIn"].map((k) => extra[k] || groupField(k))];
const drawn = (fields, held) => drawnFields(fields, words.groups, held).fields.filter((f) => f.control === "group").map((f) => f.key);

test("a group is drawn when it applies to the chosen provider and sign-in", () => {
  assert.deepEqual(drawn(block("azure", "")), ["Azure"]);
  assert.deepEqual(drawn(block("bedrock", "")), ["AWS"]);
  assert.deepEqual(drawn(block("vertex", "adc")), ["Google"]);
  assert.deepEqual(drawn(block("gemini", "signin")), ["Google", "SignIn"]);
  assert.deepEqual(drawn(block("anthropic", "antcli")), ["Anthropic"]);
  assert.deepEqual(drawn(block("openai", "openaifederation")), ["OpenAI"]);
  assert.deepEqual(drawn(block("azure", "azure-secret")), ["Azure"]);
  assert.deepEqual(drawn(block("", "")), []);
  assert.deepEqual(drawn(block("openai", "apikey")), []);
  // The groups that do nothing are left out in every provider the program has.
  for (const provider of schema.$defs.LLMFilter.properties.Provider.enum) assert.ok(drawn(block(provider, "")).length <= 1, provider);
});

test("a group that holds a value is always drawn, in the draft, in the running config, or typed and not yet in the draft", () => {
  const aws = (patch) => groupField("AWS", [{ ...plain("Region", ""), path: ["Steps", 0, "Filter", "LLM", "AWS", "Region"], ...patch }]);
  assert.deepEqual(drawn(block("azure", "", { AWS: aws({ written: true, value: "us-east-1" }) })), ["AWS", "Azure"].sort((a, b) => ["Azure", "AWS"].indexOf(a) - ["Azure", "AWS"].indexOf(b)));
  assert.deepEqual(drawn(block("azure", "", { AWS: aws({ runningWritten: true }) })), ["Azure", "AWS"]);
  assert.deepEqual(drawn(block("azure", "", { AWS: aws({}) })), ["Azure"]);
  // A value typed and held (invalid, refused, waiting for a secret) counts too.
  assert.deepEqual(drawn(block("azure", "", { AWS: aws({}) }), [["Steps", 0, "Filter", "LLM", "AWS", "Region"]]), ["Azure", "AWS"]);
  assert.deepEqual(drawn(block("azure", "", { AWS: aws({}) }), [["Steps", 1, "Filter", "LLM", "AWS", "Region"]]), ["Azure"]);
  // A group the rules do not know is drawn: what is not known is not hidden.
  assert.deepEqual(drawn([plain("Provider", "azure"), groupField("Elsewhere")]), ["Elsewhere"]);
  assert.equal(holdsValue(groupField("X", [groupField("Y", [{ ...plain("Z"), written: true }])]), []), true);
  assert.equal(holdsValue(null, []), false);
});

test("the groups follow what the person picked while the draft does not hold it yet", () => {
  const fields = block("", "");
  const key = JSON.stringify(["Steps", 0, "Filter", "LLM", "Provider"]);
  const names = (chosen) => drawnFields(fields, words.groups, [], chosen).fields.filter((f) => f.control === "group").map((f) => f.key);
  assert.deepEqual(names({ [key]: "azure" }), ["Azure"]);
  assert.deepEqual(names({ [key]: "" }), []);
  assert.deepEqual(names({}), []);
  // A pick wins over the draft's value, an unset one (empty) too.
  assert.deepEqual(drawnFields(block("azure", ""), words.groups, [], { [key]: "" }).fields.filter((f) => f.control === "group").map((f) => f.key), []);
});

test("one line about the other providers goes after the last drawn group, and only when a group was left out", () => {
  const fields = block("azure", "");
  const r = drawnFields(fields, words.groups, []);
  assert.equal(r.fields[r.note.at - 1].key, "Azure");
  assert.equal(r.fields.length, r.note.at);
  // No group drawn: the line goes where they would have been, before what follows them.
  const annotate = [...block("", ""), plain("SelectedFields")];
  const none = drawnFields(annotate, words.groups, []);
  assert.equal(none.fields[none.note.at].key, "SelectedFields");
  assert.equal(drawnFields(annotate.filter((f) => f.control !== "group"), words.groups, []).note, null);
  const all = block("gemini", "signin");
  assert.equal(drawnFields(all, words.groups, []).note.at, drawnFields(all, words.groups, []).fields.length);
  assert.equal(words.otherGroups, "Settings for other providers are shown when that provider is chosen.");
});

test("only a change of Provider or Sign in with moves the groups", () => {
  assert.equal(choosesGroups(["Steps", 0, "Filter", "LLM", "Provider"]), true);
  assert.equal(choosesGroups(["Steps", 3, "Annotate", "LLM", "Auth"]), true);
  assert.equal(choosesGroups(["Steps", 0, "Filter", "LLM", "Model"]), false);
  assert.equal(choosesGroups(["Steps", 0, "Filter", "LLM", "AWS", "Region"]), false);
  assert.equal(choosesGroups(["Steps", 0, "Send", "Webhook", "Provider"]), false);
  assert.equal(groupApplies({ auth: ["signin"] }, "gemini", "signin"), true);
  assert.equal(groupApplies(undefined, "gemini", "signin"), false);
});
