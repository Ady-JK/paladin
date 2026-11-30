import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { runInNewContext } from "node:vm";
import ts from "typescript";

function fixture() {
  const source = readFileSync(new URL("../electron/hostEventBuffer.ts", import.meta.url), "utf8");
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
  });
  const exports = {};
  const timers = new Map();
  runInNewContext(outputText, {
    exports,
    setTimeout: (callback, delay) => {
      const handle = {};
      timers.set(handle, { callback, delay });
      return handle;
    },
    clearTimeout: (handle) => timers.delete(handle),
  });
  const delivered = [];
  const buffer = new exports.HostEventBuffer((event) => delivered.push(event));
  return {
    buffer,
    delivered,
    timers,
    HostEventBuffer: exports.HostEventBuffer,
    tick: () => {
      const ready = [...timers.values()];
      timers.clear();
      for (const timer of ready) timer.callback();
    },
  };
}

const delta = (text, seq, sessionId = "session-a", turnId = "turn-a") => ({
  event: "chat/delta",
  sessionId,
  turnId,
  delta: text,
  seq,
});

test("adjacent text fragments share one 16 ms delivery without mutating inputs", () => {
  const { buffer, delivered, timers, tick } = fixture();
  const first = Object.freeze({ ...delta("hello ", 1), marker: "first" });
  const second = Object.freeze({ ...delta("world", 2), marker: "second" });
  buffer.push(first);
  buffer.push(second);
  assert.equal(delivered.length, 0);
  assert.equal(timers.size, 1);
  assert.equal([...timers.values()][0].delay, 16);
  tick();
  assert.deepEqual(structuredClone(delivered), [{ ...delta("hello world", 2), marker: "first" }]);
  assert.equal(first.delta, "hello ");
  assert.equal(second.delta, "world");
  assert.equal(timers.size, 0);
});

test("reasoning, sessions and turns retain their own ordered fragments", () => {
  const { buffer, delivered, tick } = fixture();
  const reasoning = { event: "chat/reasoning", sessionId: "session-a", turnId: "turn-a", reasoning: "think", seq: 2 };
  for (const event of [
    delta("a", 1),
    reasoning,
    { ...reasoning, reasoning: " more", seq: 3 },
    delta("b", 4),
    delta("c", 5, "session-b"),
    delta("d", 6, "session-a", "turn-b"),
  ])
    buffer.push(event);
  tick();
  assert.deepEqual(structuredClone(delivered), [
    delta("a", 1),
    { ...reasoning, reasoning: "think more", seq: 3 },
    delta("b", 4),
    delta("c", 5, "session-b"),
    delta("d", 6, "session-a", "turn-b"),
  ]);
});

test("tool and lifecycle events flush earlier text first and cancel the timer", () => {
  const { buffer, delivered, timers, tick } = fixture();
  const tool = { event: "chat/tool", sessionId: "session-a", seq: 2, tool: { name: "shell" } };
  const done = { event: "turn/done", sessionId: "session-a", seq: 4 };
  buffer.push(delta("before tool", 1));
  buffer.push(tool);
  assert.equal(timers.size, 0);
  assert.equal(delivered[1], tool);
  buffer.push(delta("before done", 3));
  buffer.push(done);
  assert.deepEqual(structuredClone(delivered), [delta("before tool", 1), tool, delta("before done", 3), done]);
  assert.equal(delivered[3], done);
  tick();
  buffer.flush();
  assert.equal(delivered.length, 4);
});

test("only the two stream event kinds are buffered", () => {
  const { buffer, delivered, timers } = fixture();
  const request = { event: "browser/request", sessionId: "session-a", id: "request-a", action: "tabs" };
  buffer.push(delta("pending", 1));
  buffer.push(request);
  buffer.push({ event: "host/restarted" });
  buffer.push({ result: { ok: true } });
  assert.deepEqual(structuredClone(delivered), [
    delta("pending", 1),
    request,
    { event: "host/restarted" },
    { result: { ok: true } },
  ]);
  assert.equal(timers.size, 0);
});

test("merging preserves existing handling of non-string fragments and absent sequence", () => {
  const { buffer, delivered, tick } = fixture();
  buffer.push(delta(7, 1));
  buffer.push(delta("next", undefined));
  tick();
  assert.deepEqual(structuredClone(delivered), [delta("next", undefined)]);
});

test("re-entrant delivery keeps newly queued text for its own flush", () => {
  const { HostEventBuffer, timers, tick } = fixture();
  const delivered = [];
  const buffer = new HostEventBuffer((event) => {
    delivered.push(event);
    if (event.seq === 1) buffer.push(delta("queued during delivery", 3));
  });
  buffer.push(delta("first", 1));
  buffer.push(delta("other session", 2, "session-b"));
  buffer.flush();
  assert.deepEqual(structuredClone(delivered), [delta("first", 1), delta("other session", 2, "session-b")]);
  assert.equal(timers.size, 1);
  tick();
  assert.deepEqual(structuredClone(delivered[2]), delta("queued during delivery", 3));
  assert.equal(timers.size, 0);
});

test("independent buffers do not share queued state or timers", () => {
  const { HostEventBuffer, buffer, delivered, timers, tick } = fixture();
  const otherEvents = [];
  const other = new HostEventBuffer((event) => otherEvents.push(event));
  buffer.push(delta("one", 1));
  other.push(delta("two", 2));
  assert.equal(timers.size, 2);
  buffer.flush();
  assert.deepEqual(structuredClone(delivered), [delta("one", 1)]);
  assert.equal(otherEvents.length, 0);
  assert.equal(timers.size, 1);
  tick();
  assert.deepEqual(structuredClone(otherEvents), [delta("two", 2)]);
});
