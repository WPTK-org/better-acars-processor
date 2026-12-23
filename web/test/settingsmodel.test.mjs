import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { opsForChange } from "../assets/js/model.js";
import { isReference, isSecret } from "../assets/js/model.js";
import {
  ROOTS, accessErrorText, addressedGroup, serialReads, boxOutcome, buildSettings, choiceValue, crossChecks, dependencies, groupList, itemEdited, labelsFor, newReceiver, removesCurrentHost, resolve, settingLeaves, startRows,
  valueInForce, zoneChoices, zoneMatches, zoneOffset, zoneOps, zoneResetOps,
} from "../assets/js/settingsmodel.js";

// The zone offsets need a Node with full ICU (Node 22, the stated minimum for these tests, has it). Without it the offset
// assertions are skipped, not failed.
const ICU = (() => {
  try {
    return new Intl.DateTimeFormat("en-US", { timeZone: "America/New_York", timeZoneName: "longOffset" }).formatToParts(new Date(0)).some((p) => p.value === "GMT-05:00");
  } catch {
    return false;
  }
})();
const needsICU = { skip: ICU ? false : "this Node has no full ICU, so zone offsets are not known" };

const schema = JSON.parse(readFileSync(new URL("../../schema.json", import.meta.url), "utf8"));
const labels = JSON.parse(readFileSync(new URL("../assets/labels.json", import.meta.url), "utf8"));

const S = "ACARSProcessorSettings";

// A running config as the API sends it: what the file writes, and what the program makes of it. All made up.
const runningFile = {
  [S]: { Timezone: "America/New_York", LogLevel: "debug", Database: { Enabled: true, ConnectionString: { $secret: "set" } }, ACARSHub: { ACARS: { Port: 5550 }, Intake: { KeepXID: true } } },
  Digest: { Schedule: "daily", Send: { Webhook: { URL: "${MADE_UP_URL}" } } },
};
const effective = {
  [S]: {
    Timezone: "America/New_York", LogLevel: "debug", LogFormat: "text", ColorOutput: null, MessageQueueSize: 1000,
    Database: { Enabled: true, Type: "sqlite", RetentionDays: 0, SQLiteDatabasePath: "./messages.db", ConnectionString: { $secret: "set" } },
    ACARSHub: { ACARS: { Transport: "tcp", Host: "acars_router", Port: 5550, SelectedFields: [] }, VDLM2: { Transport: "tcp", Host: "acars_router", Port: 15555 }, Intake: { KeepXID: true, KeepPartialBlocks: false }, Additional: [], MaxConcurrentRequests: 1 },
    Recording: { KeepMegabytes: 0 },
    HTTPServer: { Tracks: false },
    HideOwnerNamesFromPublic: false,
  },
  Digest: { Schedule: "daily", Time: "00:00", Weekday: "Monday", Send: { Webhook: { URL: "${MADE_UP_URL}" } } },
};
const running = { rev: "r1", file: runningFile, effective, yaml: { steps: [] }, steps: [] };
const config = (draftFile, draftEffective) => ({
  running,
  draft: draftFile ? { ...running, rev: "d1", file: draftFile, effective: draftEffective === undefined ? effective : draftEffective, changes: [], check: { ok: true, exit: 0, lines: [] } } : null,
  defaults: { settings: {}, modules: {} },
});
const status = { timezone: "America/New_York", startOnly: [{ key: "-listen", value: "127.0.0.1:15580", setBy: "default", about: "Where the web interface listens." }, { key: "-log", value: "", setBy: "default", about: "" }] };
const clone = (x) => JSON.parse(JSON.stringify(x));
const build = (cfg = config(), st = status) => buildSettings({ schema, labels, config: cfg, status: st });
const find = (model, dot) => model.groups.flatMap((g) => g.items).find((i) => i.path === dot);

// ---------- Groups ----------

test("every setting leaf, with the digest and the recording, sits in exactly one group", () => {
  const leaves = settingLeaves(schema);
  assert.ok(leaves.includes("Digest.Schedule") && leaves.includes("Digest.Send"));
  assert.ok(leaves.includes(S + ".Recording.KeepMegabytes"));
  assert.ok(leaves.includes(S + ".HideOwnerNamesFromPublic"));
  assert.ok(leaves.includes(S + ".Database.ConnectionString") && leaves.includes(S + ".HTTPServer.Tracks") && leaves.includes(S + ".LLM.DailyRequestLimit"));
  const count = new Map();
  for (const g of groupList(labels)) for (const p of g.paths) count.set(p, (count.get(p) || 0) + 1);
  for (const leaf of leaves) assert.equal(count.get(leaf), 1, leaf + " is in " + (count.get(leaf) || 0) + " groups");
  for (const p of count.keys()) assert.ok(leaves.includes(p), p + " is in a group but is not a setting");
  assert.deepEqual(build().other, []);
  assert.equal(ROOTS.length, 2);
});

test("a setting no group names is still shown, under Other settings", () => {
  const trimmed = clone(labels);
  trimmed.groups.settings = trimmed.groups.settings.map((g) => ({ ...g, paths: g.paths.filter((p) => p !== S + ".LogLevel") }));
  const model = buildSettings({ schema, labels: trimmed, config: config(), status });
  assert.deepEqual(model.other, [S + ".LogLevel"]);
  assert.equal(model.groups.at(-1).id, "other");
  assert.equal(model.groups.at(-1).items[0].field.label, "Log detail");
});

test("a path is resolved to its parent definition, so its words are the labels of that definition", () => {
  const r = resolve(schema, S + ".ACARSHub.Intake.KeepXID");
  assert.equal(r.parent.name, "IntakeConfig");
  assert.deepEqual(r.parentPath, [S, "ACARSHub", "Intake"]);
  assert.equal(resolve(schema, S + ".Nothing"), null);
});

// ---------- Value in force, default, reset ----------

test("a field shows the value in force, written or not, and where it differs the default and the running value", () => {
  const model = build(config(clone(runningFile)));
  const level = find(model, S + ".LogLevel").field;
  assert.equal(level.value, "debug");
  assert.equal(level.default, "info");
  assert.equal(level.hasDefault, true);
  assert.equal(level.written, true);
  assert.equal(level.changed, false);
  const format = find(model, S + ".LogFormat").field;
  assert.equal(format.value, "text");
  assert.equal(format.written, false);
  const keep = find(model, S + ".ACARSHub.Intake.KeepXID").field;
  assert.equal(keep.value, true);
  assert.equal(keep.default, false);
  // A setting the file leaves out shows the program's own value, never the word Unset.
  const queue = find(model, S + ".MessageQueueSize").field;
  assert.equal(queue.value, 1000);
  for (const g of model.groups) for (const i of g.items) if (i.field) assert.notEqual(String(i.field.value), "Unset");
});

test("a change in the draft marks the field as changed, with the running value to go back to", () => {
  const draft = clone(runningFile);
  draft[S].LogLevel = "warn";
  const eff = clone(effective);
  eff[S].LogLevel = "warn";
  const level = find(build(config(draft, eff)), S + ".LogLevel").field;
  assert.equal(level.value, "warn");
  assert.equal(level.running, "debug");
  assert.equal(level.changed, true);
  assert.equal(level.hasRunning, true);
});

test("Reset is an unset when the file writes the setting, and a value equal to the default is shown as the default", () => {
  const level = find(build(), S + ".LogLevel").field;
  assert.deepEqual(opsForChange(level, "", labels).ops, [{ op: "unset", path: [S, "LogLevel"] }]);
  const format = find(build(), S + ".LogFormat").field;
  assert.deepEqual(opsForChange(format, "", labels).ops, []);
});

test("a draft that does not load builds its form from the file and the program's defaults", () => {
  const cfg = config(clone(runningFile), null);
  cfg.defaults.settings = { LogFormat: "text", ACARSHub: { ACARS: { Port: 15550 } } };
  const model = build(cfg);
  assert.equal(find(model, S + ".LogFormat").field.value, "text");
  assert.equal(find(model, S + ".ACARSHub.ACARS.Port").field.value, 5550);
});

test("a log colour with no value is a choice of three words, and the words map back to what is written", () => {
  const colour = find(build(), S + ".ColorOutput").field;
  assert.equal(colour.control, "select");
  assert.deepEqual(colour.options.map((o) => o.label), ["Automatic", "On", "Off"]);
  assert.equal(colour.value, "auto");
  assert.equal(colour.default, "auto");
  assert.equal(choiceValue(colour, "on"), true);
  assert.equal(choiceValue(colour, "off"), false);
  assert.equal(choiceValue(colour, "auto"), undefined);
  const draft = clone(runningFile);
  draft[S].ColorOutput = false;
  assert.equal(find(build(config(draft)), S + ".ColorOutput").field.value, "off");
  assert.equal(find(build(config(draft)), S + ".ColorOutput").field.changed, true);
});

test("a digest that is not sent is a choice too, so the schedule can be put back to none", () => {
  const sched = find(build(config(clone(runningFile))), "Digest.Schedule").field;
  assert.deepEqual(sched.options.map((o) => o.label), ["No digest", "Daily", "Weekly"]);
  assert.equal(sched.value, "daily");
  assert.equal(choiceValue(sched, "none"), undefined);
  assert.equal(choiceValue(sched, "weekly"), "weekly");
  const draft = clone(runningFile);
  delete draft.Digest.Schedule;
  const eff = clone(effective);
  eff.Digest.Schedule = "";
  const none = find(build(config(draft, eff)), "Digest.Schedule").field;
  assert.equal(none.value, "none");
  assert.equal(none.changed, true);
  // Every setting that is a fixed list with no default of its own has a word for "none".
  for (const dot of settingLeaves(schema)) {
    const r = resolve(schema, dot);
    if (Array.isArray(r.prop.enum) && r.prop.default === undefined) assert.ok(labels.settings.noneWord[r.parent.name + "." + r.key], dot);
  }
});

test("a stored secret is shown as Set and a reference as its own text, never expanded", () => {
  const conn = find(build(), S + ".Database.ConnectionString").field;
  assert.equal(conn.control, "secret");
  assert.equal(conn.secretSet, true);
  const draft = clone(runningFile);
  draft[S].Database.ConnectionString = "${MADE_UP_DB}";
  const ref = find(build(config(draft)), S + ".Database.ConnectionString").field;
  assert.equal(ref.reference, true);
  assert.equal(ref.value, "${MADE_UP_DB}");
});

test("the owner's settings carry their words: an explanation, a warning that names filters, a recommendation to keep off", () => {
  const model = build();
  const hide = find(model, S + ".HideOwnerNamesFromPublic").field;
  assert.equal(hide.control, "bool");
  assert.equal(hide.hint, labels.settings.why[S + ".HideOwnerNamesFromPublic"]);
  const partial = find(model, S + ".ACARSHub.Intake.KeepPartialBlocks").field;
  assert.match(partial.warning, /filter/i);
  const ack = find(model, S + ".ACARSHub.Intake.KeepCPDLCAcknowledgments").field;
  assert.match(ack.hint, /off is recommended/i);
  const rec = find(model, S + ".Recording.KeepMegabytes").field;
  assert.match(rec.warning, /nothing taken out/);
  assert.equal(rec.prop.maximum, 2000);
});

// ---------- Dependencies ----------

const valueOf = (map) => (p) => map[p];

test("with the database off the digest is off with one reason, and the database's own fields with another", () => {
  const dep = dependencies(labels, valueOf({ [S + ".Database.Enabled"]: false, "Digest.Schedule": "daily" }));
  for (const p of ["Digest.Schedule", "Digest.Time", "Digest.Weekday", "Digest.Send"]) assert.equal(dep.off.get(p).group, "digest", p);
  assert.match(dep.groups.get("digest"), /database/);
  assert.equal(dep.groups.get("database"), "Turn on Save messages to use the fields below.");
  assert.equal(dep.off.get(S + ".Database.Type").group, "database");
  assert.equal(dep.off.has(S + ".Database.Enabled"), false);
});

test("with the database on, only what does not apply is off: the connection for SQLite, the file for MariaDB", () => {
  const on = { [S + ".Database.Enabled"]: true, [S + ".Database.Type"]: "sqlite", "Digest.Schedule": "weekly" };
  let dep = dependencies(labels, valueOf(on));
  assert.equal(dep.groups.size, 0);
  assert.equal(dep.off.get(S + ".Database.ConnectionString").why, "Only for MariaDB or MySQL.");
  assert.equal(dep.off.has(S + ".Database.SQLiteDatabasePath"), false);
  assert.equal(dep.off.has("Digest.Weekday"), false);
  dep = dependencies(labels, valueOf({ ...on, [S + ".Database.Type"]: "mariadb", "Digest.Schedule": "daily" }));
  assert.equal(dep.off.get(S + ".Database.SQLiteDatabasePath").why, "Only for SQLite.");
  assert.equal(dep.off.has(S + ".Database.ConnectionString"), false);
  assert.equal(dep.off.get("Digest.Weekday").why, "Only for a weekly digest.");
});

test("a digest with no schedule leaves only the schedule on", () => {
  const dep = dependencies(labels, valueOf({ [S + ".Database.Enabled"]: true, "Digest.Schedule": "" }));
  assert.equal(dep.groups.get("digest"), "Choose how often first.");
  assert.equal(dep.off.has("Digest.Schedule"), false);
  assert.equal(dep.off.has("Digest.Time"), true);
});

test("private addresses allowed are off while they are not blocked, and the log colour is off for a JSON log", () => {
  let dep = dependencies(labels, valueOf({ [S + ".BlockPrivateAddresses"]: false, [S + ".LogFormat"]: "text" }));
  assert.equal(dep.off.get(S + ".AllowedPrivateAddresses").why, "Counts only while private addresses are blocked.");
  dep = dependencies(labels, valueOf({ [S + ".BlockPrivateAddresses"]: true, [S + ".LogFormat"]: "json" }));
  assert.equal(dep.off.has(S + ".AllowedPrivateAddresses"), false);
  assert.equal(dep.off.get(S + ".ColorOutput").why, "A JSON log is never coloured.");
});

test("every rule names real settings, and has one reason", () => {
  const leaves = new Set(settingLeaves(schema));
  const ids = new Set(groupList(labels).map((g) => g.id));
  for (const r of labels.settings.rules) {
    assert.ok(r.why && !/[A-Z][a-z]+[A-Z]/.test(r.why.replace(/MariaDB|MySQL|SQLite/g, "")), "the reason of " + r.id);
    assert.ok(leaves.has(r.path), r.path);
    for (const p of r.off) assert.ok(leaves.has(p), p);
    if (r.group) assert.ok(ids.has(r.group), r.group);
  }
});

// ---------- Validation sentences ----------

test("a time of day is HH:MM, in the sentence of this page, whatever is typed that is not one", () => {
  const time = find(build(), "Digest.Time").field;
  assert.deepEqual(opsForChange(time, "07:30", labelsFor(time, labels)).ops, [{ op: "set", path: ["Digest", "Time"], value: "07:30" }]);
  // The page checks with labelsFor, so a page that stops calling it fails here.
  for (const typed of ["7pm", "24:00", "7:30"]) assert.equal(opsForChange(time, typed, labelsFor(time, labels)).error, "Enter a time as HH:MM, such as 07:30.", typed);
  // Another setting keeps the general sentence.
  const port = find(build(), S + ".ACARSHub.ACARS.Port").field;
  assert.equal(labelsFor(port, labels), labels);
});

test("a port and a size are held to the schema's limits, in words", () => {
  const port = find(build(), S + ".ACARSHub.ACARS.Port").field;
  assert.equal(opsForChange(port, "70000", labels).error, "Enter a whole number from 0 to 65535.");
  assert.equal(opsForChange(port, "abc", labels).error, "Enter a whole number.");
  assert.deepEqual(opsForChange(port, "5551", labels).ops, [{ op: "set", path: [S, "ACARSHub", "ACARS", "Port"], value: 5551 }]);
  const size = find(build(), S + ".Recording.KeepMegabytes").field;
  assert.equal(opsForChange(size, "2001", labels).error, "Enter a whole number from 0 to 2000.");
  assert.equal(opsForChange(size, "-1", labels).error, "Enter a whole number from 0 to 2000.");
});

test("a digest that counts more days than the database keeps is told so under both settings", () => {
  const values = { "Digest.Schedule": "weekly", [S + ".Database.Enabled"]: true, [S + ".Database.RetentionDays"]: 3 };
  const said = crossChecks(labels, valueOf(values));
  assert.equal(said["Digest.Schedule"], "A weekly digest needs 8 or more days kept, or 0 for all.");
  assert.equal(said[S + ".Database.RetentionDays"], said["Digest.Schedule"]);
  assert.deepEqual(crossChecks(labels, valueOf({ ...values, [S + ".Database.RetentionDays"]: 0 })), {});
  assert.deepEqual(crossChecks(labels, valueOf({ ...values, [S + ".Database.Enabled"]: false })), {});
  assert.deepEqual(crossChecks(labels, valueOf({ ...values, "Digest.Schedule": "daily", [S + ".Database.RetentionDays"]: 2 })), {});
});

// ---------- Time zones ----------

test("the zone list is UTC first, then the city zones, each with its offset", needsICU, () => {
  const list = zoneChoices(["America/New_York", "Asia/Kolkata", "Europe/London", "EST", "UTC"], "2026-12-23T12:00:00Z", "UTC");
  assert.deepEqual(list.map((z) => z.zone), ["UTC", "America/New_York", "Asia/Kolkata", "Europe/London"]);
  assert.equal(list[0].offset, "UTC+00:00");
  assert.equal(list[1].offset, "UTC\u221205:00");
  assert.equal(list[2].offset, "UTC+05:30");
  assert.equal(list[1].name, "America/New York");
  assert.equal(zoneOffset("America/New_York", "2026-07-01T12:00:00Z"), "UTC\u221204:00");
});

test("a zone the browser does not list is kept when it is the one in force", () => {
  const list = zoneChoices(["Europe/London"], "2026-12-23T12:00:00Z", "Mars/Olympus");
  assert.equal(list.at(-1).zone, "Mars/Olympus");
});

test("the filter matches the name, with or without the underscore", () => {
  const list = zoneChoices(["America/New_York", "America/Chicago", "Europe/London"], "2026-12-23T12:00:00Z", "UTC");
  assert.deepEqual(zoneMatches(list, "new york").map((z) => z.zone), ["America/New_York"]);
  assert.deepEqual(zoneMatches(list, "AMERICA").length, 2);
  assert.equal(zoneMatches(list, "  ").length, list.length);
  assert.equal(zoneMatches(list, "nowhere").length, 0);
});

test("the zone item holds the zone in the draft and the running one apart", () => {
  const draft = clone(runningFile);
  draft[S].Timezone = "Europe/London";
  const eff = clone(effective);
  eff[S].Timezone = "Europe/London";
  const zone = find(build(config(draft, eff)), S + ".Timezone").zone;
  assert.equal(zone.value, "Europe/London");
  assert.equal(zone.running, "America/New_York");
  assert.equal(zone.changed, true);
  assert.equal(zone.default, "UTC");
  const none = clone(runningFile);
  delete none[S].Timezone;
  const eff2 = clone(effective);
  eff2[S].Timezone = "";
  assert.equal(find(build(config(none, eff2), { ...status, timezone: "UTC" }), S + ".Timezone").zone.value, "UTC");
});

// ---------- Receivers of the digest ----------

test("the digest's receivers are listed by module with their fields, and the rest are offered", () => {
  const r = find(build(), "Digest.Send").receivers;
  assert.deepEqual(r.rows.map((x) => x.module), ["Webhook"]);
  assert.equal(r.rows[0].label, "Webhook");
  const url = r.rows[0].fields.find((f) => f.key === "URL");
  assert.equal(url.reference, true);
  assert.deepEqual(url.path, ["Digest", "Send", "Webhook", "URL"]);
  assert.ok(!r.choices.some((c) => c.value === "Webhook"));
  assert.ok(r.choices.some((c) => c.value === "Discord" && c.label));
  assert.deepEqual(newReceiver(schema, labels, "Discord"), {});
});

// ---------- Set at start ----------

test("Set at start says what each was set by and shows an empty one in words", () => {
  const rows = startRows(labels, status);
  assert.equal(rows[0].label, "Web address");
  assert.equal(rows[0].value, "127.0.0.1:15580");
  assert.equal(rows[0].setBy, "The program's own choice");
  assert.equal(rows[1].empty, true);
  assert.equal(rows[1].emptyText, "Standard error (no file)");
  assert.deepEqual(startRows(labels, null), []);
});

// ---------- Words and values the page reads ----------

test("a boolean choice and a word choice give the same value when built as when changed", () => {
  const colour = find(build(), S + ".ColorOutput").field;
  assert.equal(valueInForce(colour), undefined);
  assert.equal(valueInForce(colour, "on"), true);
  assert.equal(valueInForce(colour, "off"), false);
  const sched = find(build(), "Digest.Schedule").field;
  assert.equal(valueInForce(sched, "none"), "");
  assert.equal(valueInForce(sched, "weekly"), "weekly");
  const draft = clone(runningFile);
  draft[S].ColorOutput = true;
  const model = build(config(draft));
  assert.equal(model.values.get(S + ".ColorOutput"), true, "built as the edit path says it, not as its word");
  assert.equal(model.values.get("Digest.Schedule"), "daily");
  assert.equal(build().values.get(S + ".ColorOutput"), undefined);
  // A plain setting is its value.
  assert.equal(valueInForce(find(build(), S + ".LogLevel").field), "debug");
});

test("Time zone and the receivers keep their kinds when no group names them", () => {
  const trimmed = clone(labels);
  trimmed.groups.settings = trimmed.groups.settings.map((g) => ({ ...g, paths: g.paths.filter((p) => p !== S + ".Timezone" && p !== "Digest.Send") }));
  const model = buildSettings({ schema, labels: trimmed, config: config(), status });
  const other = model.groups.at(-1);
  assert.equal(other.id, "other");
  assert.equal(other.title, labels.settings.other);
  assert.equal(other.items.find((i) => i.path === S + ".Timezone").kind, "zone");
  assert.equal(other.items.find((i) => i.path === "Digest.Send").kind, "receivers");
});

test("an empty Send block is the same as none, and a receiver put in is a change", () => {
  const empty = clone(runningFile);
  delete empty.Digest.Send;
  const same = clone(empty);
  same.Digest.Send = {};
  const run = { ...config(empty), running: { ...running, file: empty } };
  const noChange = build({ ...run, draft: { ...running, rev: "d1", file: same, effective, changes: [], check: { ok: true, exit: 0, lines: [] } } });
  assert.equal(find(noChange, "Digest.Send").receivers.changed, false);
  const added = clone(empty);
  added.Digest.Send = { Discord: {} };
  const changed = build({ ...run, draft: { ...running, rev: "d1", file: added, effective, changes: [], check: { ok: true, exit: 0, lines: [] } } });
  assert.equal(find(changed, "Digest.Send").receivers.changed, true);
});

test("a zone the browser does not know has no offset to show, and a change of zone is exactly one set", () => {
  assert.equal(zoneOffset("Mars/Olympus", "2026-12-23T12:00:00Z"), "");
  const zone = find(build(), S + ".Timezone").zone;
  assert.deepEqual(zoneOps(zone, "Europe/London"), [{ op: "set", path: [S, "Timezone"], value: "Europe/London" }]);
  assert.deepEqual(zoneResetOps(zone), [{ op: "unset", path: [S, "Timezone"] }]);
  assert.deepEqual(zoneResetOps({ ...zone, written: false }), [{ op: "set", path: [S, "Timezone"], value: "UTC" }]);
});

test("a zone's offset follows daylight time", needsICU, () => {
  assert.equal(zoneOffset("America/Chicago", "2026-01-15T12:00:00Z"), "UTC\u221206:00");
  assert.equal(zoneOffset("America/Chicago", "2026-07-15T12:00:00Z"), "UTC\u221205:00");
  const list = zoneChoices(["America/Chicago", "Asia/Kolkata", "Europe/London", "America/New_York"], "2026-07-15T12:00:00Z", "UTC");
  assert.equal(list.find((z) => z.zone === "Europe/London").offset, "UTC+01:00");
  assert.equal(list.find((z) => z.zone === "America/New_York").offset, "UTC\u221204:00");
});

test("no secret value is in the built model: a secret is its marker, a reference is its own text", () => {
  const draft = clone(runningFile);
  draft.Digest.Send = { Webhook: { URL: "${MADE_UP_URL}", Token: { $secret: "set" } } };
  // A plain secret in a field of the draft and in a field of the running config: the program never sends one, and the page
  // never copies one into what it shows if it ever did.
  draft[S].Database.ConnectionString = "made-up-secret-in-the-draft";
  const cfg = config(draft);
  cfg.running = { ...running, file: clone(runningFile), effective: clone(effective) };
  cfg.running.file[S].Database.ConnectionString = "made-up-secret-running-file";
  cfg.running.effective[S].Database.ConnectionString = "made-up-secret-running-effective";
  const model = build(cfg);
  let secrets = 0;
  const fields = [...model.groups.flatMap((g) => g.items.filter((i) => i.field).map((i) => i.field)), ...find(model, "Digest.Send").receivers.rows.flatMap((r) => r.fields)];
  for (const f of fields) {
    if (f.control !== "secret") continue;
    secrets++;
    assert.ok(f.value == null || f.value === "" || isSecret(f.value) || isReference(f.value), f.path.join(".") + " holds " + JSON.stringify(f.value));
  }
  assert.ok(secrets > 0);
  assert.doesNotMatch(JSON.stringify(model), /made-up-secret/);
  assert.ok(find(model, S + ".Database.ConnectionString"), "the field itself is in the model");
});

test("every field of every group has a value, and no sentence on the page says Unset", () => {
  for (const cfg of [config(), config(clone(runningFile))]) {
    for (const g of build(cfg).groups) {
      for (const i of g.items) if (i.field) assert.notEqual(i.field.value, undefined, i.path + " has no value to show");
    }
  }
  const text = JSON.stringify([labels.settings, labels.writes, labels.groups.settings.map((g) => g.title)]);
  assert.doesNotMatch(text, /\bUnset\b/);
});

// ---------- Login and access ----------

test("an error of Login and access has its form's sentence, then the shared one, then the program's own", () => {
  const w = labels.settings.access;
  const err = (code, extra = {}) => Object.assign(new Error("the program's words"), { code, ...extra });
  assert.equal(accessErrorText(w, "hosts", err("bad_host", { value: "a b" })), "a b is not a host name.");
  // readonly is in the shared table: hosts, proxies, token and sign out have no sentence of their own for it
  for (const name of ["hosts", "proxies", "token", "signOut"]) assert.equal(accessErrorText(w, name, err("readonly", { reason: "the login file is read only." })), "The program cannot change this now: the login file is read only.", name);
  assert.equal(accessErrorText(w, "password", err("readonly", { reason: "locked" })), "The program cannot change its password now: locked.");
  assert.equal(accessErrorText(w, "token", err("something_else")), "the program's words");
  assert.equal(accessErrorText(w, "token", Object.assign(err("offline"), { unreachable: true })), w.errors.offline);
  assert.equal(accessErrorText(w, "token", { code: "x" }), w.errors.failed);
});

test("saving a list of names that leaves out the name this page is open at is refused before it is sent", () => {
  const view = { allowedHosts: ["bap.example.test", "other.example.test"], alwaysAllowed: ["127.0.0.1", "localhost"] };
  assert.equal(removesCurrentHost(view, ["other.example.test"], "bap.example.test"), "bap.example.test");
  assert.equal(removesCurrentHost(view, ["BAP.example.test"], "bap.example.test"), "");
  // 127.0.0.1 is always allowed: nothing to remove
  assert.equal(removesCurrentHost(view, [], "127.0.0.1"), "");
  // a name that was never on the list is not removed by saving it
  assert.equal(removesCurrentHost({ allowedHosts: [] , alwaysAllowed: []}, [], "bap.example.test"), "");
  assert.equal(removesCurrentHost(view, [], ""), "");
});

test("the Login and access words say the whole of the 421 advice, and every access form has its sentences", () => {
  assert.match(labels.errors.host, /127\.0\.0\.1/);
  const w = labels.settings.access;
  for (const k of ["readonly", "failed", "offline"]) assert.ok(w.errors[k], k);
  assert.ok(w.readFailed);
});

test("a setting is not drawn again under the person: focus in it, a typed value that is not valid, or a change that waits", () => {
  const path = "Digest.Send";
  assert.equal(itemEdited(path, {}), false);
  assert.equal(itemEdited(path, { focused: true }), true);
  assert.equal(itemEdited(path, { held: ["Digest.Send.Webhook.URL"] }), true);
  assert.equal(itemEdited(path, { ops: [{ op: "set", path: ["Digest", "Send", "Webhook", "URL"], value: "x" }] }), true);
  assert.equal(itemEdited(path, { ops: [{ op: "revert", path: ["Digest", "Send"] }] }), true);
  // another setting, and a name that only starts the same way, are not it
  assert.equal(itemEdited(path, { held: ["Digest.Schedule"], ops: [{ op: "set", path: ["Digest", "SendX"], value: 1 }, { op: "moveStep", from: 0, to: 1 }] }), false);
});

test("the zones are listed by name whatever order the browser gives them", () => {
  const list = zoneChoices(["Europe/London", "Asia/Kolkata", "America/Chicago", "America/New_York"], "2026-12-23T12:00:00Z", "UTC");
  assert.deepEqual(list.map((z) => z.zone), ["UTC", "America/Chicago", "America/New_York", "Asia/Kolkata", "Europe/London"]);
});

test("a later answer of /api/access: an untouched box takes it, a focused or changed one is kept and marked", () => {
  const saved = ["a.example", "b.example"];
  const next = ["a.example", "b.example", "c.example"];
  const text = saved.join("\n");
  assert.equal(boxOutcome({ text, saved, next: saved, focused: false }), "same");
  assert.equal(boxOutcome({ text, saved, next, focused: false }), "update");
  assert.equal(boxOutcome({ text, saved, next, focused: true }), "mark", "the person is in the box");
  assert.equal(boxOutcome({ text: text + "\nd.example", saved, next, focused: false }), "mark", "typed since the last save");
  assert.equal(boxOutcome({ text: text + "\n  \n", saved, next, focused: false }), "update", "blank lines are not a change");
  assert.equal(boxOutcome({ text: text + "\nd.example", saved, next: saved, focused: true }), "same", "nothing new from the program");
  assert.equal(boxOutcome({ text: next.join("\n"), saved, next, focused: true }), "agree", "the box holds the new list already");
  assert.equal(boxOutcome({ text: " " + next.join(" \n\n") + "\n", saved, next, focused: false }), "agree", "spaces and blank lines aside");
});

test("a source that is not set shows no address and no port: the schema's examples are not values", () => {
  // A first start: nothing is written, and the program has no host and no port for the source.
  const none = { [S]: { ...effective[S], ACARSHub: { ...effective[S].ACARSHub, ACARS: { Transport: "", Host: "", Port: 0, SelectedFields: [] } } }, Digest: effective.Digest };
  const empty = { rev: "r0", file: {}, effective: none, yaml: { steps: [] }, steps: [] };
  const model = build({ running: empty, draft: null, defaults: { settings: {}, modules: {} } });
  const host = find(model, S + ".ACARSHub.ACARS.Host").field;
  const port = find(model, S + ".ACARSHub.ACARS.Port").field;
  assert.equal(host.value, "", "not the example acars_router");
  assert.equal(host.written, false);
  assert.equal(port.value, "", "not the example 15550");
  // Once a host is written the program gives the port its value, and the page shows that one.
  const set = { rev: "r1", file: { [S]: { ACARSHub: { ACARS: { Host: "feeder.example.test" } } } }, effective: { ...none, [S]: { ...none[S], ACARSHub: { ...none[S].ACARSHub, ACARS: { Transport: "tcp", Host: "feeder.example.test", Port: 15550, SelectedFields: [] } } } }, yaml: { steps: [] }, steps: [] };
  const on = build({ running: set, draft: null, defaults: { settings: {}, modules: {} } });
  assert.equal(find(on, S + ".ACARSHub.ACARS.Host").field.value, "feeder.example.test");
  assert.equal(find(on, S + ".ACARSHub.ACARS.Port").field.value, 15550);
});

test("the group an address names: a bad escape in it is no group and no error", () => {
  assert.equal(addressedGroup("#set-sources"), "set-sources");
  assert.equal(addressedGroup(""), "");
  assert.equal(addressedGroup("#set-%E0%A4%A"), "");
  assert.equal(addressedGroup("#%E0%A4%A"), "");
  assert.equal(addressedGroup("#other"), "");
});

test("a read asked for while one is out resolves after the follow-up read, and one follow-up serves every asker", async () => {
  const outs = [];
  const load = serialReads(() => new Promise((resolve) => outs.push(resolve)));
  const first = load();
  assert.equal(load.busy(), true);
  const second = load();
  const third = load();
  assert.equal(outs.length, 1, "one read at a time");
  let secondDone = false;
  second.then(() => {
    secondDone = true;
  });
  outs[0]("stale");
  assert.equal(await first, "stale");
  await new Promise((r) => setImmediate(r));
  assert.equal(outs.length, 2, "the follow-up started");
  assert.equal(secondDone, false, "the asker does not resume on the stale read");
  outs[1]("fresh");
  assert.equal(await second, "fresh");
  assert.equal(await third, "fresh");
  await new Promise((r) => setImmediate(r));
  assert.equal(outs.length, 2, "no third read");
  assert.equal(load.busy(), false);
});
