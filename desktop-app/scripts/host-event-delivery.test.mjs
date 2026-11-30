import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { runInNewContext } from "node:vm";
import ts from "typescript";

function compile(source) {
  return ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
  }).outputText;
}

function fixture() {
  const policy = {};
  runInNewContext(compile(readFileSync(new URL("../electron/browserPolicy.ts", import.meta.url), "utf8")), {
    exports: policy,
    URL,
  });
  const requests = [];
  const forwarded = [];
  const logs = [];
  const policyUrls = [];
  const state = {
    host: null,
    hostReads: 0,
    remote: false,
    execute: (request) => Promise.resolve({ id: request.id, ok: true, result: {} }),
  };
  const routing = {};
  runInNewContext(compile(readFileSync(new URL("../electron/hostEventDelivery.ts", import.meta.url), "utf8")), {
    exports: routing,
    require: (name) => {
      assert.equal(name, "./browserPolicy", "only URL policy is a runtime dependency");
      return {
        remoteOpenRefusal: (url) => {
          policyUrls.push(url);
          return policy.remoteOpenRefusal(url);
        },
      };
    },
  });
  const source = ts.createSourceFile(
    "main.ts",
    readFileSync(new URL("../electron/main.ts", import.meta.url), "utf8"),
    ts.ScriptTarget.Latest,
    true,
  );
  const delivery = source.statements.find(
    (node) =>
      ts.isVariableStatement(node) &&
      node.declarationList.declarations.some((declaration) => declaration.name.getText(source) === "deliverHostEvent"),
  );
  assert.ok(delivery, "main owns host event delivery");
  const exports = {};
  const context = {
    exports,
    createHostEventDelivery: routing.createHostEventDelivery,
    core: {
      get host() {
        state.hostReads++;
        return state.host;
      },
      get connection() {
        return { mode: state.remote ? "ssh" : "local" };
      },
    },
    browsers: {
      execute: (request) => {
        requests.push(request);
        return state.execute(request);
      },
    },
    sendToRenderer: (message) => forwarded.push(message),
    console: { error: (...args) => logs.push(args) },
  };
  runInNewContext(compile(`${delivery.getText(source)}\nexports.deliver = deliverHostEvent;`), context);
  return { deliver: exports.deliver, state, requests, forwarded, logs, policyUrls, policy };
}

function host(failure) {
  const calls = [];
  const endpoint = {
    calls,
    bindCurrentProcess() {
      return this.invoke.bind(this);
    },
    invoke(method, reply) {
      assert.equal(this, endpoint, "retain the host method receiver");
      assert.equal(method, "browserReply");
      calls.push(reply);
      return failure ? Promise.reject(failure) : Promise.resolve(true);
    },
  };
  return endpoint;
}

function deferred() {
  let resolve;
  const promise = new Promise((done) => (resolve = done));
  return { promise, resolve };
}

const settle = () => new Promise(setImmediate);
const request = (extra = {}) => ({
  event: "browser/request",
  id: "request-a",
  sessionId: "session-a",
  action: "tabs",
  ...extra,
});

test("ordinary host events retain identity and bypass browser routing", () => {
  const f = fixture();
  for (const message of [{ event: "chat/delta", delta: "hello" }, { event: "host/restarted" }, { result: false }]) {
    f.deliver(message);
    assert.equal(f.forwarded.at(-1), message);
  }
  assert.equal(f.state.hostReads, 0);
  assert.equal(f.requests.length, 0);
  assert.equal(f.policyUrls.length, 0);
});

test("malformed required browser fields are dropped before dispatch or host lookup", () => {
  const f = fixture();
  for (const key of ["id", "sessionId", "action"]) {
    for (const value of [undefined, null, false, 7, {}, []]) f.deliver(request({ [key]: value }));
  }
  assert.equal(f.state.hostReads, 0);
  assert.equal(f.requests.length, 0);
  assert.equal(f.forwarded.length, 0);
  assert.equal(f.logs.length, 0);
});

test("browser results stay with the requesting host when the current connection changes", async () => {
  const f = fixture();
  const first = host();
  const replacement = host();
  const pending = deferred();
  const oldReply = { id: "request-a", ok: true, imageBase64: "old-image", fileBase64: "old-file", fileName: "old.png" };
  const newReply = { id: "request-b", ok: true, result: { tabs: [] } };
  f.state.host = first;
  f.state.execute = () => pending.promise;
  f.deliver(request());
  f.state.host = replacement;
  f.state.execute = () => Promise.resolve(newReply);
  f.deliver(request({ id: "request-b" }));
  await settle();
  assert.deepEqual(first.calls, []);
  assert.equal(replacement.calls[0], newReply);
  pending.resolve(oldReply);
  await settle();
  assert.equal(first.calls.length, 1);
  assert.equal(first.calls[0], oldReply);
  assert.deepEqual(replacement.calls, [newReply]);
});

test("local browser envelopes are copied, stamped and otherwise preserved", async () => {
  const f = fixture();
  f.state.host = host();
  const extension = { retained: true };
  const original = Object.freeze(request({ fromUser: true, privateNetwork: true, framePath: ["#frame"], extension }));
  f.deliver(original);
  assert.notEqual(f.requests[0], original);
  assert.deepEqual(structuredClone(f.requests[0]), { ...original, fromUser: false });
  assert.equal(f.requests[0].extension, extension);
  assert.equal(f.requests[0].framePath, original.framePath);
  assert.equal(original.fromUser, true);
  // The browser service, rather than this envelope check, validates identifier content.
  f.deliver(request({ id: "", sessionId: "", action: "" }));
  await settle();
  assert.equal(f.requests.length, 2);
  assert.equal(f.state.host.calls.length, 2);
});

test("remote opens retain the existing private-address and invalid-URL refusals", async () => {
  const f = fixture();
  f.state.remote = true;
  f.state.host = host();
  for (const action of ["open", "new_tab"]) {
    for (const url of ["http://localhost:1234", "https://10.0.0.1", "invalid URL"]) {
      const original = Object.freeze(request({ action, url, privateNetwork: true }));
      f.deliver(original);
      assert.deepEqual(structuredClone(f.state.host.calls.at(-1)), {
        id: original.id,
        ok: false,
        error: f.policy.remoteOpenRefusal(url),
      });
      assert.equal(original.privateNetwork, true);
    }
  }
  await settle();
  assert.equal(f.requests.length, 0);
  assert.equal(f.forwarded.length, 0);
  assert.equal(f.policyUrls.length, 6);
});

test("other remote actions still execute with private-network access disabled", async () => {
  const f = fixture();
  f.state.remote = true;
  f.state.host = host();
  for (const extra of [
    { action: "open", url: "https://public.example.test" },
    { action: "new_tab", url: "https://public.example.test" },
    { action: "diagnostics", url: "http://localhost" },
    { action: "open", url: 7 },
  ]) {
    const original = Object.freeze(request({ ...extra, privateNetwork: true, fromUser: true }));
    f.deliver(original);
    assert.deepEqual(structuredClone(f.requests.at(-1)), { ...original, privateNetwork: false, fromUser: false });
    assert.equal(original.privateNetwork, true);
  }
  await settle();
  assert.equal(f.state.host.calls.length, 4);
  assert.deepEqual(f.policyUrls, ["https://public.example.test", "https://public.example.test"]);
});

test("rejected browser replies keep the existing diagnostic and are not retried on another host", async () => {
  for (const remote of [false, true]) {
    const f = fixture();
    const error = new Error("host retired");
    const first = host(error);
    const replacement = host();
    f.state.host = first;
    f.state.remote = remote;
    f.deliver(request(remote ? { action: "open", url: "http://localhost" } : {}));
    await settle();
    f.state.host = replacement;
    assert.equal(first.calls.length, 1);
    assert.deepEqual(f.logs, [["browser reply failed", error]]);
    assert.equal(replacement.calls.length, 0);
  }
});

test("synchronous browser dispatch failures keep their original error", () => {
  const f = fixture();
  f.state.host = host();
  const error = new Error("dispatch failed");
  f.state.execute = () => {
    throw error;
  };
  assert.throws(
    () => f.deliver(request()),
    (value) => value === error,
  );
  assert.equal(f.state.host.calls.length, 0);
  assert.equal(f.logs.length, 0);
});
