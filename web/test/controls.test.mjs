// The controls of a form, drawn (dom.mjs): what a person sees in them and what a change of them sends.

import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { choose, flat, installDom } from "./dom.mjs";
import { fieldsFor, rowFields } from "../assets/js/model.js";

installDom("http://127.0.0.1:15580/pipeline");
const { fieldEl } = await import("../assets/js/ui/fields.js");
const schema = JSON.parse(readFileSync(new URL("../../schema.json", import.meta.url), "utf8"));
const labels = JSON.parse(readFileSync(new URL("../assets/labels.json", import.meta.url), "utf8"));

const fieldOf = (def, file, key) => fieldsFor({ schema, labels, def: schema.$defs[def], prefix: def, path: ["Steps", 0, def], file, effective: file }).find((f) => f.key === key);
/** Draws a field. Returns its element and the values of the ops it sends (or "unset"). */
function draw(field) {
  const el = fieldEl(field, { labels, schema });
  document.body.append(el);
  const sent = [];
  el.addEventListener("bap:ops", (e) => sent.push(...e.detail.ops.map((op) => (op.op === "set" ? op.value : op.op))));
  return { el, sent, box: el.querySelector("select, textarea, input") };
}
const shownIn = (select) => flat(select.options[select.selectedIndex]);

test("a list of choices with nothing chosen says so, and the first real choice is sent when it is chosen", () => {
  const fields = fieldOf("BuiltinFilter", { Fields: [{ Field: "ACARSProcessor.Label", Value: "H1" }] }, "Fields");
  const f = rowFields({ schema, labels }, fields, fields.rows[0], 0).find((x) => x.key === "Op");
  const { box, sent } = draw(f);
  assert.equal(shownIn(box), labels.words.chooseOne, "nothing is in the file, and nothing else is shown as if it were");
  choose(box, f.options[0].value);
  assert.deepEqual(sent, [f.options[0].value]);
  assert.equal(box.options[0].disabled, true, "nothing cannot be chosen");
});

test("a value that is not one of the choices is shown as it is written, and stays until another is chosen", () => {
  const f = fieldOf("ACARSProcessorDatabaseConfig", { Type: "${ZZ_TYPE}" }, "Type");
  const { box, sent } = draw(f);
  assert.equal(shownIn(box), "${ZZ_TYPE}");
  assert.deepEqual(sent, []);
  choose(box, "mariadb");
  assert.deepEqual(sent, ["mariadb"]);
});

test("a choice that the file makes is drawn as before, with no empty one", () => {
  const f = fieldOf("ACARSProcessorDatabaseConfig", { Type: "mariadb" }, "Type");
  const { box } = draw(f);
  assert.equal(shownIn(box), "MariaDB");
  assert.equal(box.options.length, f.options.length);
});
