import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { runInNewContext } from "node:vm";
import ts from "typescript";

const source = readFileSync(new URL("../electron/preload.ts", import.meta.url), "utf8");
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
});

function loadPreload(isMainFrame = true) {
  const calls = [];
  const events = new Map();
  const exposed = new Map();
  const errors = [];
  const ipcRenderer = {
    invoke: async (...args) => {
      calls.push(args);
      return "reply";
    },
    send: (...args) => calls.push(args),
    on: (channel, listener) => {
      const listeners = events.get(channel) ?? new Set();
      listeners.add(listener);
      events.set(channel, listeners);
    },
    removeListener: (channel, listener) => events.get(channel)?.delete(listener),
  };
  const electron = {
    ipcRenderer,
    contextBridge: { exposeInMainWorld: (name, api) => exposed.set(name, api) },
  };
  runInNewContext(outputText, {
    exports: {},
    require: (name) => {
      assert.equal(name, "electron", "sandboxed preload must not load another runtime module");
      return electron;
    },
    process: { isMainFrame },
    console: { error: (...args) => errors.push(args) },
  });
  return {
    bridge: exposed.get("paladin"),
    exposed,
    calls,
    events,
    errors,
    emit: (channel, value) => {
      for (const listener of events.get(channel) ?? []) listener({}, value);
    },
  };
}

test("preload exposes desktop capabilities only to the main frame", () => {
  assert.equal(loadPreload(false).exposed.size, 0);
  const { bridge, exposed } = loadPreload();
  assert.deepEqual([...exposed.keys()], ["paladin"]);
  assert.deepEqual(Object.keys(bridge).sort(), [
    "browser",
    "core",
    "dialog",
    "invoke",
    "metrics",
    "onEvent",
    "onOpenSession",
    "shell",
    "takePendingOpen",
    "views",
    "voice",
    "windows",
  ]);
});

test("desktop calls retain their IPC channels, arguments and replies", async () => {
  const { bridge, calls } = loadPreload();
  const bounds = { x: 1, y: 2, width: 300, height: 400 };
  const connection = { mode: "local" };
  const request = { action: "tabs" };
  const cases = [
    ["invoke", ["ping"], "agent:invoke", ["ping", {}]],
    ["invoke", ["submit", { message: "hello" }], "agent:invoke"],
    ["core.connection", [], "core:connection"],
    ["core.setConnection", [connection], "core:setConnection"],
    ["metrics", [], "app:metrics"],
    ["takePendingOpen", [], "app:takePendingOpen"],
    ["views.ensure", ["web:a", "https://example.com", "persist:paladin-sites"], "views:ensure"],
    ...["show", "reload", "back", "forward", "drop"].map((name) => [`views.${name}`, ["web:a"], `views:${name}`]),
    ["views.setBounds", [bounds], "views:setBounds"],
    ["views.snapshot", [], "views:snapshot"],
    ["views.navigate", ["web:a", "https://example.com"], "views:navigate"],
    ["views.setTheme", ["dark"], "views:setTheme"],
    ["browser.action", ["session-a", request], "browser:action"],
    ["browser.control", ["session-a", "user"], "browser:control"],
    ["browser.open", ["session-a", "https://example.com"], "browser:open"],
    ["browser.show", [null], "browser:show"],
    ["browser.setBounds", [bounds], "browser:setBounds"],
    ...["drop", "pick", "cancelPick", "getNotes", "clearNotes"].map((name) => [
      `browser.${name}`,
      ["session-a"],
      `browser:${name}`,
    ]),
    ["voice.overview", [], "voice:overview"],
    ["voice.start", ["tiny-streaming-en"], "voice:start"],
    ...["stop", "cancel", "openFolder"].map((name) => [`voice.${name}`, [], `voice:${name}`]),
    ["shell.openExternal", ["https://example.com"], "shell:openExternal"],
    ["dialog.pickDirectory", [null], "dialog:pickDirectory"],
    ...["minimize", "toggleMaximize", "close", "isMaximized"].map((name) => [`windows.${name}`, [], `window:${name}`]),
  ];
  for (const [name, args, channel, forwarded = args] of cases) {
    const segments = name.split(".");
    const owner = segments.length === 1 ? bridge : bridge[segments[0]];
    assert.equal(await owner[segments.at(-1)](...args), "reply", name);
    // Default arguments are created in the preload's separate VM realm.
    assert.deepEqual(structuredClone(calls.pop()), [channel, ...forwarded], name);
  }
  const samples = new Float32Array([0.25, -0.25]);
  bridge.voice.audio(samples);
  assert.deepEqual(calls.pop(), ["voice:audio", samples]);
  assert.equal(calls.length, 0);
});

test("event subscriptions detach their own listeners", () => {
  for (const [name, channel, value] of [
    ["onOpenSession", "app:open-session", "session-a"],
    ["views.onState", "views:state", { title: "Example" }],
    ["voice.onEvent", "voice:event", { event: "stopped" }],
    ["windows.onResized", "window:resized", undefined],
  ]) {
    const { bridge, events, emit } = loadPreload();
    const parts = name.split(".");
    const owner = parts.length === 1 ? bridge : bridge[parts[0]];
    const received = [];
    const unsubscribe = owner[parts.at(-1)]((event) => received.push(event));
    emit(channel, value);
    assert.deepEqual(received, [value], name);
    unsubscribe();
    emit(channel, value);
    assert.equal(received.length, 1, name);
    assert.equal(events.get(channel).size, 0, name);
  }
});

test("agent events use one listener and isolate failing subscribers", () => {
  const { bridge, events, emit, errors } = loadPreload();
  const received = [];
  const stopFailing = bridge.onEvent(() => {
    throw new Error("subscriber failed");
  });
  const unsubscribe = bridge.onEvent((event) => received.push(event));
  assert.equal(events.get("agent:event").size, 1);
  const first = { event: "turn/started" };
  emit("agent:event", first);
  assert.deepEqual(received, [first]);
  assert.equal(errors.length, 1);
  stopFailing();
  unsubscribe();
  emit("agent:event", { event: "turn/finished" });
  assert.equal(received.length, 1);
  bridge.onEvent((event) => received.push(event));
  assert.equal(events.get("agent:event").size, 1);
  emit("agent:event", first);
  assert.deepEqual(received, [first, first]);
});
