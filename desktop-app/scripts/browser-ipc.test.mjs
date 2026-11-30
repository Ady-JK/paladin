import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { runInNewContext } from "node:vm";
import ts from "typescript";

const channels = [
  "browser:open",
  "browser:action",
  "browser:control",
  "browser:show",
  "browser:setBounds",
  "browser:drop",
  "browser:pick",
  "browser:cancelPick",
  "browser:getNotes",
  "browser:clearNotes",
];

function load(name, imports = {}) {
  const source = readFileSync(new URL(`../electron/${name}.ts`, import.meta.url), "utf8");
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
  });
  const exports = {};
  runInNewContext(outputText, {
    exports,
    Error,
    require: (specifier) => {
      assert.ok(Object.hasOwn(imports, specifier), `unexpected runtime dependency: ${specifier}`);
      return imports[specifier];
    },
  });
  return exports;
}

function fixture() {
  const handlers = new Map();
  const calls = [];
  const result = { ready: true };
  const state = {
    toolsList: () => Promise.resolve(null),
    execute: () => Promise.resolve({ ok: true, result }),
  };
  const connection = { mode: "local" };
  const browsers = {};
  for (const method of [
    "execute",
    "setPrivateNetwork",
    "setControl",
    "show",
    "setBounds",
    "drop",
    "pick",
    "cancelPick",
    "getNotes",
    "clearNotes",
  ]) {
    browsers[method] = (...args) => {
      calls.push([method, ...args]);
      return method === "execute" ? state.execute(...args) : result;
    };
  }
  const guestPolicy = load("guestPolicy");
  const { registerBrowserIpc } = load("browserUiIpc", {
    "./guestPolicy": guestPolicy,
    "./browserIpc": load("browserIpc", { "./guestPolicy": guestPolicy }),
  });
  registerBrowserIpc({
    browsers,
    isLocal: () => connection.mode === "local",
    toolsList: () => {
      calls.push(["toolsList"]);
      return state.toolsList();
    },
    handle: (channel, handler) => {
      assert.ok(!handlers.has(channel), `duplicate registration: ${channel}`);
      handlers.set(channel, handler);
    },
  });
  return {
    calls,
    connection,
    handlers,
    result,
    state,
    invoke: (channel, ...args) => handlers.get(channel)({}, ...args),
  };
}

test("browser IPC registers the complete toolbar capability set", () => {
  assert.deepEqual([...fixture().handlers.keys()], channels);
});

test("invalid browser IPC requests have no service effects or request IDs", async () => {
  const f = fixture();
  for (const args of [
    [null, "https://example.test"],
    ["bad/session", "https://example.test"],
    ["session-a", 42],
  ]) {
    await assert.rejects(async () => f.invoke("browser:open", ...args), /browser: invalid arguments/);
  }
  for (const args of [
    [null, { action: "tabs" }],
    ["session-a", null],
    ["session-a", { action: "evaluate" }],
  ]) {
    await assert.rejects(async () => f.invoke("browser:action", ...args), /browser: (invalid|unsupported)/);
  }
  for (const channel of channels.filter(
    (name) => !["browser:open", "browser:action", "browser:setBounds"].includes(name),
  )) {
    await assert.rejects(async () => f.invoke(channel, "bad/session", "agent"), /browser: invalid session/);
  }
  await assert.rejects(
    async () => f.invoke("browser:control", "bad/session", "other"),
    /^Error: invalid browser owner$/,
  );
  assert.deepEqual(f.calls, []);
  await f.invoke("browser:action", "session-a", { action: "tabs" });
  assert.equal(f.calls[0][1].id, "ui-1");
});

test("browser controls delegate validated values and preserve returned values", () => {
  const f = fixture();
  const bounds = Object.freeze({ x: -3.5, y: 0.25, width: 0, height: 400, extra: "retained" });
  for (const [channel, method, args] of [
    ["browser:control", "setControl", ["session-a", "agent"]],
    ["browser:control", "setControl", ["session-a", "user"]],
    ["browser:show", "show", ["session-a"]],
    ["browser:show", "show", [null]],
    ["browser:setBounds", "setBounds", [bounds]],
    ["browser:pick", "pick", ["session-a"]],
    ["browser:cancelPick", "cancelPick", ["session-a"]],
    ["browser:getNotes", "getNotes", ["session-a"]],
    ["browser:clearNotes", "clearNotes", ["session-a"]],
  ]) {
    assert.equal(f.invoke(channel, ...args), f.result);
    assert.deepEqual(f.calls.at(-1), [method, ...args]);
  }
  assert.equal(f.invoke("browser:drop", "session-a"), true);
  assert.deepEqual(f.calls.at(-1), ["drop", "session-a"]);
  assert.equal(f.calls[4][1], bounds);
});

test("browser bounds keep finite-number rules and reject before delegation", async () => {
  const f = fixture();
  for (const value of [null, undefined, {}, [], "bounds", { x: 0, y: 0, width: -1, height: 1 }]) {
    await assert.rejects(async () => f.invoke("browser:setBounds", value), /browser: invalid bounds/);
  }
  for (const key of ["x", "y", "width", "height"]) {
    for (const value of [NaN, Infinity, -Infinity, "1", null]) {
      await assert.rejects(
        async () => f.invoke("browser:setBounds", { x: 0, y: 0, width: 1, height: 1, [key]: value }),
        /browser: invalid bounds/,
      );
    }
  }
  assert.deepEqual(f.calls, []);
  // Preserve the existing structural object check, including arrays with fields.
  const bounds = Object.assign([], { x: -1, y: -2, width: 0, height: 0 });
  assert.equal(f.invoke("browser:setBounds", bounds), f.result);
  assert.equal(f.calls[0][1], bounds);
});

test("open refreshes network behavior at execution time and shares IDs with actions", async () => {
  const f = fixture();
  let release;
  const tools = new Promise((resolve) => (release = resolve));
  f.state.toolsList = () => tools;
  const pending = f.invoke("browser:open", "session-a", "https://example.test");
  try {
    assert.deepEqual(f.calls, [["toolsList"]]);
    await f.invoke("browser:action", "session-b", { action: "tabs", sessionId: "forged", fromUser: false });
    f.connection.mode = "ssh";
    release({ behavior: { webPrivateNetwork: true } });
    assert.equal(await pending, f.result);
    assert.deepEqual(structuredClone(f.calls.slice(1)), [
      ["execute", { event: "browser/request", id: "ui-1", sessionId: "session-b", action: "tabs", fromUser: true }],
      [
        "execute",
        {
          event: "browser/request",
          id: "ui-2",
          sessionId: "session-a",
          action: "open",
          fromUser: true,
          url: "https://example.test",
        },
      ],
    ]);
  } finally {
    release(null);
    await pending.catch(() => undefined);
  }
});

test("local opens retain network policy on lookup failure and update only from behavior", async () => {
  const f = fixture();
  for (const [tools, expected] of [
    [{ behavior: { webPrivateNetwork: true } }, [true]],
    [{ behavior: { webPrivateNetwork: false } }, [false]],
    [{ behavior: {} }, [false]],
    [{}, []],
    [null, []],
  ]) {
    f.calls.length = 0;
    f.state.toolsList = () => Promise.resolve(tools);
    assert.equal(await f.invoke("browser:open", "session-a", "arbitrary input reaches browser URL policy"), f.result);
    assert.deepEqual(
      f.calls.filter(([name]) => name === "setPrivateNetwork").map(([, value]) => value),
      expected,
    );
    assert.equal(f.calls.at(-1)[1].url, "arbitrary input reaches browser URL policy");
  }
  f.calls.length = 0;
  f.state.toolsList = () => Promise.reject(new Error("host restarting"));
  assert.equal(await f.invoke("browser:open", "session-a", "https://example.test"), f.result);
  assert.deepEqual(
    f.calls.map(([name]) => name),
    ["toolsList", "execute"],
  );
});

test("browser operation failures keep service errors and existing fallback text", async () => {
  const f = fixture();
  for (const [channel, args, fallback] of [
    ["browser:open", ["session-a", "https://example.test"], "browser open failed"],
    ["browser:action", ["session-a", { action: "tabs" }], "browser action failed"],
  ]) {
    for (const message of ["page refused", "", undefined, null]) {
      f.state.execute = () => Promise.resolve({ ok: false, error: message });
      await assert.rejects(
        async () => f.invoke(channel, ...args),
        (error) => error.message === (message ?? fallback),
      );
    }
    const failure = new Error("transport unavailable");
    f.state.execute = () => Promise.reject(failure);
    await assert.rejects(
      async () => f.invoke(channel, ...args),
      (error) => error === failure,
    );
  }
});

test("browser IPC registrations own independent request IDs", async () => {
  const a = fixture();
  const b = fixture();
  await a.invoke("browser:action", "session-a", { action: "tabs" });
  await b.invoke("browser:action", "session-a", { action: "tabs" });
  await a.invoke("browser:open", "session-a", "https://example.test");
  assert.deepEqual(
    a.calls.filter(([name]) => name === "execute").map(([, req]) => req.id),
    ["ui-1", "ui-2"],
  );
  assert.deepEqual(
    b.calls.filter(([name]) => name === "execute").map(([, req]) => req.id),
    ["ui-1"],
  );
});
