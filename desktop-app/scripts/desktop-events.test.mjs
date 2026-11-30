import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { runInNewContext } from "node:vm";
import ts from "typescript";

function load(name, globals = {}) {
  const source = readFileSync(new URL(`../electron/${name}.ts`, import.meta.url), "utf8");
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
  });
  const exports = {};
  runInNewContext(outputText, { exports, ...globals });
  return exports;
}

const { sendDesktopEvent } = load("desktopEvents");
const view = Object.freeze({
  name: "web:a",
  url: "https://example.test/",
  title: "Example",
  canGoBack: true,
  canGoForward: false,
});
const cases = [
  ["agent:event", Object.freeze({ event: "chat/delta", delta: "hello", seq: 3 })],
  ["app:open-session", "session-a"],
  ["views:state", view],
  ["voice:event", Object.freeze({ event: "line", text: "dictation", complete: true })],
  ["window:resized"],
];

test("desktop pushes retain channel, payload identity, zero-argument events and transport receiver", () => {
  const delivered = [];
  const contents = {
    send(...args) {
      assert.equal(this, contents);
      delivered.push(args);
      return "ignored transport result";
    },
  };
  for (const args of cases) assert.equal(sendDesktopEvent(contents, ...args), undefined);
  assert.deepEqual(delivered, cases);
  assert.equal(delivered[0][1], cases[0][1]);
  assert.equal(delivered[2][1], view);
  assert.equal(delivered[4].length, 1);
});

test("missing destinations drop delivery without retaining or reusing another window", () => {
  const first = [];
  const next = [];
  const oldContents = { send: (...args) => first.push(args) };
  const newContents = { send: (...args) => next.push(args) };
  sendDesktopEvent(oldContents, "app:open-session", "first");
  sendDesktopEvent(null, "app:open-session", "absent");
  sendDesktopEvent(undefined, "app:open-session", "absent");
  sendDesktopEvent(newContents, "app:open-session", "next");
  assert.deepEqual(first, [["app:open-session", "first"]]);
  assert.deepEqual(next, [["app:open-session", "next"]]);
});

test("push failures remain synchronous and propagate unchanged for caller-specific handling", () => {
  const failure = new Error("render frame destroyed");
  const contents = {
    send: () => {
      throw failure;
    },
  };
  assert.throws(
    () => sendDesktopEvent(contents, "window:resized"),
    (error) => error === failure,
  );
});

test("all five pushes reach their actual preload subscriptions without leaking the native event", () => {
  const listeners = new Map();
  let bridge;
  load("preload", {
    process: { isMainFrame: true },
    require: (name) => {
      assert.equal(name, "electron");
      return {
        contextBridge: {
          exposeInMainWorld: (_name, value) => {
            bridge = value;
          },
        },
        ipcRenderer: {
          on: (channel, listener) => {
            const active = listeners.get(channel) ?? new Set();
            active.add(listener);
            listeners.set(channel, active);
          },
          removeListener: (channel, listener) => listeners.get(channel).delete(listener),
        },
      };
    },
  });
  const received = [];
  const subscribe = [
    bridge.onEvent,
    bridge.onOpenSession,
    bridge.views.onState,
    bridge.voice.onEvent,
    bridge.windows.onResized,
  ];
  const stop = subscribe.map((on, index) => on((...args) => received.push([index, args])));
  const contents = {
    send: (channel, ...args) => {
      for (const listener of listeners.get(channel)) listener({ nativeEvent: true }, ...args);
    },
  };
  for (const args of cases) sendDesktopEvent(contents, ...args);
  assert.deepEqual(
    received,
    cases.map((args, index) => [index, args.slice(1)]),
  );
  for (const unsubscribe of stop) unsubscribe();
  for (const args of cases) sendDesktopEvent(contents, ...args);
  assert.equal(received.length, cases.length);
});
