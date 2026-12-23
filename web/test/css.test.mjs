import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

// What the phone rules say, read from the style sheets (the browser check shows the same in a real page). These pin the
// two rules of the phone layout that a real run found missing: a card answers the pointer whole, and Replay's rows scroll
// with the page, not inside it.

const sheet = (name) => readFileSync(new URL("../assets/css/" + name, import.meta.url), "utf8");

/** The text of every block that follows a `head` in css, braces balanced, one after the other. */
function block(css, head) {
  let out = "";
  for (let at = css.indexOf(head); at >= 0; at = css.indexOf(head, at + 1)) {
    const open = css.indexOf("{", at);
    let depth = 0;
    for (let i = open; i < css.length; i++) {
      if (css[i] === "{") depth++;
      else if (css[i] === "}" && --depth === 0) {
        out += css.slice(open + 1, i) + "\n";
        break;
      }
    }
  }
  return out;
}

/** The declarations of the rule for exactly `selector` inside `css`, as one string; "" when there is no such rule. */
function declarations(css, selector) {
  const out = [];
  const re = /([^{}]+)\{([^{}]*)\}/g;
  for (let m = re.exec(css); m; m = re.exec(css)) {
    if (m[1].replace(/\/\*[\s\S]*?\*\//g, "").trim() === selector) out.push(m[2].trim());
  }
  return out.join(" ");
}

const phone = "@media (max-width: 767px)";

test("on a phone a card row answers the pointer as a whole: its cells paint nothing of their own", () => {
  const css = block(sheet("components.css"), phone);
  assert.match(declarations(css, ".ui-cards.ui-table-open > tbody > tr:hover > td"), /background:\s*none/);
  assert.match(declarations(css, ".ui-cards.ui-table-open > tbody > tr:hover"), /background:\s*var\(--select-tint\)/);
});

test("on a phone the Replay rows scroll with the page, not inside a box of their own", () => {
  const css = block(sheet("replay.css"), phone);
  const rule = declarations(css, ".r-rows");
  assert.match(rule, /max-height:\s*none/);
  assert.match(rule, /overflow:\s*visible/);
  // Wide, the rows do scroll inside their own box (the header is held in place there): the phone rule is what turns it off.
  assert.match(declarations(sheet("replay.css"), ".r-rows"), /overflow:\s*auto/);
});
