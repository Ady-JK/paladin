import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { runInNewContext } from "node:vm";
import ts from "typescript";

const bundled = "/bundle/voice/models";
const user = "/data/voice/models";
const valid = { id: "tiny", label: "Tiny", arch: 2 };

function fixture(entries) {
  const imports = {
    "node:fs": {
      existsSync: () => true,
      readdirSync: (root) => {
        const names = entries.get(root);
        if (names instanceof Error) throw names;
        return names ?? [];
      },
      statSync: (dir) => {
        const record = entries.get(dir);
        if (record instanceof Error) throw record;
        return { isDirectory: () => record !== false };
      },
      readFileSync: (file) => {
        const record = entries.get(file);
        if (record instanceof Error || record === undefined) throw new Error("unreadable model");
        return typeof record === "string" ? record : JSON.stringify(record);
      },
    },
    "node:path": path.posix,
    "./sidecar": { paladinDataDir: () => "/data" },
    electron: { app: { isPackaged: false } },
  };
  function load(file) {
    const source = readFileSync(new URL(`../electron/${file}.ts`, import.meta.url), "utf8");
    const { outputText } = ts.transpileModule(source, {
      compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020, esModuleInterop: true },
    });
    const exports = {};
    runInNewContext(outputText, {
      exports,
      __dirname: "/bundle/electron",
      require: (name) => {
        assert.ok(Object.hasOwn(imports, name), `unexpected runtime dependency: ${name}`);
        return imports[name];
      },
    });
    return exports;
  }
  imports["./voiceModels"] = load("voiceModels");
  imports["./voiceEvents"] = load("voiceEvents");
  const { VoiceManager } = load("voice");
  return new VoiceManager();
}

function files(bundleModels = {}, userModels = {}) {
  const entries = new Map();
  for (const [root, models] of [
    [bundled, bundleModels],
    [user, userModels],
  ]) {
    entries.set(root, Object.keys(models));
    for (const [name, metadata] of Object.entries(models)) entries.set(`${root}/${name}/model.json`, metadata);
  }
  return entries;
}

test("voice catalog merges roots, keeps the first model ID and sorts by architecture then label", () => {
  const manager = fixture(
    files(
      { tiny: valid, renamed: { id: "tiny", label: "Later duplicate", arch: 2 } },
      {
        tiny: { ...valid, label: "User duplicate" },
        zebra: { id: "zebra", label: "Zebra", arch: 4 },
        alpha: { id: "alpha", label: "Alpha", arch: 4 },
        medium: { id: "medium", label: "Medium", arch: 5 },
      },
    ),
  );
  assert.deepEqual(
    structuredClone(manager.models()).map(({ id, label, source }) => ({ id, label, source })),
    [
      { id: "tiny", label: "Tiny", source: "bundled" },
      { id: "alpha", label: "Alpha", source: "user" },
      { id: "zebra", label: "Zebra", source: "user" },
      { id: "medium", label: "Medium", source: "user" },
    ],
  );
});

test("voice catalog skips failed roots, non-directories and individual filesystem failures", () => {
  const entries = files({}, { tiny: valid, file: valid, unreadable: valid, vanished: valid });
  entries.set(bundled, new Error("root unavailable"));
  entries.set(`${user}/file`, false);
  entries.set(`${user}/unreadable/model.json`, new Error("permission denied"));
  entries.set(`${user}/vanished`, new Error("directory disappeared"));
  assert.deepEqual(structuredClone(fixture(entries).models()), [
    { ...valid, language: "en", description: undefined, source: "user" },
  ]);
});

test("invalid voice metadata cannot become a selectable model", () => {
  const invalid = [
    "not JSON",
    JSON.stringify(valid).padEnd(65_537, " "),
    null,
    [],
    true,
    { ...valid, id: "../tiny" },
    { ...valid, id: "Uppercase" },
    { ...valid, id: "x".repeat(65) },
    { ...valid, id: 42 },
    { ...valid, label: "  " },
    { ...valid, label: "x".repeat(121) },
    { ...valid, label: null },
    { ...valid, arch: "2" },
    { ...valid, arch: 3 },
  ];
  for (const metadata of invalid) {
    assert.deepEqual(structuredClone(fixture(files({ invalid: metadata })).models()), []);
  }
  assert.equal(fixture(files({ valid: JSON.stringify(valid).padEnd(65_536, " ") })).models().length, 1);
});

test("voice metadata retains text bounds, whitespace rules and optional defaults", () => {
  const model = {
    id: "a".repeat(64),
    label: `  ${"x".repeat(120)}  `,
    arch: 5,
    language: "  ",
    description: "😀".repeat(121),
    extra: "not exposed",
  };
  const manager = fixture(files({ valid: model }));
  assert.deepEqual(structuredClone(manager.models()), [
    {
      id: model.id,
      label: model.label.trim(),
      arch: 5,
      language: "  ",
      description: model.description.slice(0, 240),
      source: "bundled",
    },
  ]);
  for (const language of [undefined, "", 42]) {
    const [result] = fixture(files({ valid: { ...valid, language, description: 7 } })).models();
    assert.equal(result.language, "en");
    assert.equal(result.description, undefined);
  }
});

test("voice catalog reads each call and returns independently mutable snapshots", () => {
  const entries = files({ tiny: valid });
  const manager = fixture(entries);
  const previous = manager.models();
  previous[0].label = "changed by caller";
  previous.pop();
  assert.equal(manager.models()[0].label, "Tiny");
  entries.set(`${bundled}/tiny/model.json`, { ...valid, label: "Updated on disk" });
  assert.equal(manager.models()[0].label, "Updated on disk");
});
