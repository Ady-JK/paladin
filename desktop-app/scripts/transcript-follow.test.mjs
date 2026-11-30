import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { runInNewContext } from "node:vm";
import ts from "typescript";

function fixture() {
  const source = readFileSync(new URL("../src/features/transcriptFollow.ts", import.meta.url), "utf8");
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
  });
  const exports = {};
  runInNewContext(outputText, { exports });
  const frames = [];
  const changed = [];
  const follow = new exports.TranscriptFollow(
    (callback) => frames.push(callback),
    () => changed.push(follow.following),
  );
  const tick = () => {
    const ready = frames.splice(0);
    for (const callback of ready) callback();
  };
  return { follow, frames, changed, tick };
}

test("following starts pinned and explicit changes schedule no work", () => {
  const { follow, frames, changed } = fixture();
  assert.equal(follow.following, true);
  follow.unpin();
  assert.equal(follow.following, false);
  follow.pin();
  assert.equal(follow.following, true);
  assert.equal(frames.length, 0);
  assert.deepEqual(changed, []);
});

test("an upward input blocks an already queued pin before its own frame", () => {
  const { follow, frames, changed, tick } = fixture();
  const observed = [];
  frames.push(() => observed.push(follow.following));
  follow.leaveOnInput({ defaultPrevented: false });
  assert.equal(follow.following, false);
  tick();
  assert.deepEqual(observed, [false]);
  assert.deepEqual(changed, [false]);
  assert.equal(follow.following, false);
});

test("late cancellation preserves following for an already queued pin", () => {
  const { follow, frames, changed, tick } = fixture();
  const observed = [];
  const event = { defaultPrevented: false };
  frames.push(() => observed.push(follow.following));
  follow.leaveOnInput(event);
  event.defaultPrevented = true;
  assert.equal(follow.following, true);
  tick();
  assert.deepEqual(observed, [true]);
  assert.deepEqual(changed, [true]);
  assert.equal(follow.following, true);
});

test("inputs share one frame and any uncancelled input still opts out", () => {
  for (const cancelBoth of [false, true]) {
    const { follow, frames, changed, tick } = fixture();
    const first = { defaultPrevented: false };
    const second = { defaultPrevented: false };
    follow.leaveOnInput(first);
    follow.leaveOnInput(second);
    assert.equal(frames.length, 1);
    first.defaultPrevented = cancelBoth;
    second.defaultPrevented = true;
    assert.equal(follow.following, cancelBoth);
    tick();
    assert.equal(follow.following, cancelBoth);
    assert.deepEqual(changed, [cancelBoth]);
  }
});

test("an explicit pin supersedes pending inputs", () => {
  const { follow, changed, tick } = fixture();
  follow.leaveOnInput({ defaultPrevented: false });
  follow.pin();
  tick();
  assert.equal(follow.following, true);
  assert.deepEqual(changed, []);
});

test("late cancellation cannot undo a deliberate unpin", () => {
  const { follow, changed, tick } = fixture();
  const event = { defaultPrevented: false };
  follow.leaveOnInput(event);
  follow.unpin();
  event.defaultPrevented = true;
  tick();
  assert.equal(follow.following, false);
  assert.deepEqual(changed, []);
});

test("a newer input after an explicit pin uses the pending frame", () => {
  const { follow, frames, changed, tick } = fixture();
  follow.leaveOnInput({ defaultPrevented: false });
  follow.pin();
  follow.leaveOnInput({ defaultPrevented: false });
  assert.equal(frames.length, 1);
  tick();
  assert.equal(follow.following, false);
  assert.deepEqual(changed, [false]);
});

test("cancelled input never resumes a reader who has already scrolled away", () => {
  const { follow, frames, changed, tick } = fixture();
  follow.unpin();
  follow.leaveOnInput({ defaultPrevented: true });
  assert.equal(frames.length, 0);
  const event = { defaultPrevented: false };
  follow.leaveOnInput(event);
  event.defaultPrevented = true;
  tick();
  assert.equal(follow.following, false);
  assert.deepEqual(changed, [false]);
});
