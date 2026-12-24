import test from "node:test";
import assert from "node:assert/strict";
import { createPress } from "../assets/js/press.js";
import { installDom } from "./dom.mjs";

const rig = () => {
  let drawn = 0;
  const p = createPress((f) => f());
  return { p, draw: () => p.whenIdle(() => drawn++), get drawn() { return drawn; } };
};

test("a redraw during a press waits for the release", () => {
  const r = rig();
  r.p.event("pointerdown", { buttons: 1 });
  r.draw();
  assert.equal(r.drawn, 0);
  r.p.event("pointerup");
  assert.equal(r.drawn, 1);
});

test("a key pressed while the pointer is down does not end the press", () => {
  const r = rig();
  r.p.event("pointerdown", { buttons: 1 });
  r.draw();
  r.p.event("keydown");
  assert.equal(r.p.active, true);
  assert.equal(r.drawn, 0);
  r.p.event("pointerup");
  assert.equal(r.drawn, 1);
});

test("a release outside the window ends the press (a move with no button, or a cancel)", () => {
  const a = rig();
  a.p.event("pointerdown", { buttons: 1 });
  a.draw();
  a.p.event("pointermove", { buttons: 0 });
  assert.equal(a.drawn, 1);
  const b = rig();
  b.p.event("pointerdown", { buttons: 1 });
  b.draw();
  b.p.event("pointercancel");
  assert.equal(b.drawn, 1);
});

test("the window losing focus or the page being hidden ends the press", () => {
  for (const name of ["blur", "visibilitychange"]) {
    const r = rig();
    r.p.event("pointerdown", { buttons: 1 });
    r.draw();
    r.p.event(name);
    assert.equal(r.drawn, 1, name);
  }
});

test("a key ends a press only when no button is known to be down", () => {
  const r = rig();
  r.p.event("pointerdown", { buttons: 1 });
  r.p.event("pointermove", { buttons: 1 });
  r.p.event("keydown");
  assert.equal(r.p.active, true);
  const stuck = rig();
  stuck.p.event("pointerdown", { buttons: 1 });
  stuck.p.event("pointermove", { buttons: 0 });
  assert.equal(stuck.p.active, false);
  stuck.draw();
  assert.equal(stuck.drawn, 1, "no press: drawn at once");
});

test("a redraw with no press runs at once, and several during one run once", () => {
  const r = rig();
  r.draw();
  assert.equal(r.drawn, 1);
  r.p.event("pointerdown", { buttons: 1 });
  r.draw();
  r.draw();
  r.p.event("pointerup");
  assert.equal(r.drawn, 2);
});

test("a press that begins before the waiting redraw ran keeps it for its own release", () => {
  let drawn = 0;
  const queue = [];
  const p = createPress((f) => queue.push(f));
  p.event("pointerdown", { buttons: 1 });
  p.whenIdle(() => drawn++);
  p.event("pointerup");
  // The redraw is queued for after the click; the person presses again first.
  p.event("pointerdown", { buttons: 1 });
  queue.splice(0).forEach((f) => f());
  assert.equal(drawn, 0);
  p.event("pointerup");
  queue.splice(0).forEach((f) => f());
  assert.equal(drawn, 1);
});

test("two parts of a page each keep their newest redraw during one press", () => {
  const drawn = [];
  const p = createPress((f) => f());
  p.event("pointerdown", { buttons: 1 });
  p.whenIdle(() => drawn.push("list 1"), "list");
  p.whenIdle(() => drawn.push("bar"), "bar");
  p.whenIdle(() => drawn.push("list 2"), "list");
  p.event("pointerup");
  assert.deepEqual(drawn.sort(), ["bar", "list 2"]);
});

test("a redraw asked for many times is made once in a frame, and after a press that is on then", () => {
  const drawn = [];
  const frames = [];
  const p = createPress((f) => f(), (f) => frames.push(f));
  for (let i = 0; i < 50; i++) p.soon(() => drawn.push(i), "list");
  assert.equal(frames.length, 1, "a hidden page gets no frame, so nothing is drawn there");
  p.event("pointerdown", { buttons: 1 });
  frames.splice(0).forEach((f) => f());
  assert.deepEqual(drawn, []);
  p.event("pointerup");
  assert.deepEqual(drawn, [49]);
  p.soon(() => drawn.push("next"), "list");
  frames.splice(0).forEach((f) => f());
  assert.deepEqual(drawn, [49, "next"]);
});

test("a part that is drawn after the press leaves no older redraw of itself waiting", () => {
  const tasks = [];
  const p = createPress((f) => tasks.push(f));
  const drawn = [];
  // A press on a step takes focus out of the editor (its redraw waits), and the click draws the editor for the new step.
  p.event("pointerdown", { buttons: 1 });
  p.whenIdle(() => drawn.push("old editor"), "editor");
  p.whenIdle(() => drawn.push("bar"), "bar");
  p.event("pointerup");
  p.whenIdle(() => drawn.push("new editor"), "editor");
  // The person is in a box of it by now.
  tasks.forEach((f) => f());
  assert.deepEqual(drawn, ["new editor", "bar"]);
});

test("a page's press is heard from its window and its document, also where the page keeps the event to itself", () => {
  const { document, window } = installDom("http://127.0.0.1:15580/pipeline");
  const box = document.createElement("div");
  document.body.append(box);
  for (const name of ["pointerdown", "pointermove", "pointerup", "pointercancel", "keydown"]) box.addEventListener(name, (ev) => ev.stopPropagation());
  const p = createPress((f) => f());
  p.attach(window, document);
  const send = (at, name, more) => at.dispatchEvent(Object.assign(new Event(name, { bubbles: at === box }), more));
  const ends = { pointerup: [box], pointercancel: [box], pointermove: [box, { buttons: 0 }], blur: [window], visibilitychange: [document] };
  for (const [name, [at, more]] of Object.entries(ends)) {
    send(box, "pointerdown", { buttons: 1 });
    assert.equal(p.active, true, "before " + name);
    send(box, "keydown");
    assert.equal(p.active, true, "a key while the button is down");
    send(at, name, more);
    assert.equal(p.active, false, name);
  }
});
