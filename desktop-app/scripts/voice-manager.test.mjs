import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import { readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { setImmediate as settle } from "node:timers/promises";
import { runInNewContext } from "node:vm";
import ts from "typescript";

const modelId = "tiny-streaming-en";
const source = readFileSync(new URL("../electron/voice.ts", import.meta.url), "utf8");
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020, esModuleInterop: true },
});
const modelCode = ts.transpileModule(readFileSync(new URL("../electron/voiceModels.ts", import.meta.url), "utf8"), {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020, esModuleInterop: true },
}).outputText;
const eventCode = ts.transpileModule(readFileSync(new URL("../electron/voiceEvents.ts", import.meta.url), "utf8"), {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
}).outputText;

function fixture(t) {
  const children = [];
  const events = [];
  const timers = new Map();
  const imports = {
    "node:fs": {
      existsSync: () => true,
      readdirSync: (root) => (root === "/bundle/voice/models" ? [modelId] : []),
      statSync: () => ({ isDirectory: () => true }),
      readFileSync: () => JSON.stringify({ id: modelId, label: "Tiny", arch: 2 }),
    },
    "node:path": path.posix,
    "./sidecar": { paladinDataDir: () => "/data" },
    electron: {
      app: { isPackaged: false },
      utilityProcess: {
        fork: () => {
          const child = new EventEmitter();
          child.messages = [];
          child.kills = 0;
          child.postMessage = (message) => child.messages.push(message);
          child.kill = () => child.kills++;
          children.push(child);
          return child;
        },
      },
    },
  };
  function evaluate(code) {
    const exports = {};
    runInNewContext(code, {
      exports,
      Error,
      __dirname: "/bundle/electron",
      console: { log: () => {} },
      require: (name) => {
        assert.ok(Object.hasOwn(imports, name), `unexpected runtime dependency: ${name}`);
        return imports[name];
      },
      setTimeout: (callback, ms) => {
        const timer = {};
        timers.set(timer, { callback, ms });
        return timer;
      },
      clearTimeout: (timer) => timers.delete(timer),
    });
    return exports;
  }
  imports["./voiceModels"] = evaluate(modelCode);
  imports["./voiceEvents"] = evaluate(eventCode);
  const { VoiceManager } = evaluate(outputText);
  const manager = new VoiceManager();
  manager.onEvent = (event) => events.push(event);
  t.after(() => manager.dispose());
  return {
    manager,
    children,
    events,
    timers,
    expire(ms) {
      const matches = [...timers].filter(([, timer]) => timer.ms === ms);
      assert.equal(matches.length, 1, `expected one pending ${ms} ms timer`);
      const [id, { callback }] = matches[0];
      timers.delete(id);
      callback();
    },
    async start() {
      const work = manager.start(modelId);
      await settle();
      children.at(-1).emit("message", { event: "ready" });
      await work;
      return children.at(-1);
    },
  };
}

async function retireIdle(f) {
  const child = await f.start();
  child.emit("message", { event: "stopped" });
  f.expire(300_000);
  assert.equal(child.kills, 1);
  assert.equal(child.messages.at(-1).type, "shutdown");
  f.events.length = 0;
  return child;
}

test("voice keeps current-worker events, audio bounds and warm reuse", async (t) => {
  const f = fixture(t);
  const child = await f.start();
  const line = Object.freeze({ event: "line", index: 0, text: "hello", complete: false });
  child.emit("message", line);
  assert.equal(f.events.at(-1), line);
  const audio = new Float32Array(1600);
  f.manager.audio(audio);
  assert.equal(child.messages.at(-1).audio, audio);
  const sent = child.messages.length;
  f.manager.audio(new Float32Array());
  f.manager.audio(new Float32Array(32_001));
  assert.equal(child.messages.length, sent);
  f.manager.stop();
  assert.equal(child.messages.at(-1).type, "stop");
  child.emit("message", { event: "stopped" });
  assert.equal(f.timers.size, 1);
  assert.equal(await f.start(), child);
  assert.equal(f.children.length, 1);
  assert.equal(f.timers.size, 0);
  f.manager.cancel();
  assert.equal(child.messages.at(-1).type, "cancel");
});

test("malformed worker notifications cannot settle a voice load or publish events", async (t) => {
  const f = fixture(t);
  let outcome = "pending";
  const loading = f.manager.start(modelId).then(
    () => (outcome = "ready"),
    () => (outcome = "error"),
  );
  await settle();
  const child = f.children[0];
  for (const message of [
    null,
    undefined,
    0,
    "ready",
    [],
    {},
    { event: false },
    { event: "unknown" },
    { event: "ready", arch: "2" },
    { event: "ready", dir: false },
    { event: "error", message: { text: "bad error" } },
  ])
    child.emit("message", message);
  await settle();
  assert.equal(outcome, "pending");
  assert.deepEqual(f.events, []);
  assert.equal(f.timers.size, 1, "the original load deadline still owns the pending load");
  const sent = child.messages.length;
  f.manager.audio(new Float32Array(1600));
  assert.equal(child.messages.length, sent);
  const ready = Object.freeze({ event: "ready", arch: 0, dir: "", future: { state: "kept" } });
  child.emit("message", ready);
  await loading;
  assert.equal(outcome, "ready");
  assert.equal(f.events.at(-1), ready);
  assert.equal(f.timers.size, 0);
});

test("malformed worker fields cannot end a take and valid optional fields pass through", async (t) => {
  const f = fixture(t);
  const child = await f.start();
  f.events.length = 0;
  for (const key of ["id", "text", "message", "dir"])
    for (const value of [null, false, 0, {}, []]) child.emit("message", { event: "line", [key]: value });
  for (const key of ["index", "latencyMs", "arch"])
    for (const value of [null, false, "0", {}, []]) child.emit("message", { event: "line", [key]: value });
  for (const value of [null, 0, "false", {}, []]) child.emit("message", { event: "line", complete: value });
  child.emit("message", { event: "stopped", index: "0" });
  child.emit("message", { event: "cancelled", complete: "true" });
  child.emit("message", { event: "error", message: 42 });
  assert.deepEqual(f.events, []);
  assert.equal(f.timers.size, 0);
  const audio = new Float32Array(1600);
  f.manager.audio(audio);
  assert.equal(child.messages.at(-1).audio, audio);
  const line = Object.freeze({
    event: "line",
    index: 0,
    id: "",
    text: "",
    complete: false,
    latencyMs: 0,
    arch: undefined,
    dir: undefined,
    message: undefined,
    future: { retained: true },
  });
  child.emit("message", line);
  assert.equal(f.events.at(-1), line);
  const stopped = Object.freeze({ event: "stopped" });
  child.emit("message", stopped);
  assert.equal(f.events.at(-1), stopped);
  assert.equal(f.timers.size, 1);
});

test("valid worker errors retain their optional message fallback and packet identity", async (t) => {
  for (const message of [undefined, "", "fixture load failed"]) {
    const f = fixture(t);
    const loading = assert.rejects(
      f.manager.start(modelId),
      (error) => error.message === (message || "voice: unknown error"),
    );
    await settle();
    const child = f.children[0];
    const event = Object.freeze({ event: "error", message });
    child.emit("message", event);
    await loading;
    assert.equal(f.events.at(-1), event);
    assert.equal(f.timers.size, 1);
    const sent = child.messages.length;
    f.manager.audio(new Float32Array(1600));
    assert.equal(child.messages.length, sent);
  }
});

test("disposed voice workers cannot emit events, rearm timers or resume audio", async (t) => {
  const f = fixture(t);
  const child = await f.start();
  f.manager.dispose();
  f.events.length = 0;
  for (const event of ["ready", "stopped", "cancelled", "error", "line", "shutdown"]) {
    child.emit("message", { event, message: "late", text: "stale" });
  }
  assert.deepEqual(f.events, []);
  assert.equal(f.timers.size, 0);
  assert.equal(child.kills, 1);
  const sent = child.messages.length;
  f.manager.audio(new Float32Array(1600));
  assert.equal(child.messages.length, sent);
  await assert.rejects(f.manager.start(modelId), /voice is shutting down/);
});

for (const event of ["ready", "error"]) {
  test(`retired worker ${event} cannot settle a replacement model load`, async (t) => {
    const f = fixture(t);
    const old = await retireIdle(f);
    let outcome = "pending";
    const loading = f.manager.start(modelId).then(
      () => (outcome = "ready"),
      () => (outcome = "error"),
    );
    await settle();
    const current = f.children[1];
    old.emit("message", { event, message: "retired worker failed" });
    await settle();
    assert.equal(outcome, "pending");
    assert.deepEqual(f.events, []);
    assert.equal(f.timers.size, 1);
    current.emit("message", { event: "ready" });
    await loading;
    assert.equal(outcome, "ready");
    assert.equal(f.timers.size, 0);
  });
}

for (const event of ["stopped", "cancelled", "error"]) {
  test(`retired worker ${event} cannot stop a replacement stream`, async (t) => {
    const f = fixture(t);
    const old = await retireIdle(f);
    const current = await f.start();
    f.events.length = 0;
    old.emit("message", { event, message: "retired worker failed" });
    old.emit("exit", 1);
    assert.deepEqual(f.events, []);
    assert.equal(f.timers.size, 0);
    const audio = new Float32Array(1600);
    f.manager.audio(audio);
    assert.equal(current.messages.at(-1).audio, audio);
    assert.equal(current.kills, 0);
  });
}

test("current worker exit rejects its load and a subsequent start creates a worker", async (t) => {
  const f = fixture(t);
  const loading = assert.rejects(f.manager.start(modelId), /voice: the dictation process exited/);
  await settle();
  f.children[0].emit("exit", 1);
  await loading;
  assert.equal(f.timers.size, 0);
  assert.deepEqual(structuredClone(f.events), [
    { event: "error", message: "the dictation process stopped unexpectedly" },
  ]);
  await f.start();
  assert.equal(f.children.length, 2);
});

test("model-load timeout retains its error and schedules idle cleanup", async (t) => {
  const f = fixture(t);
  const loading = assert.rejects(f.manager.start(modelId), /voice: the model took too long to load/);
  await settle();
  f.expire(30_000);
  await loading;
  f.expire(300_000);
  assert.equal(f.children[0].kills, 1);
  assert.equal(f.timers.size, 0);
});

for (const warm of [false, true]) {
  test(`timed-out ${warm ? "warm" : "cold"} worker cannot resume a failed take`, async (t) => {
    const f = fixture(t);
    if (warm) await f.start();
    const loading = assert.rejects(f.manager.start(modelId), /voice: the model took too long to load/);
    await settle();
    const child = f.children[0];
    f.expire(30_000);
    await loading;
    f.events.length = 0;
    const sent = child.messages.length;
    f.manager.audio(new Float32Array(1600));
    assert.equal(child.messages.length, sent, "a timed-out take must not accept audio");
    for (const event of ["ready", "line", "stopped", "cancelled", "error"]) {
      child.emit("message", { event, message: "late failure", text: "late words" });
    }
    assert.deepEqual(f.events, [], "late load events must not revive the failed take");
    assert.equal(child.kills, 0, "the existing idle deadline still owns cleanup without a retry");
    f.expire(300_000);
    assert.equal(child.kills, 1);
    assert.equal(f.timers.size, 0);
  });
}

for (const event of ["ready", "error"]) {
  test(`retry after a load timeout cannot be settled by the old worker's ${event}`, async (t) => {
    const f = fixture(t);
    const failed = assert.rejects(f.manager.start(modelId), /voice: the model took too long to load/);
    await settle();
    const old = f.children[0];
    f.expire(30_000);
    await failed;
    let outcome = "pending";
    const retry = f.manager.start(modelId).then(
      () => (outcome = "ready"),
      () => (outcome = "error"),
    );
    await settle();
    assert.equal(old.kills, 1, "retry must retire the timed-out initialization");
    assert.equal(old.messages.at(-1).type, "shutdown");
    assert.equal(f.children.length, 2);
    const current = f.children[1];
    old.emit("message", { event, message: "the old initialization failed" });
    old.emit("exit", 1);
    await settle();
    assert.equal(outcome, "pending");
    assert.deepEqual(f.events, []);
    assert.equal(f.timers.size, 1);
    current.emit("message", { event: "ready" });
    await retry;
    assert.equal(outcome, "ready");
    assert.equal(f.timers.size, 0);
    const audio = new Float32Array(1600);
    f.manager.audio(audio);
    assert.equal(current.messages.at(-1).audio, audio);
  });
}
