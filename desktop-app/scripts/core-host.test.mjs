import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { runInNewContext } from "node:vm";
import ts from "typescript";

function compile(source) {
  return ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020, esModuleInterop: true },
  }).outputText;
}

function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((done, fail) => {
    resolve = done;
    reject = fail;
  });
  return { promise, resolve, reject };
}

const settle = () => new Promise(setImmediate);
const remote = (target) => ({ mode: "ssh", target, binary: "/fixture/agent-host" });

function fixture() {
  const initial = { mode: "local" };
  const actions = [];
  const created = [];
  const files = new Map();
  const state = {
    connection: initial,
    ping: async () => ({ ok: true }),
    stop: async () => {},
    writeError: null,
    renameError: null,
  };
  function host(name, selected) {
    return {
      name,
      selected,
      running: true,
      start() {
        actions.push(["start", name]);
        state.start?.(this);
      },
      invoke(method, params, deadline) {
        assert.equal(this.name, name);
        actions.push(["invoke", name, method, params, deadline]);
        return state.ping(this);
      },
      async stop(grace) {
        assert.equal(this.name, name);
        actions.push(["stop", name, grace]);
        await state.stop(this);
        this.running = false;
      },
    };
  }
  state.host = host("initial", initial);
  const fs = {
    writeFileSync(file, body, options) {
      actions.push(["write", file, body, options]);
      if (state.writeError) throw state.writeError;
      files.set(file, body);
    },
    renameSync(from, to) {
      actions.push(["rename", from, to]);
      if (state.renameError) throw state.renameError;
      files.set(to, files.get(from));
      files.delete(from);
    },
  };
  const policy = {};
  runInNewContext(compile(readFileSync(new URL("../electron/remote.ts", import.meta.url), "utf8")), {
    exports: policy,
  });
  const exports = {};
  runInNewContext(compile(readFileSync(new URL("../electron/coreHost.ts", import.meta.url), "utf8")), {
    exports,
    Error,
    require: (name) => {
      if (name === "node:fs") return fs;
      assert.equal(name, "./remote", `unexpected runtime dependency: ${name}`);
      return policy;
    },
  });
  const initialHost = state.host;
  let booting = true;
  const owner = new exports.CoreHost(initial, {
    connectionFile: () => "/profile/core-connection.json",
    createHost: (selected) => {
      if (booting) {
        booting = false;
        return initialHost;
      }
      const candidate = host(`candidate-${created.length + 1}`, selected);
      created.push(candidate);
      return candidate;
    },
    onChanged: () => {
      actions.push(["changed", "agent:event", { event: "host/restarted" }]);
      state.changed?.();
    },
  });
  Object.defineProperty(state, "host", { get: () => owner.host });
  Object.defineProperty(state, "connection", { get: () => owner.connection });
  return { switchTo: owner.switchTo.bind(owner), close: owner.close.bind(owner), state, created, actions, files };
}

test("switching preserves probe, persistence, retirement and activation ordering", async () => {
  const f = fixture();
  const result = await f.switchTo({ ...remote("alpha"), ignored: true });
  assert.deepEqual(structuredClone(result), remote("alpha"));
  assert.equal(f.state.host, f.created[0]);
  assert.equal(f.state.connection, result);
  assert.deepEqual(structuredClone(f.actions), [
    ["start", "candidate-1"],
    ["invoke", "candidate-1", "ping", {}, 12000],
    ["write", "/profile/core-connection.json.tmp", JSON.stringify(remote("alpha")), { mode: 0o600 }],
    ["rename", "/profile/core-connection.json.tmp", "/profile/core-connection.json"],
    ["stop", "initial", 10000],
    ["changed", "agent:event", { event: "host/restarted" }],
  ]);
});

test("overlapping switches retire each previous host before creating the next candidate", async () => {
  const f = fixture();
  const gate = deferred();
  f.state.stop = (host) => (host.name === "initial" ? gate.promise : Promise.resolve());
  const first = f.switchTo(remote("alpha"));
  const second = f.switchTo(remote("beta"));
  try {
    await settle();
    assert.equal(f.created.length, 1, "the second candidate must wait for the first handoff");
    gate.resolve();
    await Promise.all([first, second]);
    assert.equal(f.state.host, f.created[1]);
    assert.equal(f.created[0].running, false, "the superseded candidate must not be orphaned");
    assert.equal(f.created[1].running, true);
    assert.deepEqual(
      f.actions.filter(([kind]) => kind === "stop"),
      [
        ["stop", "initial", 10000],
        ["stop", "candidate-1", 10000],
      ],
    );
    assert.equal(f.files.get("/profile/core-connection.json"), JSON.stringify(remote("beta")));
  } finally {
    gate.resolve();
    await Promise.allSettled([first, second]);
  }
});

test("failed probe and persistence keep the current host and clean up their candidate", async () => {
  for (const stage of ["probe", "write", "rename"]) {
    const f = fixture();
    const original = f.state.host;
    const error = new Error(`${stage} failed`);
    if (stage === "probe") f.state.ping = () => Promise.reject(error);
    if (stage === "write") f.state.writeError = error;
    if (stage === "rename") f.state.renameError = error;
    await assert.rejects(f.switchTo(remote("alpha")), (actual) => actual === error);
    assert.equal(f.state.host, original);
    assert.deepEqual(f.state.connection, { mode: "local" });
    assert.deepEqual(
      f.actions.filter(([kind]) => kind === "stop"),
      [["stop", "candidate-1", 1000]],
    );
    assert.equal(f.created[0].running, false);
    assert.equal(original.running, true);
  }
});

test("a failed switch releases the queue for the next request", async () => {
  const f = fixture();
  const error = new Error("probe failed");
  f.state.ping = (host) => (host.name === "candidate-1" ? Promise.reject(error) : Promise.resolve({ ok: true }));
  const results = await Promise.allSettled([f.switchTo(remote("alpha")), f.switchTo(remote("beta"))]);
  assert.equal(results[0].status, "rejected");
  assert.equal(results[0].reason, error);
  assert.equal(results[1].status, "fulfilled");
  assert.equal(f.state.host, f.created[1]);
  assert.equal(f.created[0].running, false);
  assert.equal(f.files.get("/profile/core-connection.json"), JSON.stringify(remote("beta")));
});

test("validation remains immediate and queued settings are snapshotted", async () => {
  const f = fixture();
  const ping = deferred();
  f.state.ping = (host) => (host.name === "candidate-1" ? ping.promise : Promise.resolve({ ok: true }));
  const first = f.switchTo(remote("alpha"));
  const input = remote("beta");
  const second = f.switchTo(input);
  input.target = "mutated";
  input.binary = "relative";
  try {
    await assert.rejects(f.switchTo(null), /invalid core connection/);
    await settle();
    assert.equal(f.created.length, 1);
    ping.resolve({ ok: true });
    await Promise.all([first, second]);
    assert.deepEqual(structuredClone(f.state.connection), remote("beta"));
  } finally {
    ping.resolve({ ok: true });
    await Promise.allSettled([first, second]);
  }
});

test("invalid ping results retain their error and candidate cleanup", async () => {
  for (const value of [null, false, {}, { ok: false }, { ok: 1 }]) {
    const f = fixture();
    f.state.ping = async () => value;
    await assert.rejects(f.switchTo(remote("alpha")), /remote core did not answer ping/);
    assert.equal(f.created[0].running, false);
    assert.equal(f.state.host.name, "initial");
    assert.equal(f.files.size, 0);
  }
});

test("startup failure cleans its candidate and a publication error leaves the committed host active", async () => {
  const f = fixture();
  const startError = new Error("start failed");
  f.state.start = () => {
    throw startError;
  };
  await assert.rejects(f.switchTo(remote("alpha")), (error) => error === startError);
  assert.equal(f.created[0].running, false);
  f.state.start = null;
  const changedError = new Error("renderer unavailable");
  f.state.changed = () => {
    throw changedError;
  };
  await assert.rejects(f.switchTo(remote("beta")), (error) => error === changedError);
  assert.equal(f.state.host, f.created[1]);
  assert.equal(f.created[1].running, true);
  assert.deepEqual(structuredClone(f.state.connection), remote("beta"));
});

test("close stops the probing and active hosts, drains the queue and seals admission", async () => {
  const f = fixture();
  const initial = f.state.host;
  const ping = deferred();
  const candidateStop = deferred();
  const activeStop = deferred();
  f.state.ping = () => ping.promise;
  f.state.stop = (host) => {
    if (host === initial) return activeStop.promise;
    ping.reject(new Error("probe stopped"));
    return candidateStop.promise;
  };
  const switches = Promise.allSettled([f.switchTo(remote("alpha")), f.switchTo(remote("beta"))]);
  await settle();
  const closing = f.close(8000);
  assert.equal(f.close(1), closing);
  let finished = false;
  void closing.then(() => {
    finished = true;
  });
  try {
    await settle();
    assert.equal(f.created.length, 1);
    assert.equal(finished, false);
    candidateStop.resolve();
    await settle();
    assert.equal(finished, false, "shutdown must also join active-host retirement");
    activeStop.resolve();
    await closing;
    assert.equal(initial.running, false);
    assert.equal(f.created[0].running, false);
    assert.equal(f.files.size, 0);
    assert.equal(
      (await switches).every((result) => result.status === "rejected"),
      true,
    );
    await assert.rejects(f.switchTo(remote("gamma")), /core connection is closing/);
    assert.equal(f.created.length, 1);
  } finally {
    ping.reject(new Error("fixture cleanup"));
    candidateStop.resolve();
    activeStop.resolve();
    await Promise.allSettled([closing, switches]);
  }
});

test("close during retirement cannot activate a stopped candidate", async () => {
  const f = fixture();
  const gate = deferred();
  f.state.stop = (host) => (host.name === "initial" ? gate.promise : Promise.resolve());
  const switching = Promise.allSettled([f.switchTo(remote("alpha"))]);
  await settle();
  assert.equal(f.files.get("/profile/core-connection.json"), JSON.stringify(remote("alpha")));
  const closing = f.close(8000);
  gate.resolve();
  await closing;
  assert.equal((await switching)[0].status, "rejected");
  assert.equal(f.state.host.name, "initial");
  assert.equal(f.created[0].running, false);
  assert.equal(f.actions.filter(([kind]) => kind === "changed").length, 0);
});

test("close joins all cleanup attempts and preserves multiple stop errors", async () => {
  const f = fixture();
  const ping = deferred();
  const candidateError = new Error("candidate stop failed");
  const activeError = new Error("active stop failed");
  const activeStop = deferred();
  f.state.ping = () => ping.promise;
  f.state.stop = (host) => {
    if (host.name === "initial") return activeStop.promise;
    ping.reject(new Error("probe interrupted"));
    return Promise.reject(candidateError);
  };
  const switching = Promise.allSettled([f.switchTo(remote("alpha"))]);
  await settle();
  const closing = f.close(8000);
  const checked = assert.rejects(closing, (error) => {
    assert.equal(error.message, "core hosts failed to stop");
    assert.equal(error.errors[0], candidateError);
    assert.equal(error.errors[1], activeError);
    return true;
  });
  await settle();
  activeStop.reject(activeError);
  await checked;
  await switching;
});

test("reentrant close shares the same cleanup operation", async () => {
  const f = fixture();
  let entered = false;
  let nested;
  f.state.stop = () => {
    if (!entered) {
      entered = true;
      nested = f.close(1);
    }
    return Promise.resolve();
  };
  const closing = f.close(8000);
  await closing;
  await nested;
  assert.equal(nested, closing);
  assert.deepEqual(
    f.actions.filter(([kind]) => kind === "stop"),
    [["stop", "initial", 8000]],
  );
});

test("a failed candidate cleanup retains ownership until it can be retired", async () => {
  const f = fixture();
  const probeError = new Error("probe failed");
  const cleanupError = new Error("cleanup failed");
  f.state.ping = (host) => (host.name === "candidate-1" ? Promise.reject(probeError) : Promise.resolve({ ok: true }));
  let attempts = 0;
  f.state.stop = (host) =>
    host.name === "candidate-1" && ++attempts === 1 ? Promise.reject(cleanupError) : Promise.resolve();
  await assert.rejects(f.switchTo(remote("alpha")), (error) => error === cleanupError);
  assert.equal(f.created[0].running, true);
  await f.switchTo(remote("beta"));
  assert.equal(f.created[0].running, false);
  assert.equal(f.state.host, f.created[1]);
});
