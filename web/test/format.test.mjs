import test from "node:test";
import assert from "node:assert/strict";
import { bapTime, dateLead, fmtMs, isoZ, num, plural, tenths, timeParts, waitWords, zoneLabel, zoneText } from "../assets/js/format.js";

const WINTER = "2026-12-22T13:14:19Z";

test("numbers get thousands separators", () => {
  assert.equal(num(0), "0");
  assert.equal(num(1234567), "1,234,567");
  assert.equal(num("42"), "42");
});

test("plural writes the count and the right word", () => {
  assert.equal(plural(1, "message"), "1 message");
  assert.equal(plural(2, "message"), "2 messages");
  assert.equal(plural(1200, "source"), "1,200 sources");
  assert.equal(plural(2, "entry", "entries"), "2 entries");
});

test("durations", () => {
  assert.equal(fmtMs(null), "");
  assert.equal(fmtMs(0.4), "<1 ms");
  assert.equal(fmtMs(240.4), "240 ms");
  assert.equal(fmtMs(1500), "1.5 s");
  assert.equal(fmtMs(12000), "12 s");
});

test("a duration is rounded first, so a unit never shows its own limit", () => {
  assert.equal(fmtMs(999.4), "999 ms");
  assert.equal(fmtMs(999.6), "1.0 s");
  assert.equal(fmtMs(999.5), "1.0 s");
  assert.equal(fmtMs(9949), "9.9 s");
  assert.equal(fmtMs(9999.96), "10 s");
  assert.equal(fmtMs(9950), "10 s");
});

test("waits are said in plain words and never round down to nothing", () => {
  assert.equal(waitWords(0), "1 second");
  assert.equal(waitWords(1), "1 second");
  assert.equal(waitWords(30), "30 seconds");
  assert.equal(waitWords(89), "89 seconds");
  assert.equal(waitWords(300), "5 minutes");
  assert.equal(waitWords(21600), "about 6 hours");
});

test("D2 forms in America/New_York in winter: local, zone, UTC in brackets", () => {
  const t = timeParts(WINTER, "America/New_York");
  assert.equal(t.local, "08:14:19");
  assert.equal(t.zone, "EST");
  assert.equal(t.utc, "13:14:19");
  assert.equal(t.localDate, "22 Dec");
  assert.equal(t.dateDiffers, false);
  assert.equal(t.isUtc, false);
  assert.equal(t.short, "08:14:19 (13:14:19)");
  assert.equal(t.full, "08:14:19 EST (13:14:19 UTC)");
  assert.equal(t.long, "22 Dec 2026, 08:14:19 EST (13:14:19 UTC)");
});

test("D2 forms in America/New_York in summer say EDT", () => {
  const t = timeParts("2026-07-04T16:00:00Z", "America/New_York");
  assert.equal(t.zone, "EDT");
  assert.equal(t.full, "12:00:00 EDT (16:00:00 UTC)");
});

test("the UTC part carries its date when it differs from the local one", () => {
  const t = timeParts("2026-12-23T01:14:19Z", "America/New_York");
  assert.equal(t.local, "20:14:19");
  assert.equal(t.localDate, "22 Dec");
  assert.equal(t.utcDate, "23 Dec");
  assert.equal(t.dateDiffers, true);
  assert.equal(t.short, "20:14:19 (23 Dec, 01:14:19)");
  assert.equal(t.full, "20:14:19 EST (23 Dec, 01:14:19 UTC)");
  assert.equal(t.long, "22 Dec 2026, 20:14:19 EST (23 Dec, 01:14:19 UTC)");
});

test("D2 forms in UTC: one time only", () => {
  const t = timeParts(WINTER, "UTC");
  assert.equal(t.isUtc, true);
  assert.equal(t.short, "13:14:19");
  assert.equal(t.full, "13:14:19 UTC");
  assert.equal(t.long, "22 Dec 2026, 13:14:19 UTC");
  assert.equal(t.dateDiffers, false);
});

test("an empty or unknown zone is UTC, and a bad time is null", () => {
  assert.equal(timeParts(WINTER, "").full, "13:14:19 UTC");
  assert.equal(timeParts(WINTER, undefined).full, "13:14:19 UTC");
  assert.equal(timeParts(WINTER, "Mars/Olympus").full, "13:14:19 UTC");
  assert.equal(timeParts("not a time", "UTC"), null);
});

test("midnight is 00, not 24", () => {
  assert.equal(timeParts("2026-12-22T05:00:00Z", "America/New_York").local, "00:00:00");
});

test("the zone label for a column head", () => {
  assert.equal(zoneLabel(WINTER, "America/New_York"), "EST");
  assert.equal(zoneLabel(WINTER, "UTC"), "UTC");
  assert.equal(zoneLabel("garbage", "UTC"), "UTC");
});

test("isoZ drops zero milliseconds only", () => {
  assert.equal(isoZ("2026-12-22T13:14:19.000Z"), "2026-12-22T13:14:19Z");
  assert.equal(isoZ("2026-12-22T13:14:19.250Z"), "2026-12-22T13:14:19.250Z");
});

test("a time from another day carries its date in the set zone, and its year when that differs", () => {
  const now = "2026-12-22T15:00:00Z";
  assert.equal(dateLead("2026-12-22T13:14:19Z", "America/New_York", now), "");
  assert.equal(dateLead("2026-12-21T13:14:19Z", "America/New_York", now), "21 Dec ");
  assert.equal(dateLead("2025-12-22T13:14:19Z", "America/New_York", now), "22 Dec 2025 ");
  // 01:30 UTC on the 23rd is still the 22nd in New York: today, so no date
  assert.equal(dateLead("2026-12-23T01:30:00Z", "America/New_York", "2026-12-22T15:00:00Z"), "");
  assert.equal(dateLead("2026-12-21T23:30:00Z", "UTC", now), "21 Dec ");
});

test("isoZ gives nothing for a value that is not a time, as timeParts does", () => {
  assert.equal(isoZ(""), "");
  assert.equal(isoZ(undefined), "");
  assert.equal(isoZ(null), "");
  assert.equal(isoZ("garbage"), "");
  assert.equal(timeParts(null, "UTC"), null);
});

test("bapTime is the plan's formatter: short, full and long, and nothing for a bad time", () => {
  assert.equal(bapTime(WINTER, "America/New_York", "short"), "08:14:19 (13:14:19)");
  assert.equal(bapTime(WINTER, "America/New_York", "full"), "08:14:19 EST (13:14:19 UTC)");
  assert.equal(bapTime(WINTER, "America/New_York", "long"), "22 Dec 2026, 08:14:19 EST (13:14:19 UTC)");
  assert.equal(bapTime(WINTER, "America/New_York"), "08:14:19 EST (13:14:19 UTC)");
  assert.equal(bapTime("", "UTC", "short"), "");
  assert.equal(bapTime(undefined, "UTC"), "");
});

test("a zone at offset 0 shows one time, and a zone ahead of UTC shows both", () => {
  // London in winter is GMT: the same clock as UTC, so the time is not written twice.
  const london = timeParts(WINTER, "Europe/London");
  assert.equal(london.isUtc, true);
  assert.equal(london.full, "13:14:19 UTC");
  // London in summer is one hour ahead.
  const bst = timeParts("2026-07-04T16:00:00Z", "Europe/London");
  assert.equal(bst.isUtc, false);
  assert.equal(bst.short, "17:00:00 (16:00:00)");
  // Berlin's label is "GMT+1": the label is kept, and the UTC time is in brackets.
  const berlin = timeParts(WINTER, "Europe/Berlin");
  assert.equal(berlin.isUtc, false);
  // The page asks for the en-US short name, which for Berlin is "GMT+1" in every ICU build (en-US has no "CET").
  assert.equal(berlin.zone, "GMT+1");
  assert.equal(berlin.full, "14:14:19 GMT+1 (13:14:19 UTC)");
});

test("the offset changes on the day the clocks change", () => {
  // New York, 2026-11-01: the clocks go back at 06:00 UTC.
  assert.equal(timeParts("2026-11-01T05:59:59Z", "America/New_York").zone, "EDT");
  assert.equal(timeParts("2026-11-01T06:00:00Z", "America/New_York").zone, "EST");
  assert.equal(timeParts("2026-11-01T05:59:59Z", "America/New_York").short, "01:59:59 (05:59:59)");
  assert.equal(timeParts("2026-11-01T06:00:00Z", "America/New_York").short, "01:00:00 (06:00:00)");
  // London, 2026-10-25: BST ends at 01:00 UTC, and the zone is UTC from then.
  assert.equal(timeParts("2026-10-25T00:59:59Z", "Europe/London").isUtc, false);
  assert.equal(timeParts("2026-10-25T01:00:00Z", "Europe/London").isUtc, true);
});

test("a reason ends the sentence once: a full stop it has is not doubled", async () => {
  const { becauseOf } = await import("../assets/js/format.js");
  assert.equal(becauseOf("the folder cannot be written"), ": the folder cannot be written.");
  assert.equal(becauseOf("the folder cannot be written."), ": the folder cannot be written.");
  assert.equal(becauseOf("it is locked. "), ": it is locked.");
  assert.equal(becauseOf(""), ".");
  assert.equal(becauseOf(undefined), ".");
});

test("exact keeps every digit and groups the whole part only", async () => {
  const { exact } = await import("../assets/js/format.js");
  assert.equal(exact(0.0004), "0.0004");
  assert.equal(exact(0.12345), "0.12345");
  assert.equal(exact(136.9625), "136.9625");
  assert.equal(exact(100000), "100,000");
  assert.equal(exact(1234567.5), "1,234,567.5");
});

test("a measured number is written to one place with a real minus sign", () => {
  assert.equal(tenths(-14.900023), "\u221214.9");
  assert.equal(tenths(27.46), "27.5");
  assert.equal(tenths(3), "3.0");
  assert.equal(tenths(-0.04), "0.0", "nothing rounds to minus nothing");
  assert.equal(tenths(null), "");
  assert.equal(tenths("x"), "");
  assert.equal(tenths(true), "", "a boolean is not a measure");
  assert.equal(tenths("12.34"), "12.3");
});

test("a zone's name reads with spaces", () => {
  assert.equal(zoneText("America/New_York"), "America/New York");
  assert.equal(zoneText(""), "UTC");
});
