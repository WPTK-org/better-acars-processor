// The pieces of the Settings page: This device (the theme), every program setting by group, the time zone list, the
// digest's receivers, Set at start, and Login and access. Like fields.js it sends nothing about the draft: the events that
// bubble say what the person did, and the page decides.
//
//   bap:ops              { field, ops, value }   a setting changed (from fields.js, and from the time zone list)
//   bap:revert           { field }               "Revert" on a setting that differs from the running config
//   bap:receiver-add     { module }              Add receiver
//   bap:receiver-delete  { module }              Delete receiver
//
// Login and access is not part of the draft: it talks to /api/password and /api/access itself, through the `api` it is given.
// Every sentence comes from labels.json (settings, labels, hints); text goes in through textContent only.

import { sourceDown, sourceUp, sourceWords, fill } from "../store.js";
import { accessErrorText, boxOutcome, labelsFor, removesCurrentHost, zoneChoices, zoneMatches, zoneOps, zoneResetOps, zoneText } from "../settingsmodel.js";
import { accountAttrs, announce, emit, h, icon, timeEl, uid, vh } from "./core.js";
import { fieldEl } from "./fields.js";

const pathKey = (path) => JSON.stringify(path);

/** A group of the page: a section with a stable id (the list of groups links to it) and a heading. */
export function group(id, title, ...kids) {
  const hid = "set-" + id + "-h";
  return h("section", { class: "ui-settings-group", id: "set-" + id, "aria-labelledby": hid }, h("h2", { id: hid }, title), ...kids);
}

// ---------- This device ----------

/** The theme: System, Light or Dark. It acts at once and is kept in this browser only (theme.js); it is never a draft change. */
export function themeChoice(labels) {
  const T = globalThis.bapTheme;
  const w = labels.settings.device;
  if (!T) return null;
  const name = uid("theme");
  const sysWord = h("span");
  const inputs = {};
  const opt = (value, ...label) => {
    const id = uid("th");
    inputs[value] = h("input", { type: "radio", name, id, value });
    inputs[value].addEventListener("change", () => T.set(value));
    return h("label", { for: id }, inputs[value], h("span", null, ...label));
  };
  const fs = h(
    "fieldset",
    { class: "ui-fs field ui-theme" },
    h("legend", { class: "label" }, w.theme),
    h("div", { class: "ui-choices" }, opt("system", w.system + " ", sysWord), opt("light", w.light), opt("dark", w.dark)),
    h("p", { class: "hint" }, w.hint),
  );
  const sync = () => {
    sysWord.textContent = fill(w.currently, { theme: T.system() });
    const c = T.get();
    for (const [v, input] of Object.entries(inputs)) input.checked = v === c;
  };
  sync();
  // One listener per choice on the page: a choice that a redraw took off the page drops its own.
  const onTheme = () => {
    if (!fs.isConnected) {
      document.removeEventListener("bap:theme", onTheme);
      return;
    }
    sync();
  };
  document.addEventListener("bap:theme", onTheme);
  return fs;
}

// ---------- The time zone ----------

/**
 * The time zone: a list of the zones the browser knows, by city, each with its offset now. Choosing one is a draft change;
 * it takes effect at Apply, and then every time on every page follows it. o: { labels, zone (the model's), now, readonly, supported }.
 * The element has refreshState(zone): the lines that say draft and running are made again and the list, its filter and its
 * place in the list stay, so a person who is using the list with the keyboard is not moved.
 */
export function zoneField(o) {
  const w = o.labels.settings.zone;
  let z = o.zone;
  const desc = { key: "Timezone", path: z.path, label: w.name, labelKey: z.labelKey, written: z.written, sendsto: false };
  const choices = zoneChoices(o.supported, o.now, z.value);
  const fid = uid("zf");
  const lid = uid("zl");
  const ro = !!o.readonly;
  const filter = h("input", { class: "input", id: fid, type: "search", enterkeyhint: "search", autocomplete: "off", spellcheck: "false", "aria-controls": lid, disabled: ro || null });
  const name = uid("zone");
  const list = h("ul", { class: "ui-zones", id: lid });
  const items = new Map();
  const radios = new Map();
  const offsetOf = (c) => (c && c.offset ? " \u00b7 " + c.offset : "");
  for (const c of choices) {
    const id = uid("z");
    const input = h("input", { type: "radio", name, id, value: c.zone, checked: c.zone === z.value ? true : null, disabled: ro || null });
    input.addEventListener("change", () => emit(fs, "bap:ops", { field: desc, ops: zoneOps(z, c.zone), value: c.zone }));
    radios.set(c.zone, input);
    const li = h("li", null, h("label", { for: id }, input, h("span", { class: "ui-zone-name" }, c.name), c.offset ? h("span", { class: "ui-zone-off" }, offsetOf(c)) : null));
    items.set(c.zone, li);
    list.append(li);
  }
  const none = h("p", { class: "muted", role: "status", hidden: true });
  filter.addEventListener("input", () => {
    const shown = new Set(zoneMatches(choices, filter.value).map((c) => c.zone));
    for (const [zone, li] of items) li.hidden = !shown.has(zone);
    none.hidden = shown.size > 0;
    none.textContent = shown.size ? "" : fill(w.none, { q: filter.value.trim() });
  });
  const nowEl = h("p", { class: "ui-zone-now" });
  const top = h("div", { class: "ui-zone-top" });
  const foot = h("div", { class: "ui-zone-foot" });
  const fs = h("fieldset", { class: "ui-fs field ui-zonefield", "data-key": z.path.join(".") }, h("legend", { class: "label" }, w.legend), top, h("div", { class: "field" }, h("label", { for: fid }, w.filter), filter), none, list, h("p", { class: "hint" }, w.hint), foot);
  // Away from the program's own zone (UTC): one quiet line with Reset, as every other setting has. Changed in the draft:
  // the running zone, with Revert.
  const drawLines = () => {
    const chosen = choices.find((c) => c.zone === z.value);
    top.replaceChildren(h("p", { class: "ui-zone-current" }, h("span", { class: "muted" }, z.changed ? w.draft : w.current), chosen ? chosen.name + offsetOf(chosen) : zoneText(z.value)), nowEl);
    const rows = [];
    if (!ro && z.value !== z.default) {
      rows.push(
        h(
          "p",
          { class: "ui-running ui-default" },
          h("span", null, h("span", { class: "muted" }, w.default), zoneText(z.default)),
          h("button", { type: "button", class: "btn btn-quiet ui-keep-on", onclick: () => emit(fs, "bap:ops", { field: desc, ops: zoneResetOps(z), value: z.default }) }, icon("undo"), w.reset, vh(" " + w.name)),
        ),
      );
    }
    if (!ro && z.changed) {
      rows.push(
        h(
          "p",
          { class: "ui-running" },
          h("span", null, h("span", { class: "muted" }, w.running), zoneText(z.running)),
          h("button", { type: "button", class: "btn btn-quiet ui-keep-on", onclick: (e) => emit(e.currentTarget, "bap:revert", { field: desc }) }, icon("undo"), w.revert, vh(" " + w.name)),
        ),
      );
    }
    foot.replaceChildren(...rows);
  };
  // The time in the running zone, so a person sees what the zone does. The page calls setNow as the program's clock moves.
  fs.setNow = (iso) => nowEl.replaceChildren(h("span", { class: "muted" }, w.now), timeEl(iso, { form: "full" }));
  fs.setNow(o.now);
  drawLines();
  fs.focusControl = () => {
    // The chosen zone, or the filter when the filter has hidden it.
    const c = list.querySelector("input:checked");
    if (c && c.closest("li") && !c.closest("li").hidden) c.focus();
    else filter.focus();
  };
  fs.refreshState = (next) => {
    const had = foot.contains(document.activeElement);
    z = next;
    desc.written = z.written;
    for (const [zone, input] of radios) input.checked = zone === z.value;
    drawLines();
    // The button that was pressed is gone: focus goes to the zone that is chosen now.
    if (had) fs.focusControl();
  };
  fs.setOff = (off) => {
    for (const c of fs.querySelectorAll("input, button:not(.ui-keep-on)")) c.disabled = !!(off || ro);
  };
  fs.current = () => z.value;
  // Scroll the chosen zone into the list's view once it is on the page.
  globalThis.requestAnimationFrame(() => {
    const c = list.querySelector("input:checked");
    if (c && c.closest("li")) list.scrollTop = c.closest("li").offsetTop - list.offsetTop - 8;
  });
  return fs;
}

// ---------- Sources ----------

/** One line saying what a source is doing now: the mark, the words. Nothing looks live while the program is not answering. */
export function sourceState(source, o = {}) {
  const up = sourceUp(source);
  const down = sourceDown(source);
  const words = sourceWords(source);
  if (o.offline) return h("p", { class: "ui-set-live", "data-source": source.key }, h("span", { class: "muted" }, o.lastKnown + " "), words);
  return h("p", { class: "ui-set-live" + (down ? " ui-bad" : ""), "data-source": source.key }, icon(up ? "check" : down ? "alert" : "minus"), words);
}

/**
 * The lines of the sources under root follow the status: each is made again, where it stands, when what it says has
 * changed (a count that grew, a connection that dropped). No box is touched, so it is safe under a person who is typing.
 * A source that is new or gone is the page's own redraw, after the read of the new config.
 */
export function refreshSources(root, sources, o = {}) {
  for (const line of root.querySelectorAll("[data-source]")) {
    const source = (sources || []).find((s) => s.key === line.getAttribute("data-source"));
    if (!source) continue;
    const next = sourceState(source, o);
    if (next.className !== line.className || next.textContent !== line.textContent) line.replaceWith(next);
  }
}

// ---------- The digest's receivers ----------

/** The receivers of the digest, as the receivers of a step: one block per module, Add receiver, Delete receiver. */
function receiversBlock(item, o) {
  const w = o.labels.settings.digest;
  const r = item.receivers;
  const id = uid("rcv");
  const ro = !!o.readonly;
  const fs = h("fieldset", { class: "ui-fs field ui-field ui-rows", "data-key": item.path, "data-type": "receivers", "aria-describedby": id + "-h", disabled: ro || null }, h("legend", { class: "label" }, w.receivers), h("p", { class: "hint", id: id + "-h" }, w.hint));
  const list = h("div", { class: "ui-set-rows" });
  if (!r.rows.length) list.append(h("p", { class: "muted ui-none" }, w.none));
  r.rows.forEach((row, i) => {
    const rid = uid("row");
    const title = fill(w.title, { n: i + 1, name: row.label });
    list.append(
      h(
        "fieldset",
        { class: "ui-fs ui-set-row", "aria-labelledby": rid },
        h("legend", { class: "visually-hidden" }, title),
        h("p", { class: "ui-set-row-head", id: rid, "aria-hidden": "true" }, title),
        row.fields.map((f) => fieldEl(f, o.fieldOptions(f))),
        ro ? null : h("div", { class: "ui-toolbar" }, h("button", { type: "button", class: "btn btn-quiet ui-set-del", onclick: (e) => emit(e.currentTarget, "bap:receiver-delete", { module: row.module }) }, icon("x"), w.delete, vh(" " + (i + 1) + ", " + row.label))),
      ),
    );
  });
  fs.append(list);
  if (!ro) {
    if (r.choices.length) {
      const sid = uid("rcv-add");
      const pick = h("select", { class: "select", id: sid }, r.choices.map((c) => h("option", { value: c.value }, c.label)));
      fs.append(
        h("div", { class: "field" }, h("label", { for: sid }, w.addWhich), pick),
        h("button", { type: "button", class: "btn ui-set-add", onclick: (e) => emit(e.currentTarget, "bap:receiver-add", { module: pick.value }) }, icon("plus"), w.add),
      );
    } else fs.append(h("p", { class: "hint" }, w.all));
    if (r.changed && o.hasDraft) {
      const field = { path: ["Digest", "Send"], key: "Send", label: w.receivers };
      fs.append(
        h(
          "p",
          { class: "ui-running" },
          h("span", null, h("span", { class: "muted" }, o.labels.settings.running), r.running.length ? r.running.join(", ") : o.labels.settings.nothing),
          h("button", { type: "button", class: "btn btn-quiet ui-keep-on", onclick: (e) => emit(e.currentTarget, "bap:revert", { field }) }, icon("undo"), o.labels.settings.revert, vh(" " + w.receivers)),
        ),
      );
    }
  }
  fs.current = () => r.rows.map((x) => x.module);
  fs.refreshNote = () => {};
  fs.setOff = (off) => {
    for (const c of fs.querySelectorAll("input, select, textarea, button:not(.ui-keep-on)")) c.disabled = !!(off || ro);
    fs.toggleAttribute("data-off", !!off);
  };
  return fs;
}

// ---------- The program's settings, by group ----------

/**
 * The groups of program settings. o: { labels, readonly, offline, status, now, supported, hasDraft, register(path, wrap) }.
 * Returns { groups: [{ id, title, el, reason }], zone } where reason is the line a group says its one reason in.
 */
export function programGroups(model, o) {
  const out = [];
  let zone = null;
  const fieldOptions = (f) => {
    return {
      labels: labelsFor(f, o.labels),
      readonly: o.readonly,
      sibling: () => undefined,
      register: (wrap, field) => o.register(field.path.join("."), wrap),
    };
  };
  const draw = (item) => {
    if (item.kind === "zone") {
      zone = zoneField({ labels: o.labels, zone: item.zone, now: o.now, readonly: o.readonly, supported: o.supported });
      o.register(item.path, zone);
      return zone;
    }
    if (item.kind === "receivers") {
      const el = receiversBlock(item, { ...o, fieldOptions });
      o.register(item.path, el);
      return el;
    }
    return fieldEl(item.field, fieldOptions(item.field));
  };
  for (const g of model.groups) {
    const reason = h("p", { class: "hint ui-set-why", hidden: true });
    const kids = [reason];
    let lastSection = null;
    let box = null;
    for (const item of g.items) {
      const el = draw(item);
      if (item.section) {
        if (!lastSection || lastSection.key !== item.section.key) {
          lastSection = item.section;
          const hid = uid("src");
          const live = (o.status && o.status.sources ? o.status.sources : []).find((s) => s.key === item.section.last);
          // A source the program does not use says so, and what would turn it on. Not from old news while it does not answer.
          const off = !live && g.id === "sources" && o.status && o.status.sources && !o.offline ? h("p", { class: "ui-set-live" }, icon("minus"), o.labels.settings.sources.off) : null;
          box = h("section", { class: "ui-set-sub", "aria-labelledby": hid }, h("div", { class: "ui-set-subhead" }, h("h3", { id: hid }, item.section.label), live ? sourceState(live, { offline: o.offline, lastKnown: o.lastKnown }) : off));
          kids.push(box);
        }
        box.append(el);
      } else {
        lastSection = null;
        kids.push(el);
        // More sources: what each is doing now, under the list that sets them up.
        if (g.id === "sources" && item.path.endsWith(".Additional")) {
          const extra = ((o.status && o.status.sources) || []).filter((s) => /^Additional\[/.test(s.key));
          if (extra.length) kids.push(h("ul", { class: "ui-set-livelist", "aria-label": o.labels.settings.sources.title }, extra.map((s) => h("li", null, h("span", { class: "ui-key" }, s.name), " ", sourceState(s, { offline: o.offline, lastKnown: o.lastKnown })))));
        }
      }
    }
    out.push({ id: g.id, title: g.title, el: group(g.id, g.title, kids), reason });
  }
  return { groups: out, zone };
}

// ---------- Set at start ----------

/** What the program was told when it started, read only: a name in words, the value, how it was set. */
export function startGroup(rows, labels) {
  const w = labels.settings.start;
  const list = h(
    "dl",
    { class: "ui-set-start" },
    rows.map((x) => [
      h("dt", null, x.label),
      h(
        "dd",
        null,
        h("span", { class: x.empty ? null : "ui-key" }, x.empty ? x.emptyText : x.value),
        h("span", { class: "hint ui-set-where" }, x.setBy),
        x.about ? h("span", { class: "hint" }, x.about) : null,
      ),
    ]),
  );
  return group("start", w.title, h("p", { class: "caption" }, w.caption), list);
}

// ---------- Login and access ----------

/** A line under a form that says what happened. It stays in the page, empty, so a screen reader hears what is put in it. */
function say(el, text, kind) {
  const mark = kind === "ok" ? "check" : "alert";
  el.replaceChildren(...(text ? [icon(mark), h("span", null, text)] : []));
  el.className = "ui-set-msg " + (!text ? "" : kind === "ok" ? "ui-set-said" : "field-error");
}

/** Runs an action with the button saying Saving while it works; the button says `after()` (else what it said) when it is done. */
export async function working(button, saving, action, after, stillOff) {
  const label = button.textContent;
  button.disabled = true;
  button.setAttribute("aria-busy", "true");
  button.textContent = saving;
  try {
    return await action();
  } finally {
    button.textContent = after ? after() : label;
    button.removeAttribute("aria-busy");
    // The group may have been switched off while the action ran: the button follows the group, not the end of the action.
    button.disabled = !!(stillOff && stillOff());
  }
}

/** Switches a group's controls off or on. A busy button is off for its own reason: `working` sets it when its action ends. */
export function setControlsOff(controls, off) {
  for (const c of controls) if (off || c.getAttribute("aria-busy") !== "true") c.disabled = !!off;
}

/**
 * Login and access: sign out, change the password, the allowed host names, the trusted proxies and the metrics token.
 * None of it goes through the draft: each takes effect at once, through /api/password and /api/access. It is on whenever
 * the program answers: a config file that cannot be written does not stop it, and the program says so when it cannot
 * write its login file (a 409 readonly answer, shown in words under the form).
 * o: { labels, api, view (the answer of GET /api/access), disabled, onView(view) (each answer, for the page), onSignedOut(), host }.
 * The element has setOff(off) and update(view): a later answer of GET /api/access. A list box that is not the person's takes
 * the new list; one that is focused or was changed since its last save is kept and marked "changed elsewhere", with Load.
 */
export function accessGroup(o) {
  const w = o.labels.settings.access;
  let view = o.view;
  const host = o.host !== undefined ? o.host : globalThis.location ? globalThis.location.hostname : "";
  const syncs = []; // what each part of the group does when the answer it shows has changed
  const syncAll = () => syncs.forEach((s) => s());
  const take = (answer) => {
    view = answer;
    if (o.onView) o.onView(view);
    syncAll();
  };
  const controls = []; // every control that is off while the program does not answer
  const reg = (el) => {
    controls.push(el);
    return el;
  };
  const kids = [h("p", { class: "caption" }, w.caption)];
  const off = !!o.disabled;
  let isOff = off; // the group's own state, which a button that was busy goes back to
  const work = (button, saving, action, after) => working(button, saving, action, after, () => isOff);

  // Sign out
  const out = reg(h("button", { type: "button", class: "btn", disabled: off || null }, w.signOut));
  const outSaid = h("p", { "aria-live": "polite", class: "ui-set-msg" });
  out.addEventListener("click", () =>
    work(out, o.labels.settings.saving, async () => {
      try {
        await o.api.logout();
        say(outSaid, w.signedOut, "ok");
        o.onSignedOut();
      } catch (err) {
        say(outSaid, accessErrorText(w, "signOut", err), "error");
      }
    }),
  );
  kids.push(h("div", { class: "field ui-set-line" }, out, h("p", { class: "hint" }, w.signOutHint), outSaid));

  // Change password
  const pw = w.password;
  const ids = { cur: uid("pw"), next: uid("pw"), again: uid("pw"), rule: uid("pw"), head: uid("pwh") };
  const input = (id, autocomplete, describe) => reg(h("input", { class: "input", id, type: "password", autocomplete, spellcheck: "false", "aria-describedby": describe || null, disabled: off || null }));
  const cur = input(ids.cur, "current-password");
  const next = input(ids.next, "new-password", ids.rule);
  const again = input(ids.again, "new-password", ids.rule);
  const pwSaid = h("p", { role: "status", class: "ui-set-msg" });
  const pwBtn = reg(h("button", { type: "submit", class: "btn btn-primary", disabled: off || null }, pw.button));
  // The account the password belongs to, for a password manager: the same field, with the same name, as the login page's.
  const account = h("input", accountAttrs());
  const form = h(
    "form",
    { class: "ui-fs field ui-set-form", novalidate: true, "aria-labelledby": ids.head },
    h("h3", { class: "label", id: ids.head }, pw.legend),
    account,
    h("div", { class: "field" }, h("label", { for: ids.cur }, pw.current), cur),
    h("div", { class: "field" }, h("label", { for: ids.next }, pw.new), next, h("p", { class: "hint", id: ids.rule }, pw.rule)),
    h("div", { class: "field" }, h("label", { for: ids.again }, pw.repeat), again),
    pwBtn,
    pwSaid,
  );
  // The boxes are emptied after a change and after a refusal alike: a password is not left on the page.
  const clearPasswords = () => {
    cur.value = next.value = again.value = "";
  };
  form.addEventListener("submit", (e) => {
    e.preventDefault();
    if (!cur.value || !next.value) return say(pwSaid, pw.errors.empty, "error");
    if (next.value !== again.value) return say(pwSaid, pw.errors.mismatch, "error");
    say(pwSaid, "", "ok");
    return work(pwBtn, o.labels.settings.saving, async () => {
      try {
        await o.api.password(cur.value, next.value);
        clearPasswords();
        say(pwSaid, pw.done, "ok");
        announce(pw.done);
      } catch (err) {
        clearPasswords();
        say(pwSaid, accessErrorText(w, "password", err), "error");
      }
    });
  });
  kids.push(form);

  // A list of lines saved to /api/access: allowed host names, trusted proxies.
  const linesForm = (name, fieldKey, always) => {
    const t = w[name];
    const id = uid(name);
    const area = reg(h("textarea", { class: "textarea", id, rows: "3", spellcheck: "false", "aria-describedby": id + "-h " + id + "-s", disabled: off || null }));
    const said = h("p", { role: "status", class: "ui-set-msg", id: id + "-s" });
    const btn = reg(h("button", { type: "submit", class: "btn", disabled: off || null }, t.button));
    let saved = [];
    const fill_ = () => {
      saved = (view[fieldKey] || []).map(String);
      area.value = saved.join("\n");
      area.rows = Math.max(3, saved.length + 1);
    };
    fill_();
    const hintEl = h("p", { class: "hint", id: id + "-h" });
    const drawHint = () => hintEl.replaceChildren(t.hint + (always ? " " + fill(t.always, { list: (view.alwaysAllowed || []).join(", ") }) : ""));
    drawHint();
    // Another tab or another person changed the list while this box was open: the box keeps what the person has, and says so.
    const marked = h("span");
    const load = reg(h("button", { type: "button", class: "btn btn-quiet", disabled: off || null }, w.load));
    // announce() says the sentence; the mark is not a live region of its own, so it is heard once.
    const mark = h("div", { class: "ui-set-msg", hidden: true }, marked, " ", load);
    load.addEventListener("click", () => {
      fill_();
      mark.hidden = true;
      area.focus();
    });
    // The list this box was last told about: the mark is said once for each new list, not for every answer.
    let told = null;
    syncs.push(() => {
      drawHint();
      const next = (view[fieldKey] || []).map(String);
      const what = boxOutcome({ text: area.value, saved, next, focused: !!globalThis.document && globalThis.document.activeElement === area });
      if (what === "update") fill_();
      if (what === "agree") saved = next;
      if (what !== "mark") {
        mark.hidden = true;
        told = null;
        return;
      }
      const key = next.join("\n");
      if (told === key) return;
      told = key;
      marked.textContent = t.changedElsewhere;
      mark.hidden = false;
      announce(t.changedElsewhere);
    });
    const f = h(
      "form",
      { class: "ui-fs field ui-set-form", novalidate: true },
      h("div", { class: "field" }, h("label", { for: id }, t.label), area, hintEl),
      mark,
      btn,
      said,
    );
    f.addEventListener("submit", (e) => {
      e.preventDefault();
      say(said, "", "ok");
      const lines = area.value.split("\n").map((x) => x.trim()).filter(Boolean);
      // The name this page is open at has to stay: the program would refuse, and the page can say so before it asks.
      const gone = fieldKey === "allowedHosts" ? removesCurrentHost(view, lines, host) : "";
      if (gone) return say(said, fill(t.errors.removes_current_host, { host: gone }), "error");
      return work(btn, o.labels.settings.saving, async () => {
        try {
          const answer = await o.api.setAccess({ [fieldKey]: lines });
          view = answer;
          fill_();
          mark.hidden = true;
          take(answer);
          say(said, t.saved, "ok");
        } catch (err) {
          say(said, accessErrorText(w, name, err), "error");
        }
      });
    });
    return f;
  };
  kids.push(linesForm("hosts", "allowedHosts", true));
  kids.push(linesForm("proxies", "trustedProxies", false));

  // The metrics token: made here, shown once, never again.
  const tk = w.token;
  const state = h("p", { class: "ui-secret-state" });
  const shown = h("div", { class: "field", hidden: true });
  const tokSaid = h("p", { role: "status", class: "ui-set-msg" });
  const make = reg(h("button", { type: "button", class: "btn", disabled: off || null }));
  const remove = reg(h("button", { type: "button", class: "btn btn-quiet", disabled: off || null }, tk.remove));
  const makeLabel = () => (view.metricsToken === "set" ? tk.replace : tk.make);
  const drawToken = () => {
    const set = view.metricsToken === "set";
    state.replaceChildren(h("span", { class: "muted" }, tk.state), set ? tk.set : tk.unset);
    make.textContent = makeLabel();
    remove.hidden = !set;
  };
  const change = (value, done) =>
    work(
      value === "new" ? make : remove,
      o.labels.settings.saving,
      async () => {
        try {
          const answer = await o.api.setAccess({ metricsToken: value });
          take(answer);
          drawToken();
          shown.replaceChildren();
          shown.hidden = true;
          if (answer && answer.token) {
            const tid = uid("tok");
            shown.replaceChildren(h("label", { for: tid }, tk.tokenLabel), h("input", { class: "input mono", id: tid, type: "text", readonly: true, value: answer.token, spellcheck: "false", autocomplete: "off" }), h("p", { class: "hint" }, tk.shown));
            shown.hidden = false;
            shown.querySelector("input").select();
          } else if (value === "remove") make.focus(); // the button that was pressed is gone
          say(tokSaid, done, "ok");
        } catch (err) {
          say(tokSaid, accessErrorText(w, "token", err), "error");
        }
      },
      // The button says what the token is now, not what it said when it was pressed.
      () => (value === "new" ? makeLabel() : tk.remove),
    );
  make.addEventListener("click", () => change("new", ""));
  remove.addEventListener("click", () => change("remove", tk.removed));
  drawToken();
  syncs.push(drawToken);
  kids.push(h("div", { class: "field ui-set-form" }, h("h3", { class: "label" }, tk.label), h("p", { class: "hint" }, tk.hint), state, h("div", { class: "ui-toolbar" }, make, remove), shown, tokSaid));

  const el = group("access", w.title, kids);
  el.setOff = (value) => {
    isOff = !!value;
    setControlsOff(controls, isOff);
  };
  el.update = (next) => {
    if (JSON.stringify(next) === JSON.stringify(view)) return;
    view = next;
    syncAll();
  };
  return el;
}
