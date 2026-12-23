// The language model controls of the step form: Test connection under the connection fields, a sign-in row under the
// field that chooses how to sign in, and the dialog that signs in through the browser. They are not fields of the
// config: the form asks for them through the hook in fields.js (o.extra), and this file answers for a language model
// block of a filter or an annotator only.
//
// What is sent: a test names a step and a module, a sign-in names a provider, a finish carries what the person pasted.
// What was pasted goes to the program and nowhere else: it is not written to the page, the address bar, storage or the
// console, and the box is emptied when the dialog closes. Every sentence comes from labels.json (the "llm" section).

import { ApiError, api } from "../api.js";
import { waitWords } from "../format.js";
import { DEFAULT_WAIT_SECONDS, SIGNIN_AUTH, blockOf, drawnFields, entryFor, expired, finishNote, modelChoices, modelsRetry, newestOnly, reopenable, safeLink, signinError, signoutNote, splitTime, testAnchor, testError, testGate, testResult } from "../llmmodel.js";
import { fill, loadLabels } from "../store.js";
import { announce, h, icon, timeEl, uid } from "./core.js";

/**
 * Makes the hook for one page. o: { words (labels.llm), context(index) -> what the page knows about the step drawn at
 * that place: { id, isNew, state, position, answering, rev, readOnly (the bar's sentence while the config cannot be
 * written, else "") } or null, subscribe(fn) (the page tells fn when
 * the program's state changed), labelOf(key) (the label the form shows for a setting, by its schema key), order(blockKey)
 * (labels.order of a block) }. Returns { extra, arrange }, which go in the form's options under those names.
 */
export function createLLM(o) {
  const { words, context } = o;
  const tests = new Map(); // "stepId|module" -> { running, result: { ok, text, detail }, rev }
  const wait = { until: 0 };
  const sg = { state: "idle", providers: [], models: { state: "idle", list: [], at: 0 } };
  let lastNote = null; // { provider, ok, text, detail }: what the last sign-in or sign-out said, kept here so a redrawn row shows it
  const listeners = new Set();
  let lastStep = null;
  let timer = null;

  const changed = () => {
    for (const fn of [...listeners]) if (fn() === false) listeners.delete(fn);
  };
  /** Registers an element's redraw. It is dropped once the element has left the page. */
  function follow(el, fn) {
    const born = Date.now();
    let seen = false;
    listeners.add(() => {
      if (el.isConnected) seen = true;
      else if (seen || Date.now() - born > 3000) return false;
      fn();
      return true;
    });
  }
  if (o.subscribe) o.subscribe(changed);

  const waitLeft = () => Math.max(0, Math.ceil((wait.until - Date.now()) / 1000));
  function startTimer() {
    if (timer) return;
    timer = globalThis.setInterval(() => {
      changed();
      if (!waitLeft()) {
        globalThis.clearInterval(timer);
        timer = null;
      }
    }, 1000);
  }

  // ---------- The sign-in state, as the program says it ----------

  // Only the newest answer counts: one that was sent before a sign-out and comes back after it is dropped.
  const readStatus = newestOnly(() => api.llmSignin());
  async function loadStatus() {
    sg.state = "loading";
    const r = await readStatus();
    if (r.stale) return;
    if (r.ok) {
      sg.providers = r.value && Array.isArray(r.value.providers) ? r.value.providers : [];
      sg.state = "ok";
    } else sg.state = "error"; // nothing is drawn as signed in or out without the program's answer
    changed();
  }

  function setNote(provider, ok, text, detail) {
    lastNote = provider ? { provider, ok, text, detail: detail || "" } : null;
    changed();
  }

  /** The line of a result or a note: an icon, the sentence, and the program's own line as muted detail under it. */
  function sentence(ok, text, detail) {
    return [icon(ok ? "check" : "alert"), h("div", { class: "ui-llm-said" }, h("span", null, text), detail ? h("p", { class: "muted ui-llm-detail" }, detail) : null)];
  }

  function startWait(seconds) {
    wait.until = Date.now() + seconds * 1000;
    startTimer();
  }

  async function loadModels() {
    const m = sg.models;
    if (m.state === "loading" || Date.now() - m.at < 15000) return;
    m.state = "loading";
    m.at = Date.now();
    try {
      const answer = await api.llmModels("chatgpt");
      m.list = modelChoices(answer && answer.models);
      m.state = "ok";
    } catch (err) {
      // Not shown: the field still takes a typed name. It is asked again later, not at every draw.
      const again = modelsRetry(err);
      m.state = "idle";
      m.at = Date.now() - 15000 + again.afterMs;
      if (again.refresh) loadStatus();
    }
    changed();
  }

  const entryOf = (opts) => entryFor(sg.providers, opts.sibling ? opts.sibling("Auth") : undefined, opts.sibling ? opts.sibling("Provider") : undefined);

  // ---------- Test connection ----------

  function testControl(b) {
    const t = words.test;
    const id = uid("llmtest");
    const btn = h("button", { type: "button", class: "btn ui-keep-on ui-llm-test", "aria-describedby": id + "-h" }, icon("model"), h("span", { class: "ui-llm-label" }, t.button));
    const hint = h("p", { class: "hint", id: id + "-h" });
    const result = h("div", { class: "ui-llm-result", id: id + "-r", "aria-live": "polite" });
    const box = h("div", { class: "ui-llm ui-llm-testbox" }, btn, hint, result);
    const label = btn.querySelector(".ui-llm-label");
    const ctx0 = context(b.index);
    if (ctx0 && lastStep !== null && lastStep !== ctx0.id) for (const [k, v] of tests) if (!v.running) tests.delete(k);
    if (ctx0) lastStep = ctx0.id;

    const keyOf = (c) => c.id + "|" + b.module;
    const gateOf = (c) => testGate({ isNew: c.isNew, state: c.state, position: c.position, answering: c.answering, waitLeft: waitLeft() }, words);
    // What is drawn is touched only when it changes: the result line is a live region, and the page draws on every tick.
    const drawn = { label: null, hint: null, result: null };
    function render() {
      const c = context(b.index);
      if (!c) return;
      const st = tests.get(keyOf(c));
      const left = waitLeft();
      const gate = gateOf(c);
      const running = !!(st && st.running);
      const text = running ? t.busy : t.button;
      if (drawn.label !== text) {
        drawn.label = text;
        label.textContent = text;
      }
      if (running) btn.setAttribute("aria-busy", "true");
      else btn.removeAttribute("aria-busy");
      btn.disabled = gate.disabled && !running;
      const why = running ? "" : gate.kind === "wait" ? fill(t.wait, { wait: waitWords(left) }) : gate.reason || "";
      if (drawn.hint !== why) {
        drawn.hint = why;
        hint.textContent = why;
        hint.hidden = !why;
      }
      const show = st && st.result && st.rev === c.rev && !running ? st.result : null;
      const key = show ? [show.ok, show.text, show.detail].join("\u0000") : running ? drawn.result : "";
      if (drawn.result !== key) {
        drawn.result = key;
        if (show) result.replaceChildren(...sentence(show.ok, show.text, show.detail));
        else result.replaceChildren();
      }
      if (!running) result.setAttribute("data-state", show ? (show.ok ? "ok" : "failed") : "");
    }

    btn.addEventListener("click", async () => {
      const c = context(b.index);
      if (!c) return;
      const key = keyOf(c);
      const cur = tests.get(key);
      if (cur && cur.running) return;
      if (gateOf(c).disabled) return;
      const previous = cur && cur.rev === c.rev ? cur.result : null;
      tests.set(key, { running: true, rev: c.rev, result: null });
      changed();
      let next = null;
      try {
        const [reply, labels] = await Promise.all([api.llmTest(c.position, b.module), loadLabels().catch(() => null)]);
        next = testResult(reply, words, labels && labels.causes);
        startWait(DEFAULT_WAIT_SECONDS); // the program lets one test through every 10 seconds: say so before it has to refuse
      } catch (err) {
        const e = err instanceof ApiError ? testError(err, words) : { text: t.errors.unreachable, detail: "" };
        if (e.wait) {
          startWait(e.wait);
          announce(fill(t.waitSaid, { wait: waitWords(e.wait) }));
          next = previous; // a refusal is not a result: the earlier line stays
        } else next = { ok: false, text: e.text, detail: e.detail };
      }
      tests.set(key, { running: false, result: next, rev: c.rev });
      changed();
    });

    follow(box, render);
    render();
    return box;
  }

  // ---------- The sign-in row ----------

  function signinRow(el, opts) {
    const s = words.signin;
    const readOnly = () => {
      const c = opts.index === undefined ? null : context(opts.index);
      return c && c.readOnly ? c.readOnly : "";
    };
    const id = uid("llmsign");
    const state = h("p", { class: "ui-llm-state", id: id + "-s" });
    const btn = h("button", { type: "button", class: "btn ui-keep-on ui-llm-signin", "aria-describedby": id + "-s" });
    const hint = h("p", { class: "hint", id: id + "-h" });
    const note = h("div", { class: "ui-llm-note", "aria-live": "polite" });
    const row = h("div", { class: "ui-llm ui-llm-row", hidden: true }, h("div", { class: "ui-llm-line" }, state, btn), hint, note);
    let busy = "";
    let mode = ""; // "retry" while the row only offers to read the sign-in state again
    const drawn = {};
    const once = (name, key, fn) => {
      if (drawn[name] !== key) {
        drawn[name] = key;
        fn();
      }
    };

    function render() {
      const entry = entryOf(opts);
      const wantsSignin = !!opts.sibling && opts.sibling("Auth") === SIGNIN_AUTH;
      const unread = !entry && wantsSignin && (sg.state === "error" || (mode === "retry" && sg.state === "loading"));
      row.hidden = !entry && !unread;
      if (row.hidden) {
        mode = "";
        return;
      }
      if (unread) {
        mode = "retry";
        row.removeAttribute("data-provider");
        const loading = sg.state === "loading";
        once("state", "unread", () => {
          state.replaceChildren(icon("alert"), h("span", null, s.stateError));
          state.setAttribute("data-signed", "unread");
        });
        once("btn", "retry", () => {
          btn.textContent = s.tryAgain;
        });
        btn.disabled = false; // reading the state writes nothing
        if (loading) btn.setAttribute("aria-busy", "true");
        else btn.removeAttribute("aria-busy");
        btn.setAttribute("aria-describedby", id + "-s");
        once("hint", "", () => {
          hint.textContent = "";
          hint.hidden = true;
        });
        once("note", "", () => note.replaceChildren());
        return;
      }
      mode = "";
      row.setAttribute("data-provider", entry.provider);
      const signed = entry.signedIn === true;
      once("state", "n|" + signed, () => {
        state.replaceChildren(icon(signed ? "check" : "lock"), h("span", null, signed ? s.signedIn : s.signedOut));
        state.setAttribute("data-signed", signed ? "in" : "out");
      });
      const noClient = !signed && entry.clientConfigured === false;
      // Signing in and out write the token file: both stay off while the config folder cannot be written.
      const off = readOnly();
      btn.disabled = !!off || (noClient && !busy);
      const text = busy === "out" ? s.signingOut : busy === "in" ? s.starting : signed ? s.signOutButton : s.signInButton;
      once("btn", "n|" + text, () => {
        btn.textContent = text;
      });
      if (busy) btn.setAttribute("aria-busy", "true");
      else btn.removeAttribute("aria-busy");
      const why = off || (noClient ? s.noClient : "");
      btn.setAttribute("aria-describedby", why ? id + "-s " + id + "-h" : id + "-s");
      once("hint", why, () => {
        hint.textContent = why;
        hint.hidden = !why;
      });
      const shown = lastNote && lastNote.provider === entry.provider ? lastNote : null;
      once("note", shown ? [shown.ok, shown.text, shown.detail].join("\u0000") : "", () => {
        if (shown) note.replaceChildren(...sentence(shown.ok, shown.text, shown.detail));
        else note.replaceChildren();
      });
    }

    btn.addEventListener("click", async () => {
      if (mode === "retry") {
        if (sg.state !== "loading") {
          const again = loadStatus();
          render();
          await again;
          render();
        }
        return;
      }
      const entry = entryOf(opts);
      if (!entry || busy || readOnly()) return;
      setNote(null);
      if (entry.signedIn) {
        busy = "out";
        render();
        try {
          const n = signoutNote(await api.llmSignout(entry.provider), words);
          setNote(entry.provider, true, n.text, n.detail);
        } catch (err) {
          setNote(entry.provider, false, signinError(err, words).text);
        }
        busy = "";
        sg.models = { state: "idle", list: [], at: 0 };
        await loadStatus();
        render();
        return;
      }
      const pending = reopenable(entry, Date.now());
      if (pending) {
        dialog(entry.provider, pending, btn, { reopened: true, done: afterFinish, module: opts.module, readOnly });
        return;
      }
      busy = "in"; // a pending sign-in that has run out is not reopened: a new one is started
      render();
      try {
        const reply = await api.llmSigninStart(entry.provider);
        busy = "";
        render();
        dialog(entry.provider, reply, btn, { done: afterFinish, module: opts.module, readOnly });
      } catch (err) {
        busy = "";
        render();
        setNote(entry.provider, false, signinError(err, words).text);
      }
    });

    function afterFinish(provider, reply) {
      const n = finishNote(provider, reply, words, fill);
      if (n.models) sg.models = { state: "ok", list: modelChoices(reply.models), at: Date.now() };
      setNote(provider, true, n.text, n.detail);
      loadStatus();
    }

    const prev = el.refreshNote;
    el.refreshNote = () => {
      if (prev) prev();
      render();
    };
    follow(row, render);
    if (sg.state === "idle") loadStatus();
    render();
    return row;
  }

  // ---------- The model field's choices (what a ChatGPT sign-in returned) ----------

  function modelList(el, opts) {
    const id = uid("llmmodels");
    const list = h("datalist", { id });
    const input = el.querySelector("input");
    function render() {
      const entry = entryOf(opts);
      const on = entry && entry.provider === "chatgpt" && entry.signedIn === true;
      if (on && sg.models.state === "idle") loadModels();
      const choices = on ? sg.models.list : [];
      list.replaceChildren(...choices.map((c) => h("option", { value: c.value }, c.label)));
      if (input) {
        if (choices.length) input.setAttribute("list", id);
        else input.removeAttribute("list");
      }
    }
    const prev = el.refreshNote;
    el.refreshNote = () => {
      if (prev) prev();
      render();
    };
    follow(list, render);
    if (sg.state === "idle") loadStatus();
    render();
    return list;
  }

  // ---------- The dialog ----------

  /** The Sign in button of this provider's row that is on the page now: the one that opened a dialog can be redrawn away. */
  function openerOf(anchor, provider) {
    if (anchor && anchor.isConnected) return anchor;
    const buttons = [...document.querySelectorAll(".ui-llm-signin")];
    return buttons.find((b) => !b.closest("[hidden]") && b.closest(".ui-llm-row") && b.closest(".ui-llm-row").getAttribute("data-provider") === provider) || null;
  }

  function dialog(provider, reply, anchor, opts) {
    if (document.querySelector("dialog.ui-llm-dialog")) return null; // one dialog at a time
    const s = words.signin;
    const name = words.providers[provider] || provider;
    const tid = uid("llmdlg");
    const dlg = h("dialog", { class: "overlay ui-llm-dialog", "aria-labelledby": tid });
    const body = h("div", { class: "ui-llm-dialog-body" });
    const closeBtn = h("button", { type: "button", class: "btn btn-quiet" }, icon("x"), s.close);
    dlg.append(h("div", { class: "ui-llm-dialog-head" }, h("h2", { id: tid }, fill(s.title, { provider: name })), closeBtn), body);
    // The program's notice names a config option, which is never shown outside the YAML view: this sentence names the same
    // setting by the label the form shows for it.
    const noticeText = () => fill(s.notice, { setting: o.labelOf("LLMSignIn.BackgroundUse"), group: o.labelOf(opts.module === "annotate" ? "LLMAnnotator.SignIn" : "LLMFilter.SignIn") });
    let current = reply;
    let input = null;
    let working = false;
    let restarting = false;
    let expiryTimer = null;
    let showFail = null;

    const stopExpiry = () => {
      if (expiryTimer) globalThis.clearTimeout(expiryTimer);
      expiryTimer = null;
    };
    function close() {
      if (dlg.open) dlg.close();
    }
    closeBtn.addEventListener("click", close);
    dlg.addEventListener("close", () => {
      stopExpiry();
      if (input) input.value = "";
      dlg.remove();
      const back = openerOf(anchor, provider);
      if (back) back.focus();
      loadStatus();
    });

    /** What takes the focus after the dialog is drawn: the link to the sign-in page, or the box when there is none. */
    const firstTarget = (parts) => (parts.link ? parts.stepOne.querySelector("a") : input);

    // Editing can go off while the dialog is open. A sign-in writes the token file, so nothing is sent then: the dialog
    // says why, in the bar's words.
    const off = () => (opts.readOnly ? opts.readOnly() : "");

    async function restart(btn) {
      if (restarting) return;
      if (off()) {
        showFail({ text: off(), again: false });
        return;
      }
      restarting = true;
      btn.disabled = true;
      btn.setAttribute("aria-busy", "true");
      try {
        current = await api.llmSigninStart(provider);
        const parts = draw();
        const target = firstTarget(parts);
        if (dlg.open && target) target.focus();
      } catch (e) {
        btn.disabled = false;
        btn.removeAttribute("aria-busy");
        showFail({ ...signinError(e, words), again: false });
      }
      restarting = false;
    }
    const againButton = () => {
      const again = h("button", { type: "button", class: "btn" }, icon("retry"), s.startAgain);
      again.addEventListener("click", () => restart(again));
      return again;
    };

    function draw() {
      stopExpiry();
      const link = safeLink(current.url);
      const id = uid("llmin");
      const stepOne = h("li", { class: "ui-llm-step" });
      if (link) {
        stepOne.append(
          h("a", { class: "ui-llm-link", href: link.href, target: "_blank", rel: "noopener noreferrer" }, s.stepOneLink, icon("external")),
          " ",
          h("span", { class: "muted ui-llm-host" }, fill(s.linkHost, { host: link.host })),
        );
      } else stepOne.append(h("span", null, s.noLink));
      const stepTwo = h("li", { class: "ui-llm-step", tabindex: "-1" }, h("strong", null, s.stepTwo + ". "), h("span", null, s.instructions[provider] || ""));
      input = h("input", { class: "input mono", id, type: "text", autocomplete: "off", autocapitalize: "none", spellcheck: "false", "aria-describedby": id + "-h" });
      const err = h("div", { class: "ui-llm-err", id: id + "-e", "aria-live": "polite" });
      const finish = h("button", { type: "submit", class: "btn btn-primary" }, s.finish);
      const form = h("form", { class: "ui-llm-form", novalidate: true }, h("div", { class: "field" }, h("label", { for: id }, (s.inputLabel[provider] || s.stepThree)), input, h("p", { class: "hint", id: id + "-h" }, s.inputHint), err), h("div", { class: "ui-llm-actions" }, finish));
      const stepThree = h("li", { class: "ui-llm-step" }, h("strong", null, s.stepThree + "."), form);
      const [before, after] = splitTime(s.expires);
      // The line under the steps. Once the time has passed it offers Start again and Finish is off; it is drawn again
      // at that moment, not only when the dialog is drawn.
      const when = h("div", { class: "ui-llm-expires" });
      const paintWhen = () => {
        const gone = expired(current.expiresAt, Date.now());
        finish.disabled = gone || working;
        if (gone) when.replaceChildren(icon("clock"), h("span", null, s.expiredLine), againButton());
        else {
          when.replaceChildren(icon("clock"), h("span", null, before, timeEl(current.expiresAt, { form: "full" }), after));
          const left = Date.parse(current.expiresAt) - Date.now();
          expiryTimer = globalThis.setTimeout(paintWhen, Math.min(left + 50, 2147483647));
        }
      };
      paintWhen();
      const notice = current.notice ? [h("p", { class: "ui-llm-notice" }, icon("info"), h("span", null, noticeText()))] : [];
      body.replaceChildren(...notice, h("ol", { class: "ui-llm-steps" }, stepOne, stepTwo, stepThree), when);

      const fail = (e) => {
        err.replaceChildren(icon("alert"), h("span", null, e.text));
        input.setAttribute("aria-invalid", "true");
        input.setAttribute("aria-describedby", id + "-e " + id + "-h");
        if (e.again) err.append(againButton());
      };
      showFail = fail;
      form.addEventListener("submit", async (event) => {
        event.preventDefault();
        if (working || expired(current.expiresAt, Date.now())) return;
        const text = input.value.trim();
        err.replaceChildren();
        input.removeAttribute("aria-invalid");
        if (off()) {
          fail({ text: off() });
          return;
        }
        if (!text) {
          fail({ text: s.errors.bad_input });
          input.focus();
          return;
        }
        working = true;
        finish.setAttribute("aria-busy", "true");
        finish.textContent = s.finishing;
        try {
          const done = await api.llmSigninFinish(current.id, text);
          working = false;
          input.value = "";
          close();
          if (opts.done) opts.done(provider, done);
        } catch (e) {
          working = false;
          finish.removeAttribute("aria-busy");
          finish.textContent = s.finish;
          const said = signinError(e, words);
          if (!said.paste) input.value = "";
          fail(said);
          if (said.again) err.querySelector("button").focus();
          else input.focus();
        }
      });
      return { stepOne, stepTwo, link };
    }

    const parts = draw();
    document.body.append(dlg);
    dlg.showModal();
    const target = opts.reopened ? parts.stepTwo : firstTarget(parts);
    if (target) target.focus();
    return dlg;
  }

  return {
    // The line about the other providers' groups goes in by arrange; a field gets its control here.
    extra(f, el, opts) {
      const b = blockOf(f.path);
      if (!b) return null;
      const block = (b.module === "filter" ? "Filter" : "Annotate") + ".LLM";
      if (b.key === testAnchor(o.order(block), words.connection)) return testControl(b);
      if (b.key === "Auth") return signinRow(el, { ...opts, module: b.module, index: b.index });
      if (b.key === "Model") return modelList(el, opts);
      return null;
    },
    /**
     * The form's choice of what to draw for a language model block: { fields, note } (see drawnFields in llmmodel.js), where
     * note is { at, text }. Other blocks are drawn whole. heldPaths are the settings of the step that hold a typed value, showing
     * what the block's controls show now (config path as JSON -> value): the groups follow what the person sees, saved or not.
     */
    arrange(block, fields, heldPaths, showing) {
      if (block.module !== "LLM") return { fields, note: null };
      const drawn = drawnFields(fields, words.groups, heldPaths, showing);
      return { fields: drawn.fields, note: drawn.note ? { at: drawn.note.at, text: words.otherGroups } : null };
    },
  };
}
