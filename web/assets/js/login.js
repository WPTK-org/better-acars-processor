// The login page. It asks the program what to show: set the first password (with the setup code), log in, or say
// that setup is blocked. After a good answer it goes to `next` when that is a path of this site, else to /pipeline.

import { api, ApiError, safeNext } from "./api.js";
import { waitWords } from "./format.js";
import { announce, h, icon } from "./ui/core.js";
import { fill, loadLabels } from "./store.js";

const encoder = new TextEncoder();
const bytes = (s) => encoder.encode(s).length;

/** Where to go after the login: next from the address, but never back to the login page itself. */
export function destination(search) {
  const next = safeNext(new URLSearchParams(search).get("next"));
  const path = next.split(/[?#]/)[0];
  return path === "/login" ? "/pipeline" : next;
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
    words = (await loadLabels()).login;
  } catch {
    draw(h("div", { class: "notice notice-critical", role: "alert" }, icon("alert"), h("div", null, "The page could not load its words. Reload the page.")));
    return;
  }
  const next = () => destination(globalThis.location.search);
  const go = () => globalThis.location.assign(next());

  function showOffline(err) {
    const retry = h("button", { type: "button", class: "btn btn-primary", onclick: start }, words.buttons.retry);
    draw(
      h("h1", { id: "title", tabindex: "-1" }, words.title.checking),
      h("div", { class: "notice notice-critical", role: "alert" }, icon("alert"), h("div", null, errorText(words, err))),
      h("div", { class: "login-actions" }, retry),
    );
  }

  function showBlocked() {
    draw(h("h1", { id: "title", tabindex: "-1" }, words.title.blocked), h("p", null, words.intro.blocked));
    document.getElementById("title").focus();
  }

  // The form for setup (kind "setup") or login (kind "login").
  function showForm(kind) {
    const setup = kind === "setup";
    const code = h("input", { type: "text", autocomplete: "off", spellcheck: "false", autocapitalize: "characters", class: "mono" });
    const pw = passwordInput(setup ? "new-password" : "current-password");
    const again = passwordInput("new-password");
    const f = {
      code: setup ? field("code", words.fields.code.label, words.fields.code.hint, code) : null,
      pw: field("password", setup ? words.fields.new.label : words.fields.password.label, setup ? words.fields.new.hint : words.fields.password.hint, pw),
      again: setup ? field("repeat", words.fields.repeat.label, words.fields.repeat.hint, again) : null,
    };
    const summary = h("div", { class: "login-summary", id: "summary" });
    const button = h("button", { type: "submit", class: "btn btn-primary" }, setup ? words.buttons.setup : words.buttons.login);
    const form = h("form", { class: "login-form", novalidate: true }, f.code, f.pw, f.again, summary, h("div", { class: "login-actions" }, button));
    draw(h("h1", { id: "title", tabindex: "-1" }, setup ? words.title.setup : words.title.login), h("p", null, setup ? words.intro.setup : words.intro.login), form);

    let timer = null;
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
      button.disabled = true;
      timer = setInterval(() => {
        left -= 1;
        if (left <= 0) {
          clearInterval(timer);
          timer = null;
          button.disabled = false;
          summary.replaceChildren();
          return;
        }
        render();
      }, 1000);
    }

    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (button.disabled) return;
      clear();
      const password = pw.value;
      if (setup) {
        if (!code.value.trim()) return fail(f.code, words.errors.code_missing);
        if (bytes(password) < 12) return fail(f.pw, words.errors.password_short);
        if (bytes(password) > 256) return fail(f.pw, words.errors.password_long);
        if (again.value !== password) return fail(f.again, words.errors.mismatch);
      } else if (!password) {
        return fail(f.pw, words.errors.password_missing);
      }
      button.disabled = true;
      button.setAttribute("aria-busy", "true");
      try {
        if (setup) await api.setup(code.value.trim(), password);
        else await api.login(password);
        go();
        return;
      } catch (err) {
        button.removeAttribute("aria-busy");
        button.disabled = false;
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
            say(words.errors.already_set);
            return void setTimeout(start, 2500);
          case "setup_first":
            say(words.errors.setup_first);
            return void setTimeout(start, 2500);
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

  async function start() {
    draw(h("h1", { id: "title", tabindex: "-1" }, words.title.checking), h("p", { class: "caption", role: "status" }, "One moment."));
    let session;
    try {
      session = await api.session();
    } catch (err) {
      return showOffline(err);
    }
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
