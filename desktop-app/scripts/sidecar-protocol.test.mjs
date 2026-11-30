import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { runInNewContext } from "node:vm";
import ts from "typescript";

const source = readFileSync(new URL("../electron/sidecarProtocol.ts", import.meta.url), "utf8");
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
});
const exports = {};
// The decoder must have no process, Electron, timer or runtime module dependency.
runInNewContext(outputText, { exports });
const decode = (line) => structuredClone(exports.decodeHostLine(line));
const packet = (value) => decode(JSON.stringify(value));

test("blank lines and objects without an event or ID remain ignored", () => {
  for (const line of ["", " \t\r\n", "{}", '{"ok":false,"error":"unaddressed"}']) {
    assert.deepEqual(decode(line), { kind: "ignore" });
  }
});

test("invalid JSON and unexpected JSON values remain distinct", () => {
  for (const line of ["not JSON", '{"id":"m1","ok":tru', "NaN"])
    assert.deepEqual(decode(line), { kind: "invalidJson" });
  for (const value of [null, false, 1, "text", [], [1]]) assert.deepEqual(packet(value), { kind: "unexpectedValue" });
});

test("every string event wins over reply fields and retains the full packet", () => {
  for (const event of ["", "chat/delta", "future/event"]) {
    const message = { event, id: "m1", ok: false, error: "ignored", tool: "opaque", extra: { value: [1, null] } };
    assert.deepEqual(packet(message), { kind: "event", message });
  }
});

test("non-string events remain replies and legacy ID string coercion is retained", () => {
  for (const id of ["m1", 42, null, false, [], {}, [1, 2]]) {
    assert.deepEqual(packet({ event: 7, id, ok: true, result: false, error: "ignored" }), {
      kind: "reply",
      id: String(id),
      error: null,
      result: false,
    });
  }
});

test("a reply ID with a non-boolean success field stays malformed", () => {
  for (const ok of [undefined, null, "true", 0, 1, [], {}])
    assert.deepEqual(packet({ id: "m1", ok }), { kind: "malformedReply", id: "m1" });
});

test("reply results and error text preserve missing, empty and falsey values", () => {
  for (const result of [undefined, null, false, 0, "", { nested: true }]) {
    assert.deepEqual(packet({ id: "m1", ok: true, result }), { kind: "reply", id: "m1", error: null, result });
  }
  for (const [error, text] of [
    ["failure", "failure"],
    [" ", " "],
    ["", "agent error"],
    [{ message: "details" }, "details"],
    [{ message: "" }, ""],
    [{ message: 7 }, "agent error"],
    [null, "agent error"],
    [[], "agent error"],
    [undefined, "agent error"],
  ]) {
    assert.deepEqual(packet({ id: "m1", ok: false, error, result: "preserved" }), {
      kind: "reply",
      id: "m1",
      error: text,
      result: "preserved",
    });
  }
});
