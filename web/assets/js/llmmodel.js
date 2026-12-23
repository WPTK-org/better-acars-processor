// The data side of the language model controls (Test connection, the sign-in row and its dialog): which sign-in a step
// needs, when a test may run, and the sentences for every answer and error of the /api/llm routes. No DOM here, so a
// test can import it. The words come from labels.json (the "llm" section), passed in as `words`.

/** The wait between tests the program asks for is counted down by the page; this is only a floor for a missing value. */
export const DEFAULT_WAIT_SECONDS = 10;

/** { module: "filter" | "annotate", step: number } for a field of a language model block, or null. path is the field's config path. */
export function blockOf(path) {
  if (!Array.isArray(path) || path.length < 5 || path[0] !== "Steps" || path[3] !== "LLM") return null;
  const module = path[2] === "Filter" ? "filter" : path[2] === "Annotate" ? "annotate" : null;
  return module ? { module, index: path[1], key: path[4] } : null;
}

/**
 * The entry of GET /api/llm/signin a step needs: the one whose `auth` equals the step's Auth setting and whose
 * `configProvider` equals its Provider setting. Both are read from the program's answer, never assumed. Null when none.
 */
export function entryFor(providers, auth, provider) {
  if (!Array.isArray(providers) || !auth || !provider) return null;
  return providers.find((e) => e && e.auth === auth && e.configProvider === provider) || null;
}

/** The position (from 1) of a step in the saved config, which is the running config's list; 0 when it is not there. */
export function savedPosition(runningSteps, runningId) {
  if (!runningId || !Array.isArray(runningSteps)) return 0;
  const i = runningSteps.findIndex((s) => s && s.id === runningId);
  return i + 1;
}

/**
 * Whether Test connection may run, and if not, why: { disabled, reason, kind }. The test uses the saved config, so a
 * step that is new, or has changes not applied, or whose place in the saved config is unknown, has to be applied first.
 * A test writes nothing, so a read-only page does not turn it off.
 * o: { isNew, state, position, answering, waitLeft (seconds) }.
 */
export function testGate(o, words) {
  if (o.answering === false) return { disabled: true, kind: "offline", reason: words.test.offline };
  if (o.isNew || (o.state && o.state !== "same") || !(o.position > 0)) return { disabled: true, kind: "apply", reason: words.test.apply };
  if (o.waitLeft > 0) return { disabled: true, kind: "wait", reason: null };
  return { disabled: false, kind: "", reason: "" };
}

// The causes a failed test's line can be told from. The program's line names a system error ("dial tcp ...") or an HTTP
// status; only these patterns are read from it, the words shown come from labels.json.
const CAUSES = [
  ["unreachable", /dial tcp|no such host|connection refused|network is unreachable|no route to host|lookup |connection reset|server misbehaving|tls:|certificate/i],
  ["timeout", /deadline exceeded|timed out|timeout|did not answer in time/i],
  ["refused", /\b(401|403)\b|unauthori[sz]ed|forbidden|invalid[ _-]?(api[ _-]?)?key|incorrect api key|authentication|permission denied|access denied|not signed in/i],
  ["model", /\b404\b|model[^.]*(not found|does not exist|not known|unknown|not supported)|no such model|unknown model|not_found/i],
];

/** Which known cause a line of the program names ("unreachable", "timeout", "refused", "model"), or "". */
export function causeOf(message) {
  const m = typeof message === "string" ? message : "";
  for (const [cause, re] of CAUSES) if (re.test(m)) return cause;
  return "";
}

/**
 * What a test's answer says: { ok, text, detail }. A model that does not answer is a result (ok false). A known cause is
 * put in plain words and the program's line goes under it as detail; with no known cause the words are generic and the
 * line is the detail.
 */
export function testResult(reply, words) {
  if (reply && reply.ok === true) return { ok: true, text: words.test.connected, detail: "" };
  const message = reply && typeof reply.message === "string" ? reply.message.trim() : "";
  const cause = causeOf(message);
  return { ok: false, text: cause ? words.test.causes[cause] : words.test.failed, detail: message };
}

/** The sentence for a test that was refused or did not finish: { text, detail, wait } (wait is seconds, for a 429). */
export function testError(err, words) {
  const e = words.test.errors;
  if (err && err.unreachable) return { text: e.unreachable, detail: "" };
  switch (err && err.code) {
    case "slow_down":
      return { text: e.slow_down, detail: "", wait: Math.max(1, Math.ceil(Number(err.retryAfter) || DEFAULT_WAIT_SECONDS)) };
    case "bad_block":
    case "no_block":
    case "busy":
    case "config_invalid":
    case "config_unreadable":
    case "stopping":
      return { text: e[err.code], detail: "" };
    default:
      return { text: e.other, detail: (err && typeof err.message === "string" && err.message.trim()) || "" };
  }
}

/**
 * What to say after a sign-out: { text, detail }. The program's own sentence for a plain success is replaced by ours; one
 * that says the service did not confirm gets a fixed sentence with the program's line as detail; any other note (the
 * OpenRouter key stays valid until deleted there) is the program's own plain sentence.
 */
export function signoutNote(reply, words) {
  const s = words.signin;
  const m = reply && typeof reply.message === "string" ? reply.message.trim() : "";
  if (!m || m === "Signed out.") return { text: s.signedOutDone, detail: "" };
  if (/did not confirm/i.test(m)) return { text: s.signedOutUnconfirmed, detail: m };
  return { text: m, detail: "" };
}

/** What to say after a finished sign-in: { text, detail, models } (models: whether the list came with it). */
export function finishNote(provider, reply, words, fill) {
  const s = words.signin;
  const said = [fill(s.done, { provider: words.providers[provider] || provider })];
  const models = !!(reply && Array.isArray(reply.models) && modelChoices(reply.models).length);
  let detail = "";
  if (models) said.push(s.models);
  else if (reply && typeof reply.message === "string" && reply.message.trim()) {
    said.push(s.modelsFailed);
    const m = reply.message.trim();
    const at = m.indexOf(": ");
    detail = at >= 0 ? m.slice(at + 2) : m;
  }
  return { text: said.join(" "), detail, models };
}

/** The sentence for a sign-in step that did not work: { text, again (offers Start again), paste (paste it again) }. */
export function signinError(err, words) {
  const e = words.signin.errors;
  if (err && err.unreachable) return { text: e.unreachable, again: false };
  switch (err && err.code) {
    case "bad_input":
      return { text: e.bad_input, again: false, paste: true };
    case "signin_failed":
      return { text: e.signin_failed, again: true };
    case "no_signin":
      return { text: e.no_signin, again: true };
    case "no_client":
      return { text: e.no_client, again: false };
    case "slow_down":
      return { text: e.slow_down, again: false };
    case "stopping":
      return { text: e.stopping, again: false };
    case "busy":
      return { text: e.busy, again: false };
    default:
      return { text: e.other, again: false };
  }
}

/**
 * A link for an address the program gave, or null: only an https address is ever made into a link. host is what the
 * person is shown beside it, so they see where it goes.
 * shortcut: any https host is allowed, and a name in another script is shown as the browser spells it (punycode); the
 * program is the only source of the address, so narrowing it to the provider's own hosts would be a second list to keep.
 */
export function safeLink(address) {
  if (typeof address !== "string" || address.length > 4096) return null;
  let u;
  try {
    u = new URL(address);
  } catch {
    return null;
  }
  if (u.protocol !== "https:" || !u.hostname || u.username || u.password) return null;
  return { href: u.href, host: u.host };
}

/** The models of a reply as choices for the model field: [{ value, label }], slugs once each. */
export function modelChoices(models) {
  if (!Array.isArray(models)) return [];
  const seen = new Set();
  const out = [];
  for (const m of models) {
    const slug = m && typeof m.slug === "string" ? m.slug.trim() : "";
    if (!slug || seen.has(slug)) continue;
    seen.add(slug);
    const name = typeof m.name === "string" ? m.name.trim() : "";
    out.push({ value: slug, label: name && name !== slug ? name : slug });
  }
  return out;
}

/** Whether a sign-in the program lists has run out by `now` (ms). A time that cannot be read counts as run out. */
export function expired(iso, now) {
  const t = Date.parse(iso);
  return Number.isNaN(t) || t <= now;
}

/** The two halves of the "expires" sentence around the time: "This sign-in expires at {time}." */
export function splitTime(template) {
  const i = String(template).indexOf("{time}");
  return i < 0 ? [String(template), ""] : [template.slice(0, i), template.slice(i + 6)];
}

/**
 * Wraps a load so that only the newest call's answer counts: an answer that comes back after a newer call was made is
 * stale ({ stale: true }) and is to be dropped. { stale, ok, value | error } otherwise.
 */
export function newestOnly(load) {
  let latest = 0;
  return async () => {
    const mine = ++latest;
    try {
      const value = await load();
      return mine === latest ? { stale: false, ok: true, value } : { stale: true };
    } catch (error) {
      return mine === latest ? { stale: false, ok: false, error } : { stale: true };
    }
  };
}

/** What a test result is tied to: the saved config and the draft, so applying or editing drops the line. */
export function testRev(running, draft) {
  return (running === undefined || running === null ? "" : running) + "/" + (draft === undefined || draft === null ? "" : draft);
}

/** The step's Auth that means "a sign-in made beforehand" (the sign-in row belongs to it). */
export const SIGNIN_AUTH = "signin";

/** The sign-in the page may reopen at step 2 (one the program lists as pending that has not run out), or null. */
export function reopenable(entry, now) {
  return entry && entry.pending && !expired(entry.pending.expiresAt, now) ? entry.pending : null;
}

/**
 * What to do after GET /api/llm/signin/models failed: { afterMs, refresh }. The model field gets no choices and takes a
 * typed name, so the failure is not shown; the list is asked for again after afterMs (at least 15 s, the program's wait
 * for a 429), and a "not signed in" answer means the page's idea of the sign-in is old, so it is read again.
 */
export function modelsRetry(err) {
  const floor = 15000;
  if (err && err.code === "slow_down") return { afterMs: Math.max(floor, Math.ceil(Number(err.retryAfter) || 0) * 1000), refresh: false };
  return { afterMs: floor, refresh: !!(err && err.code === "not_signed_in") };
}
