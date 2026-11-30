import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { setImmediate as settle } from "node:timers/promises";
import { test } from "node:test";
import { runInNewContext } from "node:vm";
import ts from "typescript";

function fixture(dispatch) {
  const source = readFileSync(new URL("../electron/browserRequests.ts", import.meta.url), "utf8");
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
  });
  const exports = {};
  runInNewContext(outputText, {
    exports,
    Error,
    Promise,
    require: (name) => {
      throw new Error(`Unexpected runtime dependency: ${name}`);
    },
  });
  return new exports.BrowserRequestQueue(dispatch);
}

function deferred() {
  let resolve;
  const promise = new Promise((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

const request = (id, sessionId = "session-a") => ({ event: "browser/request", id, sessionId, action: "snapshot" });

test("browser dispatch is deferred and preserves the request and successful reply payload", async () => {
  const calls = [];
  const value = { result: { url: "https://example.test" }, imageBase64: "image", fileBase64: "file", fileName: "x" };
  const queue = fixture(async (req) => {
    calls.push(req);
    return value;
  });
  const req = Object.freeze(request("one"));
  const work = queue.execute(req);
  assert.equal(calls.length, 0);
  const reply = await work;
  assert.equal(calls[0], req);
  assert.deepEqual(structuredClone(reply), { id: "one", ok: true, ...value });
  assert.equal(reply.result, value.result);
});

test("same-session browser actions stay ordered as earlier queue entries finish", async () => {
  const first = deferred();
  const second = deferred();
  const calls = [];
  const queue = fixture((req) => {
    calls.push(req.id);
    if (req.id === "first") return first.promise;
    if (req.id === "second") return second.promise;
    return Promise.resolve({ result: req.id });
  });
  try {
    const a = queue.execute(request("first"));
    const b = queue.execute(request("second"));
    await settle();
    assert.deepEqual(calls, ["first"]);
    first.resolve({ result: "first" });
    await a;
    await settle();
    assert.deepEqual(calls, ["first", "second"]);
    const c = queue.execute(request("third"));
    await settle();
    assert.deepEqual(calls, ["first", "second"]);
    second.resolve({ result: "second" });
    await Promise.all([b, c]);
    assert.deepEqual(calls, ["first", "second", "third"]);
  } finally {
    first.resolve({});
    second.resolve({});
  }
});

test("a slow browser session does not hold up another session", async () => {
  const gate = deferred();
  const calls = [];
  const queue = fixture((req) => {
    calls.push(req.id);
    return req.id === "slow" ? gate.promise : Promise.resolve({ result: "ready" });
  });
  try {
    const slow = queue.execute(request("slow"));
    const fast = await queue.execute(request("fast", "session-b"));
    assert.equal(fast.ok, true);
    assert.deepEqual(calls, ["slow", "fast"]);
    gate.resolve({});
    await slow;
  } finally {
    gate.resolve({});
  }
});

test("failed browser actions keep their error text and allow the next action", async () => {
  for (const [error, text] of [
    [new Error("page closed"), "page closed"],
    ["plain failure", "plain failure"],
    [null, "null"],
    [{ toString: () => "custom failure" }, "custom failure"],
  ]) {
    const queue = fixture(async (req) => {
      if (req.id === "failed") throw error;
      return { result: "after failure" };
    });
    const failed = queue.execute(request("failed"));
    const next = queue.execute(request("next"));
    assert.deepEqual(structuredClone(await failed), { id: "failed", ok: false, error: text });
    assert.deepEqual(structuredClone(await next), { id: "next", ok: true, result: "after failure" });
  }
});

test("a synchronous browser dispatch error becomes a failed reply", async () => {
  const queue = fixture(() => {
    throw new Error("dispatch failed");
  });
  assert.deepEqual(structuredClone(await queue.execute(request("sync"))), {
    id: "sync",
    ok: false,
    error: "dispatch failed",
  });
});

test("browser queues own independent ordering even for the same session id", async () => {
  const gate = deferred();
  const first = fixture(() => gate.promise);
  const second = fixture(async () => ({ result: "other queue" }));
  try {
    const pending = first.execute(request("pending"));
    const reply = await second.execute(request("other"));
    assert.deepEqual(structuredClone(reply), { id: "other", ok: true, result: "other queue" });
    gate.resolve({});
    await pending;
  } finally {
    gate.resolve({});
  }
});
