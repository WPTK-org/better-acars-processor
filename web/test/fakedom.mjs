// A very small stand-in for the document, enough for the page's element helper: elements with attributes, children,
// text and listeners. A test installs it, builds a piece of the page and reads the text a screen reader would.

class Node {
  constructor(tag) {
    this.nodeType = 1;
    this.tagName = tag;
    this.attrs = new Map();
    this.children = [];
    this.listeners = {};
    this.className = "";
    this.style = { setProperty: (k, v) => this.attrs.set("style:" + k, v) };
    this.classList = { add: (c) => (this.className = (this.className + " " + c).trim()), contains: (c) => this.className.split(/\s+/).includes(c) };
  }
  get childNodes() {
    return this.children;
  }
  append(...kids) {
    for (const k of kids) {
      if (typeof k === "string") {
        this.children.push({ nodeType: 3, data: k });
        continue;
      }
      if (k.parent) k.parent.children = k.parent.children.filter((c) => c !== k);
      k.parent = this;
      this.children.push(k);
    }
  }
  replaceChildren(...kids) {
    for (const c of this.children) if (c.nodeType === 1) c.parent = null;
    this.children = [];
    this.append(...kids);
  }
  // What a test of a piece of the page that opens dialogs and moves focus needs.
  get isConnected() {
    let n = this;
    while (n.parent) n = n.parent;
    return n === globalThis.document.body;
  }
  get dataset() {
    return (this._dataset ||= new Proxy({}, { set: (o, k, v) => (this.attrs.set("data-" + k, String(v)), (o[k] = String(v)), true) }));
  }
  contains(other) {
    for (let n = other; n; n = n.parent) if (n === this) return true;
    return false;
  }
  remove() {
    if (this.parent) this.parent.children = this.parent.children.filter((c) => c !== this);
    this.parent = null;
    if (globalThis.document.activeElement && this.contains(globalThis.document.activeElement)) globalThis.document.activeElement = null;
  }
  focus() {
    globalThis.document.activeElement = this;
  }
  querySelector(selector) {
    const chain = selector.trim().split(/\s+/).map((part) => {
      const m = /^([a-z0-9]*)((?:\.[\w-]+)*)$/i.exec(part);
      return { tag: m[1].toLowerCase(), classes: m[2].split(".").filter(Boolean) };
    });
    const is = (n, c) => n.nodeType === 1 && (!c.tag || n.tagName.toLowerCase() === c.tag) && c.classes.every((k) => n.className.split(/\s+/).includes(k));
    const walk = (n, i) => {
      for (const kid of n.children) {
        if (kid.nodeType !== 1) continue;
        if (is(kid, chain[i])) {
          if (i === chain.length - 1) return kid;
          const deeper = walk(kid, i + 1);
          if (deeper) return deeper;
        }
        const found = walk(kid, i);
        if (found) return found;
      }
      return null;
    };
    return walk(this, 0);
  }
  dispatchEvent(ev) {
    for (const fn of this.listeners[ev.type] || []) fn(ev);
  }
  /** A dialog: showModal opens it, close(value) closes it and tells its listeners one tick later, as a browser does. */
  showModal() {
    this.open = true;
  }
  close(value) {
    if (value !== undefined) this.returnValue = value;
    if (!this.open) return;
    this.open = false;
    queueMicrotask(() => this.dispatchEvent({ type: "close" }));
  }
  setAttribute(k, v) {
    this.attrs.set(k, String(v));
  }
  getAttribute(k) {
    return this.attrs.has(k) ? this.attrs.get(k) : null;
  }
  hasAttribute(k) {
    return this.attrs.has(k);
  }
  removeAttribute(k) {
    this.attrs.delete(k);
  }
  toggleAttribute(k, on) {
    if (on) this.attrs.set(k, "");
    else this.attrs.delete(k);
  }
  // No selector is understood: the elements a test needs are found by walking children.
  querySelectorAll() {
    return [];
  }
  addEventListener(name, fn) {
    (this.listeners[name] ||= []).push(fn);
  }
  get textContent() {
    return this.children.map((c) => (c.nodeType === 3 ? c.data : c.textContent)).join("");
  }
  set textContent(v) {
    this.children = [{ nodeType: 3, data: String(v) }];
  }
}

export function installFakeDom() {
  const body = new Node("body");
  const find = (n, id) => (n.getAttribute?.("id") === id ? n : n.children.map((c) => (c.nodeType === 1 ? find(c, id) : null)).find(Boolean) || null);
  globalThis.document = {
    createElement: (t) => new Node(t),
    createElementNS: (_ns, t) => new Node(t),
    body,
    activeElement: null,
    documentElement: new Node("html"),
    getElementById: (id) => find(body, id),
  };
}

/** The text a screen reader reads for an element: its text, without what aria-hidden hides. Not the visually hidden text. */
export function accessibleName(el) {
  if (el.getAttribute("aria-label")) return el.getAttribute("aria-label");
  return el.children
    .map((c) => (c.nodeType === 3 ? c.data : c.getAttribute("aria-hidden") === "true" ? "" : accessibleName(c)))
    .join("");
}

/** The text a person sees: what is not visually hidden or aria-hidden. */
export function visibleText(el) {
  return el.children
    .map((c) => (c.nodeType === 3 ? c.data : c.className.includes("visually-hidden") || c.getAttribute("aria-hidden") === "true" ? "" : visibleText(c)))
    .join("");
}
