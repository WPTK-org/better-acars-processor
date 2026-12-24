// A pointer press, and a redraw that waits for it. No page and no document in here, so a test can run every rule.
//
// A button drawn again while the pointer is down on it is gone before the click lands. So no part of a page is drawn while
// a press lasts; each that waits is drawn once, just after the press ends. The shell holds the one press of the page. A press ends on pointerup, pointercancel, the window losing
// focus and the page being hidden. A key (Shift, Tab, a screen reader's key) pressed while the pointer is still down does
// not end it; a key ends a press only when no pointer button is known to be down (a release that was never seen).

const ENDS = ["pointerup", "pointercancel", "blur", "visibilitychange"];

/**
 * later(fn): runs fn after the click that the press makes (default: the next task). frame(fn): runs fn with the next frame;
 * a browser gives a hidden page none until it is shown.
 */
export function createPress(later = (f) => setTimeout(f, 0), frame = (f) => requestAnimationFrame(f)) {
  let down = false;
  let buttons = 0;
  const waiting = new Map(); // the part of the page (key) -> its redraw
  const soon = new Map(); // the same, for the next frame

  function end() {
    if (!down) return;
    down = false;
    buttons = 0;
    // A new press that began before this runs keeps what waits for its own end.
    if (waiting.size)
      later(() => {
        if (!down) for (const [key, fn] of waiting) draw(fn, key);
      });
  }

  /** A part that is drawn now has no older redraw of itself waiting: that one would come under what the person does next. */
  function draw(fn, key) {
    waiting.delete(key);
    fn();
  }

  return {
    get active() {
      return down;
    },
    /** One event: type is the event's name; ev may carry buttons. */
    event(type, ev) {
      if (type === "pointerdown") {
        down = true;
        buttons = (ev && ev.buttons) || 1;
      } else if (type === "pointermove") {
        if (down && ev && ev.buttons === 0) end(); // released where no event reached the page
        else if (down && ev && typeof ev.buttons === "number") buttons = ev.buttons;
      } else if (type === "keydown") {
        if (down && !buttons) end();
      } else if (ENDS.includes(type)) end();
    },
    /** Runs fn now, or just after the press when one is on. Of each key (a part of the page) only the latest waiting fn runs. */
    whenIdle(fn, key = "") {
      if (down) waiting.set(key, fn);
      else draw(fn, key);
    },
    /** whenIdle with the next frame, for a redraw that events ask for: however many come, one is made. */
    soon(fn, key = "") {
      const asked = soon.has(key);
      soon.set(key, fn);
      if (asked) return;
      frame(() => {
        const newest = soon.get(key);
        soon.delete(key);
        this.whenIdle(newest, key);
      });
    },
    /** The page listens: target (window), doc (document). */
    attach(target, doc) {
      const on = (t, name, capture) => t.addEventListener(name, (ev) => this.event(name, ev), capture);
      for (const name of ["pointerdown", "pointermove", "pointerup", "pointercancel", "keydown"]) on(target, name, true);
      on(target, "blur");
      on(doc, "visibilitychange");
    },
  };
}
