// The login page. It asks the program what to show: set the first password (with the setup code), log in, or say
// that setup is blocked. After a good answer it goes to `next` when that is a path of this site, else to /pipeline.

import { api, ApiError, safeNext } from "./api.js";
import { waitWords } from "./format.js";
import { accountAttrs, announce, h, icon } from "./ui/core.js";
import { fill, loadLabels } from "./store.js";

const encoder = new TextEncoder();
const bytes = (s) => encoder.encode(s).length;

/** Where to go after the login: next from the address, but never back to the login page itself. */
export function destination(search) {
  const next = safeNext(new URLSearchParams(search).get("next"));
  const path = next.split(/[?#]/)[0];
  return path === "/login" ? "/pipeline" : next;
}

/** The document's title with its first part replaced by the heading: "Log in · name" becomes "Set a password · name". */
export function pageTitle(title, heading) {
  const at = title.indexOf(" · ");
  return at < 0 ? heading : heading + title.slice(at);
}

/** The button's words: its action, or "Please wait" while a request is out, so a button that is off always says why. */
export function buttonText(words, kind, busy) {
  if (busy) return words.buttons.busy;
  return kind === "setup" ? words.buttons.setup : words.buttons.login;
}

/** The sentence for an error, from labels.json. wait is the 429 wait in seconds. */
export function errorText(words, err) {
  const e = words.errors;
  if (!(err instanceof ApiError)) return fill(e.other, { status: "?" });
  if (err.code === "slow_down") return fill(e.slow_down, { wait: waitWords(err.retryAfter || 30) });
  if (e[err.code]) return fill(e[err.code], {});
  if (err.status === 0) return e.offline;
  return fill(e.other, { status: err.status });
}

// One field: a label above the input, a hint, and a place for its error.
function field(id, labelText, hintText, input) {
  input.id = id;
  input.classList.add("input");
  const hint = hintText ? h("p", { class: "hint", id: id + "-hint" }, hintText) : null;
  const error = h("p", { class: "field-error", id: id + "-error", hidden: true });
  const box = h("div", { class: "field" }, h("label", { for: id }, labelText), input, hint, error);
  const describe = [hint ? id + "-hint" : null, id + "-error"].filter(Boolean).join(" ");
  input.setAttribute("aria-describedby", describe);
  box.setError = (text) => {
    error.replaceChildren();
    error.hidden = !text;
    if (text) error.append(icon("alert"), text);
    if (text) box.setAttribute("data-invalid", "");
    else box.removeAttribute("data-invalid");
    if (text) input.setAttribute("aria-invalid", "true");
    else input.removeAttribute("aria-invalid");
  };
  return box;
}

function passwordInput(autocomplete) {
  return h("input", { type: "password", autocomplete, spellcheck: "false", autocapitalize: "none" });
}

async function main() {
  const root = document.getElementById("main");
  let words;
  const draw = (...kids) => root.replaceChildren(h("div", { class: "login" }, ...kids));
  try {
    const labels = await loadLabels();
    // The refusal of a name the program does not allow is worded once, in labels.json's top-level errors.
    words = { ...labels.login, errors: { host: labels.errors.host, ...labels.login.errors } };
  } catch {
    // shortcut: the one sentence that cannot come from labels.json, because labels.json is what failed to load.
    draw(h("div", { class: "notice notice-critical", role: "alert" }, icon("alert"), h("div", null, "The page could not load its words. Reload the page.")));
    return;
  }
  // Timers of the form being shown: a pending "ask again" and a wait's countdown. A new form or a new start cancels both.
  let again = null;
  let countdown = null;
  const cancelTimers = () => {
    if (again !== null) clearTimeout(again);
    if (countdown !== null) clearInterval(countdown);
    again = countdown = null;
  };
  const next = () => destination(globalThis.location.search);
  const go = () => globalThis.location.assign(next());

  function showOffline(err) {
    cancelTimers();
    const retry = h("button", { type: "button", class: "btn btn-primary", onclick: start }, words.buttons.retry);
    draw(
      h("h1", { id: "title", tabindex: "-1" }, words.title.checking),
      h("div", { class: "notice notice-critical", role: "alert" }, icon("alert"), h("div", null, errorText(words, err))),
      h("div", { class: "login-actions" }, retry),
    );
  }

  function showBlocked() {
    cancelTimers();
    draw(h("h1", { id: "title", tabindex: "-1" }, words.title.blocked), h("p", null, words.intro.blocked));
    document.getElementById("title").focus();
  }

  // The form for setup (kind "setup") or login (kind "login").
  function showForm(kind) {
    cancelTimers();
    announce("");
    const setup = kind === "setup";
    const code = h("input", { type: "text", autocomplete: "off", spellcheck: "false", autocapitalize: "characters", class: "mono" });
    const pw = passwordInput(setup ? "new-password" : "current-password");
    const repeat = passwordInput("new-password");
    const f = {
      code: setup ? field("code", words.fields.code.label, words.fields.code.hint, code) : null,
      pw: field("password", setup ? words.fields.new.label : words.fields.password.label, setup ? words.fields.new.hint : words.fields.password.hint, pw),
      again: setup ? field("repeat", words.fields.repeat.label, words.fields.repeat.hint, repeat) : null,
    };
    const summary = h("div", { class: "login-summary", id: "summary" });
    const button = h("button", { type: "submit", class: "btn btn-primary" }, buttonText(words, kind, false));
    // Not shown and not in the tab order: it tells a password manager which account the password belongs to.
    const account = h("input", accountAttrs());
    const form = h("form", { class: "login-form", novalidate: true }, account, f.code, f.pw, f.again, summary, h("div", { class: "login-actions" }, button));
    // The tab's name follows the heading: a first start is "Set a password", not "Log in".
    document.title = pageTitle(document.title, setup ? words.title.setup : words.title.login);
    draw(h("h1", { id: "title", tabindex: "-1" }, setup ? words.title.setup : words.title.login), h("p", null, setup ? words.intro.setup : words.intro.login), form);

    // aria-disabled, not disabled: a disabled button drops keyboard focus to the page when it is pressed with Space.
    const isBusy = () => button.getAttribute("aria-disabled") === "true";
    const setBusy = (on) => {
      if (on) button.setAttribute("aria-disabled", "true");
      else button.removeAttribute("aria-disabled");
    };
    const clear = () => {
      for (const box of [f.code, f.pw, f.again]) if (box) box.setError("");
      summary.replaceChildren();
    };
    const say = (text) => {
      summary.replaceChildren(h("div", { class: "notice notice-critical", role: "alert" }, icon("alert"), h("div", null, text)));
    };
    const fail = (box, text) => {
      box.setError(text);
      box.querySelector("input").focus();
    };

    // A wait after too many tries: said once to a screen reader, then counted down on screen only.
    function waitFor(seconds, text) {
      let left = Math.max(1, Math.ceil(seconds));
      const line = h("p", { class: "login-wait" });
      const render = () => {
        line.textContent = fill(words.errors.slow_down, { wait: waitWords(left) });
      };
      render();
      summary.replaceChildren(h("div", { class: "notice notice-critical" }, icon("alert"), h("div", null, line)));
      announce(text);
      setBusy(true);
      if (countdown !== null) clearInterval(countdown);
      countdown = setInterval(() => {
        left -= 1;
        if (left <= 0) {
          clearInterval(countdown);
          countdown = null;
          setBusy(false);
          summary.replaceChildren();
          announce(""); // the wait is over: what was said about it is not left in the live region
          return;
        }
        render();
      }, 1000);
    }

    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (isBusy()) return;
      clear();
      const password = pw.value;
      if (setup) {
        if (!code.value.trim()) return fail(f.code, words.errors.code_missing);
        if (bytes(password) < 12) return fail(f.pw, words.errors.password_short);
        if (bytes(password) > 256) return fail(f.pw, words.errors.password_long);
        if (repeat.value !== password) return fail(f.again, words.errors.mismatch);
      } else if (!password) {
        return fail(f.pw, words.errors.password_missing);
      }
      setBusy(true);
      button.setAttribute("aria-busy", "true");
      button.textContent = buttonText(words, kind, true);
      try {
        if (setup) await api.setup(code.value.trim(), password);
        else await api.login(password);
        go();
        return;
      } catch (err) {
        button.removeAttribute("aria-busy");
        button.textContent = buttonText(words, kind, false);
        setBusy(false);
        if (!(err instanceof ApiError)) return say(errorText(words, err));
        switch (err.code) {
          case "bad_code":
            return fail(f.code, words.errors.bad_code);
          case "password_short":
          case "password_long":
            return fail(f.pw, words.errors[err.code]);
          case "wrong":
            return fail(f.pw, words.errors.wrong);
          case "already_set":
          case "setup_first":
            // The page was drawn for the other state. Say so, and draw again for the right one; no typing in between.
            say(words.errors[err.code]);
            setBusy(true);
            again = setTimeout(start, 2500);
            return;
          case "setup_blocked":
            return showBlocked();
          case "slow_down":
            return waitFor(err.retryAfter || 30, errorText(words, err));
          default:
            return say(errorText(words, err));
        }
      }
    });
    document.getElementById("title").focus();
  }

  // The newest start is the only one that may draw: a second Try again, or the redraw timer firing while a Try again is
  // out, would otherwise draw the form twice and wipe what was typed in between.
  let latest = 0;
  async function start() {
    const mine = ++latest;
    cancelTimers();
    announce("");
    draw(h("h1", { id: "title", tabindex: "-1" }, words.title.checking), h("p", { class: "caption", role: "status" }, words.status.checking));
    let session;
    try {
      session = await api.session();
    } catch (err) {
      if (mine !== latest) return;
      return showOffline(err);
    }
    if (mine !== latest) return;
    switch (session && session.state) {
      case "in":
        return go();
      case "setup":
        return showForm("setup");
      case "login":
        return showForm("login");
      case "setup_blocked":
        return showBlocked();
      default:
        return showOffline(new ApiError(0, "offline", ""));
    }
  }
  await start();
}

if (typeof document !== "undefined" && document.body && document.body.dataset.page === "login") main();
