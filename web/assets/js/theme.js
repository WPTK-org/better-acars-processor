/* Theme choice. The CSS does the theming and does not depend on this file: tokens.css declares
   color-scheme: light dark on :root and gives every colour token two values with light-dark(), so with no script
   at all a page follows the device. This file only applies a person's override, by setting the content of
   <meta name="color-scheme"> to "light", "dark" or "light dark" (follow the device). tokens.css maps that content
   back to the color-scheme property, and light-dark(), native controls and scrollbars all follow it.

   The choice is a display preference of this browser, not a program setting: it is kept in localStorage
   ("bap-theme" = "light" | "dark", absent = follow the device), applies at once, and is never part of the draft.
   A stored choice is kept when the device later changes to match it. ?theme=dark, ?theme=light or ?theme=system on
   any page overrides the choice for that tab until it is closed, so a link can open a page in a named theme.

   Every page has, first in <head>:
     <meta name="color-scheme" content="light dark">
     <script src="../theme.js"></script>          (a plain script: not a module, not deferred, so there is no flash)
   It is a file, not an inline script, so the server can send a script-src 'self' policy.

   API: bapTheme.get() -> "system" | "light" | "dark" (the choice in force)
        bapTheme.set(choice)
        bapTheme.resolved() -> "light" | "dark" (what is showing)
        bapTheme.system() -> "light" | "dark" (what the device asks for, for a "System (currently dark)" label)
   Emits "bap:theme" on document, detail { choice, theme, system }, when any of the three changes: a call to set,
   a change of the device setting, or a change made in another tab. */
(function () {
  "use strict";
  var KEY = "bap-theme", TAB = "bap-theme-tab";
  var device = window.matchMedia("(prefers-color-scheme: dark)");
  var meta = document.querySelector('meta[name="color-scheme"]');
  if (!meta) { meta = document.createElement("meta"); meta.name = "color-scheme"; document.head.appendChild(meta); }
  // store is the name: a browser that blocks storage throws when window.localStorage is only read.
  function read(store, key) { try { return window[store].getItem(key); } catch (e) { return null; } }
  function write(store, key, value) { try { if (value === null) window[store].removeItem(key); else window[store].setItem(key, value); } catch (e) { /* storage blocked: the theme still applies to this page */ } }
  function pinned(v) { return v === "light" || v === "dark" ? v : null; }
  function stored() { return pinned(read("localStorage", KEY)) || "system"; }
  function system() { return device.matches ? "dark" : "light"; }
  var tab = null;
  (function () {
    var m = /[?&]theme=(dark|light|system)\b/.exec(location.search);
    if (m) write("sessionStorage", TAB, m[1]);
    var v = read("sessionStorage", TAB) || (m && m[1]);
    tab = v === "system" ? "system" : pinned(v);
  })();
  function choice() { return tab || stored(); }
  function resolved() { return pinned(choice()) || system(); }
  function apply() { meta.content = pinned(choice()) || "light dark"; }
  function tell() { document.dispatchEvent(new CustomEvent("bap:theme", { detail: { choice: choice(), theme: resolved(), system: system() } })); }
  apply();
  if (device.addEventListener) device.addEventListener("change", tell); else device.addListener(tell);
  window.addEventListener("storage", function (e) { if (e.key === KEY || e.key === null) { apply(); tell(); } });
  window.bapTheme = {
    get: choice,
    resolved: resolved,
    system: system,
    set: function (value) {
      write("localStorage", KEY, pinned(value));
      write("sessionStorage", TAB, null); tab = null;
      apply(); tell();
    },
  };
})();
