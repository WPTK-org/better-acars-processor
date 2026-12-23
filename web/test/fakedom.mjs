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
    this.classList = { add: (c) => (this.className = (this.className + " " + c).trim()) };
  }
  get childNodes() {
    return this.children;
  }
  append(...kids) {
    for (const k of kids) this.children.push(typeof k === "string" ? { nodeType: 3, data: k } : k);
  }
  replaceChildren(...kids) {
    this.children = [];
    this.append(...kids);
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
  globalThis.document = { createElement: (t) => new Node(t), createElementNS: (_ns, t) => new Node(t) };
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
