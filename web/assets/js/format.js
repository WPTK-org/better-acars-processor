// How numbers and times are written, in one place so every page writes them the same way.
// Every time the program sends is UTC (ISO 8601, "Z"). A page shows it in the zone the running config uses
// (status.timezone), 24-hour, with the UTC time in brackets beside it. When that zone is UTC there is one time only.

/** A count with thousands separators: 12345 becomes "12,345". */
export function num(n) {
  return Number(n).toLocaleString("en-US");
}

/** A number the person typed, with every digit: separators go in the whole part only, the fraction stays as written. */
export function exact(n) {
  const v = Number(n);
  if (!Number.isFinite(v)) return String(n);
  let s = String(v);
  if (/e/i.test(s)) s = v.toLocaleString("en-US", { useGrouping: false, maximumFractionDigits: 20 }); // very small or very large: no exponent
  const m = /^(-?)(\d+)(\.\d+)?$/.exec(s);
  if (!m) return s;
  return m[1] + m[2].replace(/\B(?=(\d{3})+$)/g, ",") + (m[3] || "");
}

/** A measured number to one place, with a real minus sign: -14.900023 becomes "\u221214.9". Not a number: "". */
export function tenths(n) {
  if (typeof n !== "number" && typeof n !== "string") return "";
  const v = Number(n);
  if (n === "" || !Number.isFinite(v)) return "";
  const s = Math.abs(v).toFixed(1);
  return (v < 0 && Number(s) !== 0 ? "\u2212" : "") + s;
}

/** A time zone's name as a person reads it: "America/New_York" as "America/New York". */
export const zoneText = (z) => String(z || "UTC").replace(/_/g, " ");

/** The end of a sentence that gives a reason: ": the folder cannot be written." A full stop the reason has is not doubled. */
export function becauseOf(reason) {
  const r = String(reason || "").trim().replace(/[.\s]+$/, "");
  return r ? ": " + r + "." : ".";
}

/** "1 message", "2 messages", with the count written by num(). */
export function plural(n, one, many) {
  return num(n) + " " + (n === 1 ? one : many || one + "s");
}

/** A duration in milliseconds as a short phrase: "<1 ms", "240 ms", "1.5 s", "12 s". Empty for null. */
export function fmtMs(ms) {
  if (ms == null) return "";
  if (ms < 1) return "<1 ms";
  // The cut-offs sit where the rounded figure would reach the next unit: 999.5 ms is "1.0 s", 9,950 ms is "10 s".
  if (ms < 999.5) return num(Math.round(ms)) + " ms";
  if (ms < 9950) return (ms / 1000).toFixed(1) + " s";
  return num(Math.round(ms / 1000)) + " s";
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

const zoneNames = new Map();
/** The zone name when the browser does not know it: the page falls back to UTC rather than throwing. Cached per name. */
function usableZone(zone) {
  const name = zone || "UTC";
  let ok = zoneNames.get(name);
  if (ok === undefined) {
    try {
      new Intl.DateTimeFormat("en-GB", { timeZone: name });
      ok = name;
    } catch {
      ok = "UTC";
    }
    zoneNames.set(name, ok);
  }
  return ok;
}

// A table of 1,000 rows asks for 7,000 formatted parts, so each formatter is built once per zone and option set.
const formatters = new Map();
function formatter(kind, zone) {
  const key = kind + "|" + zone;
  let f = formatters.get(key);
  if (!f) {
    const opts = {
      hms: { hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23" },
      dm: { day: "numeric", month: "short" },
      year: { year: "numeric" },
      zone: { timeZoneName: "short" },
    }[kind];
    f = new Intl.DateTimeFormat(kind === "zone" ? "en-US" : "en-GB", { timeZone: zone, ...opts });
    formatters.set(key, f);
  }
  return f;
}

/**
 * The parts of one time in the zone `zoneName` (an IANA name, "UTC" when empty):
 *   local "08:14:19", zone "EST", utc "13:14:19", localDate "22 Dec", utcDate "22 Dec", year "2026", dateDiffers (bool),
 *   short "08:14:19 (13:14:19)"             for table cells under a header that names the zone
 *   full  "08:14:19 EST (13:14:19 UTC)"     for detail views
 *   long  "22 Dec 2026, 08:14:19 EST (13:14:19 UTC)"
 * When the zone is UTC at that instant (UTC itself, or London in winter) there is one time only: "13:14:19 UTC".
 * When the date differs between the zone and UTC the UTC part carries its date: "08:14:19 (23 Dec, 01:14:19)".
 */
export function timeParts(iso, zoneName) {
  const tz = usableZone(zoneName);
  const d = iso == null ? new Date(NaN) : new Date(iso);
  if (Number.isNaN(d.getTime())) return null;
  const o = {
    local: formatter("hms", tz).format(d),
    zone: formatter("zone", tz).formatToParts(d).find((p) => p.type === "timeZoneName").value,
    utc: formatter("hms", "UTC").format(d),
    localDate: formatter("dm", tz).format(d),
    utcDate: formatter("dm", "UTC").format(d),
    year: formatter("year", tz).format(d),
  };
  // The zone is at offset 0 when its clock reads the same as UTC's (date and time both), whatever the label says.
  o.isUtc = o.local === o.utc && o.localDate === o.utcDate;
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

/**
 * The formatter every page uses: bapTime(iso, zone, "short" | "full" | "long"), "" for a value that is not a time.
 * short is for table cells under a header that names the zone, full for detail views, long adds the date.
 */
export function bapTime(iso, zoneName, form = "full") {
  const t = timeParts(iso, zoneName);
  return t ? t[form] || t.full : "";
}

/** The short zone name for a column header, such as "EST", worked out at the time `iso`. */
export function zoneLabel(iso, zoneName) {
  const t = timeParts(iso, zoneName);
  return t ? t.zone : "UTC";
}

/** The time as the ISO string without milliseconds, for a <time datetime> attribute. */
export function isoZ(iso) {
  const d = iso == null ? new Date(NaN) : new Date(iso);
  return Number.isNaN(d.getTime()) ? "" : d.toISOString().replace(/\.000Z$/, "Z");
}
