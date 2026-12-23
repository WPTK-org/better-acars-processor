import test from "node:test";
import assert from "node:assert/strict";
import { bannerModel, regionKeys, sourcesModel } from "../assets/js/shell.js";
import { conditions } from "../assets/js/store.js";

const source = (state, extra = {}) => ({ key: "ACARS", name: "acars", transport: "tcp", host: "127.0.0.1", port: 15550, state, since: null, received: 12, lastMessageAt: null, ...extra });
const statusOf = (over = {}) => ({
  version: "3.0.0", run: { id: 1, state: "running", lines: [] }, timezone: "America/New_York",
  sources: [source("connected"), source("disconnected", { key: "VDLM2", name: "vdlm2", port: 15555, received: 0 })],
  counts: { received: 12, intake: [{ reason: "duplicate", count: 3 }], intakeTotal: 3 }, apply: null, ...over,
});
const stateOf = (over = {}) => ({ session: "in", status: statusOf(), knownAt: "2026-12-22T13:14:19.000Z", answering: true, slow: false, streamLostAt: null, error: null, now: () => Date.parse("2026-12-22T13:20:00Z"), ...over });

test("a state that shows the same thing has the same keys, however often the store notifies", () => {
  const a = regionKeys(stateOf({ answering: false }));
  // Two seconds later: a new error object, a new time of asking, the same picture.
  const b = regionKeys(stateOf({ answering: false, error: new Error("again"), now: () => Date.parse("2026-12-22T13:20:02Z") }));
  assert.deepEqual(a, b);
  assert.deepEqual(regionKeys(stateOf()), regionKeys(stateOf({ error: new Error("x") })));
});

test("keys change when what is shown changes", () => {
  const up = regionKeys(stateOf());
  const down = regionKeys(stateOf({ answering: false }));
  assert.notEqual(up.top, down.top);
  assert.notEqual(up.banner, down.banner);
  assert.notEqual(up.sources, down.sources, "the marks go when the program stops answering");
  const more = regionKeys(stateOf({ status: statusOf({ counts: { received: 13, intake: [], intakeTotal: 0 } }) }));
  assert.notEqual(up.sources, more.sources);
  assert.equal(up.banner, more.banner);
  assert.equal(up.top, more.top);
});

test("the offline banner uses the plan's words and says when the page last knew", () => {
  const state = stateOf({ answering: false });
  const model = bannerModel(conditions(state), state);
  assert.equal(model.title, "The program is not answering");
  assert.deepEqual(model.lines, [
    "Check that it is running. This page tries again by itself.",
    "Showing what was known at 08:14:19 EST (13:14:19 UTC).",
  ]);
});

test("the button beside a sentence that says Try again reads Try again; beside the page's own retries it reads Try now", () => {
  const off = stateOf({ answering: false });
  assert.equal(bannerModel(conditions(off), off).action, "Try now");
  const refused = stateOf({ session: null, error: { status: 500, message: "from the program" } });
  const words = { errors: { refused: "Try again, or check the log.", tryAgain: "Try again", tryNow: "Try now" } };
  assert.equal(bannerModel(conditions(refused), refused, words).action, "Try again");
  assert.equal(bannerModel(conditions(refused), refused).action, "Try again", "without the words file the same");
});

test("the known-at line is left out when the page never had an answer, and the banner goes when the program is back", () => {
  const first = stateOf({ answering: false, status: null, knownAt: null });
  assert.deepEqual(bannerModel(conditions(first), first).lines, ["Check that it is running. This page tries again by itself."]);
  const back = stateOf();
  assert.equal(bannerModel(conditions(back), back), null);
});

test("the known-at time is in the set zone with UTC in brackets, and one time only when the zone is UTC", () => {
  const state = stateOf({ answering: false, status: statusOf({ timezone: "UTC" }) });
  assert.equal(bannerModel(conditions(state), state).lines[1], "Showing what was known at 13:14:19 UTC.");
});

test("the 'not running' banner blames the config only when the run failed", () => {
  const failed = stateOf({ status: statusOf({ run: { state: "failed", lines: [] } }) });
  assert.match(bannerModel(conditions(failed), failed).lines[0], /config it could not use/);
  const lines = stateOf({ status: statusOf({ run: { state: "failed", lines: ["bad key at line 4"] } }) });
  assert.deepEqual(bannerModel(conditions(lines), lines).log, ["bad key at line 4"]);
  // The restarting stage failed while the run is not marked failed: no blame on the config.
  const apply = stateOf({ status: statusOf({ apply: { state: "failed", stage: 4 } }) });
  const model = bannerModel(conditions(apply), apply);
  assert.equal(model.kind, "norestart");
  assert.doesNotMatch(model.lines.join(" "), /config/);
});

test("while the program is gone, no source shows a state mark, and what was known is named", () => {
  const live = sourcesModel(statusOf(), false);
  assert.equal(live.offline, false);
  assert.deepEqual(live.sources.map((s) => s.mark), ["check", "alert"]);
  const gone = sourcesModel(statusOf(), true);
  assert.equal(gone.offline, true);
  assert.deepEqual(gone.sources.map((s) => s.words), live.sources.map((s) => s.words), "the words stay");
});

test("a source with no host is shown as listening on every address", () => {
  const model = sourcesModel(statusOf({ sources: [source("listening", { host: "", port: 5550 })] }), false);
  assert.equal(model.sources[0].where, "0.0.0.0:5550");
});

test("the dropped-at-intake total is shown when there are reasons or a total", () => {
  assert.equal(sourcesModel(statusOf(), false).hasDropped, true);
  assert.equal(sourcesModel(statusOf({ counts: { received: 1 } }), false).hasDropped, false);
  assert.equal(sourcesModel(statusOf(), false).droppedTotal, 3);
});

test("a refused session question has its own banner: 421 says the name is not allowed, anything else says the program answered with an error", () => {
  const words = { errors: { refusedTitle: "The page cannot start", host: "This name is not allowed. Add it in Settings, Login and access.", refused: "The program answered with an error." } };
  const refusal = (status) => stateOf({ session: null, status: null, error: Object.assign(new Error("from the program"), { status, unreachable: false }) });
  for (const [status, sentence] of [[421, words.errors.host], [500, words.errors.refused]]) {
    const state = refusal(status);
    const c = conditions(state);
    assert.equal(c.refused, true);
    assert.equal(c.loading, false);
    assert.equal(c.offline, false);
    const model = bannerModel(c, state, words);
    assert.equal(model.kind, "refused");
    assert.equal(model.title, "The page cannot start");
    assert.deepEqual(model.lines, [sentence]);
  }
  // Without the words (their fetch can be refused as well) the program's own sentence stands in.
  const state = refusal(421);
  assert.deepEqual(bannerModel(conditions(state), state).lines, ["from the program"]);
});

test("the login page and the shell take the 421 sentence from the same place", async () => {
  const { readFileSync } = await import("node:fs");
  const labels = JSON.parse(readFileSync(new URL("../assets/labels.json", import.meta.url), "utf8"));
  assert.ok(labels.errors.host && labels.errors.refused && labels.errors.refusedTitle);
  assert.equal(labels.login.errors.host, undefined, "worded once");
});
