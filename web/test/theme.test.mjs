// The theme of the page (theme.js), a plain script that runs before anything is drawn: which choice is in force, where
// it is kept, and who is told.
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { runInNewContext } from "node:vm";

const script = readFileSync(new URL("../assets/js/theme.js", import.meta.url), "utf8");

/** Opens a page in a browser whose storage has what is given. dark is what the device asks for. */
function open({ search = "", local = {}, session = {}, dark = false } = {}) {
  const storage = (has) => ({ getItem: (k) => (k in has ? has[k] : null), setItem: (k, v) => void (has[k] = String(v)), removeItem: (k) => void delete has[k] });
  const listeners = {};
  const device = { matches: dark, addEventListener: (_, fn) => (listeners.device = fn) };
  const window = { matchMedia: () => device, addEventListener: (name, fn) => (listeners[name] = fn), localStorage: storage(local), sessionStorage: storage(session) };
  const meta = { content: "light dark" };
  const told = [];
  const document = { querySelector: () => meta, dispatchEvent: (e) => told.push([e.type, { ...e.detail }]) };
  // In a browser the names of the window are there for every script.
  const { localStorage, sessionStorage } = window;
  runInNewContext(script, { window, document, localStorage, sessionStorage, location: { search }, CustomEvent: class { constructor(type, o) { Object.assign(this, { type, detail: o.detail }); } } });
  return {
    theme: window.bapTheme, meta, told, local, session,
    setDevice: (on) => ((device.matches = on), listeners.device()),
    otherTab: (key, value) => {
      if (key === null) for (const k of Object.keys(local)) delete local[k];
      else local[key] = value;
      listeners.storage({ key });
    },
  };
}
const shown = (p) => [p.theme.get(), p.theme.resolved(), p.theme.system(), p.meta.content];

test("with no choice the page follows the device, also when it changes", () => {
  const p = open({ dark: true });
  assert.deepEqual(shown(p), ["system", "dark", "dark", "light dark"]);
  p.setDevice(false);
  assert.deepEqual(shown(p), ["system", "light", "light", "light dark"]);
  assert.deepEqual(p.told, [["bap:theme", { choice: "system", theme: "light", system: "light" }]]);
});

test("a choice is in force at once, told, kept for the next page, and can be taken back", () => {
  const p = open({ dark: false });
  p.theme.set("dark");
  assert.deepEqual(shown(p), ["dark", "dark", "light", "dark"]);
  assert.deepEqual(p.told, [["bap:theme", { choice: "dark", theme: "dark", system: "light" }]]);
  assert.deepEqual(shown(open({ local: p.local })), ["dark", "dark", "light", "dark"]);
  p.theme.set("system");
  assert.deepEqual(p.local, {});
  assert.deepEqual(shown(p), ["system", "light", "light", "light dark"]);
  // Something else in the storage is no choice.
  assert.deepEqual(shown(open({ local: { "bap-theme": "purple" } })), ["system", "light", "light", "light dark"]);
});

test("a theme in the address is for that tab, on its next pages too, until a choice is made there", () => {
  const local = { "bap-theme": "dark" };
  const p = open({ search: "?q=1&theme=light", local });
  assert.deepEqual(shown(p), ["light", "light", "light", "light"]);
  assert.deepEqual(local, { "bap-theme": "dark" }, "the choice of the browser is as it was");
  const next = open({ local, session: p.session });
  assert.equal(next.theme.get(), "light");
  assert.equal(open({ search: "?theme=system", local, session: { ...p.session }, dark: true }).theme.get(), "system");
  assert.equal(open({ local }).theme.get(), "dark", "another tab");
  next.theme.set("dark");
  assert.deepEqual([next.theme.get(), next.session], ["dark", {}]);
  assert.equal(open({ search: "?theme=purple", local }).theme.get(), "dark");
});

test("a choice made in another tab is taken over, and so is storage that was emptied", () => {
  const p = open();
  p.otherTab("bap-theme", "dark");
  assert.deepEqual(shown(p), ["dark", "dark", "light", "dark"]);
  p.otherTab("something else", "x");
  assert.equal(p.told.length, 1, "nothing of the theme changed");
  p.otherTab(null);
  assert.deepEqual(shown(p), ["system", "light", "light", "light dark"]);
  assert.equal(p.told.length, 2);
});
