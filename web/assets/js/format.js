// How numbers and times are written, in one place so every page writes them the same way.
// Every time the program sends is UTC (ISO 8601, "Z"). A page shows it in the zone the running config uses
// (status.timezone), 24-hour, with the UTC time in brackets beside it. When that zone is UTC there is one time only.

/** A count with thousands separators: 12345 becomes "12,345". */
export function num(n) {
  return Number(n).toLocaleString("en-US");
}

/** "1 message", "2 messages", with the count written by num(). */
export function plural(n, one, many) {
  return num(n) + " " + (n === 1 ? one : many || one + "s");
}

/** A duration in milliseconds as a short phrase: "<1 ms", "240 ms", "1.5 s", "12 s". Empty for null. */
export function fmtMs(ms) {
  if (ms == null) return "";
  if (ms < 1) return "<1 ms";
  if (ms >= 1000) return (ms / 1000).toFixed(ms >= 10000 ? 0 : 1) + " s";
  return num(Math.round(ms)) + " ms";
}

/** A span of whole seconds in plain words: "30 seconds", "5 minutes", "about 6 hours". Rounds up, never to zero. */
export function waitWords(seconds) {
  const s = Math.max(1, Math.ceil(Number(seconds) || 0));
  if (s < 90) return plural(s, "second");
  const minutes = Math.ceil(s / 60);
  if (minutes < 90) return plural(minutes, "minute");
  const hours = Math.round(s / 3600);
  return "about " + plural(hours, "hour");
}

/** The zone name when the browser does not know it: the page falls back to UTC rather than throwing. */
function usableZone(zone) {
  const name = zone || "UTC";
  try {
    new Intl.DateTimeFormat("en-GB", { timeZone: name });
    return name;
  } catch {
    return "UTC";
  }
}

/**
 * The parts of one time in the zone `zoneName` (an IANA name, "UTC" when empty):
 *   local "08:14:19", zone "EST", utc "13:14:19", localDate "22 Dec", utcDate "22 Dec", year "2026", dateDiffers (bool),
 *   short "08:14:19 (13:14:19)"             for table cells under a header that names the zone
 *   full  "08:14:19 EST (13:14:19 UTC)"     for detail views
 *   long  "22 Dec 2026, 08:14:19 EST (13:14:19 UTC)"
 * When the zone is UTC there is one time only: "13:14:19 UTC". When the date differs between the zone and UTC the
 * UTC part carries its date: "08:14:19 (23 Dec, 01:14:19)".
 */
export function timeParts(iso, zoneName) {
  const tz = usableZone(zoneName);
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return null;
  const part = (zone, opts) => new Intl.DateTimeFormat("en-GB", { timeZone: zone, ...opts }).format(d);
  const hms = { hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23" };
  const dm = { day: "numeric", month: "short" };
  const zone = new Intl.DateTimeFormat("en-US", { timeZone: tz, timeZoneName: "short" })
    .formatToParts(d)
    .find((p) => p.type === "timeZoneName").value;
  const o = {
    local: part(tz, hms),
    zone,
    utc: part("UTC", hms),
    localDate: part(tz, dm),
    utcDate: part("UTC", dm),
    year: part(tz, { year: "numeric" }),
  };
  o.isUtc = tz === "UTC" || zone === "UTC";
  o.dateDiffers = o.localDate !== o.utcDate;
  const utcBit = (o.dateDiffers ? o.utcDate + ", " : "") + o.utc;
  o.short = o.isUtc ? o.utc : o.local + " (" + utcBit + ")";
  o.full = o.isUtc ? o.utc + " UTC" : o.local + " " + o.zone + " (" + utcBit + " UTC)";
  o.long = o.localDate + " " + o.year + ", " + o.full;
  return o;
}

/**
 * What goes before a time that is not from today in the zone: "22 Dec " for this year, "22 Dec 2025 " for another
 * year; "" for a time from today. `now` is an ISO string (the present when left out).
 */
export function dateLead(iso, zoneName, now) {
  const t = timeParts(iso, zoneName);
  const n = timeParts(now || new Date().toISOString(), zoneName);
  if (!t || !n) return "";
  if (t.localDate === n.localDate && t.year === n.year) return "";
  return t.localDate + (t.year !== n.year ? " " + t.year : "") + " ";
}

/** The short zone name for a column header, such as "EST", worked out at the time `iso`. */
export function zoneLabel(iso, zoneName) {
  const t = timeParts(iso, zoneName);
  return t ? t.zone : "UTC";
}

/** The time as the ISO string without milliseconds, for a <time datetime> attribute. */
export function isoZ(iso) {
  return new Date(iso).toISOString().replace(/\.000Z$/, "Z");
}
