import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { runInNewContext } from "node:vm";
import ts from "typescript";

function load(file, imports = {}, globals = {}) {
  const source = readFileSync(new URL(`../electron/${file}.ts`, import.meta.url), "utf8");
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
  });
  const exports = {};
  runInNewContext(outputText, {
    exports,
    require: (name) => {
      assert.ok(Object.hasOwn(imports, name), `unexpected runtime dependency: ${name}`);
      return imports[name];
    },
    ...globals,
  });
  return exports;
}

function fixture() {
  const handlers = new Map();
  const listeners = new Map();
  const logs = [];
  const { createTrustedIpc } = load(
    "trustedIpc",
    { "./mainWindowPolicy": load("mainWindowPolicy") },
    {
      console: { error: (...args) => logs.push(args) },
    },
  );
  let contents;
  const ipc = createTrustedIpc(
    {
      handle: (channel, handler) => handlers.set(channel, handler),
      on: (channel, listener) => listeners.set(channel, listener),
    },
    () => contents,
  );
  return {
    ipc,
    handlers,
    listeners,
    logs,
    setContents: (value) => {
      contents = value;
    },
  };
}

function appContents() {
  return { mainFrame: { url: "file:///paladin/index.html" } };
}

function eventFor(contents) {
  return { sender: contents, senderFrame: contents.mainFrame };
}

function browserActions() {
  return load("browserIpc", { "./guestPolicy": load("guestPolicy") });
}

test("privileged requests refuse absent windows, guests and same-URL iframes", () => {
  const { ipc, handlers, logs, setContents } = fixture();
  let calls = 0;
  ipc.handle("example:read", () => {
    calls++;
  });
  const invoke = handlers.get("example:read");
  const contents = appContents();
  assert.throws(() => invoke(eventFor(contents)), /privileged IPC requires the Paladin main frame/);
  setContents(contents);
  const badEvents = [
    { sender: {}, senderFrame: contents.mainFrame },
    { sender: contents, senderFrame: { url: contents.mainFrame.url } },
    { sender: contents, senderFrame: null },
  ];
  for (const event of badEvents) {
    assert.throws(() => invoke(event), /privileged IPC requires the Paladin main frame/);
  }
  setContents({ mainFrame: null });
  assert.throws(() => invoke({ sender: {}, senderFrame: null }), /privileged IPC requires the Paladin main frame/);
  assert.equal(calls, 0);
  assert.equal(logs.length, 5);
  assert.deepEqual(logs[0], ["[ipc] refused example:read from file:///paladin/index.html"]);
  assert.deepEqual(logs[3], ["[ipc] refused example:read from unknown frame"]);
});

test("trusted requests preserve event, argument and return-value identity", () => {
  const { ipc, handlers, setContents } = fixture();
  const contents = appContents();
  setContents(contents);
  const event = eventFor(contents);
  const argument = { path: "/workspace" };
  const result = { ready: true };
  let received;
  ipc.handle("example:read", (...args) => {
    received = args;
    return result;
  });
  assert.equal(handlers.get("example:read")(event, argument, null, 7), result);
  assert.deepEqual(received, [event, argument, null, 7]);
});

test("caller identity is checked against the current window after recreation", () => {
  const { ipc, handlers, setContents } = fixture();
  ipc.handle("example:read", () => "ok");
  const invoke = handlers.get("example:read");
  const oldWindow = appContents();
  setContents(oldWindow);
  assert.equal(invoke(eventFor(oldWindow)), "ok");
  const nextWindow = appContents();
  setContents(nextWindow);
  assert.throws(() => invoke(eventFor(oldWindow)), /privileged IPC requires the Paladin main frame/);
  assert.equal(invoke(eventFor(nextWindow)), "ok");
  setContents(undefined);
  assert.throws(() => invoke(eventFor(nextWindow)), /privileged IPC requires the Paladin main frame/);
});

test("handler exceptions and rejected promises keep their original errors", async () => {
  const { ipc, handlers, setContents } = fixture();
  const contents = appContents();
  setContents(contents);
  const failure = new Error("operation failed");
  ipc.handle("example:throw", () => {
    throw failure;
  });
  assert.throws(
    () => handlers.get("example:throw")(eventFor(contents)),
    (error) => error === failure,
  );
  ipc.handle("example:reject", () => Promise.reject(failure));
  await assert.rejects(handlers.get("example:reject")(eventFor(contents)), (error) => error === failure);
});

test("fire-and-forget calls silently drop untrusted frames and retain payloads", () => {
  const { ipc, listeners, logs, setContents } = fixture();
  const received = [];
  const samples = new Float32Array([0.25, -0.25]);
  ipc.on("voice:audio", (...args) => received.push(args));
  const send = listeners.get("voice:audio");
  const contents = appContents();
  send(eventFor(contents), samples);
  setContents(contents);
  send({ sender: contents, senderFrame: { url: contents.mainFrame.url } }, samples);
  assert.equal(received.length, 0);
  assert.equal(logs.length, 0);
  const event = eventFor(contents);
  send(event, samples);
  assert.equal(received.length, 1);
  assert.equal(received[0][0], event);
  assert.equal(received[0][1], samples);
});

test("user browser actions preserve the supported action set and trusted envelope", () => {
  const { browserUserAction } = browserActions();
  let allocated = 0;
  const actions = [
    "tabs",
    "new_tab",
    "switch_tab",
    "close_tab",
    "back",
    "forward",
    "reload",
    "viewport",
    "diagnostics",
    "dialog",
  ];
  for (const action of actions) {
    const request = browserUserAction(
      "session-a",
      {
        action,
        event: "forged",
        id: "forged",
        sessionId: "other",
        fromUser: false,
        privateNetwork: true,
        files: [{ name: "private" }],
        selector: "#unrelated",
      },
      () => `ui-${++allocated}`,
    );
    assert.deepEqual(structuredClone(request), {
      event: "browser/request",
      id: `ui-${allocated}`,
      sessionId: "session-a",
      action,
      fromUser: true,
    });
  }
  assert.equal(allocated, actions.length);
});

test("user browser arguments retain field types, false values and text bounds", () => {
  const { browserUserAction } = browserActions();
  const raw = {
    action: "dialog",
    tabId: "tab-a",
    url: "https://example.test/",
    width: 800,
    height: 600,
    mobile: false,
    accept: false,
    text: "x".repeat(16001),
  };
  const copy = structuredClone(raw);
  const request = browserUserAction("session-a", raw, () => "ui-1");
  assert.deepEqual(structuredClone(request), {
    event: "browser/request",
    id: "ui-1",
    sessionId: "session-a",
    action: "dialog",
    fromUser: true,
    ...raw,
    text: raw.text.slice(0, 16000),
  });
  assert.deepEqual(raw, copy);
  const ignored = browserUserAction(
    "session-a",
    {
      action: "tabs",
      tabId: 1,
      url: {},
      width: "800",
      height: null,
      mobile: 1,
      accept: "yes",
      text: [],
    },
    () => "ui-2",
  );
  assert.deepEqual(structuredClone(ignored), {
    event: "browser/request",
    id: "ui-2",
    sessionId: "session-a",
    action: "tabs",
    fromUser: true,
  });
});

test("browser action validation preserves errors and does not allocate ids for rejected input", () => {
  const { browserUserAction, requireSessionId } = browserActions();
  let allocated = 0;
  const allocate = () => `ui-${++allocated}`;
  for (const sessionId of [null, undefined, 7, "", "../workspace", "a".repeat(129)]) {
    assert.throws(() => requireSessionId(sessionId), /^Error: browser: invalid session$/);
    assert.throws(() => browserUserAction(sessionId, null, allocate), /^Error: browser: invalid session$/);
  }
  for (const value of [null, undefined, false, 7, "tabs"]) {
    assert.throws(() => browserUserAction("session-a", value, allocate), /^Error: browser: invalid request$/);
  }
  for (const value of [{}, [], { action: 1 }, { action: "open" }, { action: "upload" }, { action: "evaluate" }]) {
    assert.throws(() => browserUserAction("session-a", value, allocate), /^Error: browser: unsupported user action$/);
  }
  assert.equal(allocated, 0);
  assert.equal(browserUserAction("session-a", { action: "tabs" }, allocate).id, "ui-1");
});
