// A pointer press, and a redraw that waits for it. No page and no document in here, so a test can run every rule.
//
// A button drawn again while the pointer is down on it is gone before the click lands. So the editor is not drawn while
// a press lasts; it is drawn once, just after the press ends. A press ends on pointerup, pointercancel, the window losing
// focus and the page being hidden. A key (Shift, Tab, a screen reader's key) pressed while the pointer is still down does
// not end it; a key ends a press only when no pointer button is known to be down (a release that was never seen).

const ENDS = ["pointerup", "pointercancel", "blur", "visibilitychange"];

/** later(fn): runs fn after the click that the press makes (default: the next task). */
export function createPress(later = (f) => setTimeout(f, 0)) {
  let down = false;
  let buttons = 0;
  let waiting = null;

  function end() {
    if (!down) return;
    down = false;
    buttons = 0;
    const run = waiting;
    waiting = null;
    // A new press that began before the redraw ran keeps it waiting, unless a newer one waits already.
    if (run)
      later(() => {
        if (!down) run();
        else if (!waiting) waiting = run;
      });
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
    /** Runs fn now, or just after the press when one is on. Only the latest waiting fn runs. */
    whenIdle(fn) {
      if (!down) {
        fn();
        return;
      }
      waiting = fn;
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
