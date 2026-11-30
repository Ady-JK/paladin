import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { runInNewContext } from "node:vm";
import ts from "typescript";

function evaluate(source, globals = {}) {
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
  });
  const exports = {};
  runInNewContext(outputText, { exports, ...globals });
  return exports;
}

const read = (name) => readFileSync(new URL(`../electron/${name}.ts`, import.meta.url), "utf8");

const { registerBrowserPrompt } = evaluate(read("browserPrompt"));

function fixture(activity) {
  const dialogs = [];
  const state = {
    activity: activity === undefined ? { receiveDialog: (dialog) => dialogs.push(dialog) } : activity,
    reads: 0,
  };
  let listener;
  const registrations = [];
  registerBrowserPrompt(
    {
      on: (name, callback) => {
        registrations.push(name);
        listener = callback;
      },
    },
    () => {
      state.reads++;
      return state.activity;
    },
  );
  return {
    dialogs,
    state,
    registrations,
    receive: (message = "Question?", value = "default", channel = "paladin-browser-prompt") => {
      const event = { returnValue: Symbol("unanswered") };
      listener(event, channel, message, value);
      return event;
    },
  };
}

function preload(isMainFrame = true) {
  const exposed = new Map();
  const calls = [];
  const state = { reply: "answer" };
  const window = {};
  let install;
  evaluate(read("browserPreload"), {
    process: { isMainFrame },
    window,
    require: (name) => {
      assert.equal(name, "electron", "guest preload must have no other runtime dependencies");
      return {
        ipcRenderer: {
          sendSync: (...args) => {
            calls.push(args);
            return state.reply;
          },
        },
        contextBridge: {
          exposeInMainWorld: (name, value) => {
            exposed.set(name, value);
            window[name] = value;
          },
          executeInMainWorld: ({ func }) => {
            install = func;
          },
        },
      };
    },
  });
  install();
  return { exposed, calls, state, window };
}

test("guest preload exposes only the bounded prompt capability, including in subframes", () => {
  for (const mainFrame of [true, false]) {
    const f = preload(mainFrame);
    assert.deepEqual([...f.exposed.keys()], ["__paladinPrompt"]);
    assert.equal(f.window.paladin, undefined);
    assert.equal(f.window.prompt(), "answer");
    assert.deepEqual(f.calls.pop(), ["paladin-browser-prompt", "", ""]);
    f.state.reply = null;
    assert.equal(f.window.prompt("Choose", "initial"), null);
    assert.deepEqual(f.calls.pop(), ["paladin-browser-prompt", "Choose", "initial"]);
  }
});

test("guest prompt retains coercion, null defaults and UTF-16 text limits", () => {
  const f = preload();
  const prompt = f.exposed.get("__paladinPrompt");
  prompt(null, undefined);
  assert.deepEqual(f.calls.pop(), ["paladin-browser-prompt", "", ""]);
  prompt(0, false);
  assert.deepEqual(f.calls.pop(), ["paladin-browser-prompt", "0", "false"]);
  prompt({ toString: () => "custom" }, { toString: () => "value" });
  assert.deepEqual(f.calls.pop(), ["paladin-browser-prompt", "custom", "value"]);
  const message = "😀".repeat(8001);
  const value = "😀".repeat(1001);
  prompt(message, value);
  assert.deepEqual(f.calls.pop(), ["paladin-browser-prompt", message.slice(0, 16000), value.slice(0, 2000)]);
});

test("prompt listener refuses other channels before consulting page activity", () => {
  const f = fixture();
  assert.deepEqual(f.registrations, ["ipc-message-sync"]);
  assert.equal(f.receive("Question?", "default", "agent:invoke").returnValue, null);
  assert.equal(f.state.reads, 0);
  assert.equal(f.dialogs.length, 0);
});

test("prompt listener rejects unavailable activity and invalid inputs without delivery", () => {
  const f = fixture(null);
  assert.equal(f.receive().returnValue, null);
  f.state.activity = { receiveDialog: (dialog) => f.dialogs.push(dialog) };
  for (const [message, value] of [
    [null, ""],
    [1, ""],
    [{}, ""],
    [[], ""],
    ["", null],
    ["", 1],
    ["", {}],
    ["", []],
    ["x".repeat(16001), ""],
    ["", "x".repeat(2001)],
  ])
    assert.equal(f.receive(message, value).returnValue, null);
  assert.equal(f.dialogs.length, 0);
});

test("accepted prompt waits for its dialog answer and preserves boundary lengths", async () => {
  const f = fixture();
  const message = "m".repeat(16000);
  const value = "v".repeat(2000);
  const event = f.receive(message, value);
  assert.equal(typeof event.returnValue, "symbol");
  const dialog = f.dialogs[0];
  assert.equal(dialog.type(), "prompt");
  assert.equal(dialog.message(), message);
  assert.equal(dialog.defaultValue(), value);
  await dialog.accept("a".repeat(16001));
  assert.equal(event.returnValue, "a".repeat(16000));
  await dialog.accept();
  assert.equal(event.returnValue, "");
  await dialog.accept(42);
  assert.equal(event.returnValue, "42");
  await dialog.dismiss();
  assert.equal(event.returnValue, null);
});

test("prompt delivery reads current activity per call and keeps page registrations separate", () => {
  const first = fixture();
  const second = fixture();
  first.receive();
  first.state.activity = second.state.activity;
  first.receive();
  second.receive();
  first.state.activity = undefined;
  assert.equal(first.receive().returnValue, null);
  assert.equal(first.dialogs.length, 1);
  assert.equal(second.dialogs.length, 2);
  assert.equal(first.state.reads, 3);
});

test("prompt receiver errors propagate unchanged", () => {
  const failure = new Error("receiver failed");
  const f = fixture({
    receiveDialog: () => {
      throw failure;
    },
  });
  assert.throws(
    () => f.receive(),
    (error) => error === failure,
  );
});

test("page activity answers, dismisses duplicate prompts, and releases a pending prompt on close", async () => {
  const { BrowserPageActivity } = evaluate(read("browserActions"));
  const activity = new BrowserPageActivity({ on: () => {} });
  const f = fixture(activity);
  const first = f.receive("First?", "initial");
  assert.equal(activity.pendingDialog().message, "First?");
  assert.equal(f.receive("Duplicate?").returnValue, null);
  assert.equal(typeof first.returnValue, "symbol");
  assert.equal((await activity.answerDialog(true, "chosen")).handled, true);
  assert.equal(first.returnValue, "chosen");
  assert.equal(activity.pendingDialog(), null);
  const pending = f.receive("Closing?");
  activity.close();
  assert.equal(pending.returnValue, null);
  assert.equal(activity.pendingDialog(), null);
  assert.equal((await activity.answerDialog(false, "")).armed, true);
  assert.equal(f.receive("Prearmed?").returnValue, null);
  assert.equal(activity.pendingDialog(), null);
});
