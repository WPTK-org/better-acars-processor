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
 * o: { isNew, state, position, answering, waitLeft (seconds), readonly (a reason, or "") }.
 */
export function testGate(o, words) {
  if (o.readonly) return { disabled: true, kind: "readonly", reason: words.test.readonly };
  if (o.answering === false) return { disabled: true, kind: "offline", reason: words.test.offline };
  if (o.isNew || (o.state && o.state !== "same") || !(o.position > 0)) return { disabled: true, kind: "apply", reason: words.test.apply };
  if (o.waitLeft > 0) return { disabled: true, kind: "wait", reason: null };
  return { disabled: false, kind: "", reason: "" };
}

/** What a test's answer says: { ok, text }. A model that does not answer is a result (ok false), with the program's words. */
export function testResult(reply, words) {
  if (reply && reply.ok === true) return { ok: true, text: words.test.connected };
  const message = reply && typeof reply.message === "string" ? reply.message.trim() : "";
  return { ok: false, text: message || words.test.failed };
}

/** The sentence for a test that was refused or did not finish: { text, wait } (wait is seconds, for a 429). */
export function testError(err, words) {
  const e = words.test.errors;
  if (err && err.unreachable) return { text: e.unreachable };
  switch (err && err.code) {
    case "slow_down":
      return { text: e.slow_down, wait: Math.max(1, Math.ceil(Number(err.retryAfter) || DEFAULT_WAIT_SECONDS)) };
    case "bad_block":
    case "no_block":
    case "busy":
    case "config_invalid":
    case "config_unreadable":
    case "stopping":
      return { text: e[err.code] };
    default:
      return { text: (err && err.message) || e.unreachable };
  }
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
