import { readFileSync } from "node:fs";
import { type ChildProcess } from "node:child_process";
import path from "node:path";
import { test, expect } from "@playwright/test";
import { createHostEventDelivery } from "../electron/hostEventDelivery";
import { type BrowserReply } from "../contracts/browser";
import {
  agentHostFile,
  deadlineFor,
  isReadMethod,
  LineSplitter,
  restartDelay,
  Sidecar,
  type HostMessage,
} from "../electron/sidecar";

// A minimal JSONL host: answers ping/echo, emits an event on "emit",
// dies on "crash", and exits cleanly when stdin closes.
const FAKE_HOST = `
const rl = require("node:readline").createInterface({ input: process.stdin });
const out = (o) => process.stdout.write(JSON.stringify(o) + "\\n");
const deaf = process.env.FAKE_DEAF_MS ? Date.now() + Number(process.env.FAKE_DEAF_MS) : 0;
const browserReplies = [];
// FAKE_HOLD_PING=ok|fail keeps a readiness ping pending, reports that it
// arrived, and answers it only after stdin closes, while the process lives on.
const holdPing = process.env.FAKE_HOLD_PING;
let heldPing = null;
rl.on("line", (line) => {
  const req = JSON.parse(line);
  if (req.method === "ping" && holdPing) {
    heldPing = req.id;
    return out({ event: "fixture/ping-held" });
  }
  if (req.method === "browserReply") browserReplies.push(req.params);
  if (req.method === "browserReplies") return out({ id: req.id, ok: true, result: browserReplies });
  if (req.method === "wire") {
    for (const packet of req.params.lines) process.stdout.write(packet.replaceAll("@id@", req.id) + "\\n");
    return out({ id: req.id, ok: true, result: "wire fallback" });
  }
  if (req.method === "crash") process.exit(3);
  if (req.method === "hang") return;
  if (req.method === "hold") return out({ event: "fixture/pending", id: req.id });
  if (req.method === "big") return process.stdout.write('{"junk":"' + "x".repeat(req.params.n) + '"}\\n');
  if (req.method === "ping" && Date.now() < deaf) return;
  if (req.method === "garbled") return process.stdout.write('{"id":"' + req.id + '","ok":tru\\n');
  if (req.method === "shapeless") return out({ id: req.id });
  if (req.method === "junk") { process.stdout.write("null\\n42\\n[]\\n"); return out({ id: req.id, ok: true, result: 1 }); }
  if (req.method === "fail") return out({ id: req.id, ok: false, error: "nope" });
  if (req.method === "emit") out({ event: "turn/done", sessionId: "s1" });
  out({ id: req.id, ok: true, result: { method: req.method, params: req.params, pid: process.pid } });
});
rl.on("close", () => {
  if (heldPing === null) process.exit(0);
  if (holdPing === "ok") out({ id: heldPing, ok: true, result: "late" });
  else out({ id: heldPing, ok: false, error: "late failure" });
  out({ event: "fixture/after-stdin-close" });
  setTimeout(() => process.exit(0), 300);
});
`;

const fast = { initialMs: 20, maxMs: 200, stableMs: 10_000 };

function fakeHost(over: Partial<ConstructorParameters<typeof Sidecar>[0]> = {}) {
  const events: HostMessage[] = [];
  let restarts = 0;
  const sidecar = new Sidecar({
    command: process.execPath,
    args: ["-e", FAKE_HOST],
    onEvent: (msg) => events.push(msg),
    onRestart: () => restarts++,
    log: () => undefined,
    backoff: fast,
    ...over,
  });
  return { sidecar, events, restarts: () => restarts };
}

async function waitFor(check: () => boolean, ms = 3000): Promise<void> {
  const until = Date.now() + ms;
  while (!check()) {
    if (Date.now() > until) throw new Error("timed out");
    await new Promise((r) => setTimeout(r, 10));
  }
}

function hostOutput(sidecar: Sidecar) {
  // Keep the real stream so tests can deterministically deliver a queued data
  // callback after retirement, without racing the OS or exposing a production API.
  const child = (sidecar as unknown as { child: ChildProcess | null }).child;
  if (!child?.stdout) throw new Error("fixture host has no stdout");
  return child.stdout;
}

test("invoke resolves results, rejects host errors, and forwards events", async () => {
  const { sidecar, events } = fakeHost();
  sidecar.start();
  try {
    await expect(sidecar.invoke("echo", { a: 1 })).resolves.toMatchObject({ method: "echo", params: { a: 1 } });
    await expect(sidecar.invoke("fail")).rejects.toThrow("nope");
    await sidecar.invoke("emit");
    expect(events).toEqual([{ event: "turn/done", sessionId: "s1" }]);
  } finally {
    await sidecar.stop(1000);
  }
});

test("string events take precedence over reply fields and retain unknown payloads", async () => {
  const { sidecar, events } = fakeHost();
  sidecar.start();
  try {
    const packet = { event: "", id: "@id@", ok: false, error: "not a reply", tool: "opaque", extra: { value: 7 } };
    await expect(sidecar.invoke("wire", { lines: [JSON.stringify(packet)] }, 5000)).resolves.toBe("wire fallback");
    expect(events).toEqual([{ ...packet, id: expect.any(String) }]);
    for (const event of [null, 0, false, {}, []]) {
      await expect(
        sidecar.invoke("wire", { lines: [JSON.stringify({ event, id: "@id@", ok: true, result: "reply" })] }, 5000),
      ).resolves.toBe("reply");
    }
    expect(events).toHaveLength(1);
  } finally {
    await sidecar.stop(1000);
  }
});

test("reply success requires a boolean and preserves missing or falsey results", async () => {
  const { sidecar } = fakeHost();
  sidecar.start();
  try {
    for (const result of [undefined, null, false, 0, "", { nested: [1, null] }]) {
      await expect(
        sidecar.invoke("wire", { lines: [JSON.stringify({ id: "@id@", ok: true, result, error: "ignored" })] }, 5000),
      ).resolves.toEqual(result);
    }
    for (const ok of [undefined, null, 0, 1, "true", {}, []]) {
      await expect(
        sidecar.invoke("wire", { lines: [JSON.stringify({ id: "@id@", ok, result: "must not resolve" })] }, 5000),
      ).rejects.toHaveProperty("message", "agent-host sent a malformed reply to wire");
    }
    await expect(sidecar.invoke("ping")).resolves.toBeTruthy();
  } finally {
    await sidecar.stop(1000);
  }
});

test("host error text retains string, object-message and fallback rules", async () => {
  const { sidecar } = fakeHost();
  sidecar.start();
  try {
    for (const [error, message] of [
      ["failed", "failed"],
      [" ", " "],
      ["", "agent error"],
      [{ message: "details", code: 7 }, "details"],
      [{ message: "" }, ""],
      [{ message: 7 }, "agent error"],
      [null, "agent error"],
      [false, "agent error"],
      [[], "agent error"],
      [undefined, "agent error"],
    ]) {
      await expect(
        sidecar.invoke("wire", { lines: [JSON.stringify({ id: "@id@", ok: false, error, result: "ignored" })] }, 5000),
      ).rejects.toHaveProperty("message", message);
    }
    await expect(sidecar.invoke("ping")).resolves.toBeTruthy();
  } finally {
    await sidecar.stop(1000);
  }
});

test("stray values and unknown replies keep diagnostics and leave the pending call alone", async () => {
  const logs: string[] = [];
  const { sidecar, events } = fakeHost({ log: (line) => logs.push(line) });
  const longValue = JSON.stringify("x".repeat(300));
  const lines = ["", " \t ", "null", "42", "[]", longValue, "{}", '{"ok":true}', '{"id":"unknown","ok":false}'];
  sidecar.start();
  try {
    await expect(sidecar.invoke("wire", { lines }, 5000)).resolves.toBe("wire fallback");
    expect(events).toEqual([]);
    expect(logs).toEqual(
      ["null", "42", "[]", longValue].map((line) => `[agent-host] unexpected line: ${line.slice(0, 200)}`),
    );
    for (const broken of ['{"id":"@id@","ok":tru', 'not JSON {"id":"@id@"}']) {
      await expect(sidecar.invoke("wire", { lines: [broken] }, 5000)).rejects.toHaveProperty(
        "message",
        "agent-host sent a malformed reply to wire",
      );
    }
    await expect(sidecar.invoke("wire", { lines: ['{"id":"unknown","ok":', '{"id":"","ok":'] }, 5000)).resolves.toBe(
      "wire fallback",
    );
    expect(logs.filter((line) => line.startsWith("[agent-host] non-JSON line:"))).toHaveLength(4);
  } finally {
    await sidecar.stop(1000);
  }
});

test("a crashed host fails in-flight calls, restarts, and serves again", async () => {
  const { sidecar, restarts } = fakeHost();
  sidecar.start();
  try {
    const first = (await sidecar.invoke("ping")) as { pid: number };
    const inFlight = sidecar.invoke("hang");
    await expect(sidecar.invoke("crash")).rejects.toThrow("agent-host exited");
    await expect(inFlight).rejects.toThrow("agent-host exited");
    await waitFor(() => restarts() === 1);
    const second = (await sidecar.invoke("ping")) as { pid: number };
    expect(second.pid).not.toBe(first.pid);
  } finally {
    await sidecar.stop(1000);
  }
});

test("retired stdout cannot publish events or settle calls belonging to a replacement child", async () => {
  const logs: string[] = [];
  const { sidecar, events, restarts } = fakeHost({ maxLineBytes: 512, log: (line) => logs.push(line) });
  sidecar.start();
  try {
    const retiredOutput = hostOutput(sidecar);
    await sidecar.invoke("ping");
    await expect(sidecar.invoke("crash")).rejects.toThrow("agent-host exited");
    await waitFor(() => restarts() === 1);
    const pending = sidecar.invoke("hold");
    let settled = false;
    void pending.then(
      () => {
        settled = true;
      },
      () => {
        settled = true;
      },
    );
    await waitFor(() => events.some((event) => event.event === "fixture/pending"));
    const id = events.find((event) => event.event === "fixture/pending")?.id;
    if (typeof id !== "string") throw new Error("fixture did not announce its pending call");
    const before = [...events];
    const stale =
      [
        JSON.stringify({ id, ok: true, result: "retired result" }),
        JSON.stringify({ event: "browser/request", id: "browser-1", sessionId: "s1", action: "tabs" }),
        JSON.stringify({ event: "turn/done", sessionId: "s1" }),
        "not JSON",
        "x".repeat(600),
      ].join("\n") + "\n";
    expect(retiredOutput.emit("data", Buffer.from(stale))).toBe(true);
    await sidecar.invoke("ping");
    expect(settled).toBe(false);
    expect(events).toEqual(before);
    expect(logs.some((line) => /non-JSON line|unexpected line|line exceeded/.test(line))).toBe(false);
    await sidecar.invoke("wire", { lines: [JSON.stringify({ id, ok: true, result: "current result" })] });
    await expect(pending).resolves.toBe("current result");
    await sidecar.invoke("emit");
    expect(events.at(-1)).toEqual({ event: "turn/done", sessionId: "s1" });
  } finally {
    await sidecar.stop(1000);
  }
});

test("a callback replacing the child retires the remaining lines and overflow in its old chunk", async () => {
  const events: HostMessage[] = [];
  const logs: string[] = [];
  let stopped = Promise.resolve();
  const { sidecar } = fakeHost({
    maxLineBytes: 512,
    log: (line) => logs.push(line),
    onEvent: (message) => {
      events.push(message);
      if (message.event === "fixture/replace") {
        stopped = sidecar.stop(1000);
        sidecar.start();
      }
    },
  });
  sidecar.start();
  try {
    await sidecar.invoke("ping");
    const chunk =
      [
        JSON.stringify({ event: "fixture/replace" }),
        JSON.stringify({ event: "chat/delta", delta: "retired text" }),
        "not JSON",
        "x".repeat(600),
      ].join("\n") + "\n";
    hostOutput(sidecar).emit("data", Buffer.from(chunk));
    expect(events).toEqual([{ event: "fixture/replace" }]);
    expect(logs.some((line) => /non-JSON line|unexpected line|line exceeded/.test(line))).toBe(false);
    await sidecar.invoke("emit");
    expect(events.at(-1)).toEqual({ event: "turn/done", sessionId: "s1" });
  } finally {
    await Promise.all([stopped, sidecar.stop(1000)]);
  }
});

test("calls while the host is down fail fast instead of hanging", async () => {
  const { sidecar } = fakeHost({ backoff: { initialMs: 5000, maxMs: 5000, stableMs: 10_000 } });
  sidecar.start();
  try {
    await expect(sidecar.invoke("crash")).rejects.toThrow();
    await expect(sidecar.invoke("ping")).rejects.toThrow("agent-host is not running");
  } finally {
    await sidecar.stop(1000);
  }
});

test("delayed browser results cannot cross a child restart even when the request ID is reused", async () => {
  let finishOld: (reply: BrowserReply) => void = () => {
    throw new Error("browser request has not started");
  };
  const pendingOld = new Promise<BrowserReply>((resolve) => {
    finishOld = resolve;
  });
  const attempts: Promise<unknown>[] = [];
  const errors: unknown[] = [];
  let executions = 0;
  const freshReply = { id: "browser-1", ok: true, result: { tabs: [] } };
  const { sidecar, restarts } = fakeHost({ onEvent: (message) => deliver(message) });
  const deliver = createHostEventDelivery({
    currentHost: () => {
      const invoke = sidecar.bindCurrentProcess();
      return {
        invoke: (method, reply) => {
          const pending = invoke(method, reply);
          attempts.push(pending);
          return pending;
        },
      };
    },
    isRemote: () => false,
    execute: () => (++executions === 1 ? pendingOld : Promise.resolve(freshReply)),
    forward: () => {
      throw new Error("browser requests must not reach the renderer");
    },
    onReplyError: (error) => errors.push(error),
  });
  const browserEvent = JSON.stringify({
    event: "browser/request",
    id: "browser-1",
    sessionId: "session-a",
    action: "tabs",
  });
  sidecar.start();
  try {
    const first = (await sidecar.invoke("ping")) as { pid: number };
    await sidecar.invoke("wire", { lines: [browserEvent] });
    expect(executions).toBe(1);
    await expect(sidecar.invoke("crash")).rejects.toThrow("agent-host exited");
    await waitFor(() => restarts() === 1);
    const second = (await sidecar.invoke("ping")) as { pid: number };
    expect(second.pid).not.toBe(first.pid);
    await sidecar.invoke("wire", { lines: [browserEvent] });
    await waitFor(() => attempts.length === 1);
    await expect(attempts[0]).resolves.toBeTruthy();
    const oldReply = {
      id: "browser-1",
      ok: true,
      imageBase64: "retired-image",
      fileBase64: "retired-file",
      fileName: "old.png",
    };
    finishOld(oldReply);
    await waitFor(() => attempts.length === 2);
    // A round trip is also a barrier after any incorrectly sent stale reply.
    const received = await sidecar.invoke("browserReplies");
    expect(received).toEqual([freshReply]);
    await expect(attempts[1]).rejects.toThrow("agent-host process changed");
    expect(errors).toHaveLength(1);
    await expect(sidecar.invoke("ping")).resolves.toHaveProperty("pid", second.pid);
  } finally {
    finishOld({ id: "browser-1", ok: false, error: "fixture cleanup" });
    await sidecar.stop(1000);
  }
});

test("process-bound invokes retain live results and deadlines without adopting a later child", async () => {
  const { sidecar } = fakeHost();
  const unstarted = sidecar.bindCurrentProcess();
  await expect(unstarted("ping")).rejects.toThrow("agent-host is not running");
  sidecar.start();
  try {
    const first = (await sidecar.invoke("ping")) as { pid: number };
    await expect(unstarted("ping")).rejects.toThrow("agent-host process changed");
    const invoke = sidecar.bindCurrentProcess();
    await expect(invoke("echo", { value: false })).resolves.toMatchObject({
      method: "echo",
      params: { value: false },
      pid: first.pid,
    });
    await expect(invoke("ping")).resolves.toMatchObject({ method: "ping", params: {}, pid: first.pid });
    await expect(invoke("fail")).rejects.toThrow("nope");
    await expect(invoke("hang", {}, 20)).rejects.toThrow("agent-host did not answer hang within 0.02s");
    await sidecar.stop(1000);
    await expect(invoke("ping")).rejects.toThrow("agent-host process changed");
    sidecar.start();
    const second = (await sidecar.invoke("ping")) as { pid: number };
    expect(second.pid).not.toBe(first.pid);
    await expect(invoke("ping")).rejects.toThrow("agent-host process changed");
    await expect(sidecar.bindCurrentProcess()("ping")).resolves.toHaveProperty("pid", second.pid);
  } finally {
    await sidecar.stop(1000);
  }
});

test("stop closes stdin, waits for exit, and never restarts", async () => {
  const { sidecar, restarts } = fakeHost();
  sidecar.start();
  await sidecar.invoke("ping");
  await sidecar.stop(1000);
  expect(sidecar.running).toBe(false);
  await new Promise((r) => setTimeout(r, 100));
  expect(restarts()).toBe(0);
  await expect(sidecar.invoke("ping")).rejects.toThrow("agent-host is not running");
});

test("stop settles when a sidecar fails to spawn before shutdown", async () => {
  const logs: string[] = [];
  const { sidecar, restarts } = fakeHost({
    command: test.info().outputPath("missing-agent-host"),
    args: [],
    log: (line) => logs.push(line),
  });
  sidecar.start();
  let stopped = false;
  const stopping = Promise.all([sidecar.stop(50), sidecar.stop(50), sidecar.stop(50)]).then(() => {
    stopped = true;
  });
  await expect.poll(() => stopped, { timeout: 1500 }).toBe(true);
  await stopping;
  expect(logs.filter((line) => line.includes("spawn failed"))).toHaveLength(1);
  expect(sidecar.running).toBe(false);
  expect(restarts()).toBe(0);
  await expect(sidecar.invoke("ping")).rejects.toThrow("agent-host is not running");
});

test("a missing binary is retried with backoff, not thrown", async () => {
  const logs: string[] = [];
  const sidecar = new Sidecar({
    command: "/nonexistent/agent-host",
    onEvent: () => undefined,
    onRestart: () => undefined,
    log: (line) => logs.push(line),
    backoff: fast,
  });
  sidecar.start();
  await waitFor(() => logs.filter((l) => l.includes("spawn failed")).length >= 2);
  await sidecar.stop(100);
});

test("restart delay doubles up to the cap", () => {
  expect([0, 1, 2, 3, 4, 10].map((n) => restartDelay(n, { initialMs: 500, maxMs: 4000, stableMs: 0 }))).toEqual([
    500, 1000, 2000, 4000, 4000, 4000,
  ]);
});

test("agent-host binary name carries .exe only on Windows", () => {
  expect(agentHostFile("win32")).toBe("agent-host.exe");
  expect(agentHostFile("darwin")).toBe("agent-host");
  expect(agentHostFile("linux")).toBe("agent-host");
});

test("a call past its deadline rejects; a mutation says it may have completed", async () => {
  const { sidecar } = fakeHost({ deadlines: { readMs: 80, writeMs: 120, longMs: 1000 } });
  sidecar.start();
  try {
    await sidecar.invoke("ping", {}, 5000); // wait out start-up
    const started = Date.now();
    await expect(sidecar.invoke("listSessions", {})).resolves.toBeTruthy();
    // "hang" is unknown, so it is treated as a mutation.
    await expect(sidecar.invoke("hang")).rejects.toThrow(
      /did not answer hang within 0\.12s; it may still have completed/,
    );
    expect(Date.now() - started).toBeLessThan(1000);
    // The host is still usable after a timeout.
    await expect(sidecar.invoke("ping")).resolves.toBeTruthy();
  } finally {
    await sidecar.stop(1000);
  }
});

test("deadlines are picked per method", () => {
  const d = { readMs: 1, writeMs: 2, longMs: 3 };
  expect(deadlineFor("listSessions", d)).toBe(1);
  expect(deadlineFor("attach", d)).toBe(1);
  expect(deadlineFor("deleteSession", d)).toBe(2);
  expect(deadlineFor("somethingNew", d)).toBe(2);
  expect(deadlineFor("sideQuestion", d)).toBe(3);
  expect(isReadMethod("listSessions")).toBe(true);
  expect(isReadMethod("submitChat")).toBe(false);
});

test("too many pending calls are refused instead of queued forever", async () => {
  const { sidecar } = fakeHost({ maxPending: 3 });
  sidecar.start();
  try {
    const hung = [sidecar.invoke("hang"), sidecar.invoke("hang"), sidecar.invoke("hang")];
    await expect(sidecar.invoke("ping")).rejects.toThrow("agent-host is busy");
    await expect(sidecar.invoke("crash")).rejects.toThrow("agent-host is busy");
    hung.forEach((p) => p.catch(() => undefined));
  } finally {
    await sidecar.stop(1000);
  }
});

test("one oversized request is refused before it reaches the host", async () => {
  const { sidecar } = fakeHost({ maxBufferedBytes: 128 });
  sidecar.start();
  try {
    await expect(sidecar.invoke("ping")).resolves.toBeTruthy();
    await expect(sidecar.invoke("echo", { text: "x".repeat(256) })).rejects.toThrow("agent-host is busy");
    await expect(sidecar.invoke("ping")).resolves.toBeTruthy();
  } finally {
    await sidecar.stop(1000);
  }
});

test("a malformed reply rejects its call; stray JSON values do not break the bridge", async () => {
  const logs: string[] = [];
  const { sidecar } = fakeHost({ log: (line) => logs.push(line) });
  sidecar.start();
  try {
    await expect(sidecar.invoke("garbled")).rejects.toThrow("malformed reply to garbled");
    await expect(sidecar.invoke("shapeless")).rejects.toThrow("malformed reply to shapeless");
    await expect(sidecar.invoke("junk")).resolves.toBe(1);
    await expect(sidecar.invoke("ping")).resolves.toBeTruthy();
    expect(logs.some((l) => l.includes("unexpected line"))).toBe(true);
  } finally {
    await sidecar.stop(1000);
  }
});

test("a restarted host is announced only once it answers a ping", async () => {
  // The fake ignores pings for its first 300ms of life.
  const { sidecar, restarts } = fakeHost({ env: { ...process.env, FAKE_DEAF_MS: "300" } });
  sidecar.start();
  try {
    await expect(sidecar.invoke("crash")).rejects.toThrow("agent-host exited");
    const crashedAt = Date.now();
    await waitFor(() => restarts() === 1, 5000);
    expect(Date.now() - crashedAt).toBeGreaterThanOrEqual(280);
    await expect(sidecar.invoke("echo")).resolves.toBeTruthy();
  } finally {
    await sidecar.stop(1000);
  }
});

for (const answer of ["ok", "fail"]) {
  test(`a readiness ping answered (${answer}) while stop drains is not announced`, async () => {
    const logs: string[] = [];
    const { sidecar, events, restarts } = fakeHost({
      env: { ...process.env, FAKE_HOLD_PING: answer },
      log: (line) => logs.push(line),
    });
    sidecar.start();
    try {
      await expect(sidecar.invoke("crash")).rejects.toThrow("agent-host exited");
      await waitFor(() => events.some((e) => e.event === "fixture/ping-held"), 5000);
      const stopped = sidecar.stop(5000);
      await waitFor(() => events.some((e) => e.event === "fixture/after-stdin-close"), 5000);
      await stopped;
      expect(restarts()).toBe(0);
      expect(logs.some((line) => line.includes("announcing anyway"))).toBe(false);
    } finally {
      await sidecar.stop(1000);
    }
  });
}

test("the read list matches the host's dispatcher classes", () => {
  const src = readFileSync(path.join(__dirname, "../../core/cmd/agent-host/methods.go"), "utf8");
  const classOf = new Map([...src.matchAll(/"(\w+)":\s*\{\s*class:\s*(run\w+)/g)].map((m) => [m[1], m[2]]));
  const protocol = readFileSync(path.join(__dirname, "../PROTOCOL.md"), "utf8");
  const documented = new Set([...protocol.matchAll(/^\| `([a-z][a-zA-Z0-9]*)` \|/gm)].map((m) => m[1]));
  expect(documented.size).toBeGreaterThan(50);
  expect([...classOf.keys()].sort()).toEqual([...documented].sort());
  // Runs on the read pool but stops a child: a mutation for deadlines.
  const sideEffects = new Set(["interruptAgent"]);
  for (const [method, cls] of classOf) {
    if (cls === "runRead" && !sideEffects.has(method)) expect(isReadMethod(method), method).toBe(true);
    if (isReadMethod(method)) expect(["runRead", "runInline"], method).toContain(cls);
  }
});

test("a host line over the cap restarts the host instead of growing memory", async () => {
  const { sidecar, restarts } = fakeHost({ maxLineBytes: 4096 });
  sidecar.start();
  try {
    await sidecar.invoke("ping");
    await expect(sidecar.invoke("big", { n: 20_000 })).rejects.toThrow(/exited|exceeded/);
    await waitFor(() => restarts() === 1);
    await expect(sidecar.invoke("echo", { ok: 1 })).resolves.toMatchObject({ method: "echo" });
  } finally {
    await sidecar.stop(1000);
  }
});

test("a line at the cap is delivered", async () => {
  const { sidecar } = fakeHost({ maxLineBytes: 4096 });
  sidecar.start();
  try {
    await expect(sidecar.invoke("echo", { pad: "y".repeat(1500) })).resolves.toMatchObject({ method: "echo" });
  } finally {
    await sidecar.stop(1000);
  }
});

test("LineSplitter joins chunks, keeps multibyte text whole, and reports overflow once", () => {
  const lines: string[] = [];
  let overflows = 0;
  const split = new LineSplitter(
    16,
    (line) => lines.push(line),
    () => overflows++,
  );
  const bytes = Buffer.from("héllo\nwörld\n", "utf8");
  split.push(bytes.subarray(0, 2)); // splits the two-byte é
  split.push(bytes.subarray(2, 9));
  split.push(bytes.subarray(9));
  expect(lines).toEqual(["héllo", "wörld"]);
  split.push(Buffer.from("a".repeat(20)));
  split.push(Buffer.from("b".repeat(20) + "\nnext\n"));
  expect(overflows).toBe(1);
  expect(lines).toEqual(["héllo", "wörld"]); // nothing after an overflow is trusted
});

test("a host that keeps crashing is given up on, announced once, and can be started again", async () => {
  let gaveUp = 0;
  let spawns = 0;
  const sidecar = new Sidecar({
    command: process.execPath,
    args: ["-e", "process.exit(1)"],
    onEvent: () => undefined,
    onRestart: () => undefined,
    onGiveUp: () => gaveUp++,
    log: (line) => {
      if (line.includes("exited")) spawns++;
    },
    backoff: { initialMs: 5, maxMs: 20, stableMs: 10_000 },
    maxCrashes: 3,
  });
  sidecar.start();
  await waitFor(() => gaveUp === 1);
  await new Promise((r) => setTimeout(r, 150));
  expect(gaveUp).toBe(1);
  expect(spawns).toBe(3);
  await expect(sidecar.invoke("ping")).rejects.toThrow(/repeated crashes/);
  sidecar.start();
  await waitFor(() => gaveUp === 2);
  await sidecar.stop(500);
});
