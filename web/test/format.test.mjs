import test from "node:test";
import assert from "node:assert/strict";
import { dateLead, fmtMs, isoZ, num, plural, timeParts, waitWords, zoneLabel } from "../assets/js/format.js";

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
