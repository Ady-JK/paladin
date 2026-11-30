import assert from "node:assert/strict";
import { test } from "node:test";
import { ESLint, Linter } from "eslint";
import tseslint from "typescript-eslint";

const rule = "@typescript-eslint/no-restricted-imports";
const eslint = new ESLint();

test("renderer lint rejects privileged implementation imports", async () => {
  const config = await eslint.calculateConfigForFile("src/core/bridge.ts");
  assert.ok(config.rules[rule], "renderer must enforce its process boundary");
  const lint = (source) =>
    new Linter().verify(source, {
      languageOptions: { parser: tseslint.parser },
      plugins: { "@typescript-eslint": tseslint.plugin },
      rules: { [rule]: config.rules[rule] },
    });
  for (const source of [
    'import fs from "node:fs";',
    'import fs from "fs";',
    'import { readFile } from "fs/promises";',
    'import { ipcRenderer } from "electron";',
    'import { Sidecar } from "../../electron/sidecar";',
    'export { VoiceManager } from "../../electron/voice";',
    'import { type VoiceEvent } from "../../electron/voice";',
  ]) {
    assert.ok(
      lint(source).some((message) => message.ruleId === rule),
      source,
    );
  }
  for (const source of [
    'import { type PaladinBridge } from "../../contracts/desktopBridge";',
    'import { bridge } from "../core/bridge";',
    'import { EditorView } from "@codemirror/view";',
  ]) {
    assert.deepEqual(lint(source), [], source);
  }
});

test("main and preload retain their privileged implementation imports", async () => {
  for (const file of ["electron/main.ts", "electron/preload.ts"]) {
    const config = await eslint.calculateConfigForFile(file);
    assert.ok(!config.rules[rule] || config.rules[rule][0] === 0, file);
  }
});

test("main pushes use the typed desktop event boundary", async () => {
  const name = "no-restricted-syntax";
  const config = await eslint.calculateConfigForFile("electron/main.ts");
  assert.ok(config.rules[name], "main must enforce its outgoing desktop event contract");
  const lint = (source) =>
    new Linter().verify(source, {
      languageOptions: { parser: tseslint.parser },
      rules: { [name]: config.rules[name] },
    });
  for (const source of [
    'win.webContents.send("agent:event", {});',
    'win?.webContents.send("agent:event", {});',
    'liveWindow()?.webContents.send("agent:event", {});',
    'webContents.send("agent:event", {});',
    'win["webContents"]["send"]("agent:event", {});',
    "const send = win.webContents.send;",
  ]) {
    assert.ok(
      lint(source).some((message) => message.ruleId === name),
      source,
    );
  }
  for (const source of [
    'sendDesktopEvent(win?.webContents, "agent:event", {});',
    'cdp.send("Target.getTargetInfo");',
    'agent.invoke("ping");',
  ]) {
    assert.deepEqual(lint(source), [], source);
  }
});
