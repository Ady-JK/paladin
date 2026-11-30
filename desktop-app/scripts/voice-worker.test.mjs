import assert from "node:assert/strict";
import { once } from "node:events";
import { copyFile, mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import { test } from "node:test";
import { Worker } from "node:worker_threads";

// Execute the actual worker module, without source rewriting. Only its WASM
// dependency and Electron's parent port are replaced at their boundaries.
const binding = `
let plan = {};
let loads = 0;
let modelCloses = 0;
const streams = [];
export function configure(value) { plan = value; }
export function snapshot() { return { loads, modelCloses, streams }; }
export const Transcriber = {
  async load() {
    loads++;
    return {
      createStream() {
        const faults = plan;
        const state = { calls: [], closed: false };
        streams.push(state);
        let listener;
        return {
          addListener(value) { listener = value; },
          start() { state.calls.push(["start"]); },
          addAudio(samples, rate) { state.calls.push(["audio", Array.from(samples), rate]); },
          transcribe() {
            state.calls.push(["transcribe"]);
            listener.onLineStarted({ line: { id: "partial", text: "hello", lastTranscriptionLatencyMs: 12 } });
          },
          stop() {
            state.calls.push(["stop"]);
            listener.onLineCompleted({ line: { id: "final", text: "finished" } });
            if (faults.stopError) throw new Error(faults.stopError);
          },
          close() {
            state.calls.push(["close"]);
            if (faults.closeError) throw new Error(faults.closeError);
            state.closed = true;
          },
        };
      },
      close() { modelCloses++; },
    };
  },
};
`;

const driver = `
const { EventEmitter } = require("node:events");
const { parentPort, workerData } = require("node:worker_threads");
const { pathToFileURL } = require("node:url");
(async () => {
  const binding = await import(pathToFileURL(workerData + "/wasm/dist/transcriber.js").href);
  const port = new EventEmitter();
  process.parentPort = port;
  let events;
  let loaded;
  port.postMessage = (event) => {
    events.push(event);
    if (event.event === "ready" || event.event === "error") loaded?.();
  };
  await import(pathToFileURL(workerData + "/worker.mjs").href);
  parentPort.on("message", async ({ id, message, plan }) => {
    binding.configure(plan ?? {});
    events = [];
    const loading = message.type === "load" ? new Promise((resolve) => { loaded = resolve; }) : null;
    port.emit("message", { data: message });
    if (loading) await loading;
    loaded = null;
    parentPort.postMessage({ id, events, ...binding.snapshot() });
  });
  parentPort.postMessage({ ready: true });
})();
`;

async function fixture(t) {
  const root = await mkdtemp(path.join(os.tmpdir(), "paladin-voice-worker-"));
  let worker;
  let exited;
  t.after(async () => {
    if (worker) {
      await worker.terminate();
      await exited;
    }
    await rm(root, { recursive: true, force: true });
  });
  await mkdir(path.join(root, "wasm", "dist"), { recursive: true });
  const modelDir = path.join(root, "model");
  await mkdir(modelDir);
  await writeFile(path.join(root, "package.json"), '{"type":"module"}');
  await writeFile(path.join(root, "wasm", "dist", "transcriber.js"), binding);
  await copyFile(new URL("../voice-worker/worker.mjs", import.meta.url), path.join(root, "worker.mjs"));
  worker = new Worker(driver, { eval: true, workerData: root, stderr: true });
  exited = new Promise((resolve) => worker.once("exit", resolve));
  let stderr = "";
  worker.stderr.setEncoding("utf8");
  worker.stderr.on("data", (data) => (stderr += data));
  const [ready] = await once(worker, "message", { signal: AbortSignal.timeout(5000) });
  assert.deepEqual(ready, { ready: true });
  let nextId = 0;
  const request = async (message, plan) => {
    const id = ++nextId;
    const response = once(worker, "message", { signal: AbortSignal.timeout(5000) });
    worker.postMessage({ id, message, plan });
    const [result] = await response;
    assert.equal(result.id, id);
    return result;
  };
  return {
    request,
    load: (plan) => request({ type: "load", dir: modelDir, arch: 2 }, plan),
    modelDir,
    async expectLog(pattern) {
      const signal = AbortSignal.timeout(5000);
      while (!pattern.test(stderr)) await once(worker.stderr, "data", { signal });
      assert.match(stderr, pattern);
    },
  };
}

const finalLine = (index = 0) => ({ event: "line", index, id: "final", text: "finished", complete: true });

test("voice worker flushes before stopping and reuses its warm model with fresh line indexes", async (t) => {
  const f = await fixture(t);
  assert.deepEqual((await f.load()).events, [{ event: "ready", arch: 2, dir: f.modelDir }]);
  const audio = await f.request({ type: "audio", audio: new Float32Array([0.25, -0.5]) });
  assert.deepEqual(audio.events, [
    { event: "line", index: 0, id: "partial", text: "hello", complete: false, latencyMs: 12 },
  ]);
  const stopped = await f.request({ type: "stop" });
  assert.deepEqual(stopped.events, [finalLine(1), { event: "stopped" }]);
  assert.deepEqual(stopped.streams, [
    { calls: [["start"], ["audio", [0.25, -0.5], 16000], ["transcribe"], ["stop"], ["close"]], closed: true },
  ]);
  await f.load();
  const second = await f.request({ type: "stop" });
  assert.deepEqual(second.events, [finalLine(), { event: "stopped" }]);
  assert.equal(second.loads, 1);
  assert.equal(second.streams.length, 2);
  assert.ok(second.streams.every((stream) => stream.closed));
  const shutdown = await f.request({ type: "shutdown" });
  assert.deepEqual(shutdown.events, [{ event: "shutdown" }]);
  assert.equal(shutdown.modelCloses, 1);
});

for (const closeError of [undefined, "secondary close failure"]) {
  test(`voice worker closes after a stop failure${closeError ? " even when cleanup throws" : ""}`, async (t) => {
    const f = await fixture(t);
    await f.load({ stopError: "primary flush failure", closeError });
    const failed = await f.request({ type: "stop" });
    assert.deepEqual(failed.events, [finalLine(), { event: "error", message: "primary flush failure" }]);
    assert.deepEqual(failed.streams[0].calls, [["start"], ["stop"], ["close"]]);
    assert.equal(failed.streams[0].closed, !closeError);
    await f.load();
    const next = await f.request({ type: "stop" });
    assert.equal(next.loads, 1);
    assert.deepEqual(next.events, [finalLine(), { event: "stopped" }]);
    assert.equal(next.streams[1].closed, true);
    if (closeError) await f.expectLog(/\[voice-worker\] close: secondary close failure/);
  });
}

test("voice worker preserves a close error after a successful flush", async (t) => {
  const f = await fixture(t);
  await f.load({ closeError: "close failure" });
  const failed = await f.request({ type: "stop" });
  assert.deepEqual(failed.events, [finalLine(), { event: "error", message: "close failure" }]);
  assert.deepEqual(failed.streams[0].calls, [["start"], ["stop"], ["close"]]);
  assert.equal(failed.streams[0].closed, false);
  await f.load();
  assert.deepEqual((await f.request({ type: "stop" })).events, [finalLine(), { event: "stopped" }]);
});

test("voice worker retains best-effort cancel, replacement and shutdown cleanup", async (t) => {
  const f = await fixture(t);
  assert.deepEqual((await f.request({ type: "stop" })).events, [{ event: "stopped" }]);
  await f.load({ closeError: "cancel cleanup failure" });
  const cancelled = await f.request({ type: "cancel" });
  assert.deepEqual(cancelled.events, [{ event: "cancelled" }]);
  assert.deepEqual(cancelled.streams[0].calls, [["start"], ["close"]]);
  await f.load();
  await f.load();
  const shutdown = await f.request({ type: "shutdown" });
  assert.deepEqual(shutdown.events, [{ event: "shutdown" }]);
  assert.equal(shutdown.loads, 1);
  assert.equal(shutdown.modelCloses, 1);
  assert.deepEqual(shutdown.streams[1], { calls: [["start"], ["close"]], closed: true });
  assert.deepEqual(shutdown.streams[2], { calls: [["start"], ["close"]], closed: true });
});
