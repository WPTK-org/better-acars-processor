// A small document that behaves: events that bubble, focus that moves (with change, blur and focusout, as a browser sends
// them), selectors, dialogs and dataset. Enough to run a page script of the interface itself (page.mjs). fakedom.mjs is
// the smaller one, for a test that builds one piece of a page.

const attrOfData = (k) => "data-" + k.replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());

// ---------- Selectors: compounds of tag, #id, .class, [attr], [attr=value], :not(), :scope, :disabled and :checked, with " ", ">" and "," ----------

let scope = null; // what :scope means during one querySelector

const PIECES = [
  [/^:not\(([^)]*)\)/, (m) => {
    const inner = parseList(m[1]);
    return (e) => !inner.some((chain) => matchChain(e, chain));
  }],
  [/^:scope/, () => (e) => e === scope],
  [/^:(disabled|checked)/, (m) => (e) => !!e[m[1]]],
  [/^\[([\w-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]*)))?\]/, (m) => {
    const want = m[2] ?? m[3] ?? m[4];
    return (e) => (want === undefined ? e.hasAttribute(m[1]) : e.getAttribute(m[1]) === want);
  }],
  [/^\.([\w-]+)/, (m) => (e) => e.classList.contains(m[1])],
  [/^#([\w-]+)/, (m) => (e) => e.id === m[1]],
  [/^(\*|[\w-]+)/, (m) => (e) => m[1] === "*" || e.tagName === m[1].toUpperCase()],
];

function parseChain(text) {
  const chain = [];
  let cur = { child: false, tests: [] };
  for (let s = text.trim(); s; ) {
    const gap = /^[\s>]+/.exec(s);
    if (gap) {
      if (cur.tests.length) chain.push(cur);
      cur = { child: gap[0].includes(">"), tests: [] };
      s = s.slice(gap[0].length);
      continue;
    }
    const [re, make] = PIECES.find(([r]) => r.test(s)) || [];
    if (!re) throw new Error("the test document does not know the selector " + text);
    const m = re.exec(s);
    cur.tests.push(make(m));
    s = s.slice(m[0].length);
  }
  chain.push(cur);
  return chain;
}
const parseList = (s) => s.split(/,(?![^(]*\))/).map(parseChain);

function matchChain(e, chain, i = chain.length - 1) {
  if (!chain[i].tests.every((t) => t(e))) return false;
  if (i === 0) return true;
  for (let p = e.parentElement; p; p = p.parentElement) {
    if (matchChain(p, chain, i - 1)) return true;
    if (chain[i].child) return false;
  }
  return false;
}

// ---------- Nodes ----------

class Target {
  #on = {};
  addEventListener(type, fn, o) {
    (this.#on[type] ||= []).push({ fn, once: !!(o && o.once), capture: o === true || !!(o && o.capture) });
  }
  removeEventListener(type, fn) {
    this.#on[type] = (this.#on[type] || []).filter((x) => x.fn !== fn);
  }
  /** Tells those of the window, the document and the parents that asked to hear first, then the listeners here, then (for an event that bubbles) the others. */
  dispatchEvent(ev) {
    let stopped = false;
    const put = (k, value) => Object.defineProperty(ev, k, { value, configurable: true });
    put("target", this);
    ev.stopPropagation = ev.stopImmediatePropagation = () => (stopped = true);
    const tell = (at, which) => {
      if (stopped) return;
      put("currentTarget", at);
      for (const x of (at.#on[ev.type] || []).filter(which)) {
        if (x.once) at.removeEventListener(ev.type, x.fn);
        x.fn.call(at, ev);
      }
    };
    const above = [];
    for (let at = this.eventParent; at; at = at.eventParent) above.push(at);
    for (const at of [...above].reverse()) tell(at, (x) => x.capture);
    tell(this, () => true);
    if (ev.bubbles) for (const at of above) tell(at, (x) => !x.capture);
    return true;
  }
}

class Text {
  nodeType = 3;
  parentNode = null;
  constructor(data) {
    this.data = data;
  }
  get textContent() {
    return this.data;
  }
}

class Element extends Target {
  nodeType = 1;
  childNodes = [];
  parentNode = null;
  selectedIndex = 0;
  #checked;
  #styles = new Map();
  style = { setProperty: (k, v) => this.#styles.set(k, String(v)), removeProperty: (k) => this.#styles.delete(k), getPropertyValue: (k) => this.#styles.get(k) ?? "" };
  #attrs = new Map();
  #value;
  constructor(tag, doc) {
    super();
    this.tagName = tag.toUpperCase();
    this.ownerDocument = doc;
    this.dataset = new Proxy({}, {
      get: (_, k) => (typeof k === "string" ? this.#attrs.get(attrOfData(k)) : undefined),
      set: (_, k, v) => (this.setAttribute(attrOfData(k), v), true),
      has: (_, k) => this.#attrs.has(attrOfData(k)),
      deleteProperty: (_, k) => (this.#attrs.delete(attrOfData(k)), true),
    });
    // Not listed: a comparison that fails prints what it compared, and through these that is the whole document.
    for (const k of ["ownerDocument", "parentNode", "childNodes"]) Object.defineProperty(this, k, { enumerable: false });
  }
  get checked() {
    return this.#checked ?? this.hasAttribute("checked");
  }
  set checked(v) {
    this.#checked = !!v;
  }
  get eventParent() {
    return this.parentNode || (this === this.ownerDocument.documentElement ? this.ownerDocument : null);
  }

  // Attributes and what reads as one
  setAttribute(k, v) {
    this.#attrs.set(k, String(v));
  }
  getAttribute(k) {
    return this.#attrs.has(k) ? this.#attrs.get(k) : null;
  }
  hasAttribute(k) {
    return this.#attrs.has(k);
  }
  removeAttribute(k) {
    this.#attrs.delete(k);
  }
  getAttributeNames() {
    return [...this.#attrs.keys()];
  }
  toggleAttribute(k, on = !this.#attrs.has(k)) {
    if (on) this.#attrs.set(k, "");
    else this.#attrs.delete(k);
    return on;
  }
  get className() {
    return this.getAttribute("class") || "";
  }
  set className(v) {
    this.setAttribute("class", v);
  }
  get classList() {
    const now = () => this.className.split(/\s+/).filter(Boolean);
    const list = {
      contains: (c) => now().includes(c),
      add: (...c) => (this.className = [...new Set([...now(), ...c])].join(" ")),
      remove: (...c) => (this.className = now().filter((x) => !c.includes(x)).join(" ")),
      toggle: (c, on = !now().includes(c)) => (on ? list.add(c) : list.remove(c), on),
    };
    return list;
  }
  get id() {
    return this.getAttribute("id") || "";
  }
  set id(v) {
    this.setAttribute("id", v);
  }
  get type() {
    return this.getAttribute("type") || "";
  }
  get value() {
    if (this.#value !== undefined) return this.#value;
    if (this.tagName === "SELECT") return this.options[this.selectedIndex] ? this.options[this.selectedIndex].value : "";
    return this.getAttribute("value") ?? (this.tagName === "OPTION" || this.tagName === "TEXTAREA" ? this.textContent : "");
  }
  set value(v) {
    if (this.tagName === "SELECT") this.selectedIndex = this.options.findIndex((o) => o.value === String(v));
    else this.#value = String(v);
  }
  get options() {
    return this.querySelectorAll("option");
  }

  // The tree
  get children() {
    return this.childNodes.filter((c) => c.nodeType === 1);
  }
  get parentElement() {
    return this.parentNode;
  }
  get firstChild() {
    return this.childNodes[0] || null;
  }
  get firstElementChild() {
    return this.children[0] || null;
  }
  get lastElementChild() {
    return this.children.at(-1) || null;
  }
  get nextElementSibling() {
    const all = this.parentNode ? this.parentNode.children : [];
    return all[all.indexOf(this) + 1] || null;
  }
  get previousElementSibling() {
    const all = this.parentNode ? this.parentNode.children : [];
    return all[all.indexOf(this) - 1] || null;
  }
  get isConnected() {
    return this.ownerDocument.documentElement.contains(this);
  }
  contains(other) {
    for (let n = other; n; n = n.parentNode) if (n === this) return true;
    return false;
  }
  drop(child) {
    const doc = this.ownerDocument;
    // Focus in what goes is lost to the page, as in a browser: no event tells it.
    if (child.nodeType === 1 && child.contains(doc.activeElement)) doc.activeElement = doc.body;
    this.childNodes = this.childNodes.filter((c) => c !== child);
    child.parentNode = null;
  }
  insert(at, kids) {
    for (const k of kids) {
      const node = k && k.nodeType ? k : new Text(String(k));
      if (node.parentNode === this && this.childNodes.indexOf(node) < at) at--;
      if (node.parentNode) node.parentNode.drop(node);
      node.parentNode = this;
      this.childNodes.splice(at++, 0, node);
    }
  }
  append(...kids) {
    this.insert(this.childNodes.length, kids);
  }
  prepend(...kids) {
    this.insert(0, kids);
  }
  insertBefore(node, ref) {
    this.insert(ref ? this.childNodes.indexOf(ref) : this.childNodes.length, [node]);
    return node;
  }
  before(...kids) {
    this.parentNode.insert(this.parentNode.childNodes.indexOf(this), kids);
  }
  after(...kids) {
    this.parentNode.insert(this.parentNode.childNodes.indexOf(this) + 1, kids);
  }
  replaceWith(...kids) {
    const p = this.parentNode;
    const at = p.childNodes.indexOf(this);
    p.drop(this);
    p.insert(at, kids);
  }
  replaceChildren(...kids) {
    for (const c of [...this.childNodes]) this.drop(c);
    this.append(...kids);
  }
  remove() {
    if (this.parentNode) this.parentNode.drop(this);
  }
  get textContent() {
    return this.childNodes.map((c) => c.textContent).join("");
  }
  set textContent(v) {
    this.replaceChildren(...(v === "" || v == null ? [] : [String(v)]));
  }

  // Finding
  matches(s) {
    return parseList(s).some((chain) => matchChain(this, chain));
  }
  closest(s) {
    for (let n = this; n; n = n.parentElement) if (n.matches(s)) return n;
    return null;
  }
  querySelectorAll(s) {
    const list = parseList(s);
    const out = [];
    const walk = (n) => {
      for (const c of n.children) {
        if (list.some((chain) => matchChain(c, chain))) out.push(c);
        walk(c);
      }
    };
    const was = scope;
    scope = this;
    try {
      walk(this);
    } finally {
      scope = was;
    }
    return out;
  }
  querySelector(s) {
    return this.querySelectorAll(s)[0] || null;
  }

  // Focus, clicks and dialogs
  setSelectionRange(start, end) {
    Object.assign(this, { selectionStart: start, selectionEnd: end });
  }
  focus() {
    const doc = this.ownerDocument;
    const old = doc.activeElement;
    if (old === this || this.disabled || !this.isConnected) return;
    doc.activeElement = this;
    if (old && old !== doc.body) {
      if (old.typed) {
        old.typed = false;
        old.dispatchEvent(new Event("change", { bubbles: true }));
      }
      old.dispatchEvent(new Event("blur"));
      old.dispatchEvent(Object.assign(new Event("focusout", { bubbles: true }), { relatedTarget: this === doc.body ? null : this }));
    }
    if (this === doc.body) return;
    this.dispatchEvent(new Event("focus"));
    this.dispatchEvent(Object.assign(new Event("focusin", { bubbles: true }), { relatedTarget: old }));
  }
  blur() {
    if (this.ownerDocument.activeElement === this) this.ownerDocument.body.focus();
  }
  click() {
    if (!this.disabled) this.dispatchEvent(new Event("click", { bubbles: true, cancelable: true }));
  }
  showModal() {
    this.open = true;
  }
  close(value) {
    if (!this.open) return;
    if (value !== undefined) this.returnValue = value;
    this.open = false;
    queueMicrotask(() => this.dispatchEvent(new Event("close")));
  }
  scrollIntoView() {}
  getBoundingClientRect() {
    return { top: 0, left: 0, right: 100, bottom: 20, width: 100, height: 20 };
  }
}
for (const name of ["disabled", "hidden", "open", "readOnly"]) {
  Object.defineProperty(Element.prototype, name, {
    get() {
      return this.hasAttribute(name.toLowerCase());
    },
    set(v) {
      this.toggleAttribute(name.toLowerCase(), !!v);
    },
  });
}

/** A new, empty document at `href`, with its window, put where the page scripts look for them. */
export function installDom(href) {
  const win = new Target();
  const doc = new Target();
  Object.defineProperty(doc, "eventParent", { value: win });
  Object.assign(doc, {
    nodeType: 9,
    visibilityState: "visible",
    createElement: (t) => new Element(t, doc),
    createElementNS: (_ns, t) => new Element(t, doc),
    createDocumentFragment: () => doc.createElement("span"),
    querySelector: (s) => doc.documentElement.querySelector(s),
    querySelectorAll: (s) => doc.documentElement.querySelectorAll(s),
    getElementById: (id) => doc.documentElement.querySelectorAll("*").find((e) => e.id === id) || null,
  });
  doc.documentElement = new Element("html", doc);
  doc.body = new Element("body", doc);
  doc.documentElement.append(doc.body);
  doc.activeElement = doc.body;
  const at = new URL(href);
  const go = (state, _title, url) => {
    history.state = state;
    if (url) at.href = new URL(url, at).href;
  };
  const history = { state: null, replaceState: go, pushState: go, back() {} };
  const globals = {
    document: doc,
    location: { get href() { return at.href; }, get search() { return at.search; }, get pathname() { return at.pathname; }, get hash() { return at.hash; }, assign() {} },
    history,
    addEventListener: win.addEventListener.bind(win),
    removeEventListener: win.removeEventListener.bind(win),
    matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    requestAnimationFrame: (f) => setTimeout(f, 0),
    CSS: { escape: String },
    scrollTo() {},
    scrollY: 0,
    innerHeight: 900,
  };
  for (const [k, value] of Object.entries(globals)) Object.defineProperty(globalThis, k, { value, configurable: true, writable: true });
  return { document: doc, window: win };
}

/** Puts text in a box as a person types it: focus, the text, an input event. The change event comes when the box is left. */
export function type(el, text) {
  el.focus();
  el.value = text;
  el.typed = true;
  el.dispatchEvent(new Event("input", { bubbles: true }));
}
/** Chooses a value of a list. */
export function choose(el, value) {
  el.focus();
  el.value = value;
  el.dispatchEvent(new Event("input", { bubbles: true }));
  el.dispatchEvent(new Event("change", { bubbles: true }));
}
/** The text of an element, in one line. */
export const flat = (el) => (el ? el.textContent.replace(/\s+/g, " ").trim() : "");

const heard = (el, skip) => el.childNodes.map((c) => (c.nodeType === 3 ? c.data : c.getAttribute("aria-hidden") === "true" || skip(c) ? "" : heard(c, skip))).join("");
/** What a screen reader says for an element: its label, or its text without what aria-hidden hides. The visually hidden text is in it. */
export const accessibleName = (el) => el.getAttribute("aria-label") || heard(el, () => false);
/** The text a person sees: what is not visually hidden or aria-hidden. */
export const visibleText = (el) => heard(el, (c) => c.classList.contains("visually-hidden"));
